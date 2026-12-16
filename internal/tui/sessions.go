package tui

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/CeChat/agit-go/internal/ui"
)

// LiveWindow is how long a transcript file must go without growing before it is safe to resume.
const LiveWindow = 90 * time.Second

// SessionBadge classifies a session row's relationship to the current directory/repo.
type SessionBadge int

const (
	BadgeHere SessionBadge = iota
	BadgeSameRepo
	BadgeElsewhere
	BadgeUnnamed
)

// Label returns the human-readable badge string.
func (b SessionBadge) Label() string {
	switch b {
	case BadgeHere:
		return "here"
	case BadgeSameRepo:
		return "same-repo"
	case BadgeElsewhere:
		return "elsewhere"
	case BadgeUnnamed:
		return "unnamed"
	default:
		return "unknown"
	}
}

// SessionRow represents one row in the Sessions screen.
type SessionRow struct {
	Badge      SessionBadge
	Slug       string
	Branch     string
	Runtime    string
	SessionID  string
	Cwd        string
	Here       bool
	Gist       string
	Title      string
	LastActive time.Time
	Live       bool
	Ambiguous  bool
}

// Haystack returns the searchable text for filtering.
func (r SessionRow) Haystack() string {
	return strings.Join([]string{r.Slug, r.Branch, r.Runtime, r.Cwd, r.Gist, r.Title}, " ")
}

// Target returns "slug@branch" when both are present, otherwise SessionID or Runtime.
func (r SessionRow) Target() string {
	if r.Slug != "" && r.Branch != "" {
		return fmt.Sprintf("%s@%s", r.Slug, r.Branch)
	}
	if r.SessionID != "" {
		return r.SessionID
	}
	return r.Runtime
}

// AdoptedLink represents an adopted session link in the local store.
type AdoptedLink struct {
	Slug      string
	Branch    string
	Runtime   string
	SessionID string
	Cwd       string
	Touched   time.Time
}

// SeenSession represents a runtime-index session observed on disk.
type SeenSession struct {
	ID          string
	Runtime     string
	Cwd         string
	Mtime       time.Time
	Gist        string
	Title       string
	WorthNaming bool
}

// SameRepoBranch represents a branch in the same code repository.
type SameRepoBranch struct {
	Runtime    string
	Cwd        string
	Slug       string
	Branch     string
	LastActive time.Time
	LastSeen   time.Time
}

// SessionsInput bundles all pre-collected inputs for AssembleSessions.
type SessionsInput struct {
	Cwd         string
	AllProjects bool
	Me          string
	Now         time.Time
	Adopted     []AdoptedLink
	Seen        []SeenSession
	SameRepo    []SameRepoBranch
	IgnoredIDs  map[string]bool
}

// AssembleSessions builds and ranks SessionRows purely from pre-collected inputs.
func AssembleSessions(in SessionsInput) []SessionRow {
	now := in.Now
	if now.IsZero() {
		now = time.Now()
	}
	seenByKey := make(map[string]SeenSession, len(in.Seen))
	adoptedKeys := make(map[string]bool, len(in.Adopted))
	for _, s := range in.Seen {
		seenByKey[s.Runtime+"\x00"+s.ID] = s
	}

	var rows []SessionRow
	for _, a := range in.Adopted {
		adoptedKeys[a.Runtime+"\x00"+a.SessionID] = true
		here := in.Cwd != "" && a.Cwd == in.Cwd
		if !in.AllProjects && !here {
			continue
		}
		badge := BadgeElsewhere
		if here {
			badge = BadgeHere
		}
		lastActive := a.Touched
		var gist, title string
		var live bool
		if s, ok := seenByKey[a.Runtime+"\x00"+a.SessionID]; ok {
			if s.Mtime.After(lastActive) {
				lastActive = s.Mtime
			}
			gist = s.Gist
			title = s.Title
			live = !s.Mtime.IsZero() && now.Sub(s.Mtime) <= LiveWindow
		}
		rows = append(rows, SessionRow{
			Badge:      badge,
			Slug:       a.Slug,
			Branch:     a.Branch,
			Runtime:    a.Runtime,
			SessionID:  a.SessionID,
			Cwd:        a.Cwd,
			Here:       here,
			Gist:       gist,
			Title:      title,
			LastActive: lastActive,
			Live:       live,
		})
	}

	for _, sr := range in.SameRepo {
		live := !sr.LastSeen.IsZero() && now.Sub(sr.LastSeen) <= LiveWindow
		rows = append(rows, SessionRow{
			Badge:      BadgeSameRepo,
			Slug:       sr.Slug,
			Branch:     sr.Branch,
			Runtime:    sr.Runtime,
			Cwd:        sr.Cwd,
			Here:       in.Cwd != "" && sr.Cwd == in.Cwd,
			LastActive: sr.LastActive,
			Live:       live,
		})
	}

	for _, s := range in.Seen {
		key := s.Runtime + "\x00" + s.ID
		if adoptedKeys[key] || !s.WorthNaming {
			continue
		}
		if in.IgnoredIDs != nil && in.IgnoredIDs[key] {
			continue
		}
		here := in.Cwd != "" && s.Cwd == in.Cwd
		if !in.AllProjects && !here {
			continue
		}
		live := !s.Mtime.IsZero() && now.Sub(s.Mtime) <= LiveWindow
		rows = append(rows, SessionRow{
			Badge:      BadgeUnnamed,
			Runtime:    s.Runtime,
			SessionID:  s.ID,
			Cwd:        s.Cwd,
			Here:       here,
			Gist:       s.Gist,
			Title:      s.Title,
			LastActive: s.Mtime,
			Live:       live,
		})
	}

	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if a.Badge != b.Badge {
			return a.Badge < b.Badge
		}
		if !a.LastActive.Equal(b.LastActive) {
			return a.LastActive.After(b.LastActive)
		}
		return a.Target() < b.Target()
	})
	return rows
}

