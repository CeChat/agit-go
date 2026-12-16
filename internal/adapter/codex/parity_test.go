package codex

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CeChat/agit-go/internal/adapter"
)

func createCodexSQLite(t *testing.T, dbPath, sqlScript string) {
	t.Helper()
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not available")
	}
	cmd := exec.Command(pyBin, "-c", `
import sqlite3, sys
c = sqlite3.connect(sys.argv[1])
c.executescript(sys.argv[2])
c.commit()
c.close()
`, dbPath, sqlScript)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("sqlite setup failed: %v\n%s", err, string(out))
	}
}

func TestCodexSQLiteThreadsIndexAndArchivedSessions(t *testing.T) {
	codexHome := t.TempDir()
	t.Setenv("CODEX_HOME", codexHome)

	sessDir := filepath.Join(codexHome, "sessions", "2026", "12", "15")
	archDir := filepath.Join(codexHome, "archived_sessions")
	if err := os.MkdirAll(sessDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(archDir, 0o755); err != nil {
		t.Fatal(err)
	}

	activeRollout := filepath.Join(sessDir, "rollout-2026-12-15T01-00-00-tid-active.jsonl")
	archivedRollout := filepath.Join(archDir, "rollout-2026-12-10T01-00-00-tid-arch.jsonl")
	_ = os.WriteFile(activeRollout, []byte(`{"type":"session_meta","payload":{"id":"tid-active","cwd":"/repo/codex"}}`+"\n"), 0o644)
	_ = os.WriteFile(archivedRollout, []byte(`{"type":"session_meta","payload":{"id":"tid-arch","cwd":"/repo/codex"}}`+"\n"), 0o644)

	// Older state_3.sqlite and newer state_5.sqlite: IndexPathIn must pick state_5.sqlite.
	_ = os.WriteFile(filepath.Join(codexHome, "state_3.sqlite"), []byte{}, 0o644)
	dbPath := filepath.Join(codexHome, "state_5.sqlite")
	createCodexSQLite(t, dbPath, `
CREATE TABLE threads (
	id TEXT PRIMARY KEY,
	rollout_path TEXT,
	cwd TEXT,
	first_user_message TEXT,
	preview TEXT,
	thread_source TEXT,
	source TEXT,
	title TEXT,
	name TEXT,
	updated_at_ms INTEGER,
	archived INTEGER
);
INSERT INTO threads VALUES ('tid-active', '`+activeRollout+`', '/repo/codex', 'Implement SQLite index', '', 'user', 'cli', 'Index Title', 'Named Thread', 1765789200000, 0);
INSERT INTO threads VALUES ('tid-sub', '`+activeRollout+`', '/repo/codex', 'Subagent call', '', 'subagent', 'cli', '', '', 1765789300000, 0);
INSERT INTO threads VALUES ('tid-arch', '`+archivedRollout+`', '/repo/codex', 'Old archived', '', 'user', 'cli', '', '', 1765700000000, 1);
`)

	gotIdx, ok := IndexPathIn(codexHome)
	if !ok || gotIdx != dbPath {
		t.Fatalf("IndexPathIn = (%q, %v), want %q", gotIdx, ok, dbPath)
	}

	a := New()
	refs, err := a.Discover()
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	foundActive := false
	for _, r := range refs {
		if r.ID == "tid-sub" {
			t.Fatalf("subagent thread should be filtered from Discover: %+v", r)
		}
		if r.ID == "tid-active" {
			foundActive = true
			if r.Title != "Named Thread" {
				t.Fatalf("expected index name 'Named Thread', got %q", r.Title)
			}
		}
	}
	if !foundActive {
		t.Fatalf("tid-active missing from Discover: %+v", refs)
	}

	// Locate must find archived_sessions thread by ID.
	loc, err := a.Locate("tid-arch")
	if err != nil || loc != archivedRollout {
		t.Fatalf("Locate(tid-arch) = (%q, %v), want %q", loc, err, archivedRollout)
	}
}

func TestCodexLineageStreamForkReconstruction(t *testing.T) {
	codexHome := t.TempDir()
	t.Setenv("CODEX_HOME", codexHome)

	archDir := filepath.Join(codexHome, "archived_sessions")
	sessDir := filepath.Join(codexHome, "sessions")
	_ = os.MkdirAll(archDir, 0o755)
	_ = os.MkdirAll(sessDir, 0o755)

	parentHeader := `{"type":"session_meta","payload":{"id":"parent-1","cwd":"/repo"}}` + "\n"
	parentBody1 := `{"type":"event_msg","payload":{"type":"user_message","message":"Initial prompt"}}` + "\n"
	parentBody2 := `{"type":"event_msg","payload":{"type":"agent_message","message":"Initial reply"}}` + "\n"
	parentExtra := `{"type":"event_msg","payload":{"type":"user_message","message":"Post-fork parent turn (excluded)"}}` + "\n"
	cutOffset := len(parentHeader) + len(parentBody1) + len(parentBody2)

	parentPath := filepath.Join(archDir, "rollout-2026-12-01T00-00-00-parent-1.jsonl")
	_ = os.WriteFile(parentPath, []byte(parentHeader+parentBody1+parentBody2+parentExtra), 0o644)

	childPath := filepath.Join(sessDir, "rollout-2026-12-15T00-00-00-child-1.jsonl")
	childContent := strings.Join([]string{
		`{"type":"session_meta","payload":{"id":"child-1","cwd":"/repo","history_mode":"paginated","forked_from_id":"parent-1","history_base":{"thread_id":"parent-1","end_ordinal_exclusive":2,"end_byte_offset":` + itoa(cutOffset) + `}}}`,
		`{"type":"event_msg","payload":{"type":"user_message","message":"Forked follow-up"}}`,
	}, "\n") + "\n"
	_ = os.WriteFile(childPath, []byte(childContent), 0o644)

	a := New()
	sess, err := a.ParseFileWithLineage(childPath)
	if err != nil {
		t.Fatalf("ParseFileWithLineage: %v", err)
	}
	if sess.ID != "child-1" {
		t.Fatalf("sess.ID = %q, want child-1", sess.ID)
	}
	if len(sess.Events) != 3 {
		t.Fatalf("expected 3 reconstructed events (2 parent + 1 child), got %d: %+v", len(sess.Events), sess.Events)
	}
	if sess.Events[0].Kind != adapter.EventUserPrompt || sess.Events[0].Text != "Initial prompt" ||
		sess.Events[2].Text != "Forked follow-up" {
		t.Fatalf("unexpected reconstructed events: %+v", sess.Events)
	}
}

func TestCodexProviderLocalizationAndResumeFlags(t *testing.T) {
	// 1. Unregistered "OpenAI" display label -> localized to "openai".
	rawOpenAI := []byte(`{"type":"session_meta","payload":{"id":"s1","model_provider":"OpenAI","base_instructions":"keep"}}` + "\n" + `{"type":"event_msg","payload":{"type":"user_message","message":"hi"}}` + "\n")
	if got := HeaderProvider(rawOpenAI); got != "OpenAI" {
		t.Fatalf("HeaderProvider = %q", got)
	}
	loc, changed := LocalizeProvider(rawOpenAI, "", false)
	if !changed || HeaderProvider(loc) != "openai" {
		t.Fatalf("LocalizeProvider(OpenAI, false) = (%v, %q)", changed, HeaderProvider(loc))
	}
	if _, changed := LocalizeProvider(rawOpenAI, "", true); changed {
		t.Fatalf("LocalizeProvider should not rewrite registered OpenAI")
	}

	// 2. Synthesized agit header takes configured provider.
	rawAgit := []byte(`{"type":"session_meta","payload":{"id":"s2","originator":"agit","model_provider":"openai"}}` + "\n")
	locAgit, changed := LocalizeProvider(rawAgit, "custom-proxy", false)
	if !changed || HeaderProvider(locAgit) != "custom-proxy" {
		t.Fatalf("LocalizeProvider(agit) = (%v, %q)", changed, HeaderProvider(locAgit))
	}

	// 3. ResumeCommandWithProvider emits -c model_provider="openai" for unregistered OpenAI.
	a := New()
	cmd := a.ResumeCommandWithProvider("s1", "", "/repo", "go on", "OpenAI", map[string]bool{})
	if !strings.Contains(cmd, `-c 'model_provider="openai"'`) || !strings.Contains(cmd, "resume 's1'") {
		t.Fatalf("ResumeCommandWithProvider = %q", cmd)
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var digits [20]byte
	i := len(digits)
	for n > 0 {
		i--
		digits[i] = byte('0' + n%10)
		n /= 10
	}
	return string(digits[i:])
}
