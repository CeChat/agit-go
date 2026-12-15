package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CeChat/agit-go/internal/adapter/all"
	"github.com/CeChat/agit-go/internal/adapter/omp"
	"github.com/CeChat/agit-go/internal/domain/store"
	"github.com/CeChat/agit-go/internal/domain/workspace"
	"github.com/CeChat/agit-go/internal/exitcode"
	"github.com/CeChat/agit-go/internal/infra"
	"github.com/CeChat/agit-go/internal/ui"
)

func setupCmdTestEnv(t *testing.T) (homeDir, agitHome, workDir string) {
	t.Helper()
	all.RegisterAll()

	homeDir = t.TempDir()
	agitHome = filepath.Join(homeDir, ".agit")
	workDir = filepath.Join(homeDir, "work")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}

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

	t.Setenv("HOME", homeDir)
	t.Setenv("AGIT_HOME", agitHome)
	t.Setenv("AGIT_HUB_URL", "http://127.0.0.1:1")
	t.Setenv("AGIT_TOKEN", "")
	t.Setenv("AGIT_USER", "")
	t.Setenv("NO_COLOR", "1")
	t.Setenv("OMP_PROFILE", "")
	t.Setenv("PI_CODING_AGENT_DIR", "")
	t.Setenv("OMP_SESSION_DIR", "")
	t.Setenv("GIT_AUTHOR_NAME", "Test User")
	t.Setenv("GIT_AUTHOR_EMAIL", "test@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "Test User")
	t.Setenv("GIT_COMMITTER_EMAIL", "test@example.com")

	return homeDir, agitHome, workDir
}

func runRootCmd(t *testing.T, stdin string, args ...string) (string, string, error) {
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

func requireExitCode(t *testing.T, err error, want exitcode.Code) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error with exit code %d (%s), got nil", want.Int(), want.String())
	}
	var catErr *exitcode.CategorizedError
	if !errors.As(err, &catErr) {
		t.Fatalf("expected CategorizedError(%d/%s), got %T: %v", want.Int(), want.String(), err, err)
	}
	if catErr.Code != want {
		t.Fatalf("expected exit code %d (%s), got %d (%s): %v", want.Int(), want.String(), catErr.Code.Int(), catErr.Code.String(), err)
	}
}

func writeOMPTestFile(t *testing.T, path, sessionID, cwd string, turns [][2]string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	var sb strings.Builder
	sb.WriteString(omp.FormatTitleSlot("Session " + sessionID))
	sb.WriteString(`{"type":"session","version":3,"id":"` + sessionID + `","timestamp":"2026-12-14T19:00:00Z","cwd":"` + cwd + `"}` + "\n")
	parentID := "null"
	msgIdx := 1
	for _, pair := range turns {
		uID := "m" + string(rune('0'+msgIdx))
		msgIdx++
		aID := "m" + string(rune('0'+msgIdx))
		msgIdx++
		sb.WriteString(`{"type":"message","id":"` + uID + `","parentId":` + parentID + `,"timestamp":"2026-12-14T19:00:01Z","message":{"role":"user","content":[{"type":"text","text":` + jsonQuote(t, pair[0]) + `}]}}` + "\n")
		sb.WriteString(`{"type":"message","id":"` + aID + `","parentId":"` + uID + `","timestamp":"2026-12-14T19:00:02Z","message":{"role":"assistant","content":[{"type":"text","text":` + jsonQuote(t, pair[1]) + `}]}}` + "\n")
		parentID = `"` + aID + `"`
	}
	if err := os.WriteFile(path, []byte(sb.String()), 0o600); err != nil {
		t.Fatal(err)
	}
}

