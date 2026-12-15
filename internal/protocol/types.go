// Package protocol defines the wire types for agit Remote Control (agit rc),
// shared between the daemon (agitd), CLI, and Hub relay.
package protocol

import (
	"encoding/json"

	"github.com/CeChat/agit-go/internal/adapter"
)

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

// RuntimeCapability describes what a supervised runtime harness supports under RC.
type RuntimeCapability struct {
	Runtime         string           `json:"runtime"`
	Label           string           `json:"label"`
	Available       bool             `json:"available"`
	PermissionModes []PermissionMode `json:"permission_modes,omitempty"`
	SupportsResume  bool             `json:"supports_resume"`
	SupportsSteer   bool             `json:"supports_steer"`
	SupportsModels  bool             `json:"supports_models"`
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

// SessionInfo describes an active or tracked RC session.
type SessionInfo struct {
	SessionID      string         `json:"session_id"`
	Runtime        string         `json:"runtime"`
	Cwd            string         `json:"cwd"`
	State          SessionState   `json:"state"`
	PermissionMode PermissionMode `json:"permission_mode"`
	Dangerous      bool           `json:"dangerous"`
	Model          string         `json:"model,omitempty"`
	Title          string         `json:"title,omitempty"`
	Repo           string         `json:"repo,omitempty"`
	Branch         string         `json:"branch,omitempty"`
	StartedAt      string         `json:"started_at"`
	UpdatedAt      string         `json:"updated_at"`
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
}

// TurnEvent streams an IR event from a supervised harness to viewers.
type TurnEvent struct {
	SessionID string        `json:"session_id"`
	Seq       uint64        `json:"seq"`
	Event     adapter.Event `json:"event"`
}
