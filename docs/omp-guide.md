# OMP (`oh-my-pi`) Integration Guide

`omp` (`oh-my-pi`, alias `oh-my-pi`) is a **first-class runtime** in **aggo** (`github.com/CeChat/agit-go`, `internal/adapter/omp/omp.go`). It supports full discovery, lossless parsing and restoration, cross-runtime IR rendering, automatic turn-end snapshotting via `agit-hook.mjs`, and live Remote Control (`aggo rc`) supervision with steering.

---

## 1. Directory & Profile Resolution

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

    ADIR --> SESS["<agent_dir>/sessions/--<cwd-slug>--/*.jsonl"]
    ADIR --> SKILL["<agent_dir>/skills/agit/SKILL.md"]
    ADIR --> EXT["<agent_dir>/extensions/agit-hook.mjs"]

    FLAT["Flat Session Dirs: $OMP_SESSION_DIR & $PI_CODING_AGENT_SESSION_DIR"] --> DISC["Discover() Merges & Sorts by UpdatedAt Desc"]
    SESS --> DISC
```

### `CwdSlug` Path Encoding

Per-project session folders use `--<cwd-slug>--`:
- Leading `/` or `\` characters are stripped (`""` becomes `"default"`).
- Every `/`, `\`, and `:` is replaced with `-`.
- Example: `/home/alice/src/agit-go` -> `<agent_dir>/sessions/--home-alice-src-agit-go--/<timestamp>_<session-id>.jsonl`.

---

## 2. Transcript Format: 256-Byte Title Slot & `id`/`parentId` Tree

OMP JSONL transcripts combine a **fixed-width 256-byte title header slot** (for O(1) in-place title updates) with a **branching `id`/`parentId` DAG** of messages, tool calls, and compactions.

```mermaid
flowchart TD
    subgraph FileLayout["Modern OMP JSONL File Structure"]
        L1["Line 1: Fixed-Width 256-Byte Title Slot {'type':'title','title':'...'} + ASCII Spaces + '\\n'"]
        L2["Line 2: Session Header {'type':'session','version':3,'id':'...','cwd':'...'}"]
        L3["Line 3+: Tree Entries with id & parentId (message, compaction, branch_summary, model_change, ...)"]
        L1 --> L2 --> L3
    end

    subgraph Tree["Branching id/parentId Tree Reconstruction"]
        N1["n000001 (user: 'Fix parser') parentId=null"]
        N2["n000002 (assistant: toolCall) parentId=n000001"]
        N3A["n000003a (Abandoned Branch) parentId=n000002"]
        N3B["n000003b (Active Branch) parentId=n000002"]
        N4["n000004 (Active Leaf / explicit leafId) parentId=n000003b"]

        N1 --> N2
        N2 --> N3A
        N2 --> N3B
        N3B --> N4
    end

    L3 --> Tree
    N4 -. "Walk parentId -> Root (cycle-guarded), Reverse to Root->Leaf" .-> IR["Normalized adapter.Session IR (Active Branch Only)"]
```

### Key Parsing & Rendering Rules

- **Backward compatibility**: `omp.Adapter.Parse()` accepts both modern files (starting with the 256-byte `title` slot) and legacy files starting directly with `{"type":"session","version":3,...}`.
- **UTF-8 safe 256-byte slot (`FormatTitleSlot`)**: Whitespace is collapsed to single spaces; if the marshaled JSON exceeds `255` bytes, `title` is truncated on UTF-8 rune boundaries, right-padded with ASCII spaces (`0x20`) to `255` bytes, and terminated with `\n` (exact total: `256` bytes).
- **Active branch selection**: If a `{"type":"leaf","leafId":"..."}` record exists, `Parse()` walks upward from `leafId`; otherwise it walks upward from the last tree node (`lastTreeID`). Non-tree entries (such as `session_init` without an `id`) are preserved in original line order.
- **Lossless same-runtime install**: `aggo resume owner/repo@branch --as omp` writes `session/raw.jsonl` **verbatim** when the stored session originated from `omp`. When converting from another runtime (e.g. `claude-code` or `codex`), `omp.Adapter.Render()` synthesizes a valid 256-byte title slot, `version: 3` session header, and `n000001`..`nNNNNNN` linked nodes.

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

# 3. List discovered OMP sessions
aggo import --from omp

# 4. Adopt a specific OMP session
aggo import <session-id> --from omp --onto myuser/my-project@main

# 5. Resume any saved session directly inside OMP
aggo resume myuser/my-project@main --as omp
# Prints: omp --session '/home/.../.omp/agent/sessions/--...--/<ts>_<id>.jsonl'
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
