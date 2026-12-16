# Changelog

All notable changes to **aggo** (`github.com/CeChat/agit-go`) will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [0.4.0] - 2026-12-15

### Added
- **Native support for all 16 AI coding runtimes (zero CGO)**: Replaced all 8 placeholder adapters (`cursor`, `claude-desktop`, `hermes`, `openclaw`, `workbuddy`, `doubao-work`, `trae`, `trae-cn`) with native session discovery and parsers, and deepened `claude-code`, `codex`, `opencode` (V2 `session_v2` + `parent_id` subagents), `gemini-cli` (`projects.json` + `$patch`/`$rewindTo`/`$set` replay), `pi` (base64 `UserImage`), and `antigravity` (step-based JSONL + dual-root disambiguation), while preserving first-class `omp` v19.6.1 multi-agent support.
- **Core domain, privacy, secrets & multi-runtime installer**:
  - Expanded secret scanner to 249 Gitleaks + AgentGit rules with `PolicyStore` (`status`/`review`/`allow`/`unallow`/`block`) and stdin scanning.
  - Added v2 hybrid X25519 + HKDF-SHA256 + AES-256-GCM `PrivacyEnvelopeV2` (backward-compatible with v1 decrypt), encrypted `RedactionDictionary`, `EvaluateAccess`, `LocalReadBudget`, and `ComposeView`.
  - Added full upstream query syntax (`in:prompt|reply|tool|output|edit|summary`, `turns:>N`, `is:public|private|encrypted|local_only|fork`, `tool:`, `path:`, CJK tokenization).
  - Added idempotent Hooks and MCP auto-registration across 9 runtimes, plus `AGENTS.md` generation, `bash`/`zsh`/`fish` completions, and command subskills.
  - Added `session/meta.json` upstream fields (`session_privacy`, `committer_account`, `fork_origin`, `cwd_state`), file-line CRUD, memory 3-way merge/`distill`/`sync`, `.git/AGIT_MERGE_TX` lock, lock-free worktree pointer reader, pooled `git cat-file --batch` reader, Git LFS pointers, and `StopJournal`.
- **Full Hub API, Git LFS, RC (`agitd`) & MCP contract**:
  - Expanded `internal/hub` with remote PRs, repo/org collaborators & invitations, share listing/revocation, privacy vault/key exchange/grants/publication preview & 2-step visibility, scoped/paginated Hub search, activity & monthly reports, peer device control plane, and pure-Go Git LFS batch upload/download.
  - Wired full RC daemon RPCs (`sources`, `local`, `cloud`, `revoke`, `grant`/`ungrant`/`grants`, `tunnel`, `land`, `terminal.*`, `approval.*`), `0600` Unix domain socket / Windows IPC, pure-Go Linux `/dev/ptmx` PTY, outbound Hub WebSocket relay, grant store, approval queue, and 5 bidirectional runtime harness adapters.
  - Aligned MCP server with the 8 upstream unprefixed tools (`activity`, `search`, `show`, `view`, `status`, `commit`, `rc_status`, `rc_list`) with legacy `agit_*` aliases preserved.
- **Full CLI, TUI & UI parity**:
  - Added global `-C`/`--directory` and `--json-version`, top-level `save`, `overview`, `distill`, `__push-automatic`, and full subcommand trees under `file`, `memory`, `pr`, `repo`, `org`, `privacy`, `secrets`, `share`, `branch`, `merge`, `project`, `month`, `repair`, `hooks`, and `rc`, plus deepened `on`/`off`, `push`, `search`, `setup`, `upgrade`, `doctor`, and `export`.
  - Added 11 headless-testable TUI screens (`adopt`, `configuration`, `history`, `initialize`, `naming`, `repos`, `selector`, `sessions`, `sharing`, `timeline`, `transcript`) and UI v2 formatters (`EnvelopeV2`/`FormatJSONV2`, `PrivacyPreviewRenderer`, `PublicationReportRenderer`).

## [0.3.5] - 2026-12-15

### Security & Hardening
- **Remote Control (`agitd`) daemon hardening**: Require bearer token authentication on daemon HTTP/WebSocket endpoints, enforce CSWSH/origin validation on WebSocket upgrades, and terminate supervised child process groups cleanly on shutdown.
- **Hub Git transport & credential locking**: Pass Hub Git authentication via `GIT_CONFIG_*` environment variables instead of CLI arguments, add `--` option separators on Git subcommands, and guard credential reads/rotations with cross-process file locking.
- **CLI credential redaction**: Redact raw access and refresh tokens from `aggo login --json` output envelopes.
- **Repository & org path-traversal defense**: Validate and reject traversal segments in `repo.Open`, `RepoDir`, and `org` commands before resolving local filesystem paths.
- **Privacy & secret redaction hardening**: Redact full multi-line PEM private key blocks end-to-end, harden `agit:allow-secret` suppression handling, and enforce fail-closed privacy policy evaluation.

