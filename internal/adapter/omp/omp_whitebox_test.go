package omp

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

func TestOMPMetadataLocateAndInspectEdgeCases(t *testing.T) {
	reg := Registration()
	a := reg.Create()
	if reg.ID != RuntimeID || a.ID() != RuntimeID || a.Label() != RuntimeLabel {
		t.Fatalf("metadata mismatch: %+v", reg)
	}
	if len(a.Aliases()) == 0 {
		t.Fatalf("expected aliases")
	}
	caps := a.Capabilities()
	if !caps.CanDiscover || !caps.CanParse || !caps.CanRender || !caps.CanLaunch || !caps.CanSetup {
		t.Fatalf("capabilities = %+v", caps)
	}
	if a.ResumeCommand("", "", "", "") != "" {
		t.Fatalf("expected empty ResumeCommand")
	}
	if rc := a.ResumeCommand("id-only", "", "", ""); !strings.Contains(rc, "id-only") {
		t.Fatalf("ResumeCommand id fallback = %q", rc)
	}
	if CwdSlug("") != "default" {
		t.Fatalf("CwdSlug(\"\") = %q", CwdSlug(""))
	}

	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("OMP_PROFILE", "")
	t.Setenv("OMP_SESSION_DIR", "")
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", "")
	t.Setenv("PI_CODING_AGENT_DIR", "")

	sessDir := filepath.Join(home, ".omp", "agent", "sessions", "--work--")
	if err := os.MkdirAll(sessDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// File without session header (!foundHdr -> skipped)
	noHdr := filepath.Join(sessDir, "2026-12-14T10-00-00Z_nohdr.jsonl")
	if err := os.WriteFile(noHdr, []byte("malformed\n"+`{"type":"title","title":"No Header"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := inspectSessionFile(noHdr); ok {
		t.Fatalf("expected inspectSessionFile to return false when !foundHdr")
	}

	// File with session header lacking id -> filename ID fallback + session_info title
	noID := filepath.Join(sessDir, "2026-12-14T10-00-00Z_fallback-id.jsonl")
	if err := os.WriteFile(noID, []byte(
		"not json\n"+
			`{"type":"session","version":3,"cwd":"/work"}`+"\n"+
			`{"type":"session_info","id":"n1","name":"Info Title"}`+"\n",
	), 0o644); err != nil {
		t.Fatal(err)
	}
	ref, ok := inspectSessionFile(noID)
	if !ok || ref.ID != "fallback-id" || ref.Title != "Info Title" {
		t.Fatalf("inspectSessionFile fallback = (%+v, %v)", ref, ok)
	}
	if sessionIDFromFilename("/tmp/plain-id.jsonl") != "plain-id" {
		t.Fatalf("sessionIDFromFilename plain failed")
	}

	// File whose internal ID differs from filename suffix (tests Locate suffix fallback)
	suffixFile := filepath.Join(sessDir, "2026-12-14T11-00-00Z_suf99.jsonl")
	if err := os.WriteFile(suffixFile, []byte(`{"type":"session","version":3,"id":"internal-99","cwd":"/work"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Locate: empty, missing, exact, suffix fallback
	if _, err := a.Locate(""); err == nil {
		t.Fatalf("expected error for empty Locate")
	}
	if _, err := a.Locate("nonexistent-omp"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("expected ErrNotExist, got %v", err)
	}
	if p, err := a.Locate("fallback-id"); err != nil || p != noID {
		t.Fatalf("Locate fallback-id = (%q, %v)", p, err)
	}
	if p, err := a.Locate("suf99"); err != nil || p != suffixFile {
		t.Fatalf("Locate suf99 = (%q, %v)", p, err)
	}
}

func TestOMPParseRenderAndInstallEdgeCases(t *testing.T) {
	agentDir := t.TempDir()
	t.Setenv("OMP_PROFILE", "")
	t.Setenv("OMP_SESSION_DIR", "")
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", "")
	t.Setenv("PI_CODING_AGENT_DIR", agentDir)

	a := New()

	// Parse: dangling parentId, malformed JSONL, interjection, string assistant content, tool_use input fallback
	jsonl := strings.Join([]string{
		`{"type":"session","version":3,"id":"omp-edge-1","cwd":"/work"}`,
		`not valid json`,
		`{"type":"message","id":"n1","parentId":"dangling-parent","message":{"role":"user","interjection":true,"content":"interrupt!"}}`,
		`{"type":"message","id":"n2","parentId":"n1","message":{"role":"assistant","content":"plain assistant reply"}}`,
		`{"type":"message","id":"n3","parentId":"n2","message":{"role":"assistant","content":[{"type":"tool_use","id":"c1","name":"bash","input":{"cmd":"echo hi"}}]}}`,
	}, "\n") + "\n"

	sess, err := a.Parse([]byte(jsonl))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(sess.Events) != 3 {
		t.Fatalf("events = %d, want 3: %+v", len(sess.Events), sess.Events)
	}
	if sess.Events[0].Kind != adapter.EventUserInterjection || sess.Events[0].Text != "interrupt!" {
		t.Fatalf("event[0] = %+v", sess.Events[0])
	}
	if sess.Events[1].Kind != adapter.EventAssistantReply || sess.Events[1].Text != "plain assistant reply" {
		t.Fatalf("event[1] = %+v", sess.Events[1])
	}
	if sess.Events[2].Kind != adapter.EventToolUse || sess.Events[2].Tool != "bash" || !strings.Contains(sess.Events[2].Text, "echo hi") {
		t.Fatalf("event[2] = %+v", sess.Events[2])
	}

	// Render nil session
	if _, err := a.Render(nil); err == nil {
		t.Fatalf("expected error on Render(nil)")
	}

	// parseArgsForRender: non-JSON args with paths, empty args with paths, valid JSON args
	m1 := parseArgsForRender("plain text arg", []string{"a.go"})
	if m1["input"] != "plain text arg" || m1["path"] != "a.go" {
		t.Fatalf("parseArgsForRender non-JSON = %v", m1)
	}
	m2 := parseArgsForRender("", []string{"b.go"})
	if m2["path"] != "b.go" {
		t.Fatalf("parseArgsForRender empty with path = %v", m2)
	}

	// Render with [error], [error] msg, non-JSON args, empty tool names, branch_summary, TurnEnd/Other
	raw, err := a.Render(&adapter.Session{
		Cwd: "/work",
		Events: []adapter.Event{
			{Kind: adapter.EventToolResult, Text: "[error]"},
			{Kind: adapter.EventToolResult, Tool: "bash", Text: "[error] boom", Paths: []string{"err.go"}},
			{Kind: adapter.EventFileEdit, Text: "raw patch", Paths: []string{"p.go"}},
			{Kind: adapter.EventToolUse, Text: "raw args"},
			{Kind: adapter.EventCompactSummary, Tool: "branch_summary", Text: "branch recap"},
			{Kind: adapter.EventTurnEnd},
			{Kind: adapter.EventOther, Text: "ignored"},
		},
	})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if !strings.Contains(string(raw), `"isError":true`) || !strings.Contains(string(raw), `"type":"branch_summary"`) {
		t.Fatalf("Render missing expected fields: %s", string(raw))
	}

	// Install: empty session & raw, session == nil with raw, sanitizeFilenameID special/empty
	if _, err := a.Install(nil, nil, "other", "/work"); err == nil {
		t.Fatalf("expected error for nil session and empty raw")
	}
	instRaw, err := a.Install(nil, raw, "other", "/work")
	if err != nil {
		t.Fatalf("Install(nil, raw, other): %v", err)
	}
	if instRaw.Path == "" {
		t.Fatalf("expected installed path")
	}

	if sanitizeFilenameID("") != "session" {
		t.Fatalf("sanitizeFilenameID(\"\") = %q", sanitizeFilenameID(""))
	}
	if sanitizeFilenameID("a/b:c d") != "a-b-c-d" {
		t.Fatalf("sanitizeFilenameID special = %q", sanitizeFilenameID("a/b:c d"))
	}
	if got := truncateRunes("你好世界测试字符串", 5); got != "你好世界…" {
		t.Fatalf("truncateRunes CJK = %q", got)
	}
	if got := truncateRunes("abc", 1); got != "a" {
		t.Fatalf("truncateRunes max=1 = %q", got)
	}
}

func TestOMPProfileTraversalRejected(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	if isValidProfileName("foo\x00bar") {
		t.Fatalf("isValidProfileName accepted NUL byte")
	}
	for _, bad := range []string{"../escape", "a/b", `a\b`, ".", "..", "a..b"} {
		t.Setenv("OMP_PROFILE", bad)
		if _, err := AgentDir(); err == nil {
			t.Fatalf("AgentDir() accepted invalid OMP_PROFILE %q", bad)
		}
		if _, err := SessionsDir(); err == nil {
			t.Fatalf("SessionsDir() accepted invalid OMP_PROFILE %q", bad)
		}
	}

	t.Setenv("OMP_PROFILE", "work-profile_1")
	dir, err := AgentDir()
	if err != nil {
		t.Fatalf("AgentDir valid profile: %v", err)
	}
	want := filepath.Join(home, ".omp", "profiles", "work-profile_1", "agent")
	if dir != want {
		t.Fatalf("AgentDir = %q, want %q", dir, want)
	}
}

func TestOMPActiveLeafNullAndIDLessEntries(t *testing.T) {
	a := New()

	// Branch A (n1->n2) and Branch B (n1->n3), then activeLeafId: null clears active leaf.
	jsonl := strings.Join([]string{
		`{"type":"session","version":3,"id":"omp-null-leaf","cwd":"/work"}`,
		`{"type":"session_init","cwd":"/work"}`,
		`{"type":"message","id":"n1","parentId":null,"message":{"role":"user","content":"root prompt"}}`,
		`{"type":"message","id":"n2","parentId":"n1","message":{"role":"assistant","content":"branch A"}}`,
		`{"type":"message","id":"n3","parentId":"n1","message":{"role":"assistant","content":"branch B"}}`,
		`{"type":"label","id":"n4","parentId":null,"activeLeafId":null,"label":"reset"}`,
	}, "\n") + "\n"

	sess, err := a.Parse([]byte(jsonl))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	for _, ev := range sess.Events {
		if ev.Kind == adapter.EventUserPrompt || ev.Kind == adapter.EventAssistantReply {
			t.Fatalf("activeLeafId: null must not merge abandoned branches, got event: %+v", ev)
		}
	}
	if len(sess.Events) != 1 || sess.Events[0].Tool != "session_init" {
		t.Fatalf("expected only non-tree session_init event, got %+v", sess.Events)
	}

	// ID-less entry carrying activeLeafId pointing to n2 must still select branch A.
	jsonlIDLess := strings.Join([]string{
		`{"type":"session","version":3,"id":"omp-idless-leaf","cwd":"/work"}`,
		`{"type":"message","id":"n1","parentId":null,"message":{"role":"user","content":"root"}}`,
		`{"type":"message","id":"n2","parentId":"n1","message":{"role":"assistant","content":"branch A"}}`,
		`{"type":"message","id":"n3","parentId":"n1","message":{"role":"assistant","content":"branch B"}}`,
		`{"type":"label","activeLeafId":"n2","label":"pick-A"}`,
	}, "\n") + "\n"
	sess2, err := a.Parse([]byte(jsonlIDLess))
	if err != nil {
		t.Fatalf("Parse id-less activeLeafId: %v", err)
	}
	var replies []string
	for _, ev := range sess2.Events {
		if ev.Kind == adapter.EventAssistantReply {
			replies = append(replies, ev.Text)
		}
	}
	if len(replies) != 1 || replies[0] != "branch A" {
		t.Fatalf("expected only branch A reply, got %v", replies)
	}
}

func TestOMPInstallNilSessionSyncsMetadataAndPerms(t *testing.T) {
	agentDir := t.TempDir()
	t.Setenv("OMP_PROFILE", "")
	t.Setenv("PI_CODING_AGENT_DIR", agentDir)

	a := New()
	raw := []byte(strings.Join([]string{
		`{"type":"session","version":3,"id":"omp-sync-42","cwd":"/tmp/omp-sync-proj"}`,
		`{"type":"message","id":"n1","parentId":null,"message":{"role":"user","content":"hi"}}`,
	}, "\n") + "\n")

	inst, err := a.Install(nil, raw, "other", "")
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	if inst.SessionID != "omp-sync-42" || inst.Cwd != "/tmp/omp-sync-proj" {
		t.Fatalf("Installed metadata not synced: %+v", inst)
	}
	wantDir, err := ProjectDir("/tmp/omp-sync-proj")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(inst.Path) != wantDir {
		t.Fatalf("installed dir = %q, want %q", filepath.Dir(inst.Path), wantDir)
	}
	if !strings.Contains(filepath.Base(inst.Path), "omp-sync-42") {
		t.Fatalf("filename missing synced ID: %q", inst.Path)
	}
	if st, err := os.Stat(wantDir); err != nil || st.Mode().Perm() != 0o700 {
		t.Fatalf("dir perm = %v (err=%v), want 0700", st.Mode().Perm(), err)
	}
	if st, err := os.Stat(inst.Path); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("file perm = %v (err=%v), want 0600", st.Mode().Perm(), err)
	}
}

func TestOMPRenderPendingCallsResetAndNoStaleReuse(t *testing.T) {
	a := New()
	raw, err := a.Render(&adapter.Session{
		ID:  "omp-pending-1",
		Cwd: "/work",
		Events: []adapter.Event{
			{Kind: adapter.EventToolUse, Tool: "read", Text: `{"path":"a.go"}`},
			{Kind: adapter.EventToolResult, Tool: "read", Text: "ok"},
			// Orphan result after queue is empty must NOT reuse the popped callID.
			{Kind: adapter.EventToolResult, Tool: "read", Text: "extra"},
			// Unmatched tool call followed by EventUserPrompt must be cleared.
			{Kind: adapter.EventToolUse, Tool: "bash", Text: `{"cmd":"ls"}`},
			{Kind: adapter.EventUserPrompt, Text: "next turn"},
			{Kind: adapter.EventToolResult, Tool: "bash", Text: "stale-after-prompt"},
		},
	})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}

	var callIDs []string
	var resIDs []string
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
		t.Fatalf("unexpected counts: calls=%v results=%v", callIDs, resIDs)
	}
	if resIDs[0] != callIDs[0] {
		t.Fatalf("first result %q != first call %q", resIDs[0], callIDs[0])
	}
	if resIDs[1] == callIDs[0] {
		t.Fatalf("orphan result reused already-popped callID %q", resIDs[1])
	}
	if resIDs[2] == callIDs[1] {
		t.Fatalf("post-prompt result reused cleared callID %q", resIDs[2])
	}
}
