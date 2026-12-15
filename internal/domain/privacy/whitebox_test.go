package privacy

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestEnvelope_MalformedAndAADVerification(t *testing.T) {
	key, err := GenerateKey()
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}

	if _, err := KeyID([]byte("short")); !errors.Is(err, ErrInvalidKey) {
		t.Errorf("KeyID(short) = %v, want ErrInvalidKey", err)
	}
	if _, err := EncodeKeyFragment([]byte("short")); !errors.Is(err, ErrInvalidKey) {
		t.Errorf("EncodeKeyFragment(short) = %v, want ErrInvalidKey", err)
	}

	env, err := EncryptEnvelope([]byte("secret-data"), key, []byte("expected-aad"))
	if err != nil {
		t.Fatalf("EncryptEnvelope: %v", err)
	}

	// Nil envelope and wrong key length.
	if _, err := DecryptEnvelope(nil, key); !errors.Is(err, ErrInvalidEnvelope) {
		t.Errorf("DecryptEnvelope(nil) = %v, want ErrInvalidEnvelope", err)
	}
	if _, err := DecryptEnvelope(env, []byte("short")); !errors.Is(err, ErrInvalidKey) {
		t.Errorf("DecryptEnvelope(short key) = %v, want ErrInvalidKey", err)
	}

	// Bad nonce (invalid base64 and wrong length).
	badNonce := *env
	badNonce.Nonce = "!!!invalid!!!"
	if _, err := DecryptEnvelope(&badNonce, key); !errors.Is(err, ErrInvalidEnvelope) {
		t.Errorf("bad base64 nonce = %v, want ErrInvalidEnvelope", err)
	}
	badNonce.Nonce = base64.RawURLEncoding.EncodeToString([]byte("short"))
	if _, err := DecryptEnvelope(&badNonce, key); !errors.Is(err, ErrInvalidEnvelope) {
		t.Errorf("short nonce = %v, want ErrInvalidEnvelope", err)
	}

	// Bad ciphertext (invalid base64 and too short < 16 bytes).
	badCT := *env
	badCT.Ciphertext = "!!!invalid!!!"
	if _, err := DecryptEnvelope(&badCT, key); !errors.Is(err, ErrInvalidEnvelope) {
		t.Errorf("bad base64 ciphertext = %v, want ErrInvalidEnvelope", err)
	}
	badCT.Ciphertext = base64.RawURLEncoding.EncodeToString([]byte("tiny"))
	if _, err := DecryptEnvelope(&badCT, key); !errors.Is(err, ErrInvalidEnvelope) {
		t.Errorf("short ciphertext = %v, want ErrInvalidEnvelope", err)
	}

	// Bad AAD encoding.
	badAAD := *env
	badAAD.AAD = "!!!invalid!!!"
	if _, err := DecryptEnvelope(&badAAD, key); !errors.Is(err, ErrInvalidEnvelope) {
		t.Errorf("bad base64 AAD = %v, want ErrInvalidEnvelope", err)
	}

	// DecryptEnvelopeWithAAD: matching AAD succeeds.
	got, err := DecryptEnvelopeWithAAD(env, key, []byte("expected-aad"))
	if err != nil || !bytes.Equal(got, []byte("secret-data")) {
		t.Fatalf("DecryptEnvelopeWithAAD(match) = (%q, %v)", got, err)
	}

	// DecryptEnvelopeWithAAD: mismatched AAD fails even though envelope is cryptographically valid.
	if _, err := DecryptEnvelopeWithAAD(env, key, []byte("other-aad")); !errors.Is(err, ErrDecryptFailed) {
		t.Errorf("DecryptEnvelopeWithAAD(mismatch) = %v, want ErrDecryptFailed", err)
	}
	if _, err := DecryptEnvelopeWithAAD(env, key, nil); !errors.Is(err, ErrDecryptFailed) {
		t.Errorf("DecryptEnvelopeWithAAD(nil expected) = %v, want ErrDecryptFailed", err)
	}

	// Envelope with empty AAD rejected when non-empty expectedAAD is required.
	noAADEnv, err := EncryptEnvelope([]byte("hello"), key, nil)
	if err != nil {
		t.Fatalf("EncryptEnvelope(no aad): %v", err)
	}
	if _, err := DecryptEnvelopeWithAAD(noAADEnv, key, []byte("required-aad")); !errors.Is(err, ErrDecryptFailed) {
		t.Errorf("DecryptEnvelopeWithAAD(empty env AAD) = %v, want ErrDecryptFailed", err)
	}
}

