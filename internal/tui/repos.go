package tui

import (
	"fmt"
	"sort"

	"github.com/CeChat/agit-go/internal/ui"
)

// RepoSource indicates whether a repository is local or discovered on the hub.
type RepoSource int

const (
	RepoSourceLocal RepoSource = iota
	RepoSourceHub
)

// BranchLineKind classifies a branch line declaration ("file" vs "session").
type BranchLineKind string

const (
	BranchLineFile    BranchLineKind = "file"
	BranchLineSession BranchLineKind = "session"
)

// RepoScan holds raw scanned metadata for one local repository checkout.
type RepoScan struct {
	Owner       string
	Name        string
	Path        string
	Branches    []string
	Lines       []BranchLineKind
	FromLine    BranchLineKind
	HasUpstream bool
}

// RepoRow represents one selectable repository in ReposScreen (`agit new`).
type RepoRow struct {
	Source   RepoSource
	Owner    string
	Name     string
	Path     string
	Sessions int
	FromRef  string
	FromLine BranchLineKind
	Branches []string
	ReadOnly bool
}

// Slug returns "owner/name".
func (r RepoRow) Slug() string {
	return fmt.Sprintf("%s/%s", r.Owner, r.Name)
}

// AssembleRepos transforms raw RepoScans into a lexicographically sorted slice of RepoRows.
func AssembleRepos(me, from string, scans []RepoScan) []RepoRow {
	if from == "" {
		from = "main"
	}
	rows := make([]RepoRow, 0, len(scans))
	for _, s := range scans {
		sessCount := 0
		for _, l := range s.Lines {
			if l == BranchLineSession {
				sessCount++
			}
		}
		readOnly := me != "" && s.Owner != me && s.HasUpstream
		rows = append(rows, RepoRow{
			Source:   RepoSourceLocal,
			Owner:    s.Owner,
			Name:     s.Name,
			Path:     s.Path,
			Sessions: sessCount,
			FromRef:  from,
			FromLine: s.FromLine,
			Branches: s.Branches,
			ReadOnly: readOnly,
		})
	}
	sort.Slice(rows, func(i, j int) bool {
		return rows[i].Slug() < rows[j].Slug()
	})
	return rows
}

// ChooseRepo validates whether `agit new` can start a session from r.
func ChooseRepo(r RepoRow) (string, error) {
	if r.Source == RepoSourceHub {
		return r.Slug(), nil
	}
	switch r.FromLine {
	case BranchLineFile:
		return r.Slug(), nil
	case BranchLineSession:
		return "", fmt.Errorf("%s@%s is a session line; use `agit fork %s@%s` to branch from it", r.Slug(), r.FromRef, r.Slug(), r.FromRef)
	default:
		if r.FromRef == "main" {
			return "", fmt.Errorf("%s@%s has no readable line declaration", r.Slug(), r.FromRef)
		}
		return r.Slug(), nil
	}
}

// ReposScreen implements the `agit new` repository picker.
type ReposScreen struct {
	Identity string
	Rows     []RepoRow
	Selected int
	Offset   int
	Filter   Filter
	Notice   string
	Theme    *ui.Theme
}

// NewReposScreen creates a ReposScreen with the given repository rows.
func NewReposScreen(rows []RepoRow, theme *ui.Theme) *ReposScreen {
	if theme == nil {
		theme = ui.PlainTheme()
	}
	return &ReposScreen{
		Rows:  rows,
		Theme: theme,
	}
}

// Title returns the screen title.
func (s *ReposScreen) Title() string { return "agit new" }

// FilteredRows returns the subset of Rows matching Filter.
func (s *ReposScreen) FilteredRows() []RepoRow {
	if s.Filter.Query == "" {
		return s.Rows
	}
	var out []RepoRow
	for _, r := range s.Rows {
		if s.Filter.Matches(r.Slug()) {
			out = append(out, r)
		}
	}
	return out
}

// Update handles a keystroke in ReposScreen.
func (s *ReposScreen) Update(key Key) Action {
	if key.Kind == KeyCtrlC {
		return Action{Kind: ActionQuit}
	}
	s.Notice = ""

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
		if len(view) > 0 && s.Selected < len(view) {
			slug, err := ChooseRepo(view[s.Selected])
			if err != nil {
				s.Notice = err.Error()
				return Action{Kind: ActionStay}
			}
			return Action{Kind: ActionSubmit, Target: slug, Payload: view[s.Selected]}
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

// Render formats the repos screen into a deterministic width x height frame.
func (s *ReposScreen) Render(width, height int) string {
	view := s.FilteredRows()
	s.Selected = ClampIndex(s.Selected, len(view))
	panes := ComputeLayout(width, height)
	visRows := panes.List.Height - 2
	if visRows < 1 {
		visRows = 1
	}
	s.Offset = ClampOffset(s.Offset, s.Selected, len(view), visRows)

	listLines := make([]string, 0)
	if s.Notice != "" {
		listLines = append(listLines, s.Notice)
	} else if hint := s.Filter.Hint(); hint != "" {
		listLines = append(listLines, hint)
	}
	for i := s.Offset; i < len(view) && len(listLines) < panes.List.Height-2; i++ {
		r := view[i]
		prefix := "  "
		if i == s.Selected {
			prefix = "▸ "
		}
		ro := ""
		if r.ReadOnly {
			ro = " [ro]"
		}
		listLines = append(listLines, fmt.Sprintf("%s%s%s (%d sessions)", prefix, r.Slug(), ro, r.Sessions))
	}
	if len(view) == 0 {
		listLines = append(listLines, "  (no repositories match)")
	}

	detailText := "No repositories match this filter."
	if len(view) > 0 && s.Selected < len(view) {
		r := view[s.Selected]
		src := "local"
		if r.Source == RepoSourceHub {
			src = "hub"
		}
		detailText = fmt.Sprintf(
			"%s\n\nSource: %s\nFrom: %s (%s)\nSessions: %d\nBranches: %d",
			r.Slug(), src, r.FromRef, r.FromLine, r.Sessions, len(r.Branches),
		)
		if r.ReadOnly {
			detailText += "\n\nRead-only checkout: pushing requires --mine."
		}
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
		"repositories", listLines,
		"repository", detailLines,
		footer,
		s.Theme,
	)
}

var _ Screen = (*ReposScreen)(nil)
