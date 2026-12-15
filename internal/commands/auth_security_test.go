package commands

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CeChat/agit-go/internal/exitcode"
	"github.com/CeChat/agit-go/internal/infra"
)

func TestAuthSecurity_LoginLogoutWhoami(t *testing.T) {
	setupCmdTestEnv(t)

	var (
		authMeStatus     = http.StatusOK
		deviceCodeStatus = http.StatusOK
		deviceTokStatus  = http.StatusOK
		seenAuthHeader   string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/auth/me":
			seenAuthHeader = r.Header.Get("Authorization")
			if authMeStatus != http.StatusOK {
				http.Error(w, `{"error":"unauthorized"}`, authMeStatus)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]string{
				"id":       "u_123",
				"username": "alice",
				"email":    "alice@example.test",
			})
		case "/api/auth/device/code":
			if deviceCodeStatus != http.StatusOK {
				http.Error(w, `{"error":"server error"}`, deviceCodeStatus)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"device_code":      "dev-code-xyz",
				"user_code":        "ABCD-1234",
				"verification_uri": "https://hub.example.test/device",
				"interval":         1,
				"expires_in":       300,
			})
		case "/api/auth/device/token":
			if deviceTokStatus != http.StatusOK {
				http.Error(w, `{"error":"access_denied"}`, deviceTokStatus)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "oauth_" + "tok_device_999",
				"username":     "bob",
				"email":        "bob@example.test",
				"expires_in":   3600,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	t.Setenv("AGIT_HUB_URL", srv.URL)

	// 1. whoami with no stored credentials -> Auth (5)
	_, _, err := runRootCmd(t, "", "whoami")
	requireExitCode(t, err, exitcode.Auth)

	// 2. login --token direct save
	directTok := "pat_" + "direct_token_12345"
	out, _, err := runRootCmd(t, "", "login", "--token", directTok, "--user", "alice", "--hub", srv.URL)
	if err != nil {
		t.Fatalf("login --token failed: %v", err)
	}
	if !strings.Contains(out, "Signed in to "+srv.URL) {
		t.Fatalf("unexpected login output: %q", out)
	}

	// 3. whoami (local credential, plain & JSON)
	out, _, err = runRootCmd(t, "", "whoami")
	if err != nil || !strings.Contains(out, "alice @ "+srv.URL) {
		t.Fatalf("whoami local failed: err=%v out=%q", err, out)
	}
	out, _, err = runRootCmd(t, "", "whoami", "--json")
	if err != nil || !strings.Contains(out, `"username": "alice"`) {
		t.Fatalf("whoami --json failed: err=%v out=%q", err, out)
	}

	// 4. whoami --check against mock Hub (200 OK)
	out, _, err = runRootCmd(t, "", "whoami", "--check")
	if err != nil {
		t.Fatalf("whoami --check failed: %v", err)
	}
	if !strings.Contains(out, "alice (alice@example.test)") {
		t.Fatalf("unexpected whoami --check output: %q", out)
	}
	if seenAuthHeader != "Bearer "+directTok {
		t.Fatalf("expected Bearer header, got %q", seenAuthHeader)
	}

	// 5. whoami --check when Hub rejects token (401 -> Auth=5)
	authMeStatus = http.StatusUnauthorized
	_, _, err = runRootCmd(t, "", "whoami", "--check")
	requireExitCode(t, err, exitcode.Auth)
	authMeStatus = http.StatusOK

	// 6. login --token without --user -> whoami prints "(token)"
	if _, _, err := runRootCmd(t, "", "login", "--token", directTok); err != nil {
		t.Fatalf("login --token no user: %v", err)
	}
	out, _, err = runRootCmd(t, "", "whoami")
	if err != nil || !strings.Contains(out, "(token) @ "+srv.URL) {
		t.Fatalf("expected (token) fallback, err=%v out=%q", err, out)
	}

	// 7. login OAuth device flow (StartDeviceLogin + PollDeviceLogin)
	out, _, err = runRootCmd(t, "", "login")
	if err != nil {
		t.Fatalf("device login failed: %v", err)
	}
	if !strings.Contains(out, "https://hub.example.test/device") ||
		!strings.Contains(out, "ABCD-1234") ||
		!strings.Contains(out, "Signed in to "+srv.URL+" as bob") {
		t.Fatalf("unexpected device login output:\n%s", out)
	}
	cred, err := infra.GetCredential(srv.URL)
	if err != nil || cred == nil || cred.Username != "bob" {
		t.Fatalf("expected saved bob credential, got cred=%+v err=%v", cred, err)
	}

	// 8. Device login error paths: StartDeviceLogin failure -> Network (6), PollDeviceLogin failure -> Auth (5)
	deviceCodeStatus = http.StatusInternalServerError
	_, _, err = runRootCmd(t, "", "login")
	requireExitCode(t, err, exitcode.Network)
	deviceCodeStatus = http.StatusOK

	deviceTokStatus = http.StatusForbidden
	_, _, err = runRootCmd(t, "", "login")
	requireExitCode(t, err, exitcode.Auth)
	deviceTokStatus = http.StatusOK

	// 9. logout removes credential -> subsequent whoami returns Auth (5)
	out, _, err = runRootCmd(t, "", "logout")
	if err != nil || !strings.Contains(out, "Signed out of "+srv.URL) {
		t.Fatalf("logout failed: err=%v out=%q", err, out)
	}
	_, _, err = runRootCmd(t, "", "whoami")
	requireExitCode(t, err, exitcode.Auth)
}

