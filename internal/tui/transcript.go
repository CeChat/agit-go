package tui

import (
	"fmt"
	"time"

	"github.com/CeChat/agit-go/internal/ui"
)

// TranscriptFocus tracks which pane has keyboard focus on TranscriptScreen.
type TranscriptFocus int

const (
	TranscriptFocusList TranscriptFocus = iota
	TranscriptFocusConversation
)

// TranscriptEntry represents one session or turn in the left pane and its conversation source.
type TranscriptEntry struct {
	Label  string
	Note   string
	When   time.Time
	Text   string
	Loader func() string
}

// TranscriptScreen renders a list of sessions/turns on the left and cached conversation text on the right.
type TranscriptScreen struct {
	ScreenTitle string
	Identity    string
	Entries     []TranscriptEntry
	Selected    int
	ListOffset  int
	ConvScroll  int
	Focus       TranscriptFocus
	Filter      Filter
	Now         time.Time
	Theme       *ui.Theme
	cache       map[int]string
}

// NewTranscriptScreen creates a TranscriptScreen with the given entries.
func NewTranscriptScreen(title string, entries []TranscriptEntry, theme *ui.Theme) *TranscriptScreen {
	if title == "" {
		title = "agit show"
	}
	if theme == nil {
		theme = ui.PlainTheme()
	}
	return &TranscriptScreen{
		ScreenTitle: title,
		Entries:     entries,
		Theme:       theme,
		cache:       make(map[int]string),
	}
}

// Title returns the screen title.
func (s *TranscriptScreen) Title() string { return s.ScreenTitle }

func (s *TranscriptScreen) filteredIndices() []int {
	out := make([]int, 0, len(s.Entries))
	for i, e := range s.Entries {
		if s.Filter.Matches(e.Label + " " + e.Note) {
			out = append(out, i)
		}
	}
	return out
}

func (s *TranscriptScreen) textFor(idx int) string {
	if idx < 0 || idx >= len(s.Entries) {
		return ""
	}
	if cached, ok := s.cache[idx]; ok {
		return cached
	}
	e := s.Entries[idx]
	txt := e.Text
	if txt == "" && e.Loader != nil {
		txt = e.Loader()
	}
	if txt == "" {
		txt = "(nothing recorded at this point)"
	}
	s.cache[idx] = txt
	return txt
}

// Update handles keyboard navigation, focus switching, filtering, and conversation scrolling.
func (s *TranscriptScreen) Update(key Key) Action {
	if key.Kind == KeyCtrlC {
		return Action{Kind: ActionQuit}
	}
	if s.Filter.Active {
		switch key.Kind {
		case KeyEscape:
			s.Filter.Close()
		case KeyEnter:
			s.Filter.Blur()
		case KeyBackspace:
			s.Filter.Pop()
		case KeyRune:
			s.Filter.Push(key.Rune)
		}
		s.Selected = 0
		s.ListOffset = 0
		s.ConvScroll = 0
		return Action{Kind: ActionStay}
	}

	view := s.filteredIndices()
	if s.Focus == TranscriptFocusConversation {
		switch key.Kind {
		case KeyEscape:
			s.Focus = TranscriptFocusList
		case KeyTab:
			s.Focus = TranscriptFocusList
		case KeyDown:
			s.ConvScroll++
		case KeyUp:
			if s.ConvScroll > 0 {
				s.ConvScroll--
			}
		case KeyPageDown:
			s.ConvScroll += 10
		case KeyPageUp:
			s.ConvScroll -= 10
			if s.ConvScroll < 0 {
				s.ConvScroll = 0
			}
		case KeyHome:
			s.ConvScroll = 0
		case KeyRune:
			switch key.Rune {
			case 'q':
				return Action{Kind: ActionQuit}
			case 'j':
				s.ConvScroll++
			case 'k':
				if s.ConvScroll > 0 {
					s.ConvScroll--
				}
			case ' ':
				s.ConvScroll += 10
			case 'g':
				s.ConvScroll = 0
			}
		}
		return Action{Kind: ActionStay}
	}

	switch key.Kind {
	case KeyEscape:
		return Action{Kind: ActionQuit}
	case KeyTab:
		s.Focus = TranscriptFocusConversation
	case KeyEnter:
		if len(view) > 0 {
			s.Focus = TranscriptFocusConversation
		}
	case KeyDown:
		next := ClampIndex(s.Selected+1, len(view))
		if next != s.Selected {
			s.Selected = next
			s.ConvScroll = 0
		}
	case KeyUp:
		prev := ClampIndex(s.Selected-1, len(view))
		if prev != s.Selected {
			s.Selected = prev
			s.ConvScroll = 0
		}
	case KeyHome:
		s.Selected = 0
		s.ConvScroll = 0
	case KeyEnd:
		if len(view) > 0 {
			s.Selected = len(view) - 1
			s.ConvScroll = 0
		}
	case KeyRune:
		switch key.Rune {
		case 'q':
			return Action{Kind: ActionQuit}
		case '/':
			s.Filter.Open()
		case 'j':
			next := ClampIndex(s.Selected+1, len(view))
			if next != s.Selected {
				s.Selected = next
				s.ConvScroll = 0
			}
		case 'k':
			prev := ClampIndex(s.Selected-1, len(view))
			if prev != s.Selected {
				s.Selected = prev
				s.ConvScroll = 0
			}
		case 'g':
			s.Selected = 0
			s.ConvScroll = 0
		case 'G':
			if len(view) > 0 {
				s.Selected = len(view) - 1
				s.ConvScroll = 0
			}
		}
	}
	return Action{Kind: ActionStay}
}

