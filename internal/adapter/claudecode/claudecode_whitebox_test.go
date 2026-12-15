package claudecode

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CeChat/agit-go/internal/adapter"
)

func TestClaudeCodeMetadataEnvAndHelpers(t *testing.T) {
	reg := Registration()
	a := reg.Create()
	if reg.ID != RuntimeID || a.ID() != RuntimeID || a.Label() != RuntimeLabel {
		t.Fatalf("metadata mismatch: %+v", reg)
	}
	if len(a.Aliases()) != 2 {
		t.Fatalf("aliases = %v", a.Aliases())
	}
	caps := a.Capabilities()
	if !caps.CanDiscover || !caps.CanParse || !caps.CanRender || !caps.CanLaunch || !caps.CanSetup {
		t.Fatalf("capabilities = %+v", caps)
	}
	if a.StartCommand("/tmp") != "claude" {
		t.Fatalf("StartCommand = %q", a.StartCommand("/tmp"))
	}
	if a.ResumeCommand("", "", "", "") != "" {
		t.Fatalf("expected empty ResumeCommand")
	}
	if EncodeCwd("") != "-default" {
		t.Fatalf("EncodeCwd(\"\") = %q, want -default", EncodeCwd(""))
	}

	cfgDir := filepath.Join(t.TempDir(), "claude-cfg")
	t.Setenv("CLAUDE_CONFIG_DIR", cfgDir)
	if c, err := ConfigDir(); err != nil || c != cfgDir {
		t.Fatalf("ConfigDir = (%q, %v)", c, err)
	}
	if sd, err := a.SkillDir(); err != nil || sd != filepath.Join(cfgDir, "skills", "agit") {
		t.Fatalf("SkillDir = (%q, %v)", sd, err)
	}

	// Helpers
	if extractText([]any{map[string]any{"type": "text", "text": "a"}, map[string]any{"type": "text", "text": "b"}}) != "a\nb" {
		t.Fatalf("extractText array failed")
	}
	if extractText(123) != "" {
		t.Fatalf("extractText default failed")
	}
	if extractPaths("not-a-map") != nil {
		t.Fatalf("extractPaths non-map failed")
	}
	if isEditTool("Bash") || !isEditTool("Write") || !isEditTool("NotebookEdit") {
		t.Fatalf("isEditTool failed")
	}
	if got := truncateRunes("你好世界测试字符串", 5); got != "你好世界…" {
		t.Fatalf("truncateRunes CJK = %q", got)
	}
	if firstNonEmpty("", " ") != "" {
		t.Fatalf("firstNonEmpty failed")
	}
	if sanitizeFilenameID("") != "session" || sanitizeFilenameID("..") != "-" {
		t.Fatalf("sanitizeFilenameID failed")
	}
}

func TestClaudeCodeParseBlocksSystemAndMalformed(t *testing.T) {
	a := New()

	jsonl := strings.Join([]string{
		`malformed json line`,
		``,
		`{"type":"user","sessionId":"cc-parse-1","cwd":"/work/cc","timestamp":"2026-12-14T10:00:00Z","message":{"role":"user","content":["skip",{"type":"text","text":"User block"},{"type":"tool_result","tool_use_id":"t1","content":[{"type":"text","text":"tool output"}]}]}}`,
		`{"type":"assistant","timestamp":"2026-12-14T10:00:01Z","message":{"role":"assistant","model":"claude-opus-4","content":"Assistant string reply"}}`,
		`{"type":"assistant","timestamp":"2026-12-14T10:00:02Z","message":{"role":"assistant","content":["skip",{"type":"tool_use","name":"Bash","input":{"command":"ls"}}]}}`,
		`{"type":"system","subtype":"compact_boundary","content":"Compacted before this point","timestamp":"2026-12-14T10:00:03Z"}`,
		`{"type":"system","subtype":"turn_duration","timestamp":"2026-12-14T10:00:04Z"}`,
	}, "\n") + "\n"

	sess, err := a.Parse([]byte(jsonl))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if sess.ID != "cc-parse-1" || sess.Cwd != "/work/cc" || sess.Model != "claude-opus-4" {
		t.Fatalf("metadata mismatch: %+v", sess)
	}
	if len(sess.Events) != 6 {
		t.Fatalf("events = %d, want 6: %+v", len(sess.Events), sess.Events)
	}
	if sess.Events[0].Kind != adapter.EventUserPrompt || sess.Events[0].Text != "User block" {
		t.Fatalf("event[0] = %+v", sess.Events[0])
	}
	if sess.Events[1].Kind != adapter.EventToolResult || sess.Events[1].Tool != "t1" || sess.Events[1].Text != "tool output" {
		t.Fatalf("event[1] = %+v", sess.Events[1])
	}
	if sess.Events[2].Kind != adapter.EventAssistantReply || sess.Events[2].Text != "Assistant string reply" {
		t.Fatalf("event[2] = %+v", sess.Events[2])
	}
	if sess.Events[3].Kind != adapter.EventToolUse || sess.Events[3].Tool != "Bash" {
		t.Fatalf("event[3] = %+v", sess.Events[3])
	}
	if sess.Events[4].Kind != adapter.EventCompactFiltered || sess.Events[4].Text != "Compacted before this point" {
		t.Fatalf("event[4] = %+v", sess.Events[4])
	}
	if sess.Events[5].Kind != adapter.EventTurnEnd {
		t.Fatalf("event[5] = %+v", sess.Events[5])
	}
}