func TestAuthSecurity_Config(t *testing.T) {
	setupCmdTestEnv(t)

	// 1. Default list
	out, _, err := runRootCmd(t, "", "config")
	if err != nil {
		t.Fatalf("config list failed: %v", err)
	}
	if !strings.Contains(out, "hub.url =") || !strings.Contains(out, "auto_push = false") {
		t.Fatalf("unexpected default config output:\n%s", out)
	}

	// 2. Set & get built-in keys
	if out, _, err = runRootCmd(t, "", "config", "hub.url", "https://custom.hub.test"); err != nil || !strings.Contains(out, "hub.url = https://custom.hub.test") {
		t.Fatalf("set hub.url failed: err=%v out=%q", err, out)
	}
	if out, _, err = runRootCmd(t, "", "config", "hub.url"); err != nil || strings.TrimSpace(out) != "https://custom.hub.test" {
		t.Fatalf("get hub.url failed: err=%v out=%q", err, out)
	}

	if _, _, err := runRootCmd(t, "", "config", "default.runtime", "claude-code"); err != nil {
		t.Fatalf("set default.runtime: %v", err)
	}
	if out, _, err := runRootCmd(t, "", "config", "default.runtime"); err != nil || strings.TrimSpace(out) != "claude-code" {
		t.Fatalf("get default.runtime: err=%v out=%q", err, out)
	}

	if _, _, err := runRootCmd(t, "", "config", "default.repo", "alice/demo"); err != nil {
		t.Fatalf("set default.repo: %v", err)
	}
	if out, _, err := runRootCmd(t, "", "config", "default.repo"); err != nil || strings.TrimSpace(out) != "alice/demo" {
		t.Fatalf("get default.repo: err=%v out=%q", err, out)
	}

	// 3. auto_push true/false variants + invalid -> Usage (2)
	for _, truthy := range []string{"true", "1", "yes", "on"} {
		if _, _, err := runRootCmd(t, "", "config", "auto_push", truthy); err != nil {
			t.Fatalf("set auto_push=%s failed: %v", truthy, err)
		}
		if out, _, err := runRootCmd(t, "", "config", "auto_push"); err != nil || strings.TrimSpace(out) != "true" {
			t.Fatalf("expected auto_push=true after %q, got %q (err=%v)", truthy, out, err)
		}
	}
	for _, falsy := range []string{"false", "0", "no", "off"} {
		if _, _, err := runRootCmd(t, "", "config", "auto_push", falsy); err != nil {
			t.Fatalf("set auto_push=%s failed: %v", falsy, err)
		}
		if out, _, err := runRootCmd(t, "", "config", "auto_push"); err != nil || strings.TrimSpace(out) != "false" {
			t.Fatalf("expected auto_push=false after %q, got %q (err=%v)", falsy, out, err)
		}
	}
	_, _, err = runRootCmd(t, "", "config", "auto_push", "sometimes")
	requireExitCode(t, err, exitcode.Usage)

	// 4. Custom extra key
	if _, _, err := runRootCmd(t, "", "config", "ui.theme", "nord"); err != nil {
		t.Fatalf("set custom key: %v", err)
	}
	if out, _, err := runRootCmd(t, "", "config", "ui.theme"); err != nil || strings.TrimSpace(out) != "nord" {
		t.Fatalf("get custom key: err=%v out=%q", err, out)
	}
	if out, _, err := runRootCmd(t, "", "config", "missing.key"); err != nil || strings.TrimSpace(out) != "" {
		t.Fatalf("get missing key: err=%v out=%q", err, out)
	}

	// 5. List displays all configured keys
	out, _, err = runRootCmd(t, "", "config")
	if err != nil {
		t.Fatalf("config list: %v", err)
	}
	for _, want := range []string{"default.runtime = claude-code", "default.repo = alice/demo", "ui.theme = nord"} {
		if !strings.Contains(out, want) {
			t.Errorf("expected %q in config list, got:\n%s", want, out)
		}
	}
}

