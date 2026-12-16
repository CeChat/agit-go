package tui

import (
	"fmt"
	"strings"
	"time"

	"github.com/CeChat/agit-go/internal/ui"
)

// AdoptFocus identifies the focused column/stage in AdoptScreen.
type AdoptFocus int

const (
	AdoptFocusRepos AdoptFocus = iota
	AdoptFocusSessions
	AdoptFocusDestination
)

// AdoptLayoutMode describes the responsive layout of AdoptScreen.
type AdoptLayoutMode int

const (
	AdoptThreeColumn AdoptLayoutMode = iota
	AdoptTwoColumn
	AdoptSingleStage
)

// AdoptCandidate represents an unmanaged runtime session eligible for adoption.
type AdoptCandidate struct {
	Runtime    string
	SessionID  string
	Path       string
	Cwd        string
	Here       bool
	Ambiguous  bool
	Gist       string
	Title      string
	LastActive time.Time
	Live       bool
}

// Haystack returns the searchable text for filtering.
func (c AdoptCandidate) Haystack() string {
	return strings.Join([]string{c.Runtime, c.SessionID, c.Title, c.Gist, c.Cwd}, " ")
}

// AdoptPicked holds the confirmed adoption arguments returned by AdoptScreen.
type AdoptPicked struct {
	Runtime   string
	SessionID string
	Cwd       string
	RepoSlug  string
	Branch    string
	LinkOnly  bool
}

// ComputeAdoptLayoutMode determines the layout mode for the given terminal width.
func ComputeAdoptLayoutMode(width int) AdoptLayoutMode {
	switch {
	case width >= MinThreePaneWidth:
		return AdoptThreeColumn
	case width >= MinTwoPaneWidth:
		return AdoptTwoColumn
	default:
		return AdoptSingleStage
	}
}

// AdoptScreen implements the standalone `agit import` multi-pane adoption workflow.
type AdoptScreen struct {
	Identity     string
	Repos        []RepoRow
	Candidates   []AdoptCandidate
	RepoSelected int
	SessSelected int
	Focus        AdoptFocus
	LinkOnly     bool
	Branch       string
	Editing      bool
	Filter       Filter
	Notice       string
	Now          time.Time
	Theme        *ui.Theme
}

// NewAdoptScreen creates an AdoptScreen with available repos and unmanaged candidates.
func NewAdoptScreen(repos []RepoRow, candidates []AdoptCandidate, theme *ui.Theme) *AdoptScreen {
	if theme == nil {
		theme = ui.PlainTheme()
	}
	return &AdoptScreen{
		Repos:      repos,
		Candidates: candidates,
		Focus:      AdoptFocusSessions,
		Theme:      theme,
	}
}

// Title returns the screen title.
func (s *AdoptScreen) Title() string { return "agit import" }

// FilteredCandidates returns candidates matching Filter.
func (s *AdoptScreen) FilteredCandidates() []AdoptCandidate {
	if s.Filter.Query == "" {
		return s.Candidates
	}
	var out []AdoptCandidate
	for _, c := range s.Candidates {
		if s.Filter.Matches(c.Haystack()) {
			out = append(out, c)
		}
	}
	return out
}

func (s *AdoptScreen) submit() Action {
	cands := s.FilteredCandidates()
	if len(cands) == 0 || s.SessSelected < 0 || s.SessSelected >= len(cands) {
		s.Notice = "select a session first."
		return Action{Kind: ActionStay}
	}
	cand := cands[s.SessSelected]
	if cand.Ambiguous {
		s.Notice = "ambiguous session id; inspect runtime sources first."
		return Action{Kind: ActionStay}
	}
	if cand.Live {
		s.Notice = "session still looks active; exit it before importing."
		return Action{Kind: ActionStay}
	}
	if s.LinkOnly {
		return Action{
			Kind: ActionSubmit,
			Payload: AdoptPicked{
				Runtime:   cand.Runtime,
				SessionID: cand.SessionID,
				Cwd:       cand.Cwd,
				LinkOnly:  true,
			},
		}
	}
	if len(s.Repos) == 0 || s.RepoSelected < 0 || s.RepoSelected >= len(s.Repos) {
		s.Notice = "select a destination repository."
		return Action{Kind: ActionStay}
	}
	b := strings.TrimSpace(s.Branch)
	if b == "" {
		s.Notice = "type a destination branch name first."
		return Action{Kind: ActionStay}
	}
	repo := s.Repos[s.RepoSelected]
	return Action{
		Kind:   ActionSubmit,
		Target: fmt.Sprintf("%s@%s", repo.Slug(), b),
		Payload: AdoptPicked{
			Runtime:   cand.Runtime,
			SessionID: cand.SessionID,
			Cwd:       cand.Cwd,
			RepoSlug:  repo.Slug(),
			Branch:    b,
			LinkOnly:  false,
		},
	}
}

