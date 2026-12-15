package omp_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/CeChat/agit-go/internal/adapter"
	"github.com/CeChat/agit-go/internal/adapter/omp"
)

func TestAuditTitleSlotCJKTruncationAndNULPadding(t *testing.T) {
	cases := []struct {
		name  string
		title string
	}{
		{"cjk_long", strings.Repeat("中文标题测试", 60)},
		{"japanese_mixed", "修正: " + strings.Repeat("セッション管理の最適化", 30)},
		{"korean_and_emoji", strings.Repeat("🚀한국어테스트", 40)},
		{"quotes_and_escapes", strings.Repeat(`"quote"\path\`, 40)},
		{"nul_and_newlines", "Hello\x00World\nSecond\tLine"},
		{"exact_boundary_cjk", strings.Repeat("漢", 78) + "字"},
		{"empty", ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			slot := omp.FormatTitleSlot(tc.title)
			if len(slot) != omp.TitleSlotBytes {
				t.Fatalf("len(slot) = %d, want %d", len(slot), omp.TitleSlotBytes)
			}
			if slot[len(slot)-1] != '\n' {
				t.Fatalf("slot does not end with newline: last byte = %q", slot[len(slot)-1])
			}
			if !utf8.ValidString(slot) {
				t.Fatalf("slot is not valid UTF-8 (split multi-byte rune): %q", slot)
			}
			var obj map[string]any
			if err := json.Unmarshal([]byte(strings.TrimRight(slot, " \n")), &obj); err != nil {
				t.Fatalf("slot JSON invalid: %v (%q)", err, slot)
			}
			if obj["type"] != "title" {
				t.Fatalf("slot type = %v, want title", obj["type"])
			}
			if v, ok := obj["v"].(float64); !ok || v != 1 {
				t.Fatalf("slot v = %v, want 1", obj["v"])
			}
			titleStr, ok := obj["title"].(string)
			if !ok || !utf8.ValidString(titleStr) {
				t.Fatalf("decoded title is not valid UTF-8: %v", obj["title"])
			}
		})
	}

	// Verify Parse & Discover cleanly read NUL-padded and mixed whitespace/NUL 256-byte title slots.
	rawTitle := `{"type":"title","title":"NUL 填充标题"}`
	nulSlot := rawTitle + strings.Repeat("\x00", omp.TitleSlotBytes-1-len(rawTitle)) + "\n"
	if len(nulSlot) != omp.TitleSlotBytes {
		t.Fatalf("constructed NUL slot len = %d, want %d", len(nulSlot), omp.TitleSlotBytes)
	}
	transcript := nulSlot +
		`{"type":"session","version":3,"id":"nul-slot-1","timestamp":"2026-12-15T01:00:00Z","cwd":"/repo/nul"}` + "\n" +
		`{"type":"message","id":"m1","parentId":null,"timestamp":"2026-12-15T01:00:01Z","message":{"role":"user","content":"Check NUL padding"}}` + "\n"

	a := omp.New()
	sess, err := a.Parse([]byte(transcript))
	if err != nil {
		t.Fatalf("Parse NUL-padded title slot: %v", err)
	}
	if sess.Title != "NUL 填充标题" {
		t.Fatalf("Title = %q, want %q", sess.Title, "NUL 填充标题")
	}
	if sess.ID != "nul-slot-1" || len(sess.Events) != 1 {
		t.Fatalf("unexpected parsed session: %+v", sess)
	}

	// Also verify Discover (inspectSessionFile) parses NUL-padded title slots.
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("OMP_PROFILE", "")
	t.Setenv("PI_CODING_AGENT_DIR", "")
	t.Setenv("OMP_SESSION_DIR", "")
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", "")

	projDir, err := omp.ProjectDir("/repo/nul")
	if err != nil {
		t.Fatalf("ProjectDir: %v", err)
	}
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	sessionFile := filepath.Join(projDir, "2026-12-15T01-00-00-000Z_nul-slot-1.jsonl")
	if err := os.WriteFile(sessionFile, []byte(transcript), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	refs, err := a.Discover()
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if len(refs) != 1 || refs[0].Title != "NUL 填充标题" {
		t.Fatalf("Discover NUL-padded title = %+v, want title %q", refs, "NUL 填充标题")
	}
}

func TestAuditTreeBranchingAbandonedAndRootReset(t *testing.T) {
	a := omp.New()

	t.Run("deep_abandoned_branch_and_model_isolation", func(t *testing.T) {
		lines := []string{
			omp.FormatTitleSlot("Branch audit"),
			`{"type":"session","version":3,"id":"branch-1","timestamp":"2026-12-15T02:00:00Z","cwd":"/repo/branch"}`,
			`{"type":"message","id":"n1","parentId":null,"timestamp":"2026-12-15T02:00:01Z","message":{"role":"user","content":"Root prompt"}}`,
			// Abandoned branch with its own model_change and multiple turns
			`{"type":"model_change","id":"ab1","parentId":"n1","timestamp":"2026-12-15T02:00:02Z","modelId":"abandoned-model-99"}`,
			`{"type":"message","id":"ab2","parentId":"ab1","timestamp":"2026-12-15T02:00:03Z","message":{"role":"assistant","model":"abandoned-model-99","content":[{"type":"text","text":"ABANDONED_A"}]}}`,
			`{"type":"message","id":"ab3","parentId":"ab2","timestamp":"2026-12-15T02:00:04Z","message":{"role":"user","content":"ABANDONED_B"}}`,
			// Active branch forked from n1
			`{"type":"model_change","id":"ac1","parentId":"n1","timestamp":"2026-12-15T02:00:05Z","modelId":"active-model-1"}`,
			`{"type":"message","id":"ac2","parentId":"ac1","timestamp":"2026-12-15T02:00:06Z","message":{"role":"assistant","content":[{"type":"text","text":"ACTIVE_REPLY"}]}}`,
		}
		raw := strings.Join(lines, "\n") + "\n"
		sess, err := a.Parse([]byte(raw))
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		if sess.Model != "active-model-1" {
			t.Fatalf("Model = %q, want active-model-1 (abandoned model leaked?)", sess.Model)
		}
		var sawRoot, sawActive bool
		for _, ev := range sess.Events {
			if strings.Contains(ev.Text, "ABANDONED_") || ev.Text == "abandoned-model-99" {
				t.Fatalf("abandoned branch event leaked: %+v", ev)
			}
			if ev.Text == "Root prompt" {
				sawRoot = true
			}
			if ev.Text == "ACTIVE_REPLY" {
				sawActive = true
			}
		}
		if !sawRoot || !sawActive {
			t.Fatalf("missing expected active events: sawRoot=%v sawActive=%v", sawRoot, sawActive)
		}
	})

	t.Run("parentId_null_root_reset", func(t *testing.T) {
		lines := []string{
			`{"type":"session","version":3,"id":"reset-1","timestamp":"2026-12-15T02:10:00Z","cwd":"/repo/reset"}`,
			`{"type":"message","id":"old1","parentId":null,"timestamp":"2026-12-15T02:10:01Z","message":{"role":"user","content":"OLD_ROOT_PROMPT"}}`,
			`{"type":"message","id":"old2","parentId":"old1","timestamp":"2026-12-15T02:10:02Z","message":{"role":"assistant","content":[{"type":"text","text":"OLD_ROOT_REPLY"}]}}`,
			// Fresh root reset (parentId: null)
			`{"type":"message","id":"new1","parentId":null,"timestamp":"2026-12-15T02:10:03Z","message":{"role":"user","content":"NEW_ROOT_PROMPT"}}`,
			`{"type":"message","id":"new2","parentId":"new1","timestamp":"2026-12-15T02:10:04Z","message":{"role":"assistant","content":[{"type":"text","text":"NEW_ROOT_REPLY"}]}}`,
		}
		sess, err := a.Parse([]byte(strings.Join(lines, "\n") + "\n"))
		if err != nil {
			t.Fatalf("Parse root reset: %v", err)
		}
		if len(sess.Events) != 2 {
			t.Fatalf("got %d events, want 2 (only new root branch): %+v", len(sess.Events), sess.Events)
		}
		if sess.Events[0].Text != "NEW_ROOT_PROMPT" || sess.Events[1].Text != "NEW_ROOT_REPLY" {
			t.Fatalf("unexpected events after root reset: %+v", sess.Events)
		}
	})

	t.Run("leaf_pointer_superseded_by_later_tree_entry", func(t *testing.T) {
		lines := []string{
			`{"type":"session","version":3,"id":"leaf-1","timestamp":"2026-12-15T02:20:00Z","cwd":"/repo/leaf"}`,
			`{"type":"message","id":"n1","parentId":null,"timestamp":"2026-12-15T02:20:01Z","message":{"role":"user","content":"First"}}`,
			`{"type":"message","id":"n2","parentId":"n1","timestamp":"2026-12-15T02:20:02Z","message":{"role":"assistant","content":[{"type":"text","text":"Old leaf"}]}}`,
			`{"type":"leaf","leafId":"n1"}`,
			`{"type":"message","id":"n3","parentId":"n1","timestamp":"2026-12-15T02:20:03Z","message":{"role":"assistant","content":[{"type":"text","text":"New leaf after switch"}]}}`,
		}
		sess, err := a.Parse([]byte(strings.Join(lines, "\n") + "\n"))
		if err != nil {
			t.Fatalf("Parse leaf switch: %v", err)
		}
		if len(sess.Events) != 2 || sess.Events[1].Text != "New leaf after switch" {
			t.Fatalf("unexpected events after leaf switch: %+v", sess.Events)
		}
	})
}

func TestAuditProfileAndSessionDirDiscovery(t *testing.T) {
	home := t.TempDir()
	customPiDir := filepath.Join(home, "custom-pi-agent")
	flatOmpDir := filepath.Join(home, "flat-omp")
	flatPiDir := filepath.Join(home, "flat-pi")

	for _, d := range []string{
		filepath.Join(home, ".omp", "profiles", "staging", "agent", "sessions", "--proj-a--"),
		filepath.Join(customPiDir, "sessions", "--proj-b--"),
		flatOmpDir,
		flatPiDir,
	} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("MkdirAll %s: %v", d, err)
		}
	}

	writeSess := func(path, id, cwd, title string) {
		t.Helper()
		content := omp.FormatTitleSlot(title) +
			`{"type":"session","version":3,"id":"` + id + `","timestamp":"2026-12-15T03:00:00Z","cwd":"` + cwd + `"}` + "\n"
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatalf("WriteFile %s: %v", path, err)
		}
	}

	writeSess(
		filepath.Join(home, ".omp", "profiles", "staging", "agent", "sessions", "--proj-a--", "2026-12-15T03-00-00-000Z_staging-1.jsonl"),
		"staging-1", "/proj/a", "Staging session",
	)
	writeSess(
		filepath.Join(customPiDir, "sessions", "--proj-b--", "2026-12-15T03-00-00-000Z_pi-1.jsonl"),
		"pi-1", "/proj/b", "Pi fallback session",
	)
	writeSess(
		filepath.Join(flatOmpDir, "2026-12-15T03-00-00-000Z_flat-omp-1.jsonl"),
		"flat-omp-1", "/proj/flat1", "Flat OMP",
	)
	writeSess(
		filepath.Join(flatPiDir, "2026-12-15T03-00-00-000Z_flat-pi-1.jsonl"),
		"flat-pi-1", "/proj/flat2", "Flat Pi",
	)

	t.Setenv("HOME", home)
	t.Setenv("PI_CODING_AGENT_DIR", customPiDir)
	t.Setenv("OMP_SESSION_DIR", flatOmpDir)
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", flatPiDir)

	// 1. Named OMP_PROFILE must ignore PI_CODING_AGENT_DIR, while still scanning flat session dirs.
	t.Setenv("OMP_PROFILE", "staging")
	agentDir, err := omp.AgentDir()
	if err != nil {
		t.Fatalf("AgentDir(staging): %v", err)
	}
	wantStaging := filepath.Join(home, ".omp", "profiles", "staging", "agent")
	if agentDir != wantStaging {
		t.Fatalf("AgentDir(staging) = %q, want %q", agentDir, wantStaging)
	}

	a := omp.New()
	refs, err := a.Discover()
	if err != nil {
		t.Fatalf("Discover(staging): %v", err)
	}
	ids := map[string]bool{}
	for _, r := range refs {
		ids[r.ID] = true
	}
	if !ids["staging-1"] || !ids["flat-omp-1"] || !ids["flat-pi-1"] {
		t.Fatalf("Discover(staging) missing expected sessions: %+v", ids)
	}
	if ids["pi-1"] {
		t.Fatalf("Discover(staging) should NOT include PI_CODING_AGENT_DIR session pi-1")
	}

	// 2. Default profile ("default" or "") uses PI_CODING_AGENT_DIR fallback.
	t.Setenv("OMP_PROFILE", "default")
	agentDir, err = omp.AgentDir()
	if err != nil {
		t.Fatalf("AgentDir(default): %v", err)
	}
	if agentDir != customPiDir {
		t.Fatalf("AgentDir(default) = %q, want %q", agentDir, customPiDir)
	}
	refs, err = a.Discover()
	if err != nil {
		t.Fatalf("Discover(default): %v", err)
	}
	ids = map[string]bool{}
	for _, r := range refs {
		ids[r.ID] = true
	}
	if !ids["pi-1"] || !ids["flat-omp-1"] || !ids["flat-pi-1"] {
		t.Fatalf("Discover(default) missing expected sessions: %+v", ids)
	}
	if ids["staging-1"] {
		t.Fatalf("Discover(default) should NOT include staging profile session")
	}
}

func TestAuditFullEntryTaxonomyAndRecordClass(t *testing.T) {
	a := omp.New()

	// Verify RecordClass across full taxonomy.
	metadataTypes := []string{
		"title", "thinking_level_change", "model_change", "service_tier_change",
		"usage", "label", "session_info", "leaf", "context_edit", "session_init",
	}
	for _, typ := range metadataTypes {
		if got := a.RecordClass(map[string]any{"type": typ}); got != adapter.RecordMetadata {
			t.Fatalf("RecordClass(%q) = %q, want %q", typ, got, adapter.RecordMetadata)
		}
	}
	contentTypes := []string{"session", "message", "compaction", "branch_summary", "custom", "custom_message"}
	for _, typ := range contentTypes {
		if got := a.RecordClass(map[string]any{"type": typ}); got != adapter.RecordContent {
			t.Fatalf("RecordClass(%q) = %q, want %q", typ, got, adapter.RecordContent)
		}
	}
	if got := a.RecordClass(map[string]any{"type": "unknown_future_type"}); got != adapter.RecordUnknown {
		t.Fatalf("RecordClass(unknown) = %q, want %q", got, adapter.RecordUnknown)
	}

	// Parse transcript containing every taxonomy entry type.
	lines := []string{
		omp.FormatTitleSlot("Full taxonomy"),
		`{"type":"session","version":3,"id":"tax-1","timestamp":"2026-12-15T04:00:00Z","cwd":"/repo/tax"}`,
		`{"type":"session_init","cwd":"/repo/tax","model":"init-model","timestamp":"2026-12-15T04:00:00Z"}`,
		`{"type":"model_change","id":"e1","parentId":null,"timestamp":"2026-12-15T04:00:01Z","modelId":"claude-opus-4-6"}`,
		`{"type":"thinking_level_change","id":"e2","parentId":"e1","timestamp":"2026-12-15T04:00:02Z","thinkingLevel":"high"}`,
		`{"type":"service_tier_change","id":"e3","parentId":"e2","timestamp":"2026-12-15T04:00:03Z","serviceTier":"priority"}`,
		`{"type":"message","id":"e4","parentId":"e3","timestamp":"2026-12-15T04:00:04Z","message":{"role":"user","content":"Run build"}}`,
		`{"type":"message","id":"e5","parentId":"e4","timestamp":"2026-12-15T04:00:05Z","message":{"role":"assistant","content":[{"type":"thinking","thinking":"Checking build"},{"type":"toolCall","id":"call-err","name":"edit","arguments":{"path":"broken.go"}}]}}`,
		`{"type":"message","id":"e6","parentId":"e5","timestamp":"2026-12-15T04:00:06Z","message":{"role":"toolResult","toolCallId":"call-err","toolName":"edit","isError":true,"content":[{"type":"text","text":"permission denied"}]}}`,
		`{"type":"compaction","id":"e7","parentId":"e6","timestamp":"2026-12-15T04:00:07Z","summary":"Compacted history"}`,
		`{"type":"branch_summary","id":"e8","parentId":"e7","timestamp":"2026-12-15T04:00:08Z","summary":"Branch summary text"}`,
		`{"type":"custom_message","id":"e9","parentId":"e8","timestamp":"2026-12-15T04:00:09Z","customType":"hook_note","content":"Injected context"}`,
		`{"type":"label","id":"e10","parentId":"e9","timestamp":"2026-12-15T04:00:10Z","label":"v1-checkpoint"}`,
	}

	sess, err := a.Parse([]byte(strings.Join(lines, "\n") + "\n"))
	if err != nil {
		t.Fatalf("Parse taxonomy: %v", err)
	}
	if sess.Model != "claude-opus-4-6" {
		t.Fatalf("Model = %q, want claude-opus-4-6", sess.Model)
	}

	var (
		sawModelChange    bool
		sawThinkingChange bool
		sawTierChange     bool
		sawToolResultErr  bool
		sawCompaction     bool
		sawBranchSummary  bool
		sawCustomMsg      bool
		sawLabel          bool
	)
	for _, ev := range sess.Events {
		switch {
		case ev.Kind == adapter.EventOther && ev.Tool == "model_change" && ev.Text == "claude-opus-4-6":
			sawModelChange = true
		case ev.Kind == adapter.EventOther && ev.Tool == "thinking_level_change" && ev.Text == "high":
			sawThinkingChange = true
		case ev.Kind == adapter.EventOther && ev.Tool == "service_tier_change" && ev.Text == "priority":
			sawTierChange = true
		case ev.Kind == adapter.EventToolResult && ev.Tool == "edit":
			if !strings.HasPrefix(ev.Text, "[error] ") || !strings.Contains(ev.Text, "permission denied") {
				t.Fatalf("toolResult isError not reflected in text: %q", ev.Text)
			}
			if len(ev.Paths) != 1 || ev.Paths[0] != "broken.go" {
				t.Fatalf("toolResult paths = %v, want [broken.go]", ev.Paths)
			}
			sawToolResultErr = true
		case ev.Kind == adapter.EventCompactSummary && ev.Text == "Compacted history":
			sawCompaction = true
		case ev.Kind == adapter.EventCompactSummary && ev.Tool == "branch_summary" && ev.Text == "Branch summary text":
			sawBranchSummary = true
		case ev.Kind == adapter.EventOther && ev.Tool == "hook_note" && ev.Text == "Injected context":
			sawCustomMsg = true
		case ev.Kind == adapter.EventOther && ev.Tool == "label" && ev.Text == "v1-checkpoint":
			sawLabel = true
		}
	}

	if !sawModelChange || !sawThinkingChange || !sawTierChange || !sawToolResultErr ||
		!sawCompaction || !sawBranchSummary || !sawCustomMsg || !sawLabel {
		t.Fatalf("missing taxonomy events: model=%v thinking=%v tier=%v errResult=%v compact=%v branch=%v custom=%v label=%v",
			sawModelChange, sawThinkingChange, sawTierChange, sawToolResultErr,
			sawCompaction, sawBranchSummary, sawCustomMsg, sawLabel)
	}
}

func TestAuditToolDetailAndFileEditExtraction(t *testing.T) {
	a := omp.New()
	lines := []string{
		`{"type":"session","version":3,"id":"tools-1","timestamp":"2026-12-15T05:00:00Z","cwd":"/repo/tools"}`,
		`{"type":"message","id":"t1","parentId":null,"timestamp":"2026-12-15T05:00:01Z","message":{"role":"assistant","content":[` +
			`{"type":"toolCall","id":"c1","name":"edit","arguments":{"path":"a.go"}},` +
			`{"type":"toolCall","id":"c2","name":"write","arguments":{"file_path":"b.go"}},` +
			`{"type":"toolCall","id":"c3","name":"patch","arguments":{"file":"c.go"}},` +
			`{"type":"toolCall","id":"c4","name":"create_file","arguments":{"target_file":"d.go"}},` +
			`{"type":"toolCall","id":"c5","name":"write_file","arguments":{"path":"e.go"}},` +
			`{"type":"toolCall","id":"c6","name":"str_replace","arguments":{"file_path":"f.go"}},` +
			`{"type":"toolCall","id":"c7","name":"read","arguments":{"file":"readonly.go"}}` +
			`]}}`,
		`{"type":"message","id":"t2","parentId":"t1","timestamp":"2026-12-15T05:00:02Z","message":{"role":"toolResult","toolCallId":"c4","content":[{"type":"text","text":"created"}],"details":{"path":"d.go"}}}`,
	}

	sess, err := a.Parse([]byte(strings.Join(lines, "\n") + "\n"))
	if err != nil {
		t.Fatalf("Parse tools: %v", err)
	}

	wantEdits := map[string]string{
		"edit":        "a.go",
		"write":       "b.go",
		"patch":       "c.go",
		"create_file": "d.go",
		"write_file":  "e.go",
		"str_replace": "f.go",
	}

	gotEdits := map[string]string{}
	var gotRead, gotResult bool
	for _, ev := range sess.Events {
		switch ev.Kind {
		case adapter.EventFileEdit:
			if len(ev.Paths) != 1 {
				t.Fatalf("edit tool %q paths = %v, want 1 path", ev.Tool, ev.Paths)
			}
			gotEdits[ev.Tool] = ev.Paths[0]
		case adapter.EventToolUse:
			if ev.Tool == "read" && len(ev.Paths) == 1 && ev.Paths[0] == "readonly.go" {
				gotRead = true
			}
		case adapter.EventToolResult:
			// toolName omitted in JSON -> correlated from c4 ("create_file"), path from details ("d.go")
			if ev.Tool != "create_file" || len(ev.Paths) != 1 || ev.Paths[0] != "d.go" {
				t.Fatalf("correlated toolResult = %+v, want tool=create_file paths=[d.go]", ev)
			}
			gotResult = true
		}
	}

	for tool, wantPath := range wantEdits {
		if gotEdits[tool] != wantPath {
			t.Fatalf("edit tool %q path = %q, want %q (all=%v)", tool, gotEdits[tool], wantPath, gotEdits)
		}
	}
	if !gotRead || !gotResult {
		t.Fatalf("missing read=%v or correlated result=%v", gotRead, gotResult)
	}
}

func TestAuditExtensionScriptAndLosslessRoundTrip(t *testing.T) {
	// 1. ExtensionScript checks
	script := omp.ExtensionScript()
	for _, needle := range []string{
		`spawn("agit"`,
		`"--runtime", "omp"`,
		`"--session"`,
		`"--path"`,
		`detached: true`,
		`child.unref()`,
		`child.on("error"`,
	} {
		if !strings.Contains(script, needle) {
			t.Fatalf("ExtensionScript missing %q", needle)
		}
	}

	// 2. Render -> Parse round-trip with CJK title, FileEdit, error ToolResult, compaction, branch_summary
	a := omp.New()
	in := &adapter.Session{
		ID:      "audit-rt-99",
		Runtime: "omp",
		Cwd:     "/repo/roundtrip",
		Title:   "深度审计会话测试",
		Model:   "claude-sonnet-4-6",
		Events: []adapter.Event{
			{Kind: adapter.EventUserPrompt, Text: "Fix bug", Timestamp: "2026-12-15T06:00:00Z"},
			{Kind: adapter.EventFileEdit, Tool: "str_replace", Text: `{"path":"srv.go"}`, Paths: []string{"srv.go"}, Timestamp: "2026-12-15T06:00:01Z"},
			{Kind: adapter.EventToolResult, Tool: "str_replace", Text: "[error] conflict", Paths: []string{"srv.go"}, Timestamp: "2026-12-15T06:00:02Z"},
			{Kind: adapter.EventCompactSummary, Text: "Summary A", Timestamp: "2026-12-15T06:00:03Z"},
			{Kind: adapter.EventCompactSummary, Tool: "branch_summary", Text: "Summary B", Timestamp: "2026-12-15T06:00:04Z"},
			{Kind: adapter.EventAssistantReply, Text: "Fixed.", Timestamp: "2026-12-15T06:00:05Z"},
		},
	}

	rendered, err := a.Render(in)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	firstNL := bytes.IndexByte(rendered, '\n')
	if firstNL != omp.TitleSlotBytes-1 {
		t.Fatalf("rendered title slot len = %d, want %d", firstNL+1, omp.TitleSlotBytes)
	}

	parsed, err := a.Parse(rendered)
	if err != nil {
		t.Fatalf("Parse rendered: %v", err)
	}
	if parsed.ID != in.ID || parsed.Title != in.Title || parsed.Cwd != in.Cwd || parsed.Model != in.Model {
		t.Fatalf("round-trip metadata mismatch: got %+v", parsed)
	}
	if len(parsed.Events) != len(in.Events) {
		t.Fatalf("round-trip event count = %d, want %d", len(parsed.Events), len(in.Events))
	}
	if parsed.Events[1].Kind != adapter.EventFileEdit || parsed.Events[1].Tool != "str_replace" {
		t.Fatalf("round-trip FileEdit mismatch: %+v", parsed.Events[1])
	}
	if parsed.Events[2].Kind != adapter.EventToolResult || parsed.Events[2].Text != "[error] conflict" {
		t.Fatalf("round-trip error ToolResult mismatch: %+v", parsed.Events[2])
	}
	if parsed.Events[4].Kind != adapter.EventCompactSummary || parsed.Events[4].Tool != "branch_summary" {
		t.Fatalf("round-trip branch_summary mismatch: %+v", parsed.Events[4])
	}

	// 3. Lossless Install preserves exact raw bytes (including abandoned branch & NUL title padding)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("OMP_PROFILE", "")
	t.Setenv("PI_CODING_AGENT_DIR", "")
	t.Setenv("OMP_SESSION_DIR", "")
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", "")

	inst, err := a.Install(parsed, rendered, omp.RuntimeID, "/repo/roundtrip")
	if err != nil {
		t.Fatalf("Install lossless: %v", err)
	}
	diskBytes, err := os.ReadFile(inst.Path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if !bytes.Equal(diskBytes, rendered) {
		t.Fatalf("lossless Install altered bytes")
	}
}
