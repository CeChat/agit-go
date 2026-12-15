package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/CeChat/agit-go/internal/adapter"
	"github.com/CeChat/agit-go/internal/domain/meta"
	"github.com/CeChat/agit-go/internal/domain/repo"
	"github.com/CeChat/agit-go/internal/domain/store"
	"github.com/CeChat/agit-go/internal/domain/workspace"
	"github.com/CeChat/agit-go/internal/exitcode"
	"github.com/CeChat/agit-go/internal/hub"
	"github.com/CeChat/agit-go/internal/rc"
)

func assertHubEdgeExitCode(t *testing.T, err error, want exitcode.Code) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error with exit code %d (%s), got nil", want, want)
	}
	var ce *exitcode.CategorizedError
	if !errors.As(err, &ce) {
		t.Fatalf("expected CategorizedError with code %d (%s), got %T: %v", want, want, err, err)
	}
	if ce.Code != want {
		t.Fatalf("expected exit code %d (%s), got %d (%s): %v", want, want, ce.Code, ce.Code, err)
	}
}

type hubEdgeSyncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (s *hubEdgeSyncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}

func (s *hubEdgeSyncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

func TestHubRCEdge_HubCollabErrorsAndEdges(t *testing.T) {
	_, workDir := setupExtraTestEnv(t)
	seedTestSessionRepo(t, "cechat", "demo", workDir)

	var (
		mu             sync.Mutex
		deleteCalled   int
		visStatus      = http.StatusInternalServerError
		listOrgStatus  = http.StatusInternalServerError
		hubOnlyGetRepo = false
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		vStatus := visStatus
		lStatus := listOrgStatus
		allowHubOnly := hubOnlyGetRepo
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, "/api/agents/"):
			w.WriteHeader(vStatus)
			_, _ = w.Write([]byte(`{"error":"hub failure"}`))
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/api/agents/"):
			mu.Lock()
			deleteCalled++
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && r.URL.Path == "/api/agents/cechat/hub-only":
			if allowHubOnly {
				_ = json.NewEncoder(w).Encode(hub.RepoInfo{
					Owner:         "cechat",
					Name:          "hub-only",
					Visibility:    "private",
					DefaultBranch: "main",
					Description:   "Remote only repo",
					CloneURL:      "https://hub.example/cechat/hub-only.git",
				})
				return
			}
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"not found"}`))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/agents/"):
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"not found"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/agents":
			w.WriteHeader(lStatus)
			_, _ = w.Write([]byte(`{"error":"org list failure"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	t.Setenv("AGIT_HUB_URL", srv.URL)

	// repo visibility: invalid value -> Usage (2)
	_, _, err := runExtendedCLI(t, "", "repo", "visibility", "cechat/demo", "internal")
	assertHubEdgeExitCode(t, err, exitcode.Usage)

	// repo visibility: Hub 500 -> Network (6)
	_, _, err = runExtendedCLI(t, "", "repo", "visibility", "cechat/demo", "private")
	assertHubEdgeExitCode(t, err, exitcode.Network)

	// repo rename: invalid/slash name -> Usage (2)
	_, _, err = runExtendedCLI(t, "", "repo", "rename", "cechat/demo", "bad/name")
	assertHubEdgeExitCode(t, err, exitcode.Usage)
	_, _, err = runExtendedCLI(t, "", "repo", "rename", "cechat/demo", "   ")
	assertHubEdgeExitCode(t, err, exitcode.Usage)

	// repo delete: stdin "n\n" cancels without hitting Hub
	t.Setenv("AGIT_YES", "")
	out, _, err := runExtendedCLI(t, "n\n", "repo", "delete", "cechat/demo", "--json")
	if err != nil {
		t.Fatalf("repo delete cancel failed: %v", err)
	}
	var delCancel struct {
		Data struct {
			Deleted bool `json:"deleted"`
		} `json:"data"`
	}
	jsonIdx := strings.IndexByte(out, '{')
	if jsonIdx < 0 {
		t.Fatalf("expected JSON envelope in repo delete cancel output, got:\n%s", out)
	}
	if err := json.Unmarshal([]byte(out[jsonIdx:]), &delCancel); err != nil {
		t.Fatalf("parse repo delete cancel json: %v\nout=%s", err, out)
	}
	if delCancel.Data.Deleted {
		t.Fatalf("expected deleted=false on stdin 'n'")
	}
	mu.Lock()
	dc := deleteCalled
	mu.Unlock()
	if dc != 0 {
		t.Fatalf("expected Hub DELETE not called on cancel, got %d", dc)
	}

	// repo delete: AGIT_YES=1 proceeds and deletes on Hub
	t.Setenv("AGIT_YES", "1")
	out, _, err = runExtendedCLI(t, "", "repo", "delete", "cechat/demo", "--json")
	if err != nil {
		t.Fatalf("repo delete AGIT_YES=1 failed: %v", err)
	}
	var delConfirm struct {
		Data struct {
			Deleted bool `json:"deleted"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &delConfirm); err != nil {
		t.Fatalf("parse repo delete confirm json: %v\nout=%s", err, out)
	}
	if !delConfirm.Data.Deleted {
		t.Fatalf("expected deleted=true with AGIT_YES=1")
	}
	mu.Lock()
	dc = deleteCalled
	mu.Unlock()
	if dc != 1 {
		t.Fatalf("expected Hub DELETE called once, got %d", dc)
	}

	// repo info: local-only (Hub 404, local exists)
	out, _, err = runExtendedCLI(t, "", "repo", "info", "cechat/demo", "--json")
	if err != nil {
		t.Fatalf("repo info local-only failed: %v", err)
	}
	if !strings.Contains(out, `"local_exists": true`) || !strings.Contains(out, `"hub_error"`) {
		t.Fatalf("expected local_exists=true and hub_error, got:\n%s", out)
	}

	// repo info: Hub-only (local absent, Hub returns 200)
	mu.Lock()
	hubOnlyGetRepo = true
	mu.Unlock()
	out, _, err = runExtendedCLI(t, "", "repo", "info", "cechat/hub-only")
	if err != nil {
		t.Fatalf("repo info hub-only failed: %v", err)
	}
	if !strings.Contains(out, "exists=false") || !strings.Contains(out, "Hub visibility: private") {
		t.Fatalf("expected hub-only metadata output, got:\n%s", out)
	}

	// repo info: neither local nor Hub -> Ref (3)
	_, _, err = runExtendedCLI(t, "", "repo", "info", "cechat/nowhere")
	assertHubEdgeExitCode(t, err, exitcode.Ref)

	// org list & org repos: remote Hub 500 -> Network (6)
	_, _, err = runExtendedCLI(t, "", "org", "list", "--remote")
	assertHubEdgeExitCode(t, err, exitcode.Network)
	_, _, err = runExtendedCLI(t, "", "org", "repos", "cechat", "--remote")
	assertHubEdgeExitCode(t, err, exitcode.Network)

	// org repos: reject path traversal segments
	for _, badOrg := range []string{"..", ".", "../etc", "a/b", "-org"} {
		_, _, err = runExtendedCLI(t, "", "org", "repos", "--", badOrg)
		assertHubEdgeExitCode(t, err, exitcode.Usage)
	}

	// org repos: empty local org
	out, _, err = runExtendedCLI(t, "", "org", "repos", "no-such-org")
	if err != nil {
		t.Fatalf("org repos empty failed: %v", err)
	}
	if !strings.Contains(out, "No local repositories found for no-such-org") {
		t.Fatalf("unexpected empty org repos output:\n%s", out)
	}

	// org list: empty local storage
	t.Run("org_list_empty_local", func(t *testing.T) {
		emptyHome := t.TempDir()
		t.Setenv("AGIT_HOME", filepath.Join(emptyHome, ".agit"))
		out, _, err := runExtendedCLI(t, "", "org", "list")
		if err != nil {
			t.Fatalf("org list empty failed: %v", err)
		}
		if !strings.Contains(out, "No organizations found.") {
			t.Fatalf("expected empty org list message, got:\n%s", out)
		}
	})

	// pr list: empty branches (only main)
	out, _, err = runExtendedCLI(t, "", "pr", "list", "cechat/demo")
	if err != nil {
		t.Fatalf("pr list empty failed: %v", err)
	}
	if !strings.Contains(out, "No open session branches") {
		t.Fatalf("expected empty pr list message, got:\n%s", out)
	}

	// pr list & pr create: missing repo -> Ref (3)
	_, _, err = runExtendedCLI(t, "", "pr", "list", "nobody/missing")
	assertHubEdgeExitCode(t, err, exitcode.Ref)
	_, _, err = runExtendedCLI(t, "", "pr", "create", "feat", "nobody/missing@main")
	assertHubEdgeExitCode(t, err, exitcode.Ref)

	// pr create: auto-title and non-dry-run
	if _, _, err := runExtendedCLI(t, "", "fork", "cechat/demo@main", "feat-pr"); err != nil {
		t.Fatalf("fork feat-pr: %v", err)
	}
	out, _, err = runExtendedCLI(t, "", "pr", "create", "feat-pr", "cechat/demo@main")
	if err != nil {
		t.Fatalf("pr create auto-title non-dry-run failed: %v", err)
	}
	if strings.Contains(out, "[dry-run]") {
		t.Fatalf("did not expect [dry-run] banner on non-dry-run:\n%s", out)
	}
	if !strings.Contains(out, "# Refactor auth middleware (feat-pr -> main)") {
		t.Fatalf("expected auto-generated PR title from meta, got:\n%s", out)
	}
}

func TestHubRCEdge_RCAndHooks(t *testing.T) {
	fx := setupOMPRepoFixture(t)

	// 1. rc stop: missing state file
	out, _, err := runExtendedCLI(t, "", "rc", "stop", "--json")
	if err != nil {
		t.Fatalf("rc stop missing state failed: %v", err)
	}
	if !strings.Contains(out, `"stopped": false`) || !strings.Contains(out, `"stale_cleaned": false`) {
		t.Fatalf("unexpected rc stop missing-state json:\n%s", out)
	}

	// 2. rc stop: corrupt daemon.json
	statePath, err := rc.DaemonStatePath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(statePath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(statePath, []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, _, err = runExtendedCLI(t, "", "rc", "stop", "--json")
	if err != nil {
		t.Fatalf("rc stop corrupt state failed: %v", err)
	}
	if !strings.Contains(out, `"stale_cleaned": true`) {
		t.Fatalf("expected stale_cleaned=true for corrupt state, got:\n%s", out)
	}
	if _, statErr := os.Stat(statePath); !os.IsNotExist(statErr) {
		t.Fatalf("expected corrupt daemon.json to be removed")
	}

	// 3. rc stop: live dummy child process receives SIGTERM
	sleepCmd := exec.Command("sleep", "30")
	if err := sleepCmd.Start(); err != nil {
		t.Fatalf("start dummy sleep process: %v", err)
	}
	t.Cleanup(func() {
		if sleepCmd.Process != nil {
			_ = sleepCmd.Process.Kill()
			_ = sleepCmd.Wait()
		}
	})
	rawState, err := json.Marshal(rc.DaemonState{
		PID:       sleepCmd.Process.Pid,
		Addr:      "127.0.0.1:19999",
		StartedAt: time.Now().UTC().Format(time.RFC3339),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(statePath, rawState, 0o600); err != nil {
		t.Fatal(err)
	}
	out, _, err = runExtendedCLI(t, "", "rc", "stop", "--json")
	if err != nil {
		t.Fatalf("rc stop live process failed: %v", err)
	}
	if !strings.Contains(out, `"stopped": true`) {
		t.Fatalf("expected stopped=true for live process, got:\n%s", out)
	}
	// Reap child process terminated by SIGTERM.
	_ = sleepCmd.Wait()
	_ = os.Remove(statePath)

	// 4. rc start (short-lived context cancel) + rc status
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rcOut := &hubEdgeSyncBuffer{}
	rcErr := &hubEdgeSyncBuffer{}
	rcApp := &App{Out: rcOut, ErrOut: rcErr, In: strings.NewReader("")}
	rcRoot := NewRootCmd(rcApp)
	rcRoot.SetArgs([]string{"rc", "start", "--addr", "127.0.0.1:0"})

	doneCh := make(chan error, 1)
	go func() {
		doneCh <- rcRoot.ExecuteContext(ctx)
	}()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(rcOut.String(), "agit rc daemon listening on ") {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !strings.Contains(rcOut.String(), "agit rc daemon listening on ") {
		cancel()
		t.Fatalf("rc start did not announce listen address in time; out=%q err=%q", rcOut.String(), rcErr.String())
	}

	statusOut, _, err := runExtendedCLI(t, "", "rc", "status", "--json")
	if err != nil {
		cancel()
		t.Fatalf("rc status while running failed: %v", err)
	}
	if !strings.Contains(statusOut, `"running": true`) {
		cancel()
		t.Fatalf("expected rc status running=true, got:\n%s", statusOut)
	}

	cancel()
	select {
	case startErr := <-doneCh:
		if startErr != nil {
			t.Fatalf("rc start returned error on cancel: %v", startErr)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for rc start to stop after context cancel")
	}

	// 5. hooks stop: unadopted session -> no-op exit 0
	if _, _, err := runExtendedCLI(t, "", "hooks", "stop", "--session", "unadopted-id"); err != nil {
		t.Fatalf("hooks stop unadopted --session failed: %v", err)
	}
	if _, _, err := runExtendedCLI(t, "", "hooks", "stop", "--path", "/nonexistent/transcript.jsonl"); err != nil {
		t.Fatalf("hooks stop unadopted --path failed: %v", err)
	}

	// 6. hooks stop: adopted --session and --path auto-commit
	rp, err := repo.Open("cechat", "omp-demo")
	if err != nil {
		t.Fatal(err)
	}
	beforeCommits, err := rp.Log(context.Background(), "main", 20)
	if err != nil {
		t.Fatal(err)
	}

	// Append turn and invoke hooks stop --session
	f, err := os.OpenFile(fx.ompFile, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"type":"message","id":"m5","parentId":"m4","timestamp":"2026-12-15T04:10:00Z","message":{"role":"user","content":[{"type":"text","text":"Hook auto-save via session"}]}}` + "\n")
	_ = f.Close()

	if _, _, err := runExtendedCLI(t, "", "hooks", "stop", "--session", fx.sessionID); err != nil {
		t.Fatalf("hooks stop --session failed: %v", err)
	}
	afterSessionCommits, err := rp.Log(context.Background(), "main", 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(afterSessionCommits) != len(beforeCommits)+1 {
		t.Fatalf("expected +1 commit from hooks stop --session, before=%d after=%d", len(beforeCommits), len(afterSessionCommits))
	}
	if !strings.Contains(afterSessionCommits[0].Subject, "auto-save (omp hook)") {
		t.Fatalf("unexpected hook commit subject: %q", afterSessionCommits[0].Subject)
	}

	// Append another turn and invoke hooks stop --path
	f, err = os.OpenFile(fx.ompFile, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"type":"message","id":"m6","parentId":"m5","timestamp":"2026-12-15T04:12:00Z","message":{"role":"user","content":[{"type":"text","text":"Hook auto-save via path"}]}}` + "\n")
	_ = f.Close()

	if _, _, err := runExtendedCLI(t, "", "hooks", "stop", "--path", fx.ompFile); err != nil {
		t.Fatalf("hooks stop --path failed: %v", err)
	}
	afterPathCommits, err := rp.Log(context.Background(), "main", 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(afterPathCommits) != len(afterSessionCommits)+1 {
		t.Fatalf("expected +1 commit from hooks stop --path, before=%d after=%d", len(afterSessionCommits), len(afterPathCommits))
	}
}

func TestHubRCEdge_ParityCommands(t *testing.T) {
	_, workDir := setupExtraTestEnv(t)
	seedTestSessionRepo(t, "cechat", "demo", workDir)

	// --- run ---
	t.Run("run_edges", func(t *testing.T) {
		_, _, err := runExtraCLI(t, "run", "nobody/missing@main")
		assertHubEdgeExitCode(t, err, exitcode.Ref)

		// Non-forking direct branch
		out, _, err := runExtraCLI(t, "run", "cechat/demo@main", "--json")
		if err != nil {
			t.Fatalf("run direct branch failed: %v", err)
		}
		var env struct {
			Data struct {
				Branch string `json:"branch"`
				Forked bool   `json:"forked"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(out), &env); err != nil {
			t.Fatalf("parse run json: %v\nout=%s", err, out)
		}
		if env.Data.Forked || env.Data.Branch != "main" {
			t.Fatalf("expected forked=false branch=main, got %+v", env.Data)
		}

		// makeAutoForkBranch collision suffix & fallback
		if got := makeAutoForkBranch("...", map[string]bool{}); got != "run-ref" {
			t.Fatalf("expected run-ref fallback, got %q", got)
		}
		existing := map[string]bool{"run-v1-0": true}
		got := makeAutoForkBranch("v1.0", existing)
		if !strings.HasPrefix(got, "run-v1-0-") || got == "run-v1-0" {
			t.Fatalf("expected timestamped collision suffix, got %q", got)
		}
		// Force numeric collision loop by pre-populating timestamped candidate
		existing[got] = true
		got2 := makeAutoForkBranch("v1.0", existing)
		if got2 == "run-v1-0" || got2 == got {
			t.Fatalf("expected unique collision branch, got %q", got2)
		}
	})

	// --- switch ---
	t.Run("switch_edges", func(t *testing.T) {
		// Whitespace branch -> Usage (2)
		_, _, err := runExtraCLI(t, "switch", "   ", "cechat/demo")
		assertHubEdgeExitCode(t, err, exitcode.Usage)

		// Nonexistent branch -> Ref (3)
		_, _, err = runExtraCLI(t, "switch", "no-such-branch", "cechat/demo")
		assertHubEdgeExitCode(t, err, exitcode.Ref)

		// -c / --create creates new branch
		out, _, err := runExtraCLI(t, "switch", "-c", "feat-switch", "cechat/demo", "--json")
		if err != nil {
			t.Fatalf("switch -c failed: %v", err)
		}
		if !strings.Contains(out, `"branch": "feat-switch"`) || !strings.Contains(out, `"workspace_updated": false`) {
			t.Fatalf("expected created branch with workspace_updated=false in unbound dir, got:\n%s", out)
		}
	})

	// --- view & echo ---
	t.Run("view_and_echo_edges", func(t *testing.T) {
		// Out-of-range --turn -> Ref (3)
		_, _, err := runExtraCLI(t, "view", "cechat/demo@main", "--turn", "99", "--plain")
		assertHubEdgeExitCode(t, err, exitcode.Ref)
		_, _, err = runExtraCLI(t, "echo", "cechat/demo@main", "--turn", "99")
		assertHubEdgeExitCode(t, err, exitcode.Ref)

		// #N ref syntax
		out, _, err := runExtraCLI(t, "view", "cechat/demo@main#1", "--json")
		if err != nil {
			t.Fatalf("view #1 failed: %v", err)
		}
		if !strings.Contains(out, `"turn": 1`) {
			t.Fatalf("expected turn=1 in view #1 output:\n%s", out)
		}
		out, _, err = runExtraCLI(t, "echo", "cechat/demo@main#1", "--json")
		if err != nil {
			t.Fatalf("echo #1 failed: %v", err)
		}
		if !strings.Contains(out, `"turn": 1`) || !strings.Contains(out, "internal/auth.go") {
			t.Fatalf("unexpected echo #1 output:\n%s", out)
		}

		// Empty session (0 turns)
		emptyRP, err := repo.Open("cechat", "empty-sess")
		if err != nil {
			t.Fatal(err)
		}
		if err := emptyRP.Init(context.Background(), "main"); err != nil {
			t.Fatal(err)
		}
		if _, err := emptyRP.CommitSession(context.Background(), repo.CommitOptions{
			Session: &adapter.Session{ID: "empty-1", Runtime: "omp"},
			Raw:     []byte("{}\n"),
			Message: "empty session",
			Author:  "cechat",
		}); err != nil {
			t.Fatal(err)
		}
		_, _, err = runExtraCLI(t, "echo", "cechat/empty-sess@main")
		assertHubEdgeExitCode(t, err, exitcode.Ref)
		if _, _, err := runExtraCLI(t, "view", "cechat/empty-sess@main", "--plain"); err != nil {
			t.Fatalf("view empty session failed: %v", err)
		}
	})

	// --- file ---
	t.Run("file_edges", func(t *testing.T) {
		out, _, err := runExtraCLI(t, "file", "cechat/demo@main", "--path", "no-such-file.xyz")
		if err != nil {
			t.Fatalf("file empty match failed: %v", err)
		}
		if !strings.Contains(out, "No touched files found.") {
			t.Fatalf("expected empty file match message, got:\n%s", out)
		}

		// target.Path syntax (owner/repo@ref:path)
		out, _, err = runExtraCLI(t, "file", "cechat/demo@main:auth_test.go", "--json")
		if err != nil {
			t.Fatalf("file target.Path failed: %v", err)
		}
		if !strings.Contains(out, `"filter": "auth_test.go"`) || !strings.Contains(out, `"internal/auth_test.go"`) {
			t.Fatalf("expected target.Path filter match, got:\n%s", out)
		}
	})

	// --- month ---
	t.Run("month_plain_and_showmeta_fallback", func(t *testing.T) {
		// Seed a repo with an old git commit date (2024-01) so current month relies on ShowMeta fallback.
		fallbackRP, err := repo.Open("cechat", "meta-fallback")
		if err != nil {
			t.Fatal(err)
		}
		if err := fallbackRP.Init(context.Background(), "main"); err != nil {
			t.Fatal(err)
		}
		t.Setenv("GIT_AUTHOR_DATE", "2024-01-15T00:00:00Z")
		t.Setenv("GIT_COMMITTER_DATE", "2024-01-15T00:00:00Z")
		if _, err := fallbackRP.CommitSession(context.Background(), repo.CommitOptions{
			Session: &adapter.Session{
				ID:      "sess-meta-fallback",
				Runtime: "codex",
				Events: []adapter.Event{
					{Kind: adapter.EventUserPrompt, Text: "Fallback test"},
				},
			},
			Raw:     []byte("{}\n"),
			Message: "old commit date",
			Author:  "cechat",
		}); err != nil {
			t.Fatal(err)
		}
		t.Setenv("GIT_AUTHOR_DATE", "")
		t.Setenv("GIT_COMMITTER_DATE", "")

		curMonth := time.Now().UTC().Format("2006-01")
		out, _, err := runExtraCLI(t, "month", curMonth)
		if err != nil {
			t.Fatalf("month plain failed: %v", err)
		}
		if !strings.Contains(out, "Monthly Activity ("+curMonth+")") || !strings.Contains(out, "codex") {
			t.Fatalf("expected plain-text monthly activity including codex via ShowMeta fallback, got:\n%s", out)
		}
	})

	// --- memory paths --all ---
	t.Run("memory_paths_all", func(t *testing.T) {
		out, _, err := runExtraCLI(t, "memory", "paths", "--all", "--json")
		if err != nil {
			t.Fatalf("memory paths --all failed: %v", err)
		}
		var env struct {
			Data struct {
				All   bool     `json:"all"`
				Paths []string `json:"paths"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(out), &env); err != nil {
			t.Fatalf("parse memory paths json: %v\nout=%s", err, out)
		}
		if !env.Data.All || len(env.Data.Paths) < 6 {
			t.Fatalf("expected all=true and >=6 candidate runtime paths, got %+v", env.Data)
		}
	})

	// --- project bind / unbind ---
	t.Run("project_bind_unbind_edges", func(t *testing.T) {
		// Invalid ref -> Ref (3)
		_, _, err := runExtraCLI(t, "project", "bind", "invalid-no-slash")
		assertHubEdgeExitCode(t, err, exitcode.Ref)

		// Unbind when not bound
		out, _, err := runExtraCLI(t, "project", "unbind")
		if err != nil {
			t.Fatalf("project unbind unbound failed: %v", err)
		}
		if !strings.Contains(out, "was not bound.") {
			t.Fatalf("expected not-bound message, got:\n%s", out)
		}

		// Parent-dir fallback unbind: bind workDir, chdir into nested subdir, unbind removes parent binding
		if err := workspace.Bind(workspace.Binding{
			Dir:          workDir,
			Owner:        "cechat",
			Repo:         "demo",
			PinnedBranch: "main",
			AutoSave:     true,
		}); err != nil {
			t.Fatal(err)
		}
		nestedDir := filepath.Join(workDir, "sub", "dir")
		if err := os.MkdirAll(nestedDir, 0o755); err != nil {
			t.Fatal(err)
		}
		origCwd, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Chdir(nestedDir); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chdir(origCwd) })

		out, _, err = runExtraCLI(t, "project", "unbind", "--json")
		if err != nil {
			t.Fatalf("project unbind parent fallback failed: %v", err)
		}
		if !strings.Contains(out, `"removed": true`) {
			t.Fatalf("expected parent binding removed=true, got:\n%s", out)
		}
		if b, _ := workspace.Resolve(workDir); b != nil {
			t.Fatalf("expected parent dir binding to be removed, still found %+v", b)
		}
	})

	// --- repair ---
	t.Run("repair_corrupt_key_and_repo_filter", func(t *testing.T) {
		// Invalid filter -> Ref (3)
		_, _, err := runExtraCLI(t, "repair", "bad-ref")
		assertHubEdgeExitCode(t, err, exitcode.Ref)

		// Corrupt signing key regeneration
		keyPath, err := meta.SigningKeyPath()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(keyPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(keyPath, []byte("not-a-valid-ed25519-key"), 0o600); err != nil {
			t.Fatal(err)
		}

		// Seed two stale links in different repos
		if err := store.Upsert(store.Link{
			SessionID:  "stale-a",
			Runtime:    "omp",
			NativePath: "/does/not/exist/a.jsonl",
			Owner:      "orgA",
			Repo:       "repoA",
			Branch:     "main",
		}); err != nil {
			t.Fatal(err)
		}
		if err := store.Upsert(store.Link{
			SessionID:  "stale-b",
			Runtime:    "omp",
			NativePath: "/does/not/exist/b.jsonl",
			Owner:      "orgB",
			Repo:       "repoB",
			Branch:     "main",
		}); err != nil {
			t.Fatal(err)
		}

		out, _, err := runExtraCLI(t, "repair", "orgA/repoA", "--json")
		if err != nil {
			t.Fatalf("repair filtered failed: %v", err)
		}
		var env struct {
			Data struct {
				SigningKeyHealthy bool `json:"signing_key_healthy"`
				LinksChecked      int  `json:"links_checked"`
				RepairedCount     int  `json:"repaired_count"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(out), &env); err != nil {
			t.Fatalf("parse repair json: %v\nout=%s", err, out)
		}
		if !env.Data.SigningKeyHealthy || env.Data.LinksChecked != 1 || env.Data.RepairedCount != 2 {
			t.Fatalf("expected signing_key_healthy=true links_checked=1 repaired_count=2, got %+v\nout=%s", env.Data, out)
		}
		if l, _ := store.Get("stale-a"); l != nil {
			t.Fatalf("expected stale-a to be removed by filtered repair")
		}
		if l, _ := store.Get("stale-b"); l == nil {
			t.Fatalf("expected stale-b to remain untouched by orgA/repoA filter")
		}
	})

	// --- import ---
	t.Run("import_edges", func(t *testing.T) {
		// --path without --from -> Usage (2)
		dummyPath := filepath.Join(workDir, "transcript.jsonl")
		if err := os.WriteFile(dummyPath, []byte(`{"type":"session","version":3,"id":"link-only-sess","cwd":"`+workDir+`"}`+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		_, _, err := runExtraCLI(t, "import", "--path", dummyPath, "--onto", "cechat/demo@main")
		assertHubEdgeExitCode(t, err, exitcode.Usage)

		// Missing session -> Ref (3)
		_, _, err = runExtraCLI(t, "import", "nonexistent-session-id")
		assertHubEdgeExitCode(t, err, exitcode.Ref)
		_, _, err = runExtraCLI(t, "import", "nonexistent-session-id", "--from", "omp")
		assertHubEdgeExitCode(t, err, exitcode.Ref)

		// --link-only
		out, _, err := runExtraCLI(t, "import", "--from", "omp", "--path", dummyPath, "--onto", "cechat/demo@main", "--link-only")
		if err != nil {
			t.Fatalf("import --link-only failed: %v", err)
		}
		if !strings.Contains(out, "(link-only)") {
			t.Fatalf("expected link-only output, got:\n%s", out)
		}
		link, err := store.Get("link-only-sess")
		if err != nil || link == nil || link.LastCommit != "" {
			t.Fatalf("expected stored link with empty LastCommit, got link=%+v err=%v", link, err)
		}
	})

	// --- export ---
	t.Run("export_edges", func(t *testing.T) {
		// --format json
		out, _, err := runExtraCLI(t, "export", "cechat/demo@main", "--format", "json")
		if err != nil {
			t.Fatalf("export --format json failed: %v", err)
		}
		var sess adapter.Session
		if err := json.Unmarshal([]byte(out), &sess); err != nil {
			t.Fatalf("expected valid session json, got err=%v\nout=%s", err, out)
		}
		if sess.ID == "" {
			t.Fatalf("expected non-empty session ID in json export")
		}

		// --format raw
		out, _, err = runExtraCLI(t, "export", "cechat/demo@main", "--format", "raw")
		if err != nil {
			t.Fatalf("export --format raw failed: %v", err)
		}
		if !strings.Contains(out, `"kind":"user_prompt"`) {
			t.Fatalf("expected raw JSONL content, got:\n%s", out)
		}

		// invalid format -> Usage (2)
		_, _, err = runExtraCLI(t, "export", "cechat/demo@main", "--format", "xml")
		assertHubEdgeExitCode(t, err, exitcode.Usage)

		// -o <file>
		outFile := filepath.Join(workDir, "exported.json")
		out, _, err = runExtraCLI(t, "export", "cechat/demo@main", "--format", "json", "-o", outFile)
		if err != nil {
			t.Fatalf("export -o failed: %v", err)
		}
		if !strings.Contains(out, "Exported json to "+outFile) {
			t.Fatalf("unexpected export -o output:\n%s", out)
		}
		data, err := os.ReadFile(outFile)
		if err != nil || !strings.Contains(string(data), sess.ID) {
			t.Fatalf("expected exported file %s to contain session ID, err=%v", outFile, err)
		}
	})
}
