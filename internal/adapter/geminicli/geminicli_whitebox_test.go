package geminicli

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

func TestGeminiCLIMetadataAndEnv(t *testing.T) {
	reg := Registration()
	a := reg.Create()
	if reg.ID != RuntimeID || a.ID() != RuntimeID || a.Label() != RuntimeLabel {
		t.Fatalf("metadata mismatch: reg=%+v", reg)
	}
	if len(a.Aliases()) != 1 || a.Aliases()[0] != "gemini" {
		t.Fatalf("aliases = %v", a.Aliases())
	}
	caps := a.Capabilities()
	if !caps.CanDiscover || !caps.CanParse || !caps.CanRender || !caps.CanLaunch || !caps.CanSetup {
		t.Fatalf("capabilities = %+v", caps)
	}
	if a.StartCommand("/tmp") != "gemini" {
		t.Fatalf("StartCommand = %q", a.StartCommand("/tmp"))
	}
	if a.ResumeCommand("", "", "", "") != "" {
		t.Fatalf("expected empty ResumeCommand")
	}

	tmp := t.TempDir()
	gemHome := filepath.Join(tmp, "custom-gemini")
	t.Setenv("GEMINI_HOME", gemHome)
	h, err := Home()
	if err != nil || h != gemHome {
		t.Fatalf("Home = (%q, %v)", h, err)
	}
	sd, err := a.SkillDir()
	if err != nil || sd != filepath.Join(gemHome, "skills", "agit") {
		t.Fatalf("SkillDir = (%q, %v)", sd, err)
	}
}

func TestGeminiCLIParseJSONLToolCallsSummaryAndParts(t *testing.T) {
	a := New()

	// Empty input
	empty, err := a.Parse([]byte("   \n"))
	if err != nil || len(empty.Events) != 0 {
		t.Fatalf("Parse empty = (%+v, %v)", empty, err)
	}

	// JSON object with array content parts, toolCalls+result, summary, compaction, non-map items
	doc := `{
		"id": "gem-json-1",
		"cwd": "/repo/gem",
		"title": "Parts and Tools",
		"messages": [
			"not-a-map",
			{"type":"user","timestamp":"2026-12-14T10:00:00Z","content":[{"text":"Line 1"},"skip",{"text":"Line 2"}]},
			{"role":"model","timestamp":"2026-12-14T10:00:01Z","content":"Running tool","toolCalls":["bad",{"name":"read_file","args":{"path":"a.go"},"result":{"ok":true}},{"args":{"x":1}}]},
			{"type":"summary","summary":"Short summary","timestamp":"2026-12-14T10:00:02Z"},
			{"type":"compaction","content":"Compacted body","timestamp":"2026-12-14T10:00:03Z"},
			{"type":"user","content":12345}
		]
	}`
	sess, err := a.Parse([]byte(doc))
	if err != nil {
		t.Fatalf("Parse JSON: %v", err)
	}
	if sess.ID != "gem-json-1" || sess.Cwd != "/repo/gem" || sess.Title != "Parts and Tools" {
		t.Fatalf("metadata mismatch: %+v", sess)
	}
	// user + model text + tool_use read_file + tool_result read_file + tool_use unknown + summary + compaction = 7
	if len(sess.Events) != 7 {
		t.Fatalf("events = %d, want 7: %+v", len(sess.Events), sess.Events)
	}
	if sess.Events[0].Text != "Line 1\nLine 2" {
		t.Fatalf("event[0] text = %q", sess.Events[0].Text)
	}
	if sess.Events[2].Kind != adapter.EventToolUse || sess.Events[2].Tool != "read_file" {
		t.Fatalf("event[2] = %+v", sess.Events[2])
	}
	if sess.Events[3].Kind != adapter.EventToolResult || !strings.Contains(sess.Events[3].Text, `"ok":true`) {
		t.Fatalf("event[3] = %+v", sess.Events[3])
	}
	if sess.Events[4].Tool != "unknown" {
		t.Fatalf("event[4] tool = %q", sess.Events[4].Tool)
	}
	if sess.Events[5].Kind != adapter.EventCompactSummary || sess.Events[5].Text != "Short summary" {
		t.Fatalf("event[5] = %+v", sess.Events[5])
	}
	if sess.Events[6].Kind != adapter.EventCompactSummary || sess.Events[6].Text != "Compacted body" {
		t.Fatalf("event[6] = %+v", sess.Events[6])
	}

	// JSONL fallback with malformed lines
	jsonl := strings.Join([]string{
		`not json`,
		``,
		`{"sessionId":"gem-jsonl-1","cwd":"/work","type":"user","content":"hello jsonl"}`,
		`{"type":"assistant","content":[{"text":"reply part"}]}`,
	}, "\n") + "\n"
	jsess, err := a.Parse([]byte(jsonl))
	if err != nil {
		t.Fatalf("Parse JSONL: %v", err)
	}
	if jsess.ID != "gem-jsonl-1" || jsess.Cwd != "/work" || len(jsess.Events) != 2 {
		t.Fatalf("JSONL parse mismatch: %+v", jsess)
	}
}

