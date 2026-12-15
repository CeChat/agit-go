package tui

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/CeChat/agit-go/internal/adapter"
	"github.com/CeChat/agit-go/internal/exitcode"
	"github.com/CeChat/agit-go/internal/ui"
)

func TestParseKey(t *testing.T) {
	cases := []struct {
		name string
		in   []byte
		want Key
	}{
		{"empty", nil, Key{Kind: KeyUnknown}},
		{"ctrl-c", []byte{0x03}, Key{Kind: KeyCtrlC}},
		{"cr", []byte{'\r'}, Key{Kind: KeyEnter}},
		{"lf", []byte{'\n'}, Key{Kind: KeyEnter}},
		{"del", []byte{0x7f}, Key{Kind: KeyBackspace}},
		{"bs", []byte{0x08}, Key{Kind: KeyBackspace}},
		{"esc", []byte{0x1b}, Key{Kind: KeyEscape}},
		{"up", []byte("\x1b[A"), Key{Kind: KeyUp}},
		{"down", []byte("\x1b[B"), Key{Kind: KeyDown}},
		{"pgup", []byte("\x1b[5~"), Key{Kind: KeyPageUp}},
		{"pgdn", []byte("\x1b[6~"), Key{Kind: KeyPageDown}},
		{"home xterm", []byte("\x1b[H"), Key{Kind: KeyHome}},
		{"end xterm", []byte("\x1b[F"), Key{Kind: KeyEnd}},
		{"home vt", []byte("\x1b[1~"), Key{Kind: KeyHome}},
		{"end vt", []byte("\x1b[4~"), Key{Kind: KeyEnd}},
		{"home ss3", []byte("\x1bOH"), Key{Kind: KeyHome}},
		{"end ss3", []byte("\x1bOF"), Key{Kind: KeyEnd}},
		{"unknown csi", []byte("\x1b[Z"), Key{Kind: KeyEscape}},
		{"unknown ss3", []byte("\x1bOX"), Key{Kind: KeyEscape}},
		{"invalid utf8", []byte{0xff}, Key{Kind: KeyUnknown}},
		{"ascii rune", []byte("j"), Key{Kind: KeyRune, Rune: 'j'}},
		{"cjk rune", []byte("中"), Key{Kind: KeyRune, Rune: '中'}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ParseKey(tc.in)
			if got != tc.want {
				t.Errorf("ParseKey(%x) = %+v, want %+v", tc.in, got, tc.want)
			}
		})
	}
}

func TestWrapDisplayLine(t *testing.T) {
	// maxWidth <= 0 returns unchanged.
	if got := wrapDisplayLine("hello world", 0); len(got) != 1 || got[0] != "hello world" {
		t.Fatalf("maxWidth=0 got %v", got)
	}

	// ASCII wrapping.
	asciiWrapped := wrapDisplayLine("abcdefghij", 4)
	wantASCII := []string{"abcd", "efgh", "ij"}
	if strings.Join(asciiWrapped, "|") != strings.Join(wantASCII, "|") {
		t.Fatalf("ASCII wrap = %v, want %v", asciiWrapped, wantASCII)
	}

	// Wide CJK wrapping (each rune is 2 columns).
	cjkWrapped := wrapDisplayLine("中文测试字", 5)
	wantCJK := []string{"中文", "测试", "字"}
	if strings.Join(cjkWrapped, "|") != strings.Join(wantCJK, "|") {
		t.Fatalf("CJK wrap = %v, want %v", cjkWrapped, wantCJK)
	}
	for _, line := range cjkWrapped {
		if w := ui.DisplayWidth(line); w > 5 {
			t.Errorf("wrapped CJK line %q exceeded width 5: %d", line, w)
		}
	}

	// ANSI bypass returns original line untouched.
	ansiLine := "\x1b[36mvery long colored line exceeding width\x1b[0m"
	ansiWrapped := wrapDisplayLine(ansiLine, 8)
	if len(ansiWrapped) != 1 || ansiWrapped[0] != ansiLine {
		t.Fatalf("expected ANSI bypass, got %v", ansiWrapped)
	}
}

