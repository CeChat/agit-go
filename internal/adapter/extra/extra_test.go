package extra

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CeChat/agit-go/internal/adapter"
)

func runPySQLite(t *testing.T, dbPath string, sqlScript string) {
	t.Helper()
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not available for SQLite fixture creation")
	}
	cmd := exec.Command(pyBin, "-c", `
import sqlite3, sys
conn = sqlite3.connect(sys.argv[1])
conn.executescript(sys.argv[2])
conn.commit()
conn.close()
`, dbPath, sqlScript)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("create sqlite fixture %s: %v\n%s", dbPath, err, string(out))
	}
}

func TestAllEightRegistrationsAndCapabilities(t *testing.T) {
	regs := Registrations()
	if len(regs) != 8 {
		t.Fatalf("len(Registrations()) = %d, want 8", len(regs))
	}
	want := map[string]struct {
		label     string
		canLaunch bool
		canSetup  bool
	}{
		"cursor":         {"Cursor", false, true},
		"claude-desktop": {"Claude Desktop", false, false},
		"hermes":         {"Hermes", true, true},
		"openclaw":       {"OpenClaw", true, true},
		"workbuddy":      {"WorkBuddy", true, true},
		"doubao-work":    {"Doubao Work", false, false},
		"trae":           {"Trae", false, false},
		"trae-cn":        {"Trae CN", false, false},
	}
	for _, r := range regs {
		exp, ok := want[r.ID]
		if !ok {
			t.Fatalf("unexpected runtime %q", r.ID)
		}
		a := r.Create()
		if a.ID() != r.ID || a.Label() != exp.label {
			t.Fatalf("%s metadata mismatch: id=%q label=%q", r.ID, a.ID(), a.Label())
		}
		caps := a.Capabilities()
		if !caps.CanDiscover || !caps.CanParse || !caps.CanRender || caps.CanLaunch != exp.canLaunch || caps.CanSetup != exp.canSetup {
			t.Fatalf("%s caps = %+v, want launch=%v setup=%v", r.ID, caps, exp.canLaunch, exp.canSetup)
		}
	}
}

func TestCursorNativeDiscoverySubagentsAndParsing(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	if got := CursorSlug("/Users/nana/Projects/AgentGit"); got != "Users-nana-Projects-AgentGit" {
		t.Fatalf("CursorSlug = %q", got)
	}

	projDir := filepath.Join(home, ".cursor", "projects", "Users-nana-Projects-AgentGit", "agent-transcripts")
	mainDir := filepath.Join(projDir, "cur-main-1")
	subDir := filepath.Join(mainDir, "subagents")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}

	mainJSONL := strings.Join([]string{
		`{"role":"user","message":{"content":[{"type":"text","text":"<timestamp>2026-12-15T01:00:00Z</timestamp>\nRefactor cursor parser"}]}}`,
		`{"role":"assistant","message":{"content":[{"type":"text","text":"Checking files."},{"type":"tool_use","name":"read_file","input":{"path":"cursor.go"}}]}}`,
		`{"type":"turn_ended","status":"completed"}`,
	}, "\n") + "\n"
	subJSONL := `{"role":"user","message":{"content":[{"type":"text","text":"Subagent audit task"}]}}` + "\n" +
		`{"role":"assistant","message":{"content":[{"type":"text","text":"Audit clean."}]}}` + "\n"

	if err := os.WriteFile(filepath.Join(mainDir, "cur-main-1.jsonl"), []byte(mainJSONL), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subDir, "cur-sub-1.jsonl"), []byte(subJSONL), 0o644); err != nil {
		t.Fatal(err)
	}

	a := NewCursor()
	refs, err := a.Discover()
	if err != nil {
		t.Fatalf("Cursor.Discover: %v", err)
	}
	if len(refs) != 2 {
		t.Fatalf("expected 2 Cursor sessions (main + subagent), got %d: %+v", len(refs), refs)
	}

	mainPath, err := a.Locate("cur-main-1")
	if err != nil || !strings.HasSuffix(mainPath, "cur-main-1.jsonl") {
		t.Fatalf("Cursor.Locate(cur-main-1) = (%q, %v)", mainPath, err)
	}
	subPath, err := a.Locate("cur-sub-1")
	if err != nil || !strings.Contains(subPath, "subagents") {
		t.Fatalf("Cursor.Locate(cur-sub-1) = (%q, %v)", subPath, err)
	}

	raw, _ := os.ReadFile(mainPath)
	sess, err := a.ParseAt(mainPath, raw)
	if err != nil {
		t.Fatalf("Cursor.ParseAt: %v", err)
	}
	if sess.ID != "cur-main-1" {
		t.Fatalf("ParseAt ID = %q, want cur-main-1", sess.ID)
	}
	if len(sess.Events) != 4 {
		t.Fatalf("expected 4 events (user, reply, tool_use, turn_end), got %d: %+v", len(sess.Events), sess.Events)
	}
	if sess.Events[0].Timestamp != "2026-12-15T01:00:00Z" || sess.Events[0].Text != "Refactor cursor parser" {
		t.Fatalf("timestamp tag extraction failed: %+v", sess.Events[0])
	}
	if sess.Events[2].Kind != adapter.EventToolUse || sess.Events[2].Tool != "read_file" {
		t.Fatalf("tool_use event mismatch: %+v", sess.Events[2])
	}
	if sess.Events[3].Kind != adapter.EventTurnEnd {
		t.Fatalf("expected turn_end event, got %+v", sess.Events[3])
	}
}