func jsonQuote(t *testing.T, s string) string {
	t.Helper()
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func runExecuteCaptured(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	origArgs := os.Args
	origStdout := os.Stdout
	origStderr := os.Stderr

	rOut, wOut, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	rErr, wErr, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}

	os.Args = append([]string{"aggo"}, args...)
	os.Stdout = wOut
	os.Stderr = wErr

	outCh := make(chan string, 1)
	errCh := make(chan string, 1)
	go func() {
		b, _ := io.ReadAll(rOut)
		outCh <- string(b)
	}()
	go func() {
		b, _ := io.ReadAll(rErr)
		errCh <- string(b)
	}()

	code := Execute()

	_ = wOut.Close()
	_ = wErr.Close()
	os.Stdout = origStdout
	os.Stderr = origStderr
	os.Args = origArgs

	stdoutStr := <-outCh
	stderrStr := <-errCh
	_ = rOut.Close()
	_ = rErr.Close()
	return code, stdoutStr, stderrStr
}

func TestRootExecute_ExitCodesPlainAndJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "not found", http.StatusNotFound)
	}))
	defer srv.Close()

	t.Run("Ok_0", func(t *testing.T) {
		setupCmdTestEnv(t)
		code, stdout, stderr := runExecuteCaptured(t, "--json")
		if code != exitcode.Ok.Int() {
			t.Fatalf("expected exit 0, got %d (stderr=%q)", code, stderr)
		}
		var env ui.JSONEnvelope
		if err := json.Unmarshal([]byte(stdout), &env); err != nil {
			t.Fatalf("decode json: %v\n%s", err, stdout)
		}
		if env.Schema != ui.JSONSchemaName || env.Command != "aggo" || !env.OK || env.ExitCode != 0 || env.Category != "ok" {
			t.Fatalf("unexpected ok envelope: %+v", env)
		}
	})

	cases := []struct {
		name     string
		setup    func(t *testing.T, home, workDir string)
		args     []string
		wantCode exitcode.Code
	}{
		{
			name:     "Failure_1",
			args:     []string{"show", "missing/repo@main"},
			wantCode: exitcode.Failure,
		},
		{
			name:     "Usage_2",
			args:     []string{"config", "auto_push", "maybe"},
			wantCode: exitcode.Usage,
		},
		{
			name:     "Ref_3",
			args:     []string{"show", "@detached"},
			wantCode: exitcode.Ref,
		},
		{
			name:     "Precondition_4",
			args:     []string{"on"},
			wantCode: exitcode.Precondition,
		},
		{
			name:     "Auth_5",
			args:     []string{"whoami"},
			wantCode: exitcode.Auth,
		},
		{
			name: "Network_6",
			setup: func(t *testing.T, home, workDir string) {
				t.Setenv("AGIT_HUB_URL", srv.URL)
			},
			args:     []string{"clone", "acme/nope"},
			wantCode: exitcode.Network,
		},
		{
			name: "Policy_7",
			setup: func(t *testing.T, home, workDir string) {
				p := filepath.Join(home, "sec.jsonl")
				tok := "sk_" + "live_" + "1234567890abcdef1234567890"
				writeOMPTestFile(t, p, "sec-1", workDir, [][2]string{{"stripe key " + tok, "noted"}})
				if _, _, err := runRootCmd(t, "", "import", "--from", "omp", "--path", p, "--onto", "acme/sec@main"); err != nil {
					t.Fatalf("setup import: %v", err)
				}
			},
			args:     []string{"scan", "acme/sec@main", "--fail"},
			wantCode: exitcode.Policy,
		},
		{
			name: "Interactive_8",
			setup: func(t *testing.T, home, workDir string) {
				p1 := filepath.Join(home, "m1.jsonl")
				p2 := filepath.Join(home, "m2.jsonl")
				writeOMPTestFile(t, p1, "m-1", workDir, [][2]string{{"hi 1", "ok 1"}})
				writeOMPTestFile(t, p2, "m-2", workDir, [][2]string{{"hi 2", "ok 2"}})
				if _, _, err := runRootCmd(t, "", "import", "--from", "omp", "--path", p1, "--onto", "acme/m1@main"); err != nil {
					t.Fatalf("setup import 1: %v", err)
				}
				if _, _, err := runRootCmd(t, "", "import", "--from", "omp", "--path", p2, "--onto", "acme/m2@main"); err != nil {
					t.Fatalf("setup import 2: %v", err)
				}
			},
			args:     []string{"commit"},
			wantCode: exitcode.Interactive,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home, _, workDir := setupCmdTestEnv(t)
			if tc.setup != nil {
				tc.setup(t, home, workDir)
			}

			// Plain mode
			code, _, stderr := runExecuteCaptured(t, tc.args...)
			if code != tc.wantCode.Int() {
				t.Fatalf("plain: want exit %d, got %d (stderr=%q)", tc.wantCode.Int(), code, stderr)
			}
			if !strings.Contains(stderr, "error: ") {
				t.Fatalf("plain: expected 'error: ' on stderr, got %q", stderr)
			}

			// JSON mode
			jsonArgs := append([]string{"--json"}, tc.args...)
			code, stdout, _ := runExecuteCaptured(t, jsonArgs...)
			if code != tc.wantCode.Int() {
				t.Fatalf("json: want exit %d, got %d (stdout=%q)", tc.wantCode.Int(), code, stdout)
			}
			dec := json.NewDecoder(strings.NewReader(stdout))
			var env ui.JSONEnvelope
			var count int
			for dec.More() {
				var cur ui.JSONEnvelope
				if err := dec.Decode(&cur); err != nil {
					t.Fatalf("decode json: %v\n%s", err, stdout)
				}
				env = cur
				count++
			}
			if count != 1 {
				t.Fatalf("expected exactly 1 JSON envelope on stdout, got %d:\n%s", count, stdout)
			}
			wantCmd := "aggo"
			if tc.wantCode == exitcode.Policy {
				wantCmd = "scan"
			}
			if env.Schema != ui.JSONSchemaName || env.Command != wantCmd || env.OK || env.ExitCode != tc.wantCode.Int() || env.Category != tc.wantCode.String() || env.Error == "" {
				t.Fatalf("unexpected error JSON envelope: %+v", env)
			}
		})
	}
}

