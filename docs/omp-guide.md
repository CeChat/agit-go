# OMP (`oh-my-pi` v19.6.1) Integration Guide

`omp` (`oh-my-pi`, alias `oh-my-pi`) is a **first-class runtime** in **aggo** (`v0.3.3`, `github.com/CeChat/agit-go`, `internal/adapter/omp/omp.go`). It supports full OMP v19.6.1 discovery (including recursive multi-agent sub-sessions), lossless parsing and restoration, `activeLeafId` off-branch tracking, full message role coverage, cross-runtime IR rendering, automatic turn-end snapshotting via `agit-hook.mjs`, live `agent-git.com` Layout v1 push (verified on real multi-agent parent + child sessions), and Remote Control (`aggo rc`) supervision with steering.

---

## 1. Directory, Profile & CWD Bucket Resolution

`omp.AgentDir()` resolves the active OMP configuration directory with strict precedence so isolated profiles (`OMP_PROFILE`) never collide with the default agent or upstream `pi` directories.

```mermaid
flowchart TD
    START["omp.AgentDir() / omp.Discover()"] --> P{"OMP_PROFILE set AND != 'default'?"}
    P -- "Yes" --> PROF["~/.omp/profiles/<OMP_PROFILE>/agent"]
    P -- "No" --> PI{"PI_CODING_AGENT_DIR set?"}
    PI -- "Yes" --> PIDIR["$PI_CODING_AGENT_DIR"]
    PI -- "No" --> DEF["~/.omp/agent"]

    PROF --> ADIR["Resolved <agent_dir>"]
    PIDIR --> ADIR
    DEF --> ADIR

    ADIR --> SESS["<agent_dir>/sessions/<encoded-cwd>/*.jsonl + <stem>/<AgentId>.jsonl"]
    ADIR --> SKILL["<agent_dir>/skills/agit/SKILL.md"]
    ADIR --> EXT["<agent_dir>/extensions/agit-hook.mjs"]

    FLAT["Flat Session Dirs: $OMP_SESSION_DIR & $PI_CODING_AGENT_SESSION_DIR"] --> DISC["Discover() Recursively Merges & Sorts by UpdatedAt Desc"]
    SESS --> DISC
```

### OMP v19.6.1 CWD Bucket Encoding (`EncodeSessionDirName`)

