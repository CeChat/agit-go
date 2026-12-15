# OMP (`oh-my-pi` v19.6.1) Multi-Agent & Pi Interoperability Guide

`omp` (`oh-my-pi`, alias `oh-my-pi`) is a **first-class runtime** in **aggo v0.3.4** (`github.com/CeChat/agit-go`, `internal/adapter/omp/omp.go`). It provides lossless OMP v19.6.1 discovery (including recursive multi-agent sub-sessions), `activeLeafId` branch reconstruction, automatic OMP-vs-Pi disambiguation in shared environments, zero-loss cross-runtime resume (to Pi, Codex, Claude Code, and OpenCode), turn-end auto-save hooks, and live Remote Control (`aggo rc`) supervision.

---

## 1. OMP v19.6.1 Session Layout, Subagents & Pi Disambiguation

The diagram below shows how **aggo** resolves OMP v19.6.1 transcripts on disk, separates them cleanly from plain Pi transcripts in shared `PI_CODING_AGENT_DIR` environments, walks `activeLeafId` without losing off-branch metadata, and discovers nested subagent runs via `DiscoverSubSessions()`.

```mermaid
flowchart TB
    subgraph EnvDisambig["Shared-Env Disambiguation (OMP vs Pi)"]
        ENV["PI_CODING_AGENT_DIR / PI_CODING_AGENT_SESSION_DIR"]
        HOMECHECK{"Path inside ~/.omp ?"}
        SIGCHECK{"Has OMP-exclusive signature? (title, activeLeafId, session_init, model_usage, sampling_change, credential_pin, bashExecution, forkTrigger, runtime: omp)"}
        OMPOWN["Claimed ONLY by omp adapter"]
        PIOWN["Claimed ONLY by pi adapter (plain session v3 JSONL)"]

        ENV --> HOMECHECK
        HOMECHECK -- "Yes" --> OMPOWN
        HOMECHECK -- "No (Shared Dir)" --> SIGCHECK
        SIGCHECK -- "Yes" --> OMPOWN
        SIGCHECK -- "No" --> PIOWN
    end

    subgraph FileFormat["OMP v19.6.1 Transcript Layout (.jsonl)"]
        SLOT["Line 1: 256-Byte Title Slot ('type: title', 'v: 1', 'pad', '\\n')"]
        HDR["Line 2: Session Header ('type: session', 'version: 3', 'id', 'cwd')"]
        TREE["Line 3+: Branching id/parentId Tree Entries"]
        OFF["Off-Branch Metadata (model_usage, sampling_change, credential_pin) carrying activeLeafId"]
        ACTIVE["Resolved Active Branch (Walk activeLeafId -> Root, Reverse, Merge Non-Tree Entries)"]

        SLOT --> HDR --> TREE
        TREE --> ACTIVE
        OFF -. "Preserves activeLeafId pointer without hijacking leaf" .-> ACTIVE
    end

    subgraph SubSessions["Multi-Agent Sub-Sessions (DiscoverSubSessions)"]
        PARENT["Parent Transcript: <ts>_<session-id>.jsonl"]
        SUBDIR["Sibling Directory: <stem>/ (depth <= 16, symlinks & __advisor* skipped)"]
        CHILD1["<stem>/<AgentId>.jsonl (SubSessionRef: Agent, Task, ParentToolCallID)"]
        CHILD2["<stem>/<AgentId>/<NestedChild>.jsonl"]
        ABORT["Abort Markers: .aborted / .tombstone -> Aborted: true"]

        PARENT --> SUBDIR
        SUBDIR --> CHILD1
        CHILD1 --> CHILD2
        CHILD1 -.-> ABORT
    end

    OMPOWN --> FileFormat
    OMPOWN --> SubSessions
```

---

## 2. Directory, Profile & CWD Bucket Resolution

`omp.AgentDir()` resolves the active OMP configuration directory with strict precedence so isolated profiles never collide with default OMP or upstream `pi` directories:

