package all_test

import (
	"os/exec"
	"path/filepath"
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
	for _, rt := range []string{
		"omp", "pi", "claude-code", "codex", "opencode", "gemini-cli", "antigravity-cli",
		"hermes", "openclaw", "workbuddy",
	} {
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

func TestAllAdaptersCrossAdapterContract(t *testing.T) {
	all.RegisterAll()

	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("OMP_PROFILE", "")
	t.Setenv("OMP_SESSION_DIR", "")
	t.Setenv("PI_CODING_AGENT_DIR", "")
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", "")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", "")
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("GEMINI_HOME", "")

	for _, r := range adapter.All() {
		t.Run(r.ID, func(t *testing.T) {
			a := r.Create()

			// 1. Install(nil, nil, ...) must return an error and never panic.
			if _, err := a.Install(nil, nil, "other", "/workspace"); err == nil {
				t.Fatalf("%s: Install(nil, nil, ...) returned nil error", r.ID)
			}

			// 2. Install(nil, raw, "other", cwd) must never panic.
			raw := []byte(`{"type":"user","content":"hello"}` + "\n")
			func() {
				defer func() {
					if rec := recover(); rec != nil {
						t.Fatalf("%s: Install(nil, raw, \"other\", cwd) panicked: %v", r.ID, rec)
					}
				}()
				_, _ = a.Install(nil, raw, "other", "/workspace")
			}()

			// 3. Install with "../../escape" sessionID must keep output strictly inside target dir (within home).
			escapeSess := &adapter.Session{
				ID:      "../../escape",
				Runtime: "other",
				Cwd:     "/workspace",
				Events: []adapter.Event{
					{Kind: adapter.EventUserPrompt, Text: "hi"},
				},
			}
			inst, err := a.Install(escapeSess, nil, "other", "/workspace")
			if err != nil {
				t.Fatalf("%s: Install(../../escape): %v", r.ID, err)
			}
			cleanPath := filepath.Clean(inst.Path)
			rel, err := filepath.Rel(home, cleanPath)
			if err != nil || strings.HasPrefix(rel, "..") {
				t.Fatalf("%s: path traversal escaped home: path=%q home=%q rel=%q", r.ID, cleanPath, home, rel)
			}
			// Also ensure it did not escape its parent sessions directory into home root.
			if filepath.Dir(cleanPath) == home {
				t.Fatalf("%s: path traversal escaped into home root: %q", r.ID, cleanPath)
			}

			// 4. RecordClass on valid & malformed/nil records must never panic and return a valid class.
			records := []map[string]any{
				{"type": "user", "content": "hi"},
				{"type": "session", "id": "s1"},
				{"type": "usage", "tokens": 42},
				{"type": 12345, "payload": "malformed"},
				{},
				nil,
			}
			for _, rec := range records {
				cls := a.RecordClass(rec)
				switch cls {
				case adapter.RecordContent, adapter.RecordMetadata, adapter.RecordUnknown:
				default:
					t.Fatalf("%s: invalid RecordClass %q for %v", r.ID, cls, rec)
				}
			}
		})
	}
}
