# agent.md — Quick Entry Point for AI Agents

> Looking for the full handbook? Read **[`AGENTS.md`](AGENTS.md)** for complete layer invariants, exit codes, `--json` contract, MCP tools, `omp` adapter rules, and extension checklists.

## Quick Commands

```bash
# Verify compilation, static checks, and race-free tests
go vet ./...
go test -race -count=1 ./...

# Build the CLI binary
go build -o agit ./cmd/agit

# Run a single package test (e.g. omp adapter)
go test -race -v ./internal/adapter/omp/...
```

## Visual Repo Map

```mermaid
flowchart LR
    MAIN["cmd/agit/main.go"] --> CMD["internal/commands (Cobra CLI)"]
    CMD --> DOM["internal/domain/* (Pure Logic, No Stdout)"]
    CMD --> UI["internal/ui & internal/tui"]
    CMD --> MCP["internal/mcp (Stdio JSON-RPC 2.0)"]
    CMD --> RC["internal/rc (agitd + Supervisor)"]
    DOM --> ADP["internal/adapter/* (16 Runtimes, First-Class OMP)"]
    DOM --> INF["internal/infra (AGIT_HOME, Git, Locks)"]
```

## Critical Guardrails

- **Layering**: `cmd/agit` -> `internal/commands` -> `internal/domain` -> `internal/adapter` -> `internal/infra`. Zero stdout/stderr writes in `internal/domain/`.
- **Tests & Push Protection**: Never place contiguous real-looking secret literals in `*_test.go`; concatenate prefixes/bodies (e.g. `"ghp_" + "abc..."`) so GitHub Push Protection passes.
- **OMP (`oh-my-pi`)**: Preserve the exact 256-byte `title` slot (`TitleSlotBytes = 256`), `id`/`parentId` tree reconstruction, and `OMP_PROFILE` > `PI_CODING_AGENT_DIR` > `~/.omp/agent` precedence.
- **Machine-Readable CLI**: Use `agit --json <cmd>` for structured `cli-output` v2 envelopes and semantic exit codes `0`..`8`.

## Documentation Index

- **[`AGENTS.md`](AGENTS.md)** — Full agent engineering handbook & extension checklists
- **[`README.md`](README.md)** — Project overview, 16-runtime capability matrix, quick start
- **[`docs/architecture.md`](docs/architecture.md)** — Layered architecture, Git storage layout, hash chain, IR pipeline
- **[`docs/omp-guide.md`](docs/omp-guide.md)** — First-class `omp` (`oh-my-pi`) integration, hooks, and RC supervision
- **[`docs/commands.md`](docs/commands.md)** — Complete CLI command reference, exit codes, and JSON output examples
- **[`docs/privacy-and-rc.md`](docs/privacy-and-rc.md)** — Secret scanning, AES-256-GCM envelopes, and `agitd` RC daemon
