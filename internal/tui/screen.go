package tui

// ActionKind classifies the outcome of handling a key event on a Screen/Model.
type ActionKind int

const (
	ActionStay ActionKind = iota
	ActionQuit
	ActionSubmit
	ActionBack
	ActionSwitch
	ActionOpen
)

// Action represents the result of a Screen/Model Update call.
type Action struct {
	Kind    ActionKind
	Target  string
	Payload any
}

// Model is the core interactive state machine for any TUI screen.
// Implementations are pure and deterministically testable without a live TTY.
type Model interface {
	Update(key Key) Action
	Render(width, height int) string
}

// Screen extends Model with a human-readable screen title.
type Screen interface {
	Model
	Title() string
}

// ClampIndex clamps an index to [0, n-1], returning 0 when n <= 0.
func ClampIndex(idx, n int) int {
	if n <= 0 {
		return 0
	}
	if idx < 0 {
		return 0
	}
	if idx >= n {
		return n - 1
	}
	return idx
}

// ClampOffset adjusts a scroll offset so selected remains visible within visibleRows.
func ClampOffset(offset, selected, total, visibleRows int) int {
	if total <= 0 || visibleRows <= 0 {
		return 0
	}
	if offset > selected {
		offset = selected
	}
	if selected >= offset+visibleRows {
		offset = selected - visibleRows + 1
	}
	if offset < 0 {
		offset = 0
	}
	maxOff := total - visibleRows
	if maxOff < 0 {
		maxOff = 0
	}
	if offset > maxOff {
		offset = maxOff
	}
	return offset
}