1. **`OMP_PROFILE`** (when set and not `"default"`): `~/.omp/profiles/<OMP_PROFILE>/agent`
2. **`PI_CODING_AGENT_DIR`** (when set and non-empty): `$PI_CODING_AGENT_DIR`
3. **Default**: `~/.omp/agent`

In addition to `<agent_dir>/sessions/`, `omp.Discover()` scans optional flat session directories configured via `OMP_SESSION_DIR` and `PI_CODING_AGENT_SESSION_DIR`.

### CWD Bucket Encoding (`EncodeSessionDirName`)

Per-project folders under `<agent_dir>/sessions/` match OMP v19.6.1 `session-paths.ts` (and `SessionDirNames()` also scans legacy `--<cwd-slug>--` buckets):

- **Under `os.TempDir()`**: `-tmp` or `-tmp-<rel-slug>`
- **Under `os.UserHomeDir()`**: `-` or `-<rel-slug>` (e.g. `/home/alice/src/auth-service` -> `<agent_dir>/sessions/-src-auth-service/<ts>_<id>.jsonl`)
- **Anywhere else**: `--<CwdSlug(cwd)>--` (leading `/` or `\` trimmed; `/`, `\`, `:` replaced with `-`)

---

## 3. OMP vs Pi Interoperability & Signature Disambiguation

Because OMP (`oh-my-pi`) and Pi (`pi-coding-agent`) both read `PI_CODING_AGENT_DIR` and `PI_CODING_AGENT_SESSION_DIR` and share `session` format `version: 3`, **aggo** enforces **zero-overlap ownership** during `Discover()` and unqualified `aggo import <session-id>` (verified in `internal/adapter/all/disambiguation_roundtrip_test.go`):

| Location | File Content | Claimed By |
| :--- | :--- | :--- |
| Inside `~/.omp/**` (including legacy files without a title slot) | Any valid session v3 JSONL | **`omp` only** (`pi` ignores `~/.omp`) |
| Inside `~/.pi/**` (default Pi home) | Plain session v3 JSONL | **`pi` only** |
| Shared `PI_CODING_AGENT_DIR` or `PI_CODING_AGENT_SESSION_DIR` (outside `~/.omp`) | Contains any OMP-exclusive signature in the first 40 lines | **`omp` only** |
| Shared `PI_CODING_AGENT_DIR` or `PI_CODING_AGENT_SESSION_DIR` (outside `~/.omp`) | Plain Pi session v3 (`session`, `session_info`, `message`, etc.) | **`pi` only** |

### OMP-Exclusive Signatures (`isOMPRecordSignature`)

Both `internal/adapter/omp/omp.go` and `internal/adapter/pi/pi.go` agree on the exact same signature set:
- Any record carrying an **`activeLeafId`** field.
- Record `type` in: `title`, `title_change`, `session_init`, `service_tier_change`, `model_usage`, `model_preset`, `sampling_change`, `mode_change`, `reset_boundary`, `ttsr_injection`, `credential_pin`.
- `type: "session"` with a non-empty `forkTrigger` or a `runtime` field identifying `omp` / `oh-my-pi`.
- `type: "message"` with `message.role` in: `bashExecution`, `pythonExecution`, `hookMessage`, `fileMention`, `branchSummary`, `compactionSummary`.

---

## 4. Transcript Format Details

### 256-Byte Title Slot (`v: 1`)
`omp.FormatTitleSlot()` writes Line 1 as an exact 256-byte JSON line (`255` UTF-8 bytes + `\n`) for O(1) in-place title updates:
- Strips NULs and invalid UTF-8, collapses whitespace, and truncates `title` on rune boundaries if needed.
- Pads `"pad"` to exact `256` bytes total, with `"v": 1` and RFC 3339 `"updatedAt"`.
- `omp.Adapter.Parse()` accepts modern `v: 1` title slots, legacy space-padded title slots, and legacy transcripts starting directly with `{"type":"session","version":3,...}`.

### `activeLeafId` & Off-Branch Metadata
- Normal tree entries advance `lastSelfSelectedID` and supersede any earlier leaf pointer.
- Off-branch metadata records (`model_usage`, `sampling_change`, `credential_pin`) carry `activeLeafId` pointing to the active conversation leaf so appending telemetry never truncates or hijacks the active branch.
- `Parse()` walks `parentId` from the resolved leaf back to root (with cycle protection), reverses to root-to-leaf order, and merges non-tree entries (such as `session_init` without `id`) in original line order.

### Full Message Roles & Multi-Agent `task` Support
- **Roles & blocks**: Parses `bashExecution`, `pythonExecution`, `branchSummary`, `compactionSummary`, `fileMention`, `/tan` custom messages, `steering: true` / `interjection: true` mid-turn user interjections, `thinking` / `redactedThinking`, `anthropicServerTool`, and multimodal content blocks into `adapter.Session`.
- **Recursive sub-sessions**: `DiscoverSubSessions(sessionPath)` walks `<session_stem>/<AgentId>.jsonl` and nested `<AgentId>/<Child>.jsonl` up to depth `16`, skipping symlinks and `__advisor*` transcripts. Each `SubSessionRef` captures `Agent`, `Task`, `ParentToolCallID`, and `Aborted` (detected via `.aborted` or `.tombstone` sibling markers).

---

## 5. Practical Walkthroughs

### Walkthrough A: Capture an OMP Multi-Agent Run + Child Subagent Sessions

When OMP delegates parallel work via the `task` tool, it writes a parent transcript (`<ts>_<parent-id>.jsonl`) and child transcripts under `<ts>_<parent-id>/<AgentId>.jsonl`. Both appear automatically in `aggo import --from omp`.

```bash
# 1. Install OMP skill & background auto-save hook once
aggo setup --runtime omp

# 2. Initialize a session repository in your project directory
aggo init acme/auth-service --auto-save

# 3. Discover the parent run and all nested subagent sessions
aggo import --from omp

# 4. Adopt the parent multi-agent session onto main
aggo import omp-parent-001 --from omp --onto acme/auth-service@main -m "Capture parent auth audit"

# 5. Optionally adopt a specific child subagent (e.g., security reviewer) onto its own branch
aggo import omp-child-reviewer --from omp --onto acme/auth-service@subagent-reviewer -m "Capture reviewer subagent"

# 6. Push both branches to Hub
aggo push acme/auth-service@main
aggo push acme/auth-service@subagent-reviewer
```

### Walkthrough B: Inspect Tool & Subagent Activity

Use `aggo`'s inspection commands to audit every `task` delegation, `bashExecution`, file edit, and mid-turn steering interjection without opening raw JSONL:

```bash
# High-level turn and tool breakdown (prompts, interjections, replies, tools, edits)
aggo activity acme/auth-service@main

# Read the full normalized transcript including task/bash/edit tool outputs
aggo show acme/auth-service@main --tools

# Open the interactive TUI viewer (or jump directly to turn 4)
aggo view acme/auth-service@main
aggo view acme/auth-service@main --turn 4 --plain

# List every file touched or edited during the multi-agent run
aggo file acme/auth-service@main

# Compare the parent session against a forked or subagent branch
aggo diff acme/auth-service@main subagent-reviewer

# Generate a redacted LLM handoff summary for another teammate or agent
aggo context acme/auth-service@main --max-turns 10 --redact
```

### Walkthrough C: Resume an OMP Session Inside Pi, Codex, Claude Code, or OpenCode

**aggo** guarantees zero-loss conversation and tool-chain translation across `omp`, `pi`, `codex`, `claude-code`, and `opencode` (verified end-to-end in `TestOMPMultiAgentRichCrossRuntimeRoundTrip`, including `task` results, `bashExecution` outputs, steering interjections, and multi-tool FIFO `toolCallId` pairing).

- **Same runtime (`--as omp`)**: Writes the original OMP JSONL bytes **verbatim** (100% lossless, preserving full tree history and title slot).
- **Cross-runtime (`--as pi|codex|claude-code|opencode`)**: Renders the normalized IR into the target runtime's native session format, installs it into that runtime's session store, and prints the exact launch command.

```bash
# Lossless resume back into OMP
aggo resume acme/auth-service@main --as omp
# -> omp --session '/home/.../.omp/agent/sessions/-src-auth-service/<ts>_<id>.jsonl'

# Continue the same OMP session inside Pi (pi-coding-agent)
aggo resume acme/auth-service@main --as pi --prompt "Verify remaining edge cases"
# -> pi --session '/home/.../.pi/agent/sessions/--...--/<ts>_<id>.jsonl' 'Verify remaining edge cases'

# Hand off to Claude Code
aggo resume acme/auth-service@main --as claude-code

# Hand off to Codex CLI
aggo resume acme/auth-service@main --as codex

# Hand off to OpenCode
aggo resume acme/auth-service@main --as opencode

# Or auto-fork a writable branch from a tag before resuming
aggo run acme/auth-service@v1 --as claude-code --branch claude-followup
```

---

## 6. Auto-Save Hook Lifecycle (`aggo setup --runtime omp`)

Running `aggo setup --runtime omp` installs two files into your resolved `<agent_dir>`:
1. `<agent_dir>/skills/agit/SKILL.md` — teaches `omp` how to call `aggo`.
2. `<agent_dir>/extensions/agit-hook.mjs` — listens for `turn_end` and `agent_end` events and spawns a detached background hook without blocking OMP.

```mermaid
sequenceDiagram
    participant User
    participant OMP as "OMP (oh-my-pi)"
    participant Hook as "extensions/agit-hook.mjs"
    participant CLI as "aggo hooks stop --runtime omp"
    participant Store as "$AGIT_HOME/store & repos/"

    User->>OMP: Complete a prompt / turn
    OMP->>Hook: Emit "turn_end" or "agent_end" (sessionId, sessionPath, cwd)
    Hook->>CLI: Detached spawn (stdio: ignore, unref)
    CLI->>Store: Lookup adopted link (store.Get / store.FindByPath)
    alt Session is adopted
        CLI->>Store: Parse native JSONL -> CommitSession ("auto-save (omp hook)")
        CLI->>Store: Update Link.LastCommit & Link.LastTurnHash
    else Session is NOT adopted
        CLI-->>Hook: Silent no-op (exit 0)
    end
```

---

## 7. Live Remote Control (`aggo rc`) Supervision for OMP

`agitd` (`internal/rc/harness.go`) natively supervises `omp` in RPC mode with resume, live mid-turn steering (`SupportsSteer: true`), model selection (`SupportsModels: true`), and all five `PermissionMode` levels.

Every supervised `omp` process launches with `omp --mode rpc`, `AGIT_RC_SUPERVISED_HOOK=1`, and `OMP_PERMISSION_MODE=<mode>` (plus `--session <path-or-id>` when resuming and `--model <model>` when specified):

| `PermissionMode` | Strictness | Extra `omp` CLI Flags |
| :--- | :---: | :--- |
| `plan` | `0` (strictest) | `--permission-mode plan --tools read,grep,find,ls` |
| `default` | `1` | `--permission-mode default` |
| `accept_edits` | `2` | `--permission-mode accept_edits` |
| `auto` | `3` | `--permission-mode auto` |
| `bypass` | `4` (dangerous) | `--permission-mode bypass --yolo` |

```bash
# Start the local Remote Control daemon and inspect live OMP capabilities
aggo rc start --addr 127.0.0.1:8787
aggo rc status
aggo rc capabilities
```
