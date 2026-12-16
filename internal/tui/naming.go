package tui

import (
	"fmt"
	"strings"
	"time"

	"github.com/CeChat/agit-go/internal/ui"
)

// NamingIdentity uniquely identifies an unmanaged runtime session.
type NamingIdentity struct {
	Runtime   string
	SessionID string
}

// ImportChoice represents a confirmed adoption target from NamingScreen.
type ImportChoice struct {
	Identity NamingIdentity
	Slug     string
	Branch   string
}

// NamingScreen implements the naming inbox for unclaimed runtime sessions.
type NamingScreen struct {
	Identity    string
	Rows        []SessionRow
	Repos       []RepoRow
	RepoIndex   int
	Selected    int
	BranchInput string
	Editing     bool
	Deferred    map[NamingIdentity]bool
	Ignored     map[NamingIdentity]bool
	Notice      string
	Now         time.Time
	Theme       *ui.Theme
}

// NewNamingScreen creates a NamingScreen from session rows and available repos.
func NewNamingScreen(rows []SessionRow, repos []RepoRow, preferredSlug string, theme *ui.Theme) *NamingScreen {
	if theme == nil {
		theme = ui.PlainTheme()
	}
	repoIdx := 0
	if preferredSlug != "" {
		for i, r := range repos {
			if r.Slug() == preferredSlug {
				repoIdx = i
				break
			}
		}
	}
	return &NamingScreen{
		Rows:      rows,
		Repos:     repos,
		RepoIndex: repoIdx,
		Deferred:  make(map[NamingIdentity]bool),
		Ignored:   make(map[NamingIdentity]bool),
		Theme:     theme,
	}
}

// Title returns the screen title.
func (s *NamingScreen) Title() string { return "agit · naming inbox" }

// Candidates returns the remaining unnamed, non-deferred, non-ignored session rows.
func (s *NamingScreen) Candidates() []SessionRow {
	var out []SessionRow
	for _, r := range s.Rows {
		if r.Badge != BadgeUnnamed || r.SessionID == "" {
			continue
		}
		id := NamingIdentity{Runtime: r.Runtime, SessionID: r.SessionID}
		if s.Deferred[id] || s.Ignored[id] {
			continue
		}
		out = append(out, r)
	}
	return out
}

// HasPending reports whether any naming candidate remains.
func (s *NamingScreen) HasPending() bool {
	return len(s.Candidates()) > 0
}

// ValidateChoice checks whether candidate can be adopted into repo at branch.
func ValidateNamingChoice(candidate SessionRow, repo *RepoRow, branch string) (ImportChoice, error) {
	if candidate.Ambiguous {
		return ImportChoice{}, fmt.Errorf("this runtime id has multiple indexed sources; inspect the runtime sources before importing it")
	}
	if candidate.Live {
		return ImportChoice{}, fmt.Errorf("this session still looks active. exit it in its own terminal before adopting it")
	}
	if repo == nil {
		return ImportChoice{}, fmt.Errorf("there is no local agit repo to adopt into. quit and run `agit init <name>` first")
	}
	b := strings.TrimSpace(branch)
	if b == "" {
		return ImportChoice{}, fmt.Errorf("type a branch name first")
	}
	if strings.ContainsAny(b, " \t\r\n") || strings.Contains(b, "..") || strings.HasPrefix(b, "-") {
		return ImportChoice{}, fmt.Errorf("invalid branch name %q", b)
	}
	for _, existing := range repo.Branches {
		if existing == b {
			return ImportChoice{}, fmt.Errorf("branch %q already exists in %s", b, repo.Slug())
		}
	}
	return ImportChoice{
		Identity: NamingIdentity{Runtime: candidate.Runtime, SessionID: candidate.SessionID},
		Slug:     repo.Slug(),
		Branch:   b,
	}, nil
}

