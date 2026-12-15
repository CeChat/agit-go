# AGENTS.md — AI Coding Agent Handbook for `aggo`

> Authoritative engineering and operational handbook for AI coding agents (`omp` / `oh-my-pi`, Claude Code, Codex, OpenCode, Pi, Gemini CLI, etc.) working **on** or **with** **aggo** (`github.com/CeChat/agit-go`), the Go implementation of Agent-Git.

---

## 1. Quick-Reference Metadata

```yaml
software: aggo
binary: aggo
module: github.com/CeChat/agit-go
go_version: "1.24+" # go.mod toolchain: 1.27.5
entrypoint: cmd/aggo/main.go
release_version: "v0.3.3" # release builds inject -X internal/commands.Version=<VERSION>
storage_layout: "v1" # Rust AgentGit byte-compatible; reads v1, Rust v0, and legacy Go
packages_tested: 34
whitebox_coverage_baseline: "90.9%+"
runtimes_supported: 16
first_class_runtime: omp # oh-my-pi v19.6.1 (incl. multi-agent sub-sessions)
mcp_protocol_version: "2025-03-26"
mcp_tools_wired: 8
json_output_schema: "cli-output"
json_output_schema_version: 2
default_agit_home: "~/.agit" # overridable via $AGIT_HOME
default_hub_url: "https://agent-git.com" # overridable via $AGIT_HUB_URL
upgrade_api_env: "AGIT_UPGRADE_API_URL" # overrides GitHub Releases API endpoint
```

### Live End-to-End Verification Matrix (`https://agent-git.com`)

Verified live against `https://agent-git.com` (import, Layout v1 `_object_hash` provenance verification, and authenticated push):
- **Codex CLI** (`codex`) — multi-turn agentic sessions
- **OMP CLI** (`omp`) — v19.6.1 parent sessions + parallel `task` multi-agent sub-sessions
- **Pi CLI** (`pi`) — branching JSONL sessions & high-precision cost/timing floats
- **OpenCode CLI** (`opencode`) — `opencode export` JSON transcripts (`info` metadata + turns)

### Essential `Makefile` & Go Commands

Current quality baseline: **90.9%+ white-box statement coverage across 34 packages**, zero data races under `-race`.

| Task | Command |
| :--- | :--- |
| Full race-checked test suite + vet | `make test-race` (`go vet ./... && go test -race -count=1 ./...`) |
| White-box coverage report (34 packages) | `make cover` |
| Run fuzz tests | `make fuzz` |
| Cross-compile all 5 static release targets | `make cross-build` |
| Local binary build | `make build` (`go build -o aggo ./cmd/aggo`) |
| Single package test | `go test -race -v ./internal/adapter/omp/...` |
| Production stripped build | `CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o dist/aggo ./cmd/aggo` |

### CI & Release Matrix (`.github/workflows/ci.yml` & `.github/workflows/release.yml`)

| Workflow / Job | Runner | Matrix / Targets | Steps |
| :--- | :--- | :--- | :--- |
| `ci.yml` / `test` | `ubuntu-latest` | Go from `go.mod` | `go vet ./...` -> `go test -race -count=1 ./...` -> CLI (`--version`, `doctor`, `init`, `status`, `upgrade`, `rc capabilities`) & 8-tool MCP stdio contract smoke test |
| `ci.yml` / `build` | `ubuntu-latest` | 5 static targets: `x86_64-unknown-linux-musl`, `aarch64-unknown-linux-musl`, `x86_64-apple-darwin`, `aarch64-apple-darwin`, `x86_64-pc-windows-msvc` | `CGO_ENABLED=0 go build -trimpath -ldflags="-s -w"` -> `file`/`objdump -T` arch & zero-`GLIBC_` check -> Docker/QEMU smoke test on `alpine:3`, `debian:11`, `ubuntu:24.04` |
| `release.yml` / `source` -> `build` -> `release` | `ubuntu-latest` | Triggered on `v*` / `agit-v*` tags or `workflow_dispatch` (`build_only` supported) | Immutable commit & semver/prerelease resolution -> 5-target static build with `-X internal/commands.Version=<VERSION>` + arch/linkage + 3-distro container smoke test -> package `aggo-<VERSION>-<target>.tar.gz` (containing `aggo` / `aggo.exe`) + `SHA256SUMS` (5 lines) -> GitHub Release + `prerelease`/`make_latest` PATCH |

