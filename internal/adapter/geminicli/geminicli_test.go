package geminicli_test

import (
	"strings"
	"testing"

	"github.com/CeChat/agit-go/internal/adapter"
	"github.com/CeChat/agit-go/internal/adapter/geminicli"
)

func TestGeminiCLIRoundTripAndInstall(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GEMINI_HOME", "")

	a := geminicli.New()
	in := &adapter.Session{
		ID:      "gem-sess-1",
		Runtime: "gemini-cli",
		Cwd:     "/repo/gem",
		Title:   "Gemini CLI test",
		Events: []adapter.Event{
			{Kind: adapter.EventUserPrompt, Text: "Explain Go interfaces", Timestamp: "2026-12-14T10:00:00Z"},
			{Kind: adapter.EventAssistantReply, Text: "Interfaces are satisfied implicitly.", Timestamp: "2026-12-14T10:00:01Z"},
		},
	}

	inst, err := a.Install(in, nil, "omp", "/repo/gem")
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	loc, err := a.Locate("gem-sess-1")
	if err != nil || loc != inst.Path {
		t.Fatalf("Locate = (%q, %v), want %q", loc, err, inst.Path)
	}
	if rc := a.ResumeCommand("gem-sess-1", inst.Path, "/repo/gem", "more"); !strings.HasPrefix(rc, "gemini --resume ") {
		t.Fatalf("ResumeCommand = %q", rc)
	}
}