// Update handles keyboard events for the naming inbox.
func (s *NamingScreen) Update(key Key) Action {
	if key.Kind == KeyCtrlC {
		return Action{Kind: ActionQuit}
	}
	s.Notice = ""

	cands := s.Candidates()
	if s.Editing {
		switch key.Kind {
		case KeyEscape:
			s.Editing = false
		case KeyBackspace:
			if s.BranchInput != "" {
				r := []rune(s.BranchInput)
				s.BranchInput = string(r[:len(r)-1])
			}
		case KeyEnter:
			if len(cands) == 0 {
				s.Editing = false
				return Action{Kind: ActionBack}
			}
			s.Selected = ClampIndex(s.Selected, len(cands))
			var repo *RepoRow
			if len(s.Repos) > 0 && s.RepoIndex < len(s.Repos) {
				repo = &s.Repos[s.RepoIndex]
			}
			choice, err := ValidateNamingChoice(cands[s.Selected], repo, s.BranchInput)
			if err != nil {
				s.Notice = err.Error()
				return Action{Kind: ActionStay}
			}
			s.Editing = false
			return Action{Kind: ActionSubmit, Target: fmt.Sprintf("%s@%s", choice.Slug, choice.Branch), Payload: choice}
		case KeyRune:
			s.BranchInput += string(key.Rune)
		}
		return Action{Kind: ActionStay}
	}

	switch key.Kind {
	case KeyEscape:
		return Action{Kind: ActionBack}
	case KeyDown:
		s.Selected = ClampIndex(s.Selected+1, len(cands))
	case KeyUp:
		s.Selected = ClampIndex(s.Selected-1, len(cands))
	case KeyTab:
		if len(s.Repos) > 0 {
			s.RepoIndex = (s.RepoIndex + 1) % len(s.Repos)
		}
	case KeyBackTab:
		if len(s.Repos) > 0 {
			s.RepoIndex = (s.RepoIndex + len(s.Repos) - 1) % len(s.Repos)
		}
	case KeyEnter:
		if len(cands) == 0 {
			return Action{Kind: ActionBack}
		}
		s.Editing = true
	case KeyRune:
		switch key.Rune {
		case 'q':
			return Action{Kind: ActionQuit}
		case 'j':
			s.Selected = ClampIndex(s.Selected+1, len(cands))
		case 'k':
			s.Selected = ClampIndex(s.Selected-1, len(cands))
		case 's': // skip for this visit
			if len(cands) > 0 && s.Selected < len(cands) {
				c := cands[s.Selected]
				s.Deferred[NamingIdentity{Runtime: c.Runtime, SessionID: c.SessionID}] = true
				s.Selected = ClampIndex(s.Selected, len(s.Candidates()))
				if !s.HasPending() {
					return Action{Kind: ActionBack}
				}
			}
		case 'i': // ignore persistently
			if len(cands) > 0 && s.Selected < len(cands) {
				c := cands[s.Selected]
				s.Ignored[NamingIdentity{Runtime: c.Runtime, SessionID: c.SessionID}] = true
				s.Selected = ClampIndex(s.Selected, len(s.Candidates()))
				if !s.HasPending() {
					return Action{Kind: ActionBack}
				}
			}
		}
	}
	return Action{Kind: ActionStay}
}

// Render formats the naming inbox into a deterministic width x height frame.
func (s *NamingScreen) Render(width, height int) string {
	cands := s.Candidates()
	s.Selected = ClampIndex(s.Selected, len(cands))
	panes := ComputeLayout(width, height)

	listLines := make([]string, 0)
	if s.Notice != "" {
		listLines = append(listLines, s.Notice)
	}
	for i, c := range cands {
		prefix := "  "
		if i == s.Selected {
			prefix = "▸ "
		}
		listLines = append(listLines, fmt.Sprintf("%s%s · %s", prefix, c.Runtime, c.SessionID))
		if c.Gist != "" {
			listLines = append(listLines, "    "+c.Gist)
		}
	}
	if len(cands) == 0 {
		listLines = append(listLines, "  (all unnamed sessions handled)")
	}

	repoLabel := "(no local repo)"
	if len(s.Repos) > 0 && s.RepoIndex < len(s.Repos) {
		repoLabel = s.Repos[s.RepoIndex].Slug()
	}
	detailText := "No remaining unnamed sessions."
	if len(cands) > 0 && s.Selected < len(cands) {
		c := cands[s.Selected]
		branchVal := s.BranchInput
		if s.Editing {
			branchVal += "_"
		} else if branchVal == "" {
			branchVal = "(press enter to type branch)"
		}
		detailText = fmt.Sprintf(
			"Runtime: %s\nSession: %s\nLast active: %s\nDirectory: %s\n\nDestination: %s\nBranch: %s",
			c.Runtime, c.SessionID, FormatAgo(c.LastActive, s.Now), c.Cwd, repoLabel, branchVal,
		)
		if c.Gist != "" {
			detailText += "\n\n" + c.Gist
		}
	}
	detailW := 40
	if panes.Detail != nil {
		detailW = panes.Detail.Width - 2
	}
	detailLines := WrapTextLines(detailText, detailW)

	footer := "↑↓ move   enter name   tab repo   s skip   i ignore   esc back   q quit"
	if s.Editing {
		footer = "type branch name   enter adopt   esc cancel"
	}
	return RenderTwoPaneFrame(
		width, height,
		Status{Title: s.Title(), Identity: s.Identity, Counters: Counters{Unnamed: len(cands)}},
		"unnamed sessions", listLines,
		"adopt", detailLines,
		footer,
		s.Theme,
	)
}

var _ Screen = (*NamingScreen)(nil)
