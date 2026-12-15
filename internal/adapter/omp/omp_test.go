package omp_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CeChat/agit-go/internal/adapter"
	"github.com/CeChat/agit-go/internal/adapter/omp"
)

func TestAgentDirResolution(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("OMP_PROFILE", "")
	t.Setenv("PI_CODING_AGENT_DIR", "")

	// Default -> ~/.omp/agent
	got, err := omp.AgentDir()
	if err != nil {
		t.Fatalf("AgentDir default: %v", err)
	}
	want := filepath.Join(home, ".omp", "agent")
	if got != want {
		t.Fatalf("default AgentDir = %q, want %q", got, want)
	}

	// PI_CODING_AGENT_DIR fallback
	customPi := filepath.Join(home, "custom-pi")
	t.Setenv("PI_CODING_AGENT_DIR", customPi)
	got, err = omp.AgentDir()
	if err != nil {
		t.Fatalf("AgentDir PI_CODING_AGENT_DIR: %v", err)
	}
	if got != customPi {
		t.Fatalf("PI_CODING_AGENT_DIR AgentDir = %q, want %q", got, customPi)
	}

	// OMP_PROFILE=default still falls back to PI_CODING_AGENT_DIR
	t.Setenv("OMP_PROFILE", "default")
	got, err = omp.AgentDir()
	if err != nil {
		t.Fatalf("AgentDir OMP_PROFILE=default: %v", err)
	}
	if got != customPi {
		t.Fatalf("OMP_PROFILE=default AgentDir = %q, want %q", got, customPi)
	}

	// OMP_PROFILE=work overrides PI_CODING_AGENT_DIR
	t.Setenv("OMP_PROFILE", "work")
	got, err = omp.AgentDir()
	if err != nil {
		t.Fatalf("AgentDir OMP_PROFILE=work: %v", err)
	}
	wantProfile := filepath.Join(home, ".omp", "profiles", "work", "agent")
	if got != wantProfile {
		t.Fatalf("OMP_PROFILE=work AgentDir = %q, want %q", got, wantProfile)
	}
}

func TestFormatTitleSlotFixedWidth256(t *testing.T) {
	for _, title := range []string{
		"",
		"Fix build pipeline",
		strings.Repeat("a", 400),
		"Multi\nline\ttitle with 日本語",
	} {
		slot := omp.FormatTitleSlot(title)
		if len(slot) != omp.TitleSlotBytes {
			t.Fatalf("slot len for %q = %d, want %d", title, len(slot), omp.TitleSlotBytes)
		}
		if slot[len(slot)-1] != '\n' {
			t.Fatalf("slot must end with newline")
		}
		var obj map[string]any
		if err := json.Unmarshal([]byte(strings.TrimSpace(slot)), &obj); err != nil {
			t.Fatalf("slot not valid JSON: %v (%q)", err, slot)
		}
		if obj["type"] != "title" {
			t.Fatalf("slot type = %v, want title", obj["type"])
		}
		if v, ok := obj["v"].(float64); !ok || v != 1 {
			t.Fatalf("slot v = %v, want 1", obj["v"])
		}
		if _, ok := obj["pad"].(string); !ok {
			t.Fatalf("slot missing string pad field: %v", obj)
		}
	}
}

