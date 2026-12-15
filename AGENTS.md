# AGENTS.md — AI Coding Agent Handbook for `agit-go`

> Authoritative engineering and operational handbook for AI coding agents (`omp` / `oh-my-pi`, Claude Code, Codex, OpenCode, Pi, Gemini CLI, etc.) working **on** or **with** `github.com/CeChat/agit-go`.

---

## 1. Quick-Reference Metadata

```yaml
module: github.com/CeChat/agit-go
go_version: "1.27.5"
entrypoint: cmd/agit/main.go
cli_version: "0.3.0-go"
runtimes_supported: 16
first_class_runtime: omp # oh-my-pi
mcp_protocol_version: "2025-03-26"
mcp_tools_wired: 8
json_output_schema: "cli-output"
json_output_schema_version: 2
default_agit_home: "~/.agit" # overridable via $AGIT_HOME
default_hub_url: "https://agent-git.com" # overridable via $AGIT_HUB_URL
```

### Essential Commands

| Task | Command |
| :--- | :--- |
| Static analysis | `go vet ./...` |
| Full test suite (race detector, no cache) | `go test -race -count=1 ./...` |
| Single package test | `go test -race -v ./internal/adapter/omp/...` |
| Local binary build | `go build -o agit ./cmd/agit` |
| Production stripped build | `CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o dist/agit ./cmd/agit` |

### CI Matrix (`.github/workflows/ci.yml`)

| Job | Runner | Matrix / Targets | Steps |
| :--- | :--- | :--- | :--- |
| `test` | `ubuntu-latest` | Go from `go.mod` (`1.27.5`) | Configure git identity -> `go vet ./...` -> `go test -race -count=1 ./...` |
| `build` (`needs: test`) | `ubuntu-latest` | `linux/amd64`, `linux/arm64`, `darwin/amd64`, `darwin/arm64`, `windows/amd64` | `CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" ./cmd/agit` |

---

## 2. Repository Layout

| Path | Responsibility |
| :--- | :--- |
| `cmd/agit/main.go` | Process entry point: calls `all.RegisterAll()` then `os.Exit(commands.Execute())`. |
| `internal/commands/` | Cobra CLI command tree (`root.go`, `auth.go`, `repos.go`, `session.go`, `run.go`, `inspect.go`, `view_ctx.go`, `merge.go`, `security.go`, `ops.go`, `analytics.go`, `hub_collab.go`, `mcp_tools.go`) + E2E & parity tests. |
| `internal/domain/` | Pure business logic with **zero stdout/stderr writes**: `install`, `meta`, `privacy`, `query`, `redact`, `refs`, `repo`, `secrets`, `storage`, `store`, `text`, `transcript`, `turn`, `workspace`. |
| `internal/adapter/` | Unified Session IR (`types.go`), global registry (`Register`, `Get`, `Normalize`, `All`), and 16 runtime adapters: `omp`, `pi`, `claudecode`, `codex`, `opencode`, `geminicli`, `antigravity` (CLI + IDE), `extra` (8 runtimes), wired in `all/all.go`. |
| `internal/infra/` | Cross-domain infrastructure: `$AGIT_HOME` paths & `config.json` (`config.go`), `credentials.json` (`credentials.go`), `git` subprocess wrapper (`git.go`), file locking (`lock.go`). |
| `internal/exitcode/` | Stable semantic process exit codes (`0`..`8`) and `CategorizedError`. |
| `internal/ui/` | Structured `--json` envelope (`json.go`), ANSI theme (`theme.go`), tables (`table.go`), prompts (`prompt.go`), transcript & Markdown rendering (`transcript.go`). |
| `internal/tui/` | Interactive terminal session picker (`picker.go`), viewer (`viewer.go`), and key bindings (`keys.go`). |
| `internal/hub/` | AgentGit Hub HTTP API client (`client.go`), Git transport helpers (`git.go`), API types (`types.go`). |
| `internal/mcp/` | Stdio JSON-RPC 2.0 MCP server (`server.go`, `types.go`) with pluggable `RegisterTool`. |
| `internal/protocol/` | Wire types for Remote Control (`Frame`, `PermissionMode`, `Delivery`, `SessionInfo`, `TurnEvent`). |
| `internal/rc/` | Remote Control daemon `agitd` (`daemon.go`), runtime harness drivers (`harness.go`), thread-safe session supervisor (`supervisor.go`), WS-to-TCP tunnel (`tunnel.go`). |

