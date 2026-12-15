# aggo CLI Command Reference

Complete reference for **aggo** (`v0.3.3`, Go module `github.com/CeChat/agit-go`), organized by command group as registered in `internal/commands/`.

---

## Global Flags & Target Resolution

All commands accept these persistent flags:

| Flag | Short | Effect |
| :--- | :---: | :--- |
| `--json` | — | Emit a single structured `cli-output` v2 JSON envelope (implies `--no-color` and `--no-tui`). |
| `--no-color` | — | Disable ANSI colors (`NO_COLOR=1`). |
| `--yes` | `-y` | Assume yes for interactive prompts (`AGIT_YES=1`). |
| `--quiet` | `-q` | Suppress non-essential output (`AGIT_QUIET=1`). |
| `--tui` | — | Force interactive terminal UI (`AGIT_TUI=1`). |
| `--no-tui` | — | Disable interactive terminal UI (`AGIT_TUI=0`). |
| `--version` | `-v` | Print CLI version (e.g. `v0.3.3` on release builds). |

### Target Ref Syntax (`[owner/repo@ref]`)

When a command takes `[owner/repo@ref]`, `App.ResolveTarget()` resolves it in order:
1. Full ref `owner/repo@branch` (defaults branch to `main` if `@branch` is omitted).
2. Partial ref `@branch` combined with the active workspace binding for the current directory.
3. Current directory workspace binding (`aggo init` or `aggo project bind`).
4. `default.repo` in `$AGIT_HOME/config.json` (default `~/.agit/config.json`).

Running bare `aggo` with no subcommand opens the interactive session picker (or prints a table when `--no-tui` / non-TTY / `--json`).

---

## 1. Auth & Configuration (`internal/commands/auth.go`)

| Command | Flags | Description |
| :--- | :--- | :--- |
| `aggo login` | `--hub <url>`, `--token <tok>`, `--user <name>` | Sign in to AgentGit Hub via OAuth device-code flow (polling `authorization_pending` until browser approval) or store an explicit access token. Persists `access_token`, `refresh_token`, and `refresh_expires_at` in `$AGIT_HOME/credentials.json` (`0600`) for automatic rolling renewal via `POST /api/auth/refresh` (proactively within 60s of expiry and automatically on HTTP `401` or Git auth failures). |
| `aggo logout` | `--hub <url>` | Remove stored credentials for the Hub URL. |
| `aggo whoami` | `--check` | Show local signed-in identity; `--check` verifies credentials live against Hub (refreshing automatically when needed). |
| `aggo config [key] [value]` | — | List all config values, read one key, or set a key (`hub.url`, `default.runtime`, `default.repo`, `auto_push`, or custom keys). |

---

## 2. Repos, Workspaces, Projects & Orgs (`repos.go`, `analytics.go`, `hub_collab.go`)

| Command | Flags | Description |
| :--- | :--- | :--- |
| `aggo init <owner/repo>` | `-b, --branch <name>` (default `main`), `--auto-save` | Initialize a local Git-backed AgentGit repository (Storage Layout v1) in `$AGIT_HOME/repos/<owner>/<repo>` and bind the current directory. |
| `aggo on` / `aggo off` | — | Enable or disable automatic session saving for the bound workspace in the current directory. |
| `aggo clone <owner/repo>` | — | Clone an AgentGit repository from Hub into local storage (with automatic token refresh on auth failure). |
| `aggo repo list` | — | List all local AgentGit repositories under `$AGIT_HOME/repos/`. |
| `aggo repo path <owner/repo>` | — | Print the local filesystem path for a repository. |
| `aggo repo create <owner/repo>` | — | Create a repository on local/remote Hub. |
| `aggo repo info [owner/repo]` | — | Display repository metadata, branches, and remote details. |
| `aggo repo visibility <owner/repo> <public\|private>` | — | Update repository visibility on Hub. |
| `aggo repo rename <owner/repo> <new-name>` | — | Rename a repository. |
| `aggo repo delete <owner/repo>` | — | Delete a repository. |
| `aggo project list\|status\|bind\|unbind` | — | Manage directory-to-repository workspace bindings (`bind <owner/repo>`). |
| `aggo org list` / `aggo org repos <org>` | — | List Hub organizations and repositories within an organization. |
| `aggo remote list [owner/repo]` | — | List configured Git remotes for a repository. |
| `aggo remote add <name> <url> [owner/repo]` | — | Add a Git remote to a repository. |
| `aggo worktree list [owner/repo]` | — | List Git worktrees for a repository. |
| `aggo worktree add <path> <branch> [owner/repo]` | — | Add a Git worktree at `<path>` checked out to `<branch>`. |
| `aggo worktree remove <path> [owner/repo]` | — | Remove an existing Git worktree. |

