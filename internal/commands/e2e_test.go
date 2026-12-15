package commands_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CeChat/agit-go/internal/adapter/all"
	"github.com/CeChat/agit-go/internal/adapter/omp"
	"github.com/CeChat/agit-go/internal/commands"
	"github.com/CeChat/agit-go/internal/domain/privacy"
)

func runCLI(t *testing.T, stdin string, args ...string) (string, string, error) {
	t.Helper()
	var out, errOut bytes.Buffer
	app := &commands.App{
		Out:    &out,
		ErrOut: &errOut,
		In:     strings.NewReader(stdin),
	}
	root := commands.NewRootCmd(app)
	root.SetArgs(args)
	err := root.Execute()
	return out.String(), errOut.String(), err
}

func TestE2EOMPLifecycleAndCrossRuntimeResume(t *testing.T) {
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

	// 1. Setup OMP skill & extension hook
	out, _, err := runCLI(t, "", "setup", "--runtime", "omp")
	if err != nil {
		t.Fatalf("setup --runtime omp failed: %v", err)
	}
	if !strings.Contains(out, "omp") {
		t.Fatalf("expected omp in setup output, got:\n%s", out)
	}
	skillPath := filepath.Join(tmpHome, ".omp", "agent", "skills", "agit", "SKILL.md")
	hookPath := filepath.Join(tmpHome, ".omp", "agent", "extensions", "agit-hook.mjs")
	if _, err := os.Stat(skillPath); err != nil {
		t.Fatalf("expected OMP SKILL.md at %s: %v", skillPath, err)
	}
	if _, err := os.Stat(hookPath); err != nil {
		t.Fatalf("expected OMP hook extension at %s: %v", hookPath, err)
	}

	// 2. Create a realistic OMP session file with 256-byte title slot + tree entries
	projDir := filepath.Join(tmpHome, ".omp", "agent", "sessions", omp.CwdSlug(workDir))
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	sessionID := "0195a000-0000-7000-8000-000000000001"
	ompFile := filepath.Join(projDir, "2026-12-14T19-00-00Z_"+sessionID+".jsonl")
	titleSlot := omp.FormatTitleSlot("Fix Go OMP Adapter")
	if len(titleSlot) != 256 {
		t.Fatalf("expected 256-byte title slot, got %d", len(titleSlot))
	}
	ompContent := titleSlot +
		`{"type":"session","version":3,"id":"` + sessionID + `","timestamp":"2026-12-14T19:00:00Z","cwd":"` + workDir + `"}` + "\n" +
		`{"type":"message","id":"m1","parentId":null,"timestamp":"2026-12-14T19:00:01Z","message":{"role":"user","content":[{"type":"text","text":"Help me test AWS key ` + "AKIA" + "IOSFODNN7EXAMPLE" + ` in main.go"}]}}` + "\n" +
		`{"type":"message","id":"m2","parentId":"m1","timestamp":"2026-12-14T19:00:05Z","message":{"role":"assistant","content":[{"type":"text","text":"Sure, I will replace that key with an environment variable."}]}}` + "\n"
	if err := os.WriteFile(ompFile, []byte(ompContent), 0o600); err != nil {
		t.Fatal(err)
	}

	// 3. Init repo
	if _, _, err := runCLI(t, "", "init", "cechat/demo"); err != nil {
		t.Fatalf("init failed: %v", err)
	}

	// 4. Import OMP session
	out, _, err = runCLI(t, "", "import", sessionID, "--from", "omp", "--onto", "cechat/demo@main")
	if err != nil {
		t.Fatalf("import --from omp failed: %v", err)
	}
	if !strings.Contains(out, "Imported "+sessionID) || !strings.Contains(out, "(omp)") {
		t.Fatalf("unexpected import output:\n%s", out)
	}

	// 5. Status, Log, Show, Search
	out, _, err = runCLI(t, "", "status", "cechat/demo")
	if err != nil || !strings.Contains(out, sessionID) {
		t.Fatalf("status failed: err=%v out=%s", err, out)
	}
	out, _, err = runCLI(t, "", "log", "cechat/demo@main")
	if err != nil || !strings.Contains(out, "import omp session") {
		t.Fatalf("log failed: err=%v out=%s", err, out)
	}
	out, _, err = runCLI(t, "", "show", "cechat/demo@main")
	if err != nil || !strings.Contains(out, "replace that key") {
		t.Fatalf("show failed: err=%v out=%s", err, out)
	}
	out, _, err = runCLI(t, "", "search", "runtime:omp", "environment")
	if err != nil || !strings.Contains(out, "cechat/demo@main") {
		t.Fatalf("search failed: err=%v out=%s", err, out)
	}

	// 6. Secret scan detects AWS key
	out, _, err = runCLI(t, "", "scan", "cechat/demo@main", "--json")
	if err != nil {
		t.Fatalf("scan --json failed: %v", err)
	}
	if !strings.Contains(out, "aws") {
		t.Fatalf("expected aws finding in scan output:\n%s", out)
	}

	// 7. Export with redaction strips raw AWS key
	out, _, err = runCLI(t, "", "export", "cechat/demo@main", "--format", "markdown", "--redact")
	if err != nil {
		t.Fatalf("export --redact failed: %v", err)
	}
	if strings.Contains(out, "AKIA" + "IOSFODNN7EXAMPLE") {
		t.Fatalf("expected AWS key to be redacted in export:\n%s", out)
	}

	// 8. Encrypted Share Envelope round-trip
	shareFile := filepath.Join(tmpHome, "share.json")
	out, _, err = runCLI(t, "", "share", "cechat/demo@main", "-o", shareFile, "--json")
	if err != nil {
		t.Fatalf("share failed: %v", err)
	}
	var shareEnv struct {
		Data struct {
			KeyFragment string           `json:"key_fragment"`
			Envelope    privacy.Envelope `json:"envelope"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &shareEnv); err != nil {
		t.Fatalf("parse share JSON: %v", err)
	}
	key, err := privacy.DecodeKeyFragment(shareEnv.Data.KeyFragment)
	if err != nil {
		t.Fatalf("decode key fragment: %v", err)
	}
	decrypted, err := privacy.DecryptEnvelope(&shareEnv.Data.Envelope, key)
	if err != nil {
		t.Fatalf("decrypt share envelope: %v", err)
	}
	if !strings.Contains(string(decrypted), "replace that key") {
		t.Fatalf("unexpected decrypted payload: %s", string(decrypted))
	}

	// 9. Fork branch + Cross-runtime resume: OMP -> Claude Code and OMP -> OMP
	if _, _, err := runCLI(t, "", "fork", "cechat/demo@main", "exp-branch"); err != nil {
		t.Fatalf("fork failed: %v", err)
	}
	out, _, err = runCLI(t, "", "resume", "cechat/demo@exp-branch", "--as", "claude-code")
	if err != nil || !strings.Contains(out, "Installed into claude-code") {
		t.Fatalf("resume --as claude-code failed: err=%v out=%s", err, out)
	}
	out, _, err = runCLI(t, "", "resume", "cechat/demo@exp-branch", "--as", "omp")
	if err != nil || !strings.Contains(out, "omp --session") {
		t.Fatalf("resume --as omp failed: err=%v out=%s", err, out)
	}

	// 10. Doctor & MCP server tool check
	out, _, err = runCLI(t, "", "doctor", "--json")
	if err != nil || !strings.Contains(out, `"omp"`) {
		t.Fatalf("doctor failed: err=%v out=%s", err, out)
	}
	mcpReq := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"agit_status","arguments":{}}}` + "\n"
	out, _, err = runCLI(t, mcpReq, "mcp")
	if err != nil || !strings.Contains(out, sessionID) {
		t.Fatalf("mcp tools/call agit_status failed: err=%v out=%s", err, out)
	}
}