---

## 2. Repository Layout

| Path | Responsibility |
| :--- | :--- |
| `cmd/aggo/main.go` | Process entry point: calls `all.RegisterAll()` then `os.Exit(commands.Execute())`. |
| `internal/commands/` | Cobra CLI command tree (`root.go`, `auth.go`, `repos.go`, `session.go`, `run.go`, `inspect.go`, `view_ctx.go`, `merge.go`, `security.go`, `ops.go`, `analytics.go`, `hub_collab.go`, `mcp_tools.go`) + E2E & parity tests. |
| `internal/domain/` | Pure business logic with **zero stdout/stderr writes**: `install`, `meta`, `privacy`, `query`, `redact`, `refs`, `repo`, `secrets`, `storage` (Layout v1 writer + v0/legacy reader), `store`, `text`, `transcript` (`WireEnvelope` & `serde_json`/`ryu` `CanonicalizeJSON`), `turn`, `workspace`. |
| `internal/adapter/` | Unified Session IR (`types.go`), thread-safe global registry (`Register`, `Get`, `Normalize`, `All`), and 16 runtime adapters: `omp` (v19.6.1 multi-agent), `pi`, `claudecode`, `codex`, `opencode`, `geminicli`, `antigravity` (CLI + IDE), `extra` (8 runtimes), wired in `all/all.go`. |
| `internal/infra/` | Cross-domain infrastructure: `$AGIT_HOME` paths & `config.json` (`config.go`), `credentials.json` with `refresh_token`/`refresh_expires_at` (`credentials.go`), `git` subprocess wrapper (`git.go`), file locking (`lock.go`). |
| `internal/exitcode/` | Stable semantic process exit codes (`0`..`8`) and `CategorizedError`. |
| `internal/ui/` | Structured `--json` envelope (`json.go`), ANSI theme (`theme.go`), tables (`table.go`), prompts (`prompt.go`), transcript & Markdown rendering (`transcript.go`). |
| `internal/tui/` | Interactive terminal session picker (`picker.go`), viewer (`viewer.go`), and key bindings (`keys.go`). |
| `internal/hub/` | AgentGit Hub HTTP API client (`client.go` with proactive & reactive `POST /api/auth/refresh` rolling token renewal), Git smart-HTTP transport helpers (`git.go` with auth-retry & Bearer redaction), API types (`types.go`). |
| `internal/mcp/` | Stdio JSON-RPC 2.0 MCP server (`server.go`, `types.go`) with pluggable `RegisterTool`. |
| `internal/protocol/` | Wire types for Remote Control (`Frame`, `PermissionMode`, `Delivery`, `SessionInfo`, `TurnEvent`). |
| `internal/rc/` | Remote Control daemon `agitd` (`daemon.go`), runtime harness drivers (`harness.go`), thread-safe session supervisor (`supervisor.go`), WS-to-TCP tunnel (`tunnel.go`). |
| `Makefile` & `scripts/install.sh` | Local developer workflow (`test-race`, `cover`, `fuzz`, `cross-build`, `build`) and checksum-verified static release installer. |

---

## 3. Strict Layer & P0 Security Invariants

```mermaid
flowchart TD
    CMD["cmd/aggo (main.go)"] --> CLI["internal/commands (Cobra CLI + MCP wiring)"]
    CLI --> UI["internal/ui & internal/tui (stdout/stderr & JSON envelope)"]
    CLI --> DOM["internal/domain/* (Pure business logic, ZERO stdout)"]
    CLI --> HUB["internal/hub (Hub HTTP/Git client + auto-refresh)"]
    CLI --> MCP["internal/mcp (JSON-RPC 2.0 stdio server)"]
    CLI --> RC["internal/rc (agitd HTTP/WS daemon + Supervisor)"]
    DOM --> ADP["internal/adapter/* (Unified Session IR + 16 adapters)"]
    DOM --> INF["internal/infra (Paths, Git exec, Locks, Config, Credentials)"]
    RC --> PROTO["internal/protocol (RC Wire Types)"]
    RC --> INF
    HUB --> INF
    CLI --> EXIT["internal/exitcode (Semantic codes 0..8)"]
```

