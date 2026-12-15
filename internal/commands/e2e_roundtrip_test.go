package commands_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/CeChat/agit-go/internal/adapter"
	"github.com/CeChat/agit-go/internal/adapter/all"
	"github.com/CeChat/agit-go/internal/adapter/claudecode"
	"github.com/CeChat/agit-go/internal/adapter/omp"
	"github.com/CeChat/agit-go/internal/adapter/pi"
	"github.com/CeChat/agit-go/internal/exitcode"
	"github.com/CeChat/agit-go/internal/mcp"
)

type cliEnvelope struct {
	Schema        string          `json:"schema"`
	SchemaVersion int             `json:"schema_version"`
	Command       string          `json:"command"`
	OK            bool            `json:"ok"`
	ExitCode      int             `json:"exit_code"`
	Category      string          `json:"category"`
	Data          json.RawMessage `json:"data"`
	Error         string          `json:"error"`
}

func decodeCLIEnvelope(t *testing.T, raw string, wantCmd string) cliEnvelope {
	t.Helper()
	var env cliEnvelope
	if err := json.Unmarshal([]byte(raw), &env); err != nil {
		t.Fatalf("unmarshal JSON envelope for %q: %v\nraw:\n%s", wantCmd, err, raw)
	}
	if env.Schema != "cli-output" || env.SchemaVersion != 2 {
		t.Fatalf("unexpected envelope schema for %q: %+v", wantCmd, env)
	}
	if env.Command != wantCmd {
		t.Fatalf("envelope command = %q, want %q", env.Command, wantCmd)
	}
	if !env.OK || env.ExitCode != exitcode.Ok.Int() {
		t.Fatalf("envelope for %q not ok: ok=%v exit=%d err=%q", wantCmd, env.OK, env.ExitCode, env.Error)
	}
	return env
}

