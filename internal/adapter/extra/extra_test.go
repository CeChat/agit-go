package extra

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CeChat/agit-go/internal/adapter"
)

func getAdapter(t *testing.T, id string) *GenericAdapter {
	t.Helper()
	for _, reg := range Registrations() {
		if reg.ID == id {
			ga, ok := reg.Create().(*GenericAdapter)
			if !ok {
				t.Fatalf("expected *GenericAdapter for %q", id)
			}
			return ga
		}
	}
	t.Fatalf("runtime %q not found in Registrations()", id)
	return nil
}

func TestAllEightRuntimesMetadataAndCapabilities(t *testing.T) {
	regs := Registrations()
	if len(regs) != 8 {
		t.Fatalf("len(Registrations()) = %d, want 8", len(regs))
	}

	want := map[string]struct {
		label     string
		aliases   []string
		canLaunch bool
		canSetup  bool
	}{
		"cursor":         {"Cursor", nil, false, true},
		"claude-desktop": {"Claude Desktop", []string{"claude-app"}, false, false},
		"hermes":         {"Hermes", []string{"hermes-agent"}, true, true},
		"openclaw":       {"OpenClaw", nil, true, true},
		"workbuddy":      {"WorkBuddy", []string{"workbuddy-ai"}, true, true},
		"doubao-work":    {"Doubao Work", []string{"doubao"}, false, false},
		"trae":           {"Trae", nil, false, false},
		"trae-cn":        {"Trae CN", nil, false, false},
	}

	for _, reg := range regs {
		exp, ok := want[reg.ID]
		if !ok {
			t.Fatalf("unexpected runtime %q", reg.ID)
		}
		a := reg.Create()
		if a.ID() != reg.ID {
			t.Errorf("%s: ID() = %q", reg.ID, a.ID())
		}
		if a.Label() != exp.label {
			t.Errorf("%s: Label() = %q, want %q", reg.ID, a.Label(), exp.label)
		}
		aliases := a.Aliases()
		if len(aliases) != len(exp.aliases) {
			t.Errorf("%s: Aliases() = %v, want %v", reg.ID, aliases, exp.aliases)
		}
		if len(aliases) > 0 {
			aliases[0] = "mutated"
			if a.Aliases()[0] == "mutated" {
				t.Errorf("%s: Aliases() did not return a defensive copy", reg.ID)
			}
		}
		caps := a.Capabilities()
		if !caps.CanDiscover || !caps.CanParse || !caps.CanRender {
			t.Errorf("%s: expected CanDiscover/CanParse/CanRender true, got %+v", reg.ID, caps)
		}
		if caps.CanLaunch != exp.canLaunch || caps.CanSetup != exp.canSetup {
			t.Errorf("%s: Capabilities() = %+v, want launch=%v setup=%v", reg.ID, caps, exp.canLaunch, exp.canSetup)
		}
	}
}

