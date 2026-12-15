package codex_test

import (
	"strings"
	"testing"

	"github.com/CeChat/agit-go/internal/adapter"
	"github.com/CeChat/agit-go/internal/adapter/codex"
)

func TestCodexRoundTripAndEventMsg(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", "")

	a := codex.New()
	in := &adapter.Session{
		ID:      "cx-sess-99",
		Runtime: "codex",
		Cwd:     "/repo/codex-demo",
		Events: []adapter.Event{
			{Kind: adapter.EventUserPrompt, Text: "List files", Timestamp: "2026-12-14T10:00:00Z"},
			{Kind: adapter.EventToolUse, Tool: "shell", Text: `{"cmd":"ls"}`, Timestamp: "2026-12-14T10:00:01Z"},
			{Kind: adapter.EventToolResult, Tool: "shell", Text: "main.go", Timestamp: "2026-12-14T10:00:02Z"},
			{Kind: adapter.EventAssistantReply, Text: "Found main.go.", Timestamp: "2026-12-14T10:00:03Z"},
			{Kind: adapter.EventTurnEnd, Timestamp: "2026-12-14T10:00:04Z"},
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
	if parsed.ID != in.ID || parsed.Cwd != in.Cwd || len(parsed.Events) != 5 {
		t.Fatalf("round-trip mismatch: %+v", parsed)
	}

	// Test event_msg parsing as well
	eventStream := strings.Join([]string{
		`{"timestamp":"2026-12-14T10:00:00Z","type":"session_meta","payload":{"id":"cx-ev-1","cwd":"/tmp"}}`,
		`{"timestamp":"2026-12-14T10:00:01Z","type":"event_msg","payload":{"type":"user_message","message":"Hi"}}`,
		`{"timestamp":"2026-12-14T10:00:02Z","type":"event_msg","payload":{"type":"agent_message","message":"Hello"}}`,
	}, "\n") + "\n"
	evSess, err := a.Parse([]byte(eventStream))
	if err != nil || evSess.ID != "cx-ev-1" || len(evSess.Events) != 2 {
		t.Fatalf("event_msg parse failed: %+v, err=%v", evSess, err)
	}

	inst, err := a.Install(in, nil, "omp", "/repo/codex-demo")
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	loc, err := a.Locate("cx-sess-99")
	if err != nil || loc != inst.Path {
		t.Fatalf("Locate = (%q, %v), want %q", loc, err, inst.Path)
	}
	rc := a.ResumeCommand("cx-sess-99", inst.Path, "/repo/codex-demo", "continue")
	if !strings.HasPrefix(rc, "codex resume ") || !strings.Contains(rc, "continue") {
		t.Fatalf("ResumeCommand = %q", rc)
	}
}
