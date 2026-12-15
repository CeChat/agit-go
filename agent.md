# agent.md — Quick Entry Point for AI Agents (`aggo`)

> Looking for the full handbook for **aggo** (`v0.3.3`, `github.com/CeChat/agit-go`)? Read **[`AGENTS.md`](AGENTS.md)** for complete P0 security invariants, Layout v1 & Hub refresh rules, layer rules, exit codes, `--json` contract, MCP tools, `omp` v19.6.1 adapter rules, and extension checklists.

## Quick Commands (`Makefile` & Baseline: `90.9%+`, 34 Packages)

```bash
# Run go vet + race-checked test suite across all 34 packages
make test-race

# Measure white-box statement coverage (baseline: 90.9%+)
make cover

# Run fuzz targets
make fuzz

# Cross-compile static binaries for all 5 release targets
make cross-build

# Build local aggo CLI binary or test a single package
make build
go test -race -v ./internal/adapter/omp/...
```

## Visual Repo Map

```mermaid
flowchart LR
    MAIN["cmd/aggo/main.go"] --> CMD["internal/commands (Cobra CLI)"]
    CMD --> DOM["internal/domain/* (Pure Logic, No Stdout)"]
    CMD --> UI["internal/ui & internal/tui"]
    CMD --> MCP["internal/mcp (Stdio JSON-RPC 2.0)"]
    CMD --> RC["internal/rc (agitd + Supervisor)"]
    DOM --> ADP["internal/adapter/* (16 Runtimes, First-Class OMP v19.6.1)"]
    DOM --> INF["internal/infra (AGIT_HOME, Git, Locks)"]
```

## Critical Guardrails (P0 Security & Architecture)

- **Storage Layout v1 & Integrity (`storage.WriteSession` / `ReadSession`)**: Write Rust AgentGit byte-compatible layout v1 (`session/meta.json` with `layout: "v1"`, `LOG`, `VIEW`, `events/a/b/c/d/<40hex>`, `.gitattributes`, `serde_json`/`ryu` `1e-5` `_object_hash` parity with `agent-git.com`). On read, validate 40-char lowercase hex IDs for v1 and preserve backward-compatible read validation for Rust v0 (`session/log.jsonl`) and legacy Go (`manifest.EventHashes` 64-hex + `RawSHA256`).
- **Hub Auth Persistence & Refresh (`hub.Client`, `infra.Credential`)**: Persist `refresh_token` and `refresh_expires_at` in `~/.agit/credentials.json` (`0600`), proactively refresh via `POST /api/auth/refresh` within 60s of expiry, retry once on HTTP `401` or Git smart-HTTP auth errors with mutex + disk-rotation checks, and redact `Authorization: Bearer` headers from Git error output.
- **Vault Crypto (`privacy`)**: Always bind vault encryption/decryption with `vaultAAD` (`"agit-secret-vault-v1"`) via `DecryptEnvelopeWithAAD`, and enforce the PBKDF2 iteration floor (`minPBKDF2Iterations = 10_000`, default `210_000`).
- **Adapter Safety (all 16 adapters)**: Protect `adapter.Register` / lookups with `sync.RWMutex`, sanitize `sessionID` against path traversal in `Install()`, and guard against `nil` `session` during cross-runtime `Install()`.
- **Push Protection**: Never commit contiguous synthetic secret literals in `*_test.go` or docs; concatenate prefixes/bodies (e.g. `"ghp_" + "abc..."`) so GitHub Push Protection passes.
- **Layering**: `cmd/aggo` -> `internal/commands` -> `internal/domain` -> `internal/adapter` -> `internal/infra`. Zero stdout/stderr writes in `internal/domain/`.
- **OMP (`oh-my-pi` v19.6.1)**: Preserve the 256-byte Title Slot (`v: 1`, `updatedAt`, `pad`), `activeLeafId` off-branch tracking, recursive `<stem>/<AgentId>.jsonl` multi-agent sub-session discovery (`DiscoverSubSessions`), `task` subagent extraction, full message role parsing, and `OMP_PROFILE` > `PI_CODING_AGENT_DIR` > `~/.omp/agent` precedence.
- **Machine-Readable CLI**: Use `aggo --json <cmd>` for structured `cli-output` v2 envelopes and semantic exit codes `0`..`8`.

## Documentation Index

- **[`AGENTS.md`](AGENTS.md)** — Full agent engineering handbook, P0 invariants, Layout v1, Hub refresh & OMP v19.6.1 rules
- **[`README.md`](README.md)** — Project overview, installer, live verification matrix, 16-runtime capability matrix, release contract
- **[`docs/architecture.md`](docs/architecture.md)** — Layered architecture, Storage Layout v1, Hub token refresh, hash chain, IR & CI/Release pipelines
- **[`docs/omp-guide.md`](docs/omp-guide.md)** — First-class `omp` (`oh-my-pi` v19.6.1) integration, multi-agent sub-sessions, hooks, and RC supervision
- **[`docs/commands.md`](docs/commands.md)** — Complete CLI command reference (including `aggo login` auto-refresh & `aggo upgrade --check`), exit codes, and JSON output examples
- **[`docs/privacy-and-rc.md`](docs/privacy-and-rc.md)** — Secret scanning, AES-256-GCM envelopes, and `agitd` RC daemon