func TestPickerStateClamp(t *testing.T) {
	// Empty list resets Selected and Offset.
	empty := PickerState{Selected: 5, Offset: 3, Height: 10}
	empty.Clamp()
	if empty.Selected != 0 || empty.Offset != 0 {
		t.Fatalf("empty Clamp got Selected=%d Offset=%d", empty.Selected, empty.Offset)
	}

	sessions := make([]adapter.SessionRef, 10)
	for i := range sessions {
		sessions[i] = adapter.SessionRef{ID: "s"}
	}

	// Negative Selected & Offset > Selected.
	st := PickerState{Sessions: sessions, Selected: -5, Offset: 4, Height: 6} // visibleRows = 3
	st.Clamp()
	if st.Selected != 0 || st.Offset != 0 {
		t.Fatalf("negative Selected Clamp got Selected=%d Offset=%d", st.Selected, st.Offset)
	}

	// Selected past end advances Offset to keep Selected visible.
	st.Selected = 99
	st.Clamp()
	if st.Selected != 9 || st.Offset != 7 {
		t.Fatalf("past-end Clamp got Selected=%d Offset=%d, want 9/7", st.Selected, st.Offset)
	}

	// Moving Selected above Offset pulls Offset up.
	st.Selected = 2
	st.Clamp()
	if st.Selected != 2 || st.Offset != 2 {
		t.Fatalf("scroll-up Clamp got Selected=%d Offset=%d, want 2/2", st.Selected, st.Offset)
	}

	// Negative Offset clamped to 0, tiny Height clamps visibleRows to 1, default Height<=0 uses 24.
	st.Offset = -3
	st.Selected = 0
	st.Height = 2
	st.Clamp()
	if st.Offset != 0 || st.visibleRows() != 1 {
		t.Fatalf("tiny height Clamp got Offset=%d visible=%d", st.Offset, st.visibleRows())
	}
	st.Height = 0
	if st.visibleRows() != 21 {
		t.Fatalf("default height visibleRows = %d, want 21", st.visibleRows())
	}
}

func TestRenderPickerFrame(t *testing.T) {
	sessions := []adapter.SessionRef{
		{ID: "aaaa11112222", Runtime: "omp", Title: "Fix payment retry", UpdatedAt: "2026-12-14"},
		{ID: "bbbb33334444", Runtime: "codex", Title: "中文会话测试", UpdatedAt: "2026-12-13"},
		{ID: "cccc55556666", Runtime: "claude-code", Preview: "Refactor MCP server"},
		{ID: "dddd77778888", Runtime: "pi", Cwd: "/repo/fallback-cwd"},
	}

	frame := RenderPickerFrame(PickerState{
		Sessions: sessions,
		Selected: 1,
		Width:    72,
		Height:   10,
		Theme:    ui.PlainTheme(),
	})

	if !strings.Contains(frame, "agit sessions (4/4)") {
		t.Fatalf("missing picker header:\n%s", frame)
	}
	if !strings.Contains(frame, ">  2. bbbb3333 [codex] 中文会话测试") {
		t.Fatalf("missing highlighted selected row:\n%s", frame)
	}
	if !strings.Contains(frame, "Enter: select") {
		t.Fatalf("missing footer help:\n%s", frame)
	}

	// ASCII-mode rendering (Unicode: false) and default Width/Theme.
	asciiTheme := &ui.Theme{Unicode: false}
	asciiFrame := RenderPickerFrame(PickerState{
		Sessions: sessions,
		Width:    0,
		Height:   6,
		Theme:    asciiTheme,
	})
	if !strings.Contains(asciiFrame, strings.Repeat("-", 20)) || !strings.Contains(asciiFrame, "Up/Down or j/k") {
		t.Fatalf("expected ASCII rule and footer:\n%s", asciiFrame)
	}

	// Filtering
	filteredFrame := RenderPickerFrame(PickerState{
		Sessions:   sessions,
		Filter:     "mcp",
		FilterMode: true,
		Width:      72,
		Height:     8,
		Theme:      nil, // nil theme defaults to PlainTheme
	})
	if !strings.Contains(filteredFrame, "agit sessions (1/4)  filter: mcp_") {
		t.Fatalf("unexpected filtered header:\n%s", filteredFrame)
	}
	if !strings.Contains(filteredFrame, "cccc5555") {
		t.Fatalf("expected matching session in filtered frame:\n%s", filteredFrame)
	}

	// No match
	emptyFrame := RenderPickerFrame(PickerState{
		Sessions: sessions,
		Filter:   "nonexistent-xyz",
		Width:    72,
		Height:   8,
		Theme:    ui.PlainTheme(),
	})
	if !strings.Contains(emptyFrame, "(no matching sessions)") {
		t.Fatalf("expected empty state message:\n%s", emptyFrame)
	}
}