func TestRootExecute_ResolveTarget(t *testing.T) {
	_, _, workDir := setupCmdTestEnv(t)
	app := NewApp()

	// 1. Explicit full ref with branch
	r, err := app.ResolveTarget("alice/proj@feat")
	if err != nil {
		t.Fatalf("explicit full ref: %v", err)
	}
	if r.Owner != "alice" || r.Repo != "proj" || r.Branch != "feat" {
		t.Fatalf("unexpected ref: %+v", r)
	}

	// 2. Explicit owner/repo without branch defaults to main
	r, err = app.ResolveTarget("alice/proj")
	if err != nil {
		t.Fatalf("explicit owner/repo: %v", err)
	}
	if r.Owner != "alice" || r.Repo != "proj" || r.Branch != "main" {
		t.Fatalf("expected default main branch, got %+v", r)
	}

	// 3. Invalid ref syntax -> exitcode.Ref
	_, err = app.ResolveTarget("bad/ref/extra/segments")
	requireExitCode(t, err, exitcode.Ref)

	// 4. Partial @branch in unbound directory -> exitcode.Ref
	_, err = app.ResolveTarget("@dev")
	requireExitCode(t, err, exitcode.Ref)

	// 5. Empty target in unbound directory without DefaultRepo -> exitcode.Precondition
	_, err = app.ResolveTarget("")
	requireExitCode(t, err, exitcode.Precondition)

	// 6. Empty target with cfg.DefaultRepo fallback (no branch -> main)
	if err := infra.SaveConfig(&infra.Config{DefaultRepo: "defowner/defrepo"}); err != nil {
		t.Fatal(err)
	}
	r, err = app.ResolveTarget("")
	if err != nil {
		t.Fatalf("DefaultRepo fallback: %v", err)
	}
	if r.Owner != "defowner" || r.Repo != "defrepo" || r.Branch != "main" {
		t.Fatalf("unexpected DefaultRepo ref: %+v", r)
	}

	// 7. Empty target with cfg.DefaultRepo including branch
	if err := infra.SaveConfig(&infra.Config{DefaultRepo: "defowner/defrepo@release"}); err != nil {
		t.Fatal(err)
	}
	r, err = app.ResolveTarget("")
	if err != nil {
		t.Fatalf("DefaultRepo@branch fallback: %v", err)
	}
	if r.Owner != "defowner" || r.Repo != "defrepo" || r.Branch != "release" {
		t.Fatalf("unexpected DefaultRepo@branch ref: %+v", r)
	}

	// 8. Bound workspace overrides DefaultRepo; empty target uses PinnedBranch
	if err := workspace.Bind(workspace.Binding{
		Dir:          workDir,
		Owner:        "wsowner",
		Repo:         "wsrepo",
		PinnedBranch: "pinned",
	}); err != nil {
		t.Fatal(err)
	}
	r, err = app.ResolveTarget("")
	if err != nil {
		t.Fatalf("bound workspace empty target: %v", err)
	}
	if r.Owner != "wsowner" || r.Repo != "wsrepo" || r.Branch != "pinned" {
		t.Fatalf("unexpected workspace ref: %+v", r)
	}

	// 9. Partial @branch in bound workspace resolves owner/repo from workspace
	r, err = app.ResolveTarget("@topic")
	if err != nil {
		t.Fatalf("partial @branch in bound workspace: %v", err)
	}
	if r.Owner != "wsowner" || r.Repo != "wsrepo" || r.Branch != "topic" {
		t.Fatalf("unexpected partial workspace ref: %+v", r)
	}

	// 10. Bound workspace with empty PinnedBranch defaults to main
	if err := workspace.Bind(workspace.Binding{
		Dir:   workDir,
		Owner: "wsowner",
		Repo:  "wsrepo",
	}); err != nil {
		t.Fatal(err)
	}
	r, err = app.ResolveTarget("")
	if err != nil {
		t.Fatalf("bound workspace default branch: %v", err)
	}
	if r.Branch != "main" {
		t.Fatalf("expected main branch, got %+v", r)
	}
}

