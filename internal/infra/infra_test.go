package infra

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestConfigAndCredentialsRoundTrip(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("AGIT_HOME", tmp)
	t.Setenv("AGIT_TOKEN", "")

	home, err := AgitHome()
	if err != nil {
		t.Fatalf("AgitHome failed: %v", err)
	}
	if home != tmp {
		t.Fatalf("expected %s, got %s", tmp, home)
	}

	// Absent config returns empty defaults.
	emptyCfg, err := LoadConfig()
	if err != nil || emptyCfg.HubURL != "" {
		t.Fatalf("LoadConfig absent failed: cfg=%+v err=%v", emptyCfg, err)
	}

	cfg := &Config{
		HubURL:         "https://hub.example.test",
		DefaultRuntime: "omp",
		AutoPush:       true,
	}
	if err := SaveConfig(cfg); err != nil {
		t.Fatalf("SaveConfig failed: %v", err)
	}
	loaded, err := LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}
	if loaded.DefaultRuntime != "omp" || !loaded.AutoPush {
		t.Fatalf("unexpected loaded config: %+v", loaded)
	}

	exp := time.Now().Add(time.Hour).UTC()
	if err := SaveCredential(&Credential{
		Hub:         "https://hub.example.test/",
		AccessToken: "tok_abc123",
		Username:    "cechat",
		ExpiresAt:   &exp,
	}); err != nil {
		t.Fatalf("SaveCredential failed: %v", err)
	}
	cred, err := GetCredential("https://hub.example.test")
	if err != nil || cred == nil {
		t.Fatalf("GetCredential failed: %v, cred=%v", err, cred)
	}
	if cred.AccessToken != "tok_abc123" || cred.Username != "cechat" {
		t.Fatalf("unexpected credential: %+v", cred)
	}
	if cred.IsExpired(time.Now()) {
		t.Fatalf("expected credential to be valid")
	}
	if err := DeleteCredential("https://hub.example.test"); err != nil {
		t.Fatalf("DeleteCredential failed: %v", err)
	}
	cred, err = GetCredential("https://hub.example.test")
	if err != nil || cred != nil {
		t.Fatalf("expected deleted credential, got %+v, err=%v", cred, err)
	}
}

func TestPathsAndHomeFallback(t *testing.T) {
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	t.Setenv("AGIT_HOME", "")

	uh, err := UserHome()
	if err != nil || uh != fakeHome {
		t.Fatalf("UserHome() = (%q, %v), want (%q, nil)", uh, err, fakeHome)
	}

	// AgitHome falls back to ~/.agit when AGIT_HOME is empty.
	ah, err := AgitHome()
	wantAgitHome := filepath.Join(fakeHome, ".agit")
	if err != nil || ah != wantAgitHome {
		t.Fatalf("AgitHome() = (%q, %v), want (%q, nil)", ah, err, wantAgitHome)
	}

	if got, err := StoreRoot(); err != nil || got != filepath.Join(wantAgitHome, "store") {
		t.Fatalf("StoreRoot() = (%q, %v)", got, err)
	}
	if got, err := ReposDir(); err != nil || got != filepath.Join(wantAgitHome, "repos") {
		t.Fatalf("ReposDir() = (%q, %v)", got, err)
	}
	if got, err := RepoDir("alice", "demo"); err != nil || got != filepath.Join(wantAgitHome, "repos", "alice", "demo") {
		t.Fatalf("RepoDir(alice, demo) = (%q, %v)", got, err)
	}
	if got, err := KeysDir(); err != nil || got != filepath.Join(wantAgitHome, "keys") {
		t.Fatalf("KeysDir() = (%q, %v)", got, err)
	}

	// Invalid RepoDir coordinates.
	for _, pair := range [][2]string{{"", "demo"}, {"alice", ""}, {"a/b", "demo"}, {"alice", "d\\e"}} {
		if _, err := RepoDir(pair[0], pair[1]); err == nil {
			t.Errorf("RepoDir(%q, %q) expected error, got nil", pair[0], pair[1])
		}
	}
}

func TestHubURLPrecedenceAndCorruptConfig(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("AGIT_HOME", tmp)
	t.Setenv("AGIT_HUB_URL", "")

	// 1. DefaultHubURL when neither env nor config.json sets it.
	if got := HubURL(); got != DefaultHubURL {
		t.Fatalf("HubURL() default = %q, want %q", got, DefaultHubURL)
	}

	// 2. config.json overrides DefaultHubURL (and trims trailing slash).
	if err := SaveConfig(&Config{HubURL: "https://custom.hub.local///"}); err != nil {
		t.Fatalf("SaveConfig failed: %v", err)
	}
	if got := HubURL(); got != "https://custom.hub.local" {
		t.Fatalf("HubURL() from config = %q, want https://custom.hub.local", got)
	}

	// 3. AGIT_HUB_URL overrides config.json.
	t.Setenv("AGIT_HUB_URL", "https://env.hub.local/")
	if got := HubURL(); got != "https://env.hub.local" {
		t.Fatalf("HubURL() from env = %q, want https://env.hub.local", got)
	}

	// Corrupt config.json -> LoadConfig returns error; HubURL falls back to DefaultHubURL.
	t.Setenv("AGIT_HUB_URL", "")
	cfgPath, err := ConfigPath()
	if err != nil {
		t.Fatalf("ConfigPath failed: %v", err)
	}
	if err := os.WriteFile(cfgPath, []byte(`{corrupt json`), 0o600); err != nil {
		t.Fatalf("write corrupt config: %v", err)
	}
	if _, err := LoadConfig(); err == nil || !strings.Contains(err.Error(), "invalid config.json") {
		t.Fatalf("expected invalid config.json error, got %v", err)
	}
	if got := HubURL(); got != DefaultHubURL {
		t.Fatalf("HubURL() with corrupt config = %q, want %q", got, DefaultHubURL)
	}
}

