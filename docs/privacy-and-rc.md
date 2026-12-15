# Privacy, Secret Protection & Remote Control (`aggo rc`)

This guide documents the two security-critical subsystems of **aggo** (`v0.3.4`, `github.com/CeChat/agit-go`):
1. **Privacy, Secret Scanning, Redaction & Encryption** (`internal/domain/secrets`, `internal/domain/redact`, `internal/domain/privacy`).
2. **Remote Control Daemon (`aggo rc` / `agitd`)** (`internal/rc`, `internal/protocol`).

## 1. Fail-Closed Privacy, Secret Scanning & Encryption Pipeline

Before a session leaves the local machine via `aggo push`, `aggo share`, or `aggo privacy`, it passes through a multi-stage defense-in-depth pipeline: custom vault literals, built-in provider rules, Shannon entropy analysis, deterministic PII/secret scrubbing, fail-closed policy enforcement, and optional WebCrypto-compatible AES-256-GCM encryption.

```mermaid
flowchart LR
    INPUT["adapter.Session (Title, Cwd, Events[].Text, Events[].Paths)"]

    subgraph Scan["1. secrets.Scanner (internal/domain/secrets)"]
        VAULT["Encrypted Vault ($AGIT_HOME/secret-vault.json, Priority 110)"]
        RULES["13 Provider Rules (PEM, Anthropic, Stripe, GitHub, AWS, OpenAI, Google, Slack, DB URL, JWT, Auth/Bearer, Priority 65..100)"]
        ENT["Shannon Entropy Detector (>= 3.5 bits/byte, >= 16 chars, Assignment Context, Priority 40)"]
        FILTER["Allowlist + IgnorePatterns + Inline Pragma (agit:allow-secret) + resolveOverlaps()"]
        VAULT --> FILTER
        RULES --> FILTER
        ENT --> FILTER
    end

    subgraph Redact["2. redact.Redactor (internal/domain/redact)"]
        R1["Secrets -> [REDACTED:<rule_id>]"]
        R2["Home Paths -> ~"]
        R3["Emails -> user@redacted.local"]
        R4["Public IPv4 -> RFC 5737 192.0.2.1..254 (FNV-32a)"]
        R1 --> R2 --> R3 --> R4
    end

    subgraph Policy["3. Fail-Closed Policy (privacy.Evaluate)"]
        EVAL{"Mode: strict / public / private / invalid?"}
        ALLOW["ActionAllow (Allowed: true)"]
        REQRED["ActionRedact (Allowed: false)"]
        BLOCK["ActionBlock (Allowed: false, Exit 7)"]
        EVAL -- "0 findings OR private + Low/Medium" --> ALLOW
        EVAL -- "public + Low/Medium OR private + High" --> REQRED
        EVAL -- "invalid OR strict + any OR public + High/Critical OR private + Critical" --> BLOCK
    end

    subgraph Crypto["4. Privacy Envelope (aggo share / AES-256-GCM)"]
        AEAD["AES-256-GCM Seal (32B Key, 12B Nonce, Optional AAD)"]
        ENV["Envelope JSON (v1, Base64url Nonce + CT||16B Tag + KeyID)"]
        FRAG["Share URL Fragment: #k=<base64url(key)> (Never Sent to Server)"]
        AEAD --> ENV
        AEAD --> FRAG
    end

    INPUT --> VAULT
    INPUT --> RULES
    INPUT --> ENT
    FILTER --> R1
    FILTER --> EVAL
    ALLOW --> AEAD
    R4 --> AEAD
```

### Secret Detection Layers (`internal/domain/secrets`)

| Layer | Priority | Scope & Behavior |
| :--- | :---: | :--- |
| **Encrypted Local Vault** (`aggo secrets add`) | `110` | Exact-match literal dictionary for low-entropy custom secrets (internal tokens, project codenames) sorted longest-first. |
| **13 Built-In Provider Rules** | `65..100` | Compiled regex rules covering PEM private keys (`100`), Anthropic & Stripe (`95`), GitHub PAT/OAuth & AWS Access/Secret (`90`), OpenAI, Google & Slack (`85`), DB connection URLs (`80`), JWT (`75`), HTTP `Authorization` headers (`70`), and standalone Bearer/Basic tokens (`65`). |
| **Shannon Entropy Detector** | `40` | Flags assignment values (`api_key`, `secret`, `token`, `password`, `signing_key`, etc.) with `>= 3.5` bits/byte entropy and `>= 16` characters, excluding RFC 4122 UUIDs and common placeholders. |

- **Overlap resolution & suppression**: Overlapping spans resolve deterministically by highest priority, then severity, then longest span. Matches on any line containing `agit:allow-secret`, exact `Allowlist` entries, or `IgnorePatterns` regexes are suppressed.
- **Zero-leakage invariant**: `secrets.Finding.Match` is tagged `json:"-"` so raw secret values are never emitted in `aggo scan --json`, `aggo privacy --json`, or MCP tool responses — only `masked` previews (`ab...yz` / `****`) are serialized.

