# agit-go

[![CI](https://github.com/CeChat/agit-go/actions/workflows/ci.yml/badge.svg)](https://github.com/CeChat/agit-go/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

Go rewrite of [Einsia/agent-git](https://github.com/Einsia/agent-git) (`agit`) with **first-class `omp` (`oh-my-pi`) support** — lossless Git-backed version control, secret scanning, encrypted sharing, cross-runtime resume, MCP server, and Remote Control (`agit rc`) for AI coding agent sessions.

## Features

- **16 Runtime Adapters (with first-class `omp` / `oh-my-pi`)**:
  - `omp` (`oh-my-pi`): `~/.omp/agent`, `OMP_PROFILE` (`~/.omp/profiles/<name>/agent`), `PI_CODING_AGENT_DIR` / `OMP_SESSION_DIR`, modern 256-byte fixed-width `type: "title"` header slot + legacy `type: "session"` JSONL, `id`/`parentId` tree reconstruction, lossless native install & cross-runtime IR rendering, `agit setup --runtime omp` (installs `SKILL.md` and `extensions/agit-hook.mjs`), and `agit rc` supervision.
  - `pi`, `claude-code` (`claude`, `cc`), `codex` (`cx`), `opencode`, `gemini-cli` (`gemini`), `antigravity-cli` (`agy`), `antigravity-ide`, `cursor`, `claude-desktop`, `hermes`, `openclaw`, `workbuddy`, `doubao-work`, `trae`, `trae-cn`.
- **Git-Backed Version Control**: `init`, `import`, `commit`, `status`, `branch`, `tag`, `log`, `show`, `diff`, `fork`, `merge`, `cherry-pick`, `revert`, `worktree`, `remote`, `clone`, `push`, `pull`, `fetch`.
- **Cryptographic Provenance & Privacy**:
  - Per-machine Ed25519 signing for `session/meta.json`.
  - High-speed secret scanner (`agit scan`) with provider rules + Shannon entropy + custom encrypted local vault (`agit secrets`).
  - Deterministic content redaction (`agit export --redact`) and WebCrypto-compatible AES-256-GCM encrypted sharing envelopes (`agit share`).
- **Cross-Runtime Resume**: Adopt a session from `omp` and resume it in `claude-code` or `codex` — or vice versa (`agit resume owner/repo@branch --as omp`).
- **Remote Control (`agit rc`) & MCP Server (`agit mcp`)**:
  - Local HTTP/WebSocket RPC daemon (`agit rc start`) with harness supervision (including `omp`) and permission guardrails.
  - Stdio JSON-RPC 2.0 MCP server (`agit mcp`).

## Quick Start

```bash
go build -o agit ./cmd/agit

# Configure OMP skill & auto-save extension hook
./agit setup --runtime omp

# Initialize a local session repo and bind the current directory
./agit init cechat/demo

# Discover and import an OMP session
./agit import --from omp
./agit import <session-id> --from omp --onto cechat/demo@main

# Inspect, scan, export, and cross-runtime resume
./agit log cechat/demo@main
./agit show cechat/demo@main
./agit scan cechat/demo@main
./agit export cechat/demo@main --format markdown --redact
./agit resume cechat/demo@main --as claude-code
./agit resume cechat/demo@main --as omp
```

## Development & Testing

```bash
go vet ./...
go test -race -count=1 ./...
```