func TestParseModernAndBranchTree(t *testing.T) {
	a := omp.New()
	var buf bytes.Buffer
	buf.WriteString(omp.FormatTitleSlot("Refactor scheduler"))
	lines := []string{
		`{"type":"session","version":3,"id":"sess-omp-1","timestamp":"2026-12-14T10:00:00Z","cwd":"/repo/app"}`,
		`{"type":"session_init","cwd":"/repo/app","model":"claude-sonnet-4","timestamp":"2026-12-14T10:00:00Z"}`,
		`{"type":"message","id":"n1","parentId":null,"timestamp":"2026-12-14T10:00:01Z","message":{"role":"user","content":[{"type":"text","text":"Check main.go"}]}}`,
		`{"type":"message","id":"n2-abandoned","parentId":"n1","timestamp":"2026-12-14T10:00:02Z","message":{"role":"assistant","content":[{"type":"text","text":"Abandoned branch reply"}]}}`,
		`{"type":"message","id":"n2","parentId":"n1","timestamp":"2026-12-14T10:00:03Z","message":{"role":"assistant","model":"claude-sonnet-4","content":[{"type":"thinking","thinking":"Inspecting file"},{"type":"toolCall","id":"c1","name":"edit","arguments":{"path":"main.go"}}]}}`,
		`{"type":"message","id":"n3","parentId":"n2","timestamp":"2026-12-14T10:00:04Z","message":{"role":"toolResult","toolCallId":"c1","toolName":"edit","content":[{"type":"text","text":"ok"}]}}`,
		`{"type":"compaction","id":"n4","parentId":"n3","timestamp":"2026-12-14T10:00:05Z","summary":"Compacted earlier turns"}`,
		`{"type":"branch_summary","id":"n5","parentId":"n4","timestamp":"2026-12-14T10:00:06Z","summary":"Branched from n1"}`,
		`{"type":"custom_message","id":"n6","parentId":"n5","timestamp":"2026-12-14T10:00:07Z","customType":"note","content":"Custom note"}`,
		`{"type":"label","id":"n7","parentId":"n6","timestamp":"2026-12-14T10:00:08Z","label":"checkpoint-1"}`,
		`{"type":"message","id":"n8","parentId":"n7","timestamp":"2026-12-14T10:00:09Z","message":{"role":"assistant","content":[{"type":"text","text":"Done refactoring."}]}}`,
	}
	for _, l := range lines {
		buf.WriteString(l + "\n")
	}

	sess, err := a.Parse(buf.Bytes())
	if err != nil {
		t.Fatalf("Parse error: %v", err)
	}
	if sess.ID != "sess-omp-1" {
		t.Fatalf("ID = %q, want sess-omp-1", sess.ID)
	}
	if sess.Cwd != "/repo/app" {
		t.Fatalf("Cwd = %q, want /repo/app", sess.Cwd)
	}
	if sess.Title != "Refactor scheduler" {
		t.Fatalf("Title = %q, want Refactor scheduler", sess.Title)
	}
	if sess.Model != "claude-sonnet-4" {
		t.Fatalf("Model = %q, want claude-sonnet-4", sess.Model)
	}

	// Ensure abandoned branch is NOT present.
	for _, ev := range sess.Events {
		if strings.Contains(ev.Text, "Abandoned branch reply") {
			t.Fatalf("abandoned branch event leaked into active branch: %+v", ev)
		}
		if ev.Line == nil || *ev.Line <= 0 {
			t.Fatalf("event missing accurate Line number: %+v", ev)
		}
	}

	counts := sess.Counts()
	if counts.Prompts != 1 || counts.Edits != 1 || counts.Outputs != 1 || counts.Compactions != 2 || counts.Replies != 1 {
		t.Fatalf("unexpected counts: %+v", counts)
	}
}

func TestParseLegacyWithoutTitleSlot(t *testing.T) {
	a := omp.New()
	raw := strings.Join([]string{
		`{"type":"session","version":3,"id":"legacy-1","timestamp":"2026-12-14T10:00:00Z","cwd":"/tmp/proj"}`,
		`{"type":"message","id":"m1","parentId":null,"timestamp":"2026-12-14T10:00:01Z","message":{"role":"user","content":"Hello legacy"}}`,
		`{"type":"message","id":"m2","parentId":"m1","timestamp":"2026-12-14T10:00:02Z","message":{"role":"assistant","content":[{"type":"text","text":"Hi there"}]}}`,
	}, "\n") + "\n"

	sess, err := a.Parse([]byte(raw))
	if err != nil {
		t.Fatalf("Parse legacy: %v", err)
	}
	if sess.ID != "legacy-1" || sess.Cwd != "/tmp/proj" {
		t.Fatalf("legacy metadata mismatch: %+v", sess)
	}
	if len(sess.Events) != 2 {
		t.Fatalf("got %d events, want 2", len(sess.Events))
	}
	if *sess.Events[0].Line != 2 || *sess.Events[1].Line != 3 {
		t.Fatalf("unexpected line numbers: %d, %d", *sess.Events[0].Line, *sess.Events[1].Line)
	}
}