// SessionsScreen implements the primary `agit` / `agit resume` session browser.
type SessionsScreen struct {
	Identity    string
	RCOnline    *bool
	AllProjects bool
	Rows        []SessionRow
	Selected    int
	Offset      int
	Filter      Filter
	Notice      string
	Now         time.Time
	Theme       *ui.Theme
}

// NewSessionsScreen creates a SessionsScreen with the given assembled rows.
func NewSessionsScreen(rows []SessionRow, theme *ui.Theme) *SessionsScreen {
	if theme == nil {
		theme = ui.PlainTheme()
	}
	return &SessionsScreen{
		Rows:  rows,
		Theme: theme,
	}
}

// Title returns the screen title.
func (s *SessionsScreen) Title() string { return "agit" }

// UnnamedCount returns how many rows carry BadgeUnnamed.
func (s *SessionsScreen) UnnamedCount() int {
	n := 0
	for _, r := range s.Rows {
		if r.Badge == BadgeUnnamed {
			n++
		}
	}
	return n
}

// FilteredRows returns rows matching Filter and AllProjects scope.
func (s *SessionsScreen) FilteredRows() []SessionRow {
	var out []SessionRow
	for _, r := range s.Rows {
		if !s.AllProjects && !r.Here && r.Badge == BadgeElsewhere {
			continue
		}
		if s.Filter.Matches(r.Haystack()) {
			out = append(out, r)
		}
	}
	return out
}

// Update handles keyboard navigation, filtering, scope toggling, and session selection.
func (s *SessionsScreen) Update(key Key) Action {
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
			r := view[s.Selected]
			if r.Live {
				s.Notice = "this session still looks active in another terminal."
				return Action{Kind: ActionStay}
			}
			return Action{Kind: ActionSubmit, Target: r.Target(), Payload: r}
		}
	case KeyRune:
		switch key.Rune {
		case 'q':
			return Action{Kind: ActionQuit}
		case '/':
			s.Filter.Open()
		case 'a':
			s.AllProjects = !s.AllProjects
			s.Selected = 0
			s.Offset = 0
		case 'n':
			return Action{Kind: ActionSwitch, Target: "naming"}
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

// Render formats the sessions screen into a deterministic width x height frame.
func (s *SessionsScreen) Render(width, height int) string {
	view := s.FilteredRows()
	s.Selected = ClampIndex(s.Selected, len(view))
	panes := ComputeLayout(width, height)
	visRows := (panes.List.Height - 2) / 2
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
		liveTag := ""
		if r.Live {
			liveTag = " [live]"
		}
		listLines = append(listLines, fmt.Sprintf("%s[%s] %s%s", prefix, r.Badge.Label(), r.Target(), liveTag))
		sub := fmt.Sprintf("    %s · %s", r.Runtime, FormatAgo(r.LastActive, s.Now))
		if r.Gist != "" {
			sub += " · " + r.Gist
		}
		listLines = append(listLines, sub)
	}
	if len(view) == 0 {
		listLines = append(listLines, "  (no sessions match)")
	}

	detailText := "No sessions match this filter."
	if len(view) > 0 && s.Selected < len(view) {
		r := view[s.Selected]
		detailText = fmt.Sprintf(
			"%s\n\nBadge: %s\nRuntime: %s\nLast active: %s\nDirectory: %s",
			r.Target(), r.Badge.Label(), r.Runtime, FormatAgo(r.LastActive, s.Now), r.Cwd,
		)
		if r.Title != "" {
			detailText += "\nTitle: " + r.Title
		}
		if r.Gist != "" {
			detailText += "\n\n" + r.Gist
		}
		if r.Live {
			detailText += "\n\nLive session: exit the active runtime before resuming."
		}
	}
	detailW := 40
	if panes.Detail != nil {
		detailW = panes.Detail.Width - 2
	}
	detailLines := WrapTextLines(detailText, detailW)

	footer := "↑↓ move   enter resume   n name   a all   / filter   q quit"
	if s.Filter.Active {
		footer = "type to filter   enter apply   esc clear"
	}
	return RenderTwoPaneFrame(
		width, height,
		Status{
			Title:    s.Title(),
			Identity: s.Identity,
			RCOnline: s.RCOnline,
			Counters: Counters{Unnamed: s.UnnamedCount()},
		},
		"sessions", listLines,
		"session", detailLines,
		footer,
		s.Theme,
	)
}

var _ Screen = (*SessionsScreen)(nil)