func TestPickSessionFallback(t *testing.T) {
	sessions := []adapter.SessionRef{
		{ID: "s1", Runtime: "omp", Title: "First"},
		{ID: "s2", Runtime: "codex", Title: "Second"},
	}

	var out bytes.Buffer
	got, err := PickSessionFallback(strings.NewReader("2\n"), &out, sessions)
	if err != nil {
		t.Fatalf("PickSessionFallback valid selection failed: %v", err)
	}
	if got.ID != "s2" {
		t.Fatalf("got session %q, want s2", got.ID)
	}

	// Empty line cancel ("\n").
	_, err = PickSessionFallback(strings.NewReader("\n"), &out, sessions)
	var catErr *exitcode.CategorizedError
	if !errors.As(err, &catErr) || catErr.Code != exitcode.Interactive || !errors.Is(err, ErrCancelled) {
		t.Fatalf("expected exitcode.Interactive/ErrCancelled on empty line, got %v", err)
	}

	// Cancel with q and quit.
	for _, cancelIn := range []string{"q\n", "QUIT\n"} {
		_, err = PickSessionFallback(strings.NewReader(cancelIn), &out, sessions)
		if !errors.As(err, &catErr) || catErr.Code != exitcode.Interactive {
			t.Fatalf("expected exitcode.Interactive on %q, got %v", cancelIn, err)
		}
	}

	// Non-interactive EOF
	_, err = PickSessionFallback(strings.NewReader(""), &out, sessions)
	if !errors.As(err, &catErr) || catErr.Code != exitcode.Interactive {
		t.Fatalf("expected exitcode.Interactive on EOF, got %v", err)
	}

	// Out of range
	_, err = PickSessionFallback(strings.NewReader("99\n"), &out, sessions)
	if !errors.As(err, &catErr) || catErr.Code != exitcode.Usage {
		t.Fatalf("expected exitcode.Usage on out-of-range, got %v", err)
	}

	// Empty list
	_, err = PickSessionFallback(strings.NewReader("1\n"), &out, nil)
	if !errors.As(err, &catErr) || catErr.Code != exitcode.Ref {
		t.Fatalf("expected exitcode.Ref on empty sessions, got %v", err)
	}

	// PickSession with empty list returns exitcode.Ref.
	if _, err := PickSession(nil); !errors.As(err, &catErr) || catErr.Code != exitcode.Ref {
		t.Fatalf("expected exitcode.Ref from PickSession(nil), got %v", err)
	}
}

