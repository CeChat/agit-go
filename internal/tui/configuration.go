package tui

import (
	"fmt"
	"strings"

	"github.com/CeChat/agit-go/internal/ui"
)

// ConfigSource indicates where an effective configuration value originates.
type ConfigSource int

const (
	ConfigSourceUnset ConfigSource = iota
	ConfigSourceDefault
	ConfigSourceStored
	ConfigSourceEnvironment
)

func (cs ConfigSource) label() string {
	switch cs {
	case ConfigSourceEnvironment:
		return "env"
	case ConfigSourceStored:
		return "stored"
	case ConfigSourceDefault:
		return "default"
	default:
		return "unset"
	}
}

// ConfigEntry represents one editable configuration key and its effective/stored/env values.
type ConfigEntry struct {
	Key             string
	Effective       string
	Stored          string
	EnvironmentName string
	Environment     string
	Source          ConfigSource
	Description     string
}

// ConfigApplyFunc persists (or unsets when val == nil) a configuration key.
type ConfigApplyFunc func(key string, val *string) error

// ConfigScreen implements the zero-argument `agit config` interactive editor.
type ConfigScreen struct {
	Identity string
	Entries  []ConfigEntry
	Selected int
	Editing  bool
	Buffer   string
	Notice   string
	Apply    ConfigApplyFunc
	Theme    *ui.Theme
}

// NewConfigScreen creates a ConfigScreen for the given entries.
func NewConfigScreen(entries []ConfigEntry, apply ConfigApplyFunc, theme *ui.Theme) *ConfigScreen {
	if theme == nil {
		theme = ui.PlainTheme()
	}
	return &ConfigScreen{
		Entries: entries,
		Apply:   apply,
		Theme:   theme,
	}
}

// Title returns the screen title.
func (s *ConfigScreen) Title() string { return "agit config" }

func (s *ConfigScreen) editableValue(e ConfigEntry) string {
	if e.Source == ConfigSourceEnvironment {
		return e.Stored
	}
	if e.Stored != "" {
		return e.Stored
	}
	return e.Effective
}

// Update handles a key event in navigation or inline-editing mode.
func (s *ConfigScreen) Update(key Key) Action {
	if key.Kind == KeyCtrlC {
		return Action{Kind: ActionQuit}
	}
	s.Notice = ""

	if s.Editing {
		switch key.Kind {
		case KeyEscape:
			s.Editing = false
		case KeyBackspace:
			if s.Buffer != "" {
				r := []rune(s.Buffer)
				s.Buffer = string(r[:len(r)-1])
			}
		case KeyEnter:
			if s.Selected < 0 || s.Selected >= len(s.Entries) {
				s.Editing = false
				return Action{Kind: ActionStay}
			}
			val := strings.TrimSpace(s.Buffer)
			if val == "" {
				s.Notice = "a stored value cannot be empty; press u to unset it."
				return Action{Kind: ActionStay}
			}
			entry := &s.Entries[s.Selected]
			if s.Apply != nil {
				if err := s.Apply(entry.Key, &val); err != nil {
					s.Notice = err.Error()
					return Action{Kind: ActionStay}
				}
			}
			entry.Stored = val
			if entry.Source != ConfigSourceEnvironment {
				entry.Effective = val
				entry.Source = ConfigSourceStored
			}
			s.Editing = false
			s.Notice = fmt.Sprintf("saved %s", entry.Key)
		case KeyRune:
			s.Buffer += string(key.Rune)
		}
		return Action{Kind: ActionStay}
	}

	switch key.Kind {
	case KeyEscape:
		return Action{Kind: ActionQuit}
	case KeyDown:
		s.Selected = ClampIndex(s.Selected+1, len(s.Entries))
	case KeyUp:
		s.Selected = ClampIndex(s.Selected-1, len(s.Entries))
	case KeyEnter:
		if s.Selected >= 0 && s.Selected < len(s.Entries) {
			s.Buffer = s.editableValue(s.Entries[s.Selected])
			s.Editing = true
		}
	case KeyRune:
		switch key.Rune {
		case 'q':
			return Action{Kind: ActionQuit}
		case 'j':
			s.Selected = ClampIndex(s.Selected+1, len(s.Entries))
		case 'k':
			s.Selected = ClampIndex(s.Selected-1, len(s.Entries))
		case 'e':
			if s.Selected >= 0 && s.Selected < len(s.Entries) {
				s.Buffer = s.editableValue(s.Entries[s.Selected])
				s.Editing = true
			}
		case 'u':
			if s.Selected >= 0 && s.Selected < len(s.Entries) {
				entry := &s.Entries[s.Selected]
				if s.Apply != nil {
					if err := s.Apply(entry.Key, nil); err != nil {
						s.Notice = err.Error()
						return Action{Kind: ActionStay}
					}
				}
				entry.Stored = ""
				if entry.Source == ConfigSourceStored {
					entry.Effective = ""
					entry.Source = ConfigSourceUnset
				}
				s.Notice = fmt.Sprintf("unset %s", entry.Key)
			}
		}
	}
	return Action{Kind: ActionStay}
}

