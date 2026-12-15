// Package adapter defines the runtime intermediate representation (IR)
// and adapter interface shared across all AI coding runtimes (including omp).
package adapter

import (
	"fmt"
	"strings"
	"sync"
	"unicode/utf8"
)

// EventKind classifies an event in a normalized agent session IR.
type EventKind string

const (
	EventUserPrompt       EventKind = "user_prompt"
	EventUserInterjection EventKind = "user_interjection"
	EventAssistantReply   EventKind = "assistant_reply"
	EventToolUse          EventKind = "tool_use"
	EventToolResult       EventKind = "tool_result"
	EventFileEdit         EventKind = "file_edit"
	EventCompactFiltered  EventKind = "compact_filtered"
	EventCompactSummary   EventKind = "compact_summary"
	EventTurnEnd          EventKind = "turn_end"
	EventOther            EventKind = "other"
)

// IsConversation reports whether an EventKind is conversational content
// that settlement lands, rather than bookkeeping or a turn terminator.
func IsConversation(kind EventKind) bool {
	return kind != EventOther && kind != EventTurnEnd
}

// Event is a single normalized event in a Session IR.
type Event struct {
	Kind      EventKind `json:"kind"`
	Text      string    `json:"text,omitempty"`
	Timestamp string    `json:"timestamp,omitempty"`
	Paths     []string  `json:"paths,omitempty"`
	Tool      string    `json:"tool,omitempty"`
	Line      *int      `json:"line,omitempty"`
}

// ToolDetails holds expanded details for a tool call/result extracted from raw JSONL.
type ToolDetails struct {
	CallID    string `json:"call_id,omitempty"`
	Tool      string `json:"tool,omitempty"`
	Arguments string `json:"arguments,omitempty"`
	Output    string `json:"output,omitempty"`
	IsError   bool   `json:"is_error,omitempty"`
}

// Counts summarizes activity metrics for a Session IR.
type Counts struct {
	Prompts       int `json:"prompts"`
	Interjections int `json:"interjections"`
	Replies       int `json:"replies"`
	Tools         int `json:"tools"`
	Edits         int `json:"edits"`
	Outputs       int `json:"outputs"`
	Dropped       int `json:"dropped"`
	Compactions   int `json:"compactions"`
}

// Session is the runtime-neutral intermediate representation (IR) of an agent conversation.
type Session struct {
	ID      string  `json:"id"`
	Runtime string  `json:"runtime"`
	Cwd     string  `json:"cwd,omitempty"`
	Title   string  `json:"title,omitempty"`
	Model   string  `json:"model,omitempty"`
	Events  []Event `json:"events"`
}

// Gist returns the first real user prompt shortened to max runes.
func (s *Session) Gist(maxRunes int) string {
	for _, ev := range s.Events {
		if ev.Kind == EventUserPrompt && strings.TrimSpace(ev.Text) != "" {
			return shortenRunes(strings.TrimSpace(ev.Text), maxRunes)
		}
	}
	return ""
}

// Counts tallies event categories across the session.
func (s *Session) Counts() Counts {
	var c Counts
	for _, ev := range s.Events {
		switch ev.Kind {
		case EventUserPrompt:
			c.Prompts++
		case EventUserInterjection:
			c.Interjections++
		case EventAssistantReply:
			c.Replies++
		case EventToolUse:
			c.Tools++
		case EventFileEdit:
			c.Edits++
		case EventToolResult:
			c.Outputs++
		case EventCompactFiltered, EventCompactSummary:
			c.Compactions++
		case EventOther:
			c.Dropped++
		}
	}
	return c
}

// LastTimestamp returns the last non-empty event timestamp in the session.
func (s *Session) LastTimestamp() string {
	for i := len(s.Events) - 1; i >= 0; i-- {
		if s.Events[i].Timestamp != "" {
			return s.Events[i].Timestamp
		}
	}
	return ""
}

func shortenRunes(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if max <= 0 || utf8.RuneCountInString(s) <= max {
		return s
	}
	runes := []rune(s)
	if max <= 1 {
		return string(runes[:max])
	}
	return string(runes[:max-1]) + "…"
}

// SessionRef is a lightweight index entry discovered on disk without full parsing.
type SessionRef struct {
	ID        string `json:"id"`
	Runtime   string `json:"runtime"`
	Path      string `json:"path"`
	Cwd       string `json:"cwd,omitempty"`
	Title     string `json:"title,omitempty"`
	Preview   string `json:"preview,omitempty"`
	UpdatedAt string `json:"updated_at,omitempty"`
	SizeBytes int64  `json:"size_bytes,omitempty"`
}

// Capability describes what operations an adapter supports.
type Capability struct {
	CanDiscover bool `json:"can_discover"`
	CanParse    bool `json:"can_parse"`
	CanRender   bool `json:"can_render"`
	CanLaunch   bool `json:"can_launch"`
	CanSetup    bool `json:"can_setup"`
}