---

## 3. Adoption, Launching & Versioning (`session.go`, `run.go`)

| Command | Flags | Description |
| :--- | :--- | :--- |
| `aggo import [session-id]` | `--from <rt>`, `--onto <ref>`, `--path <file>`, `-m, --message <msg>`, `--link-only` | Without `session-id`, discovers native sessions on disk (including nested OMP v19.6.1 multi-agent sub-sessions). With `session-id` (or `--path`), adopts the session and writes a signed Storage Layout v1 commit (unless `--link-only`). |
| `aggo commit [owner/repo@branch]` | `-m, --message <msg>`, `--tag <name>`, `--session <id>` | Re-reads the adopted session's native transcript and writes a new signed Layout v1 commit (with optional Git tag). |
| `aggo status [owner/repo]` | — | Show adopted session links and Git repository branch/clean status. |
| `aggo branch [owner/repo] [new-branch]` | `-d, --delete <branch>` | List branches, create & switch to a new branch, or delete a branch. |
| `aggo switch <branch> [owner/repo]` | — | Switch the active branch of an AgentGit repository. |
| `aggo tag [owner/repo@ref] [tag-name]` | `-m, --message <msg>` | List version tags or create a lightweight/annotated tag at `ref`. |
| `aggo fork <owner/repo@ref> <new-branch>` | — | Fork a new session branch from an existing ref. |
| `aggo resume <owner/repo@ref>` | `--as <rt>`, `--cwd <dir>`, `--prompt <text>` | Install a saved session into a target runtime (lossless for same runtime, IR-rendered cross-runtime) and print the launch command. |
| `aggo run <owner/repo@ref>` | `--as <rt>`, `--cwd <dir>`, `--prompt <text>` | Install and directly execute the target runtime on a saved session. |
| `aggo new [owner/repo@branch]` | `--as <rt>` | Print the start command for a fresh agent session (defaults to `config.default_runtime` or `omp`). |

---

## 4. Inspection, Context & Analytics (`inspect.go`, `view_ctx.go`, `analytics.go`)

| Command | Flags | Description |
| :--- | :--- | :--- |
| `aggo log [owner/repo@ref]` | `-n, --limit <int>` (default `20`) | Render commit timeline for a session branch. |
| `aggo show [owner/repo@ref]` | `--tools` | Display the normalized session transcript (`--tools` includes tool outputs). |
| `aggo view [owner/repo@ref]` | — | Open the interactive TUI viewer for a saved session transcript. |
| `aggo context [owner/repo@ref]` | — | Generate a compact LLM-ready handoff context summary for a saved session. |
| `aggo echo [owner/repo@ref]` | — | Print raw or formatted session events for scripting/piping. |
| `aggo file [owner/repo@ref]` | — | List files touched or edited during a saved session. |
| `aggo diff <owner/repo@base> <target-ref>` | — | Compare SHA-256 turn hash chains between two branches/refs (common prefix, removed turns, added turns). |
| `aggo activity [owner/repo@ref]` | — | Summarize turn count and event activity counts (prompts, replies, tools, edits, compactions). |
| `aggo month [YYYY-MM]` | — | Aggregate monthly session and turn activity across local repositories. |
| `aggo memory list\|paths` | — | Inspect agent memory files and paths across local runtimes. |
| `aggo search <query...>` | — | Search all local repos using structured query syntax (`in:repo`, `in:owner/repo`, `owner:user`, `runtime:omp`, `"exact phrase"`, `-excluded`). |
| `aggo export [owner/repo@ref]` | `-f, --format <fmt>` (`markdown`, `json`, `raw`), `-o, --output <file>`, `--redact` | Export a saved session to stdout or a file, optionally redacting secrets, paths, emails, and public IPs. |