func TestClaudeCodeRenderRecordClassDiscoverAndInstallSafety(t *testing.T) {
	cfgDir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", cfgDir)

	a := New()
	if _, err := a.Render(nil); err == nil {
		t.Fatalf("expected error on Render(nil)")
	}

	// Render with non-JSON tool input, empty ID, orphan tool result
	raw, err := a.Render(&adapter.Session{
		Cwd: "/repo",
		Events: []adapter.Event{
			{Kind: adapter.EventToolResult, Text: "orphan result"},
			{Kind: adapter.EventToolUse, Tool: "Bash", Text: "not-json-input"},
			{Kind: adapter.EventUserInterjection, Text: "stop"},
		},
	})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	parsed, err := a.Parse(raw)
	if err != nil || parsed.ID == "" || len(parsed.Events) != 3 {
		t.Fatalf("parsed rendered = (%+v, %v)", parsed, err)
	}
	if !strings.Contains(parsed.Events[1].Text, `"input":"not-json-input"`) {
		t.Fatalf("non-JSON input not wrapped: %+v", parsed.Events[1])
	}

	// RecordClass
	cases := []struct {
		rec  map[string]any
		want adapter.RecordClass
	}{
		{map[string]any{"type": "mode"}, adapter.RecordMetadata},
		{map[string]any{"type": "cost-state"}, adapter.RecordMetadata},
		{map[string]any{"type": "system", "subtype": "turn_duration"}, adapter.RecordMetadata},
		{map[string]any{"type": "system", "subtype": "compact_boundary"}, adapter.RecordContent},
		{map[string]any{"type": "user"}, adapter.RecordContent},
		{map[string]any{"type": "assistant"}, adapter.RecordContent},
		{map[string]any{"type": "summary"}, adapter.RecordContent},
		{map[string]any{"type": "unknown"}, adapter.RecordUnknown},
	}
	for _, tc := range cases {
		if got := a.RecordClass(tc.rec); got != tc.want {
			t.Fatalf("RecordClass(%v) = %v, want %v", tc.rec, got, tc.want)
		}
	}

	// Discover when projects dir does not exist
	if refs, err := a.Discover(); err != nil || len(refs) != 0 {
		t.Fatalf("Discover empty = (%v, %v)", refs, err)
	}

	// Install nil+nil
	if _, err := a.Install(nil, nil, "other", "/repo"); err == nil {
		t.Fatalf("expected error for nil session and empty raw")
	}

	// Install nil session with raw cross-runtime (must not panic)
	rawCross := []byte(`{"type":"user","sessionId":"cc-raw","cwd":"/raw","message":{"role":"user","content":"hi"}}` + "\n")
	instRaw, err := a.Install(nil, rawCross, "other", "")
	if err != nil {
		t.Fatalf("Install(nil, raw, other): %v", err)
	}
	if instRaw.SessionID != "cc-raw" || instRaw.Cwd != "/raw" {
		t.Fatalf("instRaw = %+v", instRaw)
	}

	// Same-runtime lossless raw
	instSame, err := a.Install(&adapter.Session{ID: "cc-same"}, []byte("raw-cc"), RuntimeID, "/repo")
	if err != nil {
		t.Fatalf("Install same runtime: %v", err)
	}
	if b, _ := os.ReadFile(instSame.Path); string(b) != "raw-cc" {
		t.Fatalf("same runtime mismatch: %q", string(b))
	}

	// Path traversal sessionID stays inside target project dir
	projDir := filepath.Join(cfgDir, "projects", EncodeCwd("/repo"))
	instEsc, err := a.Install(&adapter.Session{ID: "../../escape", Cwd: "/repo"}, nil, "other", "/repo")
	if err != nil {
		t.Fatalf("Install traversal: %v", err)
	}
	rel, err := filepath.Rel(projDir, instEsc.Path)
	if err != nil || strings.HasPrefix(rel, "..") || filepath.Dir(instEsc.Path) != projDir {
		t.Fatalf("path traversal escaped: path=%q dir=%q rel=%q", instEsc.Path, projDir, rel)
	}

	// Locate empty & not-found
	if _, err := a.Locate(""); err == nil {
		t.Fatalf("expected error for empty Locate")
	}
	if _, err := a.Locate("missing-cc"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("expected ErrNotExist, got %v", err)
	}
}