func TestAuthSecurity_ScanAndSecretsVault(t *testing.T) {
	home, _, workDir := setupCmdTestEnv(t)

	// 1. Clean session -> scan --fail passes
	cleanPath := filepath.Join(home, "sessions", "clean.jsonl")
	writeOMPTestFile(t, cleanPath, "sess-clean", workDir, [][2]string{
		{"How do I format Go code?", "Run gofmt -w ."},
	})
	if _, _, err := runRootCmd(t, "", "import", "--from", "omp", "--path", cleanPath, "--onto", "acme/clean@main"); err != nil {
		t.Fatalf("import clean: %v", err)
	}
	out, _, err := runRootCmd(t, "", "scan", "acme/clean@main", "--fail")
	if err != nil {
		t.Fatalf("clean scan --fail failed: %v", err)
	}
	if !strings.Contains(out, "No secrets detected.") {
		t.Fatalf("expected clean message, got %q", out)
	}

	// 2. Session with synthetic concatenated secret -> scan --fail returns Policy (7)
	dirtyPath := filepath.Join(home, "sessions", "dirty.jsonl")
	syntheticSecret := "sk_" + "live_" + "1234567890abcdef1234567890"
	writeOMPTestFile(t, dirtyPath, "sess-dirty", workDir, [][2]string{
		{"Use key " + syntheticSecret + " for billing", "Please rotate that key immediately."},
	})
	if _, _, err := runRootCmd(t, "", "import", "--from", "omp", "--path", dirtyPath, "--onto", "acme/dirty@main"); err != nil {
		t.Fatalf("import dirty: %v", err)
	}

	// Without --fail: prints table and exits nil
	out, _, err = runRootCmd(t, "", "scan", "acme/dirty@main")
	if err != nil {
		t.Fatalf("scan without --fail returned error: %v", err)
	}
	if !strings.Contains(out, "RULE") || !strings.Contains(out, "SEVERITY") {
		t.Fatalf("expected findings table, got:\n%s", out)
	}

	// With --fail: returns exitcode.Policy (7)
	_, _, err = runRootCmd(t, "", "scan", "acme/dirty@main", "--fail")
	requireExitCode(t, err, exitcode.Policy)

	// With --fail --json: returns exitcode.Policy (7) and JSON output
	out, _, err = runRootCmd(t, "", "scan", "acme/dirty@main", "--fail", "--json")
	requireExitCode(t, err, exitcode.Policy)
	if !strings.Contains(out, `"findings"`) {
		t.Fatalf("expected findings in JSON output:\n%s", out)
	}

	// 3. Secrets vault: empty list -> add -> list (value hidden) -> scan detects custom secret -> remove
	out, _, err = runRootCmd(t, "", "secrets", "list")
	if err != nil || !strings.Contains(out, "Vault is empty.") {
		t.Fatalf("empty vault list failed: err=%v out=%q", err, out)
	}

	customSecretVal := "corp_" + "internal_" + "passphrase_9876"
	out, _, err = runRootCmd(t, "", "secrets", "add", "corp_pass", customSecretVal)
	if err != nil || !strings.Contains(out, `Added secret "corp_pass"`) {
		t.Fatalf("secrets add failed: err=%v out=%q", err, out)
	}

	out, _, err = runRootCmd(t, "", "secrets", "list")
	if err != nil {
		t.Fatalf("secrets list failed: %v", err)
	}
	if !strings.Contains(out, "corp_pass") {
		t.Fatalf("expected label corp_pass in vault list, got:\n%s", out)
	}
	if strings.Contains(out, customSecretVal) {
		t.Fatalf("vault list must not leak raw secret value:\n%s", out)
	}

	// Session containing custom low-entropy secret is caught by scan --fail
	customPath := filepath.Join(home, "sessions", "custom.jsonl")
	writeOMPTestFile(t, customPath, "sess-custom", workDir, [][2]string{
		{"The passphrase is " + customSecretVal, "Understood."},
	})
	if _, _, err := runRootCmd(t, "", "import", "--from", "omp", "--path", customPath, "--onto", "acme/custom@main"); err != nil {
		t.Fatalf("import custom: %v", err)
	}
	_, _, err = runRootCmd(t, "", "scan", "acme/custom@main", "--fail")
	requireExitCode(t, err, exitcode.Policy)

	// Remove existing secret
	out, _, err = runRootCmd(t, "", "secrets", "remove", "corp_pass")
	if err != nil || !strings.Contains(out, `Removed secret "corp_pass"`) {
		t.Fatalf("secrets remove failed: err=%v out=%q", err, out)
	}
	// Remove already-removed secret
	out, _, err = runRootCmd(t, "", "secrets", "remove", "corp_pass")
	if err != nil || !strings.Contains(out, `Secret "corp_pass" not found`) {
		t.Fatalf("secrets remove missing failed: err=%v out=%q", err, out)
	}
}