---

## 5. Merging, PRs & Remotes (`merge.go`, `hub_collab.go`)

| Command | Flags | Description |
| :--- | :--- | :--- |
| `aggo merge <source-branch> [owner/repo@target]` | `-m, --message <msg>` | Merge `<source-branch>` into the target session branch. |
| `aggo cherry-pick <commit-ref> [owner/repo@target]` | — | Apply a specific commit onto the target branch. |
| `aggo revert <commit-ref> [owner/repo@target]` | — | Create a revert commit for `<commit-ref>` on the target branch. |
| `aggo pr list [owner/repo]` | — | List pull requests on Hub for a session repository. |
| `aggo pr create <source-branch> [owner/repo@target]` | — | Create a pull request between two session branches on Hub. |
| `aggo push [owner/repo@branch]` | `--remote <name>` (default `origin`) | Push a saved Layout v1 session branch to remote Hub; auto-configures `origin` when missing, refreshes expired tokens automatically, and redacts `Authorization: Bearer` headers on transport errors. |
| `aggo fetch [owner/repo]` | `--remote <name>` (default `origin`) | Fetch updates from remote Hub (with automatic token refresh on auth failure). |
| `aggo pull [owner/repo@branch]` | `--remote <name>` (default `origin`) | Fetch and merge updates from remote Hub into the target branch. |

---

## 6. Privacy & Secrets (`internal/commands/security.go`)

| Command | Flags | Description |
| :--- | :--- | :--- |
| `aggo scan [owner/repo@ref]` | `--fail` | Scan a saved session using built-in rules, custom vault literals, and Shannon entropy. With `--fail`, exits with code `7` (`policy`) if any findings are detected. |
| `aggo share [owner/repo@ref]` | `-o, --output <file>`, `--redact` (default `true`) | Redact (by default) and encrypt a session into a WebCrypto-compatible AES-256-GCM envelope, printing the `#k=<base64url>` key fragment. |
| `aggo secrets add <label> <value>` | — | Register a low-entropy secret in `$AGIT_HOME/secret-vault.json`. |
| `aggo secrets list` | — | List registered secret labels and timestamps (raw values stay hidden). |
| `aggo secrets remove <label>` | — | Remove a secret from the encrypted local vault by label or ID. |
| `aggo privacy [owner/repo@ref]` | `--mode <mode>` (`public`, `private`, `strict`; default `public`) | Evaluate the fail-closed privacy policy against secret scan findings (`allow`, `redact`, or `block`). |

---

## 7. Ops, Setup, MCP & Remote Control (`ops.go`, `mcp_tools.go`, `analytics.go`, `hub_collab.go`)

