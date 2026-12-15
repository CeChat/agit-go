# aggo Architecture Guide

This document details the internal architecture of **aggo** (`v0.3.3`, `github.com/CeChat/agit-go`), the Go implementation of Agent-Git: its strict layered package design, `agent-git.com` byte-compatible Storage Layout v1, persistent Hub OAuth rolling token refresh, deterministic SHA-256 turn hash chain, cross-runtime Intermediate Representation (IR) pipeline, and CI/Release build and verification pipeline.

---

## 1. Layered Package Architecture

`aggo` enforces a strict top-down dependency graph so domain logic remains pure, deterministic, and testable without terminal side effects.

```mermaid
flowchart TB
    subgraph Entry["Entry Layer"]
        MAIN["cmd/aggo/main.go"]
    end

    subgraph CLI["CLI & Presentation Layer"]
        CMDS["internal/commands (Cobra Tree + MCP Wiring)"]
        UI["internal/ui (JSON v2 Envelope, Theme, Tables, Markdown)"]
        TUI["internal/tui (Interactive Picker & Viewer)"]
        EXIT["internal/exitcode (Semantic Codes 0..8)"]
    end

    subgraph Services["Protocol & Remote Services"]
        HUB["internal/hub (Hub HTTP API + Auto-Refresh + Git Transport)"]
        MCP["internal/mcp (Stdio JSON-RPC 2.0 Server)"]
        RC["internal/rc (agitd HTTP/WS Daemon, Supervisor, Harness, Tunnel)"]
        PROTO["internal/protocol (RC Wire Types & PermissionMode)"]
    end

    subgraph Domain["Pure Domain Layer (Zero stdout/stderr)"]
        REPO["domain/repo (Git-backed Session Operations)"]
        STOR["domain/storage (Layout v1 Writer + v0/Legacy Reader)"]
        META["domain/meta (SessionMeta + Ed25519 Signing)"]
        TURN["domain/turn (Turn Splitting + SHA-256 Chain + Diff)"]
        INST["domain/install (Same-Runtime vs Cross-Runtime Install)"]
        SEC["domain/secrets + domain/redact + domain/privacy"]
        STATE["domain/store + domain/workspace + domain/refs + domain/query + domain/transcript + domain/text"]
    end

    subgraph Adapters["Runtime Adapter Layer"]
        REG["internal/adapter (Session IR + Global Registry)"]
        ALL["internal/adapter/all (16 Registered Adapters, OMP v19.6.1)"]
    end

    subgraph Infra["Infrastructure Layer"]
        INF["internal/infra (AGIT_HOME, config.json, credentials.json, Git exec, Locks)"]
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

### Key Architectural Guarantees

- **Zero stdout in `internal/domain/`**: Every package under `internal/domain/` returns structured Go values and typed errors. Formatting for humans or `--json` happens exclusively in `internal/commands` and `internal/ui`.
- **Single-source Git abstraction**: All Git invocations route through `internal/infra/git.go` and per-repository locking in `internal/infra/lock.go`.
- **Isolated local state**: All persistent state lives under `$AGIT_HOME` (default `~/.agit`):
  - `$AGIT_HOME/config.json` — user config (`hub.url`, `default.runtime`, `default.repo`, `auto_push`)
  - `$AGIT_HOME/credentials.json` — Hub `access_token`, `refresh_token`, `expires_at`, and `refresh_expires_at` (`0600`)
  - `$AGIT_HOME/keys/signing.key` — machine Ed25519 private seed (`0600`)
  - `$AGIT_HOME/keys/vault.key` — local AES-256 vault device key (`0600`)
  - `$AGIT_HOME/secret-vault.json` — encrypted low-entropy secret dictionary (authenticated with `vaultAAD` and PBKDF2-HMAC-SHA256)
  - `$AGIT_HOME/store/` — adopted session links (`store.Link`)
  - `$AGIT_HOME/repos/<owner>/<repo>/` — Git repositories storing versioned sessions
  - `$AGIT_HOME/rc/daemon.json` — active `agitd` PID and bind address

---

## 2. Storage Layout v1 (`agent-git.com` Byte-Compatible)

Each AgentGit repository (`$AGIT_HOME/repos/<owner>/<repo>/`) is a standard Git repository written natively in **Rust AgentGit Storage Layout v1** by `internal/domain/storage/storage.go`, while preserving read-only backward compatibility with Rust v0 (`session/log.jsonl`) and legacy Go (`session/manifest.json` + `session/events/<64hex>.json` + `session/raw.jsonl`) repositories.

```mermaid
flowchart TD
    REPO["$AGIT_HOME/repos/<owner>/<repo>/ (Git Repository)"]
    REPO --> GIT[".git/ (Branches, Tags, Commits, Worktrees, Remotes)"]
    REPO --> ATTRS[".gitattributes (Managed v1: -text -merge on LOG/VIEW, -text -merge -diff on events/**)"]
    REPO --> LOG["LOG (Ordered 40-Hex Event IDs, LF-Terminated)"]
    REPO --> VIEW["VIEW (Resume Subset of 40-Hex Event IDs, LF-Terminated)"]
    REPO --> SDIR["session/"]
    REPO --> EDIR["events/ (4-Level Sharded Content-Addressed Store)"]

    SDIR --> META["session/meta.json (layout: 'v1', line, kind, session: 'agit-<40hex>', Ed25519 Signed)"]
    EDIR --> E1["events/a/b/c/d/<40hex> (Canonical Single-Line WireEnvelope + LF)"]

    KEY["$AGIT_HOME/keys/signing.key (Ed25519 Seed, 0600)"] -. "meta.Sign() / meta.Verify()" .-> META