func TestCredentialsEdgeCases(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("AGIT_HOME", tmp)

	// IsExpired edge cases.
	now := time.Now().UTC()
	past := now.Add(-time.Minute)
	future := now.Add(time.Minute)

	var nilCred *Credential
	if nilCred.IsExpired(now) {
		t.Fatal("nil Credential.IsExpired should be false")
	}
	if (&Credential{ExpiresAt: nil}).IsExpired(now) {
		t.Fatal("Credential with nil ExpiresAt should not be expired")
	}
	if !(&Credential{ExpiresAt: &past}).IsExpired(now) {
		t.Fatal("Credential with past ExpiresAt should be expired")
	}
	if (&Credential{ExpiresAt: &future}).IsExpired(now) {
		t.Fatal("Credential with future ExpiresAt should not be expired")
	}

	// SaveCredential validation.
	if err := SaveCredential(nil); err == nil {
		t.Fatal("expected error for SaveCredential(nil)")
	}
	if err := SaveCredential(&Credential{Hub: "   "}); err == nil {
		t.Fatal("expected error for SaveCredential with empty hub")
	}

	// GetCredential with AGIT_TOKEN and AGIT_USER.
	t.Setenv("AGIT_TOKEN", "env-secret-token")
	t.Setenv("AGIT_USER", "env-alice")
	cred, err := GetCredential("https://Hub.Example.COM/")
	if err != nil || cred == nil {
		t.Fatalf("GetCredential(env) failed: cred=%+v err=%v", cred, err)
	}
	if cred.Hub != "https://hub.example.com" || cred.AccessToken != "env-secret-token" || cred.Username != "env-alice" {
		t.Fatalf("unexpected env credential: %+v", cred)
	}

	// Corrupt credentials.json -> LoadCredentials error.
	t.Setenv("AGIT_TOKEN", "")
	credPath, err := CredentialsPath()
	if err != nil {
		t.Fatalf("CredentialsPath failed: %v", err)
	}
	if err := os.WriteFile(credPath, []byte(`{not json`), 0o600); err != nil {
		t.Fatalf("write corrupt credentials: %v", err)
	}
	if _, err := LoadCredentials(); err == nil || !strings.Contains(err.Error(), "invalid credentials.json") {
		t.Fatalf("expected invalid credentials.json error, got %v", err)
	}

	// credentials.json with null hubs initializes empty map.
	if err := os.WriteFile(credPath, []byte(`{"hubs":null}`), 0o600); err != nil {
		t.Fatalf("write null hubs credentials: %v", err)
	}
	store, err := LoadCredentials()
	if err != nil || store.Hubs == nil {
		t.Fatalf("expected non-nil Hubs map, got store=%+v err=%v", store, err)
	}
}

func TestFileLock(t *testing.T) {
	// Release on nil lock is safe.
	var nilLock *FileLock
	if err := nilLock.Release(); err != nil {
		t.Fatalf("nilLock.Release() returned error: %v", err)
	}

	lockPath := filepath.Join(t.TempDir(), "store.lock")
	l1, err := AcquireFileLock(lockPath, time.Second)
	if err != nil {
		t.Fatalf("first lock failed: %v", err)
	}
	if _, err := AcquireFileLock(lockPath, 60*time.Millisecond); err == nil {
		t.Fatalf("expected second lock to time out")
	}
	if err := l1.Release(); err != nil {
		t.Fatalf("release failed: %v", err)
	}
	// Release on already-deleted lock file is safe.
	if err := l1.Release(); err != nil {
		t.Fatalf("second release on deleted lock failed: %v", err)
	}

	l2, err := AcquireFileLock(lockPath, time.Second)
	if err != nil {
		t.Fatalf("re-acquire after release failed: %v", err)
	}
	// Externally remove lock file before Release.
	_ = os.Remove(lockPath)
	if err := l2.Release(); err != nil {
		t.Fatalf("release after external delete failed: %v", err)
	}
}

