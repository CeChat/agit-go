# aggo

[![CI](https://github.com/CeChat/agit-go/actions/workflows/ci.yml/badge.svg)](https://github.com/CeChat/agit-go/actions/workflows/ci.yml)
[![Release](https://img.shields.io/badge/release-v0.3.5-blue)](https://github.com/CeChat/agit-go/releases/tag/v0.3.5)
[![Pure Go](https://img.shields.io/badge/Go-CGO__ENABLED%3D0-00ADD8?logo=go)](go.mod)
[![Layout v1](https://img.shields.io/badge/Storage-Layout%20v1%20Verified-brightgreen)](docs/architecture.md)
[![White-box Coverage](https://img.shields.io/badge/coverage-88%25%2B-brightgreen)](AGENTS.md)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

**Git-native version control, cryptographic provenance, fail-closed privacy, and cross-runtime resume for AI coding agent sessions — compiled into a single static Go binary (`CGO_ENABLED=0`).**

`aggo` (`github.com/CeChat/agit-go`) is a clean-room Go implementation of [Einsia/agent-git](https://github.com/Einsia/agent-git) with byte-identical **Storage Layout v1** compatibility on [`agent-git.com`](https://agent-git.com), first-class **`omp` (`oh-my-pi` v19.6.1)** multi-agent support, zero-CGO **OpenCode (`opencode.db`)** discovery, an **8-tool MCP server**, and a **Remote Control (`aggo rc`)** supervisor daemon.

---

## How aggo Works

Every local agent transcript is parsed into a unified Session IR, canonicalized with Rust `serde_json`/`ryu-rs` float parity, checked by a fail-closed privacy pipeline, and committed into a standard Git Layout v1 repository that pushes cleanly to `agent-git.com` or resumes into any other supported runtime.

```mermaid
flowchart LR
    subgraph Runtimes["Local Agent Runtimes (16 Supported)"]
        OMP["OMP (oh-my-pi v19.6.1 multi-agent)"]
        PI["Pi (shared-env disambiguated)"]
        CDX["Codex CLI"]
        OC["OpenCode (opencode.db)"]
        CC["Claude Code"]
        GEM["Gemini CLI"]
        MORE["Antigravity & 9 More Runtimes"]
    end

    subgraph Core["aggo Core Engine (CGO_ENABLED=0)"]
        ADP["Runtime Adapters & Unified Session IR"]
        CAN["Canonicalizer (serde_json / ryu-rs parity)"]
        PRIV["Fail-Closed Privacy Scanner, Redactor & Ed25519 Signer"]
        ADP --> CAN --> PRIV
    end

    subgraph Repo["Git Layout v1 Repository"]
        META["session/meta.json (layout: v1, signed)"]
        SHARD["LOG + VIEW + events/a/b/c/d/40hex"]
        META --- SHARD
    end

    subgraph Surfaces["Hub, Resume & Automation"]
        HUB["agent-git.com Hub (Auto-Refresh OAuth)"]
        RES["Cross-Runtime Resume (aggo resume --as)"]
        MCP["MCP Server (8 Tools) & RC Daemon (agitd)"]
    end

    OMP --> ADP
    PI --> ADP
    CDX --> ADP
    OC --> ADP
    CC --> ADP
    GEM --> ADP
    MORE --> ADP

    PRIV --> META
    META --> HUB
    SHARD --> RES
    SHARD --> MCP
    OMP -. "Supervised RPC" .-> MCP
```

---

## 60-Second Quickstart

### 1. Install `aggo` v0.3.5

Install the verified static binary from GitHub Releases (Linux & macOS, checks `SHA256SUMS`), or install directly with Go:

```bash
# Option A: One-line static release installer (Linux & macOS)
curl -fsSL https://raw.githubusercontent.com/CeChat/agit-go/main/scripts/install.sh | sh

# Option B: Go install (pinned to v0.3.5)
go install github.com/CeChat/agit-go/cmd/aggo@v0.3.5

# Verify your local environment, Ed25519 key, and 16 registered runtimes
aggo doctor
```

> Prefer building from source? Run `git clone https://github.com/CeChat/agit-go.git && cd agit-go && make build`. Check for newer releases anytime with `aggo upgrade --check`.

### 2. Sign in to AgentGit Hub

Authenticate once via OAuth device flow. `aggo login` stores a 30-day rolling `refresh_token` in `~/.agit/credentials.json` (`0600`) and automatically refreshes access tokens before expiry:

```bash
aggo login
aggo whoami --check
```

### 3. Initialize a Repo, Adopt a Session, and Commit Turns

```bash
# Optional: install the OMP skill and automatic turn-end save hook
aggo setup --runtime omp

# Bind the current workspace to a session repository
aggo init yourname/demo --auto-save

# Discover local sessions (works with omp, pi, codex, opencode, claude-code, etc.)
aggo import --from omp

# Adopt a session by ID and record its initial signed Layout v1 commit
aggo import <session-id> --from omp --onto yourname/demo@main -m "initial checkpoint"

# Record follow-up snapshots anytime (or let agit-hook.mjs auto-save on turn_end)
aggo commit -m "refactor parser and add round-trip tests"
```

### 4. Branch, Diff, and Resume Across Runtimes

```bash
# Create an experimental branch (or fork from a specific ref) and diff turn chains
aggo branch yourname/demo experiment
aggo diff yourname/demo@main experiment

# Inspect commit history and tool calls
aggo log yourname/demo@main
aggo show yourname/demo@main --tools

# Cross-runtime resume: continue an OMP session in Claude Code, or vice versa
aggo resume yourname/demo@main --as claude-code
aggo resume yourname/demo@main --as omp --prompt "Continue from the failing test"
```

### 5. Scan for Secrets and Push to `agent-git.com`

```bash
# Fail-closed secret scan (exits with code 7 on findings)
aggo scan yourname/demo@main --fail

# Push Layout v1 history and provenance to AgentGit Hub
aggo push yourname/demo@main

# Optional: export an encrypted WebCrypto AES-256-GCM bundle for zero-knowledge sharing
aggo share yourname/demo@main -o shared.enc.json
```

---

## Supported Runtimes & Live Verification Matrix

All 16 runtimes implement `adapter.Adapter` (`internal/adapter/types.go`) and register in `internal/adapter/all/all.go`. Four primary runtimes have been verified live end-to-end (discovery, Layout v1 `_object_hash` provenance, and Hub push) against `https://agent-git.com`.

| Runtime | ID / Aliases | Live Hub Verified | Discover / Parse / Render | Resume (`--as`) | Setup (`SKILL.md`) | RC Supervision (`aggo rc`) | Highlights |
| :--- | :--- | :---: | :---: | :---: | :---: | :---: | :--- |
| **OMP (`oh-my-pi`) ★** | `omp` (`oh-my-pi`) | **Verified** | Yes | Yes (`omp --session`) | **Yes + `agit-hook.mjs`** | **Yes** (`--mode rpc`, steer) | First-class v19.6.1 multi-agent parent + parallel `task` subagent discovery, 256-byte Title Slot, `activeLeafId` |
| **Pi** | `pi` | **Verified** | Yes | Yes (`pi --session`) | Yes | Yes (`--mode rpc`, steer) | Branching JSONL, shared-env OMP/Pi disambiguation, FIFO `toolCallId` pairing |
| **Codex CLI** | `codex` (`cx`, `chatgpt`, `chatgpt-app`, `chatgpt-desktop`, `codex-app`) | **Verified** | Yes | Yes (`codex resume`) | Yes | Yes (`app-server`, steer) | Multi-turn agentic sessions, tool calls, high-precision float parity |
| **OpenCode** | `opencode` | **Verified** | Yes | Yes (`opencode`) | Yes | Yes (`run --format json`) | Zero-CGO SQLite (`opencode.db`) discovery & export, `reasoning` blocks, tool error parsing |
| **Claude Code** | `claude-code` (`claude`, `cc`) | — | Yes | Yes (`claude --resume`) | Yes | Yes (`stream-json`, steer) | Full session transcript, tool blocks, and cross-runtime resume |
| **Gemini CLI** | `gemini-cli` (`gemini`) | — | Yes | Yes (`gemini --resume`) | Yes | — | Native session discovery, rendering, and resume |
| **Antigravity CLI** | `antigravity-cli` (`agy`) | — | Yes | Yes (`agy --resume`) | Yes | Yes (`chat --json`) | CLI session lifecycle + supervised RC execution |
| **Antigravity IDE** | `antigravity-ide` (`antigravity`, `antigravity-app`) | — | Yes | — | Yes | — | IDE workspace transcript parsing & archiving |
| **Cursor** | `cursor` | — | Yes | — | Yes | — | Native transcript discovery and archiving |
| **Hermes** | `hermes` (`hermes-agent`) | — | Yes | Yes (`hermes --resume`) | — | — | Native transcript parsing and resume |
| **OpenClaw** | `openclaw` | — | Yes | Yes (`openclaw --session`) | Yes | — | Native transcript parsing, setup, and resume |
| **WorkBuddy** | `workbuddy` (`workbuddy-ai`) | — | Yes | Yes (`workbuddy --resume`) | Yes | — | Native transcript parsing, setup, and resume |
| **Claude Desktop** | `claude-desktop` (`claude-app`) | — | Yes | — | — | — | Desktop transcript import & export |
| **Doubao Work** | `doubao-work` (`doubao`) | — | Yes | — | — | — | Transcript import & export |
| **Trae / Trae CN** | `trae`, `trae-cn` | — | Yes | — | — | — | Transcript import & export |

---

## Key Engineering Highlights

- **Storage Layout v1 & `ryu-rs` / `serde_json` `_object_hash` Parity**: Natively writes Rust AgentGit Layout v1 (`session/meta.json` with `layout: "v1"` and `session: "agit-<40hex>"`, root `LOG`, `VIEW`, `.gitattributes`, and sharded `events/a/b/c/d/<40hex>` canonical `WireEnvelope` objects). `CanonicalizeJSON` matches Rust `serde_json`/`ryu-rs` float formatting down to the `1e-5` fixed-point threshold so provenance hashes verify byte-for-byte on `agent-git.com`, while preserving read compatibility with v0 (`session/log.jsonl`) and legacy Go (`session/manifest.json`) repos.
- **First-Class `omp` v19.6.1 Multi-Agent & Zero-CGO OpenCode Support**: Extracts parallel `task` subagent outputs and artifact/patch/session paths, recursively discovers nested `<stem>/<AgentId>.jsonl` child sessions, preserves `activeLeafId` across off-branch entries, writes CJK-safe 256-byte Title Slots (`v: 1`), and disambiguates OMP vs. Pi under shared `PI_CODING_AGENT_DIR` environments. OpenCode sessions are read directly from `~/.local/share/opencode/opencode.db` without CGO or external SQLite drivers.
- **Persistent Hub Auth & Automatic Token Refresh**: `aggo login` polls the OAuth device flow and persists `refresh_token` and `refresh_expires_at` in `~/.agit/credentials.json` (`0600`). Hub API and Git smart-HTTP calls proactively refresh tokens within 60 seconds of expiry via `POST /api/auth/refresh`, automatically retry once on HTTP `401` or Git auth failures under mutex and disk-rotation protection, and redact `Authorization: Bearer` headers from error output.
- **Fail-Closed Privacy, Secret Vault & Ed25519 Signing**: Combines a 13-rule + Shannon entropy secret scanner (`aggo scan --fail` exits with semantic code `7`), deterministic redaction (secrets, local paths, emails, IPs), an encrypted local vault (`aggo secrets`), WebCrypto-compatible AES-256-GCM encrypted sharing envelopes (`aggo share`), and Ed25519-signed commit provenance.
- **8-Tool MCP Server & Remote Control (`aggo rc`)**: Run `aggo mcp` for a JSON-RPC 2.0 stdio MCP server exposing `agit_status`, `agit_discover`, `agit_log`, `agit_show`, `agit_search`, `agit_context`, `agit_diff`, and `agit_scan`. Run `aggo rc start` to launch `agitd` — an HTTP + WebSocket supervisor daemon with live steering, capability reporting, and tunnel support across 6 supervised runtimes.
- **Zero-CGO Static Releases & Multi-Distro Verification**: Every tagged release compiles stripped static binaries (`CGO_ENABLED=0`, 4 direct Go dependencies) across 5 targets (`linux/amd64`, `linux/arm64`, `darwin/amd64`, `darwin/arm64`, `windows/amd64`) with `SHA256SUMS`. CI asserts zero `GLIBC_` dynamic symbol dependencies via `objdump -T` (amd64) and zero dynamic `NEEDED` entries via `readelf -d` (arm64), and executes container smoke tests on `alpine:3`, `debian:11`, and `ubuntu:24.04` (including QEMU `linux/arm64`).

---

## Documentation Map

| Document | Purpose |
| :--- | :--- |
| **[`docs/architecture.md`](docs/architecture.md)** | Layered package design, Storage Layout v1, `serde_json`/`ryu-rs` `_object_hash` canonicalization, Hub rolling refresh, SHA-256 turn chains, and cross-runtime IR pipeline. |
| **[`docs/commands.md`](docs/commands.md)** | Complete CLI reference across all command groups, global flags (`--json`, `--yes`, `--quiet`, `--tui`), semantic exit codes (`0`–`8`), and JSON output envelopes. |
| **[`docs/omp-guide.md`](docs/omp-guide.md)** | Deep dive into `omp` (`oh-my-pi` v19.6.1): `OMP_PROFILE` & CWD bucket encoding, 256-byte Title Slot, `activeLeafId`, parallel `task` subagents, `agit-hook.mjs`, and `aggo rc` supervision. |
| **[`docs/privacy-and-rc.md`](docs/privacy-and-rc.md)** | Secret scanner, Shannon entropy, encrypted vault, deterministic redactor, fail-closed policy pipeline, WebCrypto AES-256-GCM envelopes, and `agitd` RC daemon + `PermissionMode`. |
| **[`agent.md`](agent.md)** | AI Agent Operating Manual — concise quick-start entry point for coding agents using `aggo`. |
| **[`AGENTS.md`](AGENTS.md)** | Multi-Agent Engineering Playbook — P0 security invariants, Layout v1 & Hub refresh rules, MCP tools, OMP v19.6.1 invariants, and contributor checklists. |
| **[`CHANGELOG.md`](CHANGELOG.md)** | Full release history from `v0.3.0` through `v0.3.5`. |

---

## Development & Testing

Baseline quality: **88%+ white-box test coverage** across **34 packages** under `-race`.

```bash
make test-race    # go vet ./... && go test -race -count=1 ./...
make cover        # White-box coverage profile across all 34 packages
make fuzz         # Run fuzz targets
make cross-build  # Build static CGO_ENABLED=0 binaries for all 5 release targets
```

Licensed under the [MIT License](LICENSE).
