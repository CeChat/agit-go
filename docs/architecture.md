# aggo Architecture Guide

This document describes the internal architecture of **aggo** (`v0.3.4`, `github.com/CeChat/agit-go`), the pure-Go implementation of Agent-Git. It covers the layered package boundaries, `agent-git.com` byte-compatible Storage Layout v1 and canonicalization pipeline, persistent Hub authentication with rolling refresh-token rotation, zero-CGO runtime discovery and OMP/Pi disambiguation, deterministic turn hash chains, cross-runtime Intermediate Representation (IR) conversion, and the static CI/release verification pipeline.

## 1. Layered Package & Dataflow Architecture

`aggo` enforces a strict top-down dependency graph so all core domain logic stays pure, deterministic, and unit-testable without terminal I/O or network side effects.

```mermaid
flowchart TB
    subgraph Entry["Entry Layer"]
        MAIN["cmd/aggo/main.go (Bootstrap & Adapter Registration)"]
    end

    subgraph CLI["CLI & Presentation Layer"]
        CMDS["internal/commands (Cobra Command Tree & MCP Wiring)"]
        UI["internal/ui (JSON v2 Envelope, Theme, Tables, Transcripts)"]
        TUI["internal/tui (Interactive Session Picker & Viewer)"]
        EXIT["internal/exitcode (Semantic Exit Codes 0..8)"]
    end

    subgraph Services["Protocol & Remote Services"]
        HUB["internal/hub (Hub REST Client, Auto-Refresh & Git Transport)"]
        MCP["internal/mcp (Stdio JSON-RPC 2.0 Server)"]
        RC["internal/rc (agitd HTTP/WS Daemon, Supervisor, Harness, Tunnel)"]
        PROTO["internal/protocol (RC Wire Frames & PermissionMode)"]
    end

    subgraph Domain["Pure Domain Layer (Zero stdout/stderr)"]
        REPO["internal/domain/repo (Git-Backed Session Operations)"]
        STOR["internal/domain/storage (Layout v1 Writer + v0/Legacy Reader)"]
        TRANS["internal/domain/transcript (Canonical JSON & WireEnvelope)"]
        META["internal/domain/meta (SessionMeta & Ed25519 Signing)"]
        TURN["internal/domain/turn (Turn Splitting, SHA-256 Chain & Diff)"]
        INST["internal/domain/install (Lossless & Cross-Runtime Install)"]
        SEC["internal/domain/secrets + redact + privacy (Scan, Scrub, AEAD)"]
        STATE["internal/domain/store + workspace + refs + query + text"]
    end

    subgraph Adapters["Runtime Adapter Layer"]
        REG["internal/adapter (Session IR & Global Registry)"]
        ALL["internal/adapter/all (16 Registered Runtime Adapters)"]
    end

    subgraph Infra["Infrastructure Layer"]
        INF["internal/infra (AGIT_HOME, config.json, credentials.json, Git, Locks)"]
    end

    MAIN --> ALL
    MAIN --> CMDS
    CMDS --> UI
    CMDS --> TUI
    CMDS --> EXIT
    CMDS --> HUB
    CMDS --> MCP
    CMDS --> RC
    CMDS --> REPO
    CMDS --> INST
    CMDS --> SEC
    CMDS --> STATE

    REPO --> STOR
    REPO --> META
    REPO --> TURN
    STOR --> TRANS
    STOR --> META
    STOR --> TURN
    STOR --> REG
    INST --> REG
    SEC --> REG
    RC --> PROTO
    RC --> INF
    HUB --> INF
    REPO --> INF
    META --> INF
    STATE --> INF
    ALL --> REG
```

### Why These Boundaries Exist

- **Pure domain packages (`internal/domain/*`)**: Domain packages never write to `stdout` or `stderr`; they return typed structs and sentinel errors. Human rendering, color themes, and `--json` v2 envelopes live exclusively in `internal/commands` and `internal/ui`, so the exact same domain functions power the CLI, TUI, and MCP server.
- **Single-point Git & locking (`internal/infra`)**: Every Git subprocess runs through `internal/infra/git.go` with per-repository file locks (`internal/infra/lock.go`), keeping credential redaction, environment sanitization, and concurrent access consistent across commands.
- **Consolidated local state (`$AGIT_HOME`, default `~/.agit`)**:

| Path | Permissions | Purpose |
| :--- | :---: | :--- |
| `$AGIT_HOME/config.json` | `0600` | User defaults (`hub.url`, `default.runtime`, `default.repo`, `auto_push`). |
| `$AGIT_HOME/credentials.json` | `0600` | Per-hub `access_token`, `refresh_token`, `expires_at`, and `refresh_expires_at`. |
| `$AGIT_HOME/keys/signing.key` | `0600` | Per-machine Ed25519 private seed used to sign `session/meta.json`. |
| `$AGIT_HOME/keys/vault.key` | `0600` | 32-byte device-local AES-256 key for the encrypted secret vault. |
| `$AGIT_HOME/secret-vault.json` | `0600` | AES-256-GCM encrypted user secret dictionary (`aad: "agit-secret-vault-v1"`). |
| `$AGIT_HOME/store/` | `0700` | Adopted session link records (`store.Link`). |
| `$AGIT_HOME/repos/<owner>/<repo>/` | `0755` | Git repositories storing versioned agent sessions in Storage Layout v1. |
| `$AGIT_HOME/rc/daemon.json` | `0600` | Active `agitd` PID, listen address, start timestamp, and version. |

## 2. Storage Layout v1 & Canonicalization Pipeline

Each AgentGit repository (`$AGIT_HOME/repos/<owner>/<repo>/`) is a standard Git repository written natively in **Storage Layout v1** (`internal/domain/storage/storage.go`), achieving byte-for-byte parity with `agent-git.com` and the Rust reference implementation while maintaining read-only backward compatibility with Rust v0 (`session/log.jsonl`) and legacy Go (`session/manifest.json` + `session/events/<64hex>.json`) repositories.

```mermaid
flowchart LR
    RAW["Native Transcript (JSONL / JSON Lines)"]
    CANON["transcript.CanonicalizeJSON (Sorted Keys, No HTML Escape, serde_json/ryu 1e-5 Float Parity)"]
    OHASH["ObjectHash: hex(SHA-256(content))[:40] (40-Hex Content Address)"]
    ENV["WireEnvelope: {_source, _session_id, _object_hash, content} + LF"]
    EID["CanonicalEventID: hex(SHA-256(envelopeLine))[:40]"]

    subgraph RepoTree["Git Repository Working Tree (Layout v1)"]
        SHARD["events/a/b/c/d/<40hex> (Add-Only Immutable Object)"]
        LOG["LOG (Ordered 40-Hex Event IDs + LF)"]
        VIEW["VIEW (Resume Subset of LOG IDs + LF)"]
        META["session/meta.json (layout: v1, session: agit-<40hex>, Ed25519 Signed)"]
        ATTR[".gitattributes (Managed # agit:storage-v1 -text -merge)"]
    end

    KEY["$AGIT_HOME/keys/signing.key (Ed25519 Seed, 0600)"]

    RAW --> CANON --> OHASH --> ENV --> EID
    EID --> SHARD
    EID --> LOG
    EID --> VIEW
    KEY -. "meta.Sign() / meta.Verify()" .-> META
    ENV --> META
    RepoTree --- ATTR
```

### Canonical Wire Format & Parity Guarantees

