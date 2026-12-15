package codex

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CeChat/agit-go/internal/adapter"
)

func TestCodexMetadataAndEnv(t *testing.T) {
	reg := Registration()
	a := reg.Create()
	if reg.ID != RuntimeID || a.ID() != RuntimeID || a.Label() != RuntimeLabel {
		t.Fatalf("metadata mismatch: %+v", reg)
	}
	if len(a.Aliases()) == 0 {
		t.Fatalf("expected non-empty aliases")
	}
	caps := a.Capabilities()
	if !caps.CanDiscover || !caps.CanParse || !caps.CanRender || !caps.CanLaunch || !caps.CanSetup {
		t.Fatalf("capabilities = %+v", caps)
	}
	if a.StartCommand("/tmp") != "codex" {
		t.Fatalf("StartCommand = %q", a.StartCommand("/tmp"))
	}
	if a.ResumeCommand("", "", "", "") != "" {
		t.Fatalf("expected empty ResumeCommand")
	}

	codexHome := filepath.Join(t.TempDir(), "codex-home")
	t.Setenv("CODEX_HOME", codexHome)
	if h, err := Home(); err != nil || h != codexHome {
		t.Fatalf("Home = (%q, %v)", h, err)
	}
	if sd, err := a.SkillDir(); err != nil || sd != filepath.Join(codexHome, "skills", "agit") {
		t.Fatalf("SkillDir = (%q, %v)", sd, err)
	}

	// Helpers
	if got := truncateRunes("你好世界测试字符串", 5); got != "你好世界…" {
		t.Fatalf("truncateRunes CJK = %q", got)
	}
	if got := truncateRunes("ok", 0); got != "ok" {
		t.Fatalf("truncateRunes max=0 = %q", got)
	}
	if extractContentText("plain string") != "plain string" || extractContentText(123) != "" {
		t.Fatalf("extractContentText unexpected")
	}
	if firstNonEmpty("", " ") != "" {
		t.Fatalf("firstNonEmpty failed")
	}
	if sanitizeFilenameID("") != "session" || sanitizeFilenameID("..") != "-" {
		t.Fatalf("sanitizeFilenameID failed")
	}
}

func TestCodexParseExtendedEvents(t *testing.T) {
	a := New()

	jsonl := strings.Join([]string{
		`not json`,
		``,
		`{"timestamp":"2026-12-14T10:00:00Z","type":"session_meta","payload":{"id":"cx-ext-1","cwd":"/repo/cx","model":"o4-mini"}}`,
		`{"timestamp":"2026-12-14T10:00:01Z","type":"response_item","payload":{"type":"message","role":"user","content":"string user content"}}`,
		`{"timestamp":"2026-12-14T10:00:02Z","type":"response_item","payload":{"type":"custom_tool_call","name":"apply_patch","input":"*** Begin Patch"}}`,
		`{"timestamp":"2026-12-14T10:00:03Z","type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"c1","output":"patched"}}`,
		`{"timestamp":"2026-12-14T10:00:04Z","type":"event_msg","payload":{"type":"function_call","name":"shell","arguments":"{\"cmd\":\"ls\"}"}}`,
		`{"timestamp":"2026-12-14T10:00:05Z","type":"event_msg","payload":{"type":"function_call_output","call_id":"c2","output":"file.go"}}`,
		`{"timestamp":"2026-12-14T10:00:06Z","type":"event_msg","payload":{"type":"patch_apply_end","stdout":"applied 1 file"}}`,
		`{"timestamp":"2026-12-14T10:00:07Z","type":"event_msg","payload":{"type":"context_compacted"}}`,
		`{"timestamp":"2026-12-14T10:00:08Z","type":"compacted","payload":{"summary":"Compacted summary"}}`,
		`{"timestamp":"2026-12-14T10:00:09Z","type":"response_item","payload":null}`,
		`{"timestamp":"2026-12-14T10:00:10Z","type":"event_msg","payload":null}`,
	}, "\n") + "\n"

	sess, err := a.Parse([]byte(jsonl))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if sess.ID != "cx-ext-1" || sess.Cwd != "/repo/cx" || sess.Model != "o4-mini" {
		t.Fatalf("metadata mismatch: %+v", sess)
	}
	if len(sess.Events) != 8 {
		t.Fatalf("events = %d, want 8: %+v", len(sess.Events), sess.Events)
	}
	if sess.Events[0].Kind != adapter.EventUserPrompt || sess.Events[0].Text != "string user content" {
		t.Fatalf("event[0] = %+v", sess.Events[0])
	}
	if sess.Events[1].Kind != adapter.EventFileEdit || sess.Events[1].Tool != "apply_patch" {
		t.Fatalf("event[1] = %+v", sess.Events[1])
	}
	if sess.Events[2].Kind != adapter.EventToolResult || sess.Events[2].Text != "patched" {
		t.Fatalf("event[2] = %+v", sess.Events[2])
	}
	if sess.Events[3].Kind != adapter.EventToolUse || sess.Events[3].Tool != "shell" {
		t.Fatalf("event[3] = %+v", sess.Events[3])
	}
	if sess.Events[4].Kind != adapter.EventToolResult || sess.Events[4].Text != "file.go" {
		t.Fatalf("event[4] = %+v", sess.Events[4])
	}
	if sess.Events[5].Kind != adapter.EventFileEdit || sess.Events[5].Tool != "apply_patch" || sess.Events[5].Text != "applied 1 file" {
		t.Fatalf("event[5] = %+v", sess.Events[5])
	}
	if sess.Events[6].Kind != adapter.EventCompactFiltered {
		t.Fatalf("event[6] = %+v", sess.Events[6])
	}
	if sess.Events[7].Kind != adapter.EventCompactSummary || sess.Events[7].Text != "Compacted summary" {
		t.Fatalf("event[7] = %+v", sess.Events[7])
	}
}

