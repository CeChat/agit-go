package tui

import (
	"fmt"
	"sort"
	"time"

	"github.com/CeChat/agit-go/internal/ui"
)

// HistoryRow represents a settled session branch available for read-only history or sharing.
type HistoryRow struct {
	Slug     string
	Branch   string
	Path     string
	Runtime  string
	Modified time.Time
}

// Target returns the canonical "owner/repo@branch" target string.
func (r HistoryRow) Target() string {
	return fmt.Sprintf("%s@%s", r.Slug, r.Branch)
}

// RankHistoryRows sorts rows in-place, prioritizing preferredSlug, then newest Modified,
// then lexicographically by Slug and Branch.
func RankHistoryRows(rows []HistoryRow, preferredSlug string) {
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		aPref := preferredSlug != "" && a.Slug == preferredSlug
		bPref := preferredSlug != "" && b.Slug == preferredSlug
		if aPref != bPref {
			return aPref
		}
		if !a.Modified.Equal(b.Modified) {
			return a.Modified.After(b.Modified)
		}
		if a.Slug != b.Slug {
			return a.Slug < b.Slug
		}
		return a.Branch < b.Branch
	})
}

// HistoryScreen selects a settled session for read-only history or sharing workflows.
type HistoryScreen struct {
	ScreenTitle string
	Identity    string
	Rows        []HistoryRow
	Selected    int
	Offset      int
	Filter      Filter
	Now         time.Time
	Theme       *ui.Theme
}

// NewHistoryScreen creates a HistoryScreen with optional title (defaults to "agit history").
func NewHistoryScreen(title string, rows []HistoryRow, theme *ui.Theme) *HistoryScreen {
	if title == "" {
		title = "agit history"
	}
	if theme == nil {
		theme = ui.PlainTheme()
	}
	return &HistoryScreen{
		ScreenTitle: title,
		Rows:        rows,
		Theme:       theme,
	}
}

// Title returns the screen title.
func (s *HistoryScreen) Title() string { return s.ScreenTitle }

// FilteredRows returns the subset of Rows matching the active filter.
func (s *HistoryScreen) FilteredRows() []HistoryRow {
	if s.Filter.Query == "" {
		return s.Rows
	}
	var out []HistoryRow
	for _, r := range s.Rows {
		if s.Filter.Matches(r.Target() + " " + r.Runtime) {
			out = append(out, r)
		}
	}
	return out
}

// Update handles a single key event.
func (s *HistoryScreen) Update(key Key) Action {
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
		s.Offset = 0
		return Action{Kind: ActionStay}
	}

	view := s.FilteredRows()
	switch key.Kind {
	case KeyEscape:
		return Action{Kind: ActionQuit}
	case KeyDown:
		s.Selected = ClampIndex(s.Selected+1, len(view))
	case KeyUp:
		s.Selected = ClampIndex(s.Selected-1, len(view))
	case KeyHome:
		s.Selected = 0
	case KeyEnd:
		if len(view) > 0 {
			s.Selected = len(view) - 1
		}
	case KeyEnter:
		if len(view) > 0 && s.Selected >= 0 && s.Selected < len(view) {
			return Action{Kind: ActionSubmit, Target: view[s.Selected].Target(), Payload: view[s.Selected]}
		}
	case KeyRune:
		switch key.Rune {
		case 'q':
			return Action{Kind: ActionQuit}
		case '/':
			s.Filter.Open()
		case 'j':
			s.Selected = ClampIndex(s.Selected+1, len(view))
		case 'k':
			s.Selected = ClampIndex(s.Selected-1, len(view))
		case 'g':
			s.Selected = 0
		case 'G':
			if len(view) > 0 {
				s.Selected = len(view) - 1
			}
		}
	}
	return Action{Kind: ActionStay}
}

// Render formats the history screen into a deterministic width x height frame.
func (s *HistoryScreen) Render(width, height int) string {
	view := s.FilteredRows()
	s.Selected = ClampIndex(s.Selected, len(view))
	panes := ComputeLayout(width, height)
	visRows := (panes.List.Height - 2) / 2
	if visRows < 1 {
		visRows = 1
	}
	s.Offset = ClampOffset(s.Offset, s.Selected, len(view), visRows)

	listLines := make([]string, 0)
	if hint := s.Filter.Hint(); hint != "" {
		listLines = append(listLines, hint)
	}
	for i := s.Offset; i < len(view) && len(listLines) < panes.List.Height-2; i++ {
		r := view[i]
		prefix := "  "
		if i == s.Selected {
			prefix = "▸ "
		}
		listLines = append(listLines, prefix+r.Target())
		listLines = append(listLines, fmt.Sprintf("    %s · %s", r.Runtime, FormatAgo(r.Modified, s.Now)))
	}
	if len(view) == 0 {
		listLines = append(listLines, "  (no matching sessions)")
	}

	detailText := "No sessions match this filter."
	if len(view) > 0 && s.Selected < len(view) {
		r := view[s.Selected]
		detailText = fmt.Sprintf(
			"%s\n\nRuntime: %s\nLast saved: %s\n\nReads the saved conversation on this branch.\n\nSelection applies to this command only.",
			r.Target(), r.Runtime, FormatAgo(r.Modified, s.Now),
		)
	}
	detailW := 40
	if panes.Detail != nil {
		detailW = panes.Detail.Width - 2
	}
	detailLines := WrapTextLines(detailText, detailW)

	footer := "↑↓ move   enter choose   / filter   q cancel"
	if s.Filter.Active {
		footer = "type to filter   enter apply   esc clear"
	}
	return RenderTwoPaneFrame(
		width, height,
		Status{Title: s.Title(), Identity: s.Identity},
		"choose a session", listLines,
		"session", detailLines,
		footer,
		s.Theme,
	)
}

var _ Screen = (*HistoryScreen)(nil)
