package tui

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/CeChat/agit-go/internal/adapter"
	"github.com/CeChat/agit-go/internal/exitcode"
	"github.com/CeChat/agit-go/internal/ui"
)

func TestParseKey(t *testing.T) {
	cases := []struct {
		in   []byte
		want Key
	}{
		{[]byte{0x03}, Key{Kind: KeyCtrlC}},
		{[]byte{'\r'}, Key{Kind: KeyEnter}},
		{[]byte{'\n'}, Key{Kind: KeyEnter}},
		{[]byte{0x7f}, Key{Kind: KeyBackspace}},
		{[]byte{0x1b}, Key{Kind: KeyEscape}},
		{[]byte("\x1b[A"), Key{Kind: KeyUp}},
		{[]byte("\x1b[B"), Key{Kind: KeyDown}},
		{[]byte("\x1b[5~"), Key{Kind: KeyPageUp}},
		{[]byte("\x1b[6~"), Key{Kind: KeyPageDown}},
		{[]byte("\x1b[H"), Key{Kind: KeyHome}},
		{[]byte("\x1b[F"), Key{Kind: KeyEnd}},
		{[]byte("j"), Key{Kind: KeyRune, Rune: 'j'}},
		{[]byte("中"), Key{Kind: KeyRune, Rune: '中'}},
	}
	for _, tc := range cases {
		got := ParseKey(tc.in)
		if got != tc.want {
			t.Errorf("ParseKey(%x) = %+v, want %+v", tc.in, got, tc.want)
		}
	}
}

func TestRenderPickerFrame(t *testing.T) {
	sessions := []adapter.SessionRef{
		{ID: "aaaa11112222", Runtime: "omp", Title: "Fix payment retry", UpdatedAt: "2026-12-14"},
		{ID: "bbbb33334444", Runtime: "codex", Title: "中文会话测试", UpdatedAt: "2026-12-13"},
		{ID: "cccc55556666", Runtime: "claude-code", Preview: "Refactor MCP server"},
	}

	frame := RenderPickerFrame(PickerState{
		Sessions: sessions,
		Selected: 1,
		Width:    72,
		Height:   10,
		Theme:    ui.PlainTheme(),
	})

	if !strings.Contains(frame, "agit sessions (3/3)") {
		t.Fatalf("missing picker header:\n%s", frame)
	}
	if !strings.Contains(frame, ">  2. bbbb3333 [codex] 中文会话测试") {
		t.Fatalf("missing highlighted selected row:\n%s", frame)
	}
	if !strings.Contains(frame, "Enter: select") {
		t.Fatalf("missing footer help:\n%s", frame)
	}

	// Filtering
	filteredFrame := RenderPickerFrame(PickerState{
		Sessions:   sessions,
		Filter:     "mcp",
		FilterMode: true,
		Width:      72,
		Height:     8,
		Theme:      ui.PlainTheme(),
	})
	if !strings.Contains(filteredFrame, "agit sessions (1/3)  filter: mcp_") {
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

	// Cancel with q
	_, err = PickSessionFallback(strings.NewReader("q\n"), &out, sessions)
	var catErr *exitcode.CategorizedError
	if !errors.As(err, &catErr) || catErr.Code != exitcode.Interactive {
		t.Fatalf("expected exitcode.Interactive on cancel, got %v", err)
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
}

func TestRenderTranscriptFrameAndFallback(t *testing.T) {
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

	lines := BuildTranscriptLines(sess, 60, ui.PlainTheme())
	if len(lines) < 8 {
		t.Fatalf("expected multiple transcript lines, got %d", len(lines))
	}

	state := TranscriptViewState{
		Session: sess,
		Lines:   lines,
		Scroll:  0,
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

	// Scroll to bottom and verify clamping
	state.Scroll = 9999
	bottomFrame := RenderTranscriptFrame(state)
	if !strings.Contains(bottomFrame, "100%)") {
		t.Fatalf("expected 100%% at bottom scroll:\n%s", bottomFrame)
	}
	if !strings.Contains(bottomFrame, "Reply D") {
		t.Fatalf("expected last reply line visible at bottom:\n%s", bottomFrame)
	}

	// Non-interactive plain fallback
	var buf bytes.Buffer
	if err := ViewSessionPlain(&buf, sess); err != nil {
		t.Fatalf("ViewSessionPlain failed: %v", err)
	}
	if !strings.Contains(buf.String(), "Reply D") {
		t.Fatalf("ViewSessionPlain missing content:\n%s", buf.String())
	}

	// AGIT_TUI=0 disables interactive detection
	t.Setenv("AGIT_TUI", "0")
	if isInteractiveTUI(nil, nil) {
		t.Fatal("isInteractiveTUI should be false when AGIT_TUI=0")
	}
}