### Enforced P0 Security & Integrity Invariants (DO NOT REGRESS)

Future AI agents and contributors MUST preserve every invariant below — each is backed by white-box regression tests:

1. **Storage Layout v1 byte-compatibility & path-traversal defense (`internal/domain/storage/storage.go`, `internal/domain/transcript/transcript.go`)**:
   - `storage.WriteSession` writes Rust AgentGit layout v1: `session/meta.json` (`layout: "v1"`, `line`, `kind`, `session: "agit-<40hex>"`), root `LOG` & `VIEW` (40-char lowercase hex IDs, LF-terminated), sharded `events/a/b/c/d/<40hex>` canonical `WireEnvelope` objects, and managed `.gitattributes` (`-text -merge -diff` on `events/**`, `-text -merge` on `LOG`/`VIEW`).
   - `transcript.CanonicalizeJSON` MUST preserve Rust `serde_json`/`ryu` float normalization (including the `1e-5` fixed-point lower bound, e.g. `5.6832e-5` -> `0.000056832`) and exact `WireEnvelope` field order (`_source`, `_session_id`, `_object_hash`, `content`) so `_object_hash` matches `agent-git.com` byte-for-byte.
   - `storage.ReadSession` MUST validate 40-char lowercase hex event IDs in `LOG`/`VIEW` for layout v1, and preserve fail-closed backward-compatible reads for Rust v0 (`session/log.jsonl`) and legacy Go (`manifest.EventHashes` validated as exact 64-char lowercase hex + re-hash verification + `RawSHA256` verification on `session/raw.jsonl`).
2. **Hub token persistence, rolling refresh & Bearer redaction (`internal/hub/client.go`, `internal/hub/git.go`, `internal/infra/credentials.go`)**:
   - `aggo login` device-code polling MUST persist `refresh_token` and `refresh_expires_at` alongside `access_token` in `$AGIT_HOME/credentials.json` (`0600`).
   - `hub.Client` MUST proactively refresh tokens expiring within `60s` (`refreshLeeway`) via `POST /api/auth/refresh`, automatically retry once on HTTP `401` or Git smart-HTTP auth errors (`push`, `fetch`, `clone`), serialize refreshes with `refreshMu`, and check disk for an already-rotated token before replaying a single-use `refresh_token`.
   - Git subprocess errors MUST redact `Authorization: Bearer ...` headers before surfacing to users or logs.
3. **Vault AAD binding & PBKDF2 iteration floor (`internal/domain/privacy/vault.go`, `envelope.go`)**:
   - Encrypted vault payloads MUST authenticate with the fixed Additional Authenticated Data constant `vaultAAD = "agit-secret-vault-v1"` via `EncryptEnvelope(..., []byte(vaultAAD))` and `DecryptEnvelopeWithAAD(..., []byte(vaultAAD))` so envelopes cannot be swapped across contexts.
   - Passphrase-derived vaults MUST enforce the PBKDF2-HMAC-SHA256 iteration floor (`minPBKDF2Iterations = 10_000`, default `pbkdf2Iterations = 210_000`) and reject any on-disk vault specifying fewer iterations.
4. **Adapter concurrency, path sanitization & nil-session safety (`internal/adapter/*`)**:
   - Global registry mutations and lookups (`adapter.Register`, `All`, `Normalize`, `Get`) MUST hold `registryMu` (`sync.RWMutex`) so concurrent registration/read paths remain race-free under `go test -race`.
   - Every adapter's `Install()` MUST sanitize `sessionID` against path traversal (stripping/rejecting `/`, `\`, `..`, and control characters) before constructing destination filenames.
   - All 16 adapters MUST handle `nil` `session` safely during cross-runtime `Install()` (returning a clean error rather than panicking on a nil pointer dereference).
5. **GitHub Push Protection (synthetic secrets in tests)**:
   - Never commit contiguous synthetic secret literals matching real provider token formats (GitHub PATs, OpenAI/Anthropic/Stripe/AWS/Slack keys, private keys) anywhere in `*_test.go` or docs — always construct synthetic test tokens via runtime string concatenation (e.g. `"ghp_" + "AbCdEf..."`, `"sk-ant-" + "api03-..."`).

