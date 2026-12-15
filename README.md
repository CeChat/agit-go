# agit-go

[![CI](https://github.com/CeChat/agit-go/actions/workflows/ci.yml/badge.svg)](https://github.com/CeChat/agit-go/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)
[![Go Version](https://img.shields.io/badge/Go-1.27.5-00ADD8?logo=go)](go.mod)

**Lossless Git-backed version control, cryptographic provenance, secret scanning, encrypted sharing, cross-runtime resume, MCP server, and Remote Control (`agit rc`) for AI coding agent sessions — with first-class `omp` (`oh-my-pi`) support.**

A clean-room Go rewrite of [Einsia/agent-git](https://github.com/Einsia/agent-git) (`agit`) designed for single-binary distribution across Linux, macOS, and Windows (`CGO_ENABLED=0`).

---

## Architecture at a Glance

```mermaid
flowchart LR
    subgraph Runtimes["16 Supported Runtimes"]
        OMP["OMP (oh-my-pi) ★ First-Class"]
        CORE["Pi · Claude Code · Codex · OpenCode · Gemini CLI"]
        AGY["Antigravity CLI & IDE"]
        EXTRA["Cursor · Claude Desktop · Hermes · OpenClaw · WorkBuddy · Doubao Work · Trae · Trae CN"]
    end

    subgraph IR["Unified Session IR (internal/adapter)"]
        PARSE["Parse / Render / Install"]
        SESSION["adapter.Session (Events, Tool Calls, Compactions)"]
        PARSE <--> SESSION
    end

    subgraph Storage["Git-Backed Storage (internal/domain)"]
        TURNS["Turn Splitter & SHA-256 Hash Chain"]
        CAS["session/events/<sha256>.json + manifest.json + raw.jsonl"]
        SIG["session/meta.json (Ed25519 Signed)"]
        TURNS --> CAS --> SIG
    end

    subgraph Security["Privacy & Security"]
        SCAN["Secret Scanner (13 Rules + Shannon Entropy + Vault)"]
        REDACT["Deterministic Redactor (Secrets, Paths, Emails, IPs)"]
        ENV["WebCrypto AES-256-GCM Envelope"]
        SCAN --> REDACT --> ENV
    end

    subgraph Surfaces["Collaboration & Automation"]
        HUB["AgentGit Hub (clone / push / pull / fetch)"]
        RC["RC Daemon agitd (HTTP + WS + Supervisor + Tunnel)"]
        MCP["MCP Server (agit mcp · Stdio JSON-RPC 2.0)"]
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

## 16-Runtime Capability Matrix

Every runtime implements `adapter.Adapter` (`internal/adapter/types.go`) and registers in `internal/adapter/all/all.go`.

| Runtime ID | Label | Aliases | Discover | Parse | Render | Launch / Resume | Setup (`SKILL.md`) | RC Supervision (`agit rc`) |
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
go build -o agit ./cmd/agit

# Check local $AGIT_HOME, Git binary, Ed25519 key, and 16 registered runtimes
./agit doctor
```

### 2. Install `omp` Skill & Auto-Save Extension Hook

```bash
# Installs SKILL.md and extensions/agit-hook.mjs into your active OMP agent directory
# (honors OMP_PROFILE > PI_CODING_AGENT_DIR > ~/.omp/agent)
./agit setup --runtime omp
```

### 3. Initialize a Repo, Adopt an `omp` Session, and Snapshot Turns

```bash
# Initialize a local session repo and bind the current working directory
./agit init cechat/demo --auto-save

# Discover native OMP sessions on disk
./agit import --from omp

# Adopt a session by ID and record its initial signed commit
./agit import <session-id> --from omp --onto cechat/demo@main -m "initial omp checkpoint"

# Record subsequent turns anytime (or let agit-hook.mjs auto-save on turn_end/agent_end)
./agit commit -m "finished refactoring parser"
```

### 4. Inspect, Fork, Scan, Redact, and Cross-Runtime Resume

```bash
# Browse commit timeline, transcript, and turn-by-turn activity
./agit log cechat/demo@main
./agit show cechat/demo@main --tools
./agit activity cechat/demo@main

# Fork an experimental branch and diff turn chains
./agit fork cechat/demo@main experiment
./agit diff cechat/demo@main experiment

# Scan for leaked credentials (exit code 7 on --fail) and export redacted Markdown
./agit scan cechat/demo@main --fail
./agit export cechat/demo@main --format markdown --redact -o session.md

# Encrypt into a WebCrypto-compatible AES-256-GCM envelope for zero-knowledge sharing
./agit share cechat/demo@main -o shared.enc.json

# Cross-runtime resume: take an OMP session into Claude Code, or bring any session into OMP
./agit resume cechat/demo@main --as claude-code
./agit resume cechat/demo@main --as omp --prompt "Continue from the failing test"
```

---

## Documentation Guides

| Guide | What You'll Find |
| :--- | :--- |
| **[`docs/architecture.md`](docs/architecture.md)** | Layered package architecture, content-addressed Git storage (`session/meta.json`, Ed25519 signing, `events/`), SHA-256 turn hash chain, and cross-runtime IR conversion pipeline. |
| **[`docs/omp-guide.md`](docs/omp-guide.md)** | Deep dive into `omp` (`oh-my-pi`): `OMP_PROFILE` resolution, 256-byte `title` slot + `id`/`parentId` tree reconstruction, `agit-hook.mjs` auto-save lifecycle, and `agit rc` supervision. |
| **[`docs/commands.md`](docs/commands.md)** | Complete CLI command reference across all 7 command groups, global flags, semantic exit codes (`0`..`8`), and `--json` envelope examples. |
| **[`docs/privacy-and-rc.md`](docs/privacy-and-rc.md)** | Secret scanner + Shannon entropy + encrypted vault + redactor + fail-closed policy pipeline, WebCrypto AES-256-GCM envelope format, and `agitd` RC daemon + `PermissionMode` strictness ladder. |
| **[`AGENTS.md`](AGENTS.md)** | Authoritative handbook for AI coding agents working on or with `agit-go` (invariants, MCP tools, CI matrix, extension checklists). |
| **[`agent.md`](agent.md)** | Concise quick-start entry point for AI agents pointing into `AGENTS.md`. |

---

## Development & Testing

```bash
go vet ./...
go test -race -count=1 ./...
```

Licensed under the [MIT License](LICENSE).
