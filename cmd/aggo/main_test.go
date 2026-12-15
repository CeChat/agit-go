package main_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CeChat/agit-go/internal/adapter/omp"
	"github.com/CeChat/agit-go/internal/exitcode"
	"github.com/CeChat/agit-go/internal/ui"
)

func buildAggoBinary(t *testing.T) string {
	t.Helper()
	binPath := filepath.Join(t.TempDir(), "aggo")
	cmd := exec.Command("go", "build", "-o", binPath, ".")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go build cmd/aggo failed: %v\n%s", err, string(out))
	}
	return binPath
}

type binEnv struct {
	bin      string
	home     string
	agitHome string
	workDir  string
	hubURL   string
}

func newBinEnv(t *testing.T, bin string) *binEnv {
	t.Helper()
	tmp := t.TempDir()
	workDir := filepath.Join(tmp, "work")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	return &binEnv{
		bin:      bin,
		home:     tmp,
		agitHome: filepath.Join(tmp, ".agit"),
		workDir:  workDir,
		hubURL:   "http://127.0.0.1:1",
	}
}

func (e *binEnv) run(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	cmd := exec.Command(e.bin, args...)
	cmd.Dir = e.workDir
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + e.home,
		"AGIT_HOME=" + e.agitHome,
		"AGIT_HUB_URL=" + e.hubURL,
		"AGIT_TOKEN=",
		"AGIT_USER=",
		"NO_COLOR=1",
		"OMP_PROFILE=",
		"PI_CODING_AGENT_DIR=",
		"OMP_SESSION_DIR=",
		"GIT_AUTHOR_NAME=Test User",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test User",
		"GIT_COMMITTER_EMAIL=test@example.com",
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	code := 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else {
			t.Fatalf("exec %v failed unexpectedly: %v", args, err)
		}
	}
	return code, stdout.String(), stderr.String()
}

