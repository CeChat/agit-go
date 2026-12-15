package privacy

import (
	"bytes"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CeChat/agit-go/internal/domain/redact"
	"github.com/CeChat/agit-go/internal/domain/secrets"
)

func TestEnvelope_RoundTripAndWebCryptoFormat(t *testing.T) {
	key, err := GenerateKey()
	if err != nil {
		t.Fatalf("GenerateKey() error: %v", err)
	}
	if len(key) != KeySize {
		t.Fatalf("key length = %d, want %d", len(key), KeySize)
	}

	plaintext := []byte(`{"session":"abc-123","events":[{"kind":"user_prompt","text":"hello world"}]}`)
	aad := []byte("repo:CeChat/agit-go;v=1")

	env, err := EncryptEnvelope(plaintext, key, aad)
	if err != nil {
		t.Fatalf("EncryptEnvelope() error: %v", err)
	}

	if env.Version != EnvelopeVersion {
		t.Errorf("Version = %d, want %d", env.Version, EnvelopeVersion)
	}
	if env.Algorithm != AlgorithmAES256GCM {
		t.Errorf("Algorithm = %q, want %q", env.Algorithm, AlgorithmAES256GCM)
	}
	if env.KeyID == "" {
		t.Errorf("expected non-empty KeyID")
	}

	// Verify unpadded base64url encoding and exact WebCrypto byte lengths.
	if strings.ContainsAny(env.Nonce+env.Ciphertext+env.AAD, "+/=") {
		t.Errorf("envelope fields must use unpadded base64url encoding")
	}
	nonceBytes, err := base64.RawURLEncoding.DecodeString(env.Nonce)
	if err != nil || len(nonceBytes) != NonceSize {
		t.Fatalf("invalid decoded nonce: len=%d err=%v", len(nonceBytes), err)
	}
	ctBytes, err := base64.RawURLEncoding.DecodeString(env.Ciphertext)
	if err != nil || len(ctBytes) != len(plaintext)+16 {
		t.Fatalf("WebCrypto AES-GCM ciphertext length = %d, want %d (plaintext + 16-byte tag)", len(ctBytes), len(plaintext)+16)
	}

	decrypted, err := DecryptEnvelope(env, key)
	if err != nil {
		t.Fatalf("DecryptEnvelope() error: %v", err)
	}
	if !bytes.Equal(decrypted, plaintext) {
		t.Fatalf("decrypted mismatch: got %q, want %q", decrypted, plaintext)
	}

	// Encrypting identical plaintext twice must produce distinct nonces and ciphertexts.
	env2, err := EncryptEnvelope(plaintext, key, aad)
	if err != nil {
		t.Fatalf("second EncryptEnvelope() error: %v", err)
	}
	if env.Nonce == env2.Nonce || env.Ciphertext == env2.Ciphertext {
		t.Errorf("expected unique random nonce and ciphertext on each encryption")
	}
}

func TestEnvelope_TamperAndErrorCases(t *testing.T) {
	key, _ := GenerateKey()
	otherKey, _ := GenerateKey()

	env, err := EncryptEnvelope([]byte("sensitive payload"), key, []byte("aad-1"))
	if err != nil {
		t.Fatalf("EncryptEnvelope() error: %v", err)
	}

	// Wrong key triggers ErrKeyMismatch.
	if _, err := DecryptEnvelope(env, otherKey); !errors.Is(err, ErrKeyMismatch) {
		t.Errorf("wrong key error = %v, want ErrKeyMismatch", err)
	}

	// Wrong key when KeyID is stripped still fails GCM auth.
	noKID := *env
	noKID.KeyID = ""
	if _, err := DecryptEnvelope(&noKID, otherKey); !errors.Is(err, ErrDecryptFailed) {
		t.Errorf("wrong key without KeyID error = %v, want ErrDecryptFailed", err)
	}

	// Tampered AAD fails GCM auth.
	badAAD := *env
	badAAD.AAD = base64.RawURLEncoding.EncodeToString([]byte("aad-tampered"))
	if _, err := DecryptEnvelope(&badAAD, key); !errors.Is(err, ErrDecryptFailed) {
		t.Errorf("tampered AAD error = %v, want ErrDecryptFailed", err)
	}

	// Tampered ciphertext fails GCM auth.
	ctBytes, _ := base64.RawURLEncoding.DecodeString(env.Ciphertext)
	ctBytes[0] ^= 0xFF
	badCT := *env
	badCT.Ciphertext = base64.RawURLEncoding.EncodeToString(ctBytes)
	if _, err := DecryptEnvelope(&badCT, key); !errors.Is(err, ErrDecryptFailed) {
		t.Errorf("tampered ciphertext error = %v, want ErrDecryptFailed", err)
	}

	// Unsupported version / algorithm fail validation.
	badVer := *env
	badVer.Version = 99
	if _, err := DecryptEnvelope(&badVer, key); !errors.Is(err, ErrInvalidEnvelope) {
		t.Errorf("bad version error = %v, want ErrInvalidEnvelope", err)
	}

	badAlg := *env
	badAlg.Algorithm = "AES-128-CBC"
	if _, err := DecryptEnvelope(&badAlg, key); !errors.Is(err, ErrInvalidEnvelope) {
		t.Errorf("bad algorithm error = %v, want ErrInvalidEnvelope", err)
	}

	// Invalid key length rejected.
	if _, err := EncryptEnvelope([]byte("hi"), []byte("short"), nil); !errors.Is(err, ErrInvalidKey) {
		t.Errorf("short key error = %v, want ErrInvalidKey", err)
	}
}