func TestRunGitVersionAndEdgeCases(t *testing.T) {
	res, err := RunGit(context.Background(), "", nil, "--version")
	if err != nil {
		t.Fatalf("RunGit --version failed: %v", err)
	}
	if res.Stdout == "" {
		t.Fatalf("expected git version output")
	}

	// Non-zero exit code with dir and env passed through.
	tmpDir := t.TempDir()
	fakeGit := filepath.Join(tmpDir, "fake-git.sh")
	script := "#!/bin/sh\nprintf 'cwd=%s custom=%s\\n' \"$PWD\" \"$AGIT_CUSTOM_VAR\"\nprintf 'fatal: bad ref\\n' >&2\nexit 128\n"
	if err := os.WriteFile(fakeGit, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake git: %v", err)
	}
	t.Setenv("AGIT_GIT_BIN", fakeGit)

	res, err = RunGit(context.Background(), tmpDir, []string{"AGIT_CUSTOM_VAR=hello123"}, "rev-parse", "badref")
	if err == nil {
		t.Fatal("expected error for non-zero exit code")
	}
	if res == nil || res.ExitCode != 128 {
		t.Fatalf("expected ExitCode 128, got res=%+v", res)
	}
	if !strings.Contains(res.Stdout, "custom=hello123") || !strings.Contains(res.Stderr, "fatal: bad ref") {
		t.Fatalf("unexpected stdout/stderr: stdout=%q stderr=%q", res.Stdout, res.Stderr)
	}
	if !strings.Contains(err.Error(), "exit 128") {
		t.Fatalf("expected exit 128 in error, got %v", err)
	}

	// Missing binary (AGIT_GIT_BIN pointing to nonexistent executable).
	t.Setenv("AGIT_GIT_BIN", filepath.Join(tmpDir, "does-not-exist-git"))
	if _, err := RunGit(context.Background(), "", nil, "status"); err == nil {
		t.Fatal("expected error for missing AGIT_GIT_BIN binary")
	}

	// Missing git in PATH when AGIT_GIT_BIN is unset.
	t.Setenv("AGIT_GIT_BIN", "")
	t.Setenv("PATH", t.TempDir())
	if _, err := RunGit(context.Background(), "", nil, "status"); err == nil || !strings.Contains(err.Error(), "git not found in PATH") {
		t.Fatalf("expected git not found in PATH error, got %v", err)
	}
}

func TestRepoDirTraversalAndControlCharHardening(t *testing.T) {
	t.Setenv("AGIT_HOME", t.TempDir())
	bad := [][2]string{
		{".", "repo"},
		{"..", "repo"},
		{"owner", "."},
		{"owner", ".."},
		{"-owner", "repo"},
		{"owner", "-repo"},
		{"a/b", "repo"},
		{"owner", "a\\b"},
		{"own\x00er", "repo"},
		{"owner", "re\npo"},
		{"owner", "re\x7fpo"},
	}
	for _, tc := range bad {
		if _, err := RepoDir(tc[0], tc[1]); err == nil {
			t.Errorf("RepoDir(%q, %q) = nil, want error", tc[0], tc[1])
		}
	}
}

func TestRunGitWithEnvAndSecretRedaction(t *testing.T) {
	tmp := t.TempDir()
	fakeGit := filepath.Join(tmp, "fake-git.sh")
	script := "#!/bin/sh\nprintf 'fatal: unable to access https://alice:supersecret@hub.example/repo.git with http.extraHeader=Authorization: Bearer tok_stderr_999\n' >&2\nexit 128\n"
	if err := os.WriteFile(fakeGit, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGIT_GIT_BIN", fakeGit)

	res, err := RunGitWithEnv(
		context.Background(),
		"",
		[]string{"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=http.extraHeader", "GIT_CONFIG_VALUE_0=Authorization: Bearer env_tok_123"},
		"-c", "http.extraHeader=Authorization: Bearer argv_tok_456",
		"clone", "https://bob:pass123@hub.example/repo.git",
	)
	if err == nil {
		t.Fatal("expected error from fake git")
	}
	for _, leaked := range []string{"supersecret", "tok_stderr_999", "argv_tok_456", "pass123"} {
		if strings.Contains(err.Error(), leaked) {
			t.Errorf("error leaked %q: %s", leaked, err.Error())
		}
		if res != nil && strings.Contains(res.Stderr, leaked) {
			t.Errorf("res.Stderr leaked %q: %s", leaked, res.Stderr)
		}
	}
}

func TestConcurrentCredentialLocking(t *testing.T) {
	t.Setenv("AGIT_HOME", t.TempDir())
	t.Setenv("AGIT_TOKEN", "")

	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			hub := fmt.Sprintf("https://hub-%d.example", idx)
			if err := SaveCredential(&Credential{Hub: hub, AccessToken: "tok", Username: "u"}); err != nil {
				t.Errorf("SaveCredential(%d): %v", idx, err)
			}
		}(i)
	}
	wg.Wait()
	store, err := LoadCredentials()
	if err != nil {
		t.Fatalf("LoadCredentials: %v", err)
	}
	if len(store.Hubs) != 6 {
		t.Fatalf("expected 6 concurrently saved hubs, got %d", len(store.Hubs))
	}
}
