package antigravity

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

func TestRegistrationsAndMetadata(t *testing.T) {
	cliReg := CLIRegistration()
	if cliReg.ID != CLIID || cliReg.Label != CLILabel {
		t.Fatalf("unexpected CLIRegistration: %+v", cliReg)
	}
	cli := cliReg.Create()
	if cli.ID() != CLIID || cli.Label() != CLILabel || len(cli.Aliases()) != 1 || cli.Aliases()[0] != "agy" {
		t.Fatalf("CLI metadata mismatch")
	}
	cliCaps := cli.Capabilities()
	if !cliCaps.CanDiscover || !cliCaps.CanParse || !cliCaps.CanRender || !cliCaps.CanLaunch || !cliCaps.CanSetup {
		t.Fatalf("unexpected CLI capabilities: %+v", cliCaps)
	}

	ideReg := IDERegistration()
	if ideReg.ID != IDEID || ideReg.Label != IDELabel {
		t.Fatalf("unexpected IDERegistration: %+v", ideReg)
	}
	ide := ideReg.Create()
	if ide.ID() != IDEID || ide.Label() != IDELabel || len(ide.Aliases()) != 2 {
		t.Fatalf("IDE metadata mismatch")
	}
	ideCaps := ide.Capabilities()
	if !ideCaps.CanDiscover || !ideCaps.CanParse || !ideCaps.CanRender || ideCaps.CanLaunch || !ideCaps.CanSetup {
		t.Fatalf("unexpected IDE capabilities: %+v", ideCaps)
	}
}

func TestSkillDirAndCommands(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	cli := NewCLI()
	if got, err := cli.SkillDir(); err != nil || got != filepath.Join(home, ".gemini", "antigravity-cli", "skills", "agit") {
		t.Fatalf("CLI SkillDir = (%q, %v)", got, err)
	}
	if got := cli.StartCommand("/work"); got != "agy" {
		t.Fatalf("CLI StartCommand = %q, want agy", got)
	}
	if got := cli.ResumeCommand("", "", "", "hi"); got != "" {
		t.Fatalf("CLI ResumeCommand(empty) = %q, want empty", got)
	}
	if got := cli.ResumeCommand("s'1", "", "", ""); got != `agy --resume 's'\''1'` {
		t.Fatalf("CLI ResumeCommand no prompt = %q", got)
	}
	if got := cli.ResumeCommand("s1", "", "", "run $(id)"); got != `agy --resume 's1' 'run $(id)'` {
		t.Fatalf("CLI ResumeCommand with prompt = %q", got)
	}

	ide := NewIDE()
	if got, err := ide.SkillDir(); err != nil || got != filepath.Join(home, ".gemini", "config", "skills", "agit") {
		t.Fatalf("IDE SkillDir = (%q, %v)", got, err)
	}
	if got := ide.StartCommand("/work"); got != "" {
		t.Fatalf("IDE StartCommand = %q, want empty", got)
	}
	if got := ide.ResumeCommand("s1", "", "/work", "hi"); got != "" {
		t.Fatalf("IDE ResumeCommand = %q, want empty", got)
	}
}

func TestDiscoverAndLocateCLIAndIDE(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	cli := NewCLI()
	ide := NewIDE()

	// Missing directories return nil, nil.
	if refs, err := cli.Discover(); err != nil || len(refs) != 0 {
		t.Fatalf("CLI Discover(missing) = (%v, %v)", refs, err)
	}
	if refs, err := ide.Discover(); err != nil || len(refs) != 0 {
		t.Fatalf("IDE Discover(missing) = (%v, %v)", refs, err)
	}

	// Populate CLI sessions dir.
	cliDir := filepath.Join(home, ".gemini", "antigravity-cli", "sessions")
	if err := os.MkdirAll(cliDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(cliDir, "ignore.md"), []byte("skip"), 0o644)

	fOld := filepath.Join(cliDir, "cli-old.jsonl")
	_ = os.WriteFile(fOld, []byte(`{"role":"user","text":"old cli prompt"}`+"\n"), 0o644)
	tOld := time.Now().Add(-1 * time.Hour)
	_ = os.Chtimes(fOld, tOld, tOld)

	fNew := filepath.Join(cliDir, "cli-new.json")
	_ = os.WriteFile(fNew, []byte("{\n  \"id\": \"cli-pretty\",\n  \"cwd\": \"/cli\",\n  \"messages\": [{\"role\": \"user\", \"text\": \"new cli prompt\"}]\n}"), 0o644)
	tNew := time.Now().Add(-1 * time.Minute)
	_ = os.Chtimes(fNew, tNew, tNew)

	refs, err := cli.Discover()
	if err != nil || len(refs) != 2 {
		t.Fatalf("CLI Discover = (%+v, %v)", refs, err)
	}
	if refs[0].ID != "cli-pretty" || refs[0].Runtime != CLIID || refs[1].ID != "cli-old" {
		t.Fatalf("CLI Discover order/IDs = %+v", refs)
	}

	if _, err := cli.Locate(""); err == nil {
		t.Fatalf("CLI Locate(empty) expected error")
	}
	if p, err := cli.Locate("cli-pretty"); err != nil || p != fNew {
		t.Fatalf("CLI Locate(cli-pretty) = (%q, %v)", p, err)
	}
	if _, err := cli.Locate("missing"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("CLI Locate(missing) err = %v, want fs.ErrNotExist", err)
	}

	// Populate IDE conversations dir.
	ideDir := filepath.Join(home, ".gemini", "antigravity", "conversations")
	if err := os.MkdirAll(ideDir, 0o755); err != nil {
		t.Fatal(err)
	}
	fIDE := filepath.Join(ideDir, "ide-1.json")
	_ = os.WriteFile(fIDE, []byte("[\n  {\"type\":\"session\",\"id\":\"ide-1\",\"title\":\"IDE Chat\"},\n  {\"role\":\"user\",\"text\":\"hello ide\"}\n]"), 0o644)

	ideRefs, err := ide.Discover()
	if err != nil || len(ideRefs) != 1 || ideRefs[0].ID != "ide-1" || ideRefs[0].Runtime != IDEID {
		t.Fatalf("IDE Discover = (%+v, %v)", ideRefs, err)
	}
	if p, err := ide.Locate("ide-1"); err != nil || p != fIDE {
		t.Fatalf("IDE Locate(ide-1) = (%q, %v)", p, err)
	}
}

