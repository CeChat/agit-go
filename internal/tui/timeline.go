package tui

import (
	"fmt"
	"strings"
	"time"

	"github.com/CeChat/agit-go/internal/ui"
)

// TimelineView selects between turn-by-turn history and branch-level overview.
type TimelineView int

const (
	TimelineViewTurns TimelineView = iota
	TimelineViewBranches
)

// TimelineTurn represents one commit/turn row in the timeline Turns view.
type TimelineTurn struct {
	Ordinal  *int
	ShortSHA string
	Kind     string // e.g. "turn", "birth", "fork", "merge", "file"
	Activity string // e.g. "+12 -3" or "2 tools"
	Subject  string
	At       time.Time
	Tags     []string
}

// Label returns the fixed-width 4-column turn ordinal (e.g. "#12 " or "    ").
func (t TimelineTurn) Label() string {
	if t.Ordinal == nil {
		return "    "
	}
	return fmt.Sprintf("#%-3d", *t.Ordinal)
}

// TimelineBranch represents one branch row in the timeline Branches view.
type TimelineBranch struct {
	Name        string
	Head        string
	Turns       int
	AheadBehind string
	Gist        string
	At          time.Time
	IsFileLine  bool
}

const (
	timelineMinUsableWidth  = 44
	timelineBorderAndMarker = 4
	timelineBranchNameCols  = 24
	timelineMinBranchCols   = 6
)

// FormatTurnLine formats a single turn row within width terminal columns,
// yielding tags, then time, then truncating subject while keeping ordinal/sha/kind/activity.
func FormatTurnLine(t TimelineTurn, width int, now time.Time) string {
	head := fmt.Sprintf("%s %s %-6s ", t.Label(), t.ShortSHA, t.Kind)
	if t.Activity != "" {
		head += t.Activity + " "
	}
	ago := ""
	if !t.At.IsZero() {
		ago = "  " + FormatAgo(t.At, now)
	}
	tags := ""
	if len(t.Tags) > 0 {
		tags = "  ⌂ " + strings.Join(t.Tags, ",")
	}

	budget := width - ui.DisplayWidth(head) - timelineBorderAndMarker
	if budget < 0 {
		budget = 0
	}
	if ui.DisplayWidth(ago)+ui.DisplayWidth(tags) > budget {
		tags = ""
	}
	if ui.DisplayWidth(ago) > budget {
		ago = ""
	}
	room := budget - ui.DisplayWidth(ago) - ui.DisplayWidth(tags)
	subject := ""
	if room >= 4 {
		subject = ui.TruncateWidth(t.Subject, room)
	}
	line := head + subject + ago + tags
	maxW := width - timelineBorderAndMarker
	if maxW > 0 && ui.DisplayWidth(line) > maxW {
		line = ui.TruncateWidth(line, maxW)
	}
	return line
}

// FormatBranchLine formats a single branch row within width terminal columns,
// yielding gist -> time -> [file line] -> branch name width, while preserving turns and ahead/behind.
func FormatBranchLine(b TimelineBranch, width int, now time.Time) string {
	turns := fmt.Sprintf(" %4d turns", b.Turns)
	ab := ""
	if b.AheadBehind != "" {
		ab = "  ↑↓ " + b.AheadBehind
	}
	budget := width - timelineBorderAndMarker
	if budget < 0 {
		budget = 0
	}
	must := ui.DisplayWidth(turns) + ui.DisplayWidth(ab)
	nameCols := budget - must
	if nameCols > timelineBranchNameCols {
		nameCols = timelineBranchNameCols
	}
	if nameCols < timelineMinBranchCols {
		nameCols = timelineMinBranchCols
	}
	name := PadCols(ui.TruncateWidth(b.Name, nameCols), nameCols)
	left := budget - must - ui.DisplayWidth(name)
	if left < 0 {
		left = 0
	}

	fileTag := ""
	if b.IsFileLine {
		candidate := " [file line]"
		if cw := ui.DisplayWidth(candidate); cw <= left {
			fileTag = candidate
			left -= cw
		}
	}
	ago := ""
	if !b.At.IsZero() {
		candidate := "  " + FormatAgo(b.At, now)
		if cw := ui.DisplayWidth(candidate); cw <= left {
			ago = candidate
			left -= cw
		}
	}
	gist := ""
	if b.Gist != "" && left >= 6 {
		gist = "  " + ui.TruncateWidth(b.Gist, left-2)
	}
	line := name + fileTag + turns + ab + gist + ago
	if budget > 0 && ui.DisplayWidth(line) > budget {
		line = ui.TruncateWidth(line, budget)
	}
	return line
}

// TimelineScreen implements the `agit log` turn-by-turn and branch-level history browser.
type TimelineScreen struct {
	RepoSlug string
	Branch   string
	Identity string
	View     TimelineView
	Turns    []TimelineTurn
	Branches []TimelineBranch
	Selected int
	Offset   int
	Filter   Filter
	Now      time.Time
	Theme    *ui.Theme
}

// NewTimelineScreen creates a TimelineScreen for a repository branch.
func NewTimelineScreen(repoSlug, branch string, turns []TimelineTurn, branches []TimelineBranch, theme *ui.Theme) *TimelineScreen {
	if theme == nil {
		theme = ui.PlainTheme()
	}
	return &TimelineScreen{
		RepoSlug: repoSlug,
		Branch:   branch,
		Turns:    turns,
		Branches: branches,
		Theme:    theme,
	}
}

