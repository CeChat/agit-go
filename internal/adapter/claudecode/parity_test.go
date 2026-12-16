package claudecode

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CeChat/agit-go/internal/adapter"
)

func TestSidechainAndAgentSubagentFiltering(t *testing.T) {
	cfgDir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", cfgDir)

	projDir := filepath.Join(cfgDir, "projects", "-workspace-demo")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. Normal user session with an embedded isSidechain/isMeta line and ai-title.
	normalJSONL := strings.Join([]string{
		`{"type":"user","isSidechain":false,"sessionId":"sess-main-1","cwd":"/workspace/demo","message":{"role":"user","content":"Implement feature"}}`,
		`{"type":"assistant","isSidechain":true,"sessionId":"sess-main-1","message":{"role":"assistant","content":"Hidden sidechain message"}}`,
		`{"type":"user","isMeta":true,"sessionId":"sess-main-1","message":{"role":"user","content":"Hidden meta prompt"}}`,
		`{"type":"ai-title","sessionId":"sess-main-1","aiTitle":"Feature Implementation"}`,
		`{"type":"assistant","isSidechain":false,"sessionId":"sess-main-1","message":{"role":"assistant","content":"Done."}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(projDir, "sess-main-1.jsonl"), []byte(normalJSONL), 0o644); err != nil {
		t.Fatal(err)
	}

	// 2. Legacy agent-* subagent file -> must be excluded from Discover.
	agentJSONL := `{"type":"user","isSidechain":false,"sessionId":"agent-sub-1","cwd":"/workspace/demo","message":{"role":"user","content":"Subagent work"}}` + "\n"
	if err := os.WriteFile(filepath.Join(projDir, "agent-sub-1.jsonl"), []byte(agentJSONL), 0o644); err != nil {
		t.Fatal(err)
	}

	// 3. Sidechain session file (isSidechain: true) -> must be excluded from Discover.
	sidechainJSONL := `{"type":"user","isSidechain":true,"sessionId":"sess-side-1","cwd":"/workspace/demo","message":{"role":"user","content":"Sidechain only"}}` + "\n"
	if err := os.WriteFile(filepath.Join(projDir, "sess-side-1.jsonl"), []byte(sidechainJSONL), 0o644); err != nil {
		t.Fatal(err)
	}

	a := New()
	refs, err := a.Discover()
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if len(refs) != 1 || refs[0].ID != "sess-main-1" || refs[0].Title != "Feature Implementation" {
		t.Fatalf("Discover = %+v, want only sess-main-1 with ai-title", refs)
	}

	sess, err := a.Parse([]byte(normalJSONL))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if sess.Title != "Feature Implementation" {
		t.Fatalf("Title = %q, want Feature Implementation", sess.Title)
	}
	if len(sess.Events) != 2 {
		t.Fatalf("expected 2 non-sidechain/non-meta events, got %d: %+v", len(sess.Events), sess.Events)
	}
	if sess.Events[0].Kind != adapter.EventUserPrompt || sess.Events[1].Kind != adapter.EventAssistantReply {
		t.Fatalf("unexpected events: %+v", sess.Events)
	}
}

func TestAppendSystemPromptCommands(t *testing.T) {
	a := New()
	if got := a.StartCommandWith("/work", ""); got != "claude" {
		t.Fatalf("StartCommandWith empty = %q", got)
	}
	if got := a.StartCommandWith("/work", "Use Go's stdlib"); got != `claude --append-system-prompt 'Use Go'\''s stdlib'` {
		t.Fatalf("StartCommandWith = %q", got)
	}
	if got := a.ResumeCommandWithSystem("s1", "", "/work", "continue", "ctx rule"); got != `claude --resume 's1' --append-system-prompt 'ctx rule' 'continue'` {
		t.Fatalf("ResumeCommandWithSystem = %q", got)
	}
	if got := a.ResumeCommandWithSystem("", "", "/work", "continue", "ctx rule"); got != "" {
		t.Fatalf("ResumeCommandWithSystem empty id = %q", got)
	}
}
