# aggo CLI Reference & Cookbook

Complete, task-oriented CLI reference for **aggo v0.3.5** (`github.com/CeChat/agit-go`) — lossless, Git-backed version control, secret scanning, and cross-runtime resume for AI coding agent sessions across 16 runtimes (including `omp` / `oh-my-pi`, `pi`, `claude-code`, `codex`, `opencode`, `gemini-cli`, and `antigravity-cli`).

---

## Quick Cheat Sheet ("I want to...")

| I want to... | Command |
| :--- | :--- |
| Sign in to AgentGit Hub | `aggo login` |
| Start tracking sessions in this project | `aggo init myuser/my-project --auto-save` |
| Install agent skills & auto-save hooks (e.g. OMP) | `aggo setup --runtime omp` |
| See all native sessions found on disk | `aggo import` |
| Adopt an OMP session into my repo | `aggo import <session-id> --from omp --onto myuser/my-project@main` |
| Snapshot new turns from an adopted session | `aggo commit -m "Finish auth refactor"` |
| Inspect a saved transcript (with tool outputs) | `aggo show myuser/my-project@main --tools` |
| Open the interactive scrollable transcript viewer | `aggo view myuser/my-project@main` |
| See which files an agent edited | `aggo file myuser/my-project@main` |
| Compare turn histories across two branches | `aggo diff myuser/my-project@main experiment` |
| Fork a session to try a different approach | `aggo fork myuser/my-project@main try-alt-fix` |
| Resume an OMP session inside Claude Code or Codex | `aggo resume myuser/my-project@main --as claude-code` |
| Auto-fork a tag/historical snapshot & get launch cmd | `aggo run myuser/my-project@v1 --as omp` |
| Scan a session for leaked secrets (CI-friendly) | `aggo scan myuser/my-project@main --fail` |
| Push my session branch to Hub | `aggo push myuser/my-project@main` |
| Pull a teammate's session branch from Hub | `aggo pull myuser/my-project@main` |
| Generate a compact LLM handoff summary | `aggo context myuser/my-project@main --max-turns 10 --redact` |
| Start the Remote Control daemon (`agitd`) | `aggo rc start --addr 127.0.0.1:8787` |
| Check local environment, keys & runtimes | `aggo doctor` |

---

## Session Lifecycle Overview

```mermaid
flowchart LR
    NATIVE["Native Agent Session (OMP, Pi, Claude Code, Codex, OpenCode)"]
    IMPORT["aggo import --from <rt>"]
    COMMIT["aggo commit -m '...' (Signed Layout v1)"]
    BRANCH["aggo branch / aggo fork"]
    HUB["AgentGit Hub (aggo push / aggo pull)"]
    RESUME["aggo resume <ref> --as <other-runtime>"]
    OTHER["Target Runtime (Lossless Same-RT or IR Cross-RT)"]

    NATIVE --> IMPORT
    IMPORT --> COMMIT
    COMMIT --> BRANCH
    BRANCH --> HUB
    HUB --> RESUME
    BRANCH --> RESUME
    RESUME --> OTHER
```

---

## Global Flags & Target Ref Syntax

Every `aggo` command accepts these persistent flags:

| Flag | Short | Env Override | Effect |
| :--- | :---: | :--- | :--- |
| `--json` | — | — | Emit a single structured `cli-output` v2 JSON envelope (implies `--no-color` and `--no-tui`). |
| `--no-color` | — | `NO_COLOR=1` | Disable ANSI terminal colors. |
| `--no-tui` | — | `AGIT_TUI=0` | Disable interactive TUI pickers/viewers and print plain tables. |
| `--tui` | — | `AGIT_TUI=1` | Request interactive terminal UI (requires an attached TTY; disabled by `--no-tui`, `AGIT_TUI=0`, or `--json`). |
| `--quiet` | `-q` | `AGIT_QUIET=1` | Suppress non-essential output. |
| `--yes` | `-y` | `AGIT_YES=1` | Assume "yes" for interactive confirmation prompts. |
| `--version` | `-v` | — | Print the CLI version (e.g. `aggo version 0.3.5`). |

