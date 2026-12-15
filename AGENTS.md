# AGENTS.md — Multi-Agent Engineering Playbook & Repository Specification (`aggo`)

> Authoritative engineering playbook and repository specification for AI coding agents (`omp` / `oh-my-pi`, Claude Code, Codex, OpenCode, Pi, Gemini CLI) and human contributors working **on** or **with** **aggo** (`v0.3.5`, `github.com/CeChat/agit-go`), the pure-Go implementation of Agent-Git.
>
> Looking for the concise, task-oriented autonomous agent quick-start, workflow diagram, and fast package lookup table? Start with **[`agent.md`](agent.md)**.

---

## 1. Quick-Reference Metadata

```yaml
software: aggo
binary: aggo
module: github.com/CeChat/agit-go
go_version: "1.24+" # go.mod toolchain: 1.27.5
direct_dependencies: 4 # google/uuid, gorilla/websocket, spf13/cobra, golang.org/x/term
cgo_policy: "CGO_ENABLED=0" # strictly static, zero CGO, zero C-backed SQLite drivers
entrypoint: cmd/aggo/main.go
release_version: "v0.3.5" # release builds inject -X github.com/CeChat/agit-go/internal/commands.Version=<VERSION>
storage_layout: "v1" # Rust AgentGit byte-compatible; reads v1, Rust v0, and legacy Go
packages_tested: 34
whitebox_coverage_baseline: "~89%"
runtimes_supported: 16
first_class_runtime: omp # oh-my-pi v19.6.1 (incl. recursive multi-agent sub-sessions)
mcp_protocol_version: "2025-03-26"
mcp_tools_wired: 8
json_output_schema: "cli-output"
json_output_schema_version: 2
default_agit_home: "~/.agit" # overridable via $AGIT_HOME
default_hub_url: "https://agent-git.com" # overridable via $AGIT_HUB_URL
upgrade_api_env: "AGIT_UPGRADE_API_URL" # overrides GitHub Releases API endpoint
```

### Live End-to-End Verification Matrix (`https://agent-git.com`)

Verified live against `https://agent-git.com` (import, Layout v1 `_object_hash` provenance verification, and authenticated push with rolling token refresh):
- **Codex CLI** (`codex`) — multi-turn agentic sessions
- **OMP CLI** (`omp`) — v19.6.1 parent sessions + parallel `task` multi-agent sub-sessions
- **Pi CLI** (`pi`) — branching JSONL sessions, high-precision cost/timing floats, and shared-env disambiguation
- **OpenCode CLI** (`opencode`) — `opencode export` JSON transcripts (`info` metadata + turns) and zero-CGO `opencode.db` SQLite discovery

---

## 2. Full Repository Directory & Package Specification

All **34 Go packages** and supporting files follow a strict, predictable layout:

| Path | Package(s) / Responsibility |
| :--- | :--- |
| `cmd/aggo/` | `main.go` process entry point: calls `all.RegisterAll()` then `os.Exit(commands.Execute())` + `main_test.go`. |
| `internal/commands/` | Cobra CLI command tree (`root.go`, `auth.go`, `repos.go`, `session.go`, `run.go`, `inspect.go`, `view_ctx.go`, `merge.go`, `security.go`, `ops.go`, `analytics.go`, `hub_collab.go`, `mcp_tools.go`) + E2E, round-trip (`e2e_roundtrip_test.go`), auth, MCP, and RC tests. |
| `internal/domain/install` | Cross-runtime session installation and native restoration orchestration. |
| `internal/domain/meta` | `SessionMeta` schema (`layout: "v1"`, `line`, `kind`, `session: "agit-<40hex>"`, backward-compatible v0/legacy parsing). |
| `internal/domain/privacy` | WebCrypto-compatible AES-256-GCM encrypted secret vault (`vault.go`, `envelope.go`, `policy.go`) with `vaultAAD` and PBKDF2 iteration floor. |
| `internal/domain/query` | Structured local repository search query parser and evaluator (e.g. `runtime:omp keyword`). |
| `internal/domain/redact` | Deterministic redaction of secrets, local paths, email addresses, and IP addresses (`redactor.go`). |
| `internal/domain/refs` | Session and repository ref parser (`owner/repo@branch`, turn/path selectors, `FuzzParseRef`). |
| `internal/domain/repo` | Git-backed AgentGit repository lifecycle (`Init`, `Open`, `Commit`, `ShowSession`, `Log`, `Diff`, branches, remotes). |
| `internal/domain/secrets` | Pattern-rule + Shannon-entropy secret scanner (`rules.go`, `scanner.go`, `FuzzScanText`); `Finding.Match` carries `json:"-"`. |
| `internal/domain/storage` | Rust AgentGit Layout v1 writer (`WriteSession`, `WriteSnapshot`, `PrepareRawLines`, `EnsureAttributes`) and fail-closed v1 / Rust v0 / legacy Go reader (`ReadSession`). |
| `internal/domain/store` | Local adopted session link store (`$AGIT_HOME/store`). |
| `internal/domain/text` | Unicode-safe normalization, CJK-aware tokenization, rune truncation, and search snippet extraction. |
| `internal/domain/transcript` | `WireEnvelope`, `CanonicalizeJSON` (`serde_json`/`ryu-rs` `1e-5` float parity), `ObjectHash`, `WrapLine`/`WrapLines`, and turn/range slicing. |
| `internal/domain/turn` | Turn boundary splitting, deterministic SHA-256 turn hash chain, and turn-level diffing. |
| `internal/domain/workspace` | Workspace-to-repository bindings stored in `$AGIT_HOME/workspaces.json` (locked via `workspaces.lock`). |
| `internal/adapter/` | Unified Session IR (`types.go`: `Session`, `Event`, `Adapter`, `Capability`), thread-safe global registry (`registryMu`), and `ShellQuote`. |
| `internal/adapter/all` | `RegisterAll()` wiring all 16 runtimes + `disambiguation_roundtrip_test.go`. |
| `internal/adapter/omp` | First-class `omp` (`oh-my-pi` v19.6.1) adapter: 256B Title Slot, `activeLeafId`, recursive `DiscoverSubSessions`, `task` subagents, `FuzzOMPParse`. |
| `internal/adapter/pi` | Pi (`pi-coding-agent`) adapter with OMP shared-env disambiguation (`isOMPRecordSignature`, `isUnderOMPHome`) and FIFO `toolCallId` pairing. |
| `internal/adapter/opencode` | OpenCode adapter (`opencode.go`) + zero-CGO `opencode.db` SQLite reader & `.aggo-cache/<id>.json` single-line exporter (`sqlite.go`). |
| `internal/adapter/claudecode` | Claude Code JSONL adapter. |
| `internal/adapter/codex` | Codex CLI JSONL adapter. |
| `internal/adapter/geminicli` | Gemini CLI adapter. |
| `internal/adapter/antigravity` | Antigravity CLI and IDE adapters (`CLIRegistration`, `IDERegistration`). |
| `internal/adapter/extra` | 8 additional runtime adapters (`cursor`, `claude-desktop`, `hermes`, `openclaw`, `workbuddy`, `doubao-work`, `trae`, `trae-cn`). |
| `internal/infra/` | Cross-domain infrastructure: `$AGIT_HOME` paths & `config.json` (`config.go`), `credentials.json` (`credentials.go`), `git` subprocess wrapper (`git.go`), atomic file writes & locking (`lock.go`). |
| `internal/exitcode/` | Stable semantic process exit codes (`0`..`8`) and `CategorizedError`. |
| `internal/ui/` | `cli-output` v2 `--json` envelope (`json.go`), ANSI theme (`theme.go`), tables (`table.go`), prompts (`prompt.go`), transcript rendering (`transcript.go`). |
| `internal/tui/` | Interactive terminal session picker (`picker.go`), scrollable viewer (`viewer.go`), and key bindings (`keys.go`). |
| `internal/hub/` | AgentGit Hub HTTP API client (`client.go` with proactive & reactive `POST /api/auth/refresh`), Git smart-HTTP transport (`git.go` with auth-retry & Bearer redaction), API types (`types.go`). |
| `internal/mcp/` | Stdio JSON-RPC 2.0 MCP server (`server.go`, `types.go`, protocol `2025-03-26`). |
| `internal/protocol/` | Remote Control wire types (`Frame`, `PermissionMode`, `Delivery`, `SessionInfo`, `TurnEvent`). |
| `internal/rc/` | Remote Control daemon `agitd` (`daemon.go`), runtime harness drivers (`harness.go`), thread-safe session supervisor (`supervisor.go`), WS-to-TCP tunnel (`tunnel.go`). |
| `docs/`, `Makefile`, `scripts/` | Architecture/CLI/OMP/Privacy guides (`docs/*.md`), local build/test/fuzz/cross-build targets (`Makefile`), checksum-verified installer (`scripts/install.sh`). |