func TestRootExecute_RunInteractiveHome(t *testing.T) {
	_, _, workDir := setupCmdTestEnv(t)

	// 1. Empty links - plain
	var out bytes.Buffer
	app := &App{Out: &out, ErrOut: &bytes.Buffer{}, In: strings.NewReader("")}
	if err := runInteractiveHome(context.Background(), app); err != nil {
		t.Fatalf("runInteractiveHome empty plain: %v", err)
	}
	if !strings.Contains(out.String(), "No adopted sessions yet.") {
		t.Fatalf("expected empty sessions message, got:\n%s", out.String())
	}

	// 2. Empty links - JSON
	out.Reset()
	app.Flags.JSON = true
	if err := runInteractiveHome(context.Background(), app); err != nil {
		t.Fatalf("runInteractiveHome empty json: %v", err)
	}
	var env struct {
		OK   bool `json:"ok"`
		Data struct {
			Links    []store.Link `json:"links"`
			Runtimes []string     `json:"runtimes"`
		} `json:"data"`
	}
	if err := json.Unmarshal(out.Bytes(), &env); err != nil {
		t.Fatalf("parse json: %v\n%s", err, out.String())
	}
	if !env.OK || len(env.Data.Runtimes) == 0 {
		t.Fatalf("expected ok=true and runtimes populated, got %+v", env)
	}

	// 3. Populated links - non-TTY table (--no-tui)
	if err := store.Upsert(store.Link{
		SessionID:  "home-sess-1",
		Runtime:    "omp",
		NativePath: filepath.Join(workDir, "s.jsonl"),
		Cwd:        workDir,
		Owner:      "alice",
		Repo:       "demo",
		Branch:     "main",
	}); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	app.Flags.JSON = false
	app.Flags.NoTUI = true
	if err := runInteractiveHome(context.Background(), app); err != nil {
		t.Fatalf("runInteractiveHome table: %v", err)
	}
	tableStr := out.String()
	for _, want := range []string{"SESSION", "RUNTIME", "TARGET", "home-sess-1", "omp", "alice/demo@main"} {
		if !strings.Contains(tableStr, want) {
			t.Errorf("expected %q in table output, got:\n%s", want, tableStr)
		}
	}

	// 4. Populated links - JSON
	out.Reset()
	app.Flags.JSON = true
	if err := runInteractiveHome(context.Background(), app); err != nil {
		t.Fatalf("runInteractiveHome populated json: %v", err)
	}
	if !strings.Contains(out.String(), "home-sess-1") {
		t.Fatalf("expected link in JSON output, got:\n%s", out.String())
	}
}