func TestKeyFragmentRoundTrip(t *testing.T) {
	key, err := GenerateKey()
	if err != nil {
		t.Fatalf("GenerateKey() error: %v", err)
	}

	frag, err := EncodeKeyFragment(key)
	if err != nil {
		t.Fatalf("EncodeKeyFragment() error: %v", err)
	}
	if !strings.HasPrefix(frag, "k=") {
		t.Fatalf("expected fragment prefix k=, got %q", frag)
	}

	inputs := []string{
		frag,
		"#" + frag,
		"https://agent-git.com/s/sess-1#" + frag,
		"https://agent-git.com/s/sess-1#v=1&" + frag,
		strings.TrimPrefix(frag, "k="),
	}
	for _, in := range inputs {
		got, err := DecodeKeyFragment(in)
		if err != nil {
			t.Errorf("DecodeKeyFragment(%q) error: %v", in, err)
			continue
		}
		if !bytes.Equal(got, key) {
			t.Errorf("DecodeKeyFragment(%q) key mismatch", in)
		}
	}

	for _, bad := range []string{"", "#foo=bar", "k=not-valid-base64!!!", "k=AAAA"} {
		if _, err := DecodeKeyFragment(bad); !errors.Is(err, ErrInvalidFragment) {
			t.Errorf("DecodeKeyFragment(%q) = %v, want ErrInvalidFragment", bad, err)
		}
	}
}

func TestVault_DeviceKeyPersistenceAndPermissions(t *testing.T) {
	agitHome := t.TempDir()
	t.Setenv("AGIT_HOME", agitHome)

	v, err := OpenVault()
	if err != nil {
		t.Fatalf("OpenVault() error: %v", err)
	}

	secretVal := "internal-codename-obsidian-9"
	entry, err := v.Add("codename", secretVal)
	if err != nil {
		t.Fatalf("Add() error: %v", err)
	}
	if entry.ID == "" || entry.Label != "codename" || entry.Value != "" {
		t.Fatalf("unexpected entry returned from Add: %+v", entry)
	}
	if _, err := v.Add("staging-pass", "hunter2-staging"); err != nil {
		t.Fatalf("second Add() error: %v", err)
	}

	// Verify 0600 permissions on vault.key and secret-vault.json.
	keyPath := filepath.Join(agitHome, "keys", "vault.key")
	vaultPath := filepath.Join(agitHome, "secret-vault.json")
	for _, p := range []string{keyPath, vaultPath} {
		info, statErr := os.Stat(p)
		if statErr != nil {
			t.Fatalf("Stat(%s) error: %v", p, statErr)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Errorf("%s permissions = %04o, want 0600", p, perm)
		}
	}

	// Verify plaintext secrets are encrypted at rest (not present in raw file).
	rawDisk, err := os.ReadFile(vaultPath)
	if err != nil {
		t.Fatalf("ReadFile(vault) error: %v", err)
	}
	if strings.Contains(string(rawDisk), secretVal) || strings.Contains(string(rawDisk), "hunter2-staging") {
		t.Fatalf("vault file leaked plaintext secret on disk")
	}

	// Reopen vault from disk and verify persistence.
	v2, err := OpenVault()
	if err != nil {
		t.Fatalf("reopen OpenVault() error: %v", err)
	}
	listed, err := v2.List()
	if err != nil {
		t.Fatalf("List() error: %v", err)
	}
	if len(listed) != 2 {
		t.Fatalf("List() len = %d, want 2", len(listed))
	}
	for _, item := range listed {
		if item.Value != "" {
			t.Errorf("List() should not expose raw Value, got %q", item.Value)
		}
		if item.Masked == "" {
			t.Errorf("List() expected non-empty Masked preview")
		}
	}

	vals, err := v2.Values()
	if err != nil {
		t.Fatalf("Values() error: %v", err)
	}
	if len(vals) != 2 {
		t.Fatalf("Values() len = %d, want 2", len(vals))
	}

	// Remove by label and verify persisted deletion.
	removed, err := v2.Remove("codename")
	if err != nil || !removed {
		t.Fatalf("Remove(codename) = (%v, %v), want (true, nil)", removed, err)
	}
	v3, err := OpenVault()
	if err != nil {
		t.Fatalf("third OpenVault() error: %v", err)
	}
	vals3, _ := v3.Values()
	if len(vals3) != 1 || vals3[0] != "hunter2-staging" {
		t.Fatalf("after remove, Values() = %v, want [hunter2-staging]", vals3)
	}
}