// Update handles keyboard navigation, stage switching, filtering, and branch input.
func (s *AdoptScreen) Update(key Key) Action {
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
		s.SessSelected = 0
		return Action{Kind: ActionStay}
	}

	if s.Editing {
		switch key.Kind {
		case KeyEscape:
			s.Editing = false
		case KeyBackspace:
			if s.Branch != "" {
				r := []rune(s.Branch)
				s.Branch = string(r[:len(r)-1])
			}
		case KeyEnter:
			s.Editing = false
			return s.submit()
		case KeyRune:
			s.Branch += string(key.Rune)
		}
		return Action{Kind: ActionStay}
	}

	cands := s.FilteredCandidates()
	switch key.Kind {
	case KeyEscape:
		return Action{Kind: ActionQuit}
	case KeyTab:
		s.Focus = (s.Focus + 1) % 3
	case KeyBackTab:
		s.Focus = (s.Focus + 2) % 3
	case KeyDown:
		s.move(1, len(cands))
	case KeyUp:
		s.move(-1, len(cands))
	case KeyEnter:
		switch s.Focus {
		case AdoptFocusRepos:
			s.Focus = AdoptFocusSessions
		case AdoptFocusSessions:
			if s.LinkOnly {
				return s.submit()
			}
			s.Focus = AdoptFocusDestination
			s.Editing = true
		case AdoptFocusDestination:
			if s.LinkOnly {
				return s.submit()
			}
			s.Editing = true
		}
	case KeyRune:
		switch key.Rune {
		case 'q':
			return Action{Kind: ActionQuit}
		case '/':
			s.Filter.Open()
		case 'l':
			s.LinkOnly = !s.LinkOnly
		case 'j':
			s.move(1, len(cands))
		case 'k':
			s.move(-1, len(cands))
		}
	}
	return Action{Kind: ActionStay}
}

func (s *AdoptScreen) move(delta, candLen int) {
	switch s.Focus {
	case AdoptFocusRepos:
		s.RepoSelected = ClampIndex(s.RepoSelected+delta, len(s.Repos))
	case AdoptFocusSessions:
		s.SessSelected = ClampIndex(s.SessSelected+delta, candLen)
	}
}

// Render formats the adopt screen according to the responsive layout mode.
func (s *AdoptScreen) Render(width, height int) string {
	if width <= 0 {
		width = 120
	}
	if height <= 0 {
		height = 24
	}
	cands := s.FilteredCandidates()
	s.RepoSelected = ClampIndex(s.RepoSelected, len(s.Repos))
	s.SessSelected = ClampIndex(s.SessSelected, len(cands))

	mode := ComputeAdoptLayoutMode(width)
	repoLines := make([]string, 0, len(s.Repos))
	for i, r := range s.Repos {
		prefix := "  "
		if i == s.RepoSelected {
			prefix = "▸ "
		}
		repoLines = append(repoLines, prefix+r.Slug())
	}
	if len(repoLines) == 0 {
		repoLines = append(repoLines, "  (no local repos)")
	}

	sessLines := make([]string, 0, len(cands)+1)
	if hint := s.Filter.Hint(); hint != "" {
		sessLines = append(sessLines, hint)
	}
	for i, c := range cands {
		prefix := "  "
		if i == s.SessSelected {
			prefix = "▸ "
		}
		sessLines = append(sessLines, fmt.Sprintf("%s%s · %s", prefix, c.Runtime, c.SessionID))
		if c.Gist != "" {
			sessLines = append(sessLines, "    "+c.Gist)
		}
	}
	if len(cands) == 0 {
		sessLines = append(sessLines, "  (no matching candidates)")
	}

	repoSlug := "(none)"
	if len(s.Repos) > 0 && s.RepoSelected < len(s.Repos) {
		repoSlug = s.Repos[s.RepoSelected].Slug()
	}
	sessLabel := "(none)"
	if len(cands) > 0 && s.SessSelected < len(cands) {
		c := cands[s.SessSelected]
		sessLabel = fmt.Sprintf("%s · %s (%s)", c.Runtime, c.SessionID, FormatAgo(c.LastActive, s.Now))
	}
	branchVal := s.Branch
	if s.Editing {
		branchVal += "_"
	} else if branchVal == "" {
		branchVal = "(type branch)"
	}
	destText := fmt.Sprintf("Session: %s\nRepo: %s\nLink-only: %v\nBranch: %s", sessLabel, repoSlug, s.LinkOnly, branchVal)
	if s.Notice != "" {
		destText = s.Notice + "\n\n" + destText
	}

	footer := "tab focus   ↑↓ move   enter next/import   l link-only   / filter   q quit"
	if s.Editing {
		footer = "type branch name   enter import   esc cancel"
	}
	status := Status{Title: s.Title(), Identity: s.Identity}
	bodyH := height - 2
	if bodyH < 3 {
		bodyH = 3
	}

	switch mode {
	case AdoptThreeColumn:
		w1 := (width * 28) / 100
		w2 := (width * 44) / 100
		w3 := width - w1 - w2
		b1 := RenderBoxLines("1. repo", repoLines, w1, bodyH, s.Theme)
		b2 := RenderBoxLines("2. session", sessLines, w2, bodyH, s.Theme)
		b3 := RenderBoxLines("3. destination", WrapTextLines(destText, w3-2), w3, bodyH, s.Theme)
		var out strings.Builder
		out.WriteString(RenderStatusLine(status, width, s.Theme))
		out.WriteByte('\n')
		for i := 0; i < bodyH; i++ {
			out.WriteString(b1[i])
			out.WriteString(b2[i])
			out.WriteString(b3[i])
			out.WriteByte('\n')
		}
		out.WriteString(RenderFooterLine(footer, width, s.Theme))
		return out.String()
	case AdoptTwoColumn:
		return RenderTwoPaneFrame(
			width, height,
			status,
			"2. session", sessLines,
			"3. destination", WrapTextLines(destText, width-(width*38)/100-2),
			footer,
			s.Theme,
		)
	default:
		switch s.Focus {
		case AdoptFocusRepos:
			return RenderSinglePaneFrame(width, height, status, "1. repo", repoLines, footer, s.Theme)
		case AdoptFocusDestination:
			return RenderSinglePaneFrame(width, height, status, "3. destination", WrapTextLines(destText, width-2), footer, s.Theme)
		default:
			return RenderSinglePaneFrame(width, height, status, "2. session", sessLines, footer, s.Theme)
		}
	}
}

var _ Screen = (*AdoptScreen)(nil)