func TestCodexRenderRecordClassLocateAndInstallSafety(t *testing.T) {
	codexHome := t.TempDir()
	t.Setenv("CODEX_HOME", codexHome)

	a := New()
	if _, err := a.Render(nil); err == nil {
		t.Fatalf("expected error on Render(nil)")
	}

	// Render with compaction and orphan tool result + empty session ID
	raw, err := a.Render(&adapter.Session{
		Cwd: "/repo",
		Events: []adapter.Event{
			{Kind: adapter.EventToolResult, Text: "orphan output"},
			{Kind: adapter.EventCompactSummary, Text: "compacted note"},
			{Kind: adapter.EventUserInterjection, Text: "interrupt"},
			{Kind: adapter.EventFileEdit, Tool: "apply_patch", Text: "diff"},
		},
	})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	parsed, err := a.Parse(raw)
	if err != nil || parsed.ID == "" || len(parsed.Events) != 4 {
		t.Fatalf("parsed rendered = (%+v, %v)", parsed, err)
	}

	// RecordClass
	cases := []struct {
		rec  map[string]any
		want adapter.RecordClass
	}{
		{map[string]any{"type": "token_usage_record"}, adapter.RecordMetadata},
		{map[string]any{"type": "session_meta"}, adapter.RecordContent},
		{map[string]any{"type": "compacted"}, adapter.RecordContent},
		{map[string]any{"type": "response_item"}, adapter.RecordContent},
		{map[string]any{"type": "event_msg"}, adapter.RecordUnknown},
		{map[string]any{"type": "event_msg", "payload": map[string]any{"type": "token_count"}}, adapter.RecordMetadata},
		{map[string]any{"type": "event_msg", "payload": map[string]any{"type": "user_message"}}, adapter.RecordContent},
		{map[string]any{"type": "event_msg", "payload": map[string]any{"type": "other"}}, adapter.RecordUnknown},
		{map[string]any{"type": "unknown"}, adapter.RecordUnknown},
	}
	for _, tc := range cases {
		if got := a.RecordClass(tc.rec); got != tc.want {
			t.Fatalf("RecordClass(%v) = %v, want %v", tc.rec, got, tc.want)
		}
	}

	// Discover when sessions dir doesn't exist yet
	if refs, err := a.Discover(); err != nil || len(refs) != 0 {
		t.Fatalf("Discover empty = (%v, %v)", refs, err)
	}

	// Install nil+nil
	if _, err := a.Install(nil, nil, "other", "/repo"); err == nil {
		t.Fatalf("expected error for nil session and empty raw")
	}

	// Install nil session with raw cross-runtime (must not panic)
	rawCross := []byte(`{"type":"session_meta","payload":{"id":"cx-raw","cwd":"/raw"}}` + "\n" + `{"type":"event_msg","payload":{"type":"user_message","message":"hi"}}` + "\n")
	instRaw, err := a.Install(nil, rawCross, "other", "")
	if err != nil {
		t.Fatalf("Install(nil, raw, other): %v", err)
	}
	if instRaw.SessionID != "cx-raw" || instRaw.Cwd != "/raw" {
		t.Fatalf("instRaw = %+v", instRaw)
	}

	// Same-runtime lossless raw
	instSame, err := a.Install(&adapter.Session{ID: "cx-same"}, []byte("raw-cx"), RuntimeID, "/repo")
	if err != nil {
		t.Fatalf("Install same runtime: %v", err)
	}
	if b, _ := os.ReadFile(instSame.Path); string(b) != "raw-cx" {
		t.Fatalf("same runtime mismatch: %q", string(b))
	}

	// Path traversal sessionID stays inside sessions dir
	sessionsDir := filepath.Join(codexHome, "sessions")
	instEsc, err := a.Install(&adapter.Session{ID: "../../escape", Cwd: "/repo"}, nil, "other", "/repo")
	if err != nil {
		t.Fatalf("Install traversal: %v", err)
	}
	rel, err := filepath.Rel(sessionsDir, instEsc.Path)
	if err != nil || strings.HasPrefix(rel, "..") {
		t.Fatalf("path traversal escaped: path=%q dir=%q rel=%q", instEsc.Path, sessionsDir, rel)
	}

	// Locate suffix fallback & inspectFile fallback without session_meta
	fallbackFile := filepath.Join(sessionsDir, "rollout-2026-12-14-suffix99.jsonl")
	if err := os.WriteFile(fallbackFile, []byte("bad json\n"+`{"type":"event_msg","payload":{"type":"user_message","message":"preview text"}}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Locate(""); err == nil {
		t.Fatalf("expected error for empty Locate")
	}
	if p, err := a.Locate("suffix99"); err != nil || p != fallbackFile {
		t.Fatalf("Locate suffix99 = (%q, %v)", p, err)
	}
	if _, err := a.Locate("nonexistent"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("expected ErrNotExist, got %v", err)
	}
}