Running bare `aggo` with no subcommand opens the interactive session picker (or prints an adopted-sessions table when `--no-tui`, non-TTY, or `--json` is active).

### Target Ref Resolution (`[owner/repo@ref]`)

When a command accepts `[owner/repo@ref]`, `aggo` resolves it in order:
1. **Explicit ref**: `owner/repo@branch`, `owner/repo@tag`, or `owner/repo@main~2` (defaults branch to `main` if `@ref` is omitted).
2. **Partial branch ref**: `@branch` combined with the active workspace binding for the current directory.
3. **Current directory binding**: Created by `aggo init` or `aggo project bind`.
4. **Default repository**: `default.repo` in `$AGIT_HOME/config.json` (default `~/.agit/config.json`).

---

## 1. Authentication & Hub

Manage Hub authentication, remote repositories, synchronization, and linked Git worktrees.

| Command | Flags | Description |
| :--- | :--- | :--- |
| `aggo login` | `--hub <url>`, `--token <tok>`, `--user <name>` | Sign in via OAuth device-code flow (browser approval) or store an explicit token in `$AGIT_HOME/credentials.json` (`0600`). Automatically renews rolling refresh tokens via `POST /api/auth/refresh` (proactively within 60s of expiry and on HTTP `401` / Git auth errors). |
| `aggo logout` | `--hub <url>` | Remove stored credentials for the Hub URL. |
| `aggo whoami` | `--check` | Show local signed-in identity; `--check` verifies credentials live against Hub (refreshing if needed). |
| `aggo repo list` | — | List all local AgentGit repositories under `$AGIT_HOME/repos/`. |
| `aggo repo path <owner/repo>` | — | Print the local filesystem path for a repository. |
| `aggo repo create <owner/repo>` | `--private`, `-d, --description <text>` | Create a new repository on Hub. |
| `aggo repo info [owner/repo]` | — | Show local and Hub metadata, branches, and remote details. |
| `aggo repo visibility <owner/repo> <public\|private>` | — | Update repository visibility on Hub. |
| `aggo repo rename <owner/repo> <new-name>` | — | Rename a repository on Hub. |
| `aggo repo delete <owner/repo>` | — | Delete a repository from Hub. |
| `aggo clone <owner/repo>` | — | Clone a Hub repository into local `$AGIT_HOME/repos/` storage. |
| `aggo push [owner/repo@branch]` | `--remote <name>` (default `origin`) | Publish a saved Layout v1 session branch to Hub. Auto-configures `origin` when missing, refreshes expired tokens, and redacts `Authorization: Bearer` headers in transport errors. |
| `aggo pull [owner/repo@branch]` | `--remote <name>` (default `origin`) | Fetch and fast-forward merge updates from Hub into the target branch. |
| `aggo fetch [owner/repo]` | `--remote <name>` (default `origin`) | Fetch updates from Hub without merging. |
| `aggo remote list [owner/repo]` | — | List configured Git remotes for a repository. |
| `aggo remote add <name> <url> [owner/repo]` | — | Add a named Git remote to a repository. |
| `aggo worktree list [owner/repo]` | — | List linked Git worktrees for a repository. |
| `aggo worktree add <path> <branch> [owner/repo]` | `-b, --branch` | Add a linked Git worktree checked out to `<branch>` (`-b` creates the branch). |
| `aggo worktree remove <path> [owner/repo]` | `-f, --force` | Remove a linked Git worktree (`-f` forces removal if dirty). |

### Examples

```bash
# Sign in interactively and verify live token health
aggo login
aggo whoami --check

# Create a private Hub repo, push main, and clone on another machine
aggo repo create acme/auth-audit --private -d "JWT audit sessions"
aggo push acme/auth-audit@main
aggo clone acme/auth-audit
```

---

## 2. Session Lifecycle

Initialize repositories, adopt native transcripts, snapshot turns, inspect history, and export portable formats.

