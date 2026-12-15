# Privacy, Secret Protection & Remote Control (`aggo rc`)

This guide covers the two security-critical subsystems of **aggo** (`github.com/CeChat/agit-go`):
1. **Privacy & Secret Protection** (`internal/domain/secrets`, `internal/domain/redact`, `internal/domain/privacy`).
2. **Remote Control Daemon (`agitd`)** (`internal/rc`, `internal/protocol`).

---

## 1. Secret Scanning, Vault, Redaction & Fail-Closed Policy Pipeline

```mermaid
flowchart TD
    INPUT["adapter.Session (Title, Cwd, Events[].Text, Events[].Paths)"]

    subgraph Scanner["secrets.Scanner (internal/domain/secrets)"]
        VAULT["Encrypted Local Vault ($AGIT_HOME/secret-vault.json) -> Priority 110"]
        RULES["13 Built-In Provider Rules (PEM, Anthropic, OpenAI, Stripe, GitHub, AWS, Google, Slack, DB URL, JWT, Auth/Bearer) -> Priority 50..100"]
        ENT["Shannon Entropy Detector (Assignment Context, >= 3.5 bits/byte, >= 16 chars) -> Priority 40"]
        FILTER["Allowlist + IgnorePatterns + Inline Pragma (agit:allow-secret)"]
        DEDUP["resolveOverlaps() (Higher Priority > Severity > Longer Span)"]

        VAULT --> FILTER
        RULES --> FILTER
        ENT --> FILTER
        FILTER --> DEDUP
    end

    subgraph Redactor["redact.Redactor (internal/domain/redact)"]
        R1["1. Secrets -> [REDACTED:<rule_id>]"]
        R2["2. Home Paths (HOME, /Users/x, /home/x, C:\\Users\\x) -> ~"]
        R3["3. Emails -> user@redacted.local"]
        R4["4. Public IPv4 -> Deterministic RFC 5737 192.0.2.1..254 (FNV-32a)"]
        R1 --> R2 --> R3 --> R4
    end

    subgraph Policy["Fail-Closed Policy (privacy.Evaluate)"]
        DEC{"Mode: strict / public / private / invalid?"}
        ALLOW["ActionAllow (Allowed: true)"]
        REQRED["ActionRedact (Allowed: false)"]
        BLOCK["ActionBlock (Allowed: false, Exit 7)"]
    end

    INPUT --> VAULT
    INPUT --> RULES
    INPUT --> ENT
    DEDUP --> R1
    DEDUP --> DEC
    DEC -- "0 findings (valid mode) OR private + Low/Medium only" --> ALLOW
    DEC -- "public + Low/Medium OR private + High" --> REQRED
    DEC -- "invalid mode OR strict + any OR public + High/Critical OR private + Critical" --> BLOCK
```

### Policy Enforcement Matrix (`internal/domain/privacy/policy.go`)

`privacy.Evaluate(findings, mode)` is strictly **fail-closed**: any unrecognized or empty mode immediately returns `ActionBlock` (`Allowed: false`), and `Policy.ModeForRepo()` defaults unset modes to `ModeStrict`.

| Privacy Mode | No Findings | Low / Medium Findings | High Findings | Critical Findings |
| :--- | :---: | :---: | :---: | :---: |
| `strict` | `allow` | `block` | `block` | `block` |
| `public` | `allow` | `redact` (`Allowed: false`) | `block` | `block` |
| `private` (encrypted) | `allow` | `allow` (under envelope) | `redact` (`Allowed: false`) | `block` |
| *(unknown / empty)* | `block` | `block` | `block` | `block` |

> **Zero-leakage invariant**: `secrets.Finding.Match` is tagged `json:"-"` so raw secret values are never emitted in `--json` or MCP tool outputs — only `masked` previews are serialized.

---

## 2. WebCrypto-Compatible AES-256-GCM Privacy Envelope

`aggo share` (`internal/domain/privacy/envelope.go`) encrypts a (redacted) session JSON payload using authenticated encryption compatible with browser `window.crypto.subtle` (`AES-GCM`).

```mermaid
flowchart LR
    subgraph Inputs["Encryption Inputs"]
        PLAIN["Plaintext Session JSON (Redacted by default)"]
        KEY["Random 256-bit AES Key (32 bytes from crypto/rand)"]
        NONCE["Fresh 96-bit Nonce (12 bytes from crypto/rand)"]
        AAD["Optional AAD (e.g. 'owner/repo@branch' or 'agit-secret-vault-v1')"]
    end

    subgraph AEAD["AES-256-GCM Seal"]
        GCM["cipher.NewGCM(aes.NewCipher(key)).Seal(nil, nonce, plaintext, aad)"]
        KID["KeyID = base64url(SHA256(key)[0:8])"]
    end

    subgraph Wire["JSON Envelope (RFC 4648 §5 Unpadded Base64url)"]
        ENV["Envelope { version: 1, algorithm: 'AES-256-GCM', nonce, ciphertext (ct || 16B tag), aad, key_id }"]
        FRAG["Share URL Fragment: #k=<base64url(key)> (Never Sent to HTTP Servers)"]
    end

    PLAIN --> GCM
    KEY --> GCM
    NONCE --> GCM
    AAD --> GCM
    KEY --> KID
    GCM --> ENV
    KID --> ENV
    KEY --> FRAG
```