---

## 3. Strict Layer Invariants

```mermaid
flowchart TD
    CMD["cmd/agit (main.go)"] --> CLI["internal/commands (Cobra CLI + MCP wiring)"]
    CLI --> UI["internal/ui & internal/tui (stdout/stderr & JSON envelope)"]
    CLI --> DOM["internal/domain/* (Pure business logic, ZERO stdout)"]
    CLI --> HUB["internal/hub (Hub HTTP/Git client)"]
    CLI --> MCP["internal/mcp (JSON-RPC 2.0 stdio server)"]
    CLI --> RC["internal/rc (agitd HTTP/WS daemon + Supervisor)"]
    DOM --> ADP["internal/adapter/* (Unified Session IR + 16 adapters)"]
    DOM --> INF["internal/infra (Paths, Git exec, Locks, Config)"]
    RC --> PROTO["internal/protocol (RC Wire Types)"]
    RC --> INF
    HUB --> INF
    CLI --> EXIT["internal/exitcode (Semantic codes 0..8)"]
```

### Non-Negotiable Rules

1. **Dependency direction**: `cmd/agit` -> `internal/commands` -> `internal/domain` -> `internal/adapter` -> `internal/infra`. Lower layers MUST NOT import higher layers (e.g. `internal/domain/*` never imports `internal/commands` or `internal/ui`).
2. **Zero stdout/stderr in `internal/domain/`**: Domain packages must never call `fmt.Print*`, `log.Print*`, or write directly to `os.Stdout`/`os.Stderr`. Return typed values and errors; let `internal/commands` and `internal/ui` format human or `--json` output.
3. **Atomic private state writes**: Sensitive state files (`config.json`, `credentials.json`, `signing.key`, `vault.key`, `secret-vault.json`, `daemon.json`) MUST use `infra.WriteStateFile` (`0700` dir, `0600` temp file + `os.Rename`).
4. **Never serialize raw secrets**: `secrets.Finding.Match` carries `json:"-"` and `privacy.Vault.List()` strips raw `Value`. Keep this invariant in all new structs and JSON envelopes.
5. **Secret-literal concatenation rule for tests**: Never commit contiguous literal strings matching real provider token prefixes (e.g. GitHub PATs, OpenAI/Anthropic/Stripe/AWS/Slack keys) in `*_test.go` files — always construct synthetic test tokens via string concatenation (e.g. `"ghp_" + "AbCdEf..."`, `"sk-ant-" + "api03-..."`) so **GitHub Push Protection** does not reject pushes.
6. **Isolated tests**: Tests that touch `$AGIT_HOME`, `~/.omp`, or Git repositories MUST use `t.TempDir()` and `t.Setenv(...)` so they are hermetic and safe under `go test -race -count=1 ./...`.

---

## 4. Semantic Exit Codes (`internal/exitcode`)