func TestRenderRoundTripAndInstall(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("OMP_PROFILE", "")
	t.Setenv("PI_CODING_AGENT_DIR", "")
	t.Setenv("OMP_SESSION_DIR", "")
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", "")

	a := omp.New()
	in := &adapter.Session{
		ID:      "rt-omp-42",
		Runtime: "claude-code",
		Cwd:     "/workspace/demo",
		Title:   "Demo session",
		Model:   "claude-opus-4",
		Events: []adapter.Event{
			{Kind: adapter.EventUserPrompt, Text: "Add unit tests", Timestamp: "2026-12-14T11:00:00Z"},
			{Kind: adapter.EventFileEdit, Tool: "edit", Text: `{"path":"foo_test.go"}`, Paths: []string{"foo_test.go"}, Timestamp: "2026-12-14T11:00:01Z"},
			{Kind: adapter.EventToolResult, Tool: "edit", Text: "written", Timestamp: "2026-12-14T11:00:02Z"},
			{Kind: adapter.EventAssistantReply, Text: "Added tests.", Timestamp: "2026-12-14T11:00:03Z"},
		},
	}

	rendered, err := a.Render(in)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	// Verify first line is exactly 256 bytes including '\n'
	nl := bytes.IndexByte(rendered, '\n')
	if nl != omp.TitleSlotBytes-1 {
		t.Fatalf("first line byte length = %d, want %d", nl+1, omp.TitleSlotBytes)
	}

	parsed, err := a.Parse(rendered)
	if err != nil {
		t.Fatalf("Parse rendered: %v", err)
	}
	if parsed.ID != in.ID || parsed.Title != in.Title || parsed.Cwd != in.Cwd {
		t.Fatalf("round-trip metadata mismatch: got %+v", parsed)
	}
	if len(parsed.Events) != 4 {
		t.Fatalf("round-trip events = %d, want 4", len(parsed.Events))
	}

	// Install from another runtime -> renders
	inst, err := a.Install(in, nil, "claude-code", "/workspace/demo")
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	if !strings.Contains(inst.Path, "--workspace-demo--") {
		t.Fatalf("installed path %q missing cwd slug", inst.Path)
	}

	// Discover & Locate
	refs, err := a.Discover()
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if len(refs) != 1 || refs[0].ID != "rt-omp-42" {
		t.Fatalf("Discover = %+v", refs)
	}
	located, err := a.Locate("rt-omp-42")
	if err != nil || located != inst.Path {
		t.Fatalf("Locate = (%q, %v), want %q", located, err, inst.Path)
	}

	// Lossless install when sourceRuntime == "omp" and raw != nil
	rawBytes := []byte(omp.FormatTitleSlot("Lossless") + `{"type":"session","version":3,"id":"lossless-1","cwd":"/workspace/demo"}` + "\n")
	inst2, err := a.Install(&adapter.Session{ID: "lossless-1"}, rawBytes, "omp", "/workspace/demo")
	if err != nil {
		t.Fatalf("Lossless Install: %v", err)
	}
	written, err := os.ReadFile(inst2.Path)
	if err != nil {
		t.Fatalf("ReadFile lossless: %v", err)
	}
	if !bytes.Equal(written, rawBytes) {
		t.Fatalf("lossless install modified raw bytes")
	}

	// Commands, SkillDir, ExtensionScript
	if got := a.StartCommand("/workspace/demo"); got != "omp" {
		t.Fatalf("StartCommand = %q, want omp", got)
	}
	rc := a.ResumeCommand("lossless-1", inst2.Path, "/workspace/demo", "continue work")
	if !strings.HasPrefix(rc, "omp --session ") || !strings.Contains(rc, "continue work") {
		t.Fatalf("unexpected ResumeCommand: %q", rc)
	}
	sd, err := a.SkillDir()
	if err != nil || !strings.HasSuffix(sd, filepath.Join(".omp", "agent", "skills", "agit")) {
		t.Fatalf("SkillDir = (%q, %v)", sd, err)
	}
	if ext := omp.ExtensionScript(); !strings.Contains(ext, "agit") || !strings.Contains(ext, "omp") {
		t.Fatalf("ExtensionScript missing expected hook call")
	}
}
