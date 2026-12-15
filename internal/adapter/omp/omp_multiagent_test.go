package omp_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CeChat/agit-go/internal/adapter"
	"github.com/CeChat/agit-go/internal/adapter/omp"
	"github.com/CeChat/agit-go/internal/domain/turn"
)

func TestOMPv19FullAgenticSessionRolesEntriesAndContentBlocks(t *testing.T) {
	a := omp.New()

	// Verify extended OMP v19.6.1 RecordClass taxonomy.
	for _, metaType := range []string{
		"title", "title_change", "model_usage", "model_preset", "sampling_change",
		"mode_change", "reset_boundary", "ttsr_injection", "credential_pin",
		"thinking_level_change", "model_change", "service_tier_change", "session_init",
	} {
		if got := a.RecordClass(map[string]any{"type": metaType}); got != adapter.RecordMetadata {
			t.Fatalf("RecordClass(%q) = %q, want %q", metaType, got, adapter.RecordMetadata)
		}
	}

	lines := []string{
		strings.TrimSuffix(omp.FormatTitleSlot("Initial title"), "\n"),
		`{"type":"session","version":3,"id":"omp-v19-agentic","timestamp":"2026-12-15T08:00:00Z","cwd":"/tmp/agent-test-ws"}`,
		`{"type":"title_change","id":"e1","parentId":null,"timestamp":"2026-12-15T08:00:01Z","title":"Agentic OMP v19.6.1 Audit","source":"auto"}`,
		`{"type":"model_change","id":"e2","parentId":"e1","timestamp":"2026-12-15T08:00:02Z","model":"anthropic/claude-opus-4-6","role":"default"}`,
		`{"type":"service_tier_change","id":"e3","parentId":"e2","timestamp":"2026-12-15T08:00:03Z","serviceTier":{"anthropic":"priority"}}`,
		`{"type":"sampling_change","id":"e4","parentId":"e3","timestamp":"2026-12-15T08:00:04Z","sampling":{"temperature":0.2}}`,
		`{"type":"mode_change","id":"e5","parentId":"e4","timestamp":"2026-12-15T08:00:05Z","mode":"plan"}`,
		`{"type":"model_preset","id":"e6","parentId":"e5","timestamp":"2026-12-15T08:00:06Z","preset":"deep-review"}`,
		`{"type":"ttsr_injection","id":"e7","parentId":"e6","timestamp":"2026-12-15T08:00:07Z","injectedRules":["no-force-push","check-tests"]}`,
		`{"type":"credential_pin","id":"e8","parentId":"e7","timestamp":"2026-12-15T08:00:08Z","provider":"anthropic","hash":"deadbeef"}`,
		`{"type":"custom","id":"e9","parentId":"e8","timestamp":"2026-12-15T08:00:09Z","customType":"ext-state","data":{"step":1}}`,
		// Turn 1: User message with multimodal blocks + numeric ms timestamp
		`{"type":"message","id":"m1","parentId":"e9","timestamp":"2026-12-15T08:00:10Z","message":{"role":"user","content":[{"type":"text","text":"Audit the build"},{"type":"image","mimeType":"image/png","data":"AA=="},{"type":"audio","mimeType":"audio/wav","sourcePath":"local://voice.wav","data":"AA=="},{"type":"video","videoId":"vid-1","mimeType":"video/mp4","sourcePath":"local://demo.mp4"},{"type":"document","name":"spec.pdf","mimeType":"application/pdf"}],"timestamp":1765785610000}}`,
		// FileMention message
		`{"type":"message","id":"m2","parentId":"m1","timestamp":"2026-12-15T08:00:11Z","message":{"role":"fileMention","files":[{"path":"go.mod","content":"module demo"},{"path":"main.go","content":"package main"}],"timestamp":1765785611000}}`,
		// Developer message
		`{"type":"message","id":"m3","parentId":"m2","timestamp":"2026-12-15T08:00:12Z","message":{"role":"developer","content":"Follow strict Go conventions.","timestamp":1765785612000}}`,
		// Assistant with thinking, redactedThinking, fallback, anthropicServerTool, image, and toolCall
		`{"type":"message","id":"m4","parentId":"m3","timestamp":"2026-12-15T08:00:13Z","message":{"role":"assistant","model":"claude-opus-4-6","content":[` +
			`{"type":"thinking","thinking":"Inspecting workspace"},` +
			`{"type":"redactedThinking","data":"opaque"},` +
			`{"type":"fallback","from":{"model":"claude-opus-4-6"},"to":{"model":"claude-sonnet-4-6"}},` +
			`{"type":"anthropicServerTool","block":{"type":"server_tool_use","id":"srv_1","name":"web_search","input":{"query":"omp v19.6.1"}}},` +
			`{"type":"anthropicServerTool","block":{"type":"web_search_tool_result","tool_use_id":"srv_1","content":"search result text"}},` +
			`{"type":"image","mimeType":"image/png","data":"BB=="},` +
			`{"type":"text","text":"Running tests now."}` +
			`],"timestamp":1765785613000}}`,
		// User steering interjection
		`{"type":"message","id":"m5","parentId":"m4","timestamp":"2026-12-15T08:00:14Z","message":{"role":"user","steering":true,"content":"Also check race detector","timestamp":1765785614000}}`,
		// bashExecution (success + image)
		`{"type":"message","id":"m6","parentId":"m5","timestamp":"2026-12-15T08:00:15Z","message":{"role":"bashExecution","command":"go test -race ./...","output":"PASS\nok all","exitCode":0,"cancelled":false,"truncated":false,"images":[{"type":"image","mimeType":"image/png","data":"CC=="}],"timestamp":1765785615000}}`,
		// bashExecution (non-zero exit)
		`{"type":"message","id":"m7","parentId":"m6","timestamp":"2026-12-15T08:00:16Z","message":{"role":"bashExecution","command":"false","output":"command failed","exitCode":1,"cancelled":false,"truncated":false,"timestamp":1765785616000}}`,
		// pythonExecution (success)
		`{"type":"message","id":"m8","parentId":"m7","timestamp":"2026-12-15T08:00:17Z","message":{"role":"pythonExecution","code":"print(2+2)","output":"4","exitCode":0,"cancelled":false,"truncated":false,"timestamp":1765785617000}}`,
		// branchSummary & compactionSummary message roles
		`{"type":"message","id":"m9","parentId":"m8","timestamp":"2026-12-15T08:00:18Z","message":{"role":"branchSummary","summary":"Summarized branch A","fromId":"m4","timestamp":1765785618000}}`,
		`{"type":"message","id":"m10","parentId":"m9","timestamp":"2026-12-15T08:00:19Z","message":{"role":"compactionSummary","summary":"Compacted 12k tokens","tokensBefore":12000,"timestamp":1765785619000}}`,
		// custom (/tan result) & hookMessage
		`{"type":"message","id":"m11","parentId":"m10","timestamp":"2026-12-15T08:00:20Z","message":{"role":"custom","customType":"tan-result","content":"","display":true,"details":{"agentId":"Tangent1","work":"check docs","report":"Docs look clean","sessionFile":"/tmp/agent-test-ws/Tangent1.jsonl"},"timestamp":1765785620000}}`,
		`{"type":"message","id":"m12","parentId":"m11","timestamp":"2026-12-15T08:00:21Z","message":{"role":"hookMessage","customType":"legacy-hook","content":"Legacy hook output","display":true,"timestamp":1765785621000}}`,
		// Assistant error turn with empty content
		`{"type":"message","id":"m13","parentId":"m12","timestamp":"2026-12-15T08:00:22Z","message":{"role":"assistant","model":"claude-sonnet-4-6","content":[],"stopReason":"error","errorMessage":"rate limit exceeded","timestamp":1765785622000}}`,
		// Reset boundary
		`{"type":"reset_boundary","id":"m14","parentId":"m13","timestamp":"2026-12-15T08:00:23Z"}`,
		// Turn 2: Final user prompt & reply
		`{"type":"message","id":"m15","parentId":"m14","timestamp":"2026-12-15T08:00:24Z","message":{"role":"user","content":"All done?","timestamp":1765785624000}}`,
		`{"type":"message","id":"m16","parentId":"m15","timestamp":"2026-12-15T08:00:25Z","message":{"role":"assistant","model":"claude-sonnet-4-6","content":[{"type":"text","text":"Yes, everything passed."}],"timestamp":1765785625000}}`,
		// Off-branch model_usage appended at the very end with activeLeafId pointing back to m16!
		// Must NOT drop m2..m16!
		`{"type":"model_usage","id":"mu1","parentId":"m1","activeLeafId":"m16","timestamp":"2026-12-15T08:00:26Z","purpose":"title-gen","model":"claude-haiku-4-5"}`,
	}

	sess, err := a.Parse([]byte(strings.Join(lines, "\n") + "\n"))
	if err != nil {
		t.Fatalf("Parse v19 session: %v", err)
	}
	if sess.Title != "Agentic OMP v19.6.1 Audit" {
		t.Fatalf("Title = %q, want updated title_change", sess.Title)
	}
	if sess.Model != "claude-sonnet-4-6" {
		t.Fatalf("Model = %q, want claude-sonnet-4-6", sess.Model)
	}

	// Verify activeLeafId preserved Turn 2 (m15/m16) despite trailing off-branch model_usage (mu1 -> m1).
	turns := turn.Split(sess)
	// Leading metadata before m1 forms preamble turn 0, plus Turn 1 (m1) and Turn 2 (m15) => 3 turns, 2 user prompts.
	counts := sess.Counts()
	if counts.Prompts != 2 {
		t.Fatalf("Prompts = %d, want 2 (activeLeafId may have truncated branch!)", counts.Prompts)
	}
	if counts.Interjections != 1 {
		t.Fatalf("Interjections = %d, want 1 (steering:true)", counts.Interjections)
	}
	// Tools: server_tool_use(web_search) + 2 bashExecution + 1 pythonExecution = 4 tools
	if counts.Tools != 4 {
		t.Fatalf("Tools = %d, want 4", counts.Tools)
	}
	// Outputs: web_search_tool_result + 2 bashExecution + 1 pythonExecution = 4 outputs
	if counts.Outputs != 4 {
		t.Fatalf("Outputs = %d, want 4", counts.Outputs)
	}
	// Compactions: branchSummary + compactionSummary = 2
	if counts.Compactions != 2 {
		t.Fatalf("Compactions = %d, want 2", counts.Compactions)
	}
	if len(turns) < 2 {
		t.Fatalf("len(turns) = %d, want >= 2", len(turns))
	}

	// Spot-check specific parsed events
	var (
		sawMultimodalUser bool
		sawFileMention    bool
		sawDeveloper      bool
		sawRedacted       bool
		sawBashErr        bool
		sawPython         bool
		sawTanResult      bool
		sawHookMsg        bool
		sawErrorReply     bool
		sawFinalReply     bool
	)
	for _, ev := range sess.Events {
		switch {
		case ev.Kind == adapter.EventUserPrompt && strings.Contains(ev.Text, "[image: image/png]") &&
			strings.Contains(ev.Text, "[audio: audio/wav (local://voice.wav)]") &&
			strings.Contains(ev.Text, "[video: video/mp4 (vid-1)]") &&
			strings.Contains(ev.Text, "[document: spec.pdf (application/pdf)]"):
			sawMultimodalUser = true
		case ev.Kind == adapter.EventOther && ev.Tool == "fileMention" && len(ev.Paths) == 2:
			sawFileMention = true
		case ev.Kind == adapter.EventOther && ev.Tool == "developer" && strings.Contains(ev.Text, "strict Go"):
			sawDeveloper = true
		case ev.Kind == adapter.EventOther && ev.Tool == "redacted_thinking":
			sawRedacted = true
		case ev.Kind == adapter.EventToolResult && ev.Tool == "bash" && strings.HasPrefix(ev.Text, "[error] command failed"):
			sawBashErr = true
		case ev.Kind == adapter.EventToolResult && ev.Tool == "python" && ev.Text == "4":
			sawPython = true
		case ev.Kind == adapter.EventOther && ev.Tool == "tan-result" && strings.Contains(ev.Text, "Docs look clean") && len(ev.Paths) == 1:
			sawTanResult = true
		case ev.Kind == adapter.EventOther && ev.Tool == "legacy-hook" && ev.Text == "Legacy hook output":
			sawHookMsg = true
		case ev.Kind == adapter.EventAssistantReply && ev.Text == "[error] rate limit exceeded":
			sawErrorReply = true
		case ev.Kind == adapter.EventAssistantReply && ev.Text == "Yes, everything passed.":
			sawFinalReply = true
		}
	}
	if !sawMultimodalUser || !sawFileMention || !sawDeveloper || !sawRedacted ||
		!sawBashErr || !sawPython || !sawTanResult || !sawHookMsg || !sawErrorReply || !sawFinalReply {
		t.Fatalf("missing expected v19 events: multimodal=%v fileMention=%v dev=%v redacted=%v bashErr=%v py=%v tan=%v hook=%v errReply=%v final=%v",
			sawMultimodalUser, sawFileMention, sawDeveloper, sawRedacted,
			sawBashErr, sawPython, sawTanResult, sawHookMsg, sawErrorReply, sawFinalReply)
	}
}

