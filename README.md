# aggo

[![CI](https://github.com/CeChat/agit-go/actions/workflows/ci.yml/badge.svg)](https://github.com/CeChat/agit-go/actions/workflows/ci.yml)
[![Go Version](https://img.shields.io/badge/Go-1.24%2B-00ADD8?logo=go)](go.mod)
[![White-box Coverage](https://img.shields.io/badge/coverage-90.9%25-brightgreen)](AGENTS.md)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

**Lossless Git-backed version control, cryptographic provenance, secret scanning, encrypted sharing, cross-runtime resume, MCP server, and Remote Control (`aggo rc`) for AI coding agent sessions — with first-class `omp` (`oh-my-pi` v19.6.1) support.**

**aggo** is the clean-room Go implementation of [Einsia/agent-git](https://github.com/Einsia/agent-git) (Agent-Git), hosted at `github.com/CeChat/agit-go` and designed for single-binary distribution across Linux, macOS, and Windows (`CGO_ENABLED=0`).

---

## Installation

### One-Line Installer (Linux & macOS)

Downloads the matching static release archive, verifies its checksum against `SHA256SUMS`, and installs `aggo` onto your `PATH`:

```bash
curl -fsSL https://raw.githubusercontent.com/CeChat/agit-go/main/scripts/install.sh | sh
```

### Go Install

```bash
go install github.com/CeChat/agit-go/cmd/aggo@latest
# Or pin a specific release:
go install github.com/CeChat/agit-go/cmd/aggo@v0.3.3
```

### Build from Source (`Makefile`)

```bash
git clone https://github.com/CeChat/agit-go.git
cd agit-go
make build
```

Verify your installation and check for newer releases anytime:

```bash
aggo doctor
aggo upgrade --check
```

---

## Architecture at a Glance

```mermaid
flowchart LR
    subgraph Runtimes["16 Supported Runtimes"]
        OMP["OMP (oh-my-pi v19.6.1) ★ First-Class"]
        CORE["Pi · Claude Code · Codex · OpenCode · Gemini CLI"]
        AGY["Antigravity CLI & IDE"]
        EXTRA["Cursor · Claude Desktop · Hermes · OpenClaw · WorkBuddy · Doubao Work · Trae · Trae CN"]
    end

    subgraph IR["Unified Session IR (internal/adapter)"]
        PARSE["Parse / Render / Install"]
        SESSION["adapter.Session (Events, Tool Calls, Subagents, Compactions)"]
        PARSE <--> SESSION
    end

    subgraph Storage["Git-Backed Storage Layout v1 (internal/domain)"]
        TURNS["Turn Splitter & SHA-256 Hash Chain"]
        CAS["LOG + VIEW + events/a/b/c/d/<40hex> + .gitattributes (serde_json/ryu _object_hash)"]
        SIG["session/meta.json (layout: v1, Ed25519 Signed)"]
        TURNS --> CAS --> SIG
    end

    subgraph Security["Privacy & Security"]
        SCAN["Secret Scanner (13 Rules + Shannon Entropy + Vault)"]
        REDACT["Deterministic Redactor (Secrets, Paths, Emails, IPs)"]
        ENV["WebCrypto AES-256-GCM Envelope"]
        SCAN --> REDACT --> ENV
    end

    subgraph Surfaces["Collaboration & Automation"]
        HUB["AgentGit Hub (clone / push / pull / fetch · auto-refresh OAuth)"]
        RC["RC Daemon agitd (HTTP + WS + Supervisor + Tunnel)"]
        MCP["MCP Server (aggo mcp · Stdio JSON-RPC 2.0)"]
    end

    OMP --> PARSE
    CORE --> PARSE
    AGY --> PARSE
    EXTRA --> PARSE
    SESSION --> TURNS
    SESSION --> SCAN
    SIG --> HUB
    OMP -. "Supervised RPC" .-> RC
    CORE -. "Supervised RPC" .-> RC
    SIG --> MCP
```

---

## Key `v0.3.3` Capabilities & Live Verification

- **Storage Layout v1 (`agent-git.com` Byte-Compatible)**: `aggo` natively writes Rust AgentGit storage layout v1 — `session/meta.json` (`layout: "v1"`, `line`, `kind`, `session: "agit-<40hex>"`), root `LOG`, `VIEW`, `.gitattributes`, and sharded `events/a/b/c/d/<40hex>` canonical `WireEnvelope` objects with `serde_json`/`ryu` (`1e-5` fixed-point threshold) `_object_hash` parity — while preserving backward-compatible reads for Rust v0 (`session/log.jsonl`) and legacy Go (`session/manifest.json`) repositories.
- **Persistent Hub Login & Automatic Token Refresh**: `aggo login` completes OAuth device-code polling and persists `refresh_token` and `refresh_expires_at` in `~/.agit/credentials.json` (`0600`). Subsequent Hub API and Git smart-HTTP calls proactively refresh tokens within 60 seconds of expiry via `POST /api/auth/refresh`, and automatically rotate and retry once on HTTP `401` or Git auth failures (with mutex and disk-rotation protection).
- **OMP v19.6.1 Multi-Agent & Full Task Support**: Extracts parallel `task` subagent results and artifact/patch/session paths, recursively discovers nested `<stem>/<AgentId>.jsonl` child sessions via `DiscoverSubSessions()`, tracks `activeLeafId` across off-branch entries, writes the 256-byte Title Slot (`v: 1`, `updatedAt`, `pad`), and parses full message roles (`bashExecution`, `pythonExecution`, `branchSummary`, `compactionSummary`, `fileMention`, `/tan` custom messages, `steering: true` interjections, `redactedThinking`, `anthropicServerTool`, and multimodal blocks).

### Live End-to-End Verification Matrix (`https://agent-git.com`)

The following runtimes have been verified live end-to-end (import, Layout v1 provenance `_object_hash` verification, and Hub push) against `https://agent-git.com`:

| Runtime | Scope Verified Live | Import | Layout v1 Push & Provenance |
| :--- | :--- | :---: | :---: |
| **Codex CLI** (`codex`) | Multi-turn agentic sessions & tool calls | Verified | Verified |
| **OMP CLI** (`omp`) | v19.6.1 multi-agent parent + parallel `task` subagent child sessions | Verified | Verified |
| **Pi CLI** (`pi`) | Branching JSONL sessions & high-precision cost/timing floats | Verified | Verified |
| **OpenCode CLI** (`opencode`) | Exported JSON transcripts (`info` metadata + turns) | Verified | Verified |

---

## 16-Runtime Capability Matrix

Every runtime implements `adapter.Adapter` (`internal/adapter/types.go`) and registers in `internal/adapter/all/all.go`.

| Runtime ID | Label | Aliases | Discover | Parse | Render | Launch / Resume | Setup (`SKILL.md`) | RC Supervision (`aggo rc`) |
| :--- | :--- | :--- | :---: | :---: | :---: | :---: | :---: | :---: |
| **`omp`** ★ | **OMP (`oh-my-pi`)** | `oh-my-pi` | Yes | Yes | Yes | Yes (`omp --session`) | **Yes (+ `agit-hook.mjs`)** | **Yes** (`--mode rpc`, steer) |
| `pi` | Pi | — | Yes | Yes | Yes | Yes (`pi --session`) | Yes | Yes (`--mode rpc`, steer) |
| `claude-code` | Claude Code | `claude`, `cc` | Yes | Yes | Yes | Yes (`claude --resume`) | Yes | Yes (`stream-json`, steer) |
| `codex` | Codex | `cx`, `chatgpt-desktop`, `chatgpt`, `chatgpt-app`, `codex-app` | Yes | Yes | Yes | Yes (`codex resume`) | Yes | Yes (`app-server`, steer) |
| `opencode` | OpenCode | — | Yes | Yes | Yes | Yes (`opencode`) | Yes | Yes (`run --format json`) |
| `gemini-cli` | Gemini CLI | `gemini` | Yes | Yes | Yes | Yes (`gemini --resume`) | Yes | — |
| `antigravity-cli` | Antigravity CLI | `agy` | Yes | Yes | Yes | Yes (`agy --resume`) | Yes | Yes (`chat --json`) |
| `antigravity-ide` | Antigravity IDE | `antigravity`, `antigravity-app` | Yes | Yes | Yes | — | Yes | — |
| `cursor` | Cursor | — | Yes | Yes | Yes | — | Yes | — |
| `claude-desktop` | Claude Desktop | `claude-app` | Yes | Yes | Yes | — | — | — |
| `hermes` | Hermes | `hermes-agent` | Yes | Yes | Yes | Yes (`hermes --resume`) | Yes | — |
| `openclaw` | OpenClaw | — | Yes | Yes | Yes | Yes (`openclaw --session`) | Yes | — |
| `workbuddy` | WorkBuddy | `workbuddy-ai` | Yes | Yes | Yes | Yes (`workbuddy --resume`) | Yes | — |
| `doubao-work` | Doubao Work | `doubao` | Yes | Yes | Yes | — | — | — |
| `trae` | Trae | — | Yes | Yes | Yes | — | — | — |
| `trae-cn` | Trae CN | — | Yes | Yes | Yes | — | — | — |

---

## Quick Start with `omp` (`oh-my-pi`)

### 1. Build & Verify Environment

```bash
make build

# Check local $AGIT_HOME (~/.agit), Git binary, Ed25519 key, and 16 registered runtimes
./aggo doctor
```

### 2. Install `omp` Skill & Auto-Save Extension Hook

```bash
# Installs SKILL.md and extensions/agit-hook.mjs into your active OMP agent directory
# (honors OMP_PROFILE > PI_CODING_AGENT_DIR > ~/.omp/agent)
./aggo setup --runtime omp
```

### 3. Initialize a Repo, Adopt an `omp` Session, and Snapshot Turns

```bash
# Initialize a local session repo and bind the current working directory
./aggo init cechat/demo --auto-save

# Discover native OMP sessions (including nested multi-agent sub-sessions) on disk
./aggo import --from omp

# Adopt a session by ID and record its initial signed commit
./aggo import <session-id> --from omp --onto cechat/demo@main -m "initial omp checkpoint"

# Record subsequent turns anytime (or let agit-hook.mjs auto-save on turn_end/agent_end)
./aggo commit -m "finished refactoring parser"
```

### 4. Inspect, Fork, Scan, Redact, Push, and Cross-Runtime Resume

```bash
# Browse commit timeline, transcript, and turn-by-turn activity
./aggo log cechat/demo@main
./aggo show cechat/demo@main --tools
./aggo activity cechat/demo@main

# Fork an experimental branch and diff turn chains
./aggo fork cechat/demo@main experiment
./aggo diff cechat/demo@main experiment

# Scan for leaked credentials (exit code 7 on --fail) and export redacted Markdown
./aggo scan cechat/demo@main --fail
./aggo export cechat/demo@main --format markdown --redact -o session.md

# Sign in to AgentGit Hub (persists refresh_token for automatic rolling renewal) and push
./aggo login
./aggo push cechat/demo@main

# Encrypt into a WebCrypto-compatible AES-256-GCM envelope for zero-knowledge sharing
./aggo share cechat/demo@main -o shared.enc.json

# Cross-runtime resume: take an OMP session into Claude Code, or bring any session into OMP
./aggo resume cechat/demo@main --as claude-code
./aggo resume cechat/demo@main --as omp --prompt "Continue from the failing test"
```

---

## Release Artifact Contract & Multi-Distro Verification

Tagged releases (`v*` or `agit-v*`) run `.github/workflows/release.yml`, compiling stripped static binaries (`CGO_ENABLED=0`, `-trimpath -ldflags="-s -w -X github.com/CeChat/agit-go/internal/commands.Version=<VERSION>"`) across 5 targets and publishing 5 archives plus a verified `SHA256SUMS` manifest:

| Target Triple | `GOOS` / `GOARCH` | Archive Artifact | Binary Inside Archive |
| :--- | :--- | :--- | :--- |
| `x86_64-unknown-linux-musl` | `linux/amd64` | `aggo-<VERSION>-x86_64-unknown-linux-musl.tar.gz` | `aggo` |
| `aarch64-unknown-linux-musl` | `linux/arm64` | `aggo-<VERSION>-aarch64-unknown-linux-musl.tar.gz` | `aggo` |
| `x86_64-apple-darwin` | `darwin/amd64` | `aggo-<VERSION>-x86_64-apple-darwin.tar.gz` | `aggo` |
| `aarch64-apple-darwin` | `darwin/arm64` | `aggo-<VERSION>-aarch64-apple-darwin.tar.gz` | `aggo` |
| `x86_64-pc-windows-msvc` | `windows/amd64` | `aggo-<VERSION>-x86_64-pc-windows-msvc.tar.gz` | `aggo.exe` |
| Checksums | All 5 archives | `SHA256SUMS` | — |

Every CI and Release run validates:
- **Architecture & static linkage**: `file` confirms target arch/binary format, and `objdump -T` asserts zero `GLIBC_` dynamic symbol dependencies on Linux builds.
- **Multi-distro container smoke tests**: Both `linux/amd64` and `linux/arm64` (via QEMU) static binaries are executed inside `alpine:3`, `debian:11`, and `ubuntu:24.04` containers (`aggo --version` and `aggo --json doctor`).

---

## Documentation Guides

| Guide | What You'll Find |
| :--- | :--- |
| **[`docs/architecture.md`](docs/architecture.md)** | Layered package architecture, Storage Layout v1 (`session/meta.json`, `LOG`, `VIEW`, `events/a/b/c/d/<40hex>`, `.gitattributes`, `serde_json`/`ryu` `_object_hash` parity), Hub rolling token refresh, SHA-256 turn hash chain, cross-runtime IR pipeline, and CI/Release pipeline. |
| **[`docs/omp-guide.md`](docs/omp-guide.md)** | Deep dive into `omp` (`oh-my-pi` v19.6.1): `OMP_PROFILE` & CWD bucket encoding, 256-byte `title` slot (`v: 1`), `activeLeafId` off-branch tracking, parallel `task` subagent & recursive `<stem>/<AgentId>.jsonl` discovery, full message roles, `agit-hook.mjs` auto-save lifecycle, and `aggo rc` supervision. |
| **[`docs/commands.md`](docs/commands.md)** | Complete CLI command reference across all 7 command groups (including `aggo login` auto-refresh and `aggo upgrade --check`), global flags, semantic exit codes (`0`..`8`), and `--json` envelope examples. |
| **[`docs/privacy-and-rc.md`](docs/privacy-and-rc.md)** | Secret scanner + Shannon entropy + encrypted vault + redactor + fail-closed policy pipeline, WebCrypto AES-256-GCM envelope format, and `agitd` RC daemon + `PermissionMode` strictness ladder. |
| **[`AGENTS.md`](AGENTS.md)** | Authoritative handbook for AI coding agents working on or with `aggo` (`github.com/CeChat/agit-go`) — P0 security invariants, Layout v1 & Hub refresh rules, `Makefile` targets, MCP tools, OMP v19.6.1 invariants, and extension checklists. |
| **[`agent.md`](agent.md)** | Concise quick-start entry point for AI agents pointing into `AGENTS.md`. |

---

## Development & Testing

Current baseline: **90.9% white-box test coverage** across **34 packages** under `-race`.

```bash
make test-race    # go vet ./... && go test -race -count=1 ./...
make cover        # Run white-box coverage profile across all 34 packages
make fuzz         # Run fuzz targets
make cross-build  # Cross-compile static binaries for all 5 release targets
```

Licensed under the [MIT License](LICENSE).
