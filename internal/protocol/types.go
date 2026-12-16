// Package protocol defines the wire types for agit Remote Control (agit rc),
// shared between the daemon (agitd), CLI, and Hub relay.
package protocol

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	"github.com/CeChat/agit-go/internal/adapter"
)

// RPC method names shared between agitd, local IPC, CLI, and Hub relay.
const (
	MethodHealth              = "health"
	MethodRuntimeCapabilities = "runtime.capabilities"

	MethodSessionList          = "session.list"
	MethodSessionGet           = "session.get"
	MethodSessionStart         = "session.start"
	MethodSessionStop          = "session.stop"
	MethodSessionInput         = "session.input"
	MethodSessionSetPermission = "session.set_permission"
	MethodSessionSubscribe     = "session.subscribe"

	MethodSources = "sources"
	MethodLocal   = "local"
	MethodCloud   = "cloud"
	MethodRevoke  = "revoke"
	MethodGrant   = "grant"
	MethodUngrant = "ungrant"
	MethodGrants  = "grants"
	MethodTunnel  = "tunnel"
	MethodLand    = "land"

	MethodTerminalOpen   = "terminal.open"
	MethodTerminalInput  = "terminal.input"
	MethodTerminalResize = "terminal.resize"
	MethodTerminalClose  = "terminal.close"

	MethodApprovalRequest = "approval.request"
	MethodApprovalDecide  = "approval.decide"
	MethodApprovalList    = "approval.list"

	EventSessionTurn     = "session.turn_event"
	EventTerminalOutput  = "terminal.output"
	EventTerminalExited  = "terminal.exited"
	EventApprovalRequest = "approval.request"
	EventApprovalResolve = "approval.resolved"
)

// FilePreviewCap is the nominal window cap for one file preview (2 MiB).
const FilePreviewCap uint64 = 2 * 1024 * 1024

// RawLineCap is the cap for ItemCompleted.Raw on the live path (256 KiB).
const RawLineCap = 256 * 1024

// Delivery classifies how a message was delivered to a supervised agent harness.
type Delivery string

const (
	DeliveryCommandCompleted Delivery = "command_completed"
	DeliveryImmediate        Delivery = "immediate"
	DeliveryAtToolBoundary   Delivery = "at_tool_boundary"
	DeliveryWhenIdle         Delivery = "when_idle"
)

// PermissionMode is the harness-neutral permission policy on the wire.
type PermissionMode string

const (
	PermissionDefault     PermissionMode = "default"
	PermissionAcceptEdits PermissionMode = "accept_edits"
	PermissionAuto        PermissionMode = "auto"
	PermissionPlan        PermissionMode = "plan"
	PermissionBypass      PermissionMode = "bypass"
)

// Valid reports whether m is a recognized permission mode.
func (m PermissionMode) Valid() bool {
	switch m {
	case PermissionDefault, PermissionAcceptEdits, PermissionAuto, PermissionPlan, PermissionBypass:
		return true
	default:
		return false
	}
}

// IsDangerous reports whether this permission mode disables all checks.
func (m PermissionMode) IsDangerous() bool {
	return m == PermissionBypass
}

// LoosensGuard reports whether switching into this mode requires owner privilege.
// Unrecognized modes fail closed (return true).
func (m PermissionMode) LoosensGuard() bool {
	switch m {
	case PermissionPlan, PermissionDefault:
		return false
	default:
		return true
	}
}

// Strictness returns the ordering level (lower is stricter).
func (m PermissionMode) Strictness() uint8 {
	switch m {
	case PermissionPlan:
		return 0
	case PermissionDefault:
		return 1
	case PermissionAcceptEdits:
		return 2
	case PermissionAuto:
		return 3
	case PermissionBypass:
		return 4
	default:
		return 1
	}
}

// LoosensFrom reports whether switching from `from` to `m` loosens the guard.
func (m PermissionMode) LoosensFrom(from PermissionMode) bool {
	return m.Strictness() > from.Strictness()
}

// PermissionApply indicates when a permission-mode switch takes effect.
type PermissionApply string

const (
	PermissionApplyImmediate PermissionApply = "immediate"
	PermissionApplyNextTurn  PermissionApply = "next_turn"
)

