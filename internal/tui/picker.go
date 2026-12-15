package tui

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/CeChat/agit-go/internal/adapter"
	"github.com/CeChat/agit-go/internal/exitcode"
	"github.com/CeChat/agit-go/internal/ui"
	"golang.org/x/term"
)

// ErrCancelled is returned when the user exits an interactive picker without selecting.
var ErrCancelled = errors.New("selection cancelled")

// PickerState holds all state required to render one frame of the session picker.
type PickerState struct {
	Sessions   []adapter.SessionRef
	Selected   int
	Offset     int
	Filter     string
	FilterMode bool
	Width      int
	Height     int
	Theme      *ui.Theme
}

// FilteredSessions returns the subset of sessions matching state.Filter (case-insensitive).
func (s PickerState) FilteredSessions() []adapter.SessionRef {
	q := strings.ToLower(strings.TrimSpace(s.Filter))
	if q == "" {
		return s.Sessions
	}
	var out []adapter.SessionRef
	for _, sess := range s.Sessions {
		if strings.Contains(strings.ToLower(sess.ID), q) ||
			strings.Contains(strings.ToLower(sess.Runtime), q) ||
			strings.Contains(strings.ToLower(sess.Title), q) ||
			strings.Contains(strings.ToLower(sess.Preview), q) ||
			strings.Contains(strings.ToLower(sess.Cwd), q) {
			out = append(out, sess)
		}
	}
	return out
}

// Clamp keeps Selected and Offset within valid bounds for the current filtered list.
func (s *PickerState) Clamp() {
	items := s.FilteredSessions()
	if len(items) == 0 {
		s.Selected = 0
		s.Offset = 0
		return
	}
	if s.Selected < 0 {
		s.Selected = 0
	}
	if s.Selected >= len(items) {
		s.Selected = len(items) - 1
	}
	visible := s.visibleRows()
	if s.Offset > s.Selected {
		s.Offset = s.Selected
	}
	if s.Selected >= s.Offset+visible {
		s.Offset = s.Selected - visible + 1
	}
	if s.Offset < 0 {
		s.Offset = 0
	}
}

func (s PickerState) visibleRows() int {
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

// RenderPickerFrame is a pure rendering function that formats a PickerState into
// a complete terminal frame without requiring a real TTY.
func RenderPickerFrame(state PickerState) string {
	theme := state.Theme
	if theme == nil {
		theme = ui.PlainTheme()
	}
	width := state.Width
	if width <= 0 {
		width = 80
	}

	items := state.FilteredSessions()
	state.Clamp()
	visible := state.visibleRows()

	var b strings.Builder

	// Header line
	header := fmt.Sprintf("agit sessions (%d/%d)", len(items), len(state.Sessions))
	if state.FilterMode || state.Filter != "" {
		header += fmt.Sprintf("  filter: %s", state.Filter)
		if state.FilterMode {
			header += "_"
		}
	}
	b.WriteString(theme.Bold(ui.TruncateWidth(header, width)))
	b.WriteString("\r\n")

	// Separator
	ruleChar := "─"
	if !theme.Unicode {
		ruleChar = "-"
	}
	b.WriteString(theme.Dim(strings.Repeat(ruleChar, width)))
	b.WriteString("\r\n")

	// Body rows
	if len(items) == 0 {
		b.WriteString(theme.Dim("  (no matching sessions)"))
		b.WriteString("\r\n")
		for i := 1; i < visible; i++ {
			b.WriteString("\r\n")
		}
	} else {
		end := state.Offset + visible
		if end > len(items) {
			end = len(items)
		}
		for i := state.Offset; i < end; i++ {
			sess := items[i]
			line := formatSessionRow(i+1, sess, width-2)
			if i == state.Selected {
				b.WriteString(theme.Selected("> " + line))
			} else {
				b.WriteString("  " + line)
			}
			b.WriteString("\r\n")
		}
		for i := end - state.Offset; i < visible; i++ {
			b.WriteString("\r\n")
		}
	}

	// Footer
	footer := "↑/↓ or j/k: move  Enter: select  /: filter  q: quit"
	if !theme.Unicode {
		footer = "Up/Down or j/k: move  Enter: select  /: filter  q: quit"
	}
	if state.FilterMode {
		footer = "type to filter  Enter/Esc: done  Backspace: erase"
	}
	b.WriteString(theme.Dim(ui.TruncateWidth(footer, width)))
	return b.String()
}

func formatSessionRow(num int, sess adapter.SessionRef, maxWidth int) string {
	shortID := sess.ID
	if utf8.RuneCountInString(shortID) > 8 {
		shortID = string([]rune(shortID)[:8])
	}
	label := sess.Title
	if label == "" {
		label = sess.Preview
	}
	if label == "" {
		label = sess.Cwd
	}
	label = strings.Join(strings.Fields(label), " ")

	parts := []string{fmt.Sprintf("%2d.", num), shortID}
	if sess.Runtime != "" {
		parts = append(parts, "["+sess.Runtime+"]")
	}
	if label != "" {
		parts = append(parts, label)
	}
	if sess.UpdatedAt != "" {
		parts = append(parts, "("+sess.UpdatedAt+")")
	}
	row := strings.Join(parts, " ")
	if maxWidth > 0 {
		row = ui.TruncateWidth(row, maxWidth)
	}
	return row
}

// isInteractiveTUI reports whether interactive raw-mode TUI should be used.
func isInteractiveTUI(in, out *os.File) bool {
	if strings.TrimSpace(os.Getenv("AGIT_TUI")) == "0" {
		return false
	}
	if in == nil || out == nil {
		return false
	}
	return term.IsTerminal(int(in.Fd())) && term.IsTerminal(int(out.Fd()))
}

// PickSession opens an interactive terminal picker when attached to a TTY
// (and AGIT_TUI != 0), or falls back to a numbered-list prompt / non-interactive error.
func PickSession(sessions []adapter.SessionRef) (*adapter.SessionRef, error) {
	if len(sessions) == 0 {
		return nil, exitcode.Wrap(exitcode.Ref, errors.New("no sessions available"))
	}
	if !isInteractiveTUI(os.Stdin, os.Stdout) {
		return PickSessionFallback(os.Stdin, os.Stdout, sessions)
	}
	return runInteractivePicker(os.Stdin, os.Stdout, sessions)
}

// PickSessionFallback prints a numbered list of sessions to w and reads a
// 1-based index from r. If r yields EOF with no input, it returns an
// exitcode.Interactive error.
func PickSessionFallback(r io.Reader, w io.Writer, sessions []adapter.SessionRef) (*adapter.SessionRef, error) {
	if len(sessions) == 0 {
		return nil, exitcode.Wrap(exitcode.Ref, errors.New("no sessions available"))
	}
	for i, sess := range sessions {
		_, _ = fmt.Fprintln(w, formatSessionRow(i+1, sess, 100))
	}
	_, _ = fmt.Fprintf(w, "Select session [1-%d] (or q to cancel): ", len(sessions))

	br := bufio.NewReader(r)
	line, err := br.ReadString('\n')
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		if err != nil {
			return nil, exitcode.Wrap(exitcode.Interactive, errors.New("interactive session picker requires a TTY or selection input"))
		}
		return nil, exitcode.Wrap(exitcode.Interactive, ErrCancelled)
	}
	if strings.EqualFold(trimmed, "q") || strings.EqualFold(trimmed, "quit") {
		return nil, exitcode.Wrap(exitcode.Interactive, ErrCancelled)
	}
	idx, parseErr := strconv.Atoi(trimmed)
	if parseErr != nil || idx < 1 || idx > len(sessions) {
		return nil, exitcode.Wrap(exitcode.Usage, fmt.Errorf("invalid session selection %q (expected 1-%d)", trimmed, len(sessions)))
	}
	chosen := sessions[idx-1]
	return &chosen, nil
}

