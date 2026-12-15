package opencode_test

import (
	"strings"
	"testing"

	"github.com/CeChat/agit-go/internal/adapter"
	"github.com/CeChat/agit-go/internal/adapter/opencode"
)

func TestOpenCodeRoundTripAndInstall(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("XDG_CONFIG_HOME", "")

	a := opencode.New()
	in := &adapter.Session{
		ID:      "oc-sess-1",
		Runtime: "opencode",
		Cwd:     "/repo/oc",
		Title:   "OpenCode test",
		Events: []adapter.Event{
			{Kind: adapter.EventUserPrompt, Text: "Hello OpenCode", Timestamp: "2026-12-14T10:00:00Z"},
			{Kind: adapter.EventAssistantReply, Text: "Hello back", Timestamp: "2026-12-14T10:00:01Z"},
		},
	}

	inst, err := a.Install(in, nil, "omp", "/repo/oc")
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	loc, err := a.Locate("oc-sess-1")
	if err != nil || loc != inst.Path {
		t.Fatalf("Locate = (%q, %v), want %q", loc, err, inst.Path)
	}
	if rc := a.ResumeCommand("oc-sess-1", inst.Path, "/repo/oc", ""); !strings.HasPrefix(rc, "opencode -s ") {
		t.Fatalf("ResumeCommand = %q", rc)
	}
}
