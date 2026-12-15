package opencode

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

func TestOpenCodeMetadataAndDirs(t *testing.T) {
	reg := Registration()
	a := reg.Create()
	if reg.ID != RuntimeID || a.ID() != RuntimeID || a.Label() != RuntimeLabel {
		t.Fatalf("unexpected registration/metadata: reg=%+v id=%q label=%q", reg, a.ID(), a.Label())
	}
	if a.Aliases() != nil {
		t.Fatalf("expected nil aliases, got %v", a.Aliases())
	}
	caps := a.Capabilities()
	if !caps.CanDiscover || !caps.CanParse || !caps.CanRender || !caps.CanLaunch || !caps.CanSetup {
		t.Fatalf("unexpected capabilities: %+v", caps)
	}
	if a.StartCommand("/tmp") != "opencode" {
		t.Fatalf("StartCommand = %q", a.StartCommand("/tmp"))
	}
	if a.ResumeCommand("", "", "", "") != "" {
		t.Fatalf("expected empty ResumeCommand for empty sessionID")
	}
	if rc := a.ResumeCommand("s1", "", "", "fix bug"); !strings.Contains(rc, "opencode -s ") || !strings.Contains(rc, "fix bug") {
		t.Fatalf("ResumeCommand = %q", rc)
	}

	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("XDG_DATA_HOME", filepath.Join(tmp, "xdg-data"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "xdg-cfg"))

	dd, err := DataDir()
	if err != nil || dd != filepath.Join(tmp, "xdg-data", "opencode") {
		t.Fatalf("DataDir = (%q, %v)", dd, err)
	}
	cd, err := ConfigDir()
	if err != nil || cd != filepath.Join(tmp, "xdg-cfg", "opencode") {
		t.Fatalf("ConfigDir = (%q, %v)", cd, err)
	}
	sd, err := a.SkillDir()
	if err != nil || sd != filepath.Join(tmp, "xdg-cfg", "opencode", "skills", "agit") {
		t.Fatalf("SkillDir = (%q, %v)", sd, err)
	}

	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	if dd, err := DataDir(); err != nil || dd != filepath.Join(tmp, ".local", "share", "opencode") {
		t.Fatalf("default DataDir = (%q, %v)", dd, err)
	}
	if cd, err := ConfigDir(); err != nil || cd != filepath.Join(tmp, ".config", "opencode") {
		t.Fatalf("default ConfigDir = (%q, %v)", cd, err)
	}
}