func TestGeminiCLIDiscoverUnderTmpRegression(t *testing.T) {
	// Regression test: GEMINI_HOME is inside /tmp (t.TempDir()).
	// Previously strings.Contains(sub, "/tmp") falsely matched <GEMINI_HOME>/sessions
	// and dropped any session file not prefixed with "session-".
	gemHome := filepath.Join(t.TempDir(), "gemini-home")
	t.Setenv("GEMINI_HOME", gemHome)

	sessionsDir := filepath.Join(gemHome, "sessions")
	tmpSubDir := filepath.Join(gemHome, "tmp", "proj-hash")
	if err := os.MkdirAll(sessionsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(tmpSubDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Non-"session-" file in sessions/ MUST be discovered even when GEMINI_HOME is under /tmp.
	if err := os.WriteFile(filepath.Join(sessionsDir, "custom-chat.json"), []byte(`{"messages":[{"type":"user","content":"from sessions"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	// Non-json file in sessions/ should be ignored.
	if err := os.WriteFile(filepath.Join(sessionsDir, "notes.txt"), []byte("ignore"), 0o644); err != nil {
		t.Fatal(err)
	}
	// File in tmp/ WITH "session-" prefix MUST be discovered.
	if err := os.WriteFile(filepath.Join(tmpSubDir, "session-tmp1.json"), []byte(`{"sessionId":"tmp-1","messages":[{"type":"user","content":"from tmp"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	// File in tmp/ WITHOUT "session-" prefix MUST be skipped.
	if err := os.WriteFile(filepath.Join(tmpSubDir, "checkpoint.json"), []byte(`{"sessionId":"should-skip","messages":[{"type":"user","content":"skip"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}

	a := New()
	refs, err := a.Discover()
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	found := make(map[string]bool)
	for _, r := range refs {
		found[r.ID] = true
	}
	if !found["custom-chat"] {
		t.Fatalf("expected custom-chat in sessions/ to be discovered under /tmp GEMINI_HOME; got %+v", refs)
	}
	if !found["tmp-1"] {
		t.Fatalf("expected tmp-1 in tmp/ to be discovered; got %+v", refs)
	}
	if found["should-skip"] {
		t.Fatalf("expected checkpoint.json in tmp/ to be skipped; got %+v", refs)
	}
}

func TestGeminiCLIRenderRecordClassAndInstallSafety(t *testing.T) {
	gemHome := t.TempDir()
	t.Setenv("GEMINI_HOME", gemHome)

	a := New()
	if _, err := a.Render(nil); err == nil {
		t.Fatalf("expected error for Render(nil)")
	}

	raw, err := a.Render(&adapter.Session{
		Cwd:   "/repo",
		Title: "Tool Render",
		Events: []adapter.Event{
			{Kind: adapter.EventUserInterjection, Text: "wait"},
			{Kind: adapter.EventToolUse, Tool: "shell", Text: `{"cmd":"ls"}`},
			{Kind: adapter.EventFileEdit, Text: `{"path":"a.go"}`},
			{Kind: adapter.EventAssistantReply, Text: "done"},
		},
	})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	parsed, err := a.Parse(raw)
	if err != nil || parsed.ID == "" || len(parsed.Events) != 4 {
		t.Fatalf("Parse rendered = (%+v, %v)", parsed, err)
	}

	cases := []struct {
		rec  map[string]any
		want adapter.RecordClass
	}{
		{map[string]any{"type": "info"}, adapter.RecordMetadata},
		{map[string]any{"type": "stats"}, adapter.RecordMetadata},
		{map[string]any{"type": "telemetry"}, adapter.RecordMetadata},
		{map[string]any{"type": "user"}, adapter.RecordContent},
		{map[string]any{"type": "gemini"}, adapter.RecordContent},
		{map[string]any{"type": "model"}, adapter.RecordContent},
		{map[string]any{"type": "assistant"}, adapter.RecordContent},
		{map[string]any{"type": "summary"}, adapter.RecordContent},
		{map[string]any{"type": "compaction"}, adapter.RecordContent},
		{map[string]any{"type": "other"}, adapter.RecordUnknown},
	}
	for _, tc := range cases {
		if got := a.RecordClass(tc.rec); got != tc.want {
			t.Fatalf("RecordClass(%v) = %v, want %v", tc.rec, got, tc.want)
		}
	}

	// Install nil+nil
	if _, err := a.Install(nil, nil, "other", "/repo"); err == nil {
		t.Fatalf("expected error for nil session and empty raw")
	}

	// Install nil session with raw cross-runtime (must not panic)
	instRaw, err := a.Install(nil, []byte(`{"sessionId":"gem-raw","cwd":"/raw","messages":[{"type":"user","content":"hi"}]}`), "other", "")
	if err != nil {
		t.Fatalf("Install(nil, raw, other): %v", err)
	}
	if instRaw.SessionID != "gem-raw" || instRaw.Cwd != "/raw" {
		t.Fatalf("instRaw = %+v", instRaw)
	}

	// Same-runtime lossless raw install
	instSame, err := a.Install(&adapter.Session{ID: "gem-same"}, []byte(`{"sessionId":"gem-same"}`), RuntimeID, "/repo")
	if err != nil {
		t.Fatalf("Install same runtime: %v", err)
	}
	if b, _ := os.ReadFile(instSame.Path); string(b) != `{"sessionId":"gem-same"}` {
		t.Fatalf("same runtime raw mismatch: %q", string(b))
	}

	// Path traversal sessionID stays inside sessions dir
	sessionsDir := filepath.Join(gemHome, "sessions")
	instEsc, err := a.Install(&adapter.Session{ID: "../../escape", Cwd: "/repo"}, nil, "other", "/repo")
	if err != nil {
		t.Fatalf("Install traversal: %v", err)
	}
	rel, err := filepath.Rel(sessionsDir, instEsc.Path)
	if err != nil || strings.HasPrefix(rel, "..") || filepath.Dir(instEsc.Path) != sessionsDir {
		t.Fatalf("path traversal escaped: path=%q dir=%q rel=%q", instEsc.Path, sessionsDir, rel)
	}

	// Locate empty and not-found
	if _, err := a.Locate(""); err == nil {
		t.Fatalf("expected error for empty Locate")
	}
	if _, err := a.Locate("missing-id"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("expected ErrNotExist, got %v", err)
	}

	// Helpers
	if sanitizeFilenameID("") != "session" || sanitizeFilenameID("..") != "-" {
		t.Fatalf("sanitizeFilenameID unexpected")
	}
	if got := truncateRunes("你好世界测试字符串", 5); got != "你好世界…" {
		t.Fatalf("truncateRunes CJK = %q", got)
	}
	if firstNonEmpty("", " ") != "" {
		t.Fatalf("firstNonEmpty failed")
	}
}

func TestGeminiCLIRenderToolArgsObjectAndCompactSummaryAndPerms(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GEMINI_HOME", home)
	a := New()

	raw, err := a.Render(&adapter.Session{
		ID:  "gc-fidelity-1",
		Cwd: "/work",
		Events: []adapter.Event{
			{Kind: adapter.EventToolUse, Tool: "read_file", Text: `{"path":"main.go"}`},
			{Kind: adapter.EventCompactSummary, Text: "Compacted earlier turns"},
		},
	})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}

	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("Unmarshal rendered: %v", err)
	}
	msgs, _ := doc["messages"].([]any)
	if len(msgs) != 2 {
		t.Fatalf("expected 2 messages, got %d", len(msgs))
	}
	m0, _ := msgs[0].(map[string]any)
	calls, _ := m0["toolCalls"].([]any)
	c0, _ := calls[0].(map[string]any)
	argsObj, ok := c0["args"].(map[string]any)
	if !ok || argsObj["path"] != "main.go" {
		t.Fatalf("expected args to be JSON object (not double-encoded string), got %T %#v", c0["args"], c0["args"])
	}

	parsed, err := a.Parse(raw)
	if err != nil {
		t.Fatalf("Parse rendered: %v", err)
	}
	if len(parsed.Events) != 2 || parsed.Events[1].Kind != adapter.EventCompactSummary || parsed.Events[1].Text != "Compacted earlier turns" {
		t.Fatalf("compact summary roundtrip failed: %+v", parsed.Events)
	}

	inst, err := a.Install(parsed, nil, "other", "/work")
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
