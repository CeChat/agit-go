package commands

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CeChat/agit-go/internal/adapter"
	"github.com/CeChat/agit-go/internal/domain/repo"
	"github.com/CeChat/agit-go/internal/domain/store"
	"github.com/CeChat/agit-go/internal/domain/workspace"
	"github.com/CeChat/agit-go/internal/mcp"
)

func runWave1CLI(t *testing.T, stdin string, args ...string) (string, string, error) {
	t.Helper()
	var out, errOut bytes.Buffer
	app := &App{
		Out:    &out,
		ErrOut: &errOut,
		In:     strings.NewReader(stdin),
	}
	root := NewRootCmd(app)
	root.SetArgs(args)
	err := root.Execute()
	return out.String(), errOut.String(), err
}

func setupWave1Env(t *testing.T) (home string, workDir string) {
	t.Helper()
	home = t.TempDir()
	workDir = t.TempDir()
	t.Setenv("AGIT_HOME", home)
	t.Setenv("HOME", home)
	t.Setenv("AGIT_USER", "tester")
	t.Setenv("NO_COLOR", "1")

	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(workDir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	// Initialize a local repo & bind workDir
	rp, err := repo.Open("acme", "demo")
	if err != nil {
		t.Fatal(err)
	}
	if err := rp.Init(t.Context(), "main"); err != nil {
		t.Fatal(err)
	}
	sess := &adapter.Session{
		ID:      "sess-wave1",
		Runtime: "omp",
		Title:   "Wave 1 Session",
		Events: []adapter.Event{
			{Kind: adapter.EventUserPrompt, Text: "Implement feature X"},
			{Kind: adapter.EventToolUse, Tool: "bash", Paths: []string{"main.go"}},
			{Kind: adapter.EventFileEdit, Paths: []string{"main.go"}},
			{Kind: adapter.EventAssistantReply, Text: "Feature X implemented in main.go"},
		},
	}
	raw := []byte(`{"type":"user","text":"Implement feature X"}` + "\n")
	res, err := rp.CommitSession(t.Context(), repo.CommitOptions{
		Session: sess,
		Raw:     raw,
		Message: "initial session",
		Author:  "tester",
	})
	if err != nil {
		t.Fatal(err)
	}

	nativePath := filepath.Join(workDir, "native.jsonl")
	if err := os.WriteFile(nativePath, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	_ = store.Upsert(store.Link{
		SessionID:  "sess-wave1",
		Runtime:    "omp",
		NativePath: nativePath,
		Cwd:        workDir,
		Owner:      "acme",
		Repo:       "demo",
		Branch:     "main",
		LastCommit: res.CommitHash,
	})
	_ = workspace.Bind(workspace.Binding{
		Dir:          workDir,
		Owner:        "acme",
		Repo:         "demo",
		PinnedBranch: "main",
		AutoSave:     true,
	})
	return home, workDir
}

func TestGlobalFlags_DirectoryAndJSONVersion(t *testing.T) {
	_, workDir := setupWave1Env(t)
	otherDir := t.TempDir()
	t.Chdir(otherDir)

	out, _, err := runWave1CLI(t, "", "-C", workDir, "--json", "--json-version", "1", "overview")
	if err != nil {
		t.Fatalf("overview with -C and --json-version 1 failed: %v", err)
	}
	var env struct {
		SchemaVersion int    `json:"schema_version"`
		Command       string `json:"command"`
		OK            bool   `json:"ok"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("unmarshal json: %v\n%s", err, out)
	}
	if env.SchemaVersion != 1 || env.Command != "overview" || !env.OK {
		t.Fatalf("unexpected envelope: %+v", env)
	}

	// Invalid --json-version
	if _, _, err := runWave1CLI(t, "", "--json", "--json-version", "99", "overview"); err == nil {
		t.Fatal("expected error for invalid --json-version")
	}

	// Invalid -C directory
	if _, _, err := runWave1CLI(t, "", "-C", filepath.Join(workDir, "does-not-exist"), "overview"); err == nil {
		t.Fatal("expected error for invalid -C directory")
	}
}

func TestFrontCommands_SaveOverviewPushAutoAndOnOff(t *testing.T) {
	_, _ = setupWave1Env(t)

	// save --dry-run
	out, _, err := runWave1CLI(t, "", "--json", "save", "--all", "--dry-run")
	if err != nil {
		t.Fatalf("save --all --dry-run failed: %v", err)
	}
	if !strings.Contains(out, `"dry_run": true`) {
		t.Fatalf("expected dry_run=true in save output: %s", out)
	}

	// save --public --private should fail
	if _, _, err := runWave1CLI(t, "", "save", "--public", "--private"); err == nil {
		t.Fatal("expected error when both --public and --private are passed")
	}

	// save actual
	out, _, err = runWave1CLI(t, "", "--json", "save", "sess-wave1", "-m", "checkpoint")
	if err != nil {
		t.Fatalf("save sess-wave1 failed: %v", err)
	}
	if !strings.Contains(out, `"count": 1`) {
		t.Fatalf("expected count=1 in save output: %s", out)
	}

	// __push-automatic --dry-run
	out, _, err = runWave1CLI(t, "", "--json", "__push-automatic", "--dry-run")
	if err != nil {
		t.Fatalf("__push-automatic --dry-run failed: %v", err)
	}
	if !strings.Contains(out, `"automatic": true`) {
		t.Fatalf("expected automatic=true: %s", out)
	}

	// on / off with flags
	if _, _, err := runWave1CLI(t, "", "--json", "on", "--repo", "acme/demo", "--branch", "main", "--no-hooks"); err != nil {
		t.Fatalf("on failed: %v", err)
	}
	if _, _, err := runWave1CLI(t, "", "--json", "off", "--keep-hooks"); err != nil {
		t.Fatalf("off failed: %v", err)
	}
}

func TestFileSubcommands_FullLifecycle(t *testing.T) {
	_, workDir := setupWave1Env(t)

	if out, _, err := runWave1CLI(t, "", "--json", "file", "cwd"); err != nil || !strings.Contains(out, workDir) {
		t.Fatalf("file cwd failed: err=%v out=%s", err, out)
	}

	srcFile := filepath.Join(workDir, "hello.txt")
	if err := os.WriteFile(srcFile, []byte("hello wave 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runWave1CLI(t, "", "--json", "file", "add", srcFile, "--to", "docs/hello.txt"); err != nil {
		t.Fatalf("file add failed: %v", err)
	}
	if out, _, err := runWave1CLI(t, "", "--json", "file", "status"); err != nil || !strings.Contains(out, "docs/hello.txt") {
		t.Fatalf("file status failed: err=%v out=%s", err, out)
	}
	if _, _, err := runWave1CLI(t, "", "--json", "file", "diff"); err != nil {
		t.Fatalf("file diff failed: %v", err)
	}
	if _, _, err := runWave1CLI(t, "", "--json", "file", "commit", "-m", "add hello"); err != nil {
		t.Fatalf("file commit failed: %v", err)
	}
	if out, _, err := runWave1CLI(t, "", "--json", "file", "list"); err != nil || !strings.Contains(out, "docs/hello.txt") {
		t.Fatalf("file list failed: err=%v out=%s", err, out)
	}
	if out, _, err := runWave1CLI(t, "", "--json", "file", "get", "docs/hello.txt"); err != nil || !strings.Contains(out, "hello wave 1") {
		t.Fatalf("file get failed: err=%v out=%s", err, out)
	}
	if _, _, err := runWave1CLI(t, "", "--json", "file", "mv", "docs/hello.txt", "docs/moved.txt"); err != nil {
		t.Fatalf("file mv failed: %v", err)
	}
	if _, _, err := runWave1CLI(t, "", "--json", "file", "link", "docs/link.txt", "main", "docs/moved.txt"); err != nil {
		t.Fatalf("file link failed: %v", err)
	}
	if _, _, err := runWave1CLI(t, "", "--json", "file", "rm", "docs/moved.txt"); err != nil {
		t.Fatalf("file rm failed: %v", err)
	}
	if _, _, err := runWave1CLI(t, "", "--json", "file", "restore", "docs/hello.txt"); err != nil {
		t.Fatalf("file restore failed: %v", err)
	}

	// LFS pointer add
	lfsFile := filepath.Join(workDir, "blob.bin")
	if err := os.WriteFile(lfsFile, []byte("binary-payload"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, _, err := runWave1CLI(t, "", "--json", "file", "add", lfsFile, "--lfs"); err != nil || !strings.Contains(out, `"lfs": true`) {
		t.Fatalf("file add --lfs failed: err=%v out=%s", err, out)
	}
}

func TestMemoryDistillBranchMergeProjectMonthRepair(t *testing.T) {
	_, _ = setupWave1Env(t)

	// distill & memory subcommands
	if _, _, err := runWave1CLI(t, "", "--json", "distill", "--take-mine", "--key", "notes"); err != nil {
		t.Fatalf("distill failed: %v", err)
	}
	if out, _, err := runWave1CLI(t, "", "--json", "memory", "status"); err != nil || !strings.Contains(out, "notes") {
		t.Fatalf("memory status failed: err=%v out=%s", err, out)
	}
	if out, _, err := runWave1CLI(t, "", "--json", "memory", "diff", "notes"); err != nil || !strings.Contains(out, "notes") {
		t.Fatalf("memory diff failed: err=%v out=%s", err, out)
	}
	if _, _, err := runWave1CLI(t, "", "--json", "memory", "sync", "notes", "--strategy", "ours", "-m", "sync notes"); err != nil {
		t.Fatalf("memory sync failed: %v", err)
	}

	// branch subcommands
	if _, _, err := runWave1CLI(t, "", "branch", "acme/demo", "feat-1"); err != nil {
		t.Fatalf("branch create failed: %v", err)
	}
	if _, _, err := runWave1CLI(t, "", "--json", "branch", "rename", "feat-1", "feat-2", "acme/demo"); err != nil {
		t.Fatalf("branch rename failed: %v", err)
	}
	if _, _, err := runWave1CLI(t, "", "--json", "branch", "seal", "acme/demo@feat-2"); err != nil {
		t.Fatalf("branch seal failed: %v", err)
	}
	if _, _, err := runWave1CLI(t, "", "--json", "branch", "confirm", "acme/demo@feat-2"); err != nil {
		t.Fatalf("branch confirm failed: %v", err)
	}
	if _, _, err := runWave1CLI(t, "", "--json", "branch", "unhold", "acme/demo@feat-2"); err != nil {
		t.Fatalf("branch unhold failed: %v", err)
	}

	// merge summary
	if _, _, err := runWave1CLI(t, "", "--json", "merge", "summary", "feat-2", "acme/demo@main"); err != nil {
		t.Fatalf("merge summary failed: %v", err)
	}

	// project subcommands
	for _, args := range [][]string{
		{"--json", "project", "diagnose-source"},
		{"--json", "project", "sync"},
		{"--json", "project", "recover"},
		{"--json", "project", "drop"},
		{"--json", "project", "undrop"},
		{"--json", "project", "capture"},
	} {
		if _, _, err := runWave1CLI(t, "", args...); err != nil {
			t.Fatalf("project %v failed: %v", args, err)
		}
	}

	// month subcommands
	if _, _, err := runWave1CLI(t, "", "--json", "month", "draft", "2026-12"); err != nil {
		t.Fatalf("month draft failed: %v", err)
	}
	if _, _, err := runWave1CLI(t, "", "--json", "month", "clean", "2026-12"); err != nil {
		t.Fatalf("month clean failed: %v", err)
	}

	// repair subcommands
	if _, _, err := runWave1CLI(t, "", "--json", "repair", "placeholders", "--dry-run"); err != nil {
		t.Fatalf("repair placeholders failed: %v", err)
	}
	if _, _, err := runWave1CLI(t, "", "--json", "repair", "merges"); err != nil {
		t.Fatalf("repair merges failed: %v", err)
	}
}

func TestSecuritySubcommands_SecretsAndPrivacy(t *testing.T) {
	_, _ = setupWave1Env(t)

	// secrets add --stdin
	if _, _, err := runWave1CLI(t, "super-secret-stdin-value\n", "--json", "secrets", "add", "stdin_key", "--stdin"); err != nil {
		t.Fatalf("secrets add --stdin failed: %v", err)
	}
	if _, _, err := runWave1CLI(t, "", "--json", "secrets", "status"); err != nil {
		t.Fatalf("secrets status failed: %v", err)
	}
	if _, _, err := runWave1CLI(t, "", "--json", "secrets", "allow", "allow-token-123"); err != nil {
		t.Fatalf("secrets allow failed: %v", err)
	}
	if _, _, err := runWave1CLI(t, "", "--json", "secrets", "unallow", "allow-token-123"); err != nil {
		t.Fatalf("secrets unallow failed: %v", err)
	}
	if _, _, err := runWave1CLI(t, "", "--json", "secrets", "block", "add", "blocked-literal-999"); err != nil {
		t.Fatalf("secrets block add failed: %v", err)
	}
	if _, _, err := runWave1CLI(t, "", "--json", "secrets", "block", "remove", "blocked-literal-999"); err != nil {
		t.Fatalf("secrets block remove failed: %v", err)
	}
	if _, _, err := runWave1CLI(t, "", "--json", "secrets", "review"); err != nil {
		t.Fatalf("secrets review failed: %v", err)
	}

	// privacy subcommands
	if _, _, err := runWave1CLI(t, "", "--json", "privacy", "mode", "strict", "acme/demo@main"); err != nil {
		t.Fatalf("privacy mode failed: %v", err)
	}
	if _, _, err := runWave1CLI(t, "", "--json", "privacy", "status", "acme/demo@main"); err != nil {
		t.Fatalf("privacy status failed: %v", err)
	}
	if _, _, err := runWave1CLI(t, "", "--json", "privacy", "preview", "acme/demo@main", "--mode", "public"); err != nil {
		t.Fatalf("privacy preview failed: %v", err)
	}
	if _, _, err := runWave1CLI(t, "", "--json", "privacy", "policy", "--role", "owner", "--visibility", "private", "--mode", "private"); err != nil {
		t.Fatalf("privacy policy failed: %v", err)
	}
}

func TestHubBackedSubcommands_PRRepoOrgShare(t *testing.T) {
	_, _ = setupWave1Env(t)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/prs/42":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": 42, "source": "feat", "target_branch": "main", "state": "open", "title": "PR 42",
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/prs/42/merge":
			_ = json.NewEncoder(w).Encode(map[string]any{"merged": true})
		case r.Method == http.MethodGet && r.URL.Path == "/api/agents/acme/demo/collaborators":
			_ = json.NewEncoder(w).Encode([]map[string]string{{"username": "alice", "role": "write"}})
		case r.Method == http.MethodPut && r.URL.Path == "/api/agents/acme/demo/collaborators/alice":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/api/agents/acme/demo/collaborators/alice":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/agents/acme/demo/invitations":
			_ = json.NewEncoder(w).Encode(map[string]string{"token": "inv-123"})
		case r.Method == http.MethodPost && r.URL.Path == "/api/orgs/acme/invitations":
			_ = json.NewEncoder(w).Encode(map[string]any{"invitation": map[string]string{"org": "acme", "username": "bob", "role": "member", "expires_at": "2026-12-31T00:00:00Z"}, "created": true})
		case r.Method == http.MethodGet && r.URL.Path == "/api/orgs/acme/teams":
			_ = json.NewEncoder(w).Encode([]map[string]any{{"name": "core"}})
		case r.Method == http.MethodGet && r.URL.Path == "/api/shares":
			_ = json.NewEncoder(w).Encode([]map[string]string{{"slug": "s1", "url": "https://hub/s/s1"}})
		case r.Method == http.MethodDelete && r.URL.Path == "/api/shares/s1":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	t.Setenv("AGIT_HUB_URL", srv.URL)

	for _, args := range [][]string{
		{"--json", "pr", "show", "42"},
		{"--json", "pr", "merge", "42", "--adopt", "branch"},
		{"--json", "repo", "collab", "list", "acme/demo"},
		{"--json", "repo", "collab", "add", "acme/demo", "alice", "--role", "write"},
		{"--json", "repo", "collab", "rm", "acme/demo", "alice"},
		{"--json", "repo", "invite", "acme/demo", "--role", "read"},
		{"--json", "org", "invite", "acme", "bob"},
		{"--json", "org", "teams", "acme"},
		{"--json", "share", "list"},
		{"--json", "share", "rm", "s1"},
	} {
		if _, _, err := runWave1CLI(t, "", args...); err != nil {
			t.Fatalf("command %v failed: %v", args, err)
		}
	}
}

func TestDeepenedCommands_PushSearchSetupDoctorExportHooksRCMCP(t *testing.T) {
	_, workDir := setupWave1Env(t)

	// push --dry-run / --show-preview
	if _, _, err := runWave1CLI(t, "", "--json", "push", "--all", "--verify", "--audit", "--dry-run", "--show-preview"); err != nil {
		t.Fatalf("push --dry-run failed: %v", err)
	}
	if _, _, err := runWave1CLI(t, "", "push", "--public", "--private"); err == nil {
		t.Fatal("expected error for push --public --private")
	}

	// search with upstream flags
	if out, _, err := runWave1CLI(t, "", "--json", "search", "--local", "--runtime", "omp", "--sort", "turns", "--limit", "5", "feature"); err != nil || !strings.Contains(out, "acme") {
		t.Fatalf("search failed: err=%v out=%s", err, out)
	}

	// setup --hooks --mcp --agents-md --completions subskills
	agentsPath := filepath.Join(workDir, "AGENTS.md")
	if _, _, err := runWave1CLI(t, "", "--json", "setup", "--hooks", "--mcp", "--agents-md", "--agents-path", agentsPath, "--dry-run"); err != nil {
		t.Fatalf("setup --hooks --mcp --agents-md failed: %v", err)
	}
	if out, _, err := runWave1CLI(t, "", "setup", "--completions", "bash"); err != nil || !strings.Contains(out, "aggo") {
		t.Fatalf("setup --completions bash failed: err=%v out=%s", err, out)
	}
	if _, _, err := runWave1CLI(t, "", "--json", "setup", "subskills", "--dry-run"); err != nil {
		t.Fatalf("setup subskills failed: %v", err)
	}

	// doctor --storage --repair-links --repair-storage --deep
	if out, _, err := runWave1CLI(t, "", "--json", "doctor", "--storage", "--repair-links", "--repair-storage", "--deep"); err != nil || !strings.Contains(out, `"storage_checked": true`) {
		t.Fatalf("doctor failed: err=%v out=%s", err, out)
	}

	// export ir, jsonl, omp, --view-only, --privacy
	for _, fmtName := range []string{"ir", "jsonl", "omp"} {
		if out, _, err := runWave1CLI(t, "", "export", "acme/demo@main", "-f", fmtName, "--view-only", "--privacy", "private"); err != nil || len(out) == 0 {
			t.Fatalf("export -f %s failed: err=%v len=%d", fmtName, err, len(out))
		}
	}

	// hooks subcommands
	for _, args := range [][]string{
		{"hooks", "ingest", "--session", "unadopted"},
		{"hooks", "settle", "--session", "sess-wave1"},
		{"hooks", "recover"},
		{"hooks", "relay"},
		{"hooks", "native-claude-code", "--session", "unadopted"},
		{"hooks", "native-omp", "--session", "sess-wave1"},
	} {
		if _, _, err := runWave1CLI(t, "", args...); err != nil {
			t.Fatalf("hooks %v failed: %v", args, err)
		}
	}

	// rc subcommands
	for _, args := range [][]string{
		{"--json", "rc", "sources", "--add", "src1", "--runtime", "omp", "--home", workDir},
		{"--json", "rc", "sources"},
		{"--json", "rc", "sources", "--rm", "src1"},
		{"--json", "rc", "local"},
		{"--json", "rc", "cloud"},
		{"--json", "rc", "grant", "ws1", "git"},
		{"--json", "rc", "grants", "ws1"},
		{"--json", "rc", "ungrant", "ws1", "git"},
		{"--json", "rc", "tunnel", "list"},
		{"--json", "rc", "land", "acme/demo", "main", "--repo", "agent-1", "--session", "sess-wave1", "--target-branch", workDir},
	} {
		if _, _, err := runWave1CLI(t, "", args...); err != nil {
			t.Fatalf("rc %v failed: %v", args, err)
		}
	}

	// mcp buildMCPServer has upstream tools + legacy aliases
	srv := buildMCPServer(NewApp())
	tools := srv.Tools()
	hasStatus := false
	hasAgitStatus := false
	for _, td := range tools {
		if td.Name == "status" {
			hasStatus = true
		}
		if td.Name == "agit_status" {
			hasAgitStatus = true
		}
	}
	if !hasStatus || !hasAgitStatus {
		t.Fatalf("expected both upstream 'status' and legacy 'agit_status' in MCP tools")
	}
	// Verify legacy alias call works
	req := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"agit_rc_status","arguments":{}}}`
	respBytes, _ := srv.HandleRequest(t.Context(), []byte(req))
	var resp mcp.Response
	if err := json.Unmarshal(respBytes, &resp); err != nil || resp.Error != nil {
		t.Fatalf("agit_rc_status call failed: err=%v resp=%s", err, string(respBytes))
	}
}