func TestOMPMultiAgentSubagentTaskAndDiscovery(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	t.Setenv("OMP_PROFILE", "")
	t.Setenv("PI_CODING_AGENT_DIR", "")
	t.Setenv("OMP_SESSION_DIR", "")
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", "")

	a := omp.New()

	// 1. Test CWD encoding matches OMP v19.6.1 session-paths.ts
	wsUnderTmp := filepath.Join(os.TempDir(), "agent-test-ws")
	if got := omp.EncodeSessionDirName(wsUnderTmp); got != "-tmp-agent-test-ws" {
		t.Fatalf("EncodeSessionDirName(%q) = %q, want -tmp-agent-test-ws", wsUnderTmp, got)
	}
	candidates := omp.SessionDirNames(wsUnderTmp)
	if len(candidates) != 2 || candidates[0] != "-tmp-agent-test-ws" || !strings.HasPrefix(candidates[1], "--") {
		t.Fatalf("SessionDirNames(%q) = %v", wsUnderTmp, candidates)
	}
	// Test non-temp HOME encoding (t.TempDir() lives under /tmp, where temp-root precedence applies).
	t.Run("non_temp_home_encoding", func(t *testing.T) {
		t.Setenv("HOME", "/home/omp-test-user")
		wsUnderHome := "/home/omp-test-user/code/agit-go"
		if got := omp.EncodeSessionDirName(wsUnderHome); got != "-code-agit-go" {
			t.Fatalf("EncodeSessionDirName(%q) = %q, want -code-agit-go", wsUnderHome, got)
		}
		if got := omp.EncodeSessionDirName("/home/omp-test-user"); got != "-" {
			t.Fatalf("EncodeSessionDirName(HOME) = %q, want -", got)
		}
	})
	if got := omp.EncodeSessionDirName("/opt/external/repo"); got != "--opt-external-repo--" {
		t.Fatalf("EncodeSessionDirName(/opt/external/repo) = %q, want --opt-external-repo--", got)
	}

	// 2. Build a realistic OMP v19.6.1 multi-agent session layout on disk:
	//    <sessions>/-tmp-agent-test-ws/2026-12-15T08-00-00-000Z_parent-multi-1.jsonl
	//    <sessions>/-tmp-agent-test-ws/2026-12-15T08-00-00-000Z_parent-multi-1/Scout.jsonl
	//    <sessions>/-tmp-agent-test-ws/2026-12-15T08-00-00-000Z_parent-multi-1/Scout/Helper.jsonl
	//    <sessions>/-tmp-agent-test-ws/2026-12-15T08-00-00-000Z_parent-multi-1/Reviewer.jsonl (+ .aborted tombstone)
	//    <sessions>/-tmp-agent-test-ws/2026-12-15T08-00-00-000Z_parent-multi-1/__advisor.main.jsonl (skipped)
	//    <sessions>/-tmp-agent-test-ws/2026-12-15T08-00-00-000Z_parent-multi-1/Scout.jsonl.123.bak (skipped)
	//    <sessions>/--tmp-agent-test-ws--/2026-12-15T07-00-00-000Z_legacy-bucket-1.jsonl (legacy CWD bucket)
	sessRoot, err := omp.SessionsDir()
	if err != nil {
		t.Fatalf("SessionsDir: %v", err)
	}
	modernBucket := filepath.Join(sessRoot, "-tmp-agent-test-ws")
	legacyBucket := filepath.Join(sessRoot, "--tmp-agent-test-ws--")
	parentStem := "2026-12-15T08-00-00-000Z_parent-multi-1"
	parentPath := filepath.Join(modernBucket, parentStem+".jsonl")
	subDir := filepath.Join(modernBucket, parentStem)
	nestedDir := filepath.Join(subDir, "Scout")
	artifactPath := filepath.Join(subDir, "artifacts", "Scout.md")
	patchPath := filepath.Join(subDir, "artifacts", "Reviewer.patch")

	for _, d := range []string{modernBucket, legacyBucket, nestedDir, filepath.Dir(artifactPath)} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	parentTranscript := strings.Join([]string{
		strings.TrimSuffix(omp.FormatTitleSlot("Multi-agent OMP audit"), "\n"),
		`{"type":"session","version":3,"id":"parent-multi-1","timestamp":"2026-12-15T08:00:00Z","cwd":"` + wsUnderTmp + `"}`,
		`{"type":"message","id":"p1","parentId":null,"timestamp":"2026-12-15T08:00:01Z","message":{"role":"user","content":"Audit parser and tests in parallel","timestamp":1765785601000}}`,
		// Batch task toolCall spawning 2 subagents
		`{"type":"message","id":"p2","parentId":"p1","timestamp":"2026-12-15T08:00:02Z","message":{"role":"assistant","model":"claude-opus-4-6","content":[` +
			`{"type":"toolCall","id":"call_task_1","name":"task","arguments":{"context":"Audit internal/adapter/omp","tasks":[{"name":"Scout","agent":"scout","task":"Inspect omp.go","solutionSpace":"narrow"},{"name":"Reviewer","agent":"reviewer","task":"Inspect tests","solutionSpace":"narrow"}]}}` +
			`],"timestamp":1765785602000}}`,
		// ToolResult with empty content so adapter synthesizes summary from details.results[] AND extracts outputPath/patchPath!
		`{"type":"message","id":"p3","parentId":"p2","timestamp":"2026-12-15T08:00:10Z","message":{"role":"toolResult","toolCallId":"call_task_1","toolName":"task","content":[],"isError":false,"details":{` +
			`"totalDurationMs":8000,` +
			`"outputPaths":["` + artifactPath + `"],` +
			`"results":[` +
			`{"index":0,"id":"Scout","agent":"scout","task":"Inspect omp.go","assignment":"Inspect omp.go","exitCode":0,"output":"All entry types verified","outputPath":"` + artifactPath + `","durationMs":4000,"tokens":900,"requests":2},` +
			`{"index":1,"id":"Reviewer","agent":"reviewer","task":"Inspect tests","assignment":"Inspect tests","exitCode":0,"output":"Tests need subagent coverage","patchPath":"` + patchPath + `","nestedPatchPaths":["/tmp/nested.patch"],"durationMs":4000,"tokens":800,"requests":2}` +
			`]},"timestamp":1765785610000}}`,
		`{"type":"message","id":"p4","parentId":"p3","timestamp":"2026-12-15T08:00:12Z","message":{"role":"assistant","model":"claude-opus-4-6","content":[{"type":"text","text":"Both subagents finished."}],"timestamp":1765785612000}}`,
	}, "\n") + "\n"

	scoutTranscript := strings.Join([]string{
		`{"type":"session","version":3,"id":"sub-scout-1","timestamp":"2026-12-15T08:00:03Z","cwd":"` + wsUnderTmp + `","parentSession":"` + parentPath + `","forkTrigger":"task"}`,
		`{"type":"session_init","id":"si1","parentId":null,"timestamp":"2026-12-15T08:00:03Z","systemPrompt":["You are Scout"],"task":"Inspect omp.go","agent":"scout","resolvedModel":"anthropic/claude-sonnet-4-6","parentToolCallId":"call_task_1","tools":["read","grep"]}`,
		`{"type":"message","id":"s1","parentId":"si1","timestamp":"2026-12-15T08:00:04Z","message":{"role":"user","content":"Inspect omp.go","timestamp":1765785604000}}`,
		`{"type":"message","id":"s2","parentId":"s1","timestamp":"2026-12-15T08:00:05Z","message":{"role":"assistant","model":"claude-sonnet-4-6","content":[{"type":"toolCall","id":"sc1","name":"read","arguments":{"path":"internal/adapter/omp/omp.go"}}],"timestamp":1765785605000}}`,
		`{"type":"message","id":"s3","parentId":"s2","timestamp":"2026-12-15T08:00:06Z","message":{"role":"toolResult","toolCallId":"sc1","toolName":"read","content":[{"type":"text","text":"package omp"}],"isError":false,"timestamp":1765785606000}}`,
		`{"type":"message","id":"s4","parentId":"s3","timestamp":"2026-12-15T08:00:07Z","message":{"role":"assistant","model":"claude-sonnet-4-6","content":[{"type":"text","text":"All entry types verified"}],"timestamp":1765785607000}}`,
	}, "\n") + "\n"

	helperTranscript := strings.Join([]string{
		`{"type":"session","version":3,"id":"sub-helper-1","timestamp":"2026-12-15T08:00:05Z","cwd":"` + wsUnderTmp + `","parentSession":"` + filepath.Join(subDir, "Scout.jsonl") + `","forkTrigger":"task"}`,
		`{"type":"session_init","id":"hi1","parentId":null,"timestamp":"2026-12-15T08:00:05Z","systemPrompt":["You are Helper"],"task":"Check helper funcs","agent":"scout","resolvedModel":"anthropic/claude-haiku-4-5","parentToolCallId":"sc_nested","tools":["read"]}`,
		`{"type":"message","id":"h1","parentId":"hi1","timestamp":"2026-12-15T08:00:06Z","message":{"role":"user","content":"Check helper funcs","timestamp":1765785606000}}`,
	}, "\n") + "\n"

	reviewerTranscript := strings.Join([]string{
		`{"type":"session","version":3,"id":"sub-reviewer-1","timestamp":"2026-12-15T08:00:03Z","cwd":"` + wsUnderTmp + `","parentSession":"` + parentPath + `","forkTrigger":"task"}`,
		`{"type":"session_init","id":"ri1","parentId":null,"timestamp":"2026-12-15T08:00:03Z","systemPrompt":["You are Reviewer"],"task":"Inspect tests","agent":"reviewer","parentToolCallId":"call_task_1","tools":["read"]}`,
	}, "\n") + "\n"

	advisorTranscript := `{"type":"session","version":3,"id":"advisor-1","timestamp":"2026-12-15T08:00:03Z","cwd":"` + wsUnderTmp + `"}` + "\n"
	legacyTranscript := `{"type":"session","version":3,"id":"legacy-bucket-1","timestamp":"2026-12-15T07:00:00Z","cwd":"` + wsUnderTmp + `"}` + "\n"

	files := map[string]string{
		parentPath:                                                                    parentTranscript,
		filepath.Join(subDir, "Scout.jsonl"):                                          scoutTranscript,
		filepath.Join(nestedDir, "Helper.jsonl"):                                      helperTranscript,
		filepath.Join(subDir, "Reviewer.jsonl"):                                       reviewerTranscript,
		filepath.Join(subDir, "Reviewer.jsonl.aborted"):                               "",
		filepath.Join(subDir, "__advisor.main.jsonl"):                                 advisorTranscript,
		filepath.Join(subDir, "Scout.jsonl.123.bak"):                                  scoutTranscript,
		filepath.Join(legacyBucket, "2026-12-15T07-00-00-000Z_legacy-bucket-1.jsonl"): legacyTranscript,
	}
	for p, content := range files {
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatalf("WriteFile(%s): %v", p, err)
		}
	}

	// 3. Parse parent session and verify task toolCall + toolResult details + artifact paths + round-trip
	parentSess, err := a.Parse([]byte(parentTranscript))
	if err != nil {
		t.Fatalf("Parse parent: %v", err)
	}
	if parentSess.Counts().Tools != 1 || parentSess.Counts().Outputs != 1 || parentSess.Counts().Prompts != 1 {
		t.Fatalf("parent counts = %+v, want prompts=1 tools=1 outputs=1", parentSess.Counts())
	}
	var taskCallEv, taskResEv adapter.Event
	for _, ev := range parentSess.Events {
		if ev.Kind == adapter.EventToolUse && ev.Tool == "task" {
			taskCallEv = ev
		}
		if ev.Kind == adapter.EventToolResult && ev.Tool == "task" {
			taskResEv = ev
		}
	}
	if !strings.Contains(taskCallEv.Text, `"Scout"`) || !strings.Contains(taskCallEv.Text, `"Reviewer"`) {
		t.Fatalf("task toolCall args missing subagents: %q", taskCallEv.Text)
	}
	if !strings.Contains(taskResEv.Text, "[subagent Scout (scout)]") || !strings.Contains(taskResEv.Text, "All entry types verified") {
		t.Fatalf("task toolResult summary missing Scout details: %q", taskResEv.Text)
	}
	if len(taskResEv.Paths) != 3 {
		t.Fatalf("task toolResult paths = %v, want 3 (artifactPath, patchPath, nestedPatch)", taskResEv.Paths)
	}

	// Render -> Parse round-trip preserves task arguments, output, and all 3 paths
	rendered, err := a.Render(parentSess)
	if err != nil {
		t.Fatalf("Render parent: %v", err)
	}
	reparsed, err := a.Parse(rendered)
	if err != nil {
		t.Fatalf("Parse rendered parent: %v", err)
	}
	if reparsed.Counts().Tools != 1 || reparsed.Counts().Outputs != 1 {
		t.Fatalf("reparsed counts = %+v", reparsed.Counts())
	}

	// 4. Parse subagent session (Scout) and verify session_init resolvedModel + task + tools
	scoutSess, err := a.Parse([]byte(scoutTranscript))
	if err != nil {
		t.Fatalf("Parse scout: %v", err)
	}
	if scoutSess.ID != "sub-scout-1" || scoutSess.Model != "claude-sonnet-4-6" {
		t.Fatalf("scout metadata = %+v", scoutSess)
	}
	if scoutSess.Counts().Prompts != 1 || scoutSess.Counts().Tools != 1 || scoutSess.Counts().Outputs != 1 {
		t.Fatalf("scout counts = %+v", scoutSess.Counts())
	}

	// 5. DiscoverSubSessions finds Scout, Scout/Helper, Reviewer (Aborted=true), skips __advisor & .bak
	subs, err := omp.DiscoverSubSessions(parentPath)
	if err != nil {
		t.Fatalf("DiscoverSubSessions: %v", err)
	}
	if len(subs) != 3 {
		t.Fatalf("DiscoverSubSessions len = %d, want 3: %+v", len(subs), subs)
	}
	subByKey := make(map[string]omp.SubSessionRef, len(subs))
	for _, s := range subs {
		subByKey[s.Key] = s
	}
	if s := subByKey["Scout"]; s.SessionID != "sub-scout-1" || s.Agent != "scout" || s.ParentToolCallID != "call_task_1" || s.Aborted {
		t.Fatalf("unexpected Scout subsession: %+v", s)
	}
	if h := subByKey["Scout/Helper"]; h.SessionID != "sub-helper-1" || h.ParentKey != "Scout" || h.Agent != "scout" {
		t.Fatalf("unexpected Scout/Helper subsession: %+v", h)
	}
	if r := subByKey["Reviewer"]; r.SessionID != "sub-reviewer-1" || !r.Aborted || r.Ref.Title == "" {
		t.Fatalf("unexpected Reviewer subsession: %+v", r)
	}

	// 6. Discover() finds parent, all 3 subagents, and legacy-bucket session (skips __advisor & .bak)
	refs, err := a.Discover()
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	foundIDs := make(map[string]adapter.SessionRef, len(refs))
	for _, ref := range refs {
		foundIDs[ref.ID] = ref
	}
	for _, wantID := range []string{"parent-multi-1", "sub-scout-1", "sub-helper-1", "sub-reviewer-1", "legacy-bucket-1"} {
		if _, ok := foundIDs[wantID]; !ok {
			t.Fatalf("Discover missing %q; got keys: %v", wantID, foundIDs)
		}
	}
	if _, leaked := foundIDs["advisor-1"]; leaked {
		t.Fatalf("Discover should skip __advisor transcripts")
	}

	// 7. Locate() resolves both parent and nested subagent session IDs
	for _, tc := range []struct {
		id       string
		wantPath string
	}{
		{"parent-multi-1", parentPath},
		{"sub-scout-1", filepath.Join(subDir, "Scout.jsonl")},
		{"sub-helper-1", filepath.Join(nestedDir, "Helper.jsonl")},
		{"legacy-bucket-1", filepath.Join(legacyBucket, "2026-12-15T07-00-00-000Z_legacy-bucket-1.jsonl")},
	} {
		gotPath, err := a.Locate(tc.id)
		if err != nil || gotPath != tc.wantPath {
			t.Fatalf("Locate(%q) = (%q, %v), want %q", tc.id, gotPath, err, tc.wantPath)
		}
	}
}

