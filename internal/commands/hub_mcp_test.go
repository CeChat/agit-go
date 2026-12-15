package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CeChat/agit-go/internal/adapter/all"
	"github.com/CeChat/agit-go/internal/adapter/omp"
	"github.com/CeChat/agit-go/internal/domain/repo"
	"github.com/CeChat/agit-go/internal/hub"
	"github.com/CeChat/agit-go/internal/mcp"
	"github.com/CeChat/agit-go/internal/rc"
)

func runExtendedCLI(t *testing.T, stdin string, args ...string) (string, string, error) {
	t.Helper()
	var out, errOut bytes.Buffer
	app := &App{
		Out:    &out,
		ErrOut: &errOut,
		In:     strings.NewReader(stdin),
	}
	root := NewRootCmd(app)
	addHubCollabCommands(root, app)
	root.SetArgs(args)
	err := root.Execute()
	return out.String(), errOut.String(), err
}

type ompTestFixture struct {
	tmpHome   string
	agitHome  string
	workDir   string
	sessionID string
	ompFile   string
	awsKey    string
}

func setupOMPRepoFixture(t *testing.T) ompTestFixture {
	t.Helper()
	all.RegisterAll()

	tmpHome := t.TempDir()
	agitHome := filepath.Join(tmpHome, ".agit")
	workDir := filepath.Join(tmpHome, "workspace", "myproj")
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

	projDir := filepath.Join(tmpHome, ".omp", "agent", "sessions", omp.CwdSlug(workDir))
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}

	sessionID := "0195a000-0000-7000-8000-000000000042"
	awsKey := "AKIA" + "IOSFODNN7EXAMPLE"
	ompFile := filepath.Join(projDir, "2026-12-15T04-00-00Z_"+sessionID+".jsonl")
	titleSlot := omp.FormatTitleSlot("OMP Auth Refactor")
	baseContent := titleSlot +
		`{"type":"session","version":3,"id":"` + sessionID + `","timestamp":"2026-12-15T04:00:00Z","cwd":"` + workDir + `"}` + "\n" +
		`{"type":"message","id":"m1","parentId":null,"timestamp":"2026-12-15T04:00:01Z","message":{"role":"user","content":[{"type":"text","text":"Audit AWS key ` + awsKey + ` in config.go"}]}}` + "\n" +
		`{"type":"message","id":"m2","parentId":"m1","timestamp":"2026-12-15T04:00:04Z","message":{"role":"assistant","content":[{"type":"text","text":"Replaced hardcoded credential with environment variable lookup."}]}}` + "\n"
	if err := os.WriteFile(ompFile, []byte(baseContent), 0o600); err != nil {
		t.Fatal(err)
	}

	// Initialize repo and import OMP session onto main
	if _, _, err := runExtendedCLI(t, "", "init", "cechat/omp-demo"); err != nil {
		t.Fatalf("init cechat/omp-demo: %v", err)
	}
	if _, _, err := runExtendedCLI(t, "", "import", sessionID, "--from", "omp", "--onto", "cechat/omp-demo@main"); err != nil {
		t.Fatalf("import omp session: %v", err)
	}

	// Fork feature-auth and commit an extra turn
	if _, _, err := runExtendedCLI(t, "", "fork", "cechat/omp-demo@main", "feature-auth"); err != nil {
		t.Fatalf("fork feature-auth: %v", err)
	}
	extraTurns := baseContent +
		`{"type":"message","id":"m3","parentId":"m2","timestamp":"2026-12-15T04:05:00Z","message":{"role":"user","content":[{"type":"text","text":"Now add OAuth PKCE verification tests."}]}}` + "\n" +
		`{"type":"message","id":"m4","parentId":"m3","timestamp":"2026-12-15T04:05:10Z","message":{"role":"assistant","content":[{"type":"text","text":"Added unit tests covering PKCE verifier and state checks."}]}}` + "\n"
	if err := os.WriteFile(ompFile, []byte(extraTurns), 0o600); err != nil {
		t.Fatal(err)
	}
	ad := omp.New()
	sess, err := ad.Parse([]byte(extraTurns))
	if err != nil {
		t.Fatalf("parse updated omp session: %v", err)
	}
	rp, err := repo.Open("cechat", "omp-demo")
	if err != nil {
		t.Fatalf("open repo: %v", err)
	}
	if err := rp.Checkout(context.Background(), "feature-auth"); err != nil {
		t.Fatalf("checkout feature-auth: %v", err)
	}
	if _, err := rp.CommitSession(context.Background(), repo.CommitOptions{
		Session: sess,
		Raw:     []byte(extraTurns),
		Message: "add oauth pkce tests",
		Author:  "CeChat",
	}); err != nil {
		t.Fatalf("commit feature-auth: %v", err)
	}
	if err := rp.Checkout(context.Background(), "main"); err != nil {
		t.Fatalf("checkout main: %v", err)
	}

	return ompTestFixture{
		tmpHome:   tmpHome,
		agitHome:  agitHome,
		workDir:   workDir,
		sessionID: sessionID,
		ompFile:   ompFile,
		awsKey:    awsKey,
	}
}

