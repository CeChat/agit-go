package ui

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/CeChat/agit-go/internal/adapter"
)

func TestColorEnabledMatrix(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	defer r.Close()
	defer w.Close()

	// 1. NO_COLOR="" (present but empty) still disables color per no-color.org / LookupEnv.
	t.Setenv("NO_COLOR", "")
	if ColorEnabled(w) {
		t.Fatal("expected ColorEnabled=false when NO_COLOR is set to empty string")
	}

	// 2. NO_COLOR="1" disables color.
	t.Setenv("NO_COLOR", "1")
	if ColorEnabled(w) {
		t.Fatal("expected ColorEnabled=false when NO_COLOR=1")
	}

	// 3. NO_COLOR unset + TERM="dumb" on non-TTY pipe -> falls through to IsTTY(f) == false.
	if err := os.Unsetenv("NO_COLOR"); err != nil {
		t.Fatalf("unsetenv NO_COLOR: %v", err)
	}
	t.Setenv("TERM", "dumb")
	if ColorEnabled(w) {
		t.Fatal("expected ColorEnabled=false for non-TTY pipe with TERM=dumb")
	}

	// 4. NO_COLOR unset + FORCE_COLOR="1" on non-TTY pipe -> ColorEnabled follows IsTTY(f).
	t.Setenv("FORCE_COLOR", "1")
	if ColorEnabled(w) != IsTTY(w) {
		t.Fatalf("ColorEnabled(pipe) = %v, want IsTTY(pipe) = %v", ColorEnabled(w), IsTTY(w))
	}
	if ColorEnabled(nil) {
		t.Fatal("expected ColorEnabled(nil) = false")
	}
}

type failingReader struct {
	err error
}

func (f failingReader) Read([]byte) (int, error) {
	return 0, f.err
}

func TestPromptConfirmReadError(t *testing.T) {
	var out bytes.Buffer
	gotTrue := Confirm(failingReader{err: errors.New("io failure")}, &out, "Proceed?", true)
	if !gotTrue {
		t.Fatal("expected Confirm to return defaultYes=true on non-EOF read error")
	}
	gotFalse := Confirm(failingReader{err: errors.New("io failure")}, &out, "Proceed?", false)
	if gotFalse {
		t.Fatal("expected Confirm to return defaultYes=false on non-EOF read error")
	}
}

func TestTableAndTranscriptRemainingBranches(t *testing.T) {
	// TruncateWidth edge cases (maxWidth <= 0, maxWidth == 1 for ASCII & wide CJK).
	if got := TruncateWidth("hello", 0); got != "" {
		t.Fatalf("TruncateWidth(0) = %q, want empty", got)
	}
	if got := TruncateWidth("hello", 1); got != "h" {
		t.Fatalf("TruncateWidth('hello', 1) = %q, want 'h'", got)
	}
	if got := TruncateWidth("日本語", 1); got != "." {
		t.Fatalf("TruncateWidth('日本語', 1) = %q, want '.'", got)
	}

	// KeyValues with nil theme.
	kv := KeyValues(nil, [][2]string{{"k", "v"}})
	if !strings.Contains(kv, "k  v") {
		t.Fatalf("unexpected KeyValues output: %q", kv)
	}

	// RenderTranscript with nil Theme and empty Title (falls back to ID).
	sess := &adapter.Session{
		ID:      "sess-fallback-id",
		Runtime: "omp",
		Events: []adapter.Event{
			{Kind: adapter.EventUserPrompt, Text: "Hello"},
			{Kind: adapter.EventUserInterjection, Text: "   "},
			{Kind: adapter.EventAssistantReply, Text: "\n\t"},
			{Kind: adapter.EventAssistantReply, Text: "World"},
		},
	}
	var buf bytes.Buffer
	if err := RenderTranscript(&buf, sess, TranscriptOptions{
		Theme:      nil,
		ShowHeader: true,
	}); err != nil {
		t.Fatalf("RenderTranscript failed: %v", err)
	}
	rendered := buf.String()
	if !strings.Contains(rendered, "sess-fallback-id") {
		t.Fatalf("expected session ID fallback title, got %q", rendered)
	}

	// ExportMarkdown skips empty/whitespace interjection and assistant reply events.
	md := ExportMarkdown(sess)
	if strings.Contains(md, "## User (mid-turn)") {
		t.Fatalf("expected empty interjection to be skipped in Markdown, got %q", md)
	}
	if strings.Count(md, "## Assistant") != 1 {
		t.Fatalf("expected exactly 1 Assistant section (empty one skipped), got %q", md)
	}
}