func TestAuthSecurity_PrivacyModesAndShare(t *testing.T) {
	home, _, workDir := setupCmdTestEnv(t)

	dirtyPath := filepath.Join(home, "sessions", "priv.jsonl")
	syntheticAWS := "AKIA" + "IOSFODNN7EXAMPLE"
	writeOMPTestFile(t, dirtyPath, "sess-priv", workDir, [][2]string{
		{"Check AWS key " + syntheticAWS, "Got it."},
	})
	if _, _, err := runRootCmd(t, "", "import", "--from", "omp", "--path", dirtyPath, "--onto", "acme/priv@main"); err != nil {
		t.Fatalf("import priv: %v", err)
	}

	// Valid privacy modes: public, private, strict
	for _, mode := range []string{"public", "private", "strict"} {
		out, _, err := runRootCmd(t, "", "privacy", "acme/priv@main", "--mode", mode)
		if err != nil {
			t.Fatalf("privacy --mode %s failed: %v", mode, err)
		}
		if !strings.Contains(out, "Policy ("+mode+"):") {
			t.Fatalf("unexpected privacy output for %s: %q", mode, out)
		}
		outJSON, _, err := runRootCmd(t, "", "privacy", "acme/priv@main", "--mode", mode, "--json")
		if err != nil || !strings.Contains(outJSON, `"command": "privacy"`) {
			t.Fatalf("privacy --mode %s --json failed: err=%v out=%q", mode, err, outJSON)
		}
	}

	// Invalid privacy mode -> Usage (2)
	_, _, err := runRootCmd(t, "", "privacy", "acme/priv@main", "--mode", "ultra-secret")
	requireExitCode(t, err, exitcode.Usage)

	// Share plain output with -o
	envFile := filepath.Join(home, "envelope.json")
	out, _, err := runRootCmd(t, "", "share", "acme/priv@main", "-o", envFile)
	if err != nil {
		t.Fatalf("share plain failed: %v", err)
	}
	if !strings.Contains(out, "Encrypted acme/priv@main") || !strings.Contains(out, "Key fragment: #") || !strings.Contains(out, envFile) {
		t.Fatalf("unexpected share output:\n%s", out)
	}
	if _, err := os.Stat(envFile); err != nil {
		t.Fatalf("expected envelope file at %s: %v", envFile, err)
	}
}

func TestAuthSecurity_LoginJSONRedactsTokens(t *testing.T) {
	setupCmdTestEnv(t)

	deviceTok := "oauth_" + "secret_access_999"
	deviceRefresh := "oauth_" + "secret_refresh_888"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/auth/device/code":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"device_code":      "dev-1",
				"user_code":        "CODE-1",
				"verification_uri": "https://hub.example/device",
				"interval":         1,
				"expires_in":       60,
			})
		case "/api/auth/device/token":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  deviceTok,
				"refresh_token": deviceRefresh,
				"username":      "alice",
				"email":         "alice@example.test",
				"expires_in":    3600,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	t.Setenv("AGIT_HUB_URL", srv.URL)

	// --token --json must not leak token
	pat := "pat_" + "secret_direct_777"
	out, _, err := runRootCmd(t, "", "login", "--token", pat, "--user", "alice", "--hub", srv.URL, "--json")
	if err != nil {
		t.Fatalf("login --token --json failed: %v", err)
	}
	if strings.Contains(out, pat) || strings.Contains(out, "access_token") || strings.Contains(out, "refresh_token") {
		t.Fatalf("login --token --json leaked token:\n%s", out)
	}
	if !strings.Contains(out, `"username": "alice"`) || !strings.Contains(out, `"hub":`) {
		t.Fatalf("login --token --json missing expected DTO fields:\n%s", out)
	}

	// device login --json must not leak access_token or refresh_token
	out, _, err = runRootCmd(t, "", "login", "--json")
	if err != nil {
		t.Fatalf("device login --json failed: %v", err)
	}
	if strings.Contains(out, deviceTok) || strings.Contains(out, deviceRefresh) || strings.Contains(out, "access_token") || strings.Contains(out, "refresh_token") {
		t.Fatalf("device login --json leaked token:\n%s", out)
	}
	if !strings.Contains(out, `"email": "alice@example.test"`) || !strings.Contains(out, `"expires_at"`) {
		t.Fatalf("device login --json missing expected DTO fields:\n%s", out)
	}
}
