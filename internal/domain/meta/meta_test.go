package meta

import (
	"os"
	"path/filepath"
	"testing"
)

func TestKeyGenerationSignAndVerify(t *testing.T) {
	agitHome := t.TempDir()
	t.Setenv("AGIT_HOME", agitHome)

	m := &SessionMeta{
		Version:      CurrentVersion,
		SessionID:    "sess-42",
		Runtime:      "omp",
		Cwd:          "/tmp/proj",
		Title:        "Build core domain",
		Author:       "alice",
		Repo:         "alice/agit-go",
		Branch:       "main",
		TurnCount:    3,
		EventCount:   12,
		HeadTurnHash: "abcdef0123456789",
		CreatedAt:    "2026-12-14T10:00:00Z",
		UpdatedAt:    "2026-12-14T10:05:00Z",
	}

	if err := Sign(m); err != nil {
		t.Fatalf("Sign failed: %v", err)
	}
	if m.PublicKey == "" || m.Signature == "" {
		t.Fatalf("expected non-empty PublicKey and Signature")
	}

	// Verify signing key file exists with 0600 permissions.
	keyPath := filepath.Join(agitHome, "keys", "signing.key")
	info, err := os.Stat(keyPath)
	if err != nil {
		t.Fatalf("stat signing.key: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("signing.key perm = %o, want 0600", perm)
	}

	// Reloading key must return the exact same key.
	k1, err := LoadOrGenerateKey()
	if err != nil {
		t.Fatalf("reload key: %v", err)
	}
	k2, err := LoadOrGenerateKey()
	if err != nil {
		t.Fatalf("reload key 2: %v", err)
	}
	if !k1.Equal(k2) {
		t.Fatalf("reloaded keys differ")
	}

	ok, err := Verify(m)
	if err != nil || !ok {
		t.Fatalf("Verify valid meta = (%v, %v), want (true, nil)", ok, err)
	}

	// Tamper with a field; verification must fail.
	tampered := *m
	tampered.Title = "Tampered title"
	ok, err = Verify(&tampered)
	if err != nil {
		t.Fatalf("Verify tampered returned error: %v", err)
	}
	if ok {
		t.Fatalf("Verify tampered meta = true, want false")
	}
}