### Fixed
- **OpenCode SQLite URI escaping & atomic cache**: Properly escape SQLite URI paths when opening `opencode.db` read-only and write `.aggo-cache` exports atomically.
- **OMP / Pi leaf & parallel tool-call handling**: Fix `activeLeafId` tree reconstruction edge cases and parallel tool-call pairing in OMP and Pi adapters.
- **`aggo scan --fail --json` single envelope**: Emit a single valid `cli-output` v2 JSON envelope on policy failure instead of duplicate output.

### Changed
- **CI, Release & Build hygiene**: Add `gofmt -l .` and `go mod verify` checks to `ci.yml`; verify zero dynamic `NEEDED` entries on `aarch64-unknown-linux-musl` static binaries via `readelf -d` in `ci.yml` and `release.yml`; update `Makefile` default `VERSION` fallback to `0.3.5` and wire `test-race` to depend on `vet`; ignore `/aggo` and `/aggo.exe` in `.gitignore`; and sync `README.md`, `agent.md`, `AGENTS.md`, and `docs/commands.md` with current code and MCP schemas.

## [0.3.4] - 2026-12-15

### Added
- **Zero-CGO OpenCode SQLite (`opencode.db`) discovery & export**: Discover and cache sessions directly from `~/.local/share/opencode/opencode.db` with zero CGO and zero external Go dependencies (read-only `sqlite3` CLI / `python3` stdlib `sqlite3` / `opencode export` fallback), emitting compact single-line JSON exports compatible with layout v1 `SplitRecords`, plus `reasoning` block, `info.time.created` millisecond timestamp, and tool error parsing.
- **OMP / Pi shared-environment disambiguation & round-trip test suite**: Disambiguate OMP vs Pi transcripts under shared `PI_CODING_AGENT_DIR` / `PI_CODING_AGENT_SESSION_DIR` via OMP record signatures (`isOMPRecordSignature`, `isUnderOMPHome`), add FIFO `toolCallId` pairing in `pi.Render()`, and add cross-runtime round-trip tests (`omp`, `pi`, `codex`, `claude-code`, `opencode`).

### Changed
- **Documentation sync**: Updated `README.md`, `AGENTS.md`, `agent.md`, and `docs/{architecture,commands,omp-guide}.md` to reflect layout v1, persistent Hub login with automatic token refresh, OMP v19.6.1 multi-agent support, and live verification across OMP, Pi, Codex, and OpenCode.

## [0.3.3] - 2026-12-15

### Added
- **Persistent Hub login & automatic token refresh**: Persist `refresh_token` and `refresh_expires_at` in `~/.agit/credentials.json`, proactively refresh tokens expiring within 60 seconds via `POST /api/auth/refresh`, and automatically retry once on HTTP `401` or Git smart-HTTP auth errors (`push`, `fetch`, `clone`) with mutex and disk-rotation protection.
- **OMP v19.6.1 universal agentic & multi-agent support**:
  - Extract `task` subagent result summaries and artifact/patch/session paths, and add recursive `DiscoverSubSessions()` for nested `<stem>/<AgentId>.jsonl` child sessions.
  - Parse `bashExecution`, `pythonExecution`, `branchSummary`, `compactionSummary`, `fileMention`, `/tan` custom messages, `steering: true` interjections, `redactedThinking`, `anthropicServerTool`, and multimodal content blocks.
  - Track `activeLeafId` so off-branch entries (`model_usage`, `sampling_change`, `credential_pin`) never truncate active history, align the 256-byte Title Slot (`v: 1`, `updatedAt`, `pad`) and Unix ms timestamps, match OMP v19.6.1 CWD directory encoding, and use FIFO `toolCallId` pairing in `Render()`.

### Fixed
- **`ryu-rs` fixed-point threshold in `CanonicalizeJSON`**: Use `1e-5` as the fixed-point lower bound (formatting e.g. `5.6832e-5` as `0.000056832`) for byte-identical `_object_hash` verification against `agent-git.com` (verified live on real OMP multi-agent parent + subagent sessions, Pi, and Codex agentic sessions).

## [0.3.2] - 2026-12-15

### Added
- **Storage layout v1 writer**: Emit Rust AgentGit storage layout v1 (`session/meta.json` with `layout: "v1"`, `line`, `kind`, and `session: "agit-<40hex>"`; root `LOG`, `VIEW`, `.gitattributes`; and sharded `events/a/b/c/d/<40hex>` canonical `WireEnvelope` objects) while preserving read compatibility with v0 and legacy layouts.