| Command | Flags | Description |
| :--- | :--- | :--- |
| `aggo init <owner/repo>` | `-b, --branch <name>` (default `main`), `--auto-save` | Initialize a local Git-backed AgentGit repository (Storage Layout v1) and bind the current directory. |
| `aggo import [session-id]` | `--from <rt>`, `--onto <ref>`, `--path <file>`, `-m, --message <msg>`, `--link-only` | Without `session-id`, discovers native sessions on disk across runtimes (including nested OMP v19.6.1 sub-sessions). With `session-id` or `--path` (requires `--from`), adopts the session and writes a signed Layout v1 commit (unless `--link-only`). |
| `aggo commit [owner/repo@branch]` | `-m, --message <msg>`, `--tag <name>`, `--session <id>` | Re-read the adopted session's native transcript and record a new signed commit (with optional tag). |
| `aggo status [owner/repo]` | — | Show adopted session links and Git repository branch/clean status. |
| `aggo log [owner/repo@ref]` | `-n, --limit <int>` (default `20`) | Render the commit timeline for a session branch. |
| `aggo show [owner/repo@ref]` | `--tools` | Display the normalized session transcript (`--tools` includes tool calls and outputs). |
| `aggo view [owner/repo@ref]` | `--turn <n>`, `--plain` | Open the scrollable TUI transcript viewer, or print a specific 1-based turn / plain output. |
| `aggo diff <owner/repo@base> <target-ref>` | — | Compare SHA-256 turn hash chains between two branches or refs (common prefix, removed turns, added turns). |
| `aggo activity [owner/repo@ref]` | — | Summarize turn counts and event breakdown (prompts, interjections, replies, tools, edits, compactions). |
| `aggo file [owner/repo@ref]` | `--path <substr>` | List all file paths touched or edited across session turns, optionally filtered by substring. |
| `aggo echo [owner/repo@ref]` | `--turn <n>` | Echo the raw user prompt and assistant reply of a 1-based turn (default: latest turn) for piping/scripting. |
| `aggo context [owner/repo@ref]` | `--max-turns <n>` (default `10`, `0` = all), `--redact` | Emit a compact, LLM-ready context handoff block for pasting into another agent. |
| `aggo search <query...>` | — | Search all local repos with structured filters: `in:repo`, `in:owner/repo`, `owner:user`, `runtime:omp`, `"exact phrase"`, `-excluded`. |
| `aggo export [owner/repo@ref]` | `-f, --format <fmt>` (`markdown`, `json`, `raw`), `-o, --output <file>`, `--redact` | Export a saved session to stdout or a file, optionally redacting secrets, paths, emails, and public IPs. |

### Examples

```bash
# Discover sessions on disk, adopt one, and tag a milestone
aggo import --from omp
aggo import sess-001 --from omp --onto acme/auth-audit@main -m "Initial audit"
aggo commit -m "Fixed JWT expiry edge case" --tag v1

# Inspect activity, edited files, and handoff context
aggo activity acme/auth-audit@main
aggo file acme/auth-audit@main --path internal/auth
aggo context acme/auth-audit@main --max-turns 5 --redact > handoff.md

# Search across all local repos
aggo search runtime:omp "JWT" -deprecated

# Export a redacted Markdown transcript
aggo export acme/auth-audit@main -f markdown --redact -o audit-report.md
```

---

## 3. Branching & Cross-Runtime Resume

Branch, fork, merge, cherry-pick, and move sessions seamlessly between runtimes (`omp`, `pi`, `claude-code`, `codex`, `opencode`, `gemini-cli`, and more).