func TestRenderTranscriptFrameAndFallback(t *testing.T) {
	if got := BuildTranscriptLines(nil, 80, nil); got != nil {
		t.Fatalf("BuildTranscriptLines(nil) = %v, want nil", got)
	}

	sess := &adapter.Session{
		ID:      "sess-view-1",
		Runtime: "omp",
		Title:   "Scrollable Transcript",
		Events: []adapter.Event{
			{Kind: adapter.EventUserPrompt, Text: "Line 1\nLine 2\nLine 3\nLine 4"},
			{Kind: adapter.EventToolUse, Tool: "read"},
			{Kind: adapter.EventAssistantReply, Text: "Reply A\nReply B\nReply C\nReply D"},
		},
	}

	// width <= 0 returns raw unwrapped lines.
	rawLines := BuildTranscriptLines(sess, 0, nil)
	if len(rawLines) < 8 {
		t.Fatalf("expected raw lines, got %d", len(rawLines))
	}

	lines := BuildTranscriptLines(sess, 60, ui.PlainTheme())
	if len(lines) < 8 {
		t.Fatalf("expected multiple transcript lines, got %d", len(lines))
	}

	state := TranscriptViewState{
		Session: sess,
		Lines:   lines,
		Scroll:  -5, // negative scroll clamps to 0
		Width:   60,
		Height:  8, // 5 visible body lines
		Theme:   ui.PlainTheme(),
	}
	topFrame := RenderTranscriptFrame(state)
	if !strings.Contains(topFrame, "Scrollable Transcript [omp]") {
		t.Fatalf("missing viewer header:\n%s", topFrame)
	}
	if !strings.Contains(topFrame, "q: quit") {
		t.Fatalf("missing viewer footer:\n%s", topFrame)
	}

	// ASCII mode + auto BuildTranscriptLines + Session without Title (falls back to ID).
	idOnlySess := &adapter.Session{
		ID:      "id-only-sess",
		Runtime: "codex",
		Events:  []adapter.Event{{Kind: adapter.EventUserPrompt, Text: "hello"}},
	}
	asciiFrame := RenderTranscriptFrame(TranscriptViewState{
		Session: idOnlySess,
		Width:   0,
		Height:  0,
		Theme:   &ui.Theme{Unicode: false},
	})
	if !strings.Contains(asciiFrame, "id-only-sess [codex]") || !strings.Contains(asciiFrame, "Up/Down j/k: scroll") {
		t.Fatalf("unexpected ASCII transcript frame:\n%s", asciiFrame)
	}

	// Scroll to bottom and verify clamping
	state.Scroll = 9999
	bottomFrame := RenderTranscriptFrame(state)
	if !strings.Contains(bottomFrame, "100%)") {
		t.Fatalf("expected 100%% at bottom scroll:\n%s", bottomFrame)
	}
	if !strings.Contains(bottomFrame, "Reply D") {
		t.Fatalf("expected last reply line visible at bottom:\n%s", bottomFrame)
	}

	// Non-interactive plain fallback + nil session guards.
	var buf bytes.Buffer
	if err := ViewSessionPlain(&buf, sess); err != nil {
		t.Fatalf("ViewSessionPlain failed: %v", err)
	}
	if !strings.Contains(buf.String(), "Reply D") {
		t.Fatalf("ViewSessionPlain missing content:\n%s", buf.String())
	}
	var catErr *exitcode.CategorizedError
	if err := ViewSessionPlain(&buf, nil); !errors.As(err, &catErr) || catErr.Code != exitcode.Ref {
		t.Fatalf("expected exitcode.Ref for ViewSessionPlain(nil), got %v", err)
	}
	if err := ViewSession(nil); !errors.As(err, &catErr) || catErr.Code != exitcode.Ref {
		t.Fatalf("expected exitcode.Ref for ViewSession(nil), got %v", err)
	}

	// Non-TTY pipe fallback through runInteractivePicker / runInteractiveViewer when MakeRaw fails.
	inR, inW, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	_, _ = inW.WriteString("1\n")
	_ = inW.Close()
	picked, err := runInteractivePicker(inR, outW, []adapter.SessionRef{{ID: "s1", Runtime: "omp"}})
	_ = inR.Close()
	_ = outW.Close()
	_ = outR.Close()
	if err != nil || picked == nil || picked.ID != "s1" {
		t.Fatalf("runInteractivePicker non-TTY fallback failed: picked=%+v err=%v", picked, err)
	}

	inR2, inW2, _ := os.Pipe()
	outR2, outW2, _ := os.Pipe()
	_ = inW2.Close()
	if err := runInteractiveViewer(inR2, outW2, sess); err != nil {
		t.Fatalf("runInteractiveViewer non-TTY fallback failed: %v", err)
	}
	_ = inR2.Close()
	_ = outW2.Close()
	_ = outR2.Close()

	// AGIT_TUI=0 disables interactive detection
	t.Setenv("AGIT_TUI", "0")
	if isInteractiveTUI(nil, nil) {
		t.Fatal("isInteractiveTUI should be false when AGIT_TUI=0")
	}
	t.Setenv("AGIT_TUI", "")
	if isInteractiveTUI(nil, nil) {
		t.Fatal("isInteractiveTUI(nil, nil) should be false")
	}
}