func TestEnvHomeOverridesAndSkillDir(t *testing.T) {
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	t.Setenv("HERMES_HOME", "")
	t.Setenv("OPENCLAW_HOME", "   ")
	t.Setenv("WORKBUDDY_HOME", "")

	// Default HOME paths.
	hermes := getAdapter(t, "hermes")
	if got, err := hermes.sessionsDir(); err != nil || got != filepath.Join(fakeHome, ".hermes", "sessions") {
		t.Fatalf("hermes default sessionsDir = (%q, %v)", got, err)
	}
	if got, err := hermes.SkillDir(); err != nil || got != filepath.Join(fakeHome, ".hermes", "skills", "agit") {
		t.Fatalf("hermes default SkillDir = (%q, %v)", got, err)
	}

	openclaw := getAdapter(t, "openclaw")
	if got, err := openclaw.sessionsDir(); err != nil || got != filepath.Join(fakeHome, ".openclaw", "sessions") {
		t.Fatalf("openclaw default sessionsDir = (%q, %v)", got, err)
	}

	workbuddy := getAdapter(t, "workbuddy")
	if got, err := workbuddy.sessionsDir(); err != nil || got != filepath.Join(fakeHome, ".workbuddy", "sessions") {
		t.Fatalf("workbuddy default sessionsDir = (%q, %v)", got, err)
	}

	// Custom env overrides.
	hDir := filepath.Join(t.TempDir(), "custom-hermes")
	oDir := filepath.Join(t.TempDir(), "custom-openclaw")
	wDir := filepath.Join(t.TempDir(), "custom-workbuddy")
	t.Setenv("HERMES_HOME", hDir)
	t.Setenv("OPENCLAW_HOME", oDir)
	t.Setenv("WORKBUDDY_HOME", wDir)

	if got, err := hermes.sessionsDir(); err != nil || got != filepath.Join(hDir, "sessions") {
		t.Fatalf("hermes override sessionsDir = (%q, %v)", got, err)
	}
	if got, err := hermes.SkillDir(); err != nil || got != filepath.Join(hDir, "skills", "agit") {
		t.Fatalf("hermes override SkillDir = (%q, %v)", got, err)
	}
	if got, err := openclaw.sessionsDir(); err != nil || got != filepath.Join(oDir, "sessions") {
		t.Fatalf("openclaw override sessionsDir = (%q, %v)", got, err)
	}
	if got, err := openclaw.SkillDir(); err != nil || got != filepath.Join(oDir, "skills", "agit") {
		t.Fatalf("openclaw override SkillDir = (%q, %v)", got, err)
	}
	if got, err := workbuddy.sessionsDir(); err != nil || got != filepath.Join(wDir, "sessions") {
		t.Fatalf("workbuddy override sessionsDir = (%q, %v)", got, err)
	}
	if got, err := workbuddy.SkillDir(); err != nil || got != filepath.Join(wDir, "skills", "agit") {
		t.Fatalf("workbuddy override SkillDir = (%q, %v)", got, err)
	}

	// Non-setup runtime returns empty SkillDir.
	trae := getAdapter(t, "trae")
	if got, err := trae.SkillDir(); err != nil || got != "" {
		t.Fatalf("trae SkillDir = (%q, %v), want empty", got, err)
	}
	// Cursor has canSetup=true without envHome.
	cursor := getAdapter(t, "cursor")
	if got, err := cursor.SkillDir(); err != nil || got != filepath.Join(fakeHome, ".cursor", "skills", "agit") {
		t.Fatalf("cursor SkillDir = (%q, %v)", got, err)
	}
}

func TestStartAndResumeCommandShellSafety(t *testing.T) {
	cursor := getAdapter(t, "cursor")
	if got := cursor.StartCommand("/tmp"); got != "" {
		t.Fatalf("cursor StartCommand = %q, want empty", got)
	}
	if got := cursor.ResumeCommand("s1", "", "/tmp", "hi"); got != "" {
		t.Fatalf("cursor ResumeCommand = %q, want empty", got)
	}

	hermes := getAdapter(t, "hermes")
	if got := hermes.StartCommand("/tmp"); got != "hermes" {
		t.Fatalf("hermes StartCommand = %q, want hermes", got)
	}
	if got := hermes.ResumeCommand("", "", "", "hi"); got != "" {
		t.Fatalf("hermes ResumeCommand(empty id) = %q, want empty", got)
	}
	gotNoPrompt := hermes.ResumeCommand("id'$(whoami)", "", "", "")
	wantNoPrompt := `hermes --resume 'id'\''$(whoami)'`
	if gotNoPrompt != wantNoPrompt {
		t.Fatalf("ResumeCommand no prompt = %q, want %q", gotNoPrompt, wantNoPrompt)
	}
	gotWithPrompt := hermes.ResumeCommand("s1", "", "", "fix 'bug' && ls")
	wantWithPrompt := `hermes --resume 's1' 'fix '\''bug'\'' && ls'`
	if gotWithPrompt != wantWithPrompt {
		t.Fatalf("ResumeCommand with prompt = %q, want %q", gotWithPrompt, wantWithPrompt)
	}

	openclaw := getAdapter(t, "openclaw")
	if got := openclaw.ResumeCommand("abc", "", "", ""); got != "openclaw --session 'abc'" {
		t.Fatalf("openclaw ResumeCommand = %q", got)
	}
}