func TestRootExecute_DefaultAuthorAndTheme(t *testing.T) {
	setupCmdTestEnv(t)
	app := &App{Out: &bytes.Buffer{}, ErrOut: &bytes.Buffer{}, In: strings.NewReader("")}

	// Fallback to "local" when no cred, no AGIT_USER, no USER
	t.Setenv("AGIT_USER", "")
	t.Setenv("USER", "")
	if got := app.DefaultAuthor(); got != "local" {
		t.Fatalf("expected local, got %q", got)
	}

	// Fallback to USER
	t.Setenv("USER", "envuser")
	if got := app.DefaultAuthor(); got != "envuser" {
		t.Fatalf("expected envuser, got %q", got)
	}

	// AGIT_USER overrides USER
	t.Setenv("AGIT_USER", "agituser")
	if got := app.DefaultAuthor(); got != "agituser" {
		t.Fatalf("expected agituser, got %q", got)
	}

	// Stored credential Username overrides AGIT_USER
	if err := infra.SaveCredential(&infra.Credential{
		Hub:         infra.HubURL(),
		AccessToken: "tok-test",
		Username:    "creduser",
	}); err != nil {
		t.Fatal(err)
	}
	if got := app.DefaultAuthor(); got != "creduser" {
		t.Fatalf("expected creduser, got %q", got)
	}

	// Theme branches
	app.Flags.NoColor = true
	if th := app.Theme(); th == nil {
		t.Fatal("expected non-nil theme with NoColor")
	}
	app.Flags.NoColor = false
	app.Flags.JSON = true
	if th := app.Theme(); th == nil {
		t.Fatal("expected non-nil theme with JSON")
	}
	app.Flags.JSON = false
	if th := app.Theme(); th == nil {
		t.Fatal("expected non-nil theme with bytes.Buffer")
	}
	app.Out = os.Stdout
	if th := app.Theme(); th == nil {
		t.Fatal("expected non-nil theme with os.Stdout")
	}
}

func TestRootExecute_PersistentPreRunFlags(t *testing.T) {
	setupCmdTestEnv(t)

	t.Setenv("NO_COLOR", "")
	t.Setenv("AGIT_YES", "")
	t.Setenv("AGIT_QUIET", "")
	t.Setenv("AGIT_TUI", "")

	// --no-color --yes --quiet --tui
	_, _, err := runRootCmd(t, "", "--no-color", "--yes", "--quiet", "--tui", "config")
	if err != nil {
		t.Fatalf("config with flags failed: %v", err)
	}
	if os.Getenv("NO_COLOR") != "1" {
		t.Errorf("expected NO_COLOR=1, got %q", os.Getenv("NO_COLOR"))
	}
	if os.Getenv("AGIT_YES") != "1" {
		t.Errorf("expected AGIT_YES=1, got %q", os.Getenv("AGIT_YES"))
	}
	if os.Getenv("AGIT_QUIET") != "1" {
		t.Errorf("expected AGIT_QUIET=1, got %q", os.Getenv("AGIT_QUIET"))
	}
	if os.Getenv("AGIT_TUI") != "1" {
		t.Errorf("expected AGIT_TUI=1, got %q", os.Getenv("AGIT_TUI"))
	}

	// --no-tui forces AGIT_TUI=0
	_, _, err = runRootCmd(t, "", "--no-tui", "config")
	if err != nil {
		t.Fatalf("config --no-tui failed: %v", err)
	}
	if os.Getenv("AGIT_TUI") != "0" {
		t.Errorf("expected AGIT_TUI=0 after --no-tui, got %q", os.Getenv("AGIT_TUI"))
	}

	// --json also forces AGIT_TUI=0 even if --tui was passed
	_, _, err = runRootCmd(t, "", "--tui", "--json", "config")
	if err != nil {
		t.Fatalf("config --tui --json failed: %v", err)
	}
	if os.Getenv("AGIT_TUI") != "0" {
		t.Errorf("expected AGIT_TUI=0 when --json is set, got %q", os.Getenv("AGIT_TUI"))
	}
}