func TestVault_PassphrasePBKDF2(t *testing.T) {
	vaultPath := filepath.Join(t.TempDir(), "pass-vault.json")

	v, err := OpenVaultWithPassphrase(vaultPath, "correct-horse-battery-staple")
	if err != nil {
		t.Fatalf("OpenVaultWithPassphrase() error: %v", err)
	}
	if _, err := v.Add("db-nick", "blue-whale-secret"); err != nil {
		t.Fatalf("Add() error: %v", err)
	}

	// Reopen with correct passphrase.
	v2, err := OpenVaultWithPassphrase(vaultPath, "correct-horse-battery-staple")
	if err != nil {
		t.Fatalf("reopen with correct passphrase error: %v", err)
	}
	vals, _ := v2.Values()
	if len(vals) != 1 || vals[0] != "blue-whale-secret" {
		t.Fatalf("Values() = %v, want [blue-whale-secret]", vals)
	}

	// Wrong passphrase must fail.
	if _, err := OpenVaultWithPassphrase(vaultPath, "wrong-passphrase"); err == nil {
		t.Fatalf("expected error opening vault with wrong passphrase")
	}
}

func TestPolicy_EvaluateFailClosed(t *testing.T) {
	critFinding := []secrets.Finding{{RuleID: "github_pat", Severity: secrets.SeverityCritical}}
	highFinding := []secrets.Finding{{RuleID: "google_api_key", Severity: secrets.SeverityHigh}}
	medFinding := []secrets.Finding{{RuleID: "high_entropy_secret", Severity: secrets.SeverityMedium}}
	lowFinding := []secrets.Finding{{RuleID: "low_note", Severity: secrets.SeverityLow}}

	tests := []struct {
		name        string
		findings    []secrets.Finding
		mode        Mode
		wantAllowed bool
		wantAction  Action
	}{
		{"invalid mode empty fails closed", nil, Mode(""), false, ActionBlock},
		{"invalid mode unknown fails closed", nil, Mode("open"), false, ActionBlock},

		{"strict clean allows", nil, ModeStrict, true, ActionAllow},
		{"strict low blocks", lowFinding, ModeStrict, false, ActionBlock},
		{"strict medium blocks", medFinding, ModeStrict, false, ActionBlock},
		{"strict critical blocks", critFinding, ModeStrict, false, ActionBlock},

		{"public clean allows", nil, ModePublic, true, ActionAllow},
		{"public medium requires redact", medFinding, ModePublic, false, ActionRedact},
		{"public high blocks", highFinding, ModePublic, false, ActionBlock},
		{"public critical blocks", critFinding, ModePublic, false, ActionBlock},

		{"private clean allows", nil, ModePrivate, true, ActionAllow},
		{"private low allows", lowFinding, ModePrivate, true, ActionAllow},
		{"private medium allows", medFinding, ModePrivate, true, ActionAllow},
		{"private high requires redact", highFinding, ModePrivate, false, ActionRedact},
		{"private critical blocks", critFinding, ModePrivate, false, ActionBlock},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dec := Evaluate(tc.findings, tc.mode)
			if dec.Allowed != tc.wantAllowed || dec.Action != tc.wantAction {
				t.Errorf("Evaluate() = (Allowed=%v, Action=%q, Reason=%q), want (Allowed=%v, Action=%q)",
					dec.Allowed, dec.Action, dec.Reason, tc.wantAllowed, tc.wantAction)
			}
		})
	}
}