| Command | Flags | Description |
| :--- | :--- | :--- |
| `aggo branch [owner/repo] [new-branch]` | `-d, --delete <branch>` | List branches, create & switch to `<new-branch>`, or delete a branch. |
| `aggo switch <branch> [owner/repo]` | `-c, --create` | Check out `<branch>` and update the workspace's pinned branch (`-c` creates it if missing). |
| `aggo tag [owner/repo@ref] [tag-name]` | `-m, --message <msg>` | List version tags or create a lightweight/annotated tag at `ref`. |
| `aggo fork <owner/repo@ref> <new-branch>` | — | Fork a new session branch from an existing branch, tag, or ancestor ref. |
| `aggo merge <source-branch> [owner/repo@target]` | `-m, --message <msg>` | Merge `<source-branch>` into the target session branch. |
| `aggo cherry-pick <commit-ref> [owner/repo@target]` | — | Apply a single commit onto the target branch. |
| `aggo revert <commit-ref> [owner/repo@target]` | — | Create a revert commit undoing `<commit-ref>` on the target branch. |
| `aggo resume <owner/repo@ref>` | `--as <rt>`, `--cwd <dir>`, `--prompt <text>` | Install a saved session into a target runtime (lossless byte-for-byte for the same runtime; IR-rendered for cross-runtime) and print the ready-to-run launch command. |
| `aggo run <owner/repo@ref>` | `--as <rt>`, `--branch <name>`, `--cwd <dir>`, `--prompt <text>` | Like `resume`, plus automatically forks a writable branch when targeting a tag or historical ref (or when `--branch` is specified), then prints the launch command. |
| `aggo new [owner/repo@branch]` | `--as <rt>` | Print the start command for a fresh agent session (defaults to `config.default_runtime` or `omp`). |

### Examples

```bash
# Fork an experiment, inspect the diff, and merge it back
aggo fork acme/auth-audit@main try-oauth2
aggo diff acme/auth-audit@main try-oauth2
aggo merge try-oauth2 acme/auth-audit@main -m "Adopt OAuth2 refactor"

# Resume an OMP session inside Claude Code or Codex
aggo resume acme/auth-audit@main --as claude-code --prompt "Continue with integration tests"
aggo resume acme/auth-audit@main --as codex

# Auto-fork from a historical tag and get the OMP launch command
aggo run acme/auth-audit@v1 --as omp --branch hotfix-v1
```

---

## 4. Privacy & Diagnostics

Detect and redact secrets before sharing, evaluate fail-closed privacy policies, and maintain local repository health.

| Command | Flags | Description |
| :--- | :--- | :--- |
| `aggo scan [owner/repo@ref]` | `--fail` | Scan a saved session using built-in rules, custom vault literals, and Shannon entropy. With `--fail`, exits with code `7` (`policy`) if any finding is detected. |
| `aggo privacy [owner/repo@ref]` | `--mode <mode>` (`public`, `private`, `strict`; default `public`) | Evaluate the fail-closed privacy policy against secret scan findings (`allow`, `redact`, or `block`). |
| `aggo share [owner/repo@ref]` | `-o, --output <file>`, `--redact` (default `true`) | Redact (by default) and encrypt a session into a WebCrypto-compatible AES-256-GCM envelope, printing the `#k=<base64url>` decryption key fragment. |
| `aggo secrets add <label> <value>` | — | Register a low-entropy secret in the encrypted local vault (`$AGIT_HOME/secret-vault.json`). |
| `aggo secrets list` | — | List registered secret labels and timestamps (raw values stay hidden). |
| `aggo secrets remove <label>` | — | Remove a secret from the local vault by label or ID. |
| `aggo doctor` | — | Verify `$AGIT_HOME`, Git binary, Ed25519 signing key, adopted links, all 16 registered runtimes, and RC daemon/capabilities. |
| `aggo repair [owner/repo]` | `--dry-run` | Verify and repair stale local store links and signing key health (`--dry-run` reports without modifying state). |
| `aggo setup` | `--runtime <rt>` | Install `SKILL.md` for all setup-capable runtimes (or one specific runtime). For `omp`, also installs `extensions/agit-hook.mjs`. |
| `aggo upgrade` | `--check` | Show current version and upgrade instructions; `--check` queries GitHub Releases (overridable via `AGIT_UPGRADE_API_URL`). |
| `aggo config [key] [value]` | — | List all config keys, read one key, or set a key (`hub.url`, `default.runtime`, `default.repo`, `auto_push`, or custom keys). |
| `aggo project list\|status\|bind\|unbind` | `bind`: `--branch <name>`, `--auto-save` (default `true`) | Manage directory-to-repository workspace bindings (`aggo project bind <owner/repo>`). |