```

### Canonical Wire Format & `_object_hash` Parity (`internal/domain/transcript/transcript.go`)

1. **Sharded `WireEnvelope` objects (`events/a/b/c/d/<40hex>`)**: Each event object is stored as a single compact JSON line + LF with fixed field order (`_source`, `_session_id`, `_object_hash`, `content`) so bytes remain identical across commits and machines.
2. **Rust `serde_json`/`ryu` float canonicalization**: `transcript.CanonicalizeJSON` reproduces default Rust `serde_json` (`f64_from_parts`) and `ryu` formatting — including the `1e-5` fixed-point lower bound (formatting e.g. `5.6832e-5` as `0.000056832`) and lexicographically sorted object keys without HTML escaping — ensuring byte-identical `_object_hash` verification against `https://agent-git.com` even on high-precision cost and timing floats.
3. **Managed `.gitattributes` byte stability**: `storage.EnsureAttributes` writes managed `# agit:storage-v1` blocks marking `LOG`, `VIEW`, and `events/**` as `-text -merge` (`-diff` on `events/**`) while preserving unrelated user rules so Git never alters line endings or auto-merges content-addressed objects.
4. **Cryptographic provenance & fail-closed reads**:
   - On first commit (or `aggo doctor`), `meta.LoadOrGenerateKey()` creates a per-machine Ed25519 key pair in `$AGIT_HOME/keys/signing.key` (`0600`), and `meta.Sign()` signs `session/meta.json`.
   - `storage.ReadSession` detects layout v1 (`layout: "v1"`), validates every `LOG`/`VIEW` line as an exact 40-char lowercase hex ID, and loads `events/a/b/c/d/<40hex>`. For legacy repositories, it falls back seamlessly to legacy Go (`manifest.EventHashes` 64-char hex validation + re-hash + `RawSHA256` verification) or Rust v0 (`session/log.jsonl`).

### Hub Authentication & Rolling Token Refresh (`internal/hub`, `internal/infra/credentials.go`)

