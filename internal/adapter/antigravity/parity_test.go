package antigravity

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CeChat/agit-go/internal/adapter"
)

func TestStepBasedJSONLParser(t *testing.T) {
	raw := strings.Join([]string{
		`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-15T01:00:00Z","content":"<USER_REQUEST>\nFix the parser\n</USER_REQUEST>"}`,
		`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"RUNNING","created_at":"2026-12-15T01:00:01Z","content":"partial draft"}`,
		`{"step_index":2,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-15T01:00:02Z","content":"Inspecting files.","tool_calls":[{"name":"read_file","args":{"path":"steps.go"}}]}`,
		`{"step_index":3,"source":"MODEL","type":"GENERIC","status":"DONE","created_at":"2026-12-15T01:00:03Z","content":"package antigravity"}`,
		`{"step_index":4,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-15T01:00:04Z","content":"<USER_REQUEST>\nAlso check tests\n</USER_REQUEST>"}`,
		`{"step_index":5,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-15T01:00:05Z","content":"All fixed and verified."}`,
	}, "\n") + "\n"

	sess, err := NewCLI().Parse([]byte(raw))
	if err != nil {
		t.Fatalf("Parse steps: %v", err)
	}
	// Expected: UserPrompt, AssistantReply, ToolUse, ToolResult, UserInterjection, AssistantReply, TurnEnd
	if len(sess.Events) != 7 {
		t.Fatalf("expected 7 step events, got %d: %+v", len(sess.Events), sess.Events)
	}
	if sess.Events[0].Kind != adapter.EventUserPrompt || sess.Events[0].Text != "Fix the parser" {
		t.Fatalf("event 0 = %+v", sess.Events[0])
	}
	if sess.Events[2].Kind != adapter.EventToolUse || sess.Events[2].Tool != "read_file" {
		t.Fatalf("event 2 = %+v", sess.Events[2])
	}
	if sess.Events[3].Kind != adapter.EventToolResult || sess.Events[3].Text != "package antigravity" {
		t.Fatalf("event 3 = %+v", sess.Events[3])
	}
	if sess.Events[4].Kind != adapter.EventUserInterjection || sess.Events[4].Text != "Also check tests" {
		t.Fatalf("event 4 = %+v", sess.Events[4])
	}
	if sess.Events[6].Kind != adapter.EventTurnEnd {
		t.Fatalf("event 6 = %+v, want TurnEnd", sess.Events[6])
	}
}

func TestDualRootDisambiguationAndSummaryIndex(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	ideRoot := filepath.Join(home, ".gemini", "antigravity-ide")
	v2Root := filepath.Join(home, ".gemini", "antigravity")

	idOnlyIDE := "11111111-1111-4111-8111-111111111111"
	idOnlyV2 := "22222222-2222-4222-8222-222222222222"
	idBoth := "33333333-3333-4333-8333-333333333333"
	idChild := "44444444-4444-4444-8444-444444444444"

	stepLine := `{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","content":"<USER_REQUEST>\nHello dual root\n</USER_REQUEST>"}` + "\n"
	writeBrain := func(root, id string) string {
		p, ok := TranscriptPathIn(root, id)
		if !ok {
			t.Fatalf("TranscriptPathIn failed for %s", id)
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(stepLine), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}

	pIDE := writeBrain(ideRoot, idOnlyIDE)
	pV2 := writeBrain(v2Root, idOnlyV2)
	writeBrain(ideRoot, idBoth)
	writeBrain(v2Root, idBoth)
	writeBrain(ideRoot, idChild)

	// Populate conversation_summaries.db in ideRoot marking idChild as a child subagent.
	if pyBin, err := exec.LookPath("python3"); err == nil {
		dbPath := filepath.Join(ideRoot, "conversation_summaries.db")
		cmd := exec.Command(pyBin, "-c", `
import sqlite3, sys
c = sqlite3.connect(sys.argv[1])
c.execute("CREATE TABLE conversation_summaries (conversation_id TEXT, workspace_uris TEXT, title TEXT, parent_conversation_id TEXT, last_modified_time INTEGER)")
c.execute("INSERT INTO conversation_summaries VALUES (?, ?, ?, '', 100)", (sys.argv[2], '["file:///repo/ide"]', 'IDE Summary Title'))
c.execute("INSERT INTO conversation_summaries VALUES (?, ?, ?, ?, 101)", (sys.argv[3], '["file:///repo/ide"]', 'Child', sys.argv[2]))
c.commit()
c.close()
`, dbPath, idOnlyIDE, idChild)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("create summaries db: %v\n%s", err, string(out))
		}
	}

	ide := NewIDE()
	if got, err := ide.Locate(idOnlyIDE); err != nil || got != pIDE {
		t.Fatalf("Locate(idOnlyIDE) = (%q, %v), want %q", got, err, pIDE)
	}
	if got, err := ide.Locate(idOnlyV2); err != nil || got != pV2 {
		t.Fatalf("Locate(idOnlyV2) = (%q, %v), want %q", got, err, pV2)
	}
	// Ambiguous UUID present in BOTH roots must fail closed with ErrAmbiguousRoot.
	if _, err := ide.Locate(idBoth); !errors.Is(err, ErrAmbiguousRoot) {
		t.Fatalf("Locate(idBoth) err = %v, want ErrAmbiguousRoot", err)
	}

	refs, err := ide.Discover()
	if err != nil {
		t.Fatalf("IDE Discover: %v", err)
	}
	for _, r := range refs {
		if r.ID == idChild {
			t.Fatalf("child subagent %s should be excluded by conversation_summaries.db", idChild)
		}
		if r.ID == idOnlyIDE && r.Cwd != "/repo/ide" {
			t.Fatalf("expected Cwd /repo/ide from workspace_uris, got %q", r.Cwd)
		}
	}
}