func TestParseAndRender(t *testing.T) {
	cli := NewCLI()
	ide := NewIDE()

	// Empty.
	if s, err := cli.Parse(nil); err != nil || len(s.Events) != 0 {
		t.Fatalf("Parse(nil) = (%+v, %v)", s, err)
	}

	// JSONL + malformed lines.
	jsonl := strings.Join([]string{
		"bad line",
		`{"type":"session","id":"ag-1","cwd":"/ag","title":"AG"}`,
		`{"role":"user_prompt","text":"u1","timestamp":"2026-01-01T00:00:00Z"}`,
		`{"role":"model","content":"m1"}`,
		`{"type":"tool_use","tool":"grep","text":"pattern"}`,
		`{"type":"tool_result","tool":"grep","text":"match"}`,
		`{"type":"summary","summary":"sum"}`,
		"{broken",
	}, "\n")
	parsed, err := cli.Parse([]byte(jsonl))
	if err != nil || parsed.ID != "ag-1" || parsed.Cwd != "/ag" || parsed.Title != "AG" || len(parsed.Events) != 5 {
		t.Fatalf("Parse(jsonl) = (%+v, %v)", parsed, err)
	}

	// Pretty-printed JSON object with events array.
	prettyObj := `{
  "sessionId": "ide-pretty",
  "cwd": "/ide",
  "events": [
    {"kind": "user_prompt", "text": "question"},
    {"kind": "assistant_reply", "text": "answer"}
  ]
}`
	ideSess, err := ide.Parse([]byte(prettyObj))
	if err != nil || ideSess.ID != "ide-pretty" || len(ideSess.Events) != 2 {
		t.Fatalf("IDE Parse(prettyObj) = (%+v, %v)", ideSess, err)
	}

	// Pretty-printed JSON array.
	prettyArr := `[
  {"type":"session","id":"arr-1"},
  {"role":"user","text":"hi"},
  {"role":"assistant","text":"yo"}
]`
	arrSess, err := ide.Parse([]byte(prettyArr))
	if err != nil || arrSess.ID != "arr-1" || len(arrSess.Events) != 2 {
		t.Fatalf("IDE Parse(prettyArr) = (%+v, %v)", arrSess, err)
	}

	// Render nil error + full round-trip.
	if _, err := cli.Render(nil); err == nil {
		t.Fatalf("CLI Render(nil) expected error")
	}
	if _, err := ide.Render(nil); err == nil {
		t.Fatalf("IDE Render(nil) expected error")
	}

	raw, err := ide.Render(&adapter.Session{
		Cwd:   "/ide-cwd",
		Title: "IDE Title",
		Events: []adapter.Event{
			{Kind: adapter.EventUserPrompt, Text: "p1", Timestamp: "2026-01-01T00:00:00Z"},
			{Kind: adapter.EventUserInterjection, Text: "p2"},
			{Kind: adapter.EventAssistantReply, Text: "a1"},
			{Kind: adapter.EventToolUse, Tool: "sh", Text: "ls"},
			{Kind: adapter.EventFileEdit, Tool: "edit", Text: "patch"},
			{Kind: adapter.EventToolResult, Tool: "sh", Text: "out"},
			{Kind: adapter.EventCompactSummary, Text: "compact"},
		},
	})
	if err != nil {
		t.Fatalf("IDE Render err = %v", err)
	}
	rt, err := ide.Parse(raw)
	if err != nil || rt.ID == "" || rt.Cwd != "/ide-cwd" || len(rt.Events) != 7 {
		t.Fatalf("IDE round-trip = (%+v, %v)", rt, err)
	}
}

