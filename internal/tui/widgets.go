package tui

import (
	"fmt"
	"strings"
	"time"

	"github.com/CeChat/agit-go/internal/ui"
)

const (
	// MinTwoPaneWidth is the minimum terminal width for side-by-side list + detail panes.
	MinTwoPaneWidth = 80
	// MinThreePaneWidth is the minimum terminal width for three-column layouts (adopt).
	MinThreePaneWidth = 120
)

// Rect describes a terminal rectangular region in cells.
type Rect struct {
	X      int
	Y      int
	Width  int
	Height int
}

// Panes holds the computed regions for a standard TUI screen.
type Panes struct {
	Status Rect
	List   Rect
	Detail *Rect
	Footer Rect
}

// ComputeLayout splits width x height into status bar, body (1 or 2 panes), and footer.
func ComputeLayout(width, height int) Panes {
	if width <= 0 {
		width = 80
	}
	if height <= 0 {
		height = 24
	}
	bodyH := height - 2
	if bodyH < 1 {
		bodyH = 1
	}
	status := Rect{X: 0, Y: 0, Width: width, Height: 1}
	footer := Rect{X: 0, Y: height - 1, Width: width, Height: 1}

	if width < MinTwoPaneWidth {
		return Panes{
			Status: status,
			List:   Rect{X: 0, Y: 1, Width: width, Height: bodyH},
			Detail: nil,
			Footer: footer,
		}
	}
	leftW := (width * 38) / 100
	if leftW < 20 {
		leftW = 20
	}
	rightW := width - leftW
	detail := Rect{X: leftW, Y: 1, Width: rightW, Height: bodyH}
	return Panes{
		Status: status,
		List:   Rect{X: 0, Y: 1, Width: leftW, Height: bodyH},
		Detail: &detail,
		Footer: footer,
	}
}

// ComputeSingleLayout splits width x height into status bar, full-width body, and footer.
func ComputeSingleLayout(width, height int) Panes {
	if width <= 0 {
		width = 80
	}
	if height <= 0 {
		height = 24
	}
	bodyH := height - 2
	if bodyH < 1 {
		bodyH = 1
	}
	return Panes{
		Status: Rect{X: 0, Y: 0, Width: width, Height: 1},
		List:   Rect{X: 0, Y: 1, Width: width, Height: bodyH},
		Detail: nil,
		Footer: Rect{X: 0, Y: height - 1, Width: width, Height: 1},
	}
}

// Counters holds "needs action" counters shown in the top status bar.
type Counters struct {
	Unnamed int
}

// Status holds the top status bar state shared across screens.
type Status struct {
	Title    string
	Identity string
	RCOnline *bool
	Counters Counters
}

// Filter manages interactive `/` text filtering.
type Filter struct {
	Query  string
	Active bool
}

// Open activates the filter input.
func (f *Filter) Open() { f.Active = true }

// Close clears and deactivates the filter input.
func (f *Filter) Close() {
	f.Active = false
	f.Query = ""
}

// Blur keeps the current query but exits active typing mode.
func (f *Filter) Blur() { f.Active = false }

// Push appends a rune to the filter query.
func (f *Filter) Push(r rune) { f.Query += string(r) }

// Pop removes the last rune from the filter query.
func (f *Filter) Pop() {
	if f.Query == "" {
		return
	}
	runes := []rune(f.Query)
	f.Query = string(runes[:len(runes)-1])
}

// Matches reports whether haystack contains the case-insensitive filter query.
func (f Filter) Matches(haystack string) bool {
	q := strings.ToLower(strings.TrimSpace(f.Query))
	if q == "" {
		return true
	}
	return strings.Contains(strings.ToLower(haystack), q)
}

// Hint returns the notice bar text for the current filter state, or "" when inactive and empty.
func (f Filter) Hint() string {
	if f.Active {
		return fmt.Sprintf("filter: %s_", f.Query)
	}
	if f.Query != "" {
		return fmt.Sprintf("filter: %s (/ to edit)", f.Query)
	}
	return ""
}

// RenderStatusLine formats the top status bar to fit width.
func RenderStatusLine(st Status, width int, theme *ui.Theme) string {
	if theme == nil {
		theme = ui.PlainTheme()
	}
	sym := theme.Symbols()
	var parts []string
	parts = append(parts, theme.Bold(" "+st.Title+" "))
	if st.Identity != "" {
		parts = append(parts, theme.Dim(st.Identity+"  "))
	} else {
		parts = append(parts, theme.Warn("not signed in  "))
	}
	if st.RCOnline != nil {
		if *st.RCOnline {
			parts = append(parts, theme.OK("rc: online  "))
		} else {
			parts = append(parts, theme.Dim("rc: offline  "))
		}
	}
	if st.Counters.Unnamed > 0 {
		parts = append(parts, theme.Warn(fmt.Sprintf("%s %d unnamed  ", sym.Warn, st.Counters.Unnamed)))
	}
	line := strings.Join(parts, "")
	if width > 0 && ui.DisplayWidth(line) > width {
		return ui.TruncateWidth(ui.StripANSI(line), width)
	}
	return line
}

// RenderFooterLine formats the bottom key-hint bar.
func RenderFooterLine(keys string, width int, theme *ui.Theme) string {
	if theme == nil {
		theme = ui.PlainTheme()
	}
	line := " " + keys + " "
	if width > 0 {
		line = ui.TruncateWidth(line, width)
	}
	return theme.Dim(line)
}