- **Device-code login persistence**: `aggo login` polls `POST /api/auth/device/token` on `authorization_pending` according to the server `interval`, parses `access_expires_at` / `expires_at` / `expires_in`, and persists `access_token`, `refresh_token`, and `refresh_expires_at` to `$AGIT_HOME/credentials.json` (`0600`).
- **Proactive & reactive auto-refresh**: Before authenticated Hub API or Git smart-HTTP calls, `hub.Client` checks `Credential.NeedsRefresh(now, 60s)` and proactively calls `POST /api/auth/refresh`. On HTTP `401` or Git smart-HTTP authentication errors (`push`, `fetch`, `clone`), it automatically rotates the token pair and retries once.
- **Concurrency & transport safety**: Refreshes are serialized via `refreshMu`, check disk first to adopt tokens already rotated by a sibling process (preventing replay of single-use refresh tokens), and redact `Authorization: Bearer` headers from Git subprocess error output.

---

## 3. Turn Splitting & SHA-256 Hash Chain

Sessions are segmented into conversational turns by `internal/domain/turn/turn.go` so branches can be diffed structurally regardless of runtime or line-number drift.

```mermaid
flowchart LR
    subgraph Input["Normalized adapter.Session.Events"]
        EV0["EventUserPrompt (Turn 1)"]
        EV1["EventToolUse + EventToolResult"]
        EV2["EventAssistantReply"]
        EV3["EventUserPrompt (Turn 2)"]
        EV4["EventFileEdit + EventAssistantReply"]
    end

    subgraph Canonical["Canonicalization (Strip Machine-Specific Line)"]
        C1["Turn 1: parent='' + canonicalEvents[0..2]"]
        C2["Turn 2: parent=H1 + canonicalEvents[3..4]"]
    end

    subgraph Chain["Deterministic SHA-256 Hash Chain"]
        H1["Turn #1 Hash: H1 = SHA256(parent='', events)"]
        H2["Turn #2 Hash: H2 = SHA256(parent=H1, events)"]
        HEAD["HeadTurnHash = H2 (Stored in session/meta.json)"]
    end

    EV0 --> C1
    EV1 --> C1
    EV2 --> C1
    EV3 --> C2
    EV4 --> C2
    C1 --> H1
    H1 --> C2
    C2 --> H2 --> HEAD
```

### Structural Branch Diffing (`turn.Diff`)

- `turn.Split(session)` begins a new `Turn` at every `EventUserPrompt` (any leading events before the first prompt are grouped into an initial turn so nothing is dropped).
- `turn.ComputeHash(parentHash, events)` strips the runtime-specific `Line` pointer before hashing `{parent, events}` with SHA-256. Two sessions with identical conversation content produce the **exact same `HeadTurnHash`** even across different runtimes or machines.
- `turn.Diff(base, target)` walks both hash chains from index `0` to compute:
  - `CommonPrefix`: number of identical leading turns
  - `DivergenceIndex`: first differing turn index (`-1` when `Identical == true`)
  - `Removed`: turns present only in `base` after divergence
  - `Added`: turns present only in `target` after divergence

---

## 4. Cross-Runtime IR Conversion Pipeline

`internal/domain/install/install.go` and `internal/adapter/types.go` decouple session storage from any individual AI coding agent, enabling **lossless same-runtime restore** and **cross-runtime resume** (e.g. `omp` <-> `claude-code` <-> `codex` <-> `pi`).