func TestOpenCodeParseJSONLFallbackAndMessageObj(t *testing.T) {
	a := New()

	// Empty input
	emptySess, err := a.Parse([]byte("   \n\t "))
	if err != nil || len(emptySess.Events) != 0 {
		t.Fatalf("Parse empty = (%+v, %v)", emptySess, err)
	}

	// JSONL fallback with session, summary, compaction, malformed lines, info.role, tool parts, plain text/content
	jsonl := strings.Join([]string{
		`{"type":"session","sessionID":"oc-jsonl-1","cwd":"/work/oc","title":"JSONL Session"}`,
		`not valid json at all`,
		``,
		`{"info":{"role":"user"},"timestamp":"2026-12-14T10:00:00Z","parts":["bad-item",{"type":"text","text":"   "},{"type":"text","text":"Check status"}]}`,
		`{"info":{"role":"assistant"},"timestamp":"2026-12-14T10:00:01Z","parts":[{"type":"tool","tool":"bash","state":{"input":{"cmd":"git status"},"output":"clean"}},{"type":"tool-invocation","name":"read","input":{"path":"a.go"}},{"type":"tool_use","input":{"k":"v"}}]}`,
		`{"role":"user","text":"plain user text","timestamp":"2026-12-14T10:00:02Z"}`,
		`{"role":"assistant","content":"plain assistant content","timestamp":"2026-12-14T10:00:03Z"}`,
		`{"role":"tool","tool":"bash","text":"exit 0","timestamp":"2026-12-14T10:00:04Z"}`,
		`{"role":"system","text":"ignored role"}`,
		`{"role":"user","text":"   "}`,
		`{"type":"summary","summary":"Condensed history","timestamp":"2026-12-14T10:00:05Z"}`,
		`{"type":"compaction","text":"Compacted turn","timestamp":"2026-12-14T10:00:06Z"}`,
	}, "\n") + "\n"

	sess, err := a.Parse([]byte(jsonl))
	if err != nil {
		t.Fatalf("Parse JSONL: %v", err)
	}
	if sess.ID != "oc-jsonl-1" || sess.Cwd != "/work/oc" || sess.Title != "JSONL Session" {
		t.Fatalf("metadata mismatch: %+v", sess)
	}
	// Expected events:
	// 1. user "Check status"
	// 2. tool_use bash
	// 3. tool_result bash "clean"
	// 4. tool_use read
	// 5. tool_use unknown
	// 6. user "plain user text"
	// 7. assistant "plain assistant content"
	// 8. tool_result bash "exit 0"
	// 9. compact_summary "Condensed history"
	// 10. compact_summary "Compacted turn"
	if len(sess.Events) != 10 {
		t.Fatalf("events = %d, want 10: %+v", len(sess.Events), sess.Events)
	}
	if sess.Events[1].Kind != adapter.EventToolUse || sess.Events[1].Tool != "bash" || !strings.Contains(sess.Events[1].Text, "git status") {
		t.Fatalf("event[1] = %+v", sess.Events[1])
	}
	if sess.Events[2].Kind != adapter.EventToolResult || sess.Events[2].Text != "clean" {
		t.Fatalf("event[2] = %+v", sess.Events[2])
	}
	if sess.Events[4].Tool != "unknown" {
		t.Fatalf("event[4] tool = %q, want unknown", sess.Events[4].Tool)
	}
	if sess.Events[7].Kind != adapter.EventToolResult || sess.Events[7].Tool != "bash" {
		t.Fatalf("event[7] = %+v", sess.Events[7])
	}
	if sess.Events[8].Kind != adapter.EventCompactSummary || sess.Events[9].Kind != adapter.EventCompactSummary {
		t.Fatalf("events[8..9] = %+v, %+v", sess.Events[8], sess.Events[9])
	}

	// Single-line JSON object without messages falls through to JSONL parsing
	singleLine := `{"role":"user","text":"single line"}`
	s2, err := a.Parse([]byte(singleLine))
	if err != nil || len(s2.Events) != 1 || s2.Events[0].Text != "single line" {
		t.Fatalf("single-line fallback = (%+v, %v)", s2, err)
	}

	// Single JSON object with non-map item in messages array
	withBadMsg := `{"id":"oc-2","messages":["not-a-map",{"role":"assistant","text":"ok"}]}`
	s3, err := a.Parse([]byte(withBadMsg))
	if err != nil || s3.ID != "oc-2" || len(s3.Events) != 1 {
		t.Fatalf("withBadMsg = (%+v, %v)", s3, err)
	}
}

func TestOpenCodeRenderAndRecordClass(t *testing.T) {
	a := New()

	if _, err := a.Render(nil); err == nil {
		t.Fatalf("expected error on Render(nil)")
	}

	raw, err := a.Render(&adapter.Session{
		Cwd:   "/repo",
		Title: "Tools",
		Events: []adapter.Event{
			{Kind: adapter.EventUserInterjection, Text: "hold on"},
			{Kind: adapter.EventToolUse, Tool: "bash", Text: `{"cmd":"ls"}`},
			{Kind: adapter.EventFileEdit, Text: `{"path":"main.go"}`},
			{Kind: adapter.EventToolResult, Tool: "bash", Text: "main.go"},
			{Kind: adapter.EventAssistantReply, Text: "done"},
		},
	})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	parsed, err := a.Parse(raw)
	if err != nil {
		t.Fatalf("Parse rendered: %v", err)
	}
	if parsed.ID == "" || len(parsed.Events) != 5 {
		t.Fatalf("parsed rendered mismatch: %+v", parsed)
	}

	cases := []struct {
		rec  map[string]any
		want adapter.RecordClass
	}{
		{map[string]any{"type": "status"}, adapter.RecordMetadata},
		{map[string]any{"type": "heartbeat"}, adapter.RecordMetadata},
		{map[string]any{"type": "usage"}, adapter.RecordMetadata},
		{map[string]any{"type": "session"}, adapter.RecordContent},
		{map[string]any{"type": "message"}, adapter.RecordContent},
		{map[string]any{"type": "summary"}, adapter.RecordContent},
		{map[string]any{"type": "compaction"}, adapter.RecordContent},
		{map[string]any{"role": "user"}, adapter.RecordContent},
		{map[string]any{"type": "unknown"}, adapter.RecordUnknown},
		{map[string]any{}, adapter.RecordUnknown},
	}
	for _, tc := range cases {
		if got := a.RecordClass(tc.rec); got != tc.want {
			t.Fatalf("RecordClass(%v) = %v, want %v", tc.rec, got, tc.want)
		}
	}
}