1. **Why `serde_json` / `ryu-rs` float parity matters (`internal/domain/transcript/transcript.go`)**: Standard Go `encoding/json` and Rust `serde_json` serialize edge-case floating-point numbers (such as high-precision token costs or timestamps) differently, which would break `_object_hash` verification against `agent-git.com`. `transcript.CanonicalizeJSON` reproduces default Rust `serde_json::de::Read::f64_from_parts` (using the `serdePow10` lookup table) and `ryu` formatting — including fixed-point notation down to `1e-5` (`1e-5 <= |f| < 1e16`, so `5.6832e-5` serializes as `0.000056832`), scientific notation with stripped leading exponent zeros outside that range, explicit `0.0` / `-0.0`, lexicographically sorted keys, and disabled HTML escaping.
2. **Deterministic 40-hex addressing (`SHA-256[:40]`)**: Both `_object_hash` (`ObjectHash(canonicalContent)`) and the event object ID (`CanonicalEventID(envelopeLine)`) use the first 40 lowercase hex characters of SHA-256 — matching Git's 40-hex object width while avoiding SHA-1 collision weaknesses. Session root identities follow the same width: `agit-` + `hex(SHA256(cwd || 0x00 || rawData))[:40]`.
3. **Add-only sharded event store (`events/a/b/c/d/<40hex>`)**: `storage.WriteSnapshot` validates every `LOG` and `VIEW` entry (up to `1,000,000` events), verifies that every `VIEW` event ID is reachable from `LOG`, checks existing event files for byte equality before writing (rejecting hash collisions), and publishes immutable single-line `WireEnvelope` objects atomically before updating `LOG` and `VIEW`.
4. **Byte stability via managed `.gitattributes`**: `storage.EnsureAttributes` maintains `# agit:storage-v1 defaults` (`* text=auto eol=lf`) and `# agit:storage-v1 objects` (`LOG -text -merge`, `VIEW -text -merge`, `events/** -text -merge -diff`) while preserving unrelated user rules so Git never rewrites CRLF line endings or auto-merges content-addressed objects.
5. **Cryptographic provenance & fail-closed reads**: `meta.LoadOrGenerateKey()` creates a per-machine Ed25519 key in `$AGIT_HOME/keys/signing.key` (`0600`) to sign `session/meta.json`. On read, `storage.ReadSession` inspects `layout` (v1 -> legacy Go manifest -> Rust v0 `session/log.jsonl`), strictly validates every 40-hex ID in `LOG`/`VIEW`, re-parses each `WireEnvelope` in canonical wire form, and verifies `CanonicalEventID(line) == id` before reconstructing the `adapter.Session`.

## 3. Persistent Hub Auth & Auto-Refresh Flow

`internal/hub/client.go`, `internal/hub/git.go`, and `internal/infra/credentials.go` keep long-lived CLI sessions authenticated across both Hub REST API calls and Git smart-HTTP transports (`push`, `fetch`, `clone`) without requiring manual re-login when short-lived access tokens expire.

```mermaid
sequenceDiagram
    participant User as "User / CLI (aggo)"
    participant Client as "hub.Client (refreshMu)"
    participant Disk as "~/.agit/credentials.json (0600)"
    participant Hub as "AgentGit Hub (REST & Smart-HTTP)"

    Note over User,Hub: Initial Device-Code Login (aggo login)
    User->>Client: "aggo login"
    Client->>Hub: "POST /api/auth/device/code"
    Hub-->>Client: "device_code, user_code, verification_uri, interval"
    Client-->>User: "Display verification_uri & user_code"
    loop Poll every interval until approved or deadline
        Client->>Hub: "POST /api/auth/device/token"
        Hub-->>Client: "202 / authorization_pending -> 200 {access_token, 30d refresh_token, expires_at}"
    end
    Client->>Disk: "SaveCredential() atomic write (0600)"

    Note over User,Hub: Proactive Pre-Expiry Refresh (60s Leeway)
    User->>Client: "Authenticated API or Git smart-HTTP call"
    Client->>Client: "Credential.NeedsRefresh(now, 60s)?"
    opt NeedsRefresh == true
        Client->>Client: "Lock refreshMu"
        Client->>Disk: "GetCredential(baseURL) (disk-rotation guard)"
        alt Sibling process already rotated token on disk
            Disk-->>Client: "Adopt fresh access_token + refresh_token"
        else Local token is still current
            Client->>Hub: "POST /api/auth/refresh {refresh_token}"
            Hub-->>Client: "New access_token + rotated refresh_token"
            Client->>Disk: "SaveCredential() persist rotated pair"
        end
        Client->>Client: "Unlock refreshMu"
    end

    Note over User,Hub: Reactive Single Retry on HTTP 401 or Git Auth Error
    Client->>Hub: "REST Request (Bearer) or git -c http.extraHeader=Authorization"
    alt HTTP 401 or Git 401 / Auth Failure
        Hub-->>Client: "401 Unauthorized"
        Client->>Client: "RefreshAccessToken() (mutex + disk guard)"
        Client->>Hub: "Retry Request Once with Fresh Bearer Token"
        Hub-->>Client: "200 OK / Git Transfer Complete"
    else Authorized
        Hub-->>Client: "200 OK / Git Transfer Complete"
    end
```

### Design Rationale