### Encrypted Local Secret Vault (`internal/domain/privacy/vault.go`)

The local vault (`$AGIT_HOME/secret-vault.json`) reuses the exact same `Envelope` primitive with AAD `"agit-secret-vault-v1"`:
- **Default mode (`OpenVault`)**: Uses a 32-byte random device key stored at `$AGIT_HOME/keys/vault.key` (`0600` permissions, `kdf: "device-key"`).
- **Passphrase mode (`OpenVaultWithPassphrase`)**: Derives a 32-byte key via `PBKDF2-HMAC-SHA256` with a random 16-byte salt and `210,000` iterations (`kdf: "pbkdf2-sha256"`).

---

## 3. Remote Control Daemon (`agitd`) & `PermissionMode` Ladder

`aggo rc start` launches `agitd` (`internal/rc/daemon.go`), a local HTTP + WebSocket RPC daemon that manages supervised agent harnesses (`omp`, `pi`, `claude-code`, `codex`, `opencode`, `antigravity-cli`) and supports bidirectional WebSocket-to-TCP tunneling (`internal/rc/tunnel.go`).

```mermaid
flowchart TB
    subgraph Clients["Local CLI & Remote Relay Clients"]
        CLI["aggo rc status / HTTP POST /rpc"]
        WSCLI["WebSocket Client / Relay (WS /ws)"]
        TCP["Local TCP Target (e.g. Dev Server / Relay)"]
    end

    subgraph Daemon["agitd (internal/rc/daemon.go · State in $AGIT_HOME/rc/daemon.json)"]
        HEALTH["GET /health (PID, Addr, Session Count)"]
        RPC["POST /rpc (protocol.Frame JSON-RPC)"]
        WS["GET /ws (RPC + session.subscribe -> session.turn_event)"]
        TUN["rc.ProxyWStoTCP / ProxyWStoConn (Bidirectional WS <-> TCP)"]
    end

    subgraph Supervisor["rc.Supervisor (internal/rc/supervisor.go)"]
        STATE["Session Registry (starting | idle | running | waiting_approval | stopped | error)"]
        GUARD["Permission Guard (Owner-Only Loosening + Monotonic Dangerous Flag)"]
        HARNESS["rc.BuildHarnessSpec (omp, pi, claude-code, codex, opencode, antigravity-cli)"]
    end

    CLI --> HEALTH
    CLI --> RPC
    WSCLI <--> WS
    WSCLI <--> TUN
    TUN <--> TCP

    RPC --> STATE
    WS --> STATE
    STATE --> GUARD --> HARNESS
```

### RPC Methods Exposed by `agitd`

| Method | Transport | Description |
| :--- | :--- | :--- |
| `health` | `/rpc`, `/ws` (also `GET /health`) | Returns daemon PID, listen address, and active session count. |
| `runtime.capabilities` | `/rpc`, `/ws` | Probes `PATH` via `exec.LookPath` for all 6 RC harnesses and returns resume/steer/model flags. |
| `session.list` / `session.get` | `/rpc`, `/ws` | List all supervised sessions or inspect one `protocol.SessionInfo`. |
| `session.start` / `session.stop` | `/rpc`, `/ws` | Spawn or terminate a supervised runtime harness. |
| `session.input` | `/rpc`, `/ws` | Send user prompt or mid-turn steering input (returns `Delivery` classification). |
| `session.set_permission` | `/rpc`, `/ws` | Change `PermissionMode` subject to owner-only guard loosening (error `-32003` if non-owner tries to loosen). |
| `session.subscribe` | `/ws` only | Subscribe to live `session.turn_event` (`protocol.TurnEvent`) frames for a session. |

### `PermissionMode` Strictness Ladder (`internal/protocol/types.go`)

```mermaid
flowchart LR
    P0["0: plan (Read-Only / Strictest)"] --> P1["1: default (Ask Before Mutating)"]
    P1 --> P2["2: accept_edits (LoosensGuard · Owner Only)"]
    P2 --> P3["3: auto (LoosensGuard · Owner Only)"]
    P3 --> P4["4: bypass (IsDangerous · Monotonic Dangerous=true · Owner Only)"]
```

### Supervisor Security Invariants (`internal/rc/supervisor.go`)

1. **Owner-only guard loosening**: Increasing strictness level into any guard-loosening mode (`accept_edits`, `auto`, `bypass`) requires `is_owner: true`; non-owners receive `ErrOwnerRequired` (RPC error code `-32003`). Tightening (e.g. `auto` -> `plan`) is always allowed.
2. **Monotonic `Dangerous` taint flag**: Once a session enters `bypass`, `SessionInfo.Dangerous` is set to `true` and **never reverts to `false`** even if the permission mode is tightened later — giving auditors and viewers an indelible record that sandbox/approval checks were bypassed during that session.
3. **Supervised hook marker**: Every harness spawned by `BuildHarnessSpec` receives `AGIT_RC_SUPERVISED_HOOK=1` so runtime hooks know the session is already under `agitd` supervision.
