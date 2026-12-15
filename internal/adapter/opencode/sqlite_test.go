package opencode

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/CeChat/agit-go/internal/adapter"
)

func TestSQLiteDiscoverLocateAndParse(t *testing.T) {
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not available in test environment")
	}

	tmp := t.TempDir()
	xdgData := filepath.Join(tmp, "xdg_data")
	ocDir := filepath.Join(xdgData, "opencode")
	if err := os.MkdirAll(ocDir, 0o755); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(ocDir, "opencode.db")

	setupScript := `import json, sqlite3, sys
db = sys.argv[1]
con = sqlite3.connect(db)
cur = con.cursor()
cur.executescript("""
CREATE TABLE session (
    id TEXT PRIMARY KEY,
    project_id TEXT NOT NULL,
    parent_id TEXT,
    slug TEXT NOT NULL,
    directory TEXT NOT NULL,
    title TEXT NOT NULL,
    version TEXT NOT NULL,
    time_created INTEGER NOT NULL,
    time_updated INTEGER NOT NULL
);
CREATE TABLE message (
    id TEXT PRIMARY KEY,
    session_id TEXT NOT NULL,
    time_created INTEGER NOT NULL,
    time_updated INTEGER NOT NULL,
    data TEXT NOT NULL
);
CREATE TABLE part (
    id TEXT PRIMARY KEY,
    message_id TEXT NOT NULL,
    session_id TEXT NOT NULL,
    time_created INTEGER NOT NULL,
    time_updated INTEGER NOT NULL,
    data TEXT NOT NULL
);
""")
cur.execute(
    "INSERT INTO session VALUES (?,?,?,?,?,?,?,?,?)",
    ("ses_sqlite_001", "proj_1", "", "calm-otter", "/tmp/demo-repo", "Fix stats.py bugs", "1.19.6", 1797323000000, 1797323100000),
)
cur.execute(
    "INSERT INTO message VALUES (?,?,?,?,?)",
    ("msg_u1", "ses_sqlite_001", 1797323001000, 1797323001000, json.dumps({"role": "user", "time": {"created": 1797323001000}})),
)
cur.execute(
    "INSERT INTO part VALUES (?,?,?,?,?,?)",
    ("prt_1", "msg_u1", "ses_sqlite_001", 1797323001000, 1797323001000, json.dumps({"type": "text", "text": "Fix the median bug in stats.py"})),
)
cur.execute(
    "INSERT INTO message VALUES (?,?,?,?,?)",
    ("msg_a1", "ses_sqlite_001", 1797323002000, 1797323005000, json.dumps({"role": "assistant", "time": {"created": 1797323002000}})),
)
cur.execute(
    "INSERT INTO part VALUES (?,?,?,?,?,?)",
    ("prt_2", "msg_a1", "ses_sqlite_001", 1797323002000, 1797323002000, json.dumps({"type": "reasoning", "text": "Checking integer division in median()"})),
)
cur.execute(
    "INSERT INTO part VALUES (?,?,?,?,?,?)",
    ("prt_3", "msg_a1", "ses_sqlite_001", 1797323003000, 1797323003000, json.dumps({
        "type": "tool",
        "tool": "edit",
        "state": {"status": "completed", "input": {"filePath": "stats.py"}, "output": "Updated stats.py"}
    })),
)
cur.execute(
    "INSERT INTO part VALUES (?,?,?,?,?,?)",
    ("prt_4", "msg_a1", "ses_sqlite_001", 1797323005000, 1797323005000, json.dumps({"type": "text", "text": "Fixed median() and all tests pass."})),
)
con.commit()
con.close()
`
	if out, err := exec.Command(pyBin, "-c", setupScript, dbPath).CombinedOutput(); err != nil {
		t.Fatalf("create test opencode.db: %v\n%s", err, out)
	}

	t.Setenv("XDG_DATA_HOME", xdgData)
	a := New()

	refs, err := a.Discover()
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if len(refs) != 1 {
		t.Fatalf("expected 1 session ref, got %d", len(refs))
	}
	ref := refs[0]
	if ref.ID != "ses_sqlite_001" {
		t.Fatalf("ID = %q, want ses_sqlite_001", ref.ID)
	}
	if ref.Title != "Fix stats.py bugs" {
		t.Fatalf("Title = %q, want Fix stats.py bugs", ref.Title)
	}
	if ref.Cwd != "/tmp/demo-repo" {
		t.Fatalf("Cwd = %q, want /tmp/demo-repo", ref.Cwd)
	}

	locPath, err := a.Locate("ses_sqlite_001")
	if err != nil {
		t.Fatalf("Locate: %v", err)
	}
	if locPath != ref.Path {
		t.Fatalf("Locate path = %q, want %q", locPath, ref.Path)
	}

	raw, err := os.ReadFile(locPath)
	if err != nil {
		t.Fatalf("ReadFile cached export: %v", err)
	}
	sess, err := a.Parse(raw)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if sess.ID != "ses_sqlite_001" || sess.Cwd != "/tmp/demo-repo" {
		t.Fatalf("parsed session metadata mismatch: %+v", sess)
	}

	var gotUser, gotThink, gotToolUse, gotToolRes, gotAsst int
	for _, ev := range sess.Events {
		switch ev.Kind {
		case adapter.EventUserPrompt:
			gotUser++
			if ev.Timestamp == "" {
				t.Errorf("expected non-empty timestamp on user event")
			}
		case adapter.EventOther:
			gotThink++
		case adapter.EventToolUse:
			gotToolUse++
		case adapter.EventToolResult:
			gotToolRes++
		case adapter.EventAssistantReply:
			gotAsst++
		}
	}
	if gotUser != 1 || gotThink != 1 || gotToolUse != 1 || gotToolRes != 1 || gotAsst != 1 {
		t.Fatalf("event counts mismatch: user=%d think=%d toolUse=%d toolRes=%d asst=%d",
			gotUser, gotThink, gotToolUse, gotToolRes, gotAsst)
	}

	// Second Discover should hit the fresh cache cleanly.
	refs2, err := a.Discover()
	if err != nil || len(refs2) != 1 || refs2[0].Path != ref.Path {
		t.Fatalf("cached Discover failed: refs=%+v err=%v", refs2, err)
	}

	// Updating time_updated and adding a new message in opencode.db should invalidate and refresh cache.
	updateScript := `import json, sqlite3, sys
db = sys.argv[1]
con = sqlite3.connect(db)
cur = con.cursor()
cur.execute("UPDATE session SET title=?, time_updated=? WHERE id=?", ("Fix stats.py bugs (v2)", 1797323200000, "ses_sqlite_001"))
cur.execute("INSERT INTO message VALUES (?,?,?,?,?)", ("msg_u2", "ses_sqlite_001", 1797323150000, 1797323150000, json.dumps({"role": "user", "time": {"created": 1797323150000}})))
cur.execute("INSERT INTO part VALUES (?,?,?,?,?,?)", ("prt_5", "msg_u2", "ses_sqlite_001", 1797323150000, 1797323150000, json.dumps({"type": "text", "text": "Thanks!"})))
con.commit()
con.close()
`
	if out, err := exec.Command(pyBin, "-c", updateScript, dbPath).CombinedOutput(); err != nil {
		t.Fatalf("update test opencode.db: %v\n%s", err, out)
	}
	refs3, err := a.Discover()
	if err != nil || len(refs3) != 1 {
		t.Fatalf("refreshed Discover failed: refs=%+v err=%v", refs3, err)
	}
	if refs3[0].Title != "Fix stats.py bugs (v2)" {
		t.Fatalf("refreshed Title = %q, want v2", refs3[0].Title)
	}
	raw3, err := os.ReadFile(refs3[0].Path)
	if err != nil {
		t.Fatalf("ReadFile refreshed cache: %v", err)
	}
	sess3, err := a.Parse(raw3)
	if err != nil || len(sess3.Events) != 6 {
		t.Fatalf("expected 6 events after cache refresh, got %d (err=%v)", len(sess3.Events), err)
	}
}