func TestParseMode_AllModes(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want Mode
	}{
		{"public", ModePublic},
		{"private", ModePrivate},
		{"strict", ModeStrict},
	} {
		got, err := ParseMode(tc.in)
		if err != nil || got != tc.want {
			t.Errorf("ParseMode(%q) = (%q, %v), want (%q, nil)", tc.in, got, err, tc.want)
		}
	}
}

func TestVault_UpsertRemoveListAndErrorPaths(t *testing.T) {
	if _, err := OpenVaultAt("   "); err == nil {
		t.Error("OpenVaultAt(empty) expected error")
	}

	home := t.TempDir()
	v, err := OpenVaultAt(home)
	if err != nil {
		t.Fatalf("OpenVaultAt: %v", err)
	}

	// Empty value rejected.
	if _, err := v.Add("lbl", ""); err == nil {
		t.Error("Add(empty value) expected error")
	}

	// Empty label defaults to "secret".
	e1, err := v.Add("  ", "val-one-secret")
	if err != nil {
		t.Fatalf("Add(empty label): %v", err)
	}
	if e1.Label != "secret" {
		t.Fatalf("default label = %q, want secret", e1.Label)
	}

	// Upsert by same label updates value.
	e2, err := v.Add("secret", "val-two-secret")
	if err != nil {
		t.Fatalf("Add(upsert by label): %v", err)
	}
	vals, _ := v.Values()
	if len(vals) != 1 || vals[0] != "val-two-secret" {
		t.Fatalf("after label upsert Values() = %v", vals)
	}

	// Upsert by same value updates label.
	e3, err := v.Add("renamed-label", "val-two-secret")
	if err != nil {
		t.Fatalf("Add(upsert by value): %v", err)
	}
	if e3.Label != "renamed-label" || e3.ID == e2.ID {
		t.Fatalf("unexpected entry after value upsert: %+v", e3)
	}
	vals, _ = v.Values()
	if len(vals) != 1 || vals[0] != "val-two-secret" {
		t.Fatalf("after value upsert Values() = %v", vals)
	}

	// Remove empty / missing / by ID.
	if ok, err := v.Remove("  "); err != nil || ok {
		t.Errorf("Remove(empty) = (%v, %v), want (false, nil)", ok, err)
	}
	if ok, err := v.Remove("nonexistent"); err != nil || ok {
		t.Errorf("Remove(missing) = (%v, %v), want (false, nil)", ok, err)
	}
	if ok, err := v.Remove(e3.ID); err != nil || !ok {
		t.Errorf("Remove(by ID) = (%v, %v), want (true, nil)", ok, err)
	}

	// List computes Masked when empty and sorts deterministically by label then ID.
	v.mu.Lock()
	v.entries = []VaultEntry{
		{ID: "b", Label: "dup", Value: "secret-b"},
		{ID: "a", Label: "dup", Value: "secret-a"},
		{ID: "c", Label: "alpha", Value: "secret-c"},
	}
	v.mu.Unlock()
	listed, err := v.List()
	if err != nil || len(listed) != 3 {
		t.Fatalf("List() = (%v, %v)", listed, err)
	}
	if listed[0].Label != "alpha" || listed[1].ID != "a" || listed[2].ID != "b" {
		t.Fatalf("unexpected List sort order: %+v", listed)
	}
	if listed[0].Masked == "" {
		t.Error("expected computed Masked value")
	}
}