// Title returns the screen title.
func (s *TimelineScreen) Title() string {
	if s.RepoSlug != "" && s.Branch != "" {
		return fmt.Sprintf("agit log · %s@%s", s.RepoSlug, s.Branch)
	}
	return "agit log"
}

func (s *TimelineScreen) filteredTurns() []TimelineTurn {
	if s.Filter.Query == "" {
		return s.Turns
	}
	var out []TimelineTurn
	for _, t := range s.Turns {
		hay := fmt.Sprintf("%s %s %s %s", t.Label(), t.ShortSHA, t.Subject, strings.Join(t.Tags, " "))
		if s.Filter.Matches(hay) {
			out = append(out, t)
		}
	}
	return out
}

func (s *TimelineScreen) filteredBranches() []TimelineBranch {
	if s.Filter.Query == "" {
		return s.Branches
	}
	var out []TimelineBranch
	for _, b := range s.Branches {
		if s.Filter.Matches(b.Name + " " + b.Gist) {
			out = append(out, b)
		}
	}
	return out
}

func (s *TimelineScreen) activeLen() int {
	if s.View == TimelineViewBranches {
		return len(s.filteredBranches())
	}
	return len(s.filteredTurns())
}

// Update handles keyboard navigation, Tab view switching, filtering, and turn/branch selection.
func (s *TimelineScreen) Update(key Key) Action {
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

	n := s.activeLen()
	switch key.Kind {
	case KeyEscape:
		return Action{Kind: ActionQuit}
	case KeyTab:
		if s.View == TimelineViewTurns {
			s.View = TimelineViewBranches
		} else {
			s.View = TimelineViewTurns
		}
		s.Selected = 0
		s.Offset = 0
		return Action{Kind: ActionSwitch, Payload: s.View}
	case KeyDown:
		s.Selected = ClampIndex(s.Selected+1, n)
	case KeyUp:
		s.Selected = ClampIndex(s.Selected-1, n)
	case KeyHome:
		s.Selected = 0
	case KeyEnd:
		if n > 0 {
			s.Selected = n - 1
		}
	case KeyEnter:
		if s.View == TimelineViewBranches {
			branches := s.filteredBranches()
			if s.Selected >= 0 && s.Selected < len(branches) {
				return Action{Kind: ActionOpen, Target: branches[s.Selected].Name, Payload: branches[s.Selected]}
			}
		} else {
			turns := s.filteredTurns()
			if s.Selected >= 0 && s.Selected < len(turns) {
				return Action{Kind: ActionOpen, Payload: s.Selected}
			}
		}
	case KeyRune:
		switch key.Rune {
		case 'q':
			return Action{Kind: ActionQuit}
		case '/':
			s.Filter.Open()
		case 'j':
			s.Selected = ClampIndex(s.Selected+1, n)
		case 'k':
			s.Selected = ClampIndex(s.Selected-1, n)
		case 'g':
			s.Selected = 0
		case 'G':
			if n > 0 {
				s.Selected = n - 1
			}
		}
	}
	return Action{Kind: ActionStay}
}

// Render formats the timeline screen into a deterministic width x height single-pane frame.
func (s *TimelineScreen) Render(width, height int) string {
	if width <= 0 {
		width = 80
	}
	if height <= 0 {
		height = 24
	}
	panes := ComputeSingleLayout(width, height)
	visRows := panes.List.Height - 2
	if visRows < 1 {
		visRows = 1
	}

	var paneTitle string
	var lines []string
	if width < timelineMinUsableWidth {
		paneTitle = "timeline"
		lines = []string{"terminal too narrow to display timeline"}
	} else if s.View == TimelineViewBranches {
		paneTitle = "branches"
		branches := s.filteredBranches()
		s.Selected = ClampIndex(s.Selected, len(branches))
		s.Offset = ClampOffset(s.Offset, s.Selected, len(branches), visRows)
		if hint := s.Filter.Hint(); hint != "" {
			lines = append(lines, hint)
		}
		for i := s.Offset; i < len(branches) && len(lines) < visRows; i++ {
			prefix := "  "
			if i == s.Selected {
				prefix = "▸ "
			}
			lines = append(lines, prefix+FormatBranchLine(branches[i], width, s.Now))
		}
		if len(branches) == 0 {
			lines = append(lines, "  (no matching branches)")
		}
	} else {
		paneTitle = "turns"
		turns := s.filteredTurns()
		s.Selected = ClampIndex(s.Selected, len(turns))
		s.Offset = ClampOffset(s.Offset, s.Selected, len(turns), visRows)
		if hint := s.Filter.Hint(); hint != "" {
			lines = append(lines, hint)
		}
		for i := s.Offset; i < len(turns) && len(lines) < visRows; i++ {
			prefix := "  "
			if i == s.Selected {
				prefix = "▸ "
			}
			lines = append(lines, prefix+FormatTurnLine(turns[i], width, s.Now))
		}
		if len(turns) == 0 {
			lines = append(lines, "  (no matching turns)")
		}
	}

	footer := "↑↓ move   enter open   tab view   / filter   q quit"
	if s.Filter.Active {
		footer = "type to filter   enter apply   esc clear"
	}
	return RenderSinglePaneFrame(
		width, height,
		Status{Title: s.Title(), Identity: s.Identity},
		paneTitle, lines,
		footer,
		s.Theme,
	)
}

var _ Screen = (*TimelineScreen)(nil)