// Render formats the transcript screen into a deterministic width x height frame.
func (s *TranscriptScreen) Render(width, height int) string {
	if width <= 0 {
		width = 80
	}
	if height <= 0 {
		height = 24
	}
	view := s.filteredIndices()
	s.Selected = ClampIndex(s.Selected, len(view))

	panes := ComputeLayout(width, height)
	visListRows := (panes.List.Height - 2) / 2
	if visListRows < 1 {
		visListRows = 1
	}
	s.ListOffset = ClampOffset(s.ListOffset, s.Selected, len(view), visListRows)

	convW := width - 2
	if panes.Detail != nil {
		convW = panes.Detail.Width - 2
	}
	convText := "No entries match this filter."
	convTitle := "conversation"
	if len(view) > 0 && s.Selected < len(view) {
		idx := view[s.Selected]
		convText = s.textFor(idx)
		convTitle = s.Entries[idx].Label
	}
	convLines := WrapTextLines(convText, convW)
	visConvRows := panes.List.Height - 2
	if panes.Detail != nil {
		visConvRows = panes.Detail.Height - 2
	}
	if visConvRows < 1 {
		visConvRows = 1
	}
	maxConvScroll := len(convLines) - visConvRows
	if maxConvScroll < 0 {
		maxConvScroll = 0
	}
	if s.ConvScroll > maxConvScroll {
		s.ConvScroll = maxConvScroll
	}
	if s.ConvScroll < 0 {
		s.ConvScroll = 0
	}
	visibleConv := convLines[s.ConvScroll:]
	if len(visibleConv) > visConvRows {
		visibleConv = visibleConv[:visConvRows]
	}

	footer := "↑↓ move   enter/tab read   / filter   q quit"
	if s.Filter.Active {
		footer = "type to filter   enter apply   esc clear"
	} else if s.Focus == TranscriptFocusConversation {
		footer = "↑↓/pgup/pgdn scroll   esc/tab list   q quit"
	}

	// Narrow terminal: show only focused pane.
	if panes.Detail == nil {
		if s.Focus == TranscriptFocusConversation {
			return RenderSinglePaneFrame(
				width, height,
				Status{Title: s.Title(), Identity: s.Identity},
				convTitle, visibleConv,
				footer,
				s.Theme,
			)
		}
	}

	listLines := make([]string, 0)
	if hint := s.Filter.Hint(); hint != "" {
		listLines = append(listLines, hint)
	}
	for i := s.ListOffset; i < len(view) && len(listLines) < panes.List.Height-2; i++ {
		e := s.Entries[view[i]]
		prefix := "  "
		if i == s.Selected {
			prefix = "▸ "
		}
		listLines = append(listLines, prefix+e.Label)
		note := e.Note
		if !e.When.IsZero() {
			note = fmt.Sprintf("%s · %s", note, FormatAgo(e.When, s.Now))
		}
		listLines = append(listLines, "    "+note)
	}
	if len(view) == 0 {
		listLines = append(listLines, "  (no matching entries)")
	}

	return RenderTwoPaneFrame(
		width, height,
		Status{Title: s.Title(), Identity: s.Identity},
		"entries", listLines,
		convTitle, visibleConv,
		footer,
		s.Theme,
	)
}

var _ Screen = (*TranscriptScreen)(nil)