### Fail-Closed Policy Matrix (`internal/domain/privacy/policy.go`)

`privacy.Evaluate(findings, mode)` is strictly **fail-closed**: any unknown or empty mode returns `ActionBlock` (`Allowed: false`), and `Policy.ModeForRepo()` defaults unset repositories to `strict`.

| Privacy Mode | No Findings | Low / Medium Findings | High Findings | Critical Findings |
| :--- | :---: | :---: | :---: | :---: |
| `strict` | `allow` | `block` | `block` | `block` |
| `public` | `allow` | `redact` (`Allowed: false`) | `block` | `block` |
| `private` (encrypted) | `allow` | `allow` (under envelope) | `redact` (`Allowed: false`) | `block` |
| *(unknown / empty)* | `block` | `block` | `block` | `block` |

### WebCrypto-Compatible AES-256-GCM Envelope & Local Vault (`internal/domain/privacy`)

- **Browser-native decryption (`aggo share`)**: `EncryptEnvelope` seals the redacted session JSON with a random 256-bit key (`crypto/rand`), a fresh 96-bit nonce, and optional AAD (such as `owner/repo@branch`). Nonce, ciphertext (`ct || 16B GCM tag`), and AAD use RFC 4648 §5 unpadded base64url so browsers can decrypt directly via `window.crypto.subtle` (`AES-GCM`). The decryption key travels only in the URL fragment (`#k=<base64url(key)>`), which HTTP clients never transmit to servers.
- **Encrypted Local Secret Vault (`$AGIT_HOME/secret-vault.json`)**: Managed via `aggo secrets add <label> <value>`, `aggo secrets list`, and `aggo secrets remove <label>`. It reuses the same `Envelope` format bound to AAD `"agit-secret-vault-v1"`:
  - **Device-key mode (`OpenVault`, default)**: Encrypts with a 32-byte random key stored at `$AGIT_HOME/keys/vault.key` (`0600`, `kdf: "device-key"`).
  - **Passphrase mode (`OpenVaultWithPassphrase`)**: Derives the 32-byte key with `PBKDF2-HMAC-SHA256` using a random 16-byte salt and `210,000` iterations (`kdf: "pbkdf2-sha256"`, minimum floor `10,000`).

## 2. Remote Control (`aggo rc` / `agitd`) Subprocess & WebSocket Supervision

`aggo rc start` launches `agitd` (`internal/rc/daemon.go`), a local HTTP and WebSocket JSON-RPC daemon whose PID and bound TCP address are persisted in `$AGIT_HOME/rc/daemon.json` (`0600`). It supervises interactive agent harnesses over managed stdin/stdout/stderr pipes, enforces permission guards, fans out live `session.turn_event` streams over WebSockets, and provides bidirectional WebSocket-to-TCP tunneling (`internal/rc/tunnel.go`).

```mermaid
sequenceDiagram
    participant CLI as "aggo rc CLI / Remote WS Client"
    participant Daemon as "agitd (HTTP /health, /rpc & WS /ws)"
    participant Sup as "rc.Supervisor (State + Permission Guard)"
    participant Harness as "Supervised Runtime Harness (omp, pi, claude, codex, opencode, agy)"
    participant TCP as "Local TCP Target (Tunnel)"

    Note over CLI,Daemon: Startup & Capability Discovery
    CLI->>Daemon: "aggo rc start -> bind 127.0.0.1:<port> & write daemon.json"
    CLI->>Daemon: "aggo rc capabilities -> RPC runtime.capabilities"
    Daemon-->>CLI: "Available binaries (exec.LookPath) + resume/steer/model flags"

    Note over CLI,Harness: Supervised Session Lifecycle & Live Streaming
    CLI->>Daemon: "WS /ws: session.start {runtime, cwd, permission_mode}"
    Daemon->>Sup: "StartSession(opts) -> BuildHarnessSpec()"
    Sup->>Harness: "Spawn subprocess (AGIT_RC_SUPERVISED_HOOK=1, stdin/stdout/stderr pipes)"
    Daemon-->>CLI: "Response: protocol.SessionInfo (state: idle)"

    CLI->>Daemon: "WS /ws: session.subscribe {session_id}"
    Daemon->>Sup: "Subscribe(session_id) -> buffered chan TurnEvent (128)"
    Daemon-->>CLI: "Response: {subscribed: true}"

    CLI->>Daemon: "WS /ws: session.input {session_id, input}"
    Sup->>Harness: "Write line to stdin pipe (state -> running)"
    Sup-->>Daemon: "Emit EventUserPrompt -> WS session.turn_event"
    Harness-->>Sup: "Stream stdout (structured JSON or reply) / stderr lines"
    Sup-->>Daemon: "Emit sequenced protocol.TurnEvent"
    Daemon-->>CLI: "Push frame: {type: event, method: session.turn_event}"

    Note over CLI,Sup: Owner-Only Permission Guard Check
    CLI->>Daemon: "session.set_permission {permission_mode, is_owner}"
    Sup->>Sup: "Loosening guard & !is_owner? -> ErrOwnerRequired (-32003)"
    Sup->>Sup: "Mode == bypass? -> Set monotonic Dangerous = true"
    Daemon-->>CLI: "Updated SessionInfo or RPC Error -32003"

    Note over CLI,TCP: Optional Bidirectional Tunnel (rc.ProxyWStoTCP)
    CLI<-->Daemon: "WebSocket Binary/Text Frames"
    Daemon<-->TCP: "32 KiB Buffered TCP Relay (Cancel-Safe Shutdown)"
```