func TestParseJSONLMalformedAndMultiLineJSON(t *testing.T) {
	a := getAdapter(t, "hermes")

	// Empty input.
	emptySess, err := a.Parse(nil)
	if err != nil || len(emptySess.Events) != 0 {
		t.Fatalf("Parse(nil) = (%+v, %v)", emptySess, err)
	}

	// JSONL with malformed lines and all event roles.
	jsonl := strings.Join([]string{
		"not json at all",
		`{"type":"session","sessionId":"s-1","cwd":"/work","title":"Demo"}`,
		"",
		`{"role":"user","text":"hello world","timestamp":"2026-01-01T00:00:01Z"}`,
		`{"role":"assistant","content":"hi!","timestamp":"2026-01-01T00:00:02Z"}`,
		`{"type":"tool_call","tool":"bash","text":"ls"}`,
		`{"type":"tool_result","tool":"bash","text":"ok"}`,
		`{"type":"compaction","summary":"condensed"}`,
		`{corrupt json`,
	}, "\n")
	sess, err := a.Parse([]byte(jsonl))
	if err != nil {
		t.Fatalf("Parse(jsonl) err = %v", err)
	}
	if sess.ID != "s-1" || sess.Cwd != "/work" || sess.Title != "Demo" {
		t.Fatalf("metadata mismatch: %+v", sess)
	}
	if len(sess.Events) != 5 {
		t.Fatalf("expected 5 events, got %d: %+v", len(sess.Events), sess.Events)
	}
	if sess.Events[0].Kind != adapter.EventUserPrompt ||
		sess.Events[1].Kind != adapter.EventAssistantReply ||
		sess.Events[2].Kind != adapter.EventToolUse ||
		sess.Events[3].Kind != adapter.EventToolResult ||
		sess.Events[4].Kind != adapter.EventCompactSummary {
		t.Fatalf("unexpected event kinds: %+v", sess.Events)
	}

	// Multi-line pretty-printed JSON object with messages array.
	prettyObj := `{
  "id": "pretty-obj-1",
  "cwd": "/proj",
  "title": "Pretty Object",
  "messages": [
    {
      "role": "user",
      "content": "explain this"
    },
    {
      "role": "model",
      "content": "sure thing"
    }
  ]
}`
	sObj, err := a.Parse([]byte(prettyObj))
	if err != nil {
		t.Fatalf("Parse(prettyObj) err = %v", err)
	}
	if sObj.ID != "pretty-obj-1" || sObj.Cwd != "/proj" || sObj.Title != "Pretty Object" || len(sObj.Events) != 2 {
		t.Fatalf("prettyObj parsed = %+v", sObj)
	}

	// Multi-line pretty-printed JSON array.
	prettyArr := `[
  {
    "type": "session",
    "id": "pretty-arr-1",
    "cwd": "/arr"
  },
  {
    "role": "user_prompt",
    "text": "array prompt"
  },
  {
    "role": "agent",
    "text": "array reply"
  }
]`
	sArr, err := a.Parse([]byte(prettyArr))
	if err != nil {
		t.Fatalf("Parse(prettyArr) err = %v", err)
	}
	if sArr.ID != "pretty-arr-1" || sArr.Cwd != "/arr" || len(sArr.Events) != 2 {
		t.Fatalf("prettyArr parsed = %+v", sArr)
	}

	// Single pretty-printed JSON record without nested array.
	singleObj := `{
  "id": "single-1",
  "role": "user",
  "text": "single record"
}`
	sSingle, err := a.Parse([]byte(singleObj))
	if err != nil || sSingle.ID != "single-1" || len(sSingle.Events) != 1 {
		t.Fatalf("singleObj parsed = (%+v, %v)", sSingle, err)
	}
}

func TestRenderAndRoundTrip(t *testing.T) {
	a := getAdapter(t, "hermes")
	if _, err := a.Render(nil); err == nil {
		t.Fatalf("Render(nil) expected error")
	}

	in := &adapter.Session{
		Cwd:   "/repo",
		Title: "RoundTrip",
		Events: []adapter.Event{
			{Kind: adapter.EventUserPrompt, Text: "prompt 1", Timestamp: "2026-01-01T00:00:00Z"},
			{Kind: adapter.EventUserInterjection, Text: "interject"},
			{Kind: adapter.EventAssistantReply, Text: "reply 1"},
			{Kind: adapter.EventToolUse, Tool: "read", Text: "file.go"},
			{Kind: adapter.EventFileEdit, Tool: "edit", Text: "diff"},
			{Kind: adapter.EventToolResult, Tool: "read", Text: "contents"},
			{Kind: adapter.EventCompactSummary, Text: "summary text"},
		},
	}
	raw, err := a.Render(in)
	if err != nil {
		t.Fatalf("Render err = %v", err)
	}
	parsed, err := a.Parse(raw)
	if err != nil {
		t.Fatalf("Parse rendered err = %v", err)
	}
	if parsed.ID == "" {
		t.Fatalf("expected generated UUID for empty session ID")
	}
	if parsed.Cwd != "/repo" || parsed.Title != "RoundTrip" {
		t.Fatalf("round-trip metadata mismatch: %+v", parsed)
	}
	if len(parsed.Events) != 7 {
		t.Fatalf("expected 7 round-trip events, got %d", len(parsed.Events))
	}
}

