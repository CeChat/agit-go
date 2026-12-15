package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CeChat/agit-go/internal/adapter"
	"github.com/CeChat/agit-go/internal/adapter/all"
	"github.com/CeChat/agit-go/internal/domain/meta"
	"github.com/CeChat/agit-go/internal/domain/repo"
	"github.com/CeChat/agit-go/internal/domain/store"
	"github.com/CeChat/agit-go/internal/domain/workspace"
)

func runExtraCLI(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	var out, errOut bytes.Buffer
	app := &App{
		Out:    &out,
		ErrOut: &errOut,
		In:     strings.NewReader(""),
	}
	root := NewRootCmd(app)
	addRunSwitchCommands(root, app)
	addViewContextCommands(root, app)
	addAnalyticsOpsCommands(root, app)
	root.SetArgs(args)
	err := root.Execute()
	return out.String(), errOut.String(), err
}

func setupExtraTestEnv(t *testing.T) (tmpHome string, workDir string) {
	t.Helper()
	all.RegisterAll()

	tmpHome = t.TempDir()
	agitHome := filepath.Join(tmpHome, ".agit")
	workDir = filepath.Join(tmpHome, "workspace", "demo-proj")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}

	t.Setenv("HOME", tmpHome)
	t.Setenv("AGIT_HOME", agitHome)
	t.Setenv("OMP_PROFILE", "")
	t.Setenv("PI_CODING_AGENT_DIR", "")
	t.Setenv("OMP_SESSION_DIR", "")
	t.Setenv("NO_COLOR", "1")
	t.Setenv("GIT_AUTHOR_NAME", "CeChat")
	t.Setenv("GIT_AUTHOR_EMAIL", "cechat@donz.si")
	t.Setenv("GIT_COMMITTER_NAME", "CeChat")
	t.Setenv("GIT_COMMITTER_EMAIL", "cechat@donz.si")

	origCwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(workDir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.Chdir(origCwd)
	})

	return tmpHome, workDir
}

func seedTestSessionRepo(t *testing.T, owner, name, workDir string) *repo.Repo {
	t.Helper()
	rp, err := repo.Open(owner, name)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := rp.Init(ctx, "main"); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC()
	ts1 := now.Add(-2 * time.Minute).Format(time.RFC3339)
	ts2 := now.Add(-1 * time.Minute).Format(time.RFC3339)

	sess := &adapter.Session{
		ID:      "0195a000-0000-7000-8000-000000000099",
		Runtime: "omp",
		Cwd:     workDir,
		Title:   "Refactor auth middleware",
		Model:   "claude-sonnet-4-5",
		Events: []adapter.Event{
			{
				Kind:      adapter.EventUserPrompt,
				Text:      "Please inspect internal/auth.go with key " + "AKIA" + "IOSFODNN7EXAMPLE",
				Timestamp: ts1,
			},
			{
				Kind:      adapter.EventToolUse,
				Tool:      "read",
				Paths:     []string{"internal/auth.go"},
				Timestamp: ts1,
			},
			{
				Kind:      adapter.EventFileEdit,
				Tool:      "edit",
				Paths:     []string{"internal/auth.go", "cmd/main.go"},
				Timestamp: ts1,
			},
			{
				Kind:      adapter.EventAssistantReply,
				Text:      "I inspected internal/auth.go and updated the middleware.",
				Timestamp: ts1,
			},
			{
				Kind:      adapter.EventUserPrompt,
				Text:      "Add unit tests for auth.go",
				Timestamp: ts2,
			},
			{
				Kind:      adapter.EventFileEdit,
				Tool:      "write",
				Paths:     []string{"internal/auth.go", "internal/auth_test.go"},
				Timestamp: ts2,
			},
			{
				Kind:      adapter.EventAssistantReply,
				Text:      "Added unit tests in internal/auth_test.go and verified all pass.",
				Timestamp: ts2,
			},
		},
	}

	raw := []byte(`{"type":"session","id":"0195a000-0000-7000-8000-000000000099"}` + "\n")
	if _, err := rp.CommitSession(ctx, repo.CommitOptions{
		Session: sess,
		Raw:     raw,
		Message: "initial session commit",
		Author:  "cechat",
		Tag:     "v1.0",
	}); err != nil {
		t.Fatalf("CommitSession failed: %v", err)
	}
	return rp
}

