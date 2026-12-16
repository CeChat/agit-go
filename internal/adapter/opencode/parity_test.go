package opencode

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/CeChat/agit-go/internal/adapter"
)

func createOpenCodeV2DB(t *testing.T, dbPath string) {
	t.Helper()
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not available")
	}
	script := `
import sqlite3, sys
con = sqlite3.connect(sys.argv[1])
con.executescript("""
CREATE TABLE session (
	id TEXT PRIMARY KEY,
	project_id TEXT,
	parent_id TEXT,
	directory TEXT,
	title TEXT,
	version TEXT,
	time_created INTEGER,
	time_updated INTEGER
);
CREATE TABLE session_v2 (
	id TEXT PRIMARY KEY,
	project_id TEXT,
	parent_id TEXT,
	directory TEXT,
	title TEXT,
	version TEXT,
	time_created INTEGER,
	time_updated INTEGER
);
CREATE TABLE session_message (
	id TEXT PRIMARY KEY,
	session_id TEXT,
	type TEXT,
	seq INTEGER,
	time_created INTEGER,
	data TEXT
);
CREATE TABLE session_part (
	message_id TEXT,
	session_id TEXT,
	ordinal INTEGER,
	type TEXT,
	data TEXT
);
-- Migrated session present in both session and session_v2: V2 must win.
INSERT INTO session VALUES ('oc-root-1', 'p1', NULL, '/repo/old', 'Legacy Title', '1', 1765700000000, 1765700001000);
INSERT INTO session_v2 VALUES ('oc-root-1', 'p1', NULL, '/repo/v2', 'V2 Authoritative Title', '2', 1765700000000, 1765700050000);
INSERT INTO session_v2 VALUES ('oc-sub-1', 'p1', 'oc-root-1', '/repo/v2', 'Subagent Child', '2', 1765700010000, 1765700060000);

INSERT INTO session_message VALUES ('m1', 'oc-root-1', 'user', 1, 1765700001000, '{"role":"user"}');
INSERT INTO session_message VALUES ('m2', 'oc-root-1', 'assistant', 2, 1765700002000, '{"role":"assistant","modelID":"claude-sonnet-4"}');
INSERT INTO session_part VALUES ('m1', 'oc-root-1', 0, 'text', '{"type":"text","text":"Hello V2 schema"}');
INSERT INTO session_part VALUES ('m2', 'oc-root-1', 0, 'text', '{"type":"text","text":"V2 response from session_part"}');

INSERT INTO session_message VALUES ('sm1', 'oc-sub-1', 'user', 1, 1765700011000, '{"role":"user"}');
INSERT INTO session_part VALUES ('sm1', 'oc-sub-1', 0, 'text', '{"type":"text","text":"Subagent task"}');
""")
con.commit()
con.close()
`
	cmd := exec.Command(pyBin, "-c", script, dbPath)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("createOpenCodeV2DB: %v\n%s", err, string(out))
	}
}

func TestOpenCodeV2SchemaSubagentsAndImportHelper(t *testing.T) {
	xdg := t.TempDir()
	t.Setenv("XDG_DATA_HOME", xdg)
	t.Setenv("OPENCODE_DB", "")

	dataDir := filepath.Join(xdg, "opencode")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(dataDir, "opencode.db")
	createOpenCodeV2DB(t, dbPath)

	a := New()
	refs, err := a.Discover()
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if len(refs) != 2 {
		t.Fatalf("expected 2 unique sessions (V2 deduplicated over legacy), got %d: %+v", len(refs), refs)
	}

	var rootRef *adapter.SessionRef
	for i := range refs {
		if refs[i].ID == "oc-root-1" {
			rootRef = &refs[i]
		}
	}
	if rootRef == nil || rootRef.Title != "V2 Authoritative Title" || rootRef.Cwd != "/repo/v2" {
		t.Fatalf("V2 precedence failed: %+v", rootRef)
	}

	raw, err := os.ReadFile(rootRef.Path)
	if err != nil {
		t.Fatalf("read exported cache: %v", err)
	}
	sess, err := a.Parse(raw)
	if err != nil {
		t.Fatalf("Parse V2 export: %v", err)
	}
	if len(sess.Events) != 2 || sess.Events[0].Text != "Hello V2 schema" || sess.Events[1].Text != "V2 response from session_part" {
		t.Fatalf("unexpected V2 events: %+v", sess.Events)
	}

	// Subagent & root filtering.
	subs, err := a.DiscoverSubagents("oc-root-1")
	if err != nil || len(subs) != 1 || subs[0].ID != "oc-sub-1" {
		t.Fatalf("DiscoverSubagents = (%+v, %v)", subs, err)
	}
	roots, err := a.DiscoverRootSessions()
	if err != nil || len(roots) != 1 || roots[0].ID != "oc-root-1" {
		t.Fatalf("DiscoverRootSessions = (%+v, %v)", roots, err)
	}

	// OPENCODE_DB resolution.
	t.Setenv("OPENCODE_DB", ":memory:")
	if got := ResolveDBPath(dataDir); got != "" {
		t.Fatalf("ResolveDBPath(:memory:) = %q, want empty", got)
	}
	t.Setenv("OPENCODE_DB", "custom.db")
	if got := ResolveDBPath(dataDir); got != filepath.Join(dataDir, "custom.db") {
		t.Fatalf("ResolveDBPath(custom.db) = %q", got)
	}

	// ImportCommand helper.
	if got := ImportCommand("/tmp/s.json", true); !reflect.DeepEqual(got, []string{"opencode", "session", "import", "/tmp/s.json"}) {
		t.Fatalf("ImportCommand(v2) = %v", got)
	}
	if got := ImportCommand("/tmp/s.json", false); !reflect.DeepEqual(got, []string{"opencode", "import", "/tmp/s.json"}) {
		t.Fatalf("ImportCommand(classic) = %v", got)
	}
}