- **Single-use refresh-token safety**: Many OAuth servers invalidate a refresh token immediately on rotation. Serializing refreshes under `refreshMu` and checking `$AGIT_HOME/credentials.json` on disk before calling `POST /api/auth/refresh` prevents concurrent `aggo` processes (for example, an editor hook and a manual `aggo push`) from replaying an already-spent refresh token and revoking the session.
- **Unified REST + Git smart-HTTP recovery**: `Client.doJSON` handles HTTP `401` on REST endpoints, while `Client.runAuthenticatedGit` inspects Git stderr for auth failures (`http 401`, `401 unauthorized`, `authentication failed`, `could not read username`, `terminal prompts disabled`), rotates the token pair once, and retries `push`, `fetch`, or `clone` automatically.
- **Environment override**: Setting `AGIT_TOKEN` (and optionally `AGIT_USER`) bypasses `credentials.json` for CI/CD pipelines without touching local user credentials.

## 4. Runtime Discovery & Disambiguation Architecture

`aggo` ships as a statically linked `CGO_ENABLED=0` binary across 5 OS/architecture targets while supporting 16 AI coding runtimes (`internal/adapter/all/all.go`). Two discovery problems require specialized architecture: reading OpenCode's SQLite database without CGO, and cleanly separating OMP (`oh-my-pi`) from Pi (`pi-coding-agent`) when both share `PI_CODING_AGENT_DIR`.

```mermaid
flowchart TD
    subgraph OpenCode["OpenCode Zero-CGO Discovery (internal/adapter/opencode/sqlite.go)"]
        OCDB["<dataDir>/opencode.db (SQLite)"]
        Q1{"sqlite3 CLI in PATH?"}
        Q2{"python3 in PATH?"}
        Q3{"opencode CLI in PATH?"}
        S1["sqlite3 -readonly -json (10s timeout)"]
        S2["python3 sqlite3 mode=ro URI (10s timeout)"]
        S3["opencode session list / export + stripJSONPrefix"]
        CACHE["<dataDir>/.aggo-cache/<id>.json (0600, mtime = time_updated)"]
        OCPARSE["opencode.Adapter.Parse() -> SessionRef (deduplicated with file sessions)"]

        OCDB --> Q1
        Q1 -- "Yes" --> S1 --> CACHE
        Q1 -- "No / Fail" --> Q2
        Q2 -- "Yes" --> S2 --> CACHE
        Q2 -- "No / Fail" --> Q3
        Q3 -- "Yes" --> S3 --> CACHE
        CACHE --> OCPARSE
    end

    subgraph OmpPi["OMP vs Pi Shared-Directory Disambiguation (internal/adapter/omp + pi)"]
        SCAN["Candidate .jsonl in PI_CODING_AGENT_DIR or PI_CODING_AGENT_SESSION_DIR"]
        HOME{"Path under ~/.omp?"}
        SIG["Inspect First 40 Lines: isOMPRecordSignature(rec)"]
        OMP_CLAIM["Claimed by omp Adapter"]
        PI_CLAIM["Claimed by pi Adapter"]

        SCAN --> HOME
        HOME -- "Yes (isUnderOMPHome)" --> OMP_CLAIM
        HOME -- "No (Shared Directory)" --> SIG
        SIG -- "Has OMP Signature (activeLeafId, title/session_init/mode_change, forkTrigger, OMP roles)" --> OMP_CLAIM
        SIG -- "No OMP Signature" --> PI_CLAIM
    end
```

### How Each Mechanism Works

- **OpenCode zero-CGO SQLite cache (`internal/adapter/opencode/sqlite.go`)**:
  - Linking a C SQLite driver would break zero-`GLIBC` static cross-compilation. Instead, `discoverSQLite` queries `<dataDir>/opencode.db` read-only using a 3-tier subprocess fallback (`sqlite3 -readonly -json` -> `python3` stdlib `sqlite3` with `mode=ro` -> `opencode session list` / `opencode export`, each bounded by a 10-second timeout).
  - Exported sessions are materialized as compact single-line JSON under `<dataDir>/.aggo-cache/<sanitized-id>.json` (`0600`) with file modification time synced to `time_updated`. Subsequent discovery runs skip re-exporting unchanged sessions when the cache mtime is within 1 second of the database row's `time_updated`.
