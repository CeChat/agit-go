package pi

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

func TestPiMetadataHelpersAndEnv(t *testing.T) {
	reg := Registration()
	a := reg.Create()
	if reg.ID != RuntimeID || a.ID() != RuntimeID || a.Label() != RuntimeLabel {
		t.Fatalf("metadata mismatch: %+v", reg)
	}
	if a.Aliases() != nil {
		t.Fatalf("expected nil aliases, got %v", a.Aliases())
	}
	caps := a.Capabilities()
	if !caps.CanDiscover || !caps.CanParse || !caps.CanRender || !caps.CanLaunch || !caps.CanSetup {
		t.Fatalf("capabilities = %+v", caps)
	}
	if a.StartCommand("/tmp") != "pi" {
		t.Fatalf("StartCommand = %q", a.StartCommand("/tmp"))
	}
	if a.ResumeCommand("", "", "", "") != "" {
		t.Fatalf("expected empty ResumeCommand")
	}
	if rc := a.ResumeCommand("id-only", "", "", ""); !strings.Contains(rc, "id-only") {
		t.Fatalf("ResumeCommand id fallback = %q", rc)
	}
	if CwdSlug("") != "default" || CwdSlug(`/a/b\c:d`) != "a-b-c-d" {
		t.Fatalf("CwdSlug unexpected")
	}

	tmp := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", tmp)
	if ad, err := AgentDir(); err != nil || ad != tmp {
		t.Fatalf("AgentDir = (%q, %v)", ad, err)
	}

	// Helper unit tests
	if !isEditTool("edit") || !isEditTool("WRITE") || !isEditTool("apply_patch") || isEditTool("bash") {
		t.Fatalf("isEditTool unexpected")
	}
	paths := extractPaths(map[string]any{"path": "a.go", "file_path": "b.go", "filePath": "c.go"})
	if len(paths) != 3 {
		t.Fatalf("extractPaths = %v", paths)
	}
	if extractPaths("not-a-map") != nil {
		t.Fatalf("expected nil for non-map extractPaths")
	}
	if extractText(123) != "" || extractText("plain") != "plain" {
		t.Fatalf("extractText unexpected")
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

func TestPiParseTreeLeafAndAllRecordTypes(t *testing.T) {
	a := New()

	jsonl := strings.Join([]string{
		`{"type":"session","version":3,"id":"pi-tree-1","cwd":"/work/pi"}`,
		`malformed line`,
		``,
		`{"type":"session_info","id":"n1","parentId":null,"name":"Branching Test"}`,
		`{"type":"model_change","id":"n2","parentId":"n1","modelId":"claude-sonnet-4"}`,
		`{"type":"message","id":"n3","parentId":"n2","message":{"role":"user","content":"Start","timestamp":"2026-12-14T10:00:00Z"}}`,
		`{"type":"message","id":"n4","parentId":"n3","message":{"role":"assistant","model":"claude-opus-4","content":"plain string reply"}}`,
		`{"type":"message","id":"n5","parentId":"n4","message":{"role":"assistant","content":["bad",{"type":"text","text":"Editing file"},{"type":"toolCall","name":"edit","arguments":{"path":"main.go"}},{"type":"tool_use","name":"bash","input":{"cmd":"go test"}}]}}`,
		`{"type":"message","id":"n6","parentId":"n5","message":{"role":"toolResult","toolName":"bash","content":[{"type":"text","text":"PASS"}]}}`,
		`{"type":"compaction","id":"n7","parentId":"n6","summary":"Compacted branch"}`,
		`{"type":"branch_summary","id":"n8","parentId":"n7","text":"Branch recap"}`,
		`{"type":"custom_message","id":"n9","parentId":"n8","customType":"note","content":"Custom note"}`,
		// Dead side branch off n3 that should be ignored because explicit leaf points to n9
		`{"type":"message","id":"dead1","parentId":"n3","message":{"role":"user","content":"Abandoned branch"}}`,
		`{"type":"leaf","leafId":"n9"}`,
	}, "\n") + "\n"

	sess, err := a.Parse([]byte(jsonl))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if sess.ID != "pi-tree-1" || sess.Cwd != "/work/pi" || sess.Title != "Branching Test" || sess.Model != "claude-opus-4" {
		t.Fatalf("metadata mismatch: %+v", sess)
	}
	// Events on active path n1..n9:
	// n3 user, n4 assistant string, n5 assistant text + edit (EventFileEdit) + bash (EventToolUse),
	// n6 toolResult, n7 compaction, n8 branch_summary, n9 custom_message = 9 events
	if len(sess.Events) != 9 {
		t.Fatalf("events = %d, want 9: %+v", len(sess.Events), sess.Events)
	}
	if sess.Events[3].Kind != adapter.EventFileEdit || len(sess.Events[3].Paths) != 1 || sess.Events[3].Paths[0] != "main.go" {
		t.Fatalf("event[3] = %+v", sess.Events[3])
	}
	if sess.Events[4].Kind != adapter.EventToolUse || sess.Events[4].Tool != "bash" {
		t.Fatalf("event[4] = %+v", sess.Events[4])
	}
	if sess.Events[5].Kind != adapter.EventToolResult || sess.Events[5].Text != "PASS" {
		t.Fatalf("event[5] = %+v", sess.Events[5])
	}
	if sess.Events[6].Kind != adapter.EventCompactSummary || sess.Events[7].Kind != adapter.EventCompactSummary {
		t.Fatalf("events[6..7] = %+v, %+v", sess.Events[6], sess.Events[7])
	}
	if sess.Events[8].Kind != adapter.EventOther || sess.Events[8].Tool != "note" || sess.Events[8].Text != "Custom note" {
		t.Fatalf("event[8] = %+v", sess.Events[8])
	}

	// parseAssistant edge cases
	if evs := parseAssistant("   ", "", nil); len(evs) != 0 {
		t.Fatalf("expected nil for blank assistant string")
	}
	if evs := parseAssistant(12345, "", nil); len(evs) != 0 {
		t.Fatalf("expected nil for non-string/slice assistant content")
	}
}

func TestPiRenderAllEventTypesAndRecordClass(t *testing.T) {
	a := New()
	if _, err := a.Render(nil); err == nil {
		t.Fatalf("expected error on Render(nil)")
	}

	raw, err := a.Render(&adapter.Session{
		Cwd:   "/repo",
		Title: "Full Render",
		Model: "claude-sonnet-4",
		Events: []adapter.Event{
			{Kind: adapter.EventToolResult, Tool: "orphan", Text: "early result"},
			{Kind: adapter.EventUserPrompt, Text: "hi"},
			{Kind: adapter.EventUserInterjection, Text: "wait"},
			{Kind: adapter.EventAssistantReply, Text: "hello"},
			{Kind: adapter.EventToolUse, Tool: "bash", Text: `{"cmd":"ls"}`},
			{Kind: adapter.EventFileEdit, Text: "raw non-json diff"},
			{Kind: adapter.EventToolResult, Text: "ok"},
			{Kind: adapter.EventCompactSummary, Text: "summary"},
			{Kind: adapter.EventCompactFiltered, Text: "filtered"},
		},
	})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	parsed, err := a.Parse(raw)
	if err != nil {
		t.Fatalf("Parse rendered: %v", err)
	}
	if parsed.ID == "" || len(parsed.Events) != 9 {
		t.Fatalf("parsed rendered = %d events, want 9: %+v", len(parsed.Events), parsed)
	}

	cases := []struct {
		rec  map[string]any
		want adapter.RecordClass
	}{
		{map[string]any{"type": "thinking_level_change"}, adapter.RecordMetadata},
		{map[string]any{"type": "model_change"}, adapter.RecordMetadata},
		{map[string]any{"type": "usage"}, adapter.RecordMetadata},
		{map[string]any{"type": "label"}, adapter.RecordMetadata},
		{map[string]any{"type": "session_info"}, adapter.RecordMetadata},
		{map[string]any{"type": "leaf"}, adapter.RecordMetadata},
		{map[string]any{"type": "context_edit"}, adapter.RecordMetadata},
		{map[string]any{"type": "session"}, adapter.RecordContent},
		{map[string]any{"type": "message"}, adapter.RecordContent},
		{map[string]any{"type": "compaction"}, adapter.RecordContent},
		{map[string]any{"type": "branch_summary"}, adapter.RecordContent},
		{map[string]any{"type": "custom"}, adapter.RecordContent},
		{map[string]any{"type": "custom_message"}, adapter.RecordContent},
		{map[string]any{"type": "unknown"}, adapter.RecordUnknown},
	}
	for _, tc := range cases {
		if got := a.RecordClass(tc.rec); got != tc.want {
			t.Fatalf("RecordClass(%v) = %v, want %v", tc.rec, got, tc.want)
		}
	}
}

func TestPiDiscoverFlatMovedDirLocateAndInstallSafety(t *testing.T) {
	agentDir := t.TempDir()
	movedDir := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", agentDir)
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", movedDir)

	sessionsDir := filepath.Join(agentDir, "sessions")
	if err := os.MkdirAll(sessionsDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Flat .jsonl in sessionsDir without explicit id (tests filename fallback with _)
	flatPath := filepath.Join(sessionsDir, "2026-12-14T10-00-00Z_flat-id.jsonl")
	if err := os.WriteFile(flatPath, []byte(`{"type":"session","version":3,"cwd":"/flat"}`+"\n"+`{"type":"session_info","name":"Flat Title"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// File without session header (must be skipped by inspectFile)
	if err := os.WriteFile(filepath.Join(sessionsDir, "no-header.jsonl"), []byte(`{"type":"message"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// File in PI_CODING_AGENT_SESSION_DIR with suffix fallback
	movedPath := filepath.Join(movedDir, "2026-12-14T11-00-00Z_moved-suffix.jsonl")
	if err := os.WriteFile(movedPath, []byte(`{"type":"session","version":3,"id":"different-internal-id","cwd":"/moved"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	a := New()
	refs, err := a.Discover()
	if err != nil || len(refs) < 2 {
		t.Fatalf("Discover = (%d, %v)", len(refs), err)
	}

	// Locate empty, exact, suffix fallback, not-found
	if _, err := a.Locate(""); err == nil {
		t.Fatalf("expected error for empty Locate")
	}
	if p, err := a.Locate("flat-id"); err != nil || p != flatPath {
		t.Fatalf("Locate flat-id = (%q, %v)", p, err)
	}
	if p, err := a.Locate("moved-suffix"); err != nil || p != movedPath {
		t.Fatalf("Locate moved-suffix = (%q, %v)", p, err)
	}
	if _, err := a.Locate("missing-pi-session"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("expected ErrNotExist, got %v", err)
	}

	// Install nil+nil
	if _, err := a.Install(nil, nil, "other", "/repo"); err == nil {
		t.Fatalf("expected error for nil session and empty raw")
	}

	// Install nil session + cross-runtime raw (must not panic)
	rawCross := []byte(`{"type":"session","version":3,"id":"from-raw","cwd":"/raw"}` + "\n" + `{"type":"message","id":"n1","message":{"role":"user","content":"hi"}}` + "\n")
	instRaw, err := a.Install(nil, rawCross, "other", "")
	if err != nil {
		t.Fatalf("Install(nil, raw, other): %v", err)
	}
	if instRaw.SessionID != "from-raw" || instRaw.Cwd != "/raw" {
		t.Fatalf("instRaw = %+v", instRaw)
	}

	// Same-runtime lossless raw
	instSame, err := a.Install(&adapter.Session{ID: "pi-same"}, []byte("raw-pi-bytes"), RuntimeID, "/repo")
	if err != nil {
		t.Fatalf("Install same runtime: %v", err)
	}
	if b, _ := os.ReadFile(instSame.Path); string(b) != "raw-pi-bytes" {
		t.Fatalf("same runtime mismatch: %q", string(b))
	}

	// Path traversal sessionID stays inside target dir
	targetDir := filepath.Join(sessionsDir, "--"+CwdSlug("/repo")+"--")
	instEsc, err := a.Install(&adapter.Session{ID: "../../escape", Cwd: "/repo"}, nil, "other", "/repo")
	if err != nil {
		t.Fatalf("Install traversal: %v", err)
	}
	rel, err := filepath.Rel(targetDir, instEsc.Path)
	if err != nil || strings.HasPrefix(rel, "..") || filepath.Dir(instEsc.Path) != targetDir {
		t.Fatalf("path traversal escaped: path=%q dir=%q rel=%q", instEsc.Path, targetDir, rel)
	}
}

func TestPiParseLeafSupersedeAndDanglingLeaf(t *testing.T) {
	a := New()

	// Subsequent tree node appended after leaf pointer must supersede explicitLeafID.
	jsonlSupersede := strings.Join([]string{
		`{"type":"session","version":3,"id":"pi-sup","cwd":"/work"}`,
		`{"type":"message","id":"n1","parentId":null,"message":{"role":"user","content":"first"}}`,
		`{"type":"message","id":"n2","parentId":"n1","message":{"role":"assistant","content":"reply1"}}`,
		`{"type":"leaf","leafId":"n1"}`,
		`{"type":"message","id":"n3","parentId":"n1","message":{"role":"assistant","content":"reply2-after-leaf"}}`,
	}, "\n") + "\n"
	sess, err := a.Parse([]byte(jsonlSupersede))
	if err != nil {
		t.Fatalf("Parse supersede: %v", err)
	}
	if len(sess.Events) != 2 || sess.Events[1].Text != "reply2-after-leaf" {
		t.Fatalf("expected superseded leaf n3, got %+v", sess.Events)
	}

	// Dangling explicitLeafID must fall back to lastID instead of merging dead branches.
	jsonlDangling := strings.Join([]string{
		`{"type":"session","version":3,"id":"pi-dang","cwd":"/work"}`,
		`{"type":"message","id":"n1","parentId":null,"message":{"role":"user","content":"root"}}`,
		`{"type":"message","id":"dead","parentId":"n1","message":{"role":"assistant","content":"abandoned"}}`,
		`{"type":"message","id":"live","parentId":"n1","message":{"role":"assistant","content":"active"}}`,
		`{"type":"leaf","leafId":"nonexistent-node"}`,
	}, "\n") + "\n"
	sess2, err := a.Parse([]byte(jsonlDangling))
	if err != nil {
		t.Fatalf("Parse dangling: %v", err)
	}
	if len(sess2.Events) != 2 || sess2.Events[1].Text != "active" {
		t.Fatalf("expected fallback to lastID (live), got %+v", sess2.Events)
	}
}

func TestPiIsUnderOMPHomeSeparatorAware(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	insideDotDot := filepath.Join(home, ".omp", "..hidden", "sess.jsonl")
	if !isUnderOMPHome(insideDotDot) {
		t.Fatalf("expected %q to be under OMP home", insideDotDot)
	}
	outsideSibling := filepath.Join(home, ".omp-other", "sess.jsonl")
	if isUnderOMPHome(outsideSibling) {
		t.Fatalf("expected %q NOT to be under OMP home", outsideSibling)
	}
}

func TestPiRenderPendingCallsResetAndInstallPerms(t *testing.T) {
	agentDir := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", agentDir)
	a := New()

	raw, err := a.Render(&adapter.Session{
		ID:  "pi-pending-1",
		Cwd: "/work",
		Events: []adapter.Event{
			{Kind: adapter.EventToolUse, Tool: "bash", Text: `{"cmd":"pwd"}`},
			{Kind: adapter.EventToolResult, Tool: "bash", Text: "/work"},
			{Kind: adapter.EventToolResult, Tool: "bash", Text: "orphan"},
			{Kind: adapter.EventToolUse, Tool: "read", Text: `{"path":"a.go"}`},
			{Kind: adapter.EventTurnEnd},
			{Kind: adapter.EventToolResult, Tool: "read", Text: "after-turn-end"},
		},
	})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}

	var callIDs, resIDs []string
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var rec map[string]any
		if json.Unmarshal([]byte(line), &rec) != nil || strVal(rec["type"]) != "message" {
			continue
		}
		msg, _ := rec["message"].(map[string]any)
		switch strVal(msg["role"]) {
		case "assistant":
			if blocks, ok := msg["content"].([]any); ok {
				for _, b := range blocks {
					if bm, ok := b.(map[string]any); ok && strVal(bm["type"]) == "toolCall" {
						callIDs = append(callIDs, strVal(bm["id"]))
					}
				}
			}
		case "toolResult":
			resIDs = append(resIDs, strVal(msg["toolCallId"]))
		}
	}
	if len(callIDs) != 2 || len(resIDs) != 3 {
		t.Fatalf("calls=%v results=%v", callIDs, resIDs)
	}
	if resIDs[0] != callIDs[0] || resIDs[1] == callIDs[0] || resIDs[2] == callIDs[1] {
		t.Fatalf("unexpected callID pairing: calls=%v results=%v", callIDs, resIDs)
	}

	inst, err := a.Install(&adapter.Session{ID: "pi-perm", Cwd: "/work"}, nil, "other", "/work")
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