---

## 3. Layered Architecture & Enforced P0 Invariants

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

### P0 Security & Integrity Invariants (DO NOT REGRESS)

Every invariant below is enforced by white-box regression tests:

1. **Storage Layout v1 byte-compatibility & path-traversal defense (`internal/domain/storage/storage.go`, `internal/domain/transcript/transcript.go`)**:
   - `storage.WriteSession` writes Rust AgentGit Layout v1: `session/meta.json` (`layout: "v1"`, `line`, `kind`, `session: "agit-<40hex>"`), root `LOG` & `VIEW` (40-char lowercase hex IDs, LF-terminated), sharded `events/a/b/c/d/<40hex>` canonical `WireEnvelope` objects, and managed `.gitattributes` (`-text -merge -diff` on `events/**`, `-text -merge` on `LOG`/`VIEW`).
   - `transcript.CanonicalizeJSON` MUST preserve Rust `serde_json` / `ryu-rs` float normalization (including the `1e-5` fixed-point lower bound, e.g. `5.6832e-5` -> `0.000056832`) and exact `WireEnvelope` field order (`_source`, `_session_id`, `_object_hash`, `content`) so `_object_hash` matches `agent-git.com` byte-for-byte.
   - `storage.ReadSession` MUST validate 40-char lowercase hex event IDs in `LOG`/`VIEW` for Layout v1, and preserve fail-closed backward-compatible reads for Rust v0 (`session/log.jsonl`) and legacy Go (`manifest.EventHashes` validated as exact 64-char lowercase hex + re-hash verification + `RawSHA256` verification on `session/raw.jsonl`).
2. **Hub token persistence, rolling refresh & Bearer redaction (`internal/hub/client.go`, `internal/hub/git.go`, `internal/infra/credentials.go`)**:
   - `aggo login` device-code polling MUST persist `refresh_token` and `refresh_expires_at` alongside `access_token` in `$AGIT_HOME/credentials.json` (`0600`).
   - `hub.Client` MUST proactively refresh tokens expiring within `60s` (`refreshLeeway`) via `POST /api/auth/refresh`, automatically retry once on HTTP `401` or Git smart-HTTP auth errors (`push`, `fetch`, `clone`), serialize refreshes with `refreshMu`, and check disk for an already-rotated token before replaying a single-use `refresh_token`.
   - Git subprocess errors MUST redact `Authorization: Bearer ...` headers before surfacing to users or logs.
3. **Vault AAD binding & PBKDF2 iteration floor (`internal/domain/privacy/vault.go`, `envelope.go`)**:
   - Encrypted vault payloads MUST authenticate with the fixed Additional Authenticated Data constant `vaultAAD = "agit-secret-vault-v1"` via `EncryptEnvelope(..., []byte(vaultAAD))` and `DecryptEnvelopeWithAAD(..., []byte(vaultAAD))` so envelopes cannot be swapped across contexts.
   - Passphrase-derived vaults MUST enforce the PBKDF2-HMAC-SHA256 iteration floor (`minPBKDF2Iterations = 10_000`, default `pbkdf2Iterations = 210_000`) and reject any on-disk vault specifying fewer iterations.
4. **Adapter concurrency, path sanitization & nil-session safety (`internal/adapter/*`)**:
   - Global registry mutations and lookups (`adapter.Register`, `All`, `Normalize`, `Get`, `RuntimeLabel`) MUST hold `registryMu` (`sync.RWMutex`) so concurrent registration/read paths remain race-free under `go test -race`.
   - Every adapter's `Install()` MUST sanitize `sessionID` against path traversal (stripping/rejecting `/`, `\`, `..`, and control characters) before constructing destination filenames.
   - All 16 adapters MUST handle `nil` `session` safely during cross-runtime `Install()` (returning a clean error rather than panicking).