### Fixed
- **Byte-identical `_object_hash` parity with `agent-git.com`**: Align `CanonicalizeJSON` float normalization with default Rust `serde_json`/`ryu` rounding so provenance verification succeeds on high-precision cost/timing floats (verified live across Codex CLI, OMP CLI, Pi CLI, and OpenCode CLI).
- **Live Hub repository & push flow**: Send `public` boolean and parse `agent_id`/`web_url` in `CreateRepo`, auto-configure the `origin` remote when missing on `aggo push`, and redact `Authorization: Bearer` headers from Git error output.
- **OpenCode export metadata parsing**: Read top-level `info` metadata (`id`, `directory`, `title`) from `opencode export` JSON transcripts.

## [0.3.1] - 2026-12-15

### Fixed
- **`aggo login` device flow polling**: loop on `authorization_pending` according to the server-returned `interval` until browser authorization completes, times out (`expires_in`), or the context is canceled (verified live against `https://agent-git.com`).
- **Hub device token schema**: parse `access_expires_at` returned by `POST /api/auth/device/token` in addition to `expires_at` and `expires_in`.

## [0.3.0] - 2026-12-15

### Added
- **Complete Go implementation (`aggo`) of `Einsia/agent-git`**: Clean-room, dependency-minimal Go implementation hosted at `github.com/CeChat/agit-go`, compiled as a single static binary (`aggo` / `aggo.exe`, `CGO_ENABLED=0`) for Linux, macOS, and Windows.
- **First-class `omp` (`oh-my-pi`) support**:
  - 256-byte CJK-safe title slot encoding and preservation.
  - Full session tree branching, compaction, and interjection handling.
  - Profile-aware agent directory resolution (`OMP_PROFILE` > `PI_CODING_AGENT_DIR` > `~/.omp/agent`).
  - `aggo setup --runtime omp` installing `SKILL.md` and the `extensions/agit-hook.mjs` auto-save hook.
- **16 runtime adapters**: Unified session IR (`adapter.Adapter`) supporting `omp`, `pi`, `claude-code`, `codex`, `opencode`, `gemini-cli`, `antigravity-cli`, `antigravity-ide`, `cursor`, `claude-desktop`, `hermes`, `openclaw`, `workbuddy`, `doubao-work`, `trae`, and `trae-cn`.
- **Full CLI and 8-tool MCP stdio server**:
  - Complete Git-backed session lifecycle commands (`aggo init`, `import`, `commit`, `status`, `log`, `show`, `diff`, `search`, `resume`, `scan`, `doctor`, `setup`, `upgrade`, `rc`, `mcp`).
  - JSON-RPC 2.0 stdio MCP server (`aggo mcp`) exposing all 8 protocol-compatible tools: `agit_status`, `agit_discover`, `agit_log`, `agit_show`, `agit_search`, `agit_context`, `agit_diff`, and `agit_scan`.
- **AES-256-GCM encrypted secret vault & deterministic redaction**:
  - Secret scanner (pattern rules + Shannon entropy) paired with deterministic redaction of secrets, local paths, emails, and IPs.
  - WebCrypto-compatible AES-256-GCM encrypted vault and envelope sharing, alongside Ed25519-signed commit provenance.
- **Remote Control (`aggo rc`) supervisor daemon (`agitd`)**:
  - HTTP + WebSocket daemon with supervised RPC orchestration (`omp`, `pi`, `claude-code`, `codex`, `opencode`, `antigravity-cli`), live steering, capability reporting, and tunnel support.
- **CI, Release & Developer Experience**:
  - 5-target static GitHub Actions CI and Release workflows (`x86_64-unknown-linux-musl`, `aarch64-unknown-linux-musl`, `x86_64-apple-darwin`, `aarch64-apple-darwin`, `x86_64-pc-windows-msvc`) publishing `aggo-<VERSION>-<target>.tar.gz` archives (containing `aggo` / `aggo.exe`) and `SHA256SUMS`.
  - Multi-distro container smoke tests (`alpine:3`, `debian:11`, `ubuntu:24.04`, including QEMU `linux/arm64`) verifying zero-GLIBC static execution.
  - POSIX shell installer (`scripts/install.sh`) with SHA-256 verification, Go install (`go install github.com/CeChat/agit-go/cmd/aggo@v0.3.0`), and `Makefile` developer workflow.

### Security & Testing
- Achieved **90.9% white-box test coverage** across packages with race-detector CI verification.
- Completed **P0 security and integrity hardening** covering secret scanning/redaction boundaries, cryptographic envelope/signature verification, path traversal safeguards, and atomic file writes.