### Examples

```bash
# Register a custom internal hostname/secret and fail CI if leaked
aggo secrets add staging-cookie "session_canary_99"
aggo scan acme/auth-audit@main --fail
aggo privacy acme/auth-audit@main --mode strict

# Encrypt a redacted session envelope for safe sharing
aggo share acme/auth-audit@main -o shared-session.json

# Diagnose environment and dry-run link repair
aggo doctor
aggo repair --dry-run

# Check for a newer aggo release
aggo upgrade --check
```

---

## 5. Remote Control & Automation

Supervise live agent sessions over HTTP/WebSocket, expose `aggo` tools to AI agents via MCP, toggle auto-save hooks, and track cross-repo activity.

| Command | Flags | Description |
| :--- | :--- | :--- |
| `aggo rc start` | `--addr <host:port>` (default `127.0.0.1:0`) | Start the local `agitd` HTTP/WebSocket Remote Control daemon and persist state to `$AGIT_HOME/rc/daemon.json`. |
| `aggo rc stop` | — | Gracefully stop the running `agitd` daemon or clean up a stale PID file. |
| `aggo rc status` | — | Show whether `agitd` is running, its PID/address, and live harness capabilities (`Available`, `Resume`, `Steer`). |
| `aggo rc capabilities` | — | Print detailed Remote Control runtime capabilities for all supervised harnesses (including `omp`). |
| `aggo mcp` | — | Run the stdio JSON-RPC 2.0 MCP server (`2025-03-26`) exposing 8 `agit_*` tools: `agit_status`, `agit_discover`, `agit_log`, `agit_show`, `agit_search`, `agit_context`, `agit_diff`, `agit_scan`. |
| `aggo on` / `aggo off` | — | Enable or disable automatic session saving for the bound workspace in the current directory. |
| `aggo hooks stop` *(hidden)* | `--runtime <rt>`, `--session <id>`, `--path <file>` | Internal turn-completion hook receiver invoked by runtime extensions (exits `0` silently for unadopted sessions). |
| `aggo memory list` | — | List discovered runtime project memory directories and workspace `MEMORY.md` / `AGENTS.md` files. |
| `aggo memory paths` | `--all` | Print paths of discovered memory directories/files (`--all` includes candidate paths that do not exist yet). |
| `aggo month [YYYY-MM]` | — | Aggregate monthly session and commit activity across all local AgentGit repositories. |
| `aggo org list` | `--remote` | List organizations/owners with local repositories (or Hub repositories with `--remote`). |
| `aggo org repos <org>` | `--remote` | List repositories belonging to `<org>` locally or on Hub (`--remote`). |
| `aggo pr list [owner/repo]` | — | List session branches ready to merge into the base branch. |
| `aggo pr create <source-branch> [owner/repo@target]` | `-t, --title <text>`, `-b, --body <text>`, `--dry-run` | Prepare a structured session merge/PR summary with turn diff stats (`--dry-run` previews without publishing). |

### Examples

```bash
# Start Remote Control supervision and inspect harness capabilities
aggo rc start --addr 127.0.0.1:8787
aggo rc status
aggo rc capabilities

# Toggle workspace auto-save and inspect monthly activity
aggo on
aggo month 2026-12

# Preview a session PR summary with turn diff stats
aggo pr create try-oauth2 acme/auth-audit@main -t "OAuth2 migration" --dry-run
```

---

## Environment Variables