```mermaid
flowchart TD
    SRC["Source Native Transcript (e.g. OMP, Claude Code, Codex, Pi, OpenCode)"]
    PARSE["Source Adapter.Parse(raw)"]
    IR["Unified adapter.Session IR (ID, Runtime, Cwd, Title, Model, Events[])"]
    STORE["Git Storage Layout v1 (LOG + VIEW + events/a/b/c/d/<40hex> + session/meta.json)"]

    SRC --> PARSE --> IR --> STORE

    RESUME["aggo resume owner/repo@branch --as <target>"]
    STORE --> RESUME
    RESUME --> CHECK{"sourceRuntime == targetRuntime AND len(raw) > 0?"}

    CHECK -- "Yes (Lossless Fast Path)" --> PASSTHROUGH["Write Native Transcript Verbatim into Target Native Store"]
    CHECK -- "No (Cross-Runtime Path)" --> CAP{"target.Capabilities().CanRender?"}
    CAP -- "Yes" --> RENDER["Target Adapter.Render(Session IR) -> Native Format"]
    CAP -- "No" --> ERR["Error: Target Runtime Cannot Render"]

    RENDER --> WRITE["Target Adapter.Install() -> Native Session Path"]
    PASSTHROUGH --> LAUNCH["Target Adapter.ResumeCommand(id, path, cwd, prompt)"]
    WRITE --> LAUNCH
```

### Unified `EventKind` Taxonomy (`internal/adapter/types.go`)

| `EventKind` | Semantic Role | Included in Cross-Runtime Render |
| :--- | :--- | :---: |
| `user_prompt` | Primary user prompt (starts a new `Turn`) | Yes |
| `user_interjection` | Mid-turn user steering / interjection | Yes |
| `assistant_reply` | Assistant natural-language response | Yes |
| `tool_use` | Non-edit tool invocation (e.g. bash, grep, read, `task` subagent) | Yes |
| `file_edit` | File-mutating tool invocation (`edit`, `write`, `apply_patch`, etc.) | Yes |
| `tool_result` | Output returned by a tool call (incl. `task` subagent summaries & paths) | Yes |
| `compact_summary` | Context compaction or branch summary | Yes |
| `compact_filtered` | Filtered compaction marker | Yes |
| `turn_end` | Turn boundary bookkeeping marker | Skipped |
| `other` | Runtime-specific metadata (e.g. thinking blocks, labels, `session_init`) | Skipped |

---

## 5. CI & Release Pipeline

`.github/workflows/ci.yml` and `.github/workflows/release.yml` enforce race-free tests, CLI/MCP contract smoke tests, zero-`GLIBC_` static cross-compilation across 5 targets, multi-distro Linux container verification, and checksummed GitHub Releases consumed by `scripts/install.sh` and `aggo upgrade --check`.

```mermaid
flowchart LR
    subgraph CI["CI Workflow (.github/workflows/ci.yml)"]
        TRIG_CI["Push / PR to main"]
        TEST["Test Job: go vet + go test -race (34 pkgs, 90.9%+) + CLI & 8-tool MCP smoke"]
        MAT_CI["Build Matrix (5 Targets, CGO_ENABLED=0)"]
        LINK_CI["Verify Arch & Zero-GLIBC (file + objdump -T)"]
        DISTRO_CI["Linux Container Smoke (alpine:3, debian:11, ubuntu:24.04 + QEMU arm64)"]
        TRIG_CI --> TEST
        TRIG_CI --> MAT_CI --> LINK_CI --> DISTRO_CI
    end

    subgraph REL["Release Workflow (.github/workflows/release.yml)"]
        TRIG_REL["Tag v* / agit-v* (or workflow_dispatch)"]
        SRC_REL["Resolve Immutable Commit, Version & Prerelease Flag"]
        MAT_REL["Build 5 Static Targets (-X internal/commands.Version)"]
        VERIFY_REL["Arch / Zero-GLIBC + 3-Distro Container Smoke"]
        PKG["Package aggo-<VERSION>-<target>.tar.gz + SHA256SUMS (5 entries)"]
        PUB["GitHub Release + PATCH prerelease & make_latest"]
        TRIG_REL --> SRC_REL --> MAT_REL --> VERIFY_REL --> PKG --> PUB
    end

    PUB --> INST["scripts/install.sh (SHA256SUMS verified)"]
    PUB --> UPG["aggo upgrade --check (GitHub Releases API)"]
```