Per-project session folders follow OMP v19.6.1 `session-paths.ts` encoding (with `SessionDirNames()` also scanning legacy `--<cwd-slug>--` buckets):
- Under `os.TempDir()`: `-tmp` or `-tmp-<rel-slug>`
- Under `os.UserHomeDir()`: `-` or `-<rel-slug>` (e.g. `/home/alice/src/agit-go` -> `<agent_dir>/sessions/-src-agit-go/<timestamp>_<session-id>.jsonl`)
- Otherwise: `--<CwdSlug(cwd)>--` (leading `/` or `\` trimmed; `/`, `\`, `:` replaced with `-`)

---

## 2. Transcript Format: 256-Byte Title Slot (`v: 1`) & `activeLeafId` Tree

OMP v19.6.1 JSONL transcripts combine a **fixed-width 256-byte title header slot (`v: 1`)** (for O(1) in-place title updates) with a **branching `id`/`parentId` DAG** that tracks `activeLeafId` across off-branch metadata records.

```mermaid
flowchart TD
    subgraph FileLayout["OMP v19.6.1 JSONL File Structure"]
        L1["Line 1: 256-Byte Title Slot {'type':'title','v':1,'title':'...','updatedAt':'...','pad':'...'} + '\\n'"]
        L2["Line 2: Session Header {'type':'session','version':3,'id':'...','cwd':'...'}"]
        L3["Line 3+: Tree Entries with id & parentId + Off-Branch Entries (activeLeafId)"]
        L1 --> L2 --> L3
    end

    subgraph Tree["Branching id/parentId Tree Reconstruction"]
        N1["n000001 (user: 'Fix parser') parentId=null"]
        N2["n000002 (assistant: toolCall / task) parentId=n000001"]
        N3A["n000003a (Abandoned Branch) parentId=n000002"]
        N3B["n000003b (Active Branch) parentId=n000002"]
        N4["n000004 (Active Leaf via activeLeafId or leafId) parentId=n000003b"]

        N1 --> N2
        N2 --> N3A
        N2 --> N3B
        N3B --> N4
    end

    L3 --> Tree
    N4 -. "Walk parentId -> Root (cycle-guarded), Reverse to Root->Leaf" .-> IR["Normalized adapter.Session IR (Active Branch Only)"]
```

### Key Parsing & Rendering Rules

- **Backward compatibility**: `omp.Adapter.Parse()` accepts modern OMP v19.6.1 `v: 1` title slots, legacy space-padded title slots, and legacy files starting directly with `{"type":"session","version":3,...}`.
- **UTF-8 safe 256-byte Title Slot (`FormatTitleSlot`)**: Strips NULs and invalid UTF-8, collapses whitespace, truncates `title` on UTF-8 rune boundaries if needed, fills `"pad"` so the JSON line is exact `255` bytes, and appends `\n` (exact total: `256` bytes) with `v: 1` and RFC 3339 `updatedAt`.
- **`activeLeafId` off-branch tracking**: Off-branch entries such as `model_usage`, `sampling_change`, and `credential_pin` carry `activeLeafId` so appending them never truncates or hijacks the active conversation leaf. Legacy `{"type":"leaf","leafId":"..."}` markers remain supported, and non-tree entries (such as `session_init`) are preserved in original line order.
- **Lossless same-runtime install vs. cross-runtime render**: `aggo resume owner/repo@branch --as omp` writes native transcript bytes **verbatim** when the stored session originated from `omp`. When converting from another runtime (e.g. `claude-code` or `codex`), `omp.Adapter.Render()` synthesizes a valid 256-byte `v: 1` title slot, Unix ms timestamps, `version: 3` session header, FIFO `toolCallId` pairing, and `n000001`..`nNNNNNN` linked nodes.

### Multi-Agent (`task`) & Full Message Role Support (OMP v19.6.1)

- **Parallel `task` subagents & recursive sub-sessions**:
  - `Parse()` extracts `task` subagent result summaries along with artifact, patch, and child session paths from tool results.
  - `DiscoverSubSessions(sessionPath)` recursively traverses `<session_stem>/<AgentId>.jsonl` (and nested `<AgentId>/<Child>.jsonl` up to depth 16, skipping symlinks and `__advisor*` transcripts), returning `SubSessionRef` records with `Agent`, `Task`, `ParentToolCallID`, and `Aborted` status (`.aborted` / `.tombstone` markers). `Discover()` surfaces both parent and nested child sessions automatically.
- **Full message roles & content blocks**:
  - Parses `bashExecution`, `pythonExecution`, `branchSummary`, `compactionSummary`, `fileMention`, `/tan` custom messages, `steering: true` mid-turn interjections, `redactedThinking`, `anthropicServerTool`, and multimodal content blocks into the unified `adapter.Session` IR.

---

## 3. `aggo setup --runtime omp` & Auto-Save Hook Lifecycle

Running `aggo setup --runtime omp` installs two files into your active `<agent_dir>`:
1. `<agent_dir>/skills/agit/SKILL.md` — teaches `omp` how to use `aggo` commands.
2. `<agent_dir>/extensions/agit-hook.mjs` — registers `agent_end` and `turn_end` listeners that trigger background snapshots without blocking the agent.

```mermaid
sequenceDiagram
    participant User
    participant OMP as "OMP (oh-my-pi)"
    participant Hook as "extensions/agit-hook.mjs"
    participant CLI as "aggo hooks stop --runtime omp"
    participant Store as "$AGIT_HOME/store & repos/"

    User->>OMP: Complete a prompt / turn
    OMP->>Hook: Emit "turn_end" or "agent_end" (ctx.sessionId, ctx.sessionPath, ctx.cwd)
    Hook->>CLI: Detached spawn (stdio: ignore, unref) with AGIT_SESSION_ID / AGIT_SESSION_PATH
    CLI->>Store: Lookup adopted link (store.Get / store.FindByPath)
    alt Session is adopted
        CLI->>Store: Read native JSONL -> omp.Parse() -> rp.CommitSession("auto-save (omp hook)")
        CLI->>Store: Update Link.LastCommit & Link.LastTurnHash
    else Session is NOT adopted
        CLI-->>Hook: Silent no-op (exit 0, never disrupts OMP)
    end
```

### Quick Setup & Adoption Workflow

```bash
# 1. Install OMP skill and auto-save hook
aggo setup --runtime omp

# 2. Initialize a session repo and bind the current working directory
aggo init myuser/my-project --auto-save

# 3. List discovered OMP sessions (parent and nested multi-agent sub-sessions)
aggo import --from omp

# 4. Adopt a specific OMP session (or child sub-session)
aggo import <session-id> --from omp --onto myuser/my-project@main

# 5. Resume any saved session directly inside OMP
aggo resume myuser/my-project@main --as omp
# Prints: omp --session '/home/.../.omp/agent/sessions/-.../<ts>_<id>.jsonl'
```

---

## 4. Live Remote Control (`aggo rc`) Supervision for `omp`

`agitd` (`internal/rc/harness.go`) natively supervises `omp` in RPC mode with full support for resume, live mid-turn steering (`SupportsSteer: true`), model selection (`SupportsModels: true`), and all five `PermissionMode` levels.

```mermaid
flowchart LR
    CLIENT["CLI / Remote Viewer (HTTP /rpc or WS /ws)"]
    DAEMON["aggo rc start (agitd HTTP/WS Server)"]
    SUP["rc.Supervisor (Thread-Safe Session Manager + Permission Guard)"]
    OMP["omp --mode rpc (Env: AGIT_RC_SUPERVISED_HOOK=1, OMP_PERMISSION_MODE=<mode>)"]

    CLIENT <--> DAEMON
    DAEMON <--> SUP
    SUP -- "BuildHarnessSpec + stdin/RPC" --> OMP
    OMP -- "TurnEvent stream -> session.turn_event" --> SUP
```

### `omp` Harness Flags by `PermissionMode` (`internal/rc/harness.go`)

Every supervised `omp` process launches with `omp --mode rpc`, `AGIT_RC_SUPERVISED_HOOK=1`, and `OMP_PERMISSION_MODE=<mode>` (plus `--session <path-or-id>` when resuming and `--model <model>` when specified):

| `PermissionMode` | Strictness | Extra `omp` CLI Flags |
| :--- | :---: | :--- |
| `plan` | `0` (strictest) | `--permission-mode plan --tools read,grep,find,ls` |
| `default` | `1` | `--permission-mode default` |
| `accept_edits` | `2` | `--permission-mode accept_edits` |
| `auto` | `3` | `--permission-mode auto` |
| `bypass` | `4` (dangerous) | `--permission-mode bypass --yolo` |

Check live `omp` availability and daemon status anytime:

```bash
aggo rc status
aggo rc start --addr 127.0.0.1:8787
```