| Variable | Default | Purpose |
| :--- | :--- | :--- |
| `AGIT_HOME` | `~/.agit` | Root directory for `config.json`, `credentials.json`, `repos/`, `store/`, `keys/`, `secret-vault.json`, and `rc/`. |
| `AGIT_HUB_URL` | `config.json` / default Hub | Override the target AgentGit Hub URL. |
| `AGIT_TOKEN` | — | Explicit Bearer access token (overrides stored credentials for CI/automation). |
| `AGIT_USER` | `$USER` / `local` | Default commit author username when no Hub credential username is present. |
| `AGIT_GIT_BIN` | `git` in `PATH` | Path to a custom `git` executable. |
| `AGIT_YES` | `0` | Set to `1` to auto-confirm prompts (equivalent to `-y`). |
| `AGIT_QUIET` | `0` | Set to `1` to suppress non-essential output (equivalent to `-q`). |
| `AGIT_TUI` | auto-TTY | Interactive TUI requires an attached TTY; set to `0` (or pass `--no-tui`) to disable TUI, or `1` (`--tui`) to request it when attached to a TTY. |
| `NO_COLOR` | unset | Set to `1` to disable ANSI colors (equivalent to `--no-color`). |
| `AGIT_UPGRADE_API_URL` | GitHub Releases API | Custom releases endpoint for `aggo upgrade --check` (mirrors, proxies, offline tests). |
| `OMP_PROFILE` | `default` | Selects an isolated OMP profile at `~/.omp/profiles/<profile>/agent`. |
| `OMP_SESSION_DIR` | — | Flat session directory scanned by the `omp` adapter. |
| `PI_CODING_AGENT_DIR` | `~/.omp/agent` or `~/.pi/agent` | Shared OMP/Pi agent directory (disambiguated automatically by transcript signature). |
| `PI_CODING_AGENT_SESSION_DIR` | — | Shared flat OMP/Pi session directory. |
| `CLAUDE_CONFIG_DIR` | `~/.claude` | Custom Claude Code configuration/session directory. |
| `CODEX_HOME` | `~/.codex` | Custom Codex CLI home directory. |
| `GEMINI_HOME` | `~/.gemini` | Custom Gemini CLI home directory. |
| `HERMES_HOME` | `~/.hermes` | Custom Hermes agent home directory. |
| `OPENCLAW_HOME` | `~/.openclaw` | Custom OpenClaw agent home directory. |
| `WORKBUDDY_HOME` | `~/.workbuddy` | Custom WorkBuddy agent home directory. |
| `XDG_DATA_HOME` / `XDG_CONFIG_HOME` | XDG defaults | Used by OpenCode adapter discovery. |

---

## Semantic Exit Codes

`aggo` returns stable, machine-parseable exit codes (`internal/exitcode/exitcode.go`) for shell scripts and CI pipelines:

| Exit Code | Category | Typical Cause |
| :---: | :--- | :--- |
| `0` | `ok` | Command succeeded. |
| `1` | `failure` | Unexpected I/O, Git, or internal error. |
| `2` | `usage` | Bad flag, missing argument, unknown runtime, or invalid format/mode. |
| `3` | `ref` | Unparseable ref, missing local repo, or session ID not found. |
| `4` | `precondition` | Unbound directory (run `aggo init`) or no adopted session to commit. |
| `5` | `auth` | Missing, expired, or rejected Hub credentials. |
| `6` | `network` | Hub API or Git transport failure. |
| `7` | `policy` | Policy block (e.g. `aggo scan --fail` detected secrets). |
| `8` | `interactive` | Multiple candidates require `--session` or explicit ref in non-interactive mode. |

---

## Structured `--json` Envelopes

Pass `--json` to any command to receive a single `cli-output` v2 JSON object on stdout:

### Success (`aggo status --json`, exit code `0`)

```json
{
  "schema": "cli-output",
  "schema_version": 2,
  "command": "status",
  "ok": true,
  "exit_code": 0,
  "category": "ok",
  "data": {
    "links": [
      {
        "session_id": "omp-sess-001",
        "runtime": "omp",
        "native_path": "/home/alice/.omp/agent/sessions/-src-demo/2026-12-15_omp-sess-001.jsonl",
        "cwd": "/home/alice/src/demo",
        "owner": "acme",
        "repo": "auth-audit",
        "branch": "main",
        "last_commit": "a1b2c3d4e5f6"
      }
    ],
    "repo_status": {
      "branch": "main",
      "clean": true
    }
  }
}
```

### Policy Failure (`aggo scan acme/auth-audit@main --fail --json`, exit code `7`)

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