func TestOMPRenderMultiToolCallFIFOPairing(t *testing.T) {
	a := omp.New()
	in := &adapter.Session{
		ID:      "fifo-pair-1",
		Runtime: "omp",
		Cwd:     "/repo/fifo",
		Title:   "FIFO Tool Pairing",
		Events: []adapter.Event{
			{Kind: adapter.EventUserPrompt, Text: "Read two files"},
			{Kind: adapter.EventToolUse, Tool: "read", Text: `{"path":"a.go"}`, Paths: []string{"a.go"}},
			{Kind: adapter.EventToolUse, Tool: "grep", Text: `{"pattern":"foo"}`},
			{Kind: adapter.EventToolResult, Tool: "read", Text: "contents of a.go", Paths: []string{"a.go"}},
			{Kind: adapter.EventToolResult, Tool: "grep", Text: "match in b.go"},
		},
	}

	rendered, err := a.Render(in)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	parsed, err := a.Parse(rendered)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if parsed.Counts().Tools != 2 || parsed.Counts().Outputs != 2 {
		t.Fatalf("counts = %+v, want tools=2 outputs=2", parsed.Counts())
	}
	if parsed.Events[3].Tool != "read" || parsed.Events[4].Tool != "grep" {
		t.Fatalf("tool results order mismatch: %+v %+v", parsed.Events[3], parsed.Events[4])
	}
}
