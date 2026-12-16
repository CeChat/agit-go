package privacy

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CeChat/agit-go/internal/domain/secrets"
)

func TestPrivacyEnvelopeV2_RoundTripAndTamperDetection(t *testing.T) {
	alice, err := GenerateViewingKeyPair("alice")
	if err != nil {
		t.Fatalf("GenerateViewingKeyPair alice: %v", err)
	}
	bob, err := GenerateViewingKeyPair("bob")
	if err != nil {
		t.Fatalf("GenerateViewingKeyPair bob: %v", err)
	}
	eve, err := GenerateViewingKeyPair("eve")
	if err != nil {
		t.Fatalf("GenerateViewingKeyPair eve: %v", err)
	}

	binding := &SessionSnapshotBinding{
		RepositoryID:   "repo-uuid-123",
		SessionID:      "agit-" + strings.Repeat("a", 40),
		OwnerID:        "alice",
		SourceCommit:   strings.Repeat("b", 40),
		Branch:         "main",
		ConfigRevision: 3,
	}
	pubProj := map[string]any{
		"title": "Public sanitized summary",
		"turns": 4,
	}
	secretPayload := []byte(`{"events":[{"text":"secret api key sk-proj-12345"}]}`)

	env, err := SealEnvelopeV2(secretPayload, pubProj, binding, "policy-sha", []*ViewingRecipient{
		alice.Recipient(),
		bob.Recipient(),
	})
	if err != nil {
		t.Fatalf("SealEnvelopeV2: %v", err)
	}
	if env.FormatVersion != EnvelopeVersionV2 {
		t.Fatalf("format_version = %d, want 2", env.FormatVersion)
	}

	// Both Alice and Bob can open.
	gotA, err := OpenEnvelopeV2(env, alice)
	if err != nil || !bytes.Equal(gotA, secretPayload) {
		t.Fatalf("OpenEnvelopeV2 alice: err=%v got=%q", err, gotA)
	}
	gotB, err := OpenEnvelopeV2(env, bob)
	if err != nil || !bytes.Equal(gotB, secretPayload) {
		t.Fatalf("OpenEnvelopeV2 bob: err=%v got=%q", err, gotB)
	}

	// Eve has no wrapped key.
	if _, err := OpenEnvelopeV2(env, eve); err != ErrNoMatchingRecipient {
		t.Fatalf("expected ErrNoMatchingRecipient for eve, got %v", err)
	}

	// Tampering with public_projection fails GCM authentication!
	tampered := *env
	tampered.PublicProjection = json.RawMessage(`{"title":"TAMPERED","turns":99}`)
	if _, err := OpenEnvelopeV2(&tampered, alice); err == nil {
		t.Fatal("expected tampered public_projection to fail decryption")
	}

	// Round-trip key parsing.
	parsedPub, err := ParseViewingRecipient("alice", alice.PublicKeyBase64())
	if err != nil || parsedPub.Fingerprint() != alice.Recipient().Fingerprint() {
		t.Fatalf("ParseViewingRecipient mismatch: err=%v", err)
	}
	parsedKP, err := ParseViewingKeyPair("alice", alice.PrivateKeyBase64())
	if err != nil {
		t.Fatalf("ParseViewingKeyPair: %v", err)
	}
	gotParsed, err := OpenEnvelopeV2(env, parsedKP)
	if err != nil || !bytes.Equal(gotParsed, secretPayload) {
		t.Fatalf("OpenEnvelopeV2 with parsed keypair failed: %v", err)
	}

	// DecryptAnyEnvelope handles both v1 and v2 seamlessly.
	rawV2, _ := json.Marshal(env)
	p2, ver2, err := DecryptAnyEnvelope(rawV2, nil, alice)
	if err != nil || ver2 != 2 || !bytes.Equal(p2, secretPayload) {
		t.Fatalf("DecryptAnyEnvelope v2: ver=%d err=%v", ver2, err)
	}

	v1Key, _ := GenerateKey()
	envV1, _ := EncryptEnvelope([]byte("legacy v1 secret"), v1Key, nil)
	rawV1, _ := json.Marshal(envV1)
	p1, ver1, err := DecryptAnyEnvelope(rawV1, v1Key, nil)
	if err != nil || ver1 != 1 || string(p1) != "legacy v1 secret" {
		t.Fatalf("DecryptAnyEnvelope v1: ver=%d err=%v got=%q", ver1, err, p1)
	}
}

