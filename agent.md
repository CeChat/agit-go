# agent.md — AI Coding Agent Operating Manual (`aggo` v0.3.5)

> Authoritative, self-contained operating manual for autonomous AI coding agents (`omp` / `oh-my-pi`, Claude Code, Codex, OpenCode, Pi, Gemini CLI) working **inside** or **integrating with** **aggo** (`v0.3.5`, `github.com/CeChat/agit-go`).
>
> For the full multi-agent engineering playbook, complete 34-package repository specification, CI/release matrix, and contributor checklists, see **[`AGENTS.md`](AGENTS.md)**.

---

## 1. Mission & Non-Negotiable Invariants

`aggo` is the clean-room, dependency-minimal Go implementation of Agent-Git. Every change made by an autonomous agent MUST preserve these five invariants:

1. **Zero-CGO Static Binary (`CGO_ENABLED=0`)**:
   - Keep `go.mod` minimal (currently 4 direct dependencies: `github.com/google/uuid`, `github.com/gorilla/websocket`, `github.com/spf13/cobra`, `golang.org/x/term`).
   - Never introduce CGO or C-backed drivers. Even SQLite discovery for OpenCode (`internal/adapter/opencode/sqlite.go`) stays 100% pure-Go/zero-CGO by delegating read-only queries to `sqlite3` CLI, `python3` stdlib `sqlite3`, or `opencode export` with a 10s timeout.
   - All 5 release binaries must compile cleanly with `CGO_ENABLED=0` and zero `GLIBC_` linkage.
2. **Byte-Identical Layout v1 `_object_hash` Parity (`agent-git.com`)**:
   - `storage.WriteSession` (`internal/domain/storage/storage.go`) MUST emit Rust AgentGit Layout v1: `session/meta.json` (`layout: "v1"`, `line`, `kind`, `session: "agit-<40hex>"`), root `LOG` and `VIEW` (40-char lowercase hex IDs, LF-terminated), sharded `events/a/b/c/d/<40hex>` canonical `WireEnvelope` objects, and managed `.gitattributes` (`-text -merge -diff` on `events/**`, `-text -merge` on `LOG`/`VIEW`).
   - `transcript.CanonicalizeJSON` (`internal/domain/transcript/transcript.go`) MUST preserve exact `WireEnvelope` wire field order (`_source`, `_session_id`, `_object_hash`, `content`) and Rust `serde_json` / `ryu-rs` float normalization, including the `1e-5` fixed-point lower bound (e.g. `5.6832e-5` formats as `0.000056832`) so `_object_hash` matches Rust `agent-git` byte-for-byte.
   - `storage.ReadSession` MUST validate 40-char lowercase hex IDs for Layout v1 and preserve fail-closed backward-compatible reads for Rust v0 (`session/log.jsonl`) and legacy Go (`manifest.EventHashes` 64-hex + `RawSHA256`).
3. **Fail-Closed Privacy & Secret Policy**:
   - Never serialize raw secret matches: `secrets.Finding.Match` carries `json:"-"` and `privacy.Vault.List()` strips raw `Value`.
   - Bind all vault AES-256-GCM envelopes with `vaultAAD` (`"agit-secret-vault-v1"`) via `EncryptEnvelope` / `DecryptEnvelopeWithAAD` and enforce the PBKDF2-HMAC-SHA256 iteration floor (`minPBKDF2Iterations = 10_000`, default `210_000`).
   - Never commit contiguous synthetic secret literals matching real provider token formats in `*_test.go` or docs; always concatenate prefix and body at runtime (e.g. `"ghp_" + "AbCdEf..."`) so GitHub Push Protection passes.
4. **Zero-Leak Credential Handling & Rolling Refresh**:
   - Persist `refresh_token` and `refresh_expires_at` alongside `access_token` in `$AGIT_HOME/credentials.json` (`0600` via `infra.WriteStateFile`).
   - `hub.Client` (`internal/hub/client.go`) proactively refreshes tokens expiring within `60s` via `POST /api/auth/refresh`, retries once on HTTP `401` or Git smart-HTTP auth errors (`push`, `fetch`, `clone`), serializes refreshes with `refreshMu`, and checks disk for an already-rotated token before replaying a single-use `refresh_token`.
   - Always redact `Authorization: Bearer ...` headers from Git subprocess error output (`internal/hub/git.go`).
