package pi_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/CeChat/agit-go/internal/adapter"
	"github.com/CeChat/agit-go/internal/adapter/pi"
)

func TestPiRoundTripAndInstall(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PI_CODING_AGENT_DIR", "")
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", "")

	a := pi.New()
	in := &adapter.Session{
		ID:      "pi-sess-1",
		Runtime: "pi",
		Cwd:     "/repo/demo",
		Title:   "Pi Session",
		Events: []adapter.Event{
			{Kind: adapter.EventUserPrompt, Text: "Explain tree sessions", Timestamp: "2026-12-14T12:00:00Z"},
			{Kind: adapter.EventAssistantReply, Text: "Pi uses a v3 id/parentId JSONL tree.", Timestamp: "2026-12-14T12:00:01Z"},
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
	if parsed.ID != in.ID || parsed.Title != in.Title || len(parsed.Events) != 2 {
		t.Fatalf("round-trip mismatch: %+v", parsed)
	}

	inst, err := a.Install(in, nil, "omp", "/repo/demo")
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	located, err := a.Locate("pi-sess-1")
	if err != nil || located != inst.Path {
		t.Fatalf("Locate = (%q, %v), want %q", located, err, inst.Path)
	}
	rc := a.ResumeCommand("pi-sess-1", inst.Path, "/repo/demo", "next step")
	if !strings.HasPrefix(rc, "pi --session ") || !strings.Contains(rc, "next step") {
		t.Fatalf("unexpected ResumeCommand: %q", rc)
	}
	sd, err := a.SkillDir()
	if err != nil || !strings.HasSuffix(sd, filepath.Join(".pi", "agent", "skills", "agit")) {
		t.Fatalf("SkillDir = (%q, %v)", sd, err)
	}
}
