# agent.md — Quick Entry Point for AI Agents (`aggo`)

> Looking for the full handbook for **aggo** (`github.com/CeChat/agit-go`)? Read **[`AGENTS.md`](AGENTS.md)** for complete P0 security invariants, layer rules, exit codes, `--json` contract, MCP tools, `omp` adapter rules, and extension checklists.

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
    DOM --> ADP["internal/adapter/* (16 Runtimes, First-Class OMP)"]
    DOM --> INF["internal/infra (AGIT_HOME, Git, Locks)"]
```

## Critical Guardrails (P0 Security & Architecture)

- **Storage Integrity (`storage.ReadSession`)**: Enforce 64-char lowercase hex validation on every event hash in `manifest.EventHashes` + re-hash verification, and verify `RawSHA256` against `session/raw.jsonl`.
- **Vault Crypto (`privacy`)**: Always bind vault encryption/decryption with `vaultAAD` (`"agit-secret-vault-v1"`) via `DecryptEnvelopeWithAAD`, and enforce the PBKDF2 iteration floor (`minPBKDF2Iterations = 10_000`, default `210_000`).
- **Adapter Safety (all 16 adapters)**: Protect `adapter.Register` / lookups with `sync.RWMutex`, sanitize `sessionID` against path traversal in `Install()`, and guard against `nil` `session` during cross-runtime `Install()`.
- **Push Protection**: Never commit contiguous synthetic secret literals in `*_test.go` or docs; concatenate prefixes/bodies (e.g. `"ghp_" + "abc..."`) so GitHub Push Protection passes.
- **Layering**: `cmd/aggo` -> `internal/commands` -> `internal/domain` -> `internal/adapter` -> `internal/infra`. Zero stdout/stderr writes in `internal/domain/`.
- **OMP (`oh-my-pi`)**: Preserve the exact 256-byte `title` slot (`TitleSlotBytes = 256`), `id`/`parentId` tree reconstruction, and `OMP_PROFILE` > `PI_CODING_AGENT_DIR` > `~/.omp/agent` precedence.
- **Machine-Readable CLI**: Use `aggo --json <cmd>` for structured `cli-output` v2 envelopes and semantic exit codes `0`..`8`.

## Documentation Index

- **[`AGENTS.md`](AGENTS.md)** — Full agent engineering handbook, P0 invariants & extension checklists
- **[`README.md`](README.md)** — Project overview, installer, 16-runtime capability matrix, release contract
- **[`docs/architecture.md`](docs/architecture.md)** — Layered architecture, Git storage layout, hash chain, IR & CI/Release pipelines
- **[`docs/omp-guide.md`](docs/omp-guide.md)** — First-class `omp` (`oh-my-pi`) integration, hooks, and RC supervision
- **[`docs/commands.md`](docs/commands.md)** — Complete CLI command reference (including `aggo upgrade --check`), exit codes, and JSON output examples
- **[`docs/privacy-and-rc.md`](docs/privacy-and-rc.md)** — Secret scanning, AES-256-GCM envelopes, and `agitd` RC daemon
