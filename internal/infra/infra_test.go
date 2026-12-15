package infra

import (
	"context"
	"path/filepath"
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

func TestFileLock(t *testing.T) {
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
	l2, err := AcquireFileLock(lockPath, time.Second)
	if err != nil {
		t.Fatalf("re-acquire after release failed: %v", err)
	}
	_ = l2.Release()
}

func TestRunGitVersion(t *testing.T) {
	res, err := RunGit(context.Background(), "", nil, "--version")
	if err != nil {
		t.Fatalf("RunGit --version failed: %v", err)
	}
	if res.Stdout == "" {
		t.Fatalf("expected git version output")
	}
}