func TestVault_CorruptKeyAndDiskFormats(t *testing.T) {
	// Corrupt vault.key.
	home1 := t.TempDir()
	keyPath := filepath.Join(home1, "keys", vaultKeyFileName)
	if err := os.MkdirAll(filepath.Dir(keyPath), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(keyPath, []byte("not-a-valid-key"), 0o600); err != nil {
		t.Fatalf("write bad key: %v", err)
	}
	if _, err := OpenVaultAt(home1); err == nil {
		t.Error("OpenVaultAt with corrupt vault.key expected error")
	}

	// vault.key is a directory (read error).
	home2 := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home2, "keys", vaultKeyFileName), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if _, err := OpenVaultAt(home2); err == nil {
		t.Error("OpenVaultAt with directory vault.key expected error")
	}

	// Valid key, various corrupt secret-vault.json files.
	home3 := t.TempDir()
	v, err := OpenVaultAt(home3)
	if err != nil {
		t.Fatalf("OpenVaultAt: %v", err)
	}
	vaultPath := filepath.Join(home3, vaultFileName)

	// 1. Corrupt JSON.
	if err := os.WriteFile(vaultPath, []byte("{bad-json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenVaultAt(home3); err == nil {
		t.Error("expected error on corrupt JSON vault")
	}

	// 2. Unsupported version.
	b, _ := json.Marshal(vaultDiskFormat{Version: 99, KDF: kdfDeviceKey})
	if err := os.WriteFile(vaultPath, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenVaultAt(home3); err == nil {
		t.Error("expected error on unsupported vault version")
	}

	// 3. Missing envelope.
	b, _ = json.Marshal(vaultDiskFormat{Version: vaultFormatVer, KDF: kdfDeviceKey, Envelope: nil})
	if err := os.WriteFile(vaultPath, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenVaultAt(home3); err == nil {
		t.Error("expected error on missing vault envelope")
	}

	// 4. Swapped AAD envelope (same key, different AAD -> must be rejected!).
	swappedEnv, err := EncryptEnvelope([]byte(`{"entries":[]}`), v.key, []byte("wrong-aad"))
	if err != nil {
		t.Fatal(err)
	}
	b, _ = json.Marshal(vaultDiskFormat{Version: vaultFormatVer, KDF: kdfDeviceKey, Envelope: swappedEnv})
	if err := os.WriteFile(vaultPath, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenVaultAt(home3); err == nil {
		t.Error("expected error when vault envelope AAD does not match vaultAAD")
	}

	// 5. Valid AAD envelope, but decrypted payload is invalid JSON.
	badPayloadEnv, err := EncryptEnvelope([]byte("not-json"), v.key, []byte(vaultAAD))
	if err != nil {
		t.Fatal(err)
	}
	b, _ = json.Marshal(vaultDiskFormat{Version: vaultFormatVer, KDF: kdfDeviceKey, Envelope: badPayloadEnv})
	if err := os.WriteFile(vaultPath, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenVaultAt(home3); err == nil {
		t.Error("expected error on corrupt decrypted vault payload")
	}
}

func TestVault_PassphraseErrorsAndMinIterations(t *testing.T) {
	if _, err := OpenVaultWithPassphrase("", "pw"); err == nil {
		t.Error("empty vaultPath expected error")
	}
	if _, err := OpenVaultWithPassphrase(filepath.Join(t.TempDir(), "v.json"), ""); err == nil {
		t.Error("empty passphrase expected error")
	}

	// Path is a directory.
	if _, err := OpenVaultWithPassphrase(t.TempDir(), "pw"); err == nil {
		t.Error("directory vaultPath expected error")
	}

	dir := t.TempDir()
	vp := filepath.Join(dir, "pass.json")

	// Corrupt JSON.
	if err := os.WriteFile(vp, []byte("{{{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenVaultWithPassphrase(vp, "pw"); err == nil {
		t.Error("corrupt JSON expected error")
	}

	// Wrong KDF.
	b, _ := json.Marshal(vaultDiskFormat{Version: 1, KDF: kdfDeviceKey})
	if err := os.WriteFile(vp, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenVaultWithPassphrase(vp, "pw"); err == nil {
		t.Error("wrong KDF expected error")
	}

	// Invalid / short salt.
	b, _ = json.Marshal(vaultDiskFormat{Version: 1, KDF: kdfPBKDF2SHA256, Salt: "!!!bad!!!"})
	if err := os.WriteFile(vp, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenVaultWithPassphrase(vp, "pw"); err == nil {
		t.Error("invalid salt expected error")
	}
	b, _ = json.Marshal(vaultDiskFormat{
		Version: 1,
		KDF:     kdfPBKDF2SHA256,
		Salt:    base64.RawURLEncoding.EncodeToString([]byte("short")),
	})
	if err := os.WriteFile(vp, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenVaultWithPassphrase(vp, "pw"); err == nil {
		t.Error("short salt expected error")
	}

	// Tampered low PBKDF2 iterations (e.g. iterations: 1 or negative) must be rejected.
	validSalt := base64.RawURLEncoding.EncodeToString(make([]byte, 16))
	for _, lowIters := range []int{-1, 1, 999, minPBKDF2Iterations - 1} {
		b, _ = json.Marshal(vaultDiskFormat{
			Version:    1,
			KDF:        kdfPBKDF2SHA256,
			Salt:       validSalt,
			Iterations: lowIters,
		})
		if err := os.WriteFile(vp, b, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := OpenVaultWithPassphrase(vp, "pw"); err == nil {
			t.Errorf("iterations=%d expected error", lowIters)
		}
	}

	// Create a valid passphrase vault, then strip Iterations=0 (should default to pbkdf2Iterations).
	vp2 := filepath.Join(dir, "pass2.json")
	v2, err := OpenVaultWithPassphrase(vp2, "my-strong-pass")
	if err != nil {
		t.Fatalf("OpenVaultWithPassphrase: %v", err)
	}
	if _, err := v2.Add("k1", "v1"); err != nil {
		t.Fatalf("Add: %v", err)
	}
	raw, err := os.ReadFile(vp2)
	if err != nil {
		t.Fatal(err)
	}
	var disk vaultDiskFormat
	if err := json.Unmarshal(raw, &disk); err != nil {
		t.Fatal(err)
	}
	disk.Iterations = 0
	raw2, _ := json.Marshal(disk)
	if err := os.WriteFile(vp2, raw2, 0o600); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenVaultWithPassphrase(vp2, "my-strong-pass")
	if err != nil {
		t.Fatalf("reopen with omitted iterations=0 failed: %v", err)
	}
	vals, _ := reopened.Values()
	if len(vals) != 1 || vals[0] != "v1" {
		t.Fatalf("unexpected values: %v", vals)
	}
}

func TestVault_ConcurrentRace(t *testing.T) {
	v, err := OpenVaultAt(t.TempDir())
	if err != nil {
		t.Fatalf("OpenVaultAt: %v", err)
	}

	var wg sync.WaitGroup
	for g := 0; g < 6; g++ {
		g := g
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 10; i++ {
				lbl := fmt.Sprintf("lbl-%d-%d", g, i)
				val := fmt.Sprintf("secret-val-%d-%d", g, i)
				if _, err := v.Add(lbl, val); err != nil {
					t.Errorf("Add(%s): %v", lbl, err)
				}
				if _, err := v.List(); err != nil {
					t.Errorf("List: %v", err)
				}
				if _, err := v.Values(); err != nil {
					t.Errorf("Values: %v", err)
				}
				if i%2 == 0 {
					if _, err := v.Remove(lbl); err != nil {
						t.Errorf("Remove(%s): %v", lbl, err)
					}
				}
			}
		}()
	}
	wg.Wait()
}

func TestVault_MaxIterationsKDFAndAtomicSaveFailure(t *testing.T) {
	dir := t.TempDir()
	vp := filepath.Join(dir, "high-iters.json")
	validSalt := base64.RawURLEncoding.EncodeToString(make([]byte, 16))
	b, _ := json.Marshal(vaultDiskFormat{
		Version:    1,
		KDF:        kdfPBKDF2SHA256,
		Salt:       validSalt,
		Iterations: maxPBKDF2Iterations + 1,
	})
	if err := os.WriteFile(vp, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenVaultWithPassphrase(vp, "pw"); err == nil {
		t.Error("expected error when PBKDF2 iterations exceed maxPBKDF2Iterations")
	}

	// Device-key vault loadLocked rejects non-device-key KDF.
	home := t.TempDir()
	v, err := OpenVaultAt(home)
	if err != nil {
		t.Fatalf("OpenVaultAt: %v", err)
	}
	if _, err := v.Add("k1", "v1-secret"); err != nil {
		t.Fatalf("Add: %v", err)
	}
	vaultPath := filepath.Join(home, vaultFileName)
	raw, err := os.ReadFile(vaultPath)
	if err != nil {
		t.Fatal(err)
	}
	var disk vaultDiskFormat
	if err := json.Unmarshal(raw, &disk); err != nil {
		t.Fatal(err)
	}
	disk.KDF = kdfPBKDF2SHA256
	tampered, _ := json.Marshal(disk)
	if err := os.WriteFile(vaultPath, tampered, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenVaultAt(home); err == nil {
		t.Error("OpenVaultAt expected error when disk.KDF != kdfDeviceKey")
	}

	// Failed saveLocked in Add and Remove must not mutate in-memory entries.
	home2 := t.TempDir()
	v2, err := OpenVaultAt(home2)
	if err != nil {
		t.Fatalf("OpenVaultAt(home2): %v", err)
	}
	if _, err := v2.Add("keep", "original-secret"); err != nil {
		t.Fatalf("Add(keep): %v", err)
	}
	// Point vaultPath to a non-existent nested file under a regular file so save fails reliably.
	blocker := filepath.Join(home2, "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	v2.mu.Lock()
	v2.vaultPath = filepath.Join(blocker, "secret-vault.json")
	v2.mu.Unlock()

	if _, err := v2.Add("fail-add", "should-not-stick"); err == nil {
		t.Fatal("expected Add to fail when vaultPath is unwritable")
	}
	vals, _ := v2.Values()
	if len(vals) != 1 || vals[0] != "original-secret" {
		t.Fatalf("Add save failure mutated in-memory entries: %v", vals)
	}

	if _, err := v2.Remove("keep"); err == nil {
		t.Fatal("expected Remove to fail when vaultPath is unwritable")
	}
	vals, _ = v2.Values()
	if len(vals) != 1 || vals[0] != "original-secret" {
		t.Fatalf("Remove save failure mutated in-memory entries: %v", vals)
	}
}