func TestOpenCodeInstallSafetyAndDiscoverLocate(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("XDG_DATA_HOME", tmp)

	a := New()

	// Empty session and raw
	if _, err := a.Install(nil, nil, "other", "/repo"); err == nil {
		t.Fatalf("expected error for nil session and empty raw")
	}

	// Nil session with cross-runtime raw (must not panic)
	rawCross := []byte(`{"id":"from-raw","directory":"/raw-cwd","messages":[{"role":"user","text":"hi"}]}`)
	inst, err := a.Install(nil, rawCross, "other", "")
	if err != nil {
		t.Fatalf("Install(nil, raw, other): %v", err)
	}
	if inst.SessionID != "from-raw" || inst.Cwd != "/raw-cwd" {
		t.Fatalf("unexpected installed from raw: %+v", inst)
	}

	// Same-runtime lossless raw install
	instSame, err := a.Install(&adapter.Session{ID: "same-1", Cwd: "/repo"}, []byte(`{"id":"same-1"}`), RuntimeID, "/repo")
	if err != nil {
		t.Fatalf("Install same runtime: %v", err)
	}
	gotBytes, err := os.ReadFile(instSame.Path)
	if err != nil || string(gotBytes) != `{"id":"same-1"}` {
		t.Fatalf("lossless raw mismatch: %q, err=%v", string(gotBytes), err)
	}

	// Path traversal sessionID stays inside target dir
	sessionsDir := filepath.Join(tmp, "opencode", "sessions")
	instEsc, err := a.Install(&adapter.Session{ID: "../../escape", Cwd: "/repo"}, nil, "other", "/repo")
	if err != nil {
		t.Fatalf("Install traversal ID: %v", err)
	}
	rel, err := filepath.Rel(sessionsDir, instEsc.Path)
	if err != nil || strings.HasPrefix(rel, "..") || filepath.Dir(instEsc.Path) != sessionsDir {
		t.Fatalf("path traversal escaped target dir: path=%q dir=%q rel=%q", instEsc.Path, sessionsDir, rel)
	}

	// Non-json file ignored, file without ID falls back to filename
	if err := os.WriteFile(filepath.Join(sessionsDir, "ignore.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sessionsDir, "fallback-id.jsonl"), []byte(`{"role":"user","text":"hello"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := a.Locate(""); err == nil {
		t.Fatalf("expected error for empty Locate")
	}
	if _, err := a.Locate("does-not-exist"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("expected ErrNotExist, got %v", err)
	}
	loc, err := a.Locate("fallback-id")
	if err != nil || !strings.HasSuffix(loc, "fallback-id.jsonl") {
		t.Fatalf("Locate fallback-id = (%q, %v)", loc, err)
	}

	// Helper edge cases
	if sanitizeFilenameID("") != "session" || sanitizeFilenameID(".") != "session" || sanitizeFilenameID("..") != "-" {
		t.Fatalf("sanitizeFilenameID edge cases failed")
	}
	if got := truncateRunes("你好世界测试字符串", 5); got != "你好世界…" {
		t.Fatalf("truncateRunes CJK = %q", got)
	}
	if got := truncateRunes("short", 0); got != "short" {
		t.Fatalf("truncateRunes max=0 = %q", got)
	}
	if firstNonEmpty("", "   ") != "" {
		t.Fatalf("firstNonEmpty empty failed")
	}
}

func TestOpenCodeRenderToolArgsObjectAndCompactSummaryAndPerms(t *testing.T) {
	xdgData := t.TempDir()
	t.Setenv("XDG_DATA_HOME", xdgData)
	a := New()

	raw, err := a.Render(&adapter.Session{
		ID:  "oc-fidelity-1",
		Cwd: "/work",
		Events: []adapter.Event{
			{Kind: adapter.EventToolUse, Tool: "edit", Text: `{"filePath":"app.go"}`},
			{Kind: adapter.EventCompactSummary, Text: "Compacted summary"},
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
	parts, _ := m0["parts"].([]any)
	p0, _ := parts[0].(map[string]any)
	inpObj, ok := p0["input"].(map[string]any)
	if !ok || inpObj["filePath"] != "app.go" {
		t.Fatalf("expected input to be JSON object (not double-encoded string), got %T %#v", p0["input"], p0["input"])
	}

	parsed, err := a.Parse(raw)
	if err != nil {
		t.Fatalf("Parse rendered: %v", err)
	}
	if len(parsed.Events) != 2 || parsed.Events[1].Kind != adapter.EventCompactSummary || parsed.Events[1].Text != "Compacted summary" {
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