func TestPolicy_ModeResolutionAndEndToEndFlow(t *testing.T) {
	if m, err := ParseMode(" STRICT "); err != nil || m != ModeStrict {
		t.Fatalf("ParseMode(STRICT) = (%q, %v)", m, err)
	}
	if _, err := ParseMode("invalid"); err == nil {
		t.Fatalf("expected error from ParseMode(invalid)")
	}

	pol := Policy{
		Global: ModePrivate,
		Repos: map[string]Mode{
			"CeChat/public-repo": ModePublic,
		},
	}
	if got := pol.ModeForRepo("CeChat/public-repo"); got != ModePublic {
		t.Errorf("ModeForRepo(public-repo) = %q, want public", got)
	}
	if got := pol.ModeForRepo("CeChat/other"); got != ModePrivate {
		t.Errorf("ModeForRepo(other) = %q, want private", got)
	}
	if got := (Policy{}).ModeForRepo("any"); got != ModeStrict {
		t.Errorf("empty Policy should fail-closed to strict, got %q", got)
	}

	// End-to-end: Vault -> Scanner -> Policy (block) -> Redactor -> Scanner -> Policy (allow) -> Envelope.
	vault, err := OpenVaultAt(t.TempDir())
	if err != nil {
		t.Fatalf("OpenVaultAt() error: %v", err)
	}
	if _, err := vault.Add("project-secret", "crimson-falcon-7"); err != nil {
		t.Fatalf("vault.Add() error: %v", err)
	}
	customVals, _ := vault.Values()

	scanner, err := secrets.New(secrets.Options{CustomSecrets: customVals})
	if err != nil {
		t.Fatalf("secrets.New() error: %v", err)
	}
	text := "Deploy crimson-falcon-7 with ghp" + "_1234567890abcdefghijklmnopqrstuvwxyz"

	findings := scanner.ScanText(text)
	dec := Evaluate(findings, ModePublic)
	if dec.Allowed || dec.Action != ActionBlock {
		t.Fatalf("expected block before redaction, got %+v", dec)
	}

	redactor := redact.New(redact.Options{
		RedactSecrets: true,
		Scanner:       scanner,
	})
	clean, n := redactor.RedactText(text)
	if n != 2 {
		t.Fatalf("expected 2 redactions, got %d (%q)", n, clean)
	}

	decAfter := Evaluate(scanner.ScanText(clean), ModePublic)
	if !decAfter.Allowed || decAfter.Action != ActionAllow {
		t.Fatalf("expected allow after redaction, got %+v", decAfter)
	}

	key, _ := GenerateKey()
	env, err := EncryptEnvelope([]byte(clean), key, []byte("CeChat/public-repo"))
	if err != nil {
		t.Fatalf("EncryptEnvelope() error: %v", err)
	}
	opened, err := DecryptEnvelope(env, key)
	if err != nil || string(opened) != clean {
		t.Fatalf("DecryptEnvelope() = (%q, %v), want %q", string(opened), err, clean)
	}
}

func TestPolicy_FailClosedModeForRepoAndUnknownSeverity(t *testing.T) {
	p := Policy{
		Global: ModePublic,
		Repos: map[string]Mode{
			"alice/invalid": Mode("bogus"),
			"alice/empty":   Mode(""),
			"alice/private": ModePrivate,
		},
	}

	if got := p.ModeForRepo("alice/invalid"); got != ModeStrict {
		t.Errorf("ModeForRepo(invalid) = %q, want %q", got, ModeStrict)
	}
	if got := p.ModeForRepo("alice/empty"); got != ModeStrict {
		t.Errorf("ModeForRepo(empty) = %q, want %q", got, ModeStrict)
	}
	if got := p.ModeForRepo("alice/private"); got != ModePrivate {
		t.Errorf("ModeForRepo(private) = %q, want %q", got, ModePrivate)
	}
	if got := p.ModeForRepo("alice/unlisted"); got != ModePublic {
		t.Errorf("ModeForRepo(unlisted) = %q, want %q", got, ModePublic)
	}

	for _, sev := range []secrets.Severity{"", secrets.Severity("unknown"), secrets.Severity("INFO")} {
		dec := Evaluate([]secrets.Finding{{RuleID: "test", Severity: sev}}, ModePrivate)
		if dec.Allowed || dec.Action != ActionBlock {
			t.Errorf("Evaluate(ModePrivate, severity=%q) = {Allowed:%v Action:%q}, want fail-closed block", sev, dec.Allowed, dec.Action)
		}
	}

	for _, sev := range []secrets.Severity{secrets.SeverityLow, secrets.SeverityMedium} {
		dec := Evaluate([]secrets.Finding{{RuleID: "test", Severity: sev}}, ModePrivate)
		if !dec.Allowed || dec.Action != ActionAllow {
			t.Errorf("Evaluate(ModePrivate, severity=%q) = {Allowed:%v Action:%q}, want allow", sev, dec.Allowed, dec.Action)
		}
	}
}