func TestClaudeCodeParallelToolCallsParseRenderAndPerms(t *testing.T) {
	cfgDir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", cfgDir)
	a := New()

	// Parse parallel tool_use blocks and verify tool_result resolves real tool names.
	jsonl := strings.Join([]string{
		`{"type":"assistant","sessionId":"cc-par","cwd":"/work","message":{"role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"Read","input":{"file_path":"a.go"}},{"type":"tool_use","id":"toolu_2","name":"Bash","input":{"command":"go test"}}]}}`,
		`{"type":"user","sessionId":"cc-par","cwd":"/work","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"package main"},{"type":"tool_result","tool_use_id":"toolu_2","content":"PASS"}]}}`,
	}, "\n") + "\n"
	sess, err := a.Parse([]byte(jsonl))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(sess.Events) != 4 {
		t.Fatalf("events = %d, want 4: %+v", len(sess.Events), sess.Events)
	}
	if sess.Events[2].Kind != adapter.EventToolResult || sess.Events[2].Tool != "Read" {
		t.Fatalf("event[2] = %+v, want Tool=Read", sess.Events[2])
	}
	if sess.Events[3].Kind != adapter.EventToolResult || sess.Events[3].Tool != "Bash" {
		t.Fatalf("event[3] = %+v, want Tool=Bash", sess.Events[3])
	}

	// Render parallel tool calls and verify FIFO tool_use_id pairing.
	rendered, err := a.Render(sess)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	var useIDs, resIDs []string
	for _, line := range strings.Split(strings.TrimSpace(string(rendered)), "\n") {
		var rec map[string]any
		if json.Unmarshal([]byte(line), &rec) != nil {
			continue
		}
		msg, _ := rec["message"].(map[string]any)
		blocks, _ := msg["content"].([]any)
		for _, b := range blocks {
			bm, _ := b.(map[string]any)
			switch strVal(bm["type"]) {
			case "tool_use":
				useIDs = append(useIDs, strVal(bm["id"]))
			case "tool_result":
				resIDs = append(resIDs, strVal(bm["tool_use_id"]))
			}
		}
	}
	if len(useIDs) != 2 || len(resIDs) != 2 || useIDs[0] == useIDs[1] || resIDs[0] != useIDs[0] || resIDs[1] != useIDs[1] {
		t.Fatalf("FIFO pairing mismatch: useIDs=%v resIDs=%v", useIDs, resIDs)
	}

	// Verify restrictive Install permissions (0700 dir, 0600 file).
	inst, err := a.Install(sess, nil, "other", "/work")
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	if st, err := os.Stat(filepath.Dir(inst.Path)); err != nil || st.Mode().Perm() != 0o700 {
		t.Fatalf("dir perm = %v (err=%v), want 0700", st.Mode().Perm(), err)
	}
	if st, err := os.Stat(inst.Path); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("file perm = %v (err=%v), want 0600", st.Mode().Perm(), err)
	}
}