// SlashCommand describes one slash command offered by a runtime harness.
type SlashCommand struct {
	Name         string `json:"name"`
	Description  string `json:"description,omitempty"`
	ArgumentHint string `json:"argument_hint,omitempty"`
}

// RuntimeCapability describes what a supervised runtime harness supports under RC.
type RuntimeCapability struct {
	Runtime          string           `json:"runtime"`
	Label            string           `json:"label"`
	Available        bool             `json:"available"`
	Version          string           `json:"version,omitempty"`
	Steer            Delivery         `json:"steer,omitempty"`
	Interrupt        bool             `json:"interrupt,omitempty"`
	Approvals        bool             `json:"approvals,omitempty"`
	PartialMessages  bool             `json:"partial_messages,omitempty"`
	PermissionModes  []PermissionMode `json:"permission_modes,omitempty"`
	PermissionSwitch PermissionApply  `json:"permission_switch,omitempty"`
	Commands         []SlashCommand   `json:"commands,omitempty"`
	SupportsResume   bool             `json:"supports_resume"`
	SupportsSteer    bool             `json:"supports_steer"`
	SupportsModels   bool             `json:"supports_models"`
}

// SessionState represents the lifecycle state of a supervised RC session.
type SessionState string

const (
	SessionStarting SessionState = "starting"
	SessionIdle     SessionState = "idle"
	SessionRunning  SessionState = "running"
	SessionWaiting  SessionState = "waiting_approval"
	SessionStopped  SessionState = "stopped"
	SessionError    SessionState = "error"
)

// SessionStatus mirrors the upstream Rust session status enum on the wire.
type SessionStatus string

const (
	StatusIdle             SessionStatus = "idle"
	StatusRunning          SessionStatus = "running"
	StatusAwaitingApproval SessionStatus = "awaiting_approval"
	StatusDetached         SessionStatus = "detached"
	StatusEnded            SessionStatus = "ended"
)

// LeaseState describes who holds the write lease on a conversation.
type LeaseState string

const (
	LeaseHeld          LeaseState = "held"
	LeaseReleasing     LeaseState = "releasing"
	LeaseStale         LeaseState = "stale"
	LeaseReleaseFailed LeaseState = "release_failed"
)

// LeaseReason explains the latest lease transition.
type LeaseReason string

const (
	LeaseReasonTerminalOpened          LeaseReason = "terminal_opened"
	LeaseReasonLocalInput              LeaseReason = "local_input"
	LeaseReasonWebInput                LeaseReason = "web_input"
	LeaseReasonHeadlessEnded           LeaseReason = "headless_ended"
	LeaseReasonHeadlessEndedUnobserved LeaseReason = "headless_ended_unobserved"
)

// LeaseView is the viewer-facing summary of a conversation's write lease.
type LeaseView struct {
	Epoch    uint64      `json:"epoch"`
	Holder   string      `json:"holder"`
	State    LeaseState  `json:"state"`
	Reason   LeaseReason `json:"reason"`
	Takeable bool        `json:"takeable"`
	Device   string      `json:"device,omitempty"`
	Since    string      `json:"since"`
}

// NativeSourceRef identifies a registered native runtime store and generation.
type NativeSourceRef struct {
	SourceID   string `json:"source_id"`
	Generation uint64 `json:"generation"`
}

// SessionRef computes the deterministic local session reference matching Rust.
func (n NativeSourceRef) SessionRef(native string) string {
	h := sha256.New()
	h.Write([]byte("agit-native-session-v1\x00"))
	h.Write([]byte(n.SourceID))
	h.Write([]byte{0})
	h.Write([]byte(native))
	return "local-" + hex.EncodeToString(h.Sum(nil))
}

