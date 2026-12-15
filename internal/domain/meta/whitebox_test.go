package meta

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestSignAndSignWithKey_NegativeAndDefaults(t *testing.T) {
	t.Setenv("AGIT_HOME", t.TempDir())

	if err := Sign(nil); err == nil {
		t.Fatal("Sign(nil) expected error")
	}

	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}

	if err := SignWithKey(nil, priv); err == nil {
		t.Fatal("SignWithKey(nil, priv) expected error")
	}
	if err := SignWithKey(&SessionMeta{}, ed25519.PrivateKey("too-short")); err == nil {
		t.Fatal("SignWithKey with short key expected error")
	}

	m := &SessionMeta{SessionID: "s1", Runtime: "omp"}
	if err := SignWithKey(m, priv); err != nil {
		t.Fatalf("SignWithKey: %v", err)
	}
	if m.Version != CurrentVersion {
		t.Fatalf("Version = %d, want %d", m.Version, CurrentVersion)
	}
	ok, err := Verify(m)
	if err != nil || !ok {
		t.Fatalf("Verify = (%v, %v), want (true, nil)", ok, err)
	}
}

func TestVerify_NegativeCases(t *testing.T) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	valid := &SessionMeta{SessionID: "s1", Runtime: "omp"}
	if err := SignWithKey(valid, priv); err != nil {
		t.Fatalf("SignWithKey: %v", err)
	}

	if _, err := Verify(nil); err == nil {
		t.Error("Verify(nil) expected error")
	}

	tests := []struct {
		name   string
		mutate func(*SessionMeta)
	}{
		{"missing public_key", func(m *SessionMeta) { m.PublicKey = "   " }},
		{"missing signature", func(m *SessionMeta) { m.Signature = "" }},
		{"bad base64 public_key", func(m *SessionMeta) { m.PublicKey = "!!!not-base64!!!" }},
		{"wrong len public_key", func(m *SessionMeta) { m.PublicKey = base64.StdEncoding.EncodeToString([]byte("short")) }},
		{"bad base64 signature", func(m *SessionMeta) { m.Signature = "!!!not-base64!!!" }},
		{"wrong len signature", func(m *SessionMeta) { m.Signature = base64.StdEncoding.EncodeToString([]byte("short")) }},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cp := *valid
			tc.mutate(&cp)
			ok, err := Verify(&cp)
			if err == nil || ok {
				t.Errorf("Verify(%s) = (%v, %v), want (false, error)", tc.name, ok, err)
			}
		})
	}
}

func TestParsePrivateKey_FormatsAndErrors(t *testing.T) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}

	// Empty / whitespace.
	if _, err := parsePrivateKey(nil); err == nil {
		t.Error("parsePrivateKey(nil) expected error")
	}
	if _, err := parsePrivateKey([]byte("   \n\t  ")); err == nil {
		t.Error("parsePrivateKey(whitespace) expected error")
	}

	// Invalid hex and invalid base64.
	if _, err := parsePrivateKey([]byte("not-hex-and-not-base64!!!")); err == nil {
		t.Error("parsePrivateKey(garbage) expected error")
	}

	// Wrong length (16 bytes) in hex and base64.
	short := make([]byte, 16)
	if _, err := parsePrivateKey([]byte(hex.EncodeToString(short))); err == nil {
		t.Error("parsePrivateKey(16-byte hex) expected error")
	}
	if _, err := parsePrivateKey([]byte(base64.StdEncoding.EncodeToString(short))); err == nil {
		t.Error("parsePrivateKey(16-byte base64) expected error")
	}

	// Valid 32-byte hex seed.
	kHexSeed, err := parsePrivateKey([]byte(hex.EncodeToString(priv.Seed())))
	if err != nil || !kHexSeed.Equal(priv) {
		t.Fatalf("parsePrivateKey(hex seed) = (%v, %v)", kHexSeed != nil, err)
	}

	// Valid 64-byte full hex private key.
	kHexFull, err := parsePrivateKey([]byte(hex.EncodeToString(priv)))
	if err != nil || !kHexFull.Equal(priv) {
		t.Fatalf("parsePrivateKey(hex full) = (%v, %v)", kHexFull != nil, err)
	}

	// Valid 32-byte base64 seed (fallback path).
	kB64Seed, err := parsePrivateKey([]byte(base64.StdEncoding.EncodeToString(priv.Seed())))
	if err != nil || !kB64Seed.Equal(priv) {
		t.Fatalf("parsePrivateKey(base64 seed) = (%v, %v)", kB64Seed != nil, err)
	}

	// Valid 64-byte base64 full private key (fallback path).
	kB64Full, err := parsePrivateKey([]byte(base64.StdEncoding.EncodeToString(priv)))
	if err != nil || !kB64Full.Equal(priv) {
		t.Fatalf("parsePrivateKey(base64 full) = (%v, %v)", kB64Full != nil, err)
	}
}

func TestLoadOrGenerateKeyAt_ReadErrorAndBase64File(t *testing.T) {
	dir := t.TempDir()

	// Path is a directory -> ReadFile error (!ErrNotExist).
	if _, err := LoadOrGenerateKeyAt(dir); err == nil {
		t.Fatal("LoadOrGenerateKeyAt(dir) expected error")
	}

	// Pre-populate file with base64-encoded 64-byte private key.
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	keyPath := filepath.Join(dir, "custom.key")
	if err := os.WriteFile(keyPath, []byte(base64.StdEncoding.EncodeToString(priv)+"\n"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	loaded, err := LoadOrGenerateKeyAt(keyPath)
	if err != nil || !loaded.Equal(priv) {
		t.Fatalf("LoadOrGenerateKeyAt(base64 file) = (%v, %v)", loaded != nil, err)
	}
}