func TestDiscoverAndLocate(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HERMES_HOME", tmp)
	a := getAdapter(t, "hermes")

	// Nonexistent sessions dir returns nil, nil.
	refs, err := a.Discover()
	if err != nil || len(refs) != 0 {
		t.Fatalf("Discover(missing) = (%v, %v)", refs, err)
	}

	sessDir := filepath.Join(tmp, "sessions")
	if err := os.MkdirAll(filepath.Join(sessDir, "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Ignored file.
	if err := os.WriteFile(filepath.Join(sessDir, "notes.txt"), []byte("ignore"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Older JSONL file with CJK prompt and no embedded ID (falls back to filename).
	f1 := filepath.Join(sessDir, "fallback-id.jsonl")
	longCJK := strings.Repeat("中文测试", 40)
	if err := os.WriteFile(f1, []byte(`{"role":"user","text":"`+longCJK+`"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Now().Add(-2 * time.Hour)
	_ = os.Chtimes(f1, oldTime, oldTime)

	// Newer pretty-printed .json file in nested directory.
	f2 := filepath.Join(sessDir, "nested", "conv.json")
	pretty := "{\n  \"id\": \"pretty-2\",\n  \"cwd\": \"/app\",\n  \"messages\": [\n    {\"role\": \"user\", \"text\": \"newer session\"}\n  ]\n}"
	if err := os.WriteFile(f2, []byte(pretty), 0o644); err != nil {
		t.Fatal(err)
	}
	newTime := time.Now().Add(-5 * time.Minute)
	_ = os.Chtimes(f2, newTime, newTime)

	refs, err = a.Discover()
	if err != nil {
		t.Fatalf("Discover err = %v", err)
	}
	if len(refs) != 2 {
		t.Fatalf("expected 2 refs, got %d: %+v", len(refs), refs)
	}
	if refs[0].ID != "pretty-2" || refs[1].ID != "fallback-id" {
		t.Fatalf("unexpected sort/IDs: %+v", refs)
	}
	if !strings.HasSuffix(refs[1].Preview, "…") {
		t.Fatalf("expected CJK preview to be truncated with ellipsis, got %q", refs[1].Preview)
	}

	// Locate cases.
	if _, err := a.Locate("   "); err == nil {
		t.Fatalf("Locate(empty) expected error")
	}
	path, err := a.Locate("pretty-2")
	if err != nil || path != f2 {
		t.Fatalf("Locate(pretty-2) = (%q, %v), want %q", path, err, f2)
	}
	if _, err := a.Locate("nonexistent"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Locate(nonexistent) err = %v, want fs.ErrNotExist", err)
	}
}

func TestInstallSameCrossNilAndPathTraversal(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HERMES_HOME", tmp)
	a := getAdapter(t, "hermes")
	sessDir := filepath.Join(tmp, "sessions")

	// Empty session & raw -> error.
	if _, err := a.Install(nil, nil, "other", ""); err == nil {
		t.Fatalf("Install(nil, nil) expected error")
	}

	// Same-runtime install preserves raw bytes verbatim.
	rawSame := []byte(`{"type":"session","id":"same-1"}` + "\n" + `{"type":"user","text":"raw"}` + "\n")
	instSame, err := a.Install(&adapter.Session{ID: "same-1", Cwd: "/c"}, rawSame, "hermes", "")
	if err != nil {
		t.Fatalf("same-runtime Install err = %v", err)
	}
	gotBytes, err := os.ReadFile(instSame.Path)
	if err != nil || string(gotBytes) != string(rawSame) {
		t.Fatalf("same-runtime did not preserve raw bytes: %q", string(gotBytes))
	}

	// Cross-runtime install renders from Session IR and uses cwd override.
	instCross, err := a.Install(&adapter.Session{
		ID:     "cross-1",
		Events: []adapter.Event{{Kind: adapter.EventUserPrompt, Text: "hi"}},
	}, nil, "codex", "/override")
	if err != nil {
		t.Fatalf("cross-runtime Install err = %v", err)
	}
	if instCross.Cwd != "/override" || filepath.Dir(instCross.Path) != sessDir {
		t.Fatalf("unexpected cross-runtime Installed: %+v", instCross)
	}

	// Cross-runtime nil-session with valid raw (must NOT panic).
	rawPretty := []byte("{\n  \"id\": \"nil-sess-1\",\n  \"cwd\": \"/from-raw\",\n  \"messages\": [{\"role\": \"user\", \"text\": \"from raw\"}]\n}")
	instNilValid, err := a.Install(nil, rawPretty, "codex", "")
	if err != nil {
		t.Fatalf("cross-runtime nil-session valid raw err = %v", err)
	}
	if instNilValid.SessionID != "nil-sess-1" || instNilValid.Cwd != "/from-raw" {
		t.Fatalf("unexpected nil-session Installed: %+v", instNilValid)
	}

	// Cross-runtime nil-session with unparseable raw returns clean error (no panic).
	if _, err := a.Install(nil, []byte("not valid json at all"), "codex", ""); err == nil {
		t.Fatalf("expected error for unparseable raw with nil session")
	}

	// Same-runtime nil-session with raw bytes succeeds with generated UUID.
	instNilSame, err := a.Install(nil, rawSame, "hermes", "/dir")
	if err != nil || instNilSame.SessionID == "" {
		t.Fatalf("same-runtime nil-session err = %v, inst = %+v", err, instNilSame)
	}

	// Path-traversal sessionIDs must stay strictly inside sessDir.
	maliciousIDs := []string{
		"../../etc/passwd",
		"../escape",
		"sub/dir/sess",
		`a\..\b`,
		"..",
		".",
		"/leading/slash",
		"bad\x00id\x07",
	}
	for _, bad := range maliciousIDs {
		inst, err := a.Install(&adapter.Session{
			ID:     bad,
			Events: []adapter.Event{{Kind: adapter.EventUserPrompt, Text: "safe"}},
		}, nil, "codex", "/tmp")
		if err != nil {
			t.Fatalf("Install(%q) err = %v", bad, err)
		}
		if filepath.Dir(inst.Path) != sessDir {
			t.Fatalf("path traversal escaped sessionsDir for %q: got %q, want dir %q", bad, inst.Path, sessDir)
		}
		if strings.Contains(inst.SessionID, "/") || strings.Contains(inst.SessionID, "\\") || strings.Contains(inst.SessionID, "..") {
			t.Fatalf("unsanitized SessionID for %q: got %q", bad, inst.SessionID)
		}
	}
}

func TestRecordClassAndTruncateRunes(t *testing.T) {
	a := getAdapter(t, "cursor")
	for _, typ := range []string{"status", "metadata", "usage"} {
		if got := a.RecordClass(map[string]any{"type": typ}); got != adapter.RecordMetadata {
			t.Errorf("RecordClass(%q) = %q, want metadata", typ, got)
		}
	}
	for _, typ := range []string{"session", "user", "assistant", "tool_use", "tool_result", "summary", "compaction"} {
		if got := a.RecordClass(map[string]any{"type": typ}); got != adapter.RecordContent {
			t.Errorf("RecordClass(%q) = %q, want content", typ, got)
		}
	}
	if got := a.RecordClass(map[string]any{"type": "weird"}); got != adapter.RecordUnknown {
		t.Errorf("RecordClass(weird) = %q, want unknown", got)
	}
	if got := a.RecordClass(map[string]any{}); got != adapter.RecordUnknown {
		t.Errorf("RecordClass(empty) = %q, want unknown", got)
	}

	if got := truncateRunes("你好世界测试", 4); got != "你好世…" {
		t.Errorf("truncateRunes CJK = %q, want 你好世…", got)
	}
	if got := truncateRunes("你好", 1); got != "你" {
		t.Errorf("truncateRunes max=1 = %q, want 你", got)
	}
	if got := truncateRunes("  a  b  ", 0); got != "a b" {
		t.Errorf("truncateRunes max=0 = %q, want 'a b'", got)
	}
}