// PadCols pads s with spaces so its visible DisplayWidth equals target.
func PadCols(s string, target int) string {
	return ui.PadRight(s, target)
}

// DraftTail returns the trailing portion of buf (with "_" cursor) that fits in maxCols.
func DraftTail(buf string, maxCols int) string {
	s := buf + "_"
	if maxCols <= 0 {
		return ""
	}
	if ui.DisplayWidth(s) <= maxCols {
		return s
	}
	runes := []rune(s)
	// Keep from the right edge.
	w := 0
	start := len(runes)
	for i := len(runes) - 1; i >= 0; i-- {
		rw := ui.RuneWidth(runes[i])
		if w+rw > maxCols {
			break
		}
		w += rw
		start = i
	}
	return string(runes[start:])
}

// WrapTextLines wraps multi-line text into display lines bounded by width.
func WrapTextLines(text string, width int) []string {
	if width <= 0 {
		width = 80
	}
	raw := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	out := make([]string, 0, len(raw))
	for _, line := range raw {
		if line == "" {
			out = append(out, "")
			continue
		}
		out = append(out, wrapDisplayLine(line, width)...)
	}
	return out
}

// RenderBoxLines renders a bordered pane of size width x height with title and inner lines.
func RenderBoxLines(title string, inner []string, width, height int, theme *ui.Theme) []string {
	if theme == nil {
		theme = ui.PlainTheme()
	}
	if width < 4 {
		width = 4
	}
	if height < 3 {
		height = 3
	}
	tl, tr, bl, br, h, v := "+", "+", "+", "+", "-", "|"
	if theme.Unicode {
		tl, tr, bl, br, h, v = "┌", "┐", "└", "┘", "─", "│"
	}
	innerW := width - 2
	innerH := height - 2

	titlePart := ""
	if title != "" {
		titlePart = " " + ui.TruncateWidth(title, innerW-2) + " "
	}
	topFill := innerW - ui.DisplayWidth(titlePart)
	if topFill < 0 {
		topFill = 0
	}
	out := make([]string, 0, height)
	out = append(out, tl+titlePart+strings.Repeat(h, topFill)+tr)

	for i := 0; i < innerH; i++ {
		content := ""
		if i < len(inner) {
			content = inner[i]
		}
		if ui.DisplayWidth(content) > innerW {
			content = ui.TruncateWidth(content, innerW)
		}
		out = append(out, v+ui.PadRight(content, innerW)+v)
	}
	out = append(out, bl+strings.Repeat(h, innerW)+br)
	return out
}

// RenderTwoPaneFrame composes a standard two-pane (or single-pane when narrow) frame.
func RenderTwoPaneFrame(
	width, height int,
	status Status,
	listTitle string,
	listLines []string,
	detailTitle string,
	detailLines []string,
	footerKeys string,
	theme *ui.Theme,
) string {
	if theme == nil {
		theme = ui.PlainTheme()
	}
	panes := ComputeLayout(width, height)
	var b strings.Builder
	b.WriteString(RenderStatusLine(status, panes.Status.Width, theme))
	b.WriteByte('\n')

	if panes.Detail == nil {
		box := RenderBoxLines(listTitle, listLines, panes.List.Width, panes.List.Height, theme)
		for _, line := range box {
			b.WriteString(line)
			b.WriteByte('\n')
		}
	} else {
		left := RenderBoxLines(listTitle, listLines, panes.List.Width, panes.List.Height, theme)
		right := RenderBoxLines(detailTitle, detailLines, panes.Detail.Width, panes.Detail.Height, theme)
		for i := 0; i < len(left) && i < len(right); i++ {
			b.WriteString(left[i])
			b.WriteString(right[i])
			b.WriteByte('\n')
		}
	}
	b.WriteString(RenderFooterLine(footerKeys, panes.Footer.Width, theme))
	return b.String()
}

// RenderSinglePaneFrame composes a full-width single-pane frame.
func RenderSinglePaneFrame(
	width, height int,
	status Status,
	title string,
	lines []string,
	footerKeys string,
	theme *ui.Theme,
) string {
	if theme == nil {
		theme = ui.PlainTheme()
	}
	panes := ComputeSingleLayout(width, height)
	var b strings.Builder
	b.WriteString(RenderStatusLine(status, panes.Status.Width, theme))
	b.WriteByte('\n')
	box := RenderBoxLines(title, lines, panes.List.Width, panes.List.Height, theme)
	for _, line := range box {
		b.WriteString(line)
		b.WriteByte('\n')
	}
	b.WriteString(RenderFooterLine(footerKeys, panes.Footer.Width, theme))
	return b.String()
}

// FormatAgo formats a relative timestamp ("just now", "5s ago", "3m ago", "2h ago", "4d ago", "1mo ago").
func FormatAgo(t, now time.Time) string {
	if t.IsZero() {
		return "unknown"
	}
	if now.IsZero() {
		now = time.Now()
	}
	d := now.Sub(t)
	if d < 0 {
		return "just now"
	}
	secs := int64(d.Seconds())
	switch {
	case secs < 60:
		return fmt.Sprintf("%ds ago", secs)
	case secs < 3600:
		return fmt.Sprintf("%dm ago", secs/60)
	case secs < 86400:
		return fmt.Sprintf("%dh ago", secs/3600)
	case secs < 2592000:
		return fmt.Sprintf("%dd ago", secs/86400)
	default:
		return fmt.Sprintf("%dmo ago", secs/2592000)
	}
}
