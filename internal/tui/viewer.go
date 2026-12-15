package tui

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/CeChat/agit-go/internal/adapter"
	"github.com/CeChat/agit-go/internal/exitcode"
	"github.com/CeChat/agit-go/internal/ui"
	"golang.org/x/term"
)

// TranscriptViewState holds all state needed to render one frame of the scrollable transcript viewer.
type TranscriptViewState struct {
	Session *adapter.Session
	Lines   []string
	Scroll  int
	Width   int
	Height  int
	Theme   *ui.Theme
}

// BuildTranscriptLines renders a Session into individual display lines ready for scrolling.
func BuildTranscriptLines(session *adapter.Session, width int, theme *ui.Theme) []string {
	if session == nil {
		return nil
	}
	if theme == nil {
		theme = ui.PlainTheme()
	}
	var buf bytes.Buffer
	_ = ui.RenderTranscript(&buf, session, ui.TranscriptOptions{
		Theme:          theme,
		MaxChars:       0,
		ShowHeader:     true,
		ShowTimestamps: true,
	})
	rawLines := strings.Split(strings.TrimRight(buf.String(), "\n"), "\n")
	if width <= 0 {
		return rawLines
	}
	out := make([]string, 0, len(rawLines))
	for _, line := range rawLines {
		out = append(out, wrapDisplayLine(line, width)...)
	}
	return out
}

// wrapDisplayLine soft-wraps a single line to maxWidth visible columns when plain text exceeds width.
func wrapDisplayLine(line string, maxWidth int) []string {
	if maxWidth <= 0 || ui.DisplayWidth(line) <= maxWidth {
		return []string{line}
	}
	// If line contains ANSI escapes, preserve styling by avoiding splitting escapes.
	if strings.ContainsRune(line, '\x1b') {
		return []string{line}
	}
	var result []string
	var cur strings.Builder
	curW := 0
	for _, r := range line {
		rw := ui.RuneWidth(r)
		if curW+rw > maxWidth && curW > 0 {
			result = append(result, cur.String())
			cur.Reset()
			curW = 0
		}
		cur.WriteRune(r)
		curW += rw
	}
	if cur.Len() > 0 || len(result) == 0 {
		result = append(result, cur.String())
	}
	return result
}

func (s TranscriptViewState) visibleRows() int {
	h := s.Height
	if h <= 0 {
		h = 24
	}
	rows := h - 3 // header + separator + footer
	if rows < 1 {
		rows = 1
	}
	return rows
}

// MaxScroll returns the maximum valid top line index for the current viewport.
func (s TranscriptViewState) MaxScroll() int {
	max := len(s.Lines) - s.visibleRows()
	if max < 0 {
		return 0
	}
	return max
}

// Clamp keeps Scroll within [0, MaxScroll()].
func (s *TranscriptViewState) Clamp() {
	if s.Scroll < 0 {
		s.Scroll = 0
	}
	if max := s.MaxScroll(); s.Scroll > max {
		s.Scroll = max
	}
}

// RenderTranscriptFrame is a pure rendering function that formats a TranscriptViewState
// into a complete terminal frame without requiring a real TTY.
func RenderTranscriptFrame(state TranscriptViewState) string {
	theme := state.Theme
	if theme == nil {
		theme = ui.PlainTheme()
	}
	width := state.Width
	if width <= 0 {
		width = 80
	}
	if len(state.Lines) == 0 && state.Session != nil {
		state.Lines = BuildTranscriptLines(state.Session, width, theme)
	}
	state.Clamp()
	visible := state.visibleRows()

	var b strings.Builder

	// Top status bar
	title := "transcript"
	if state.Session != nil {
		if state.Session.Title != "" {
			title = state.Session.Title
		} else if state.Session.ID != "" {
			title = state.Session.ID
		}
		if state.Session.Runtime != "" {
			title += " [" + state.Session.Runtime + "]"
		}
	}
	end := state.Scroll + visible
	if end > len(state.Lines) {
		end = len(state.Lines)
	}
	pct := 100
	if len(state.Lines) > 0 {
		pct = (end * 100) / len(state.Lines)
	}
	header := fmt.Sprintf("%s  (%d-%d/%d, %d%%)", title, min(state.Scroll+1, len(state.Lines)), end, len(state.Lines), pct)
	b.WriteString(theme.Bold(ui.TruncateWidth(header, width)))
	b.WriteString("\r\n")

	ruleChar := "─"
	if !theme.Unicode {
		ruleChar = "-"
	}
	b.WriteString(theme.Dim(strings.Repeat(ruleChar, width)))
	b.WriteString("\r\n")

	// Visible transcript lines
	for i := state.Scroll; i < end; i++ {
		b.WriteString(state.Lines[i])
		b.WriteString("\r\n")
	}
	for i := end - state.Scroll; i < visible; i++ {
		b.WriteString("\r\n")
	}

	// Footer help bar
	footer := "↑/↓ j/k: scroll  PgUp/PgDn: page  g/G: top/end  q: quit"
	if !theme.Unicode {
		footer = "Up/Down j/k: scroll  PgUp/PgDn: page  g/G: top/end  q: quit"
	}
	b.WriteString(theme.Dim(ui.TruncateWidth(footer, width)))
	return b.String()
}