func callMCPTool(t *testing.T, srv *mcp.Server, id int, name string, args map[string]any) (string, bool) {
	t.Helper()
	reqObj := map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      name,
			"arguments": args,
		},
	}
	rawReq, err := json.Marshal(reqObj)
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	rawResp, ok := srv.HandleRequest(context.Background(), rawReq)
	if !ok {
		t.Fatalf("expected response for tool %s", name)
	}
	var env struct {
		Result struct {
			Content []mcp.ContentBlock `json:"content"`
			IsError bool               `json:"isError"`
		} `json:"result"`
		Error *mcp.RPCError `json:"error"`
	}
	if err := json.Unmarshal(rawResp, &env); err != nil {
		t.Fatalf("unmarshal response for %s: %v\nraw=%s", name, err, string(rawResp))
	}
	if env.Error != nil {
		t.Fatalf("RPC error for %s: %+v", name, env.Error)
	}
	if len(env.Result.Content) == 0 {
		t.Fatalf("empty content for %s", name)
	}
	return env.Result.Content[0].Text, env.Result.IsError
}

func TestRegisterAllMCPTools(t *testing.T) {
	fx := setupOMPRepoFixture(t)

	app := &App{
		Out:    &bytes.Buffer{},
		ErrOut: &bytes.Buffer{},
		In:     strings.NewReader(""),
	}
	srv := mcp.NewServer("agit-go", Version)
	RegisterAllMCPTools(srv, app)

	// Verify tools/list returns all 8 expected tools
	listRaw, ok := srv.HandleRequest(context.Background(), []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	if !ok {
		t.Fatal("expected tools/list response")
	}
	var listResp struct {
		Result struct {
			Tools []mcp.ToolDef `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal(listRaw, &listResp); err != nil {
		t.Fatalf("unmarshal tools/list: %v", err)
	}
	wantTools := []string{
		"agit_status",
		"agit_discover",
		"agit_log",
		"agit_show",
		"agit_search",
		"agit_context",
		"agit_diff",
		"agit_scan",
	}
	if len(listResp.Result.Tools) != len(wantTools) {
		t.Fatalf("expected %d tools, got %d", len(wantTools), len(listResp.Result.Tools))
	}
	seen := make(map[string]bool)
	for _, td := range listResp.Result.Tools {
		seen[td.Name] = true
	}
	for _, name := range wantTools {
		if !seen[name] {
			t.Fatalf("missing tool %q in tools/list", name)
		}
	}

	// 1. agit_status
	text, isErr := callMCPTool(t, srv, 2, "agit_status", map[string]any{})
	if isErr || !strings.Contains(text, fx.sessionID) {
		t.Fatalf("agit_status failed: isErr=%v text=%s", isErr, text)
	}

	// 2. agit_discover (runtime: omp)
	text, isErr = callMCPTool(t, srv, 3, "agit_discover", map[string]any{"runtime": "omp"})
	if isErr || !strings.Contains(text, fx.sessionID) {
		t.Fatalf("agit_discover failed: isErr=%v text=%s", isErr, text)
	}

	// 3. agit_log
	text, isErr = callMCPTool(t, srv, 4, "agit_log", map[string]any{"ref": "cechat/omp-demo@feature-auth", "limit": 5})
	if isErr || !strings.Contains(text, "add oauth pkce tests") {
		t.Fatalf("agit_log failed: isErr=%v text=%s", isErr, text)
	}

	// 4. agit_show
	text, isErr = callMCPTool(t, srv, 5, "agit_show", map[string]any{"ref": "cechat/omp-demo@main"})
	if isErr || !strings.Contains(text, `"runtime": "omp"`) || !strings.Contains(text, `"markdown"`) {
		t.Fatalf("agit_show failed: isErr=%v text=%s", isErr, text)
	}

	// 5. agit_search
	text, isErr = callMCPTool(t, srv, 6, "agit_search", map[string]any{"query": "runtime:omp PKCE"})
	if isErr || !strings.Contains(text, "cechat/omp-demo@feature-auth") {
		t.Fatalf("agit_search failed: isErr=%v text=%s", isErr, text)
	}

	// 6. agit_context (with max_turns=1 and redact=true)
	text, isErr = callMCPTool(t, srv, 7, "agit_context", map[string]any{
		"ref":       "cechat/omp-demo@feature-auth",
		"max_turns": 1,
		"redact":    true,
	})
	if isErr {
		t.Fatalf("agit_context failed: %s", text)
	}
	var ctxPayload struct {
		TotalTurns    int    `json:"total_turns"`
		IncludedTurns int    `json:"included_turns"`
		Truncated     bool   `json:"truncated"`
		Redacted      bool   `json:"redacted"`
		Context       string `json:"context"`
	}
	if err := json.Unmarshal([]byte(text), &ctxPayload); err != nil {
		t.Fatalf("unmarshal agit_context payload: %v", err)
	}
	if ctxPayload.TotalTurns != 2 || ctxPayload.IncludedTurns != 1 || !ctxPayload.Truncated || !ctxPayload.Redacted {
		t.Fatalf("unexpected agit_context metadata: %+v", ctxPayload)
	}
	if strings.Contains(ctxPayload.Context, fx.awsKey) {
		t.Fatalf("expected raw AWS key to be absent from redacted context: %s", ctxPayload.Context)
	}
	if !strings.Contains(ctxPayload.Context, "PKCE") {
		t.Fatalf("expected latest turn in handoff context, got:\n%s", ctxPayload.Context)
	}

	// 7. agit_diff
	text, isErr = callMCPTool(t, srv, 8, "agit_diff", map[string]any{
		"base":   "cechat/omp-demo@main",
		"target": "feature-auth",
	})
	if isErr || !strings.Contains(text, "PKCE") {
		t.Fatalf("agit_diff failed: isErr=%v text=%s", isErr, text)
	}

	// 8. agit_scan
	text, isErr = callMCPTool(t, srv, 9, "agit_scan", map[string]any{"ref": "cechat/omp-demo@main"})
	if isErr || !strings.Contains(text, "aws") || !strings.Contains(text, `"clean": false`) {
		t.Fatalf("agit_scan failed: isErr=%v text=%s", isErr, text)
	}
}

func TestHubCollabOrgPRRepoWorktreeAndRC(t *testing.T) {
	fx := setupOMPRepoFixture(t)

	// Initialize a second local org repo for org list/repos tests
	if _, _, err := runExtendedCLI(t, "", "init", "acme/infra"); err != nil {
		t.Fatalf("init acme/infra: %v", err)
	}

	// Mock Hub HTTP server for remote repo/org operations
	hubSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/agents":
			owner := r.URL.Query().Get("owner")
			repos := []hub.RepoInfo{
				{Owner: "cechat", Name: "omp-demo", Visibility: "private", DefaultBranch: "main", Description: "OMP demo"},
				{Owner: "acme", Name: "cloud", Visibility: "public", DefaultBranch: "main", Description: "Cloud agent"},
			}
			var filtered []hub.RepoInfo
			for _, rp := range repos {
				if owner == "" || rp.Owner == owner {
					filtered = append(filtered, rp)
				}
			}
			_ = json.NewEncoder(w).Encode(filtered)
		case r.Method == http.MethodPost && r.URL.Path == "/api/agents":
			var req hub.CreateRepoRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			_ = json.NewEncoder(w).Encode(hub.RepoInfo{
				Owner:       req.Owner,
				Name:        req.Name,
				Visibility:  req.Visibility,
				Description: req.Description,
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/agents/cechat/omp-demo":
			_ = json.NewEncoder(w).Encode(hub.RepoInfo{
				Owner:       "cechat",
				Name:        "omp-demo",
				Visibility:  "private",
				Description: "Remote OMP demo",
				CloneURL:    "https://hub.example/cechat/omp-demo.git",
			})
		case r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, "/api/agents/"):
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["name"] != "" {
				parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/agents/"), "/")
				_ = json.NewEncoder(w).Encode(hub.RepoInfo{Owner: parts[0], Name: body["name"]})
				return
			}
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/api/agents/"):
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer hubSrv.Close()
	t.Setenv("AGIT_HUB_URL", hubSrv.URL)

	// 1. org list (local and remote)
	out, _, err := runExtendedCLI(t, "", "org", "list")
	if err != nil || !strings.Contains(out, "cechat") || !strings.Contains(out, "acme") {
		t.Fatalf("org list failed: err=%v out=%s", err, out)
	}
	out, _, err = runExtendedCLI(t, "", "org", "list", "--remote", "--json")
	if err != nil || !strings.Contains(out, `"source": "remote"`) || !strings.Contains(out, "cloud") {
		t.Fatalf("org list --remote failed: err=%v out=%s", err, out)
	}

	// 2. org repos <org> (local and remote)
	out, _, err = runExtendedCLI(t, "", "org", "repos", "cechat")
	if err != nil || !strings.Contains(out, "cechat/omp-demo") {
		t.Fatalf("org repos cechat failed: err=%v out=%s", err, out)
	}
	out, _, err = runExtendedCLI(t, "", "org", "repos", "acme", "--remote")
	if err != nil || !strings.Contains(out, "acme/cloud") {
		t.Fatalf("org repos acme --remote failed: err=%v out=%s", err, out)
	}

	// 3. pr list & pr create --dry-run
	out, _, err = runExtendedCLI(t, "", "pr", "list", "cechat/omp-demo")
	if err != nil || !strings.Contains(out, "feature-auth") || !strings.Contains(out, "+1/-0") {
		t.Fatalf("pr list failed: err=%v out=%s", err, out)
	}
	out, _, err = runExtendedCLI(t, "", "pr", "create", "feature-auth", "cechat/omp-demo@main",
		"--title", "Add OAuth PKCE", "--body", "Ready for review", "--dry-run")
	if err != nil || !strings.Contains(out, "[dry-run]") || !strings.Contains(out, "Add OAuth PKCE") || !strings.Contains(out, "Added turns: 1") {
		t.Fatalf("pr create --dry-run failed: err=%v out=%s", err, out)
	}

	// 4. repo info (local + Hub metadata)
	out, _, err = runExtendedCLI(t, "", "repo", "info", "cechat/omp-demo")
	if err != nil || !strings.Contains(out, "cechat/omp-demo") || !strings.Contains(out, "Remote OMP demo") {
		t.Fatalf("repo info failed: err=%v out=%s", err, out)
	}

	// 5. repo create / visibility / rename / delete
	out, _, err = runExtendedCLI(t, "", "repo", "create", "acme/new-agent", "--private", "--description", "New agent repo")
	if err != nil || !strings.Contains(out, "Created acme/new-agent (private)") {
		t.Fatalf("repo create failed: err=%v out=%s", err, out)
	}
	out, _, err = runExtendedCLI(t, "", "repo", "visibility", "acme/new-agent", "public")
	if err != nil || !strings.Contains(out, "public") {
		t.Fatalf("repo visibility failed: err=%v out=%s", err, out)
	}
	out, _, err = runExtendedCLI(t, "", "repo", "rename", "acme/new-agent", "renamed-agent")
	if err != nil || !strings.Contains(out, "acme/renamed-agent") {
		t.Fatalf("repo rename failed: err=%v out=%s", err, out)
	}
	out, _, err = runExtendedCLI(t, "", "repo", "delete", "acme/renamed-agent", "--yes")
	if err != nil || !strings.Contains(out, "Deleted acme/renamed-agent") {
		t.Fatalf("repo delete failed: err=%v out=%s", err, out)
	}

	// 6. worktree add / list / remove
	wtPath := filepath.Join(fx.tmpHome, "wt-exp")
	out, _, err = runExtendedCLI(t, "", "worktree", "add", wtPath, "wt-branch", "-b", "cechat/omp-demo")
	if err != nil || !strings.Contains(out, "Added worktree") {
		t.Fatalf("worktree add failed: err=%v out=%s", err, out)
	}
	if _, err := os.Stat(wtPath); err != nil {
		t.Fatalf("expected worktree dir at %s: %v", wtPath, err)
	}
	out, _, err = runExtendedCLI(t, "", "worktree", "remove", wtPath, "cechat/omp-demo", "--force")
	if err != nil || !strings.Contains(out, "Removed worktree") {
		t.Fatalf("worktree remove failed: err=%v out=%s", err, out)
	}

	// 7. rc capabilities (includes omp)
	out, _, err = runExtendedCLI(t, "", "rc", "capabilities")
	if err != nil || !strings.Contains(out, "omp") || !strings.Contains(out, "OMP (oh-my-pi)") {
		t.Fatalf("rc capabilities failed: err=%v out=%s", err, out)
	}
	out, _, err = runExtendedCLI(t, "", "rc", "capabilities", "--json")
	if err != nil || !strings.Contains(out, `"runtime": "omp"`) {
		t.Fatalf("rc capabilities --json failed: err=%v out=%s", err, out)
	}

	// 8. rc stop cleans up stale PID file
	statePath, err := rc.DaemonStatePath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(statePath), 0o755); err != nil {
		t.Fatal(err)
	}
	staleJSON := `{"pid":99999999,"addr":"127.0.0.1:41234","started_at":"2026-12-15T00:00:00Z"}`
	if err := os.WriteFile(statePath, []byte(staleJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	out, _, err = runExtendedCLI(t, "", "rc", "stop")
	if err != nil || !strings.Contains(out, "Removed stale") {
		t.Fatalf("rc stop stale cleanup failed: err=%v out=%s", err, out)
	}
	if _, err := os.Stat(statePath); !os.IsNotExist(err) {
		t.Fatalf("expected stale daemon.json to be removed, stat err=%v", err)
	}
}