func TestInstallCLIAndIDEEdgeCases(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	cli := NewCLI()
	ide := NewIDE()
	cliDir := filepath.Join(home, ".gemini", "antigravity-cli", "sessions")
	ideDir := filepath.Join(home, ".gemini", "antigravity", "conversations")

	// Empty session and raw -> error.
	if _, err := cli.Install(nil, nil, "codex", ""); err == nil {
		t.Fatalf("CLI Install(nil, nil) expected error")
	}

	// Same-runtime raw passthrough.
	rawCLI := []byte(`{"type":"session","id":"cli-same"}` + "\n" + `{"type":"user","text":"raw"}` + "\n")
	instSame, err := cli.Install(&adapter.Session{ID: "cli-same", Cwd: "/c"}, rawCLI, CLIID, "")
	if err != nil {
		t.Fatalf("CLI same-runtime Install err = %v", err)
	}
	gotRaw, err := os.ReadFile(instSame.Path)
	if err != nil || string(gotRaw) != string(rawCLI) {
		t.Fatalf("CLI same-runtime raw mismatch: %q", string(gotRaw))
	}

	// Cross-runtime from Session IR on IDE.
	instIDE, err := ide.Install(&adapter.Session{
		ID:     "ide-cross",
		Events: []adapter.Event{{Kind: adapter.EventUserPrompt, Text: "hello"}},
	}, nil, CLIID, "/ide-work")
	if err != nil || instIDE.Runtime != IDEID || instIDE.Cwd != "/ide-work" || filepath.Dir(instIDE.Path) != ideDir {
		t.Fatalf("IDE cross-runtime Install = (%+v, %v)", instIDE, err)
	}

	// Cross-runtime nil-session with valid raw (must NOT panic).
	rawPretty := []byte("{\n  \"id\": \"from-raw-1\",\n  \"cwd\": \"/raw\",\n  \"messages\": [{\"role\": \"user\", \"text\": \"hi\"}]\n}")
	instNil, err := cli.Install(nil, rawPretty, "codex", "")
	if err != nil || instNil.SessionID != "from-raw-1" || instNil.Cwd != "/raw" {
		t.Fatalf("CLI nil-session valid raw = (%+v, %v)", instNil, err)
	}

	// Cross-runtime nil-session with unparseable raw returns clean error.
	if _, err := cli.Install(nil, []byte("<<<unparseable>>>"), "codex", ""); err == nil {
		t.Fatalf("CLI nil-session unparseable raw expected error")
	}

	// Path-traversal sessionID sanitization.
	for _, bad := range []string{"../../etc/passwd", "../out", "a/b/c", `x\..\y`, "..", ".", "bad\x00\x01id"} {
		inst, err := cli.Install(&adapter.Session{
			ID:     bad,
			Events: []adapter.Event{{Kind: adapter.EventUserPrompt, Text: "ok"}},
		}, nil, "codex", "/tmp")
		if err != nil {
			t.Fatalf("CLI Install(%q) err = %v", bad, err)
		}
		if filepath.Dir(inst.Path) != cliDir {
			t.Fatalf("CLI path traversal for %q: got %q, want dir %q", bad, inst.Path, cliDir)
		}
		if strings.Contains(inst.SessionID, "/") || strings.Contains(inst.SessionID, "\\") || strings.Contains(inst.SessionID, "..") {
			t.Fatalf("unsanitized CLI SessionID for %q: %q", bad, inst.SessionID)
		}
	}
}

func TestRecordClassAndTruncateRunes(t *testing.T) {
	cli := NewCLI()
	ide := NewIDE()

	for _, typ := range []string{"status", "metadata", "usage"} {
		if got := cli.RecordClass(map[string]any{"type": typ}); got != adapter.RecordMetadata {
			t.Errorf("CLI RecordClass(%q) = %q, want metadata", typ, got)
		}
	}
	for _, typ := range []string{"session", "user", "assistant", "model", "tool_use", "tool_result", "summary", "compaction"} {
		if got := ide.RecordClass(map[string]any{"type": typ}); got != adapter.RecordContent {
			t.Errorf("IDE RecordClass(%q) = %q, want content", typ, got)
		}
	}
	if got := cli.RecordClass(map[string]any{"type": "unknown_kind"}); got != adapter.RecordUnknown {
		t.Errorf("RecordClass(unknown_kind) = %q, want unknown", got)
	}

	if got := truncateRunes("你好世界测试", 4); got != "你好世…" {
		t.Errorf("truncateRunes CJK = %q, want 你好世…", got)
	}
	if got := truncateRunes("你好", 1); got != "你" {
		t.Errorf("truncateRunes max=1 = %q, want 你", got)
	}
	if got := truncateRunes("a   b", 0); got != "a b" {
		t.Errorf("truncateRunes max=0 = %q, want 'a b'", got)
	}
}
