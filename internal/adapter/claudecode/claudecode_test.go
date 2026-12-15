package claudecode_test

import (
	"strings"
	"testing"

	"github.com/CeChat/agit-go/internal/adapter"
	"github.com/CeChat/agit-go/internal/adapter/claudecode"
)

func TestClaudeCodeRoundTripAndInstall(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")

	a := claudecode.New()
	in := &adapter.Session{
		ID:      "cc-sess-123",
		Runtime: "claude-code",
		Cwd:     "/work/proj",
		Title:   "Fix auth",
		Model:   "claude-sonnet-4-5",
		Events: []adapter.Event{
			{Kind: adapter.EventUserPrompt, Text: "Fix token refresh", Timestamp: "2026-12-14T10:00:00Z"},
			{Kind: adapter.EventFileEdit, Tool: "Edit", Text: `{"file_path":"auth.go"}`, Paths: []string{"auth.go"}, Timestamp: "2026-12-14T10:00:01Z"},
			{Kind: adapter.EventToolResult, Tool: "Edit", Text: "updated auth.go", Timestamp: "2026-12-14T10:00:02Z"},
			{Kind: adapter.EventAssistantReply, Text: "Fixed token refresh.", Timestamp: "2026-12-14T10:00:03Z"},
			{Kind: adapter.EventCompactSummary, Text: "Auth summary", Timestamp: "2026-12-14T10:00:04Z"},
		},
	}

	raw, err := a.Render(in)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	parsed, err := a.Parse(raw)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if parsed.ID != in.ID || parsed.Title != in.Title || parsed.Cwd != in.Cwd {
		t.Fatalf("metadata mismatch: %+v", parsed)
	}
	if len(parsed.Events) != 5 {
		t.Fatalf("events = %d, want 5", len(parsed.Events))
	}

	inst, err := a.Install(in, nil, "omp", "/work/proj")
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	loc, err := a.Locate("cc-sess-123")
	if err != nil || loc != inst.Path {
		t.Fatalf("Locate = (%q, %v), want %q", loc, err, inst.Path)
	}

	rc := a.ResumeCommand("cc-sess-123", inst.Path, "/work/proj", "run tests")
	if !strings.HasPrefix(rc, "claude --resume ") || !strings.Contains(rc, "run tests") {
		t.Fatalf("ResumeCommand = %q", rc)
	}
}