func TestClaudeDesktopFamilyAndResumeURI(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")

	a := NewClaudeDesktop()
	if uri := ClaudeDesktopResumeURI("01941234-5678-7000-8000-000000000001"); uri != "claude://resume?session=01941234-5678-7000-8000-000000000001" {
		t.Fatalf("ResumeURI = %q", uri)
	}
	trigger, fallback := a.HandOffCommands("sess-1", "/workspace/app")
	if !strings.Contains(trigger, "claude://resume?session=sess-1") {
		t.Fatalf("unexpected trigger: %q", trigger)
	}
	if !strings.Contains(fallback, "claude --resume 'sess-1'") {
		t.Fatalf("unexpected fallback: %q", fallback)
	}

	// Read side returns empty so claude-code owns discovery without duplicates.
	if refs, err := a.Discover(); err != nil || len(refs) != 0 {
		t.Fatalf("ClaudeDesktop.Discover = (%v, %v), want empty", refs, err)
	}
	if _, err := a.Locate("sess-1"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("ClaudeDesktop.Locate err = %v, want fs.ErrNotExist", err)
	}

	// Render -> Parse round-trip uses claude-code format family and labels runtime as claude-desktop.
	raw, err := a.Render(&adapter.Session{
		ID:      "cd-1",
		Runtime: "claude-desktop",
		Cwd:     "/workspace/app",
		Events: []adapter.Event{
			{Kind: adapter.EventUserPrompt, Text: "Hello Desktop"},
			{Kind: adapter.EventAssistantReply, Text: "Hi from Claude Desktop"},
		},
	})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	parsed, err := a.Parse(raw)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if parsed.Runtime != "claude-desktop" || parsed.ID != "cd-1" || len(parsed.Events) != 2 {
		t.Fatalf("Parse mismatch: %+v", parsed)
	}
}

func TestHermesStateDBAndJSONLDiscovery(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HERMES_HOME", dir)

	dbPath := filepath.Join(dir, "state.db")
	runPySQLite(t, dbPath, `
CREATE TABLE sessions (
	id TEXT PRIMARY KEY,
	source TEXT,
	cwd TEXT,
	started_at REAL,
	ended_at REAL,
	last_activity_at REAL,
	parent_session_id TEXT,
	title TEXT
);
CREATE TABLE messages (
	id INTEGER PRIMARY KEY,
	session_id TEXT,
	role TEXT,
	content TEXT,
	tool_calls TEXT,
	tool_name TEXT,
	timestamp REAL
);
INSERT INTO sessions VALUES ('hermes-db-1', 'cli', '/repo/hermes', 1765700000.0, NULL, 1765700100.0, NULL, 'Hermes SQLite Session');
INSERT INTO messages VALUES (1, 'hermes-db-1', 'user', 'Check state.db', NULL, NULL, 1765700001.0);
INSERT INTO messages VALUES (2, 'hermes-db-1', 'assistant', 'Running query', '[{"id":"c1","name":"sql","arguments":"SELECT 1"}]', NULL, 1765700002.0);
INSERT INTO messages VALUES (3, 'hermes-db-1', 'tool', 'ok', NULL, 'sql', 1765700003.0);
`)

	a := NewHermes()
	refs, err := a.Discover()
	if err != nil {
		t.Fatalf("Hermes.Discover: %v", err)
	}
	if len(refs) != 1 || refs[0].ID != "hermes-db-1" || refs[0].Cwd != "/repo/hermes" {
		t.Fatalf("Hermes.Discover = %+v", refs)
	}
	raw, err := os.ReadFile(refs[0].Path)
	if err != nil {
		t.Fatalf("read materialized cache: %v", err)
	}
	sess, err := a.Parse(raw)
	if err != nil {
		t.Fatalf("Hermes.Parse: %v", err)
	}
	if sess.ID != "hermes-db-1" || len(sess.Events) != 4 {
		t.Fatalf("Hermes parsed = %+v", sess)
	}
	if sess.Events[2].Kind != adapter.EventToolUse || sess.Events[3].Kind != adapter.EventToolResult {
		t.Fatalf("unexpected Hermes tool events: %+v", sess.Events)
	}
}

