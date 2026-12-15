#!/bin/sh
set -eu

REPO="CeChat/agit-go"
BIN_NAME="aggo"
INSTALL_DIR="${AGGO_INSTALL_DIR:-${AGIT_INSTALL_DIR:-$HOME/.local/bin}}"

say() {
    printf '%s\n' "$*"
}

err() {
    printf 'error: %s\n' "$*" >&2
    exit 1
}

need_cmd() {
    command -v "$1" >/dev/null 2>&1 || err "required command not found: $1"
}

fetch_text() {
    url="$1"
    if command -v curl >/dev/null 2>&1; then
        curl -fsSL -H "Accept: application/vnd.github+json" "$url"
    elif command -v wget >/dev/null 2>&1; then
        wget -qO- --header="Accept: application/vnd.github+json" "$url"
    else
        err "neither curl nor wget is installed"
    fi
}

download_file() {
    url="$1"
    dest="$2"
    if command -v curl >/dev/null 2>&1; then
        curl -fsSL "$url" -o "$dest"
    elif command -v wget >/dev/null 2>&1; then
        wget -qO "$dest" "$url"
    else
        err "neither curl nor wget is installed"
    fi
}

detect_target() {
    os="$(uname -s)"
    arch="$(uname -m)"

    case "$os" in
        Linux)
            case "$arch" in
                x86_64|amd64)   printf '%s\n' "x86_64-unknown-linux-musl" ;;
                aarch64|arm64)  printf '%s\n' "aarch64-unknown-linux-musl" ;;
                *) err "unsupported Linux architecture: $arch" ;;
            esac
            ;;
        Darwin)
            case "$arch" in
                x86_64|amd64)   printf '%s\n' "x86_64-apple-darwin" ;;
                arm64|aarch64)  printf '%s\n' "aarch64-apple-darwin" ;;
                *) err "unsupported macOS architecture: $arch" ;;
            esac
            ;;
        *)
            err "unsupported operating system: $os (supported: Linux, Darwin)"
            ;;
    esac
}

resolve_release() {
    requested_version="${AGGO_VERSION:-${AGIT_VERSION:-}}"
    if [ -n "$requested_version" ]; then
        case "$requested_version" in
            aggo-v*)
                TAG="$requested_version"
                VERSION="${requested_version#aggo-v}"
                ;;
            agit-v*)
                TAG="$requested_version"
                VERSION="${requested_version#agit-v}"
                ;;
            v*)
                TAG="$requested_version"
                VERSION="${requested_version#v}"
                ;;
            *)
                TAG="v$requested_version"
                VERSION="$requested_version"
                ;;
        esac
        return
    fi

    api_url="https://api.github.com/repos/$REPO/releases/latest"
    release_json="$(fetch_text "$api_url")" || err "failed to query latest release from $api_url"
    TAG="$(printf '%s\n' "$release_json" | sed -n 's/.*"tag_name"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n 1)"
    [ -n "$TAG" ] || err "could not determine latest release tag from GitHub API"

    case "$TAG" in
        aggo-v*) VERSION="${TAG#aggo-v}" ;;
        agit-v*) VERSION="${TAG#agit-v}" ;;
        v*)      VERSION="${TAG#v}" ;;
        *)       VERSION="$TAG" ;;
    esac
}

compute_sha256() {
    file="$1"
    if command -v sha256sum >/dev/null 2>&1; then
        sha256sum "$file" | awk '{print $1}'
    elif command -v shasum >/dev/null 2>&1; then
        shasum -a 256 "$file" | awk '{print $1}'
    else
        err "neither sha256sum nor shasum is installed for checksum verification"
    fi
}

verify_checksum() {
    archive_path="$1"
    archive_name="$2"
    sums_path="$3"

    expected="$(awk -v name="$archive_name" '
        {
            f = $2
            sub(/^\*/, "", f)
            if (f == name) {
                print $1
                exit
            }
        }
    ' "$sums_path")"

    [ -n "$expected" ] || err "checksum entry for $archive_name not found in SHA256SUMS"

    actual="$(compute_sha256 "$archive_path")"
    [ "$actual" = "$expected" ] || err "SHA-256 mismatch for $archive_name (expected $expected, got $actual)"
}

main() {
    need_cmd uname
    need_cmd tar
    need_cmd mktemp
    need_cmd awk
    need_cmd sed
    need_cmd chmod
    need_cmd mkdir
    need_cmd mv

    target="$(detect_target)"
    resolve_release

    archive="aggo-${VERSION}-${target}.tar.gz"
    base_url="https://github.com/$REPO/releases/download/$TAG"

    tmpdir="$(mktemp -d)"
    trap 'rm -rf "$tmpdir"' EXIT INT TERM

    say "Installing $BIN_NAME $VERSION ($target) from $REPO ($TAG)..."
    download_file "$base_url/$archive" "$tmpdir/$archive"
    download_file "$base_url/SHA256SUMS" "$tmpdir/SHA256SUMS"

    verify_checksum "$tmpdir/$archive" "$archive" "$tmpdir/SHA256SUMS"
    say "Verified SHA-256 checksum for $archive."

    tar -xzf "$tmpdir/$archive" -C "$tmpdir"
    [ -f "$tmpdir/$BIN_NAME" ] || err "archive $archive did not contain expected binary '$BIN_NAME'"

    mkdir -p "$INSTALL_DIR"
    staged="$INSTALL_DIR/.${BIN_NAME}.tmp.$$"
    cp "$tmpdir/$BIN_NAME" "$staged"
    chmod +x "$staged"
    mv -f "$staged" "$INSTALL_DIR/$BIN_NAME"

    say "Installed $BIN_NAME to $INSTALL_DIR/$BIN_NAME"
    "$INSTALL_DIR/$BIN_NAME" --version

    case ":$PATH:" in
        *":$INSTALL_DIR:"*) ;;
        *)
            say ""
            say "Note: $INSTALL_DIR is not in your PATH. Add it with:"
            say "  export PATH=\"$INSTALL_DIR:\$PATH\""
            ;;
    esac
}

main "$@"