func TestRunAndSwitchCommands(t *testing.T) {
	_, workDir := setupExtraTestEnv(t)
	rp := seedTestSessionRepo(t, "cechat", "demo", workDir)

	// Bind workspace so switch updates pinned branch.
	if err := workspace.Bind(workspace.Binding{
		Dir:          workDir,
		Owner:        "cechat",
		Repo:         "demo",
		PinnedBranch: "main",
		AutoSave:     true,
	}); err != nil {
		t.Fatal(err)
	}

	// 1. run with explicit --branch and --as claude-code
	out, _, err := runExtraCLI(t, "run", "cechat/demo@main", "--branch", "feat-run", "--as", "claude-code", "--prompt", "continue")
	if err != nil {
		t.Fatalf("run --branch failed: %v", err)
	}
	if !strings.Contains(out, "Forked cechat/demo@main -> feat-run") {
		t.Fatalf("expected fork message, got:\n%s", out)
	}
	if !strings.Contains(out, "Installed into claude-code") {
		t.Fatalf("expected claude-code install output, got:\n%s", out)
	}

	// 2. run against a tag (v1.0) should auto-fork a writable branch and default to saved runtime (omp)
	out, _, err = runExtraCLI(t, "run", "cechat/demo@v1.0", "--json")
	if err != nil {
		t.Fatalf("run against tag failed: %v", err)
	}
	var runEnv struct {
		Data struct {
			Branch    string `json:"branch"`
			Forked    bool   `json:"forked"`
			Command   string `json:"command"`
			Installed struct {
				Runtime string `json:"runtime"`
			} `json:"installed"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &runEnv); err != nil {
		t.Fatalf("parse run json: %v\nout=%s", err, out)
	}
	if !runEnv.Data.Forked || !strings.HasPrefix(runEnv.Data.Branch, "run-v1-0") {
		t.Fatalf("expected auto-forked branch from tag, got forked=%v branch=%q", runEnv.Data.Forked, runEnv.Data.Branch)
	}
	if runEnv.Data.Installed.Runtime != "omp" {
		t.Fatalf("expected default runtime omp, got %q", runEnv.Data.Installed.Runtime)
	}
	if !strings.Contains(runEnv.Data.Command, "omp --session") {
		t.Fatalf("expected omp launch command, got %q", runEnv.Data.Command)
	}

	// 3. switch back to feat-run and verify repo branch + workspace pinned branch updated
	out, _, err = runExtraCLI(t, "switch", "feat-run")
	if err != nil {
		t.Fatalf("switch failed: %v", err)
	}
	if !strings.Contains(out, "Switched cechat/demo to branch feat-run") || !strings.Contains(out, "Updated workspace pinned branch") {
		t.Fatalf("unexpected switch output:\n%s", out)
	}
	cur, err := rp.CurrentBranch(context.Background())
	if err != nil || cur != "feat-run" {
		t.Fatalf("expected repo current branch feat-run, got %q (err=%v)", cur, err)
	}
	b, err := workspace.Resolve(workDir)
	if err != nil || b == nil || b.PinnedBranch != "feat-run" {
		t.Fatalf("expected workspace pinned branch feat-run, got %+v (err=%v)", b, err)
	}
}

func TestViewContextEchoFileCommands(t *testing.T) {
	_, workDir := setupExtraTestEnv(t)
	seedTestSessionRepo(t, "cechat", "demo", workDir)

	// 1. view --plain and --turn 1
	out, _, err := runExtraCLI(t, "view", "cechat/demo@main", "--plain", "--turn", "1")
	if err != nil {
		t.Fatalf("view --plain --turn 1 failed: %v", err)
	}
	if !strings.Contains(out, "updated the middleware") {
		t.Fatalf("expected turn 1 content in view output, got:\n%s", out)
	}
	if strings.Contains(out, "Added unit tests") {
		t.Fatalf("did not expect turn 2 content when --turn 1 specified, got:\n%s", out)
	}

	// view --json
	out, _, err = runExtraCLI(t, "view", "cechat/demo@main", "--json")
	if err != nil || !strings.Contains(out, `"Refactor auth middleware"`) {
		t.Fatalf("view --json failed: err=%v out=%s", err, out)
	}

	// 2. context --max-turns 1 --redact
	out, _, err = runExtraCLI(t, "context", "cechat/demo@main", "--max-turns", "1", "--redact")
	if err != nil {
		t.Fatalf("context failed: %v", err)
	}
	if !strings.Contains(out, "# AgentGit Context Handoff") {
		t.Fatalf("expected handoff header, got:\n%s", out)
	}
	if !strings.Contains(out, "Turns:** 2 (showing 1)") {
		t.Fatalf("expected truncated turn summary, got:\n%s", out)
	}
	if !strings.Contains(out, "internal/auth.go") || !strings.Contains(out, "Turn #2") {
		t.Fatalf("expected touched files and Turn #2 in context output, got:\n%s", out)
	}
	if strings.Contains(out, "AKIA"+"IOSFODNN7EXAMPLE") {
		t.Fatalf("expected secret to be redacted in context output")
	}

	// 3. echo (default latest turn = turn #2)
	out, _, err = runExtraCLI(t, "echo", "cechat/demo@main")
	if err != nil {
		t.Fatalf("echo latest failed: %v", err)
	}
	if !strings.Contains(out, "[turn #2]") || !strings.Contains(out, "Add unit tests for auth.go") || !strings.Contains(out, "Added unit tests in internal/auth_test.go") {
		t.Fatalf("unexpected echo latest output:\n%s", out)
	}

	// echo --turn 1 --json
	out, _, err = runExtraCLI(t, "echo", "cechat/demo@main", "--turn", "1", "--json")
	if err != nil {
		t.Fatalf("echo --turn 1 --json failed: %v", err)
	}
	var echoEnv struct {
		Data struct {
			Turn   int    `json:"turn"`
			Prompt string `json:"prompt"`
			Reply  string `json:"reply"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &echoEnv); err != nil {
		t.Fatalf("parse echo json: %v", err)
	}
	if echoEnv.Data.Turn != 1 || !strings.Contains(echoEnv.Data.Reply, "updated the middleware") {
		t.Fatalf("unexpected echo json payload: %+v", echoEnv.Data)
	}

	// 4. file (all files + --path filter)
	out, _, err = runExtraCLI(t, "file", "cechat/demo@main", "--json")
	if err != nil {
		t.Fatalf("file --json failed: %v", err)
	}
	var fileEnv struct {
		Data struct {
			Files []fileTouchEntry `json:"files"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &fileEnv); err != nil {
		t.Fatalf("parse file json: %v", err)
	}
	if len(fileEnv.Data.Files) != 3 {
		t.Fatalf("expected 3 unique files, got %d: %+v", len(fileEnv.Data.Files), fileEnv.Data.Files)
	}
	// internal/auth.go was touched 3 times across turns 1 & 2, so it must be first.
	if fileEnv.Data.Files[0].Path != "internal/auth.go" || fileEnv.Data.Files[0].Count != 3 || fileEnv.Data.Files[0].EditCount != 2 {
		t.Fatalf("unexpected top touched file: %+v", fileEnv.Data.Files[0])
	}

	out, _, err = runExtraCLI(t, "file", "cechat/demo@main", "--path", "test")
	if err != nil {
		t.Fatalf("file --path failed: %v", err)
	}
	if !strings.Contains(out, "internal/auth_test.go") || strings.Contains(out, "cmd/main.go") {
		t.Fatalf("unexpected filtered file output:\n%s", out)
	}
}

func TestAnalyticsOpsCommands(t *testing.T) {
	tmpHome, workDir := setupExtraTestEnv(t)
	seedTestSessionRepo(t, "cechat", "demo", workDir)

	// 1. month
	curMonth := time.Now().UTC().Format("2006-01")
	out, _, err := runExtraCLI(t, "month", curMonth, "--json")
	if err != nil {
		t.Fatalf("month --json failed: %v", err)
	}
	var monthEnv struct {
		Data struct {
			Month            string         `json:"month"`
			CommitCount      int            `json:"commit_count"`
			SessionCount     int            `json:"session_count"`
			RuntimeBreakdown map[string]int `json:"runtime_breakdown"`
			TotalPrompts     int            `json:"total_prompts"`
			TotalTools       int            `json:"total_tools"`
			TotalEdits       int            `json:"total_edits"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &monthEnv); err != nil {
		t.Fatalf("parse month json: %v\nout=%s", err, out)
	}
	if monthEnv.Data.CommitCount < 1 || monthEnv.Data.SessionCount != 1 || monthEnv.Data.RuntimeBreakdown["omp"] != 1 {
		t.Fatalf("unexpected month summary: %+v", monthEnv.Data)
	}
	if monthEnv.Data.TotalPrompts != 2 || monthEnv.Data.TotalTools != 1 || monthEnv.Data.TotalEdits != 2 {
		t.Fatalf("unexpected month counts: %+v", monthEnv.Data)
	}

	// month invalid format
	if _, _, err := runExtraCLI(t, "month", "not-a-month"); err == nil {
		t.Fatalf("expected error for invalid month format")
	}

	// 2. memory list & paths
	ompMemDir := filepath.Join(tmpHome, ".omp", "agent")
	if err := os.MkdirAll(ompMemDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "AGENTS.md"), []byte("# Agents\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "MEMORY.md"), []byte("# Memory\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	out, _, err = runExtraCLI(t, "memory", "list")
	if err != nil {
		t.Fatalf("memory list failed: %v", err)
	}
	if !strings.Contains(out, "omp") || !strings.Contains(out, "AGENTS.md") || !strings.Contains(out, "MEMORY.md") {
		t.Fatalf("unexpected memory list output:\n%s", out)
	}

	out, _, err = runExtraCLI(t, "memory", "paths")
	if err != nil {
		t.Fatalf("memory paths failed: %v", err)
	}
	if !strings.Contains(out, ompMemDir) || !strings.Contains(out, "AGENTS.md") {
		t.Fatalf("unexpected memory paths output:\n%s", out)
	}

	// 3. project bind, status, list, unbind
	out, _, err = runExtraCLI(t, "project", "bind", "cechat/demo", "--branch", "main")
	if err != nil || !strings.Contains(out, "cechat/demo@main") {
		t.Fatalf("project bind failed: err=%v out=%s", err, out)
	}
	out, _, err = runExtraCLI(t, "project", "status")
	if err != nil || !strings.Contains(out, "cechat/demo") {
		t.Fatalf("project status failed: err=%v out=%s", err, out)
	}
	out, _, err = runExtraCLI(t, "project", "list")
	if err != nil || !strings.Contains(out, "cechat/demo") {
		t.Fatalf("project list failed: err=%v out=%s", err, out)
	}
	out, _, err = runExtraCLI(t, "project", "unbind")
	if err != nil || !strings.Contains(out, "Unbound") {
		t.Fatalf("project unbind failed: err=%v out=%s", err, out)
	}
	out, _, err = runExtraCLI(t, "project", "status")
	if err != nil || !strings.Contains(out, "not bound") {
		t.Fatalf("expected unbound status after unbind, got: err=%v out=%s", err, out)
	}

	// 4. repair (--dry-run and actual repair)
	if err := store.Upsert(store.Link{
		SessionID:  "stale-session-1",
		Runtime:    "omp",
		NativePath: filepath.Join(tmpHome, "does-not-exist.jsonl"),
		Owner:      "cechat",
		Repo:       "missing-repo",
		Branch:     "main",
	}); err != nil {
		t.Fatal(err)
	}
	// Remove signing key to verify repair detects & regenerates it.
	keyPath, err := meta.SigningKeyPath()
	if err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(keyPath)

	out, _, err = runExtraCLI(t, "repair", "--dry-run", "--json")
	if err != nil {
		t.Fatalf("repair --dry-run failed: %v", err)
	}
	var dryEnv struct {
		Data struct {
			DryRun            bool `json:"dry_run"`
			SigningKeyHealthy bool `json:"signing_key_healthy"`
			IssuesFound       int  `json:"issues_found"`
			RepairedCount     int  `json:"repaired_count"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &dryEnv); err != nil {
		t.Fatalf("parse repair dry-run json: %v", err)
	}
	if !dryEnv.Data.DryRun || dryEnv.Data.SigningKeyHealthy || dryEnv.Data.IssuesFound != 2 || dryEnv.Data.RepairedCount != 0 {
		t.Fatalf("unexpected repair dry-run result: %+v", dryEnv.Data)
	}

	// Run actual repair
	out, _, err = runExtraCLI(t, "repair", "--json")
	if err != nil {
		t.Fatalf("repair failed: %v", err)
	}
	var repEnv struct {
		Data struct {
			SigningKeyHealthy bool `json:"signing_key_healthy"`
			IssuesFound       int  `json:"issues_found"`
			RepairedCount     int  `json:"repaired_count"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &repEnv); err != nil {
		t.Fatalf("parse repair json: %v", err)
	}
	if !repEnv.Data.SigningKeyHealthy || repEnv.Data.IssuesFound != 2 || repEnv.Data.RepairedCount != 2 {
		t.Fatalf("unexpected repair result: %+v", repEnv.Data)
	}
	if link, _ := store.Get("stale-session-1"); link != nil {
		t.Fatalf("expected stale link to be removed by repair")
	}

	// 5. upgrade and upgrade --check
	out, _, err = runExtraCLI(t, "upgrade", "--check")
	if err != nil {
		t.Fatalf("upgrade --check failed: %v", err)
	}
	if !strings.Contains(out, Version) || !strings.Contains(out, "github.com/CeChat/agit-go") {
		t.Fatalf("unexpected upgrade output:\n%s", out)
	}
}