func TestOpenClawStateDirAndSQLiteDiscovery(t *testing.T) {
	stateDir := t.TempDir()
	t.Setenv("OPENCLAW_STATE_DIR", stateDir)
	t.Setenv("OPENCLAW_HOME", "")

	agentDir := filepath.Join(stateDir, "agents", "default", "agent")
	if err := os.MkdirAll(agentDir, 0o755); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(agentDir, "openclaw-agent.sqlite")
	runPySQLite(t, dbPath, `
CREATE TABLE session_windows (
	session_id TEXT PRIMARY KEY,
	updated_at INTEGER,
	transcript_updated_at INTEGER,
	display_name TEXT
);
CREATE TABLE transcript_events (
	session_id TEXT,
	seq INTEGER,
	event_json TEXT
);
INSERT INTO session_windows VALUES ('oc-sql-1', 1765700200000, 1765700200000, 'OpenClaw Native DB');
INSERT INTO transcript_events VALUES ('oc-sql-1', 1, '{"type":"session","version":3,"id":"oc-sql-1","cwd":"/repo/openclaw"}');
INSERT INTO transcript_events VALUES ('oc-sql-1', 2, '{"type":"message","timestamp":"2026-12-15T01:00:00Z","message":{"role":"user","content":[{"type":"text","text":"Inspect SQLite"}]}}');
INSERT INTO transcript_events VALUES ('oc-sql-1', 3, '{"type":"message","timestamp":"2026-12-15T01:00:01Z","message":{"role":"assistant","content":[{"type":"text","text":"Done inspecting."}]}}');
`)

	a := NewOpenClaw()
	refs, err := a.Discover()
	if err != nil {
		t.Fatalf("OpenClaw.Discover: %v", err)
	}
	if len(refs) != 1 || refs[0].ID != "oc-sql-1" || refs[0].Cwd != "/repo/openclaw" {
		t.Fatalf("OpenClaw.Discover = %+v", refs)
	}
	loc, err := a.Locate("oc-sql-1")
	if err != nil || loc == "" {
		t.Fatalf("OpenClaw.Locate = (%q, %v)", loc, err)
	}
	raw, _ := os.ReadFile(loc)
	sess, err := a.Parse(raw)
	if err != nil || sess.ID != "oc-sql-1" || len(sess.Events) != 2 {
		t.Fatalf("OpenClaw.Parse = (%+v, %v)", sess, err)
	}
}