func runInteractivePicker(in, out *os.File, sessions []adapter.SessionRef) (*adapter.SessionRef, error) {
	fd := int(in.Fd())
	oldState, err := term.MakeRaw(fd)
	if err != nil {
		return PickSessionFallback(in, out, sessions)
	}
	defer func() {
		_, _ = io.WriteString(out, "\x1b[?25h\x1b[?1049l")
		_ = term.Restore(fd, oldState)
	}()

	// Enter alternate screen buffer and hide cursor.
	_, _ = io.WriteString(out, "\x1b[?1049h\x1b[?25l")

	w, h, sizeErr := term.GetSize(int(out.Fd()))
	if sizeErr != nil || w <= 0 || h <= 0 {
		w, h = 80, 24
	}

	state := PickerState{
		Sessions: sessions,
		Width:    w,
		Height:   h,
		Theme:    ui.NewTheme(out),
	}

	buf := make([]byte, 16)
	for {
		if nw, nh, err := term.GetSize(int(out.Fd())); err == nil && nw > 0 && nh > 0 {
			state.Width, state.Height = nw, nh
		}
		_, _ = io.WriteString(out, "\x1b[H\x1b[2J"+RenderPickerFrame(state))

		n, readErr := in.Read(buf)
		if readErr != nil || n == 0 {
			return nil, exitcode.Wrap(exitcode.Interactive, ErrCancelled)
		}
		key := ParseKey(buf[:n])

		if state.FilterMode {
			switch key.Kind {
			case KeyCtrlC:
				return nil, exitcode.Wrap(exitcode.Interactive, ErrCancelled)
			case KeyEnter, KeyEscape:
				state.FilterMode = false
			case KeyBackspace:
				if len(state.Filter) > 0 {
					_, sz := utf8.DecodeLastRuneInString(state.Filter)
					state.Filter = state.Filter[:len(state.Filter)-sz]
					state.Selected = 0
					state.Offset = 0
				}
			case KeyRune:
				state.Filter += string(key.Rune)
				state.Selected = 0
				state.Offset = 0
			}
			state.Clamp()
			continue
		}

		switch key.Kind {
		case KeyCtrlC, KeyEscape:
			return nil, exitcode.Wrap(exitcode.Interactive, ErrCancelled)
		case KeyUp:
			state.Selected--
		case KeyDown:
			state.Selected++
		case KeyPageUp:
			state.Selected -= state.visibleRows()
		case KeyPageDown:
			state.Selected += state.visibleRows()
		case KeyHome:
			state.Selected = 0
		case KeyEnd:
			state.Selected = len(state.FilteredSessions()) - 1
		case KeyEnter:
			items := state.FilteredSessions()
			state.Clamp()
			if len(items) > 0 {
				chosen := items[state.Selected]
				return &chosen, nil
			}
		case KeyRune:
			switch key.Rune {
			case 'q', 'Q':
				return nil, exitcode.Wrap(exitcode.Interactive, ErrCancelled)
			case 'k':
				state.Selected--
			case 'j':
				state.Selected++
			case 'g':
				state.Selected = 0
			case 'G':
				state.Selected = len(state.FilteredSessions()) - 1
			case '/':
				state.FilterMode = true
			}
		}
		state.Clamp()
	}
}