### Architectural Rules

1. **Dependency direction**: `cmd/aggo` -> `internal/commands` -> `internal/domain` -> `internal/adapter` -> `internal/infra`. Lower layers MUST NOT import higher layers (e.g. `internal/domain/*` never imports `internal/commands` or `internal/ui`).
2. **Zero stdout/stderr in `internal/domain/`**: Domain packages must never call `fmt.Print*`, `log.Print*`, or write directly to `os.Stdout`/`os.Stderr`. Return typed values and errors; let `internal/commands` and `internal/ui` format human or `--json` output.
3. **Atomic private state writes**: Sensitive state files (`config.json`, `credentials.json`, `signing.key`, `vault.key`, `secret-vault.json`, `daemon.json`) MUST use `infra.WriteStateFile` (`0700` dir, `0600` temp file + `os.Rename`).
4. **Never serialize raw secrets**: `secrets.Finding.Match` carries `json:"-"` and `privacy.Vault.List()` strips raw `Value`. Keep this invariant in all new structs and JSON envelopes.
5. **Isolated tests**: Tests that touch `$AGIT_HOME`, `~/.omp`, or Git repositories MUST use `t.TempDir()` and `t.Setenv(...)` so they are hermetic and safe under `make test-race`.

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
| `7` | `exitcode.Policy` | `policy` | Security/privacy policy block (e.g. `aggo scan --fail` found secrets). |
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
  "command": "aggo",
  "ok": false,
  "exit_code": 7,
  "category": "policy",
  "error": "detected 1 secret finding(s)"
}
```

> Passing `--json` automatically disables ANSI color (`ui.PlainTheme()`) and sets `AGIT_TUI=0`.

---

## 6. MCP Server & All 8 Tools (`aggo mcp`)

`aggo mcp` runs a newline-delimited stdio **JSON-RPC 2.0** MCP server (`internal/mcp/server.go`, protocol version `2025-03-26`) supporting `initialize`, `ping`, `notifications/initialized`, `tools/list`, and `tools/call`. All 8 tools are registered in `internal/commands/mcp_tools.go` and retain their `agit_*` names for Agent-Git MCP protocol compatibility:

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

## 7. `omp` (`oh-my-pi` v19.6.1) Adapter Invariants (`internal/adapter/omp/omp.go`)

1. **Directory resolution & CWD bucket encoding (`omp.AgentDir()`, `EncodeSessionDirName()`)**:
   1. `OMP_PROFILE` (when set, non-empty, and `!= "default"`) -> `~/.omp/profiles/<profile>/agent`
   2. `PI_CODING_AGENT_DIR` (when set and non-empty) -> `$PI_CODING_AGENT_DIR`
   3. Default -> `~/.omp/agent`
   - Per-project session folders match OMP v19.6.1 `session-paths.ts`: `-tmp` / `-tmp-<rel>` under temp root, `-` / `-<rel>` under home, and `--<CwdSlug(cwd)>--` otherwise (`SessionDirNames()` also checks legacy `--<cwd-slug>--`).
   - Flat session directories from `OMP_SESSION_DIR` and `PI_CODING_AGENT_SESSION_DIR` are also scanned by `Discover()`.
2. **Fixed-width 256-byte Title Slot (`TitleSlotBytes = 256`, `v: 1`)**:
   - Line 1 of modern OMP v19.6.1 JSONL files is `{"type":"title","v":1,"title":"...","updatedAt":"...","pad":"..."}` padded to **exact length 256 bytes** including the trailing `\n` (`255` bytes JSON + `1` byte `\n`).
   - `FormatTitleSlot(title)` strips NULs/invalid UTF-8, collapses whitespace, truncates on UTF-8 rune boundaries if needed, fills `pad` to exact `255` bytes, and appends `\n`.
   - `Parse()` supports modern `v: 1` title slots, legacy space-padded title slots, and legacy files starting directly with `{"type":"session","version":3,...}`.
3. **`activeLeafId` off-branch tracking & `id`/`parentId` tree reconstruction**:
   - Tracks `activeLeafId` on off-branch metadata entries (`model_usage`, `sampling_change`, `credential_pin`) as well as legacy `{"type":"leaf","leafId":"..."}` markers so off-branch writes never truncate active conversation history.
   - `Parse()` walks `parentId` pointers back to the root (cycle-guarded via `visited` map), reverses to root-to-leaf order, and merges non-tree entries in original line order.
4. **Multi-agent `task` subagents, recursive sub-sessions & full message roles**:
   - Extracts parallel `task` subagent result summaries and artifact/patch/session paths, and recursively discovers nested `<stem>/<AgentId>.jsonl` (and `<AgentId>/<Child>.jsonl`) child transcripts via `DiscoverSubSessions()` (skipping `__advisor*` files and symlinks, bounded by `maxSubSessionDepth = 16`).
   - Parses `bashExecution`, `pythonExecution`, `branchSummary`, `compactionSummary`, `fileMention`, `/tan` custom messages, `steering: true` interjections, `redactedThinking`, `anthropicServerTool`, and multimodal content blocks.
5. **Lossless native install vs. cross-runtime render**:
   - `Install()` writes raw bytes verbatim when `sourceRuntime == "omp"` and `len(raw) > 0`; otherwise renders a fresh OMP v19.6.1 JSONL via `Render()` with the 256-byte `v: 1` title slot, Unix ms timestamps, `version: 3` session header, FIFO `toolCallId` pairing, and `n000001`..`nNNNNNN` linked nodes.
   - `sessionID` is sanitized against path traversal and `nil` `session` inputs fail cleanly without panicking.
6. **Skill & hook setup (`aggo setup --runtime omp`)**:
   - Writes `<agent_dir>/skills/agit/SKILL.md` AND `<agent_dir>/extensions/agit-hook.mjs` (listening on `agent_end` and `turn_end`, spawning detached `hooks stop --runtime omp`).

---

## 8. Checklists for Extending `aggo`

### Adding a New Runtime Adapter

- [ ] Create `internal/adapter/<name>/<name>.go` implementing `adapter.Adapter` (verify with `var _ adapter.Adapter = (*Adapter)(nil)`).
- [ ] Export `RuntimeID`, `RuntimeLabel`, `New()`, and `Registration() adapter.RuntimeRegistration` (including short aliases).
- [ ] Implement `Discover()`, `Locate()`, `Parse()`, `Render()`, `Install()`, `RecordClass()`, `StartCommand()`, `ResumeCommand()`, and `SkillDir()`.
- [ ] Sanitize `sessionID` against path traversal in `Install()` and guard against `nil` `session` on cross-runtime installs.
- [ ] Register the adapter in `internal/adapter/all/all.go` inside `RegisterAll()`.
- [ ] Add unit & white-box tests in `internal/adapter/<name>/` covering discover, parse, render round-trip, lossless install, cross-runtime install, path-traversal sanitization, and `nil`-session safety using `t.TempDir()`.
- [ ] If the runtime supports Remote Control supervision, add its harness driver in `internal/rc/harness.go` (`CanonicalRuntime`, `BuildHarnessSpec`, `RuntimeCapabilities`).
- [ ] Update the runtime matrix in `README.md` and run `make test-race && make cover` (maintaining `90.9%+` coverage).

### Adding a New CLI Command

- [ ] Add the Cobra command in the appropriate file under `internal/commands/` (`auth.go`, `repos.go`, `session.go`, `run.go`, `inspect.go`, `view_ctx.go`, `merge.go`, `security.go`, `ops.go`, `analytics.go`, `hub_collab.go`).
- [ ] Keep all business logic in `internal/domain/*` — never put domain logic directly in Cobra `RunE`.
- [ ] Return errors wrapped with `exitcode.Wrap(exitcode.<Category>, err)` for predictable exit codes (`2`..`8`).
- [ ] Emit output exclusively through `app.EmitResult(cmdName, data, plainFn)` so `--json` and human output stay consistent.
- [ ] Add an E2E test in `internal/commands/e2e_test.go` or `parity_extra_test.go` verifying both plain and `--json` output.
- [ ] Document the command and flags in `docs/commands.md` and run `make test-race && make cover`.