func TestWorkBuddyNativeDiscoveryAndParsing(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("WORKBUDDY_CONFIG_DIR", "")
	t.Setenv("CODEBUDDY_CONFIG_DIR", "")
	t.Setenv("WORKBUDDY_HOME", "")

	wbHome, err := WorkBuddyHome()
	if err != nil || wbHome != filepath.Join(home, ".workbuddy-ai") {
		t.Fatalf("WorkBuddyHome = (%q, %v)", wbHome, err)
	}
	if slug := WorkBuddySlug("/Users/dev/my-app"); slug != "Users-dev-my-app" {
		t.Fatalf("WorkBuddySlug = %q", slug)
	}

	projDir := filepath.Join(wbHome, "projects", "Users-dev-my-app")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	jsonl := strings.Join([]string{
		`{"type":"message","role":"user","sessionId":"wb-1","cwd":"/Users/dev/my-app","content":[{"type":"input_text","text":"Fix build"}]}`,
		`{"type":"function_call","sessionId":"wb-1","callId":"fc_1","name":"shell","arguments":{"cmd":"go test"}}`,
		`{"type":"function_call_result","sessionId":"wb-1","callId":"fc_1","output":"PASS"}`,
		`{"type":"message","role":"assistant","sessionId":"wb-1","status":"completed","providerData":{"rawUsage":{"total":42}},"content":[{"type":"output_text","text":"Build fixed."}]}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(projDir, "wb-1.jsonl"), []byte(jsonl), 0o644); err != nil {
		t.Fatal(err)
	}

	a := NewWorkBuddy()
	refs, err := a.Discover()
	if err != nil || len(refs) != 1 || refs[0].ID != "wb-1" {
		t.Fatalf("WorkBuddy.Discover = (%+v, %v)", refs, err)
	}
	sess, err := a.Parse([]byte(jsonl))
	if err != nil {
		t.Fatalf("WorkBuddy.Parse: %v", err)
	}
	if len(sess.Events) != 5 {
		t.Fatalf("expected 5 events (user, call, result, reply, turn_end), got %d: %+v", len(sess.Events), sess.Events)
	}
	if sess.Events[1].Kind != adapter.EventToolUse || sess.Events[2].Kind != adapter.EventToolResult || sess.Events[4].Kind != adapter.EventTurnEnd {
		t.Fatalf("unexpected WorkBuddy events: %+v", sess.Events)
	}
}

func TestDoubaoWorkOfflineEvidenceBundle(t *testing.T) {
	root := t.TempDir()
	t.Setenv("DOUBAO_WORK_DIR", root)

	bundleDir := filepath.Join(root, "bundles", "conv-42")
	if err := os.MkdirAll(bundleDir, 0o755); err != nil {
		t.Fatal(err)
	}

	records := strings.Join([]string{
		`{"kind":"doubao.message","session_id":"conv-42","raw":{"conversation_id":"conv-42","user_type":1,"create_time":"2026-12-15T02:00:00Z","content_block":[{"content":{"text_block":{"text":"Summarize doc"}}}]}}`,
		`{"kind":"doubao.tool_call","session_id":"conv-42","raw":{"call_id":"tc1","name":"read_doc","input":{"id":"d1"}}}`,
		`{"kind":"doubao.tool_result","session_id":"conv-42","raw":{"call_id":"tc1","output":"Doc content","error":false}}`,
		`{"kind":"doubao.message","session_id":"conv-42","raw":{"conversation_id":"conv-42","user_type":2,"create_time":"2026-12-15T02:00:02Z","content_block":[{"content":{"text_block":{"text":"Summary ready."}}}]}}`,
	}, "\n") + "\n"
	recBytes := []byte(records)
	if err := os.WriteFile(filepath.Join(bundleDir, "records.jsonl"), recBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(recBytes)
	manifest := DoubaoBundleManifest{
		Format:             doubaoBundleFormat,
		ValueCodec:         "jsonl",
		ApplicationVersion: "1.0.0",
		ObservedAt:         "2026-12-15T02:00:05Z",
		Scope: DoubaoBundleScope{
			Product:        "doubao-work",
			SourceInstance: "local",
			AccountScope:   "acct-1",
			ConversationID: "conv-42",
		},
		Files: []DoubaoBundleEntry{
			{
				Path:   "records.jsonl",
				Kind:   "evidence",
				Bytes:  len(recBytes),
				SHA256: hex.EncodeToString(sum[:]),
			},
		},
	}
	mBytes, _ := json.Marshal(manifest)
	if err := os.WriteFile(filepath.Join(bundleDir, "manifest.json"), mBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	sess, gotManifest, err := LoadDoubaoBundle(bundleDir)
	if err != nil {
		t.Fatalf("LoadDoubaoBundle: %v", err)
	}
	if sess.ID != "conv-42" || gotManifest.Scope.ConversationID != "conv-42" || len(sess.Events) != 4 {
		t.Fatalf("bundle parse mismatch: sess=%+v", sess)
	}

	a := NewDoubaoWork()
	refs, err := a.Discover()
	if err != nil || len(refs) != 1 || refs[0].ID != "conv-42" {
		t.Fatalf("DoubaoWork.Discover = (%+v, %v)", refs, err)
	}

	// Tampered SHA-256 must fail closed.
	manifest.Files[0].SHA256 = strings.Repeat("0", 64)
	badBytes, _ := json.Marshal(manifest)
	_ = os.WriteFile(filepath.Join(bundleDir, "manifest.json"), badBytes, 0o644)
	if _, _, err := LoadDoubaoBundle(bundleDir); err == nil {
		t.Fatalf("expected SHA-256 mismatch error")
	}
}

func TestTraeAndTraeCNSQLiteIsolationAndMediaExtraction(t *testing.T) {
	traeHome := t.TempDir()
	traeCNHome := t.TempDir()
	t.Setenv("TRAE_HOME", traeHome)
	t.Setenv("TRAE_CN_HOME", traeCNHome)

	// Populate Trae SQLite database.db.
	traeDB := filepath.Join(traeHome, "ModularData", "ai-agent", "database.db")
	if err := os.MkdirAll(filepath.Dir(traeDB), 0o755); err != nil {
		t.Fatal(err)
	}
	runPySQLite(t, traeDB, `
CREATE TABLE chat_message (
	session_id TEXT,
	message_id TEXT,
	message_index INTEGER,
	role TEXT,
	content TEXT,
	created_at INTEGER,
	deleted_at INTEGER,
	is_archived INTEGER
);
INSERT INTO chat_message VALUES ('aaaaaaaaaaaaaaaaaaaaaaaa', 'm1', 1, 'user', '[{"type":"text","text_content":"Hello Trae"}]', 1765700000, 0, 0);
INSERT INTO chat_message VALUES ('aaaaaaaaaaaaaaaaaaaaaaaa', 'm2', 2, 'assistant', '[{"type":"text","text_content":"Hi from Trae"}]', 1765700001, 0, 0);
INSERT INTO chat_message VALUES ('bbbbbbbbbbbbbbbbbbbbbbbb', 'm3', 1, 'user', '[{"type":"text","text_content":"Deleted"}]', 1765700002, 1, 0);
`)

	trae := NewTrae()
	traeCN := NewTraeCN()

	refs, err := trae.Discover()
	if err != nil || len(refs) != 1 || refs[0].ID != "aaaaaaaaaaaaaaaaaaaaaaaa" {
		t.Fatalf("Trae.Discover = (%+v, %v)", refs, err)
	}
	// Trae CN must remain strictly isolated from Trae's namespace.
	cnRefs, err := traeCN.Discover()
	if err != nil || len(cnRefs) != 0 {
		t.Fatalf("TraeCN.Discover should be empty, got %+v, %v", cnRefs, err)
	}

	// Test SimpleCache PNG media extraction.
	minimalPNG := buildMinimalValidPNG()
	if err := ValidateTraePNG(minimalPNG); err != nil {
		t.Fatalf("ValidateTraePNG: %v", err)
	}
	key := "https://trae.example/image/1.png"
	var cacheBuf bytes.Buffer
	_ = binary.Write(&cacheBuf, binary.LittleEndian, traeSimpleCacheFileMagic)
	_ = binary.Write(&cacheBuf, binary.LittleEndian, uint32(5))
	_ = binary.Write(&cacheBuf, binary.LittleEndian, uint32(len(key)))
	_ = binary.Write(&cacheBuf, binary.LittleEndian, uint32(0))
	_ = binary.Write(&cacheBuf, binary.LittleEndian, uint32(0))
	cacheBuf.WriteString(key)
	cacheBuf.Write(minimalPNG)
	_ = binary.Write(&cacheBuf, binary.LittleEndian, traeSimpleCacheEOFMagic)

	img, gotKey, err := ExtractTraeSimpleCachePNG(cacheBuf.Bytes())
	if err != nil {
		t.Fatalf("ExtractTraeSimpleCachePNG: %v", err)
	}
	if gotKey != key || img.MimeType != "image/png" || img.Data == "" {
		t.Fatalf("unexpected extracted media: key=%q img=%+v", gotKey, img)
	}
}

func buildMinimalValidPNG() []byte {
	var buf bytes.Buffer
	buf.Write([]byte("\x89PNG\r\n\x1a\n"))
	writeChunk := func(typ string, data []byte) {
		_ = binary.Write(&buf, binary.BigEndian, uint32(len(data)))
		buf.WriteString(typ)
		buf.Write(data)
		_ = binary.Write(&buf, binary.BigEndian, uint32(0)) // placeholder CRC for structure validation
	}
	writeChunk("IHDR", make([]byte, 13))
	writeChunk("IDAT", []byte{0x78, 0x9c, 0x03, 0x00, 0x00, 0x00, 0x00, 0x01})
	writeChunk("IEND", nil)
	return buf.Bytes()
}