### CLI Commands & RPC Surface

The `aggo rc` command group (`aggo rc start`, `aggo rc status`, `aggo rc stop`, `aggo rc capabilities`) manages the local `agitd` lifecycle, while local and relay clients interact over HTTP (`GET /health`, `POST /rpc`) and WebSocket (`GET /ws`):

| RPC Method | Transport | Behavior |
| :--- | :--- | :--- |
| `health` | `/rpc`, `/ws`, `GET /health` | Returns daemon PID, bound address, start time, and active session count. |
| `runtime.capabilities` | `/rpc`, `/ws` | Probes `PATH` via `exec.LookPath` for all 6 RC harnesses and returns supported flags. |
| `session.list` / `session.get` | `/rpc`, `/ws` | Lists all supervised sessions or fetches a single `protocol.SessionInfo` snapshot. |
| `session.start` / `session.stop` | `/rpc`, `/ws` | Spawns a harness subprocess (`BuildHarnessSpec`) or stops it gracefully (3s timeout before `SIGKILL`). |
| `session.input` | `/rpc`, `/ws` | Writes prompt or steering input to the harness stdin pipe and returns `Delivery` (`immediate`). |
| `session.set_permission` | `/rpc`, `/ws` | Updates `PermissionMode` with owner-only guard loosening (`-32003` if unauthorized). |
| `session.subscribe` | `/ws` only | Subscribes to live `session.turn_event` (`protocol.TurnEvent`) frames with non-blocking drop-on-overflow backpressure so slow viewers never stall a running agent. |

### Supported RC Harnesses (`internal/rc/harness.go`)

| Runtime ID | Binary | Invocation Mode | Mid-Turn Steering |
| :--- | :--- | :--- | :---: |
| `omp` (`oh-my-pi`) | `omp` | `omp --mode rpc` + `--permission-mode` (`--tools read,grep,find,ls` in `plan`, `--yolo` in `bypass`) | Yes |
| `pi` (`pi-coding-agent`) | `pi` | `pi --mode rpc` (`--no-tools` in `plan`, `--auto-approve` in `auto`/`bypass`) | Yes |
| `claude-code` | `claude` | `claude -p --input-format stream-json --output-format stream-json` | Yes |
| `codex` | `codex` | `codex app-server` + `--ask-for-approval` / `--sandbox` | Yes |
| `opencode` | `opencode` | `opencode run --format json` + `OPENCODE_PERMISSION=<mode>` | No |
| `antigravity-cli` | `agy` | `agy chat --json` + `--permission-mode` (`--yolo` in `bypass`) | No |

### `PermissionMode` Strictness Ladder & Supervisor Invariants

`internal/protocol/types.go` defines five ordered permission levels from strictest (`0`) to most permissive (`4`):

| Level | Mode | Guard Behavior |
| :---: | :--- | :--- |
| `0` | `plan` | Read-only / planning only (strictest). |
| `1` | `default` | Ask before mutating files or running commands. |
| `2` | `accept_edits` | Auto-accepts edits; **loosens guard (owner-only)**. |
| `3` | `auto` | Automatic tool approval within sandbox; **loosens guard (owner-only)**. |
| `4` | `bypass` | Bypasses approvals and sandboxing; **owner-only** and sets **monotonic `Dangerous = true`**. |

`rc.Supervisor` enforces three non-negotiable security invariants:
1. **Owner-only guard loosening**: Any transition that increases strictness index into a guard-loosening mode (`accept_edits`, `auto`, `bypass`) requires `is_owner: true`; non-owners receive `ErrOwnerRequired` (JSON-RPC error `-32003`). Tightening (e.g., `auto` -> `plan`) is always permitted.
2. **Monotonic `Dangerous` taint**: Once a session starts in or transitions to `bypass`, `SessionInfo.Dangerous` becomes `true` and **never reverts to `false`**, even if the mode is later tightened — preserving an indelible audit trail.
3. **Supervised hook marker**: Every spawned harness receives `AGIT_RC_SUPERVISED_HOOK=1` in its environment so runtime hooks recognize active `agitd` supervision and avoid recursive hooks.