// Installed describes a session written into a runtime's native storage.
type Installed struct {
	Runtime    string `json:"runtime"`
	SessionID  string `json:"session_id"`
	Path       string `json:"path"`
	Cwd        string `json:"cwd,omitempty"`
	LossyCount int    `json:"lossy_count,omitempty"`
}

// RecordClass classifies a raw native JSONL record for tail settlement.
type RecordClass string

const (
	RecordMetadata RecordClass = "metadata"
	RecordContent  RecordClass = "content"
	RecordUnknown  RecordClass = "unknown"
)

// Adapter translates between a specific AI coding runtime's on-disk format and the agit IR.
type Adapter interface {
	// ID returns the canonical runtime identifier (e.g. "omp", "claude-code", "codex", "pi").
	ID() string
	// Label returns the human-readable display name (e.g. "OMP (oh-my-pi)", "Claude Code").
	Label() string
	// Aliases returns accepted short names/aliases (e.g. ["oh-my-pi"] for omp).
	Aliases() []string
	// Capabilities returns what this adapter supports.
	Capabilities() Capability
	// Discover lists native sessions on disk without parsing full transcripts.
	Discover() ([]SessionRef, error)
	// Locate finds the native transcript file for a given session ID.
	Locate(sessionID string) (string, error)
	// Parse parses raw native transcript bytes into the unified Session IR.
	Parse(raw []byte) (*Session, error)
	// Render converts a Session IR into this runtime's native transcript format.
	Render(session *Session) ([]byte, error)
	// Install writes a Session IR (or raw native bytes if same runtime) into this runtime's on-disk store.
	Install(session *Session, raw []byte, sourceRuntime string, cwd string) (*Installed, error)
	// RecordClass classifies a raw JSON object line from this runtime's transcript.
	RecordClass(record map[string]any) RecordClass
	// StartCommand returns the shell command to start a fresh session in cwd (empty if unsupported).
	StartCommand(cwd string) string
	// ResumeCommand returns the shell command to resume an installed session (empty if unsupported).
	ResumeCommand(sessionID string, sessionPath string, cwd string, prompt string) string
	// SkillDir returns the directory where agit installs its skill for this runtime (empty if unsupported).
	SkillDir() (string, error)
}

// RuntimeRegistration binds a runtime ID and aliases to its Adapter constructor.
type RuntimeRegistration struct {
	ID      string
	Label   string
	Aliases []string
	Create  func() Adapter
}

var (
	registryMu sync.RWMutex
	registered []RuntimeRegistration
)

// Register adds a runtime adapter to the global registry.
func Register(reg RuntimeRegistration) {
	registryMu.Lock()
	defer registryMu.Unlock()
	for i := range registered {
		if registered[i].ID == reg.ID {
			registered[i] = reg
			return
		}
	}
	registered = append(registered, reg)
}

// All returns all registered runtimes in registration order.
func All() []RuntimeRegistration {
	registryMu.RLock()
	defer registryMu.RUnlock()
	out := make([]RuntimeRegistration, len(registered))
	copy(out, registered)
	return out
}

func normalizeLocked(name string) (string, error) {
	key := strings.ToLower(strings.TrimSpace(name))
	for _, r := range registered {
		if r.ID == key {
			return r.ID, nil
		}
		for _, a := range r.Aliases {
			if a == key {
				return r.ID, nil
			}
		}
	}
	ids := make([]string, 0, len(registered))
	for _, r := range registered {
		ids = append(ids, r.ID)
	}
	return "", fmt.Errorf("unknown runtime %q; registered: %s", name, strings.Join(ids, ", "))
}

// Normalize resolves a runtime name or alias to its canonical runtime ID.
func Normalize(name string) (string, error) {
	registryMu.RLock()
	defer registryMu.RUnlock()
	return normalizeLocked(name)
}

// Get returns a new Adapter instance for the named runtime or alias.
func Get(name string) (Adapter, error) {
	registryMu.RLock()
	id, err := normalizeLocked(name)
	if err != nil {
		registryMu.RUnlock()
		return nil, err
	}
	var create func() Adapter
	for _, r := range registered {
		if r.ID == id {
			create = r.Create
			break
		}
	}
	registryMu.RUnlock()
	if create != nil {
		return create(), nil
	}
	return nil, fmt.Errorf("runtime %q not found", name)
}

// RuntimeLabel returns the human-readable label for a runtime ID or alias.
func RuntimeLabel(name string) string {
	registryMu.RLock()
	defer registryMu.RUnlock()
	id, err := normalizeLocked(name)
	if err != nil {
		return "agent"
	}
	for _, r := range registered {
		if r.ID == id {
			return r.Label
		}
	}
	return "agent"
}

// ShellQuote safely single-quotes an argument for POSIX sh.
func ShellQuote(s string) string {
	if s == "" {
		return "''"
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