5. **Strict Layering & Pure Domain Logic**:
   - Dependency direction: `cmd/aggo` -> `internal/commands` -> `internal/domain` -> `internal/adapter` -> `internal/infra`.
   - Zero `fmt.Print*`, `log.Print*`, or direct `os.Stdout`/`os.Stderr` writes inside `internal/domain/*`.
   - All tests touching `$AGIT_HOME`, `~/.omp`, `~/.pi`, or Git repos MUST be hermetic using `t.TempDir()` and `t.Setenv(...)`.

---

## 2. Autonomous Agent Workflow

```mermaid
flowchart LR
    READ["1. Read agent.md & AGENTS.md"] --> LOCATE["2. Locate Packages (Fast Lookup Table)"]
    LOCATE --> IMPL["3. Implement Changes (Preserve P0 Invariants)"]
    IMPL --> TEST["4. Run: go vet ./... & go test -race -count=1 ./..."]
    TEST --> BUILD["5. Build Static Binary (CGO_ENABLED=0 go build)"]
    BUILD --> VERIFY["6. Verify Cross-Runtime Round-Trip & Secret Scan"]
    VERIFY --> SHIP["7. Commit & Push (Push-Protection Safe)"]
```

### Verification Commands (Run Before Finishing Any Task)

```bash
# 1. Vet + race-checked test suite across all 34 packages
go vet ./... && go test -race -count=1 ./...

# 2. Static zero-CGO binary build
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o aggo ./cmd/aggo

# 3. Cross-runtime disambiguation & round-trip verification
go test -race -count=1 -v ./internal/adapter/all/... -run 'TestOMPPiSharedEnvDisambiguation|TestOMPMultiAgentRichCrossRuntimeRoundTrip'
go test -race -count=1 -v ./internal/commands/... -run 'TestE2EMultiRuntimeRoundtrip'

# 4. Coverage baseline check (target: ~89%) and short fuzz smoke
make cover
make fuzz
```

---

## 3. Fast Package Lookup Table

| Task Type | Primary Files to Inspect / Edit | Targeted Test Command |
| :--- | :--- | :--- |
| Add a new runtime adapter | `internal/adapter/<name>/<name>.go`, `internal/adapter/types.go`, `internal/adapter/all/all.go`, `internal/rc/harness.go` | `go test -race -v ./internal/adapter/<name>/... ./internal/adapter/all/...` |
| Edit OpenCode zero-CGO SQLite reader (`opencode.db`) | `internal/adapter/opencode/sqlite.go`, `internal/adapter/opencode/opencode.go`, `internal/adapter/opencode/sqlite_test.go` | `go test -race -v ./internal/adapter/opencode/...` |
| Change OMP v19.6.1 parsing, 256B Title Slot, or sub-sessions | `internal/adapter/omp/omp.go`, `internal/adapter/omp/omp_multiagent_test.go`, `internal/adapter/omp/omp_fuzz_test.go` | `go test -race -v ./internal/adapter/omp/...` |
| Change OMP / Pi shared-env disambiguation | `internal/adapter/omp/omp.go`, `internal/adapter/pi/pi.go`, `internal/adapter/all/disambiguation_roundtrip_test.go` | `go test -race -v ./internal/adapter/omp/... ./internal/adapter/pi/... ./internal/adapter/all/...` |
| Change Hub auth refresh or Git smart-HTTP transport | `internal/hub/client.go`, `internal/hub/git.go`, `internal/hub/types.go`, `internal/infra/credentials.go` | `go test -race -v ./internal/hub/... ./internal/infra/...` |
| Modify Layout v1 writer/reader or `CanonicalizeJSON` | `internal/domain/storage/storage.go`, `internal/domain/transcript/transcript.go`, `internal/domain/meta/meta.go` | `go test -race -v ./internal/domain/storage/... ./internal/domain/transcript/...` |
| Update secret scanner, redactor, or AES-256-GCM vault | `internal/domain/secrets/rules.go`, `internal/domain/secrets/scanner.go`, `internal/domain/redact/redactor.go`, `internal/domain/privacy/vault.go`, `envelope.go` | `go test -race -v ./internal/domain/secrets/... ./internal/domain/redact/... ./internal/domain/privacy/...` |
| Add or modify a CLI command / `--json` output | `internal/commands/*.go`, `internal/exitcode/exitcode.go`, `internal/ui/json.go`, `internal/commands/e2e_test.go` | `go test -race -v ./internal/commands/... ./internal/ui/... ./internal/exitcode/...` |
| Add or modify an MCP tool (`aggo mcp`) | `internal/commands/mcp_tools.go`, `internal/mcp/server.go`, `internal/mcp/types.go`, `internal/commands/hub_mcp_test.go` | `go test -race -v ./internal/mcp/... ./internal/commands/... -run MCP` |
| Modify Remote Control daemon (`agitd`) or harnesses | `internal/rc/daemon.go`, `internal/rc/harness.go`, `internal/rc/supervisor.go`, `internal/rc/tunnel.go`, `internal/protocol/types.go` | `go test -race -v ./internal/rc/... ./internal/protocol/...` |