5. **Zero-CGO static discipline & single-line record compatibility**:
   - Never add CGO dependencies or break `CGO_ENABLED=0` cross-compilation.
   - All adapter-emitted raw transcripts (including OpenCode's `.aggo-cache/<id>.json` exported from `opencode.db`) MUST be compact single-line JSON records compatible with Layout v1 line-splitting (`storage.PrepareRawLines`, `transcript.WrapLines`, Rust AgentGit `SplitRecords`).
6. **GitHub Push Protection (synthetic secrets in tests & docs)**:
   - Never commit contiguous synthetic secret literals matching real provider token formats (GitHub PATs, OpenAI/Anthropic/Stripe/AWS/Slack keys, private keys) anywhere in `*_test.go` or docs — always construct synthetic test tokens via runtime string concatenation (e.g. `"ghp_" + "AbCdEf..."`, `"sk-ant-" + "api03-..."`).

### Architectural Conventions

1. **Dependency direction**: `cmd/aggo` -> `internal/commands` -> `internal/domain` -> `internal/adapter` -> `internal/infra`. Lower layers MUST NOT import higher layers (`internal/domain/*` never imports `internal/commands` or `internal/ui`).
2. **Zero stdout/stderr in `internal/domain/`**: Domain packages must never call `fmt.Print*`, `log.Print*`, or write directly to `os.Stdout`/`os.Stderr`. Return typed values and errors; let `internal/commands` and `internal/ui` format human or `--json` output.
3. **Atomic private state writes**: Sensitive state files (`config.json`, `credentials.json`, `signing.key`, `vault.key`, `secret-vault.json`, `daemon.json`) MUST use `infra.WriteStateFile` (`0700` dir, `0600` temp file + `os.Rename`).
4. **Never serialize raw secrets**: `secrets.Finding.Match` carries `json:"-"` and `privacy.Vault.List()` strips raw `Value`. Preserve this invariant in all new structs and JSON envelopes.
5. **Hermetic tests**: Tests that touch `$AGIT_HOME`, `~/.omp`, `~/.pi`, `~/.local/share/opencode`, or Git repositories MUST use `t.TempDir()` and `t.Setenv(...)` so they are isolated and safe under `go test -race`.

---

## 4. Security, Privacy & Redaction Rules

- **Secret Scanning (`internal/domain/secrets`)**: Combines provider-specific regex rules (`rules.go`) with Shannon entropy detection (`scanner.go`). `aggo scan --fail` exits with `exitcode.Policy` (`7`) when findings exist.
- **Deterministic Redaction (`internal/domain/redact`)**: `redact.Default().RedactSession(sess)` deterministically masks detected secrets, local filesystem paths, emails, and IP addresses (used by `aggo context --redact`, `aggo export`, and share flows).
- **Encrypted Vault & Provenance (`internal/domain/privacy`)**: AES-256-GCM envelopes are WebCrypto-compatible, bound with `vaultAAD = "agit-secret-vault-v1"`, and paired with Ed25519 commit provenance signing (`signing.key`, `0600`).
- **Fail-Closed Defaults**: Missing/corrupt hashes, invalid event IDs, low PBKDF2 iteration counts, or path-traversal attempts MUST fail with an explicit error rather than silently degrading.

---

## 5. Testing, Fuzzing & Release Discipline

Current quality baseline: **~89% white-box statement coverage across 34 packages**, zero data races under `-race`.

### Essential `Makefile` & Go Commands

| Task | Command |
| :--- | :--- |
| Static analysis (`go vet`) | `make vet` (`go vet ./...`) |
| Full vet + race-checked test suite | `make test-race` (`go vet ./... && go test -race -count=1 ./...`) |
| White-box coverage report (34 packages) | `make cover` |
| Run all discovered fuzz targets (`FUZZTIME=5s`) | `make fuzz` |
| Cross-runtime disambiguation & round-trip tests | `go test -race -count=1 -v ./internal/adapter/all/... ./internal/commands/... -run 'TestOMPPiSharedEnvDisambiguation\|TestOMPMultiAgentRichCrossRuntimeRoundTrip\|TestE2EMultiRuntimeRoundtrip'` |
| Cross-compile all 5 static release targets | `make cross-build` |
| Local static binary build | `make build` (`CGO_ENABLED=0 go build -trimpath -ldflags "..." -o aggo ./cmd/aggo`) |
| Production stripped build | `CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o dist/aggo ./cmd/aggo` |

### Fuzz Targets (`make fuzz`)

| Package | Fuzz Function | Scope |
| :--- | :--- | :--- |
| `internal/adapter/omp` | `FuzzOMPParse` | OMP v19.6.1 JSONL, 256-byte Title Slot, `activeLeafId`, and tree reconstruction |
| `internal/domain/refs` | `FuzzParseRef` | `owner/repo@branch`, turn selectors, and path selectors |
| `internal/domain/secrets` | `FuzzScanText` | Secret scanner pattern rules and Shannon entropy bounds |

### CI & Release Matrix (`.github/workflows/ci.yml` & `.github/workflows/release.yml`)

| Workflow / Job | Runner | Matrix / Targets | Verification Steps |
| :--- | :--- | :--- | :--- |
| `ci.yml` / `test` | `ubuntu-latest` | Go from `go.mod` | `gofmt -l .` check -> `go mod verify` -> `go vet ./...` -> `go test -race -count=1 ./...` -> CLI (`--version`, `doctor`, `init`, `status`, `upgrade`, `rc capabilities`) & 8-tool MCP stdio contract smoke test |
| `ci.yml` / `build` | `ubuntu-latest` | 5 static targets: `x86_64-unknown-linux-musl`, `aarch64-unknown-linux-musl`, `x86_64-apple-darwin`, `aarch64-apple-darwin`, `x86_64-pc-windows-msvc` | `CGO_ENABLED=0 go build -trimpath -ldflags="-s -w"` -> `file`/`objdump -T`/`readelf -d` arch, zero-`GLIBC_` (amd64), and zero-`NEEDED` (arm64) checks -> Docker/QEMU smoke test on `alpine:3`, `debian:11`, `ubuntu:24.04` |
| `release.yml` / `source` -> `build` -> `release` | `ubuntu-latest` | Triggered on `v*` / `aggo-v*` tags or `workflow_dispatch` (`build_only` supported) | Immutable commit & semver/prerelease resolution -> 5-target static build with `-X github.com/CeChat/agit-go/internal/commands.Version=<VERSION>` + arch/linkage (`objdump -T` & `readelf -d`) + 3-distro container smoke test -> package `aggo-<VERSION>-<target>.tar.gz` (containing `aggo` / `aggo.exe`) + `SHA256SUMS` (5 lines) -> GitHub Release + `prerelease`/`make_latest` PATCH |

---

## 6. CLI & MCP Protocol Contracts

### Semantic Exit Codes (`internal/exitcode`)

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

### `--json` Output Envelope (`internal/ui/json.go`)

Every command invoked with `--json` emits a single indented JSON document conforming to `ui.JSONEnvelope` (and automatically disables ANSI color and sets `AGIT_TUI=0`):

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

On failure (`ok: false`), `data` is omitted and `error` carries the diagnostic message alongside the semantic `exit_code` and `category`.

### MCP Server & All 8 Tools (`aggo mcp`)

`aggo mcp` runs a newline-delimited stdio **JSON-RPC 2.0** MCP server (`internal/mcp/server.go`, protocol version `2025-03-26`) supporting `initialize`, `ping`, `notifications/initialized`, `tools/list`, and `tools/call`. All 8 tools are registered in `internal/commands/mcp_tools.go` with `agit_*` names for Agent-Git MCP protocol compatibility:

| Tool Name | Purpose | Key Input Parameters |
| :--- | :--- | :--- |
| `agit_status` | List all adopted agent session links in the local `$AGIT_HOME/store`. | `{}` |
| `agit_discover` | Discover native agent sessions on disk for a specific runtime (`omp`, `claude-code`, `codex`, `opencode`, `pi`, `gemini-cli`) or all runtimes. | `runtime` (optional string) |
| `agit_log` | Show commit history for a saved session ref (`owner/repo@branch`). | `ref` (optional string), `limit` (optional int) |
| `agit_show` | Retrieve normalized session IR, metadata, and Markdown summary for a saved session ref. | `ref` (**required** string) |
| `agit_search` | Search across local AgentGit repositories using structured query syntax (e.g. `runtime:omp keyword`). | `query` (**required** string), `limit` (optional int) |
| `agit_context` | Generate a compact LLM-ready handoff context summary for a saved session ref. | `ref` (**required** string), `max_turns` (optional int), `redact` (optional bool) |
| `agit_diff` | Compute a turn-level diff between a base ref and a target ref. | `base` (**required** string), `target` (**required** string) |
| `agit_scan` | Scan a saved session ref (`owner/repo@branch`) for secrets and credentials. | `ref` (**required** string) |

---

## 7. Runtime Adapter Specifications (`omp`, `pi`, `opencode`)

### `omp` (`oh-my-pi` v19.6.1) (`internal/adapter/omp/omp.go`)

1. **Directory resolution & CWD bucket encoding (`omp.AgentDir()`, `EncodeSessionDirName()`)**:
   - Precedence: `OMP_PROFILE` (non-empty and `!= "default"`) -> `~/.omp/profiles/<profile>/agent` > `PI_CODING_AGENT_DIR` -> `$PI_CODING_AGENT_DIR` > `~/.omp/agent`.
   - Per-project session folders match OMP v19.6.1 `session-paths.ts`: `-tmp` / `-tmp-<rel>` under temp root, `-` / `-<rel>` under home, and `--<CwdSlug(cwd)>--` otherwise. Flat session directories from `OMP_SESSION_DIR` and `PI_CODING_AGENT_SESSION_DIR` are also scanned by `Discover()`.
2. **Fixed-width 256-byte Title Slot (`TitleSlotBytes = 256`, `v: 1`)**:
   - Line 1 of modern OMP v19.6.1 JSONL files is `{"type":"title","v":1,"title":"...","updatedAt":"...","pad":"..."}` padded to **exact length 256 bytes** (`255` bytes JSON + `\n`).
   - `FormatTitleSlot(title)` strips NULs/invalid UTF-8, collapses whitespace, truncates on UTF-8 rune boundaries, pads to `255` bytes, and appends `\n`. `Parse()` supports modern `v: 1`, legacy space-padded title slots, and legacy `{"type":"session","version":3,...}` headers.
3. **`activeLeafId` off-branch tracking & `id`/`parentId` tree reconstruction**:
   - Tracks `activeLeafId` on off-branch metadata entries (`model_usage`, `sampling_change`, `credential_pin`) and legacy `{"type":"leaf","leafId":"..."}` markers; walks `parentId` back to root with cycle guarding (`visited` map).
4. **Multi-agent `task` subagents, recursive sub-sessions & full message roles**:
   - Extracts parallel `task` subagent result summaries and artifact/patch/session paths, recursively discovers nested `<stem>/<AgentId>.jsonl` child transcripts via `DiscoverSubSessions()` (skipping `__advisor*` and symlinks, bounded by `maxSubSessionDepth = 16`), and parses `bashExecution`, `pythonExecution`, `branchSummary`, `compactionSummary`, `fileMention`, `/tan` custom messages, `steering: true` interjections, `redactedThinking`, `anthropicServerTool`, and multimodal content blocks.
5. **Lossless native install vs. cross-runtime render & hooks**:
   - `Install()` writes raw bytes verbatim when `sourceRuntime == "omp"` and `len(raw) > 0`; otherwise renders a fresh OMP v19.6.1 JSONL via `Render()` with the 256-byte `v: 1` title slot, Unix ms timestamps, `version: 3` session header, FIFO `toolCallId` pairing, and `n000001`..`nNNNNNN` linked nodes.
   - `aggo setup --runtime omp` writes `<agent_dir>/skills/agit/SKILL.md` and `<agent_dir>/extensions/agit-hook.mjs`.

### `pi` Shared-Env Disambiguation (`internal/adapter/pi/pi.go`)

- Because OMP and Pi can share `PI_CODING_AGENT_DIR` / `PI_CODING_AGENT_SESSION_DIR`, both adapters enforce `isUnderOMPHome` and `isOMPRecordSignature` so OMP-exclusive transcripts are never misattributed to Pi (and vice versa).
- `pi.Render()` uses FIFO `toolCallId` pairing matching `omp.Render()`.

### `opencode` Zero-CGO SQLite (`internal/adapter/opencode/sqlite.go`)

- Discovers sessions directly from `~/.local/share/opencode/opencode.db` with zero CGO via read-only `sqlite3` CLI, `python3` stdlib `sqlite3`, or `opencode export` fallback (`sqliteCmdTimeout = 10s`).
- Materializes compact single-line JSON exports under `<dataDir>/.aggo-cache/<sanitized-id>.json` (`0600`) refreshed against `time_updated`, ensuring full Layout v1 `SplitRecords` / `transcript.WrapLines` compatibility alongside `reasoning` blocks, `info.time.created` millisecond timestamps, and tool error parsing.

---

## 8. Contributor Extension Checklists

### Adding a New Runtime Adapter

- [ ] Create `internal/adapter/<name>/<name>.go` implementing `adapter.Adapter` (`var _ adapter.Adapter = (*Adapter)(nil)`).
- [ ] Export `RuntimeID`, `RuntimeLabel`, `New()`, and `Registration() adapter.RuntimeRegistration` (including short aliases).
- [ ] Implement all 13 `adapter.Adapter` methods; sanitize `sessionID` against path traversal and guard against `nil` `session` in `Install()`.
- [ ] Emit compact single-line JSON records for Layout v1 `SplitRecords` / `transcript.WrapLines` compatibility.
- [ ] Register the adapter in `internal/adapter/all/all.go` inside `RegisterAll()`.
- [ ] Add unit, white-box, and cross-runtime round-trip tests (`t.TempDir()` / `t.Setenv()`).
- [ ] If the runtime supports Remote Control supervision, add its harness driver in `internal/rc/harness.go` (`CanonicalRuntime`, `BuildHarnessSpec`, `RuntimeCapabilities`).
- [ ] Update the runtime matrix in `README.md` and run `make vet && make test-race && make cover`.

### Adding a New CLI Command

- [ ] Add the Cobra command in the appropriate file under `internal/commands/` (`auth.go`, `repos.go`, `session.go`, `run.go`, `inspect.go`, `view_ctx.go`, `merge.go`, `security.go`, `ops.go`, `analytics.go`, `hub_collab.go`).
- [ ] Keep all business logic in `internal/domain/*` — never put domain logic directly in Cobra `RunE`.
- [ ] Wrap errors with `exitcode.Wrap(exitcode.<Category>, err)` for predictable exit codes (`2`..`8`).
- [ ] Emit output exclusively through `app.EmitResult(cmdName, data, plainFn)` so `--json` and human output stay consistent.
- [ ] Add E2E tests in `internal/commands/e2e_test.go` or `parity_extra_test.go` covering both plain and `--json` modes.
- [ ] Document the command and flags in `docs/commands.md` and run `make vet && make test-race && make cover`.

### Adding a New MCP Tool

- [ ] Register the tool in `RegisterAllMCPTools` (`internal/commands/mcp_tools.go`) with explicit JSON Schema `InputSchema` and `agit_*` naming.
- [ ] Return `mcp.JSONResult(...)` on success and `mcp.ErrorResult(...)` on operational failure without writing to `os.Stdout`.
- [ ] Add contract tests in `internal/commands/hub_mcp_test.go` and `internal/commands/mcp_tools_error_test.go`, and update both `agent.md` and `AGENTS.md`.

---

## 9. Documentation Cross-Links

- **[`agent.md`](agent.md)** — AI Coding Agent Operating Manual (invariants, workflow diagram, fast package lookup, adapter checklist, MCP/`context`/`echo` contract)
- **[`README.md`](README.md)** — Project overview, installer, live verification matrix, 16-runtime capability matrix, release contract
- **[`CHANGELOG.md`](CHANGELOG.md)** — Full release history (`v0.3.0` through `v0.3.5`)
- **[`docs/architecture.md`](docs/architecture.md)** — Layered architecture, Storage Layout v1, Hub token refresh, hash chain, IR & CI/Release pipelines
- **[`docs/omp-guide.md`](docs/omp-guide.md)** — First-class `omp` (`oh-my-pi` v19.6.1) integration, multi-agent sub-sessions, hooks, and RC supervision
- **[`docs/commands.md`](docs/commands.md)** — Complete CLI command reference, flags, exit codes, and JSON output examples
- **[`docs/privacy-and-rc.md`](docs/privacy-and-rc.md)** — Secret scanning, deterministic redaction, AES-256-GCM envelopes, and `agitd` RC daemon