// SessionInfo describes an active or tracked RC session.
type SessionInfo struct {
	SessionID        string           `json:"session_id"`
	RuntimeSessionID string           `json:"runtime_session_id,omitempty"`
	WorkspaceID      string           `json:"workspace_id,omitempty"`
	ProjectID        string           `json:"project_id,omitempty"`
	Runtime          string           `json:"runtime"`
	Cwd              string           `json:"cwd"`
	State            SessionState     `json:"state"`
	PermissionMode   PermissionMode   `json:"permission_mode"`
	Dangerous        bool             `json:"dangerous"`
	Model            string           `json:"model,omitempty"`
	Title            string           `json:"title,omitempty"`
	Gist             string           `json:"gist,omitempty"`
	Repo             string           `json:"repo,omitempty"`
	Branch           string           `json:"branch,omitempty"`
	LastSeq          uint64           `json:"last_seq,omitempty"`
	Lease            *LeaseView       `json:"lease,omitempty"`
	NativeSource     *NativeSourceRef `json:"native_source,omitempty"`
	StartedAt        string           `json:"started_at"`
	UpdatedAt        string           `json:"updated_at"`
}

// Frame is the JSON-RPC-like envelope exchanged over RC WebSocket and local IPC.
type Frame struct {
	Type   string          `json:"type"` // "request", "response", "event"
	ID     string          `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *RPCError       `json:"error,omitempty"`
}

// RPCError carries structured error details on the RC wire.
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Hint    string `json:"hint,omitempty"`
}

// TurnEvent streams an IR event from a supervised harness to viewers.
type TurnEvent struct {
	SessionID string        `json:"session_id"`
	Seq       uint64        `json:"seq"`
	Event     adapter.Event `json:"event"`
}

// LocalWorkspace and LocalProject report bound workspaces to the Hub.
type LocalWorkspace struct {
	WorkspaceID string         `json:"workspace_id"`
	Projects    []LocalProject `json:"projects"`
}

type LocalProject struct {
	ProjectID string `json:"project_id"`
	LocalPath string `json:"local_path"`
	Exists    bool   `json:"exists"`
	GitOrigin string `json:"git_origin,omitempty"`
}

// Terminal wire types (terminal.*).

type TerminalOpen struct {
	WorkspaceID string   `json:"workspace_id,omitempty"`
	OpenID      string   `json:"open_id,omitempty"`
	InstanceID  string   `json:"instance_id,omitempty"`
	ProjectID   string   `json:"project_id,omitempty"`
	Cwd         string   `json:"cwd,omitempty"`
	Shell       string   `json:"shell,omitempty"`
	Args        []string `json:"args,omitempty"`
	Cols        uint16   `json:"cols,omitempty"`
	Rows        uint16   `json:"rows,omitempty"`
}

type TerminalOpenResult struct {
	TerminalID string `json:"terminal_id"`
	Cwd        string `json:"cwd"`
	Shell      string `json:"shell"`
	Cols       uint16 `json:"cols"`
	Rows       uint16 `json:"rows"`
}

type TerminalInputDelivery struct {
	InstanceID string `json:"instance_id"`
	ClientID   string `json:"client_id"`
	Sequence   uint64 `json:"sequence"`
}

type TerminalInput struct {
	TerminalID string                 `json:"terminal_id"`
	Data       string                 `json:"data"`
	Delivery   *TerminalInputDelivery `json:"delivery,omitempty"`
}

type TerminalResize struct {
	TerminalID string `json:"terminal_id"`
	Cols       uint16 `json:"cols"`
	Rows       uint16 `json:"rows"`
}

type TerminalClose struct {
	TerminalID string `json:"terminal_id"`
}

type TerminalOutput struct {
	TerminalID string `json:"terminal_id"`
	Seq        uint64 `json:"seq,omitempty"`
	Data       string `json:"data"`
}

type TerminalExited struct {
	TerminalID string `json:"terminal_id"`
	Code       *int   `json:"code,omitempty"`
}

// Approval wire types (approval.*).

type ApprovalKind string

const (
	ApprovalKindExec                 ApprovalKind = "exec"
	ApprovalKindFileChange           ApprovalKind = "file_change"
	ApprovalKindPermissionEscalation ApprovalKind = "permission_escalation"
)

type OwnerReason string

const (
	OwnerReasonEscalates  OwnerReason = "escalates"
	OwnerReasonUnprovable OwnerReason = "unprovable"
)

type ApprovalDecision string

const (
	ApprovalAllow ApprovalDecision = "allow"
	ApprovalDeny  ApprovalDecision = "deny"
)

type ApprovalScope string

const (
	ApprovalScopeOnce    ApprovalScope = "once"
	ApprovalScopeSession ApprovalScope = "session"
)

type ApprovalRequest struct {
	ApprovalID              string          `json:"approval_id"`
	SessionID               string          `json:"session_id"`
	TurnID                  string          `json:"turn_id,omitempty"`
	WorkspaceID             string          `json:"workspace_id,omitempty"`
	Kind                    ApprovalKind    `json:"kind"`
	Tool                    string          `json:"tool"`
	Input                   json.RawMessage `json:"input,omitempty"`
	Summary                 string          `json:"summary"`
	Paths                   []string        `json:"paths,omitempty"`
	TimeoutSecs             uint64          `json:"timeout_secs,omitempty"`
	RequiresOwner           bool            `json:"requires_owner"`
	OwnerReason             OwnerReason     `json:"owner_reason,omitempty"`
	CanAllowForSession      bool            `json:"can_allow_for_session,omitempty"`
	SuggestedPermissionMode PermissionMode  `json:"suggested_permission_mode,omitempty"`
	RequestedAt             string          `json:"requested_at"`
	DeniedThisTurn          uint32          `json:"denied_this_turn,omitempty"`
	DeniedSameTarget        uint32          `json:"denied_same_target,omitempty"`
}

type ApprovalResponse struct {
	ApprovalID string              `json:"approval_id"`
	SessionID  string              `json:"session_id"`
	Decision   ApprovalDecision    `json:"decision"`
	Scope      ApprovalScope       `json:"scope,omitempty"`
	Message    string              `json:"message,omitempty"`
	By         string              `json:"by,omitempty"`
	Answers    map[string][]string `json:"answers,omitempty"`
}

type ApprovalResolved struct {
	SessionID  string           `json:"session_id"`
	ApprovalID string           `json:"approval_id"`
	Decision   ApprovalDecision `json:"decision,omitempty"`
}

// Local IPC control protocol types matching src/rc/control_protocol.rs.

type CloudPresence string

const (
	CloudPresenceConnecting CloudPresence = "connecting"
	CloudPresenceConnected  CloudPresence = "connected"
	CloudPresenceFailed     CloudPresence = "failed"
)

type CloudLine struct {
	Hub      string        `json:"hub"`
	Enrolled bool          `json:"enrolled"`
	Pending  bool          `json:"pending"`
	Presence CloudPresence `json:"presence"`
	Error    string        `json:"error,omitempty"`
}

type SessionLine struct {
	SessionID string `json:"session_id"`
	Runtime   string `json:"runtime"`
	Status    string `json:"status"`
	LastSeq   uint64 `json:"last_seq"`
}

type DaemonStatus struct {
	PID         int           `json:"pid"`
	Hub         string        `json:"hub"`
	Online      bool          `json:"online"`
	UptimeSecs  uint64        `json:"uptime_secs"`
	AgitVersion string        `json:"agit_version"`
	Sessions    []SessionLine `json:"sessions"`
	Cloud       []CloudLine   `json:"cloud,omitempty"`
}

type ControlRequest struct {
	Op        string `json:"op"` // "status", "stop", "reload_secrets", "terminal_opened", ...
	ThreadID  string `json:"thread_id,omitempty"`
	PID       uint32 `json:"pid,omitempty"`
	Plugin    bool   `json:"plugin,omitempty"`
	Leaf      string `json:"leaf,omitempty"`
	SessionID string `json:"session_id,omitempty"`
}

type ControlReply struct {
	Reply   string        `json:"reply"` // "status", "stopping", "recorded", "error"
	Status  *DaemonStatus `json:"status,omitempty"`
	Message string        `json:"message,omitempty"`
}

// RC RPC method parameter and result types.

type RuntimeSource struct {
	SourceID   string `json:"source_id"`
	Runtime    string `json:"runtime"`
	HomePath   string `json:"home_path"`
	Generation uint64 `json:"generation"`
	Enabled    bool   `json:"enabled"`
	UpdatedAt  string `json:"updated_at"`
}

type SourcesParams struct {
	Action   string `json:"action,omitempty"` // "list", "add", "remove"
	SourceID string `json:"source_id,omitempty"`
	Runtime  string `json:"runtime,omitempty"`
	HomePath string `json:"home_path,omitempty"`
}

type SourcesResult struct {
	Sources []RuntimeSource `json:"sources"`
}

type LocalParams struct {
	Action string `json:"action,omitempty"` // "status", "info"
}

type LocalResult struct {
	Running    bool   `json:"running"`
	PID        int    `json:"pid"`
	Addr       string `json:"addr"`
	SocketPath string `json:"socket_path,omitempty"`
	StartedAt  string `json:"started_at"`
	Sessions   int    `json:"sessions"`
	Terminals  int    `json:"terminals"`
}

type CloudParams struct {
	Action   string `json:"action,omitempty"` // "status", "enroll", "connect", "disconnect"
	HubURL   string `json:"hub_url,omitempty"`
	DeviceID string `json:"device_id,omitempty"`
	Token    string `json:"token,omitempty"`
}

type CloudResult struct {
	Enrolled  bool          `json:"enrolled"`
	Revoked   bool          `json:"revoked"`
	HubURL    string        `json:"hub_url,omitempty"`
	DeviceID  string        `json:"device_id,omitempty"`
	Presence  CloudPresence `json:"presence"`
	Connected bool          `json:"connected"`
	Error     string        `json:"error,omitempty"`
}

type RevokeParams struct {
	DeviceID string `json:"device_id,omitempty"`
	Reason   string `json:"reason,omitempty"`
}

type RevokeResult struct {
	Revoked   bool   `json:"revoked"`
	DeviceID  string `json:"device_id,omitempty"`
	RevokedAt string `json:"revoked_at"`
}

type GrantParams struct {
	WorkspaceID string `json:"workspace_id"`
	Command     string `json:"command"`
}

type GrantResult struct {
	WorkspaceID string   `json:"workspace_id"`
	Command     string   `json:"command"`
	Granted     bool     `json:"granted"`
	Existed     bool     `json:"existed,omitempty"`
	Commands    []string `json:"commands"`
}

type GrantsParams struct {
	WorkspaceID string `json:"workspace_id,omitempty"`
}

type GrantsResult struct {
	Grants map[string][]string `json:"grants"`
}

type TunnelParams struct {
	Action    string            `json:"action,omitempty"` // "list", "open", "close"
	TunnelID  string            `json:"tunnel_id,omitempty"`
	WSURL     string            `json:"ws_url,omitempty"`
	TargetTCP string            `json:"target_tcp,omitempty"`
	Headers   map[string]string `json:"headers,omitempty"`
}

type TunnelInfo struct {
	TunnelID  string `json:"tunnel_id"`
	WSURL     string `json:"ws_url"`
	TargetTCP string `json:"target_tcp"`
	State     string `json:"state"`
	StartedAt string `json:"started_at"`
	LastError string `json:"last_error,omitempty"`
}

type TunnelResult struct {
	Tunnel  *TunnelInfo  `json:"tunnel,omitempty"`
	Tunnels []TunnelInfo `json:"tunnels,omitempty"`
	Closed  bool         `json:"closed,omitempty"`
}

type LandParams struct {
	Slug             string `json:"slug"`
	AgentID          string `json:"agent_id"`
	Branch           string `json:"branch"`
	Runtime          string `json:"runtime"`
	Session          string `json:"session"`
	Cwd              string `json:"cwd"`
	LocalOwner       bool   `json:"local_owner,omitempty"`
	AdoptUnclaimed   bool   `json:"adopt_unclaimed,omitempty"`
	SourceID         string `json:"source_id,omitempty"`
	SourceGeneration uint64 `json:"source_generation,omitempty"`
}

type LandResult struct {
	Landed   bool   `json:"landed"`
	LinkKey  string `json:"link_key"`
	Slug     string `json:"slug"`
	AgentID  string `json:"agent_id"`
	Branch   string `json:"branch"`
	Runtime  string `json:"runtime"`
	Session  string `json:"session"`
	Cwd      string `json:"cwd"`
	LandedAt string `json:"landed_at"`
}