func TestSQLiteCoexistenceWithLegacyFiles(t *testing.T) {
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not available in test environment")
	}

	tmp := t.TempDir()
	xdgData := filepath.Join(tmp, "xdg_data")
	ocDir := filepath.Join(xdgData, "opencode")
	legacyJSONDir := filepath.Join(ocDir, "storage", "session")
	legacyJSONLDir := filepath.Join(ocDir, "sessions")
	if err := os.MkdirAll(legacyJSONDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(legacyJSONLDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Legacy storage/session/*.json
	if err := os.WriteFile(
		filepath.Join(legacyJSONDir, "ses_legacy_json.json"),
		[]byte(`{"id":"ses_legacy_json","directory":"/tmp/leg1","title":"Legacy JSON","messages":[{"role":"user","text":"hello json"}]}`),
		0o644,
	); err != nil {
		t.Fatal(err)
	}
	// Legacy sessions/*.jsonl
	if err := os.WriteFile(
		filepath.Join(legacyJSONLDir, "ses_legacy_jsonl.jsonl"),
		[]byte(`{"type":"session","id":"ses_legacy_jsonl","directory":"/tmp/leg2","title":"Legacy JSONL"}`+"\n"+`{"role":"user","text":"hello jsonl"}`+"\n"),
		0o644,
	); err != nil {
		t.Fatal(err)
	}

	// SQLite opencode.db with a distinct session
	dbPath := filepath.Join(ocDir, "opencode.db")
	setupScript := `import json, sqlite3, sys
con = sqlite3.connect(sys.argv[1])
con.executescript("""
CREATE TABLE session (id TEXT PRIMARY KEY, project_id TEXT, parent_id TEXT, slug TEXT, directory TEXT, title TEXT, version TEXT, time_created INTEGER, time_updated INTEGER);
CREATE TABLE message (id TEXT PRIMARY KEY, session_id TEXT, time_created INTEGER, time_updated INTEGER, data TEXT);
CREATE TABLE part (id TEXT PRIMARY KEY, message_id TEXT, session_id TEXT, time_created INTEGER, time_updated INTEGER, data TEXT);
""")
con.execute("INSERT INTO session VALUES ('ses_db_new','p','','s','/tmp/db','DB Session','1.19.6',1797325000000,1797325000000)")
con.execute("INSERT INTO message VALUES ('m1','ses_db_new',1797325000000,1797325000000,?)", (json.dumps({"role":"user","time":{"created":1797325000000}}),))
con.execute("INSERT INTO part VALUES ('p1','m1','ses_db_new',1797325000000,1797325000000,?)", (json.dumps({"type":"text","text":"from sqlite"}),))
con.commit()
con.close()
`
	if out, err := exec.Command(pyBin, "-c", setupScript, dbPath).CombinedOutput(); err != nil {
		t.Fatalf("create db: %v\n%s", err, out)
	}

	t.Setenv("XDG_DATA_HOME", xdgData)
	a := New()
	refs, err := a.Discover()
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if len(refs) != 3 {
		t.Fatalf("expected 3 sessions (1 sqlite + 2 legacy), got %d: %+v", len(refs), refs)
	}
	for _, id := range []string{"ses_db_new", "ses_legacy_json", "ses_legacy_jsonl"} {
		if _, err := a.Locate(id); err != nil {
			t.Fatalf("Locate(%q) failed: %v", id, err)
		}
	}
}

func TestSQLiteOpencodeCLIFallbackAndBannerStripping(t *testing.T) {
	tmp := t.TempDir()
	binDir := filepath.Join(tmp, "bin")
	xdgData := filepath.Join(tmp, "xdg_data")
	ocDir := filepath.Join(xdgData, "opencode")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(ocDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Create an empty marker opencode.db so discoverSQLite triggers.
	if err := os.WriteFile(filepath.Join(ocDir, "opencode.db"), []byte("placeholder"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Fake opencode CLI that mimics real v1.19 `session list --format json` and `export <id>` (with leading banner).
	fakeOC := filepath.Join(binDir, "opencode")
	script := `#!/bin/sh
if [ "$1" = "session" ] && [ "$2" = "list" ]; then
  printf '[{"id":"ses_cli_1","title":"CLI Exported","directory":"/tmp/cli-ws","time":{"created":1797326000000,"updated":1797326010000}}]\n'
  exit 0
fi
if [ "$1" = "export" ] && [ "$2" = "ses_cli_1" ]; then
  printf 'Exporting session: ses_cli_1\n'
  printf '{"info":{"id":"ses_cli_1","title":"CLI Exported","directory":"/tmp/cli-ws"},"messages":[{"info":{"role":"user","time":{"created":1797326000000}},"parts":[{"type":"text","text":"run tests"}]},{"info":{"role":"assistant","time":{"created":1797326005000}},"parts":[{"type":"tool","tool":"bash","state":{"input":{"command":"pytest"},"error":"exit 1"}}]}]}\n'
  exit 0
fi
exit 1
`
	if err := os.WriteFile(fakeOC, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	// Restrict PATH to binDir only so sqlite3 and python3 are unavailable and opencode CLI fallback is exercised.
	t.Setenv("PATH", binDir)
	t.Setenv("XDG_DATA_HOME", xdgData)

	a := New()
	refs, err := a.Discover()
	if err != nil {
		t.Fatalf("Discover via opencode CLI fallback: %v", err)
	}
	if len(refs) != 1 || refs[0].ID != "ses_cli_1" || refs[0].Cwd != "/tmp/cli-ws" {
		t.Fatalf("unexpected CLI fallback refs: %+v", refs)
	}

	locPath, err := a.Locate("ses_cli_1")
	if err != nil {
		t.Fatalf("Locate via opencode CLI fallback: %v", err)
	}
	raw, err := os.ReadFile(locPath)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	sess, err := a.Parse(raw)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(sess.Events) != 3 {
		t.Fatalf("expected 3 events (user + tool_use + tool_result error), got %d: %+v", len(sess.Events), sess.Events)
	}
	if sess.Events[2].Kind != adapter.EventToolResult || sess.Events[2].Text != "exit 1" {
		t.Fatalf("expected tool error result, got %+v", sess.Events[2])
	}

	// Also verify Parse() directly handles raw opencode export output containing the banner prefix.
	withBanner := []byte("Exporting session: ses_banner_1\n" + `{"info":{"id":"ses_banner_1","directory":"/tmp/b"},"messages":[{"info":{"role":"user"},"parts":[{"type":"text","text":"hi"}]}]}`)
	bannerSess, err := a.Parse(withBanner)
	if err != nil || bannerSess.ID != "ses_banner_1" || len(bannerSess.Events) != 1 {
		t.Fatalf("Parse with banner failed: sess=%+v err=%v", bannerSess, err)
	}
}