| Command | Flags | Description |
| :--- | :--- | :--- |
| `aggo setup` | `--runtime <rt>` | Install `SKILL.md` for all setup-capable runtimes (or one specific runtime). For `omp`, also installs `extensions/agit-hook.mjs`. |
| `aggo doctor` | — | Check `$AGIT_HOME`, Git binary, Ed25519 signing key, adopted links, 16 registered runtimes, and RC daemon/capabilities. |
| `aggo repair [owner/repo]` | — | Verify and repair local repository/store link integrity. |
| `aggo upgrade` | `--check` | Show current `aggo` version and upgrade instructions (`scripts/install.sh` / `go install github.com/CeChat/agit-go/cmd/aggo@latest`). With `--check`, queries the GitHub Releases API for the latest release tag and compares it against the running version; override the API URL via `AGIT_UPGRADE_API_URL` (useful for mirrors, proxies, or offline tests). |
| `aggo hooks stop` *(hidden)* | `--runtime <rt>`, `--session <id>`, `--path <file>` | Internal turn-completion hook receiver called by runtime extensions (exits `0` silently for unadopted sessions). |
| `aggo mcp` | — | Run the stdio JSON-RPC 2.0 MCP server (`2025-03-26`) exposing all 8 protocol-compatible `agit_*` tools (`agit_status`, `agit_discover`, `agit_log`, `agit_show`, `agit_search`, `agit_context`, `agit_diff`, `agit_scan`). |
| `aggo rc start` | `--addr <host:port>` (default `127.0.0.1:0`) | Start the local `agitd` HTTP/WebSocket Remote Control daemon and write `$AGIT_HOME/rc/daemon.json`. |
| `aggo rc stop` | — | Gracefully stop the running `agitd` daemon. |
| `aggo rc status` | — | Show whether `agitd` is running, its PID/address, and live RC harness capabilities (`Available`, `Resume`, `Steer`). |
| `aggo rc capabilities` | — | Print detailed RC runtime capabilities for all supervised harnesses. |

### Checking for Updates (`aggo upgrade --check`)

`aggo upgrade --check` queries the GitHub Releases API (`https://api.github.com/repos/CeChat/agit-go/releases/latest` by default) to report whether a newer static release is available, alongside the one-line installer (`curl -fsSL https://raw.githubusercontent.com/CeChat/agit-go/main/scripts/install.sh | sh`) and `go install github.com/CeChat/agit-go/cmd/aggo@latest` (or `@v0.3.3`) commands.

- **`AGIT_UPGRADE_API_URL`**: Set this environment variable to point `aggo upgrade --check` at a custom GitHub Releases API endpoint, internal mirror, or local test server.

```bash
# Check latest release on GitHub
aggo upgrade --check

# Machine-readable JSON check against a custom endpoint
AGIT_UPGRADE_API_URL=http://127.0.0.1:8080/releases/latest aggo upgrade --check --json
```

---

## Semantic Exit Codes (`internal/exitcode/exitcode.go`)

| Exit Code | Category | Typical Cause |
| :---: | :--- | :--- |
| `0` | `ok` | Success. |
| `1` | `failure` | Unexpected I/O, Git, or internal error. |
| `2` | `usage` | Bad flag, missing argument, unknown runtime, or invalid format/mode. |
| `3` | `ref` | Unparseable ref or session ID not found. |
| `4` | `precondition` | Unbound directory or no adopted session to commit. |
| `5` | `auth` | Missing or rejected Hub credentials. |
| `6` | `network` | Hub API or Git transport failure. |
| `7` | `policy` | Policy block (e.g. `aggo scan --fail` detected secrets). |
| `8` | `interactive` | Multiple candidates require `--session` or explicit ref in non-interactive mode. |

---

## Structured `--json` Examples

### Success (`aggo status --json`)

```json
{
  "schema": "cli-output",
  "schema_version": 2,
  "command": "status",
  "ok": true,
  "exit_code": 0,
  "category": "ok",
  "data": {
    "links": [
      {
        "session_id": "omp-sess-001",
        "runtime": "omp",
        "native_path": "/home/alice/.omp/agent/sessions/-src-demo/2026-12-15_omp-sess-001.jsonl",
        "cwd": "/home/alice/src/demo",
        "owner": "cechat",
        "repo": "demo",
        "branch": "main",
        "last_commit": "a1b2c3d4e5f6..."
      }
    ],
    "repo_status": {
      "branch": "main",
      "clean": true
    }
  }
}
```

### Policy Failure (`aggo scan cechat/demo@main --fail --json`, exit code `7`)

```json
{
  "schema": "cli-output",
  "schema_version": 2,
  "command": "aggo",
  "ok": false,
  "exit_code": 7,
  "category": "policy",
  "error": "detected 1 secret finding(s)"
}
```