---

## 4. Adapter Implementation & Disambiguation Checklist

When implementing or modifying any runtime adapter under `internal/adapter/<name>/`:

- [ ] **Compile-time interface assertion**: Add `var _ adapter.Adapter = (*Adapter)(nil)` and implement all 13 methods (`ID`, `Label`, `Aliases`, `Capabilities`, `Discover`, `Locate`, `Parse`, `Render`, `Install`, `RecordClass`, `StartCommand`, `ResumeCommand`, `SkillDir`).
- [ ] **Registry wiring & thread safety**: Export `RuntimeID`, `RuntimeLabel`, `New()`, and `Registration() adapter.RuntimeRegistration`, and register it in `internal/adapter/all/all.go`. Never bypass `adapter.Register`/`Get`/`Normalize`/`All` (all guarded by `registryMu`).
- [ ] **Path-traversal & nil-session safety**: In `Install()`, sanitize `sessionID` (reject/strip `/`, `\`, `..`, and control characters) before building destination paths, and return a clean error if `session == nil` during cross-runtime installs.
- [ ] **Shared environment disambiguation (`PI_CODING_AGENT_DIR` / `PI_CODING_AGENT_SESSION_DIR`)**:
  - OMP resolves `OMP_PROFILE` (when set and `!= "default"`) -> `~/.omp/profiles/<profile>/agent`, then `PI_CODING_AGENT_DIR`, then `~/.omp/agent`.
  - Pi resolves `PI_CODING_AGENT_DIR`, then `~/.pi/agent`.
  - When both adapters scan shared `PI_CODING_AGENT_*` directories, preserve `isUnderOMPHome` and `isOMPRecordSignature` checks (`activeLeafId`, OMP-exclusive record types such as `title`, `title_change`, `session_init`, `model_usage`, `sampling_change`, `credential_pin`, `forkTrigger`/OMP `runtime` fields, and OMP-exclusive roles such as `bashExecution`, `pythonExecution`, `branchSummary`, `compactionSummary`, `fileMention`, `hookMessage`) so Pi never claims OMP transcripts and OMP never claims pure Pi transcripts.
- [ ] **Single-line JSON for Layout v1 `SplitRecords` compatibility**: Every emitted or cached native record (such as OpenCode's `.aggo-cache/<id>.json` exported from `opencode.db`) MUST be compact single-line JSON (no embedded raw newlines) so `storage.PrepareRawLines`, `transcript.WrapLines`, and Rust AgentGit `SplitRecords` process each record deterministically without line-splitting corruption.
- [ ] **FIFO `toolCallId` pairing in `Render()`**: Pair tool calls and tool results in FIFO order when rendering cross-runtime sessions (as implemented in `omp.Render()` and `pi.Render()`).
- [ ] **Round-trip & disambiguation tests**: Add or update coverage in `internal/adapter/<name>/`, `internal/adapter/all/disambiguation_roundtrip_test.go` (`TestOMPPiSharedEnvDisambiguation`, `TestOMPMultiAgentRichCrossRuntimeRoundTrip`), and `internal/commands/e2e_roundtrip_test.go` (`TestE2EMultiRuntimeRoundtrip`).

---

## 5. Using `aggo` as an Agent Tool (`aggo mcp`, `aggo context`, `aggo echo`)

Autonomous agents consuming `aggo` as a memory/provenance backend should prefer either the **MCP stdio server** or **machine-readable CLI `--json`** commands.

### A. MCP Stdio Server (`aggo mcp`)

`aggo mcp` speaks newline-delimited **JSON-RPC 2.0** over stdin/stdout (protocol version `2025-03-26`), supporting `initialize`, `ping`, `notifications/initialized`, `tools/list`, and `tools/call`. All 8 tools are registered in `internal/commands/mcp_tools.go`:

| Tool | Purpose | Parameters |
| :--- | :--- | :--- |
| `agit_status` | List adopted session links in `$AGIT_HOME/store`. | `{}` |
| `agit_discover` | Discover native sessions on disk (`omp`, `pi`, `claude-code`, `codex`, `opencode`, `gemini-cli`, or all). | `runtime` (optional string) |
| `agit_log` | Show commit history for a saved session ref (`owner/repo@branch`). | `ref` (optional string), `limit` (optional int, default `20`) |
| `agit_show` | Return normalized Session IR, metadata, and Markdown summary for a ref. | `ref` (**required** string) |
| `agit_search` | Query local AgentGit repos (e.g. `runtime:omp keyword`). | `query` (**required** string), `limit` (optional int) |
| `agit_context` | Generate a compact LLM-ready handoff summary for a saved session ref. | `ref` (**required** string), `max_turns` (optional int), `redact` (optional bool) |
| `agit_diff` | Compute a turn-level diff between two refs. | `base` (**required** string), `target` (**required** string) |
| `agit_scan` | Scan a saved session ref for secrets and credentials. | `ref` (**required** string) |

### B. CLI `--json` Contract & Agent Handoff Commands

Pass `--json` on any CLI command to receive a single `cli-output` v2 envelope (`schema`, `schema_version: 2`, `command`, `ok`, `exit_code`, `category`, `data` or `error`), automatically disabling ANSI color and TUI (`AGIT_TUI=0`). Semantic exit codes are stable (`0` ok, `1` failure, `2` usage, `3` ref, `4` precondition, `5` auth, `6` network, `7` policy, `8` interactive).

```bash
# Emit a compact LLM-ready handoff block (default: last 10 turns; --max-turns 0 for all)
aggo context owner/repo@main --max-turns 10 --redact
aggo --json context owner/repo@main --max-turns 5 --redact

# Echo the raw prompt + reply of a specific turn (default: latest turn) for piping/scripting
aggo echo owner/repo@main --turn 3
aggo --json echo owner/repo@main --turn 3

# Fail-closed secret gate before pushing or sharing a session (exit code 7 on findings)
aggo --json scan owner/repo@main --fail
```

---

## 6. Documentation Index

- **[`AGENTS.md`](AGENTS.md)** — Full Multi-Agent Engineering Playbook, 34-package specification, CI/Release matrix, security & redaction rules, and extension checklists
- **[`README.md`](README.md)** — Project overview, installer, live verification matrix, and 16-runtime capability matrix
- **[`CHANGELOG.md`](CHANGELOG.md)** — Release history through `v0.3.5`
- **[`docs/architecture.md`](docs/architecture.md)** — Layered architecture, Layout v1, Hub token refresh, hash chain, IR & CI/Release pipelines
- **[`docs/omp-guide.md`](docs/omp-guide.md)** — First-class `omp` (`oh-my-pi` v19.6.1) integration, multi-agent sub-sessions, hooks, and RC supervision
- **[`docs/commands.md`](docs/commands.md)** — Complete CLI command reference, flags, exit codes, and `--json` examples
- **[`docs/privacy-and-rc.md`](docs/privacy-and-rc.md)** — Secret scanning, deterministic redaction, AES-256-GCM vault, and `agitd` RC daemon