func writeOMPSession(t *testing.T, dir, sessionID, cwd, prompt string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "2026-12-14T19-00-00Z_"+sessionID+".jsonl")
	content := omp.FormatTitleSlot("Test Session") +
		`{"type":"session","version":3,"id":"` + sessionID + `","timestamp":"2026-12-14T19:00:00Z","cwd":"` + cwd + `"}` + "\n" +
		`{"type":"message","id":"m1","parentId":null,"timestamp":"2026-12-14T19:00:01Z","message":{"role":"user","content":[{"type":"text","text":"` + prompt + `"}]}}` + "\n" +
		`{"type":"message","id":"m2","parentId":"m1","timestamp":"2026-12-14T19:00:02Z","message":{"role":"assistant","content":[{"type":"text","text":"Done."}]}}` + "\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestMainBinaryExitCodesPlainAndJSON(t *testing.T) {
	bin := buildAggoBinary(t)

	// Start a mock server that always returns 404 for deterministic Network=6 on clone.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "not found", http.StatusNotFound)
	}))
	defer srv.Close()

	// Prepare an isolated env with a session containing a synthetic secret for Policy=7,
	// and two adopted sessions for Interactive=8.
	policyEnv := newBinEnv(t, bin)
	policyEnv.hubURL = srv.URL
	syntheticKey := "AKIA" + "IOSFODNN7EXAMPLE"
	sessPath1 := writeOMPSession(t, filepath.Join(policyEnv.home, "sessions"), "sess-policy-1", policyEnv.workDir, "leaked key "+syntheticKey)
	if code, out, errOut := policyEnv.run(t, "import", "--from", "omp", "--path", sessPath1, "--onto", "acme/sec@main"); code != 0 {
		t.Fatalf("setup import 1 failed (code=%d): out=%s err=%s", code, out, errOut)
	}

	multiEnv := newBinEnv(t, bin)
	multiEnv.hubURL = srv.URL
	p1 := writeOMPSession(t, filepath.Join(multiEnv.home, "s1"), "sess-multi-1", multiEnv.workDir, "first session")
	p2 := writeOMPSession(t, filepath.Join(multiEnv.home, "s2"), "sess-multi-2", multiEnv.workDir, "second session")
	if code, out, errOut := multiEnv.run(t, "import", "--from", "omp", "--path", p1, "--onto", "acme/m1@main"); code != 0 {
		t.Fatalf("setup multi import 1 failed (code=%d): out=%s err=%s", code, out, errOut)
	}
	if code, out, errOut := multiEnv.run(t, "import", "--from", "omp", "--path", p2, "--onto", "acme/m2@main"); code != 0 {
		t.Fatalf("setup multi import 2 failed (code=%d): out=%s err=%s", code, out, errOut)
	}

	baseEnv := newBinEnv(t, bin)
	baseEnv.hubURL = srv.URL

	// Exit code 0 (Ok)
	t.Run("Ok_0", func(t *testing.T) {
		code, out, errOut := baseEnv.run(t, "--version")
		if code != exitcode.Ok.Int() {
			t.Fatalf("expected exit 0, got %d (out=%q err=%q)", code, out, errOut)
		}
		if !strings.Contains(out, "aggo version") {
			t.Fatalf("expected version string, got %q", out)
		}

		code, out, errOut = baseEnv.run(t, "--json")
		if code != exitcode.Ok.Int() {
			t.Fatalf("expected exit 0 for --json home, got %d (err=%q)", code, errOut)
		}
		var env ui.JSONEnvelope
		if err := json.Unmarshal([]byte(out), &env); err != nil {
			t.Fatalf("invalid JSON envelope: %v\n%s", err, out)
		}
		if env.Schema != ui.JSONSchemaName || env.Command != "aggo" || !env.OK || env.ExitCode != 0 || env.Category != "ok" {
			t.Fatalf("unexpected Ok JSON envelope: %+v", env)
		}
	})

	cases := []struct {
		name     string
		env      *binEnv
		args     []string
		wantCode exitcode.Code
	}{
		{
			name:     "Failure_1",
			env:      baseEnv,
			args:     []string{"show", "nonexistent/repo@main"},
			wantCode: exitcode.Failure,
		},
		{
			name:     "Usage_2",
			env:      baseEnv,
			args:     []string{"config", "auto_push", "notabool"},
			wantCode: exitcode.Usage,
		},
		{
			name:     "Ref_3",
			env:      baseEnv,
			args:     []string{"show", "@orphan-branch"},
			wantCode: exitcode.Ref,
		},
		{
			name:     "Precondition_4",
			env:      baseEnv,
			args:     []string{"on"},
			wantCode: exitcode.Precondition,
		},
		{
			name:     "Auth_5",
			env:      baseEnv,
			args:     []string{"whoami"},
			wantCode: exitcode.Auth,
		},
		{
			name:     "Network_6",
			env:      baseEnv,
			args:     []string{"clone", "acme/missing"},
			wantCode: exitcode.Network,
		},
		{
			name:     "Policy_7",
			env:      policyEnv,
			args:     []string{"scan", "acme/sec@main", "--fail"},
			wantCode: exitcode.Policy,
		},
		{
			name:     "Interactive_8",
			env:      multiEnv,
			args:     []string{"commit"},
			wantCode: exitcode.Interactive,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Plain mode
			code, _, errOut := tc.env.run(t, tc.args...)
			if code != tc.wantCode.Int() {
				t.Fatalf("plain: expected exit %d (%s), got %d (stderr=%q)", tc.wantCode.Int(), tc.wantCode.String(), code, errOut)
			}
			if !strings.Contains(errOut, "error: ") {
				t.Fatalf("plain: expected stderr to contain 'error: ', got %q", errOut)
			}

			// JSON mode
			jsonArgs := append([]string{"--json"}, tc.args...)
			code, out, _ := tc.env.run(t, jsonArgs...)
			if code != tc.wantCode.Int() {
				t.Fatalf("json: expected exit %d (%s), got %d (stdout=%q)", tc.wantCode.Int(), tc.wantCode.String(), code, out)
			}
			// Every command (including `scan --fail --json`) must emit exactly one JSON envelope.
			dec := json.NewDecoder(strings.NewReader(out))
			var env ui.JSONEnvelope
			var decoded int
			for dec.More() {
				var cur ui.JSONEnvelope
				if err := dec.Decode(&cur); err != nil {
					t.Fatalf("json decode failed: %v\nraw:\n%s", err, out)
				}
				env = cur
				decoded++
			}
			if decoded != 1 {
				t.Fatalf("expected exactly 1 JSON envelope in stdout, got %d:\n%s", decoded, out)
			}
			if env.Schema != ui.JSONSchemaName {
				t.Errorf("expected schema %q, got %q", ui.JSONSchemaName, env.Schema)
			}
			wantCmd := "aggo"
			if tc.wantCode == exitcode.Policy {
				wantCmd = "scan"
			}
			if env.Command != wantCmd {
				t.Errorf("expected command %q, got %q", wantCmd, env.Command)
			}
			if env.OK {
				t.Errorf("expected ok=false, got true")
			}
			if env.ExitCode != tc.wantCode.Int() {
				t.Errorf("expected exit_code=%d, got %d", tc.wantCode.Int(), env.ExitCode)
			}
			if env.Category != tc.wantCode.String() {
				t.Errorf("expected category=%q, got %q", tc.wantCode.String(), env.Category)
			}
			if strings.TrimSpace(env.Error) == "" {
				t.Errorf("expected non-empty error field in JSON envelope: %+v", env)
			}
		})
	}
}