func TestRedactionDictionary_RedactHydratePersistence(t *testing.T) {
	home := t.TempDir()
	dict, err := OpenDictionaryAt(home)
	if err != nil {
		t.Fatalf("OpenDictionaryAt: %v", err)
	}

	sc := secrets.Default()
	orig := "Use token ghp_1234567890abcdefghijklmnopqrstuvwxyz and key AKIAIOSFODNN7EXAMPLE"
	findings := sc.ScanText(orig)
	if len(findings) != 2 {
		t.Fatalf("expected 2 findings, got %d", len(findings))
	}

	redacted, count, err := dict.RedactText(orig, findings, "detector")
	if err != nil || count != 2 {
		t.Fatalf("RedactText: count=%d err=%v", count, err)
	}
	if strings.Contains(redacted, "ghp_1234567890") || strings.Contains(redacted, "AKIAIOSFODNN7EXAMPLE") {
		t.Fatalf("redacted text still contains secret: %q", redacted)
	}
	if !strings.Contains(redacted, "[REDACTED:") {
		t.Fatalf("expected [REDACTED:...] token in %q", redacted)
	}

	// Re-open dictionary from disk and hydrate back to exact original text.
	dict2, err := OpenDictionaryAt(home)
	if err != nil {
		t.Fatalf("re-open dictionary: %v", err)
	}
	if dict2.Len() != 2 {
		t.Fatalf("expected 2 persisted entries, got %d", dict2.Len())
	}
	hydrated := dict2.HydrateText(redacted)
	if hydrated != orig {
		t.Fatalf("HydrateText mismatch:\n got: %q\nwant: %q", hydrated, orig)
	}

	// ListEntries strips raw original values.
	for _, e := range dict2.ListEntries() {
		if e.Original != "" {
			t.Fatalf("ListEntries leaked original value: %+v", e)
		}
	}

	// Explicit key mismatch fails to unlock.
	wrongKey, _ := GenerateKey()
	if _, err := OpenDictionary(filepath.Join(home, dictFileName), wrongKey); err == nil {
		t.Fatal("expected wrong key to fail unlocking dictionary")
	}
}

func TestEvaluateAccess_LocalReadBudget_AndComposeView(t *testing.T) {
	// Fail-closed on invalid visibility.
	d := EvaluateAccess(AccessRequest{Role: RoleReader, Visibility: "unknown"})
	if d.Allowed {
		t.Fatalf("expected fail-closed denial, got %+v", d)
	}
	// Owner can access local_only.
	d = EvaluateAccess(AccessRequest{Role: RoleOwner, Visibility: VisibilityLocalOnly})
	if !d.Allowed || !d.CanDecryptPrivate {
		t.Fatalf("expected owner allowed on local_only, got %+v", d)
	}
	// Anonymous denied on local_only and encrypted.
	if EvaluateAccess(AccessRequest{Role: RoleAnonymous, Visibility: VisibilityLocalOnly}).Allowed {
		t.Fatal("anonymous should be denied on local_only")
	}
	if EvaluateAccess(AccessRequest{Role: RoleAnonymous, Visibility: VisibilityEncrypted}).Allowed {
		t.Fatal("anonymous should be denied on encrypted")
	}
	// Collaborator without viewing key gets public projection only on encrypted.
	d = EvaluateAccess(AccessRequest{Role: RoleCollaborator, Visibility: VisibilityEncrypted, HasViewingKey: false})
	if !d.Allowed || !d.CanReadPublicProjection || d.CanDecryptPrivate {
		t.Fatalf("expected public projection only for collaborator without key, got %+v", d)
	}

	// LocalReadBudget admission.
	budget := NewLocalReadBudget(20, 5*time.Second)
	if err := budget.AdmitJSONL([]byte("{\"a\":1}\n{\"b\":\"hello\"}\n")); err != nil {
		t.Fatalf("AdmitJSONL failed unexpectedly: %v", err)
	}
	if budget.ReadBytes() == 0 || budget.Remaining() >= 20 {
		t.Fatalf("expected budget accounting to advance: rem=%d bytes=%d", budget.Remaining(), budget.ReadBytes())
	}
	tight := NewLocalReadBudget(2, 5*time.Second)
	if err := tight.AdmitJSON([]byte(`{"a":1,"b":2,"c":3}`)); err != ErrBudgetExhausted {
		t.Fatalf("expected ErrBudgetExhausted, got %v", err)
	}

	// ComposeView & ValidateViewSubset.
	ids := []string{"e1", "e2", "e3", "e4"}
	evs := map[string][]byte{
		"e1": []byte(`{"kind":"user_prompt","text":"hi"}`),
		"e2": []byte(`{"kind":"tool_output","text":"noisy"}`),
		"e3": []byte(`{"kind":"assistant_reply","text":"hello"}`),
		"e4": []byte(`{"kind":"user_prompt","text":"next"}`),
	}
	view, err := ComposeView(ids, evs, ViewComposeOptions{
		ExcludeKinds: []string{"tool_output"},
		MaxEvents:    2,
	})
	if err != nil {
		t.Fatalf("ComposeView: %v", err)
	}
	if len(view) != 2 || view[0] != "e3" || view[1] != "e4" {
		t.Fatalf("unexpected composed view: %v", view)
	}
	if err := ValidateViewSubset(ids, view); err != nil {
		t.Fatalf("ValidateViewSubset: %v", err)
	}
	if err := ValidateViewSubset(ids, []string{"e1", "unknown"}); err == nil {
		t.Fatal("expected error for unreachable VIEW id")
	}
}