func configEditingRow(key, buffer string, width int) string {
	valueFloor := width / 2
	keyBudget := width - valueFloor - 3
	if keyBudget < 0 {
		keyBudget = 0
	}
	k := ui.TruncateWidth(key, keyBudget)
	prefix := ""
	if k != "" {
		prefix = k + " = "
	}
	valBudget := width - ui.DisplayWidth(prefix)
	return prefix + DraftTail(buffer, valBudget)
}

// Render formats the configuration editor into a deterministic width x height frame.
func (s *ConfigScreen) Render(width, height int) string {
	s.Selected = ClampIndex(s.Selected, len(s.Entries))
	panes := ComputeLayout(width, height)
	rowW := panes.List.Width - 4

	listLines := make([]string, 0, len(s.Entries)+1)
	if s.Notice != "" {
		listLines = append(listLines, s.Notice)
	}
	for i, e := range s.Entries {
		prefix := "  "
		if i == s.Selected {
			prefix = "▸ "
		}
		if s.Editing && i == s.Selected {
			listLines = append(listLines, prefix+configEditingRow(e.Key, s.Buffer, rowW))
			continue
		}
		eff := e.Effective
		if eff == "" {
			eff = "(unset)"
		}
		row := fmt.Sprintf("%-19s [%-7s] %s", e.Key, e.Source.label(), eff)
		listLines = append(listLines, prefix+ui.TruncateWidth(row, rowW))
	}

	var detailB strings.Builder
	if s.Notice != "" {
		detailB.WriteString(s.Notice)
		detailB.WriteString("\n\n")
	}
	if len(s.Entries) > 0 && s.Selected < len(s.Entries) {
		e := s.Entries[s.Selected]
		fmt.Fprintf(&detailB, "key        %s\n", e.Key)
		if s.Editing {
			fmt.Fprintf(&detailB, "editing    %s_\n", s.Buffer)
		}
		eff := e.Effective
		if eff == "" {
			eff = "(unset)"
		}
		stored := e.Stored
		if stored == "" {
			stored = "(unset)"
		}
		fmt.Fprintf(&detailB, "effective  %s (%s)\n", eff, e.Source.label())
		fmt.Fprintf(&detailB, "stored     %s\n", stored)
		if e.EnvironmentName != "" {
			envVal := e.Environment
			if envVal == "" {
				envVal = "not set"
			}
			fmt.Fprintf(&detailB, "environment $%s = %s\n", e.EnvironmentName, envVal)
		}
		if e.Description != "" {
			detailB.WriteByte('\n')
			detailB.WriteString(e.Description)
		}
		if e.Source == ConfigSourceEnvironment {
			envName := e.EnvironmentName
			if envName == "" {
				envName = "environment"
			}
			fmt.Fprintf(&detailB, "\n\n$%s overrides the stored value. Editing or unsetting the file does not change this process.", envName)
		}
	}
	detailW := 40
	if panes.Detail != nil {
		detailW = panes.Detail.Width - 2
	}
	detailLines := WrapTextLines(detailB.String(), detailW)

	footer := "↑↓ move   enter/e edit   u unset   q quit"
	if s.Editing {
		footer = "type value   enter save   esc cancel"
	}
	return RenderTwoPaneFrame(
		width, height,
		Status{Title: s.Title(), Identity: s.Identity},
		"global configuration", listLines,
		"setting", detailLines,
		footer,
		s.Theme,
	)
}

var _ Screen = (*ConfigScreen)(nil)