- **OMP vs. Pi shared-directory disambiguation (`internal/adapter/omp/omp.go`, `internal/adapter/pi/pi.go`)**:
  - Both runtimes honor `PI_CODING_AGENT_DIR` and `PI_CODING_AGENT_SESSION_DIR`. Without disambiguation, every transcript in a shared directory would be discovered twice or misattributed.
  - **Path ownership first**: Paths under `~/.omp` (`isUnderOMPHome`) are unconditionally skipped by Pi and claimed by OMP.
  - **Signature inspection for shared paths**: Outside `~/.omp`, both adapters scan up to the first 40 JSONL records with `isOMPRecordSignature(rec)`. A transcript is classified as OMP if any record contains `activeLeafId`, an OMP-exclusive `type` (`title`, `title_change`, `session_init`, `service_tier_change`, `model_usage`, `model_preset`, `sampling_change`, `mode_change`, `reset_boundary`, `ttsr_injection`, `credential_pin`), a `session` header with `forkTrigger` or an OMP `runtime` field, or a `message` with an OMP-exclusive role (`bashExecution`, `pythonExecution`, `hookMessage`, `fileMention`, `branchSummary`, `compactionSummary`). In shared directories, OMP requires a positive signature (`requireOMPSig = true`) and Pi rejects any positive signature, making ownership mutually exclusive.

## 5. Turn Splitting, SHA-256 Hash Chain & Cross-Runtime IR

### Deterministic Turn Hash Chain (`internal/domain/turn/turn.go`)

- `turn.Split(session)` starts a new `Turn` on every `EventUserPrompt` (preamble events before the first prompt attach to Turn 1 so nothing is dropped).
- `turn.ComputeHash(parentHash, events)` strips machine-specific `Line` pointers before computing `SHA-256({parent, events})`. Two sessions with identical conversation content yield the exact same `HeadTurnHash` (stored in `session/meta.json`) across machines and runtimes.
- `turn.Diff(base, target)` walks both turn chains from index `0` to compute `CommonPrefix`, `DivergenceIndex` (`-1` when identical), `Removed`, and `Added` turns for structural branch diffs and merge/PR summaries.

### Cross-Runtime Intermediate Representation (`internal/domain/install/install.go`, `internal/adapter/types.go`)

When `aggo resume owner/repo@branch --as <target>` runs:
- **Lossless fast path**: If `sourceRuntime == targetRuntime` and raw transcript bytes are present, `aggo` writes the native transcript verbatim into the target runtime's store.
- **Cross-runtime render path**: If the target runtime differs and `target.Capabilities().CanRender` is true, `aggo` converts the normalized `adapter.Session` IR into the target runtime's native format via `target.Render()`, installs it, and builds the launch command via `target.ResumeCommand()`.

| `EventKind` | Semantic Role | Included in Cross-Runtime Render |
| :--- | :--- | :---: |
| `user_prompt` | Primary user prompt (starts a new `Turn`) | Yes |
| `user_interjection` | Mid-turn user steering or interjection | Yes |
| `assistant_reply` | Assistant natural-language response | Yes |
| `tool_use` | Non-edit tool invocation (`bash`, `grep`, `read`, `task` subagent) | Yes |
| `file_edit` | File-mutating tool invocation (`edit`, `write`, `apply_patch`) | Yes |
| `tool_result` | Output returned by a tool call (including subagent summaries and paths) | Yes |
| `compact_summary` | Context compaction or branch summary | Yes |
| `compact_filtered` | Filtered compaction marker | Yes |
| `turn_end` | Turn boundary bookkeeping marker | Skipped |
| `other` | Runtime-specific metadata (thinking blocks, labels, `session_init`) | Skipped |

## 6. CI & Static Release Verification

`.github/workflows/ci.yml` and `.github/workflows/release.yml` validate every commit and release tag with:
- **Race-checked test suite**: `go vet` and `go test -race` across all packages, plus CLI and 8-tool MCP stdio smoke tests.
- **Zero-`GLIBC` static cross-compilation**: `CGO_ENABLED=0` builds across 5 OS/architecture targets, verified with `file` and `objdump -T` to guarantee no dynamic glibc dependencies.
- **Multi-distro Linux container smoke tests**: Executed against `alpine:3`, `debian:11`, and `ubuntu:24.04` (including QEMU `arm64`).
- **Checksummed GitHub Releases**: Packaged as `aggo-<VERSION>-<target>.tar.gz` with a verified `SHA256SUMS` manifest consumed by `scripts/install.sh` and `aggo upgrade --check`.