| Code | Constant | Category String | Meaning / Trigger |
| :---: | :--- | :--- | :--- |
| `0` | `exitcode.Ok` | `ok` | Command succeeded. |
| `1` | `exitcode.Failure` | `failure` | General / unexpected runtime or I/O error. |
| `2` | `exitcode.Usage` | `usage` | Invalid CLI arguments, flags, runtime name, or format. |
| `3` | `exitcode.Ref` | `ref` | Invalid or unresolvable session/repo ref (`owner/repo@branch`) or session ID not found. |
| `4` | `exitcode.Precondition` | `precondition` | Missing workspace binding, unadopted session, or unmet prerequisite. |
| `5` | `exitcode.Auth` | `auth` | Not signed in or Hub credential verification failed. |
| `6` | `exitcode.Network` | `network` | Hub HTTP/Git network or transport failure. |
| `7` | `exitcode.Policy` | `policy` | Security/privacy policy block (e.g. `agit scan --fail` found secrets). |
| `8` | `exitcode.Interactive` | `interactive` | Ambiguous target requiring interactive selection in non-interactive mode (e.g. multiple adopted sessions without `--session`). |

---

## 5. `--json` Output Envelope Contract (`internal/ui/json.go`)

Every command invoked with `--json` emits a single indented JSON document conforming to `ui.JSONEnvelope`:

```json
{
  "schema": "cli-output",
  "schema_version": 2,
  "command": "status",
  "ok": true,
  "exit_code": 0,
  "category": "ok",
  "data": {}
}
```

On failure (`ok: false`), `data` is omitted and `error` contains the diagnostic message:

```json
{
  "schema": "cli-output",
  "schema_version": 2,
  "command": "agit",
  "ok": false,
  "exit_code": 7,
  "category": "policy",
  "error": "detected 1 secret finding(s)"
}
```

> Passing `--json` automatically disables ANSI color (`ui.PlainTheme()`) and sets `AGIT_TUI=0`.

---

## 6. MCP Server & All 8 Tools (`agit mcp`)

`agit mcp` runs a newline-delimited stdio **JSON-RPC 2.0** MCP server (`internal/mcp/server.go`, protocol version `2025-03-26`) supporting `initialize`, `ping`, `notifications/initialized`, `tools/list`, and `tools/call`. All 8 tools are registered in `internal/commands/mcp_tools.go`:

| Tool Name | Purpose | Key Input Parameters |
| :--- | :--- | :--- |
| `agit_status` | List all adopted agent session links in the local `$AGIT_HOME/store`. | `{}` |
| `agit_discover` | Discover native agent sessions on disk for a specific runtime (e.g. `omp`, `claude-code`, `codex`, `opencode`, `pi`, `gemini-cli`) or all runtimes. | `runtime` (optional string) |
| `agit_log` | Show commit history for a saved session ref (`owner/repo@branch`). | `ref` (string), `limit` (optional int) |
| `agit_show` | Retrieve normalized session IR, metadata, and Markdown summary for a saved session ref (`owner/repo@branch`). | `ref` (string) |
| `agit_search` | Search across local AgentGit repositories using structured query syntax (e.g. `runtime:omp keyword`). | `query` (string) |
| `agit_context` | Generate a compact LLM-ready handoff context summary for a saved session ref. | `ref` (string) |
| `agit_diff` | Compute a turn-level diff between a base ref and a target ref. | `base` (string), `target` (string) |
| `agit_scan` | Scan a saved session ref (`owner/repo@branch`) for secrets and credentials. | `ref` (string) |

---

## 7. `omp` (`oh-my-pi`) Adapter Invariants (`internal/adapter/omp/omp.go`)