// ViewSession opens an interactive scrollable transcript viewer when attached to a TTY
// (and AGIT_TUI != 0), or falls back to printing the plain transcript to stdout.
func ViewSession(session *adapter.Session) error {
	if session == nil {
		return exitcode.Wrap(exitcode.Ref, errors.New("session is nil"))
	}
	if !isInteractiveTUI(os.Stdin, os.Stdout) {
		return ViewSessionPlain(os.Stdout, session)
	}
	return runInteractiveViewer(os.Stdin, os.Stdout, session)
}

// ViewSessionPlain renders the session transcript directly to w in non-interactive mode.
func ViewSessionPlain(w io.Writer, session *adapter.Session) error {
	if session == nil {
		return exitcode.Wrap(exitcode.Ref, errors.New("session is nil"))
	}
	return ui.RenderTranscript(w, session, ui.TranscriptOptions{
		Theme:          ui.PlainTheme(),
		MaxChars:       0,
		ShowHeader:     true,
		ShowTimestamps: true,
	})
}

func runInteractiveViewer(in, out *os.File, session *adapter.Session) error {
	fd := int(in.Fd())
	oldState, err := term.MakeRaw(fd)
	if err != nil {
		return ViewSessionPlain(out, session)
	}
	defer func() {
		_, _ = io.WriteString(out, "\x1b[?25h\x1b[?1049l")
		_ = term.Restore(fd, oldState)
	}()

	_, _ = io.WriteString(out, "\x1b[?1049h\x1b[?25l")

	w, h, sizeErr := term.GetSize(int(out.Fd()))
	if sizeErr != nil || w <= 0 || h <= 0 {
		w, h = 80, 24
	}
	theme := ui.NewTheme(out)
	state := TranscriptViewState{
		Session: session,
		Lines:   BuildTranscriptLines(session, w, theme),
		Width:   w,
		Height:  h,
		Theme:   theme,
	}

	buf := make([]byte, 16)
	for {
		if nw, nh, err := term.GetSize(int(out.Fd())); err == nil && nw > 0 && nh > 0 {
			if nw != state.Width {
				state.Width = nw
				state.Lines = BuildTranscriptLines(session, nw, theme)
			}
			state.Height = nh
		}
		state.Clamp()
		_, _ = io.WriteString(out, "\x1b[H\x1b[2J"+RenderTranscriptFrame(state))

		n, readErr := in.Read(buf)
		if readErr != nil || n == 0 {
			return nil
		}
		key := ParseKey(buf[:n])
		switch key.Kind {
		case KeyCtrlC, KeyEscape:
			return nil
		case KeyUp:
			state.Scroll--
		case KeyDown:
			state.Scroll++
		case KeyPageUp:
			state.Scroll -= state.visibleRows()
		case KeyPageDown:
			state.Scroll += state.visibleRows()
		case KeyHome:
			state.Scroll = 0
		case KeyEnd:
			state.Scroll = state.MaxScroll()
		case KeyRune:
			switch key.Rune {
			case 'q', 'Q':
				return nil
			case 'k':
				state.Scroll--
			case 'j', ' ':
				state.Scroll++
			case 'g':
				state.Scroll = 0
			case 'G':
				state.Scroll = state.MaxScroll()
			case 'd':
				state.Scroll += state.visibleRows() / 2
			case 'u':
				state.Scroll -= state.visibleRows() / 2
			}
		}
		state.Clamp()
	}
}
