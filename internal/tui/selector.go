package tui

import (
	"fmt"
	"sort"
	"strings"
	"unicode"

	"github.com/CeChat/agit-go/internal/ui"
)

// SelectorScope captures the runtime and project visibility scope for candidate pickers.
type SelectorScope struct {
	Runtime     string // empty means "all runtimes"
	AllProjects bool
}

// Includes reports whether a candidate with runtime and here-project flag is included in scope.
func (s SelectorScope) Includes(runtime string, here bool) bool {
	if !s.AllProjects && !here {
		return false
	}
	if s.Runtime != "" && s.Runtime != runtime {
		return false
	}
	return true
}

// CycleRuntime advances Runtime through runtimes and wraps back to "" (all runtimes).
func (s *SelectorScope) CycleRuntime(runtimes []string) {
	if len(runtimes) == 0 {
		s.Runtime = ""
		return
	}
	if s.Runtime == "" {
		s.Runtime = runtimes[0]
		return
	}
	for i, rt := range runtimes {
		if rt == s.Runtime {
			if i+1 < len(runtimes) {
				s.Runtime = runtimes[i+1]
			} else {
				s.Runtime = ""
			}
			return
		}
	}
	s.Runtime = runtimes[0]
}

// Label returns a human-readable summary of the active scope.
func (s SelectorScope) Label() string {
	rt := s.Runtime
	if rt == "" {
		rt = "all runtimes"
	}
	proj := "current project"
	if s.AllProjects {
		proj = "all projects"
	}
	return fmt.Sprintf("%s · %s", rt, proj)
}

// NormalizeRuntimes sorts, deduplicates, and filters runtime names.
func NormalizeRuntimes(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, v := range values {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}

// SanitizeProjectLabel escapes control characters in a project directory label.
func SanitizeProjectLabel(cwd string) string {
	if cwd == "" {
		return "unknown"
	}
	var b strings.Builder
	b.Grow(len(cwd))
	for _, ch := range cwd {
		if unicode.IsControl(ch) {
			b.WriteString(fmt.Sprintf("\\u%04x", ch))
		} else {
			b.WriteRune(ch)
		}
	}
	return b.String()
}

// SelectorScreen lets the user pre-select a runtime scope before viewing candidates.
type SelectorScreen struct {
	ScreenTitle string
	Identity    string
	Runtimes    []string
	Selected    int
	Theme       *ui.Theme
}

// NewSelectorScreen creates a runtime scope selector screen.
func NewSelectorScreen(title string, runtimes []string, theme *ui.Theme) *SelectorScreen {
	if title == "" {
		title = "agit"
	}
	if theme == nil {
		theme = ui.PlainTheme()
	}
	return &SelectorScreen{
		ScreenTitle: title,
		Runtimes:    NormalizeRuntimes(runtimes),
		Theme:       theme,
	}
}

// Title returns the screen title.
func (s *SelectorScreen) Title() string { return s.ScreenTitle }

// ChosenScope returns the SelectorScope corresponding to Selected.
func (s *SelectorScreen) ChosenScope() SelectorScope {
	if s.Selected <= 0 || s.Selected > len(s.Runtimes) {
		return SelectorScope{}
	}
	return SelectorScope{Runtime: s.Runtimes[s.Selected-1]}
}

// Update handles key events for the runtime selector.
func (s *SelectorScreen) Update(key Key) Action {
	total := len(s.Runtimes) + 1
	switch key.Kind {
	case KeyCtrlC, KeyEscape:
		return Action{Kind: ActionQuit}
	case KeyDown, KeyTab:
		s.Selected = (s.Selected + 1) % total
	case KeyUp, KeyBackTab:
		s.Selected = (s.Selected + total - 1) % total
	case KeyEnter:
		return Action{Kind: ActionSubmit, Payload: s.ChosenScope()}
	case KeyRune:
		switch key.Rune {
		case 'q':
			return Action{Kind: ActionQuit}
		case 'j':
			s.Selected = (s.Selected + 1) % total
		case 'k':
			s.Selected = (s.Selected + total - 1) % total
		}
	}
	return Action{Kind: ActionStay}
}

// Render formats the runtime scope selector into a deterministic width x height frame.
func (s *SelectorScreen) Render(width, height int) string {
	options := make([]string, 0, len(s.Runtimes)+1)
	options = append(options, "all runtimes")
	options = append(options, s.Runtimes...)
	s.Selected = ClampIndex(s.Selected, len(options))

	lines := make([]string, 0, len(options))
	for i, opt := range options {
		prefix := "  "
		if i == s.Selected {
			prefix = "▸ "
		}
		lines = append(lines, prefix+opt)
	}

	return RenderSinglePaneFrame(
		width, height,
		Status{Title: s.ScreenTitle + " · choose a runtime scope", Identity: s.Identity},
		"runtime",
		lines,
		"tab/↑↓ runtime   enter candidates   esc cancel",
		s.Theme,
	)
}

var _ Screen = (*SelectorScreen)(nil)