func TestE2EMultiRuntimeRoundtrip(t *testing.T) {
	all.RegisterAll()

	// 1. Isolate HOME, AGIT_HOME, runtime env vars, and workspace directory.
	tmpHome := t.TempDir()
	agitHome := filepath.Join(tmpHome, ".agit")
	workDir := filepath.Join(tmpHome, "workspace", "acme-demo")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatalf("mkdir workspace: %v", err)
	}

	origWD, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	if err := os.Chdir(workDir); err != nil {
		t.Fatalf("chdir workspace: %v", err)
	}
	t.Cleanup(func() {
		_ = os.Chdir(origWD)
	})

	t.Setenv("HOME", tmpHome)
	t.Setenv("AGIT_HOME", agitHome)
	t.Setenv("OMP_PROFILE", "")
	t.Setenv("PI_CODING_AGENT_DIR", "")
	t.Setenv("OMP_SESSION_DIR", "")
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", "")
	t.Setenv("NO_COLOR", "1")
	t.Setenv("GIT_AUTHOR_NAME", "Acme Bot")
	t.Setenv("GIT_AUTHOR_EMAIL", "bot@acme.example")
	t.Setenv("GIT_COMMITTER_NAME", "Acme Bot")
	t.Setenv("GIT_COMMITTER_EMAIL", "bot@acme.example")

	// 2. Create a realistic OMP (oh-my-pi) session JSONL with:
	//    - a fixed-width 256-byte CJK title slot,
	//    - tree-branched turns (including an abandoned sibling branch),
	//    - tool calls + file paths (read/edit/write),
	//    - a concatenated synthetic secret token (no contiguous secret literal).
	projDir, err := omp.ProjectDir(workDir)
	if err != nil {
		t.Fatalf("omp.ProjectDir: %v", err)
	}
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatalf("mkdir omp project dir: %v", err)
	}

	sessionID := "0195a000-0000-7000-8000-00000000e2e1"
	cjkTitle := "修復支付閘道認證與重構測試流程 — CJK 標題"
	titleSlot := omp.FormatTitleSlot(cjkTitle)
	if len(titleSlot) != omp.TitleSlotBytes {
		t.Fatalf("expected %d-byte OMP title slot, got %d bytes", omp.TitleSlotBytes, len(titleSlot))
	}
	if !utf8.ValidString(titleSlot) {
		t.Fatalf("OMP CJK title slot produced invalid UTF-8")
	}

	// Build synthetic secret via concatenation to satisfy push-protection rules.
	syntheticSecret := "sk_" + "live_" + "99SyntheticTestToken0123456789AB"
	abandonedMarker := "ABANDONED_SIBLING_BRANCH_DO_NOT_INCLUDE"

	baseTime := time.Now().UTC().Truncate(time.Second)
	ts := func(sec int) string {
		return baseTime.Add(time.Duration(sec) * time.Second).Format(time.RFC3339)
	}

	writeJSONLine := func(v any) string {
		b, merr := json.Marshal(v)
		if merr != nil {
			t.Fatalf("marshal jsonl record: %v", merr)
		}
		return string(b) + "\n"
	}

	var ompBuf strings.Builder
	ompBuf.WriteString(titleSlot)
	ompBuf.WriteString(writeJSONLine(map[string]any{
		"type":      "session",
		"version":   omp.SessionVersion,
		"id":        sessionID,
		"timestamp": ts(0),
		"cwd":       workDir,
	}))
	// Turn 1 root user prompt containing the synthetic secret.
	ompBuf.WriteString(writeJSONLine(map[string]any{
		"type":      "message",
		"id":        "m1",
		"parentId":  nil,
		"timestamp": ts(1),
		"message": map[string]any{
			"role": "user",
			"content": []map[string]any{
				{
					"type": "text",
					"text": "Audit internal/billing/stripe.go and remove hardcoded key " + syntheticSecret + " immediately.",
				},
			},
		},
	}))
	// Abandoned sibling branch off m1 (should be excluded by tree walk).
	ompBuf.WriteString(writeJSONLine(map[string]any{
		"type":      "message",
		"id":        "m2_abandoned",
		"parentId":  "m1",
		"timestamp": ts(2),
		"message": map[string]any{
			"role":  "assistant",
			"model": "claude-sonnet-4-5",
			"content": []map[string]any{
				{"type": "text", "text": abandonedMarker},
			},
		},
	}))
	// Active branch: assistant reads & edits internal/billing/stripe.go.
	ompBuf.WriteString(writeJSONLine(map[string]any{
		"type":      "message",
		"id":        "m2",
		"parentId":  "m1",
		"timestamp": ts(3),
		"message": map[string]any{
			"role":  "assistant",
			"model": "claude-sonnet-4-5",
			"content": []map[string]any{
				{"type": "thinking", "thinking": "Inspect billing config and switch to os.Getenv."},
				{
					"type": "toolCall",
					"id":   "call_read_1",
					"name": "read",
					"arguments": map[string]any{
						"path": "internal/billing/stripe.go",
					},
				},
				{
					"type": "toolCall",
					"id":   "call_edit_1",
					"name": "edit",
					"arguments": map[string]any{
						"path":       "internal/billing/stripe.go",
						"old_string": "apiKey := hardcoded",
						"new_string": "apiKey := os.Getenv(\"STRIPE_API_KEY\")",
					},
				},
				{
					"type": "text",
					"text": "Removed the hardcoded Stripe key from internal/billing/stripe.go and switched to STRIPE_API_KEY.",
				},
			},
		},
	}))
	ompBuf.WriteString(writeJSONLine(map[string]any{
		"type":      "message",
		"id":        "m3",
		"parentId":  "m2",
		"timestamp": ts(4),
		"message": map[string]any{
			"role":       "toolResult",
			"toolCallId": "call_edit_1",
			"toolName":   "edit",
			"content": []map[string]any{
				{"type": "text", "text": "Edited internal/billing/stripe.go successfully."},
			},
		},
	}))
	// Turn 2: user asks for regression tests; assistant writes internal/billing/stripe_test.go.
	ompBuf.WriteString(writeJSONLine(map[string]any{
		"type":      "message",
		"id":        "m4",
		"parentId":  "m3",
		"timestamp": ts(10),
		"message": map[string]any{
			"role": "user",
			"content": []map[string]any{
				{
					"type": "text",
					"text": "Add unit tests in internal/billing/stripe_test.go to verify STRIPE_API_KEY loading.",
				},
			},
		},
	}))
	ompBuf.WriteString(writeJSONLine(map[string]any{
		"type":      "message",
		"id":        "m5",
		"parentId":  "m4",
		"timestamp": ts(12),
		"message": map[string]any{
			"role":  "assistant",
			"model": "claude-sonnet-4-5",
			"content": []map[string]any{
				{
					"type": "toolCall",
					"id":   "call_write_2",
					"name": "write",
					"arguments": map[string]any{
						"path":    "internal/billing/stripe_test.go",
						"content": "package billing\n// regression tests\n",
					},
				},
				{
					"type": "text",
					"text": "Added regression tests in internal/billing/stripe_test.go verifying environment-based key loading.",
				},
			},
		},
	}))
	ompBuf.WriteString(writeJSONLine(map[string]any{
		"type":      "message",
		"id":        "m6",
		"parentId":  "m5",
		"timestamp": ts(13),
		"message": map[string]any{
			"role":       "toolResult",
			"toolCallId": "call_write_2",
			"toolName":   "write",
			"content": []map[string]any{
				{"type": "text", "text": "Wrote internal/billing/stripe_test.go."},
			},
		},
	}))

	ompFile := filepath.Join(projDir, baseTime.Format("2006-01-02T15-04-05Z")+"_"+sessionID+".jsonl")
	if err := os.WriteFile(ompFile, []byte(ompBuf.String()), 0o600); err != nil {
		t.Fatalf("write omp session file: %v", err)
	}

	// 3. agit --json init acme/demo
	out, _, err := runCLI(t, "", "--json", "init", "acme/demo")
	if err != nil {
		t.Fatalf("agit --json init acme/demo failed: %v", err)
	}
	initEnv := decodeCLIEnvelope(t, out, "init")
	var initData struct {
		Owner  string `json:"owner"`
		Repo   string `json:"repo"`
		Branch string `json:"branch"`
		Path   string `json:"path"`
	}
	if err := json.Unmarshal(initEnv.Data, &initData); err != nil {
		t.Fatalf("unmarshal init data: %v", err)
	}
	if initData.Owner != "acme" || initData.Repo != "demo" || initData.Branch != "main" || initData.Path == "" {
		t.Fatalf("unexpected init data: %+v", initData)
	}

	// 4. agit --json import --from omp <session-id>
	out, _, err = runCLI(t, "", "--json", "import", "--from", "omp", sessionID)
	if err != nil {
		t.Fatalf("agit --json import --from omp failed: %v", err)
	}
	importEnv := decodeCLIEnvelope(t, out, "import")
	var importData struct {
		Link struct {
			SessionID  string `json:"session_id"`
			Runtime    string `json:"runtime"`
			NativePath string `json:"native_path"`
			Owner      string `json:"owner"`
			Repo       string `json:"repo"`
			Branch     string `json:"branch"`
			LastCommit string `json:"last_commit"`
		} `json:"link"`
		Commit struct {
			CommitHash string `json:"CommitHash"`
			Meta       struct {
				TurnCount int    `json:"turn_count"`
				Runtime   string `json:"runtime"`
			} `json:"Meta"`
		} `json:"commit"`
	}
	if err := json.Unmarshal(importEnv.Data, &importData); err != nil {
		t.Fatalf("unmarshal import data: %v", err)
	}
	if importData.Link.SessionID != sessionID || importData.Link.Runtime != "omp" {
		t.Fatalf("unexpected adopted link: %+v", importData.Link)
	}
	if importData.Link.Owner != "acme" || importData.Link.Repo != "demo" || importData.Link.Branch != "main" {
		t.Fatalf("unexpected link target: %+v", importData.Link)
	}
	if importData.Commit.CommitHash == "" || importData.Link.LastCommit != importData.Commit.CommitHash {
		t.Fatalf("expected commit hash linked to adopted session, got link=%q commit=%q", importData.Link.LastCommit, importData.Commit.CommitHash)
	}
	if importData.Commit.Meta.TurnCount != 2 {
		t.Fatalf("expected 2 active turns after tree walk, got %d", importData.Commit.Meta.TurnCount)
	}

	// 5. agit --json scan --fail -> catches synthetic secret and returns exitcode.Policy (7).
	out, _, err = runCLI(t, "", "--json", "scan", "--fail")
	if err == nil {
		t.Fatalf("expected scan --fail to return policy error, got nil (out=%s)", out)
	}
	var catErr *exitcode.CategorizedError
	if !errors.As(err, &catErr) || catErr.Code != exitcode.Policy {
		t.Fatalf("expected exitcode.Policy (7), got err=%v", err)
	}
	var scanEnv cliEnvelope
	if err := json.Unmarshal([]byte(out), &scanEnv); err != nil {
		t.Fatalf("invalid scan JSON envelope: %v\nraw:\n%s", err, out)
	}
	if scanEnv.Command != "scan" || scanEnv.OK || scanEnv.ExitCode != exitcode.Policy.Int() {
		t.Fatalf("expected policy error envelope for scan, got: %+v", scanEnv)
	}
	var scanData struct {
		Count    int `json:"count"`
		Findings []struct {
			RuleID   string `json:"rule_id"`
			Severity string `json:"severity"`
			Masked   string `json:"masked"`
		} `json:"findings"`
	}
	if err := json.Unmarshal(scanEnv.Data, &scanData); err != nil {
		t.Fatalf("unmarshal scan data: %v", err)
	}
	if scanData.Count < 1 {
		t.Fatalf("expected at least 1 secret finding, got %+v", scanData)
	}
	foundStripeRule := false
	for _, f := range scanData.Findings {
		if f.RuleID == "stripe_key" {
			foundStripeRule = true
		}
	}
	if !foundStripeRule {
		t.Fatalf("expected stripe_key finding, got %+v", scanData.Findings)
	}

	// 6. agit export --format markdown --redact -> redacts secret while preserving structure.
	mdOut, _, err := runCLI(t, "", "export", "--format", "markdown", "--redact")
	if err != nil {
		t.Fatalf("agit export --format markdown --redact failed: %v", err)
	}
	if strings.Contains(mdOut, syntheticSecret) {
		t.Fatalf("expected synthetic secret to be redacted from markdown export:\n%s", mdOut)
	}
	if strings.Contains(mdOut, abandonedMarker) {
		t.Fatalf("expected abandoned tree branch to be excluded from export:\n%s", mdOut)
	}
	if !strings.Contains(mdOut, "STRIPE_API_KEY") || !strings.Contains(mdOut, "internal/billing/stripe_test.go") {
		t.Fatalf("expected conversation structure preserved in redacted markdown export:\n%s", mdOut)
	}

	// 7. Cross-runtime fork & install:
	//    - agit --json fork acme/demo@main claude-fork + resume --as claude-code
	//    - agit --json run acme/demo@main --branch pi-fork --as pi
	out, _, err = runCLI(t, "", "--json", "fork", "acme/demo@main", "claude-fork")
	if err != nil {
		t.Fatalf("agit --json fork failed: %v", err)
	}
	forkEnv := decodeCLIEnvelope(t, out, "fork")
	var forkData struct {
		From string `json:"from"`
		To   string `json:"to"`
	}
	if err := json.Unmarshal(forkEnv.Data, &forkData); err != nil {
		t.Fatalf("unmarshal fork data: %v", err)
	}
	if forkData.From != "main" || forkData.To != "claude-fork" {
		t.Fatalf("unexpected fork data: %+v", forkData)
	}

	out, _, err = runCLI(t, "", "--json", "resume", "acme/demo@claude-fork", "--as", "claude-code")
	if err != nil {
		t.Fatalf("agit --json resume --as claude-code failed: %v", err)
	}
	resumeEnv := decodeCLIEnvelope(t, out, "resume")
	var resumeData struct {
		Installed struct {
			Runtime   string `json:"runtime"`
			SessionID string `json:"session_id"`
			Path      string `json:"path"`
		} `json:"installed"`
		Command string `json:"command"`
	}
	if err := json.Unmarshal(resumeEnv.Data, &resumeData); err != nil {
		t.Fatalf("unmarshal resume data: %v", err)
	}
	if resumeData.Installed.Runtime != claudecode.RuntimeID || resumeData.Installed.Path == "" {
		t.Fatalf("unexpected claude-code install payload: %+v", resumeData)
	}
	ccRaw, err := os.ReadFile(resumeData.Installed.Path)
	if err != nil {
		t.Fatalf("read installed claude-code session file: %v", err)
	}
	ccParsed, err := claudecode.New().Parse(ccRaw)
	if err != nil {
		t.Fatalf("parse installed claude-code session: %v", err)
	}
	if len(ccParsed.Events) == 0 {
		t.Fatalf("expected non-empty events in installed claude-code session")
	}

	// Also verify auto-forking cross-runtime `run` targeting Pi.
	out, _, err = runCLI(t, "", "--json", "run", "acme/demo@main", "--branch", "pi-fork", "--as", "pi")
	if err != nil {
		t.Fatalf("agit --json run --branch pi-fork --as pi failed: %v", err)
	}
	runEnv := decodeCLIEnvelope(t, out, "run")
	var runData struct {
		Branch    string `json:"branch"`
		Forked    bool   `json:"forked"`
		Installed struct {
			Runtime   string `json:"runtime"`
			SessionID string `json:"session_id"`
			Path      string `json:"path"`
		} `json:"installed"`
		Command string `json:"command"`
	}
	if err := json.Unmarshal(runEnv.Data, &runData); err != nil {
		t.Fatalf("unmarshal run data: %v", err)
	}
	if !runData.Forked || runData.Branch != "pi-fork" || runData.Installed.Runtime != pi.RuntimeID {
		t.Fatalf("unexpected pi run payload: %+v", runData)
	}
	piRaw, err := os.ReadFile(runData.Installed.Path)
	if err != nil {
		t.Fatalf("read installed pi session file: %v", err)
	}
	piParsed, err := pi.New().Parse(piRaw)
	if err != nil {
		t.Fatalf("parse installed pi session: %v", err)
	}
	if len(piParsed.Events) == 0 {
		t.Fatalf("expected non-empty events in installed pi session")
	}

	// 8. Exercise inspection, view, analytics, and repair CLI commands with --json.
	// 8a. log
	out, _, err = runCLI(t, "", "--json", "log")
	if err != nil {
		t.Fatalf("agit --json log failed: %v", err)
	}
	logEnv := decodeCLIEnvelope(t, out, "log")
	var logCommits []struct {
		Hash    string `json:"hash"`
		Subject string `json:"subject"`
	}
	if err := json.Unmarshal(logEnv.Data, &logCommits); err != nil {
		t.Fatalf("unmarshal log data: %v", err)
	}
	if len(logCommits) == 0 || !strings.Contains(logCommits[0].Subject, "import omp session") {
		t.Fatalf("unexpected log commits: %+v", logCommits)
	}

	// 8b. show
	out, _, err = runCLI(t, "", "--json", "show")
	if err != nil {
		t.Fatalf("agit --json show failed: %v", err)
	}
	showEnv := decodeCLIEnvelope(t, out, "show")
	var shownSess adapter.Session
	if err := json.Unmarshal(showEnv.Data, &shownSess); err != nil {
		t.Fatalf("unmarshal show data: %v", err)
	}
	if shownSess.ID != sessionID || shownSess.Runtime != "omp" {
		t.Fatalf("unexpected shown session: id=%q runtime=%q", shownSess.ID, shownSess.Runtime)
	}
	if !strings.Contains(shownSess.Title, "修復支付閘道") {
		t.Fatalf("expected CJK title preserved in show output, got %q", shownSess.Title)
	}
	for _, ev := range shownSess.Events {
		if strings.Contains(ev.Text, abandonedMarker) {
			t.Fatalf("abandoned branch event leaked into shown session: %+v", ev)
		}
	}

	// 8c. search
	out, _, err = runCLI(t, "", "--json", "search", "runtime:omp", "STRIPE_API_KEY")
	if err != nil {
		t.Fatalf("agit --json search failed: %v", err)
	}
	searchEnv := decodeCLIEnvelope(t, out, "search")
	var searchHits []struct {
		Owner   string `json:"owner"`
		Repo    string `json:"repo"`
		Branch  string `json:"branch"`
		Runtime string `json:"runtime"`
	}
	if err := json.Unmarshal(searchEnv.Data, &searchHits); err != nil {
		t.Fatalf("unmarshal search data: %v", err)
	}
	if len(searchHits) == 0 {
		t.Fatalf("expected at least 1 search hit for runtime:omp STRIPE_API_KEY")
	}
	foundMainHit := false
	for _, h := range searchHits {
		if h.Owner == "acme" && h.Repo == "demo" && h.Branch == "main" && h.Runtime == "omp" {
			foundMainHit = true
		}
	}
	if !foundMainHit {
		t.Fatalf("expected acme/demo@main omp hit in search results: %+v", searchHits)
	}

	// 8d. context
	out, _, err = runCLI(t, "", "--json", "context")
	if err != nil {
		t.Fatalf("agit --json context failed: %v", err)
	}
	ctxEnv := decodeCLIEnvelope(t, out, "context")
	var ctxData struct {
		SessionID     string   `json:"session_id"`
		Runtime       string   `json:"runtime"`
		TotalTurns    int      `json:"total_turns"`
		IncludedTurns int      `json:"included_turns"`
		Files         []string `json:"files"`
		Markdown      string   `json:"markdown"`
	}
	if err := json.Unmarshal(ctxEnv.Data, &ctxData); err != nil {
		t.Fatalf("unmarshal context data: %v", err)
	}
	if ctxData.SessionID != sessionID || ctxData.TotalTurns != 2 || ctxData.IncludedTurns != 2 {
		t.Fatalf("unexpected context metadata: %+v", ctxData)
	}
	if !strings.Contains(ctxData.Markdown, "# AgentGit Context Handoff") {
		t.Fatalf("expected handoff markdown header, got:\n%s", ctxData.Markdown)
	}

	// 8e. view
	out, _, err = runCLI(t, "", "--json", "view")
	if err != nil {
		t.Fatalf("agit --json view failed: %v", err)
	}
	viewEnv := decodeCLIEnvelope(t, out, "view")
	var viewData struct {
		Owner   string          `json:"owner"`
		Repo    string          `json:"repo"`
		Ref     string          `json:"ref"`
		Session adapter.Session `json:"session"`
	}
	if err := json.Unmarshal(viewEnv.Data, &viewData); err != nil {
		t.Fatalf("unmarshal view data: %v", err)
	}
	if viewData.Owner != "acme" || viewData.Repo != "demo" || viewData.Session.ID != sessionID {
		t.Fatalf("unexpected view data: %+v", viewData)
	}

	// 8f. echo
	out, _, err = runCLI(t, "", "--json", "echo")
	if err != nil {
		t.Fatalf("agit --json echo failed: %v", err)
	}
	echoEnv := decodeCLIEnvelope(t, out, "echo")
	var echoData struct {
		Turn       int    `json:"turn"`
		TotalTurns int    `json:"total_turns"`
		Prompt     string `json:"prompt"`
		Reply      string `json:"reply"`
	}
	if err := json.Unmarshal(echoEnv.Data, &echoData); err != nil {
		t.Fatalf("unmarshal echo data: %v", err)
	}
	if echoData.Turn != 2 || echoData.TotalTurns != 2 {
		t.Fatalf("expected latest turn 2/2 from echo, got %+v", echoData)
	}
	if !strings.Contains(echoData.Prompt, "stripe_test.go") || !strings.Contains(echoData.Reply, "regression tests") {
		t.Fatalf("unexpected echo turn content: %+v", echoData)
	}

	// 8g. file
	out, _, err = runCLI(t, "", "--json", "file")
	if err != nil {
		t.Fatalf("agit --json file failed: %v", err)
	}
	fileEnv := decodeCLIEnvelope(t, out, "file")
	var fileData struct {
		Files []struct {
			Path      string `json:"path"`
			Count     int    `json:"count"`
			EditCount int    `json:"edit_count"`
			Turns     []int  `json:"turns"`
		} `json:"files"`
	}
	if err := json.Unmarshal(fileEnv.Data, &fileData); err != nil {
		t.Fatalf("unmarshal file data: %v", err)
	}
	foundStripeGo, foundStripeTest := false, false
	for _, f := range fileData.Files {
		if f.Path == "internal/billing/stripe.go" && f.EditCount >= 1 {
			foundStripeGo = true
		}
		if f.Path == "internal/billing/stripe_test.go" && f.EditCount >= 1 {
			foundStripeTest = true
		}
	}
	if !foundStripeGo || !foundStripeTest {
		t.Fatalf("expected both touched billing files with edits, got %+v", fileData.Files)
	}

	// 8h. month
	out, _, err = runCLI(t, "", "--json", "month")
	if err != nil {
		t.Fatalf("agit --json month failed: %v", err)
	}
	monthEnv := decodeCLIEnvelope(t, out, "month")
	var monthData struct {
		Month            string         `json:"month"`
		ReposScanned     int            `json:"repos_scanned"`
		CommitCount      int            `json:"commit_count"`
		SessionCount     int            `json:"session_count"`
		AdoptedLinkCount int            `json:"adopted_link_count"`
		RuntimeBreakdown map[string]int `json:"runtime_breakdown"`
	}
	if err := json.Unmarshal(monthEnv.Data, &monthData); err != nil {
		t.Fatalf("unmarshal month data: %v", err)
	}
	if monthData.ReposScanned < 1 || monthData.CommitCount < 1 || monthData.SessionCount < 1 || monthData.AdoptedLinkCount < 1 {
		t.Fatalf("unexpected month summary: %+v", monthData)
	}
	if monthData.RuntimeBreakdown["omp"] < 1 {
		t.Fatalf("expected omp in runtime_breakdown, got %+v", monthData.RuntimeBreakdown)
	}

	// 8i. repair
	out, _, err = runCLI(t, "", "--json", "repair")
	if err != nil {
		t.Fatalf("agit --json repair failed: %v", err)
	}
	repairEnv := decodeCLIEnvelope(t, out, "repair")
	var repairData struct {
		SigningKeyHealthy bool `json:"signing_key_healthy"`
		LinksChecked      int  `json:"links_checked"`
		IssuesFound       int  `json:"issues_found"`
	}
	if err := json.Unmarshal(repairEnv.Data, &repairData); err != nil {
		t.Fatalf("unmarshal repair data: %v", err)
	}
	if !repairData.SigningKeyHealthy || repairData.LinksChecked < 1 || repairData.IssuesFound != 0 {
		t.Fatalf("expected healthy repair result, got %+v", repairData)
	}

	// 9. agit mcp stdio JSON-RPC round-trip:
	//    initialize -> notifications/initialized -> tools/list ->
	//    tools/call (agit_status, agit_log, agit_context, agit_scan).
	mcpRequests := []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","clientInfo":{"name":"e2e-test","version":"1.0"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"agit_status","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"agit_log","arguments":{"ref":"acme/demo@main","limit":5}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"agit_context","arguments":{"ref":"acme/demo@main","max_turns":10,"redact":true}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"agit_scan","arguments":{"ref":"acme/demo@main"}}}`,
	}
	mcpOut, _, err := runCLI(t, strings.Join(mcpRequests, "\n")+"\n", "mcp")
	if err != nil {
		t.Fatalf("agit mcp failed: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(mcpOut), "\n")
	// 6 responses expected (notifications/initialized produces no response).
	if len(lines) != 6 {
		t.Fatalf("expected 6 JSON-RPC responses from mcp, got %d:\n%s", len(lines), mcpOut)
	}

	type rpcResp struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      int             `json:"id"`
		Result  json.RawMessage `json:"result"`
		Error   *mcp.RPCError   `json:"error"`
	}
	parseRPC := func(idx int, wantID int) json.RawMessage {
		t.Helper()
		var r rpcResp
		if err := json.Unmarshal([]byte(lines[idx]), &r); err != nil {
			t.Fatalf("unmarshal mcp response[%d]: %v\nline: %s", idx, err, lines[idx])
		}
		if r.JSONRPC != "2.0" || r.ID != wantID || r.Error != nil {
			t.Fatalf("unexpected rpc response[%d]: %+v", idx, r)
		}
		return r.Result
	}
	parseToolTextJSON := func(idx int, wantID int, dst any) {
		t.Helper()
		rawResult := parseRPC(idx, wantID)
		var tr struct {
			Content []mcp.ContentBlock `json:"content"`
			IsError bool               `json:"isError"`
		}
		if err := json.Unmarshal(rawResult, &tr); err != nil {
			t.Fatalf("unmarshal tool result[%d]: %v", idx, err)
		}
		if tr.IsError || len(tr.Content) == 0 {
			t.Fatalf("tool call[%d] returned error or empty content: %+v", idx, tr)
		}
		if err := json.Unmarshal([]byte(tr.Content[0].Text), dst); err != nil {
			t.Fatalf("unmarshal tool JSON payload[%d]: %v\ntext:\n%s", idx, err, tr.Content[0].Text)
		}
	}

	// Response 0 (id=1): initialize
	var initResp struct {
		ProtocolVersion string `json:"protocolVersion"`
		ServerInfo      struct {
			Name string `json:"name"`
		} `json:"serverInfo"`
	}
	if err := json.Unmarshal(parseRPC(0, 1), &initResp); err != nil {
		t.Fatalf("unmarshal initialize result: %v", err)
	}
	if initResp.ProtocolVersion == "" || initResp.ServerInfo.Name != "aggo" {
		t.Fatalf("unexpected mcp initialize response: %+v", initResp)
	}

	// Response 1 (id=2): tools/list
	var listResp struct {
		Tools []mcp.ToolDef `json:"tools"`
	}
	if err := json.Unmarshal(parseRPC(1, 2), &listResp); err != nil {
		t.Fatalf("unmarshal tools/list result: %v", err)
	}
	toolNames := make(map[string]bool, len(listResp.Tools))
	for _, td := range listResp.Tools {
		toolNames[td.Name] = true
	}
	for _, reqTool := range []string{"agit_status", "agit_log", "agit_context", "agit_scan"} {
		if !toolNames[reqTool] {
			t.Fatalf("expected tool %q in tools/list, got %v", reqTool, toolNames)
		}
	}

	// Response 2 (id=3): agit_status
	var mcpStatus struct {
		Count int `json:"count"`
		Links []struct {
			SessionID string `json:"session_id"`
			Runtime   string `json:"runtime"`
		} `json:"links"`
	}
	parseToolTextJSON(2, 3, &mcpStatus)
	if mcpStatus.Count < 1 || mcpStatus.Links[0].SessionID != sessionID || mcpStatus.Links[0].Runtime != "omp" {
		t.Fatalf("unexpected mcp agit_status payload: %+v", mcpStatus)
	}

	// Response 3 (id=4): agit_log
	var mcpLog struct {
		Ref     string `json:"ref"`
		Count   int    `json:"count"`
		Commits []struct {
			Hash    string `json:"hash"`
			Subject string `json:"subject"`
		} `json:"commits"`
	}
	parseToolTextJSON(3, 4, &mcpLog)
	if mcpLog.Ref != "acme/demo@main" || mcpLog.Count < 1 || !strings.Contains(mcpLog.Commits[0].Subject, "import omp session") {
		t.Fatalf("unexpected mcp agit_log payload: %+v", mcpLog)
	}

	// Response 4 (id=5): agit_context (with redact=true)
	var mcpCtx struct {
		Ref            string `json:"ref"`
		SessionID      string `json:"session_id"`
		TotalTurns     int    `json:"total_turns"`
		Redacted       bool   `json:"redacted"`
		RedactionCount int    `json:"redaction_count"`
		Context        string `json:"context"`
	}
	parseToolTextJSON(4, 5, &mcpCtx)
	if mcpCtx.Ref != "acme/demo@main" || mcpCtx.SessionID != sessionID || mcpCtx.TotalTurns != 2 || !mcpCtx.Redacted || mcpCtx.RedactionCount < 1 {
		t.Fatalf("unexpected mcp agit_context payload: %+v", mcpCtx)
	}
	if strings.Contains(mcpCtx.Context, syntheticSecret) {
		t.Fatalf("expected synthetic secret redacted in mcp agit_context:\n%s", mcpCtx.Context)
	}

	// Response 5 (id=6): agit_scan
	var mcpScan struct {
		Ref      string `json:"ref"`
		Count    int    `json:"count"`
		Clean    bool   `json:"clean"`
		Findings []struct {
			RuleID string `json:"rule_id"`
		} `json:"findings"`
	}
	parseToolTextJSON(5, 6, &mcpScan)
	if mcpScan.Ref != "acme/demo@main" || mcpScan.Clean || mcpScan.Count < 1 {
		t.Fatalf("unexpected mcp agit_scan payload: %+v", mcpScan)
	}
	foundMCPStripe := false
	for _, f := range mcpScan.Findings {
		if f.RuleID == "stripe_key" {
			foundMCPStripe = true
		}
	}
	if !foundMCPStripe {
		t.Fatalf("expected stripe_key finding in mcp agit_scan, got %+v", mcpScan.Findings)
	}
}
