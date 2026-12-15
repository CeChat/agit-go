package all_test

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/CeChat/agit-go/internal/adapter"
	"github.com/CeChat/agit-go/internal/adapter/all"
)

func TestRegisterAll16RuntimesUniqueResolution(t *testing.T) {
	all.RegisterAll()

	regs := adapter.All()
	if len(regs) != 16 {
		t.Fatalf("registered count = %d, want 16", len(regs))
	}

	expectedIDs := []string{
		"omp",
		"pi",
		"claude-code",
		"codex",
		"opencode",
		"gemini-cli",
		"antigravity-cli",
		"antigravity-ide",
		"cursor",
		"claude-desktop",
		"hermes",
		"openclaw",
		"workbuddy",
		"doubao-work",
		"trae",
		"trae-cn",
	}
	regMap := make(map[string]adapter.RuntimeRegistration, len(regs))
	for _, r := range regs {
		regMap[r.ID] = r
	}
	for _, id := range expectedIDs {
		if _, ok := regMap[id]; !ok {
			t.Fatalf("expected runtime %q not registered", id)
		}
	}

	seenNames := make(map[string]string)
	for _, r := range regs {
		inst := r.Create()
		if inst.ID() != r.ID {
			t.Fatalf("adapter ID mismatch: reg=%q inst=%q", r.ID, inst.ID())
		}
		if inst.Label() != r.Label {
			t.Fatalf("adapter Label mismatch for %q: reg=%q inst=%q", r.ID, r.Label, inst.Label())
		}
		allNames := append([]string{r.ID}, r.Aliases...)
		for _, name := range allNames {
			if prev, dup := seenNames[name]; dup {
				t.Fatalf("duplicate runtime name/alias %q across %q and %q", name, prev, r.ID)
			}
			seenNames[name] = r.ID

			norm, err := adapter.Normalize(name)
			if err != nil {
				t.Fatalf("Normalize(%q): %v", name, err)
			}
			if norm != r.ID {
				t.Fatalf("Normalize(%q) = %q, want %q", name, norm, r.ID)
			}
			got, err := adapter.Get(name)
			if err != nil {
				t.Fatalf("Get(%q): %v", name, err)
			}
			if got.ID() != r.ID {
				t.Fatalf("Get(%q).ID() = %q, want %q", name, got.ID(), r.ID)
			}
			if lbl := adapter.RuntimeLabel(name); lbl != r.Label {
				t.Fatalf("RuntimeLabel(%q) = %q, want %q", name, lbl, r.Label)
			}
		}
	}

	// Verify unknown runtime fails cleanly.
	if _, err := adapter.Get("nonexistent-runtime"); err == nil {
		t.Fatalf("expected error for unknown runtime")
	}
}

func TestAllAdaptersRoundTripRenderAndParse(t *testing.T) {
	all.RegisterAll()

	sample := &adapter.Session{
		ID:      "shared-sess-1",
		Runtime: "omp",
		Cwd:     "/workspace/project",
		Title:   "Cross-runtime handoff",
		Events: []adapter.Event{
			{Kind: adapter.EventUserPrompt, Text: "Review the diff", Timestamp: "2026-12-14T15:00:00Z"},
			{Kind: adapter.EventAssistantReply, Text: "Everything looks good.", Timestamp: "2026-12-14T15:00:01Z"},
		},
	}

	for _, r := range adapter.All() {
		a := r.Create()
		raw, err := a.Render(sample)
		if err != nil {
			t.Fatalf("%s Render: %v", r.ID, err)
		}
		parsed, err := a.Parse(raw)
		if err != nil {
			t.Fatalf("%s Parse: %v", r.ID, err)
		}
		if parsed.ID != sample.ID {
			t.Fatalf("%s round-trip ID = %q, want %q", r.ID, parsed.ID, sample.ID)
		}
		if parsed.Runtime != r.ID {
			t.Fatalf("%s parsed.Runtime = %q, want %q", r.ID, parsed.Runtime, r.ID)
		}
		if len(parsed.Events) < 2 {
			t.Fatalf("%s round-trip events = %d, want >= 2", r.ID, len(parsed.Events))
		}
	}
}

func TestResumeCommandsShellSafe(t *testing.T) {
	all.RegisterAll()

	evilID := "sess'$(false)"
	evilPrompt := "It's $HOME `false`"
	for _, rt := range []string{"omp", "pi", "claude-code", "codex", "opencode", "gemini-cli", "antigravity-cli"} {
		a, err := adapter.Get(rt)
		if err != nil {
			t.Fatalf("Get(%q): %v", rt, err)
		}
		cmd := a.ResumeCommand(evilID, "/tmp/dir with spaces/"+evilID+".jsonl", "/workspace", evilPrompt)
		if cmd == "" {
			t.Fatalf("%s returned empty ResumeCommand", rt)
		}
		out, err := exec.Command("sh", "-c", "set -- "+cmd+`; printf '%s\0' "$@"`).Output()
		if err != nil {
			t.Fatalf("%s shell parse failed for %q: %v", rt, cmd, err)
		}
		args := strings.Split(string(out), "\x00")
		foundPrompt := false
		for _, arg := range args {
			if arg == evilPrompt {
				foundPrompt = true
			}
		}
		if !foundPrompt {
			t.Fatalf("%s prompt did not survive shell quoting: args=%q", rt, args)
		}
	}
}