1. **Directory resolution precedence (`omp.AgentDir()`)**:
   1. `OMP_PROFILE` (when set, non-empty, and `!= "default"`) -> `~/.omp/profiles/<profile>/agent`
   2. `PI_CODING_AGENT_DIR` (when set and non-empty) -> `$PI_CODING_AGENT_DIR`
   3. Default -> `~/.omp/agent`
   - Per-project sessions live under `<agent_dir>/sessions/--<cwd-slug>--/` where `CwdSlug` trims leading `/` or `\` and replaces `/`, `\`, `:` with `-`.
   - Flat session directories from `OMP_SESSION_DIR` and `PI_CODING_AGENT_SESSION_DIR` are also scanned by `Discover()`.
2. **Fixed-width 256-byte `title` header slot (`TitleSlotBytes = 256`)**:
   - Line 1 of modern OMP JSONL files is `{"type":"title","title":"..."}` space-padded to **exact length 256 bytes** including the trailing `\n` (`255` bytes JSON+spaces + `1` byte `\n`).
   - `FormatTitleSlot(title)` normalizes whitespace, truncates by UTF-8 rune boundary if marshaled JSON exceeds 255 bytes, pads with ASCII spaces (`0x20`), and appends `\n`.
   - `Parse()` supports both modern files (line 1 `title` slot + line 2 `session` header) and legacy files starting directly with `{"type":"session","version":3,...}`.
3. **`id` / `parentId` tree reconstruction**:
   - Active leaf is selected from an explicit `{"type":"leaf","leafId":"..."}` record if present; otherwise the last tree-bearing entry's `id`.
   - `Parse()` walks `parentId` pointers back to the root (with cycle guard via `visited` map), reverses to root-to-leaf order, and merges non-tree entries (e.g. `session_init` without `id`) in original line order.
4. **Lossless native install vs. cross-runtime render**:
   - `Install()` writes raw bytes verbatim when `sourceRuntime == "omp"` and `len(raw) > 0`; otherwise renders a fresh OMP JSONL via `Render()` with the 256-byte title slot, `version: 3` session header, and `n000001`..`nNNNNNN` linked nodes.
5. **Skill & hook setup (`agit setup --runtime omp`)**:
   - Writes `<agent_dir>/skills/agit/SKILL.md` AND `<agent_dir>/extensions/agit-hook.mjs` (listening on `agent_end` and `turn_end`, spawning detached `agit hooks stop --runtime omp`).

---

## 8. Checklists for Extending `agit-go`

### Adding a New Runtime Adapter

- [ ] Create `internal/adapter/<name>/<name>.go` implementing `adapter.Adapter` (verify with `var _ adapter.Adapter = (*Adapter)(nil)`).
- [ ] Export `RuntimeID`, `RuntimeLabel`, `New()`, and `Registration() adapter.RuntimeRegistration` (including short aliases).
- [ ] Implement `Discover()`, `Locate()`, `Parse()`, `Render()`, `Install()`, `RecordClass()`, `StartCommand()`, `ResumeCommand()`, and `SkillDir()`.
- [ ] Register the adapter in `internal/adapter/all/all.go` inside `RegisterAll()`.
- [ ] Add unit tests in `internal/adapter/<name>/<name>_test.go` covering discover, parse, render round-trip, lossless install, and cross-runtime install using `t.TempDir()`.
- [ ] If the runtime supports Remote Control supervision, add its harness driver in `internal/rc/harness.go` (`CanonicalRuntime`, `BuildHarnessSpec`, `RuntimeCapabilities`).
- [ ] Update the runtime matrix in `README.md` and run `go vet ./... && go test -race -count=1 ./...`.

### Adding a New CLI Command

- [ ] Add the Cobra command in the appropriate file under `internal/commands/` (`auth.go`, `repos.go`, `session.go`, `run.go`, `inspect.go`, `view_ctx.go`, `merge.go`, `security.go`, `ops.go`, `analytics.go`, `hub_collab.go`).
- [ ] Keep all business logic in `internal/domain/*` — never put domain logic directly in Cobra `RunE`.
- [ ] Return errors wrapped with `exitcode.Wrap(exitcode.<Category>, err)` for predictable exit codes (`2`..`8`).
- [ ] Emit output exclusively through `app.EmitResult(cmdName, data, plainFn)` so `--json` and human output stay consistent.
- [ ] Add an E2E test in `internal/commands/e2e_test.go` or `parity_extra_test.go` verifying both plain and `--json` output.
- [ ] Document the command and flags in `docs/commands.md` and run `go vet ./... && go test -race -count=1 ./...`.
