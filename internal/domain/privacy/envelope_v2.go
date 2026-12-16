package privacy

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

const (
	// EnvelopeVersionV2 is the v2 hybrid X25519 + AES-256-GCM privacy envelope version.
	EnvelopeVersionV2 = 2

	// WrapAlgorithmX25519 identifies ephemeral X25519 + HKDF-SHA256 + AES-256-GCM key wrapping.
	WrapAlgorithmX25519 = "x25519-sealed-box"

	// MaxEnvelopeBytes is the maximum allowed serialized envelope size (128 MiB).
	MaxEnvelopeBytes = 128 * 1024 * 1024

	// MaxPrivateBytes is the maximum allowed private payload plaintext size (64 MiB).
	MaxPrivateBytes = 64 * 1024 * 1024

	wrapKDFInfo = "agit-envelope-v2-x25519-wrap"
)

var (
	ErrNoMatchingRecipient = errors.New("privacy: no wrapped key for recipient")
	ErrInvalidPublicKey    = errors.New("privacy: invalid X25519 public key")
	ErrInvalidPrivateKey   = errors.New("privacy: invalid X25519 private key")
	ErrInvalidBinding      = errors.New("privacy: invalid session snapshot binding")
)

// SessionSnapshotBinding binds a v2 PrivacyEnvelope to an immutable repository,
// session, owner, and source commit snapshot.
type SessionSnapshotBinding struct {
	RepositoryID   string `json:"repository_id"`
	SessionID      string `json:"session_id"`
	OwnerID        string `json:"owner_id"`
	SourceCommit   string `json:"source_commit"`
	Branch         string `json:"branch,omitempty"`
	ConfigRevision uint64 `json:"config_revision,omitempty"`
}

// Validate verifies required fields on a SessionSnapshotBinding.
func (b *SessionSnapshotBinding) Validate() error {
	if b == nil {
		return fmt.Errorf("%w: nil binding", ErrInvalidBinding)
	}
	if strings.TrimSpace(b.RepositoryID) == "" {
		return fmt.Errorf("%w: repository_id is required", ErrInvalidBinding)
	}
	if strings.TrimSpace(b.SessionID) == "" {
		return fmt.Errorf("%w: session_id is required", ErrInvalidBinding)
	}
	if strings.TrimSpace(b.OwnerID) == "" {
		return fmt.Errorf("%w: owner_id is required", ErrInvalidBinding)
	}
	if strings.TrimSpace(b.SourceCommit) == "" {
		return fmt.Errorf("%w: source_commit is required", ErrInvalidBinding)
	}
	return nil
}

// ViewingRecipient represents a recipient's X25519 public key for v2 envelope encryption.
type ViewingRecipient struct {
	ID        string
	PublicKey *ecdh.PublicKey
}

// ViewingKeyPair holds an X25519 private/public key pair for v2 envelope decryption.
type ViewingKeyPair struct {
	ID         string
	PrivateKey *ecdh.PrivateKey
	PublicKey  *ecdh.PublicKey
}

// GenerateViewingKeyPair generates a new X25519 key pair for recipient id.
func GenerateViewingKeyPair(id string) (*ViewingKeyPair, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, errors.New("privacy: recipient id is required")
	}
	priv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("privacy: generate X25519 key: %w", err)
	}
	return &ViewingKeyPair{
		ID:         id,
		PrivateKey: priv,
		PublicKey:  priv.PublicKey(),
	}, nil
}

// Recipient returns the public ViewingRecipient corresponding to kp.
func (kp *ViewingKeyPair) Recipient() *ViewingRecipient {
	if kp == nil {
		return nil
	}
	return &ViewingRecipient{
		ID:        kp.ID,
		PublicKey: kp.PublicKey,
	}
}

// PublicKeyBase64 encodes the 32-byte X25519 public key using standard base64.
func (kp *ViewingKeyPair) PublicKeyBase64() string {
	if kp == nil || kp.PublicKey == nil {
		return ""
	}
	return base64.StdEncoding.EncodeToString(kp.PublicKey.Bytes())
}

// PrivateKeyBase64 encodes the 32-byte X25519 private key using standard base64.
func (kp *ViewingKeyPair) PrivateKeyBase64() string {
	if kp == nil || kp.PrivateKey == nil {
		return ""
	}
	return base64.StdEncoding.EncodeToString(kp.PrivateKey.Bytes())
}

// ParseViewingRecipient decodes a base64-encoded 32-byte X25519 public key.
func ParseViewingRecipient(id, b64 string) (*ViewingRecipient, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, errors.New("privacy: recipient id is required")
	}
	raw, err := decodeBase64Flexible(b64)
	if err != nil || len(raw) != 32 {
		return nil, ErrInvalidPublicKey
	}
	pub, err := ecdh.X25519().NewPublicKey(raw)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidPublicKey, err)
	}
	return &ViewingRecipient{ID: id, PublicKey: pub}, nil
}

// ParseViewingKeyPair decodes a base64-encoded 32-byte X25519 private key.
func ParseViewingKeyPair(id, b64 string) (*ViewingKeyPair, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, errors.New("privacy: recipient id is required")
	}
	raw, err := decodeBase64Flexible(b64)
	if err != nil || len(raw) != 32 {
		return nil, ErrInvalidPrivateKey
	}
	priv, err := ecdh.X25519().NewPrivateKey(raw)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidPrivateKey, err)
	}
	return &ViewingKeyPair{
		ID:         id,
		PrivateKey: priv,
		PublicKey:  priv.PublicKey(),
	}, nil
}

// Fingerprint returns a deterministic SHA-256 hex digest binding recipient ID and public key.
func (r *ViewingRecipient) Fingerprint() string {
	if r == nil || r.PublicKey == nil {
		return ""
	}
	payload, _ := json.Marshal(struct {
		ID  string `json:"id"`
		Key string `json:"key"`
	}{
		ID:  r.ID,
		Key: base64.StdEncoding.EncodeToString(r.PublicKey.Bytes()),
	})
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:])
}

// WrappedObjectKey holds an object DEK wrapped for a single X25519 recipient.
type WrappedObjectKey struct {
	Recipient          string `json:"recipient"`
	Algorithm          string `json:"algorithm"`
	EphemeralPublicKey string `json:"ephemeral_public_key"`
	Nonce              string `json:"nonce"`
	Ciphertext         string `json:"ciphertext"`
}

// EncryptedPrivatePayload holds the AES-256-GCM encrypted private content and per-recipient wrapped keys.
type EncryptedPrivatePayload struct {
	Algorithm   string             `json:"algorithm"`
	Nonce       string             `json:"nonce"`
	Ciphertext  string             `json:"ciphertext"`
	WrappedKeys []WrappedObjectKey `json:"wrapped_keys"`
}

// PrivacyEnvelopeV2 is the upstream-compatible v2 hybrid E2EE envelope containing
// an authenticated public_projection, optional SessionSnapshotBinding, and an
// X25519 + AES-256-GCM encrypted private_payload.
type PrivacyEnvelopeV2 struct {
	FormatVersion    int                     `json:"format_version"`
	SessionBinding   *SessionSnapshotBinding `json:"session_binding,omitempty"`
	PolicyDigest     string                  `json:"policy_digest"`
	SnapshotDigest   string                  `json:"snapshot_digest"`
	PublicProjection json.RawMessage         `json:"public_projection"`
	PrivatePayload   EncryptedPrivatePayload `json:"private_payload"`
	Attachments      []json.RawMessage       `json:"attachments,omitempty"`
}

// SealEnvelopeV2 encrypts privatePlaintext using a fresh 256-bit DEK and wraps
// that DEK for every recipient using ephemeral X25519 ECDH + HKDF-SHA256 + AES-256-GCM.
// The public_projection, session_binding, policy_digest, and snapshot_digest are
// cryptographically authenticated as GCM AAD.
func SealEnvelopeV2(
	privatePlaintext []byte,
	publicProjection any,
	binding *SessionSnapshotBinding,
	policyDigest string,
	recipients []*ViewingRecipient,
) (*PrivacyEnvelopeV2, error) {
	if len(privatePlaintext) > MaxPrivateBytes {
		return nil, fmt.Errorf("%w: private payload exceeds %d bytes", ErrInvalidEnvelope, MaxPrivateBytes)
	}
	if len(recipients) == 0 {
		return nil, fmt.Errorf("%w: at least one viewing recipient is required", ErrInvalidEnvelope)
	}
	if binding != nil {
		if err := binding.Validate(); err != nil {
			return nil, err
		}
	}

	var pubRaw json.RawMessage
	if publicProjection == nil {
		pubRaw = json.RawMessage(`{}`)
	} else if raw, ok := publicProjection.(json.RawMessage); ok && len(raw) > 0 {
		pubRaw = raw
	} else {
		b, err := json.Marshal(publicProjection)
		if err != nil {
			return nil, fmt.Errorf("privacy: marshal public_projection: %w", err)
		}
		pubRaw = json.RawMessage(b)
	}

	snapSum := sha256.Sum256(privatePlaintext)
	snapshotDigest := hex.EncodeToString(snapSum[:])
	if policyDigest == "" {
		pSum := sha256.Sum256([]byte("default-policy"))
		policyDigest = hex.EncodeToString(pSum[:])
	}

	dek, err := GenerateKey()
	if err != nil {
		return nil, err
	}
	defer zeroBytes(dek)

	aad, err := computeV2AAD(EnvelopeVersionV2, binding, policyDigest, snapshotDigest, pubRaw)
	if err != nil {
		return nil, err
	}

	block, err := aes.NewCipher(dek)
	if err != nil {
		return nil, fmt.Errorf("privacy: aes init: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("privacy: gcm init: %w", err)
	}
	nonce := make([]byte, NonceSize)
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, fmt.Errorf("privacy: nonce gen: %w", err)
	}
	ct := gcm.Seal(nil, nonce, privatePlaintext, aad)

	wrapped := make([]WrappedObjectKey, 0, len(recipients))
	seen := make(map[string]struct{}, len(recipients))
	for _, r := range recipients {
		if r == nil || r.PublicKey == nil || strings.TrimSpace(r.ID) == "" {
			return nil, ErrInvalidPublicKey
		}
		if _, dup := seen[r.ID]; dup {
			continue
		}
		seen[r.ID] = struct{}{}
		wk, err := wrapDEKForRecipient(dek, r)
		if err != nil {
			return nil, err
		}
		wrapped = append(wrapped, wk)
	}

	return &PrivacyEnvelopeV2{
		FormatVersion:    EnvelopeVersionV2,
		SessionBinding:   binding,
		PolicyDigest:     policyDigest,
		SnapshotDigest:   snapshotDigest,
		PublicProjection: pubRaw,
		PrivatePayload: EncryptedPrivatePayload{
			Algorithm:   "aes-256-gcm",
			Nonce:       base64.StdEncoding.EncodeToString(nonce),
			Ciphertext:  base64.StdEncoding.EncodeToString(ct),
			WrappedKeys: wrapped,
		},
	}, nil
}

// OpenEnvelopeV2 unwraps the object DEK using kp's X25519 private key and
// authenticates & decrypts the private payload against the envelope's header and public_projection.
func OpenEnvelopeV2(env *PrivacyEnvelopeV2, kp *ViewingKeyPair) ([]byte, error) {
	if env == nil {
		return nil, fmt.Errorf("%w: nil v2 envelope", ErrInvalidEnvelope)
	}
	if kp == nil || kp.PrivateKey == nil {
		return nil, ErrInvalidPrivateKey
	}
	if env.FormatVersion != EnvelopeVersionV2 {
		return nil, fmt.Errorf("%w: unsupported format_version %d", ErrInvalidEnvelope, env.FormatVersion)
	}
	if !strings.EqualFold(env.PrivatePayload.Algorithm, "aes-256-gcm") {
		return nil, fmt.Errorf("%w: unsupported payload algorithm %q", ErrInvalidEnvelope, env.PrivatePayload.Algorithm)
	}
	if env.SessionBinding != nil {
		if err := env.SessionBinding.Validate(); err != nil {
			return nil, err
		}
	}

	var matched *WrappedObjectKey
	for i := range env.PrivatePayload.WrappedKeys {
		if env.PrivatePayload.WrappedKeys[i].Recipient == kp.ID {
			matched = &env.PrivatePayload.WrappedKeys[i]
			break
		}
	}
	if matched == nil {
		return nil, ErrNoMatchingRecipient
	}

	dek, err := unwrapDEKForRecipient(matched, kp)
	if err != nil {
		return nil, err
	}
	defer zeroBytes(dek)

	nonce, err := decodeBase64Flexible(env.PrivatePayload.Nonce)
	if err != nil || len(nonce) != NonceSize {
		return nil, fmt.Errorf("%w: invalid payload nonce", ErrInvalidEnvelope)
	}
	ct, err := decodeBase64Flexible(env.PrivatePayload.Ciphertext)
	if err != nil || len(ct) < 16 {
		return nil, fmt.Errorf("%w: invalid payload ciphertext", ErrInvalidEnvelope)
	}

	aad, err := computeV2AAD(env.FormatVersion, env.SessionBinding, env.PolicyDigest, env.SnapshotDigest, env.PublicProjection)
	if err != nil {
		return nil, err
	}

	block, err := aes.NewCipher(dek)
	if err != nil {
		return nil, fmt.Errorf("privacy: aes init: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("privacy: gcm init: %w", err)
	}
	plain, err := gcm.Open(nil, nonce, ct, aad)
	if err != nil {
		return nil, ErrDecryptFailed
	}
	if env.SnapshotDigest != "" {
		sum := sha256.Sum256(plain)
		if hex.EncodeToString(sum[:]) != env.SnapshotDigest {
			return nil, fmt.Errorf("%w: snapshot digest mismatch", ErrDecryptFailed)
		}
	}
	return plain, nil
}

// DecryptAnyEnvelope decrypts either a v1 symmetric Envelope (using v1Key) or a v2
// hybrid PrivacyEnvelopeV2 (using v2Key), preserving full backward compatibility.
func DecryptAnyEnvelope(rawJSON []byte, v1Key []byte, v2Key *ViewingKeyPair) ([]byte, int, error) {
	if len(rawJSON) == 0 {
		return nil, 0, fmt.Errorf("%w: empty input", ErrInvalidEnvelope)
	}
	if len(rawJSON) > MaxEnvelopeBytes {
		return nil, 0, fmt.Errorf("%w: envelope exceeds max bytes", ErrInvalidEnvelope)
	}
	var probe struct {
		Version       int `json:"version"`
		FormatVersion int `json:"format_version"`
	}
	if err := json.Unmarshal(rawJSON, &probe); err != nil {
		return nil, 0, fmt.Errorf("%w: %v", ErrInvalidEnvelope, err)
	}
	if probe.FormatVersion == EnvelopeVersionV2 {
		var env2 PrivacyEnvelopeV2
		if err := json.Unmarshal(rawJSON, &env2); err != nil {
			return nil, 0, fmt.Errorf("%w: %v", ErrInvalidEnvelope, err)
		}
		plain, err := OpenEnvelopeV2(&env2, v2Key)
		return plain, EnvelopeVersionV2, err
	}
	if probe.Version == EnvelopeVersion {
		var env1 Envelope
		if err := json.Unmarshal(rawJSON, &env1); err != nil {
			return nil, 0, fmt.Errorf("%w: %v", ErrInvalidEnvelope, err)
		}
		plain, err := DecryptEnvelope(&env1, v1Key)
		return plain, EnvelopeVersion, err
	}
	return nil, 0, fmt.Errorf("%w: unrecognized envelope version", ErrInvalidEnvelope)
}

func wrapDEKForRecipient(dek []byte, r *ViewingRecipient) (WrappedObjectKey, error) {
	ephemPriv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return WrappedObjectKey{}, fmt.Errorf("privacy: generate ephemeral X25519 key: %w", err)
	}
	shared, err := ephemPriv.ECDH(r.PublicKey)
	if err != nil {
		return WrappedObjectKey{}, fmt.Errorf("privacy: X25519 ECDH failed: %w", err)
	}
	defer zeroBytes(shared)

	kek := deriveWrapKey(shared, r.ID, ephemPriv.PublicKey().Bytes(), r.PublicKey.Bytes())
	defer zeroBytes(kek)

	block, err := aes.NewCipher(kek)
	if err != nil {
		return WrappedObjectKey{}, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return WrappedObjectKey{}, err
	}
	nonce := make([]byte, NonceSize)
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return WrappedObjectKey{}, err
	}
	aad := []byte(r.ID + "\x00" + WrapAlgorithmX25519)
	ct := gcm.Seal(nil, nonce, dek, aad)

	return WrappedObjectKey{
		Recipient:          r.ID,
		Algorithm:          WrapAlgorithmX25519,
		EphemeralPublicKey: base64.StdEncoding.EncodeToString(ephemPriv.PublicKey().Bytes()),
		Nonce:              base64.StdEncoding.EncodeToString(nonce),
		Ciphertext:         base64.StdEncoding.EncodeToString(ct),
	}, nil
}

func unwrapDEKForRecipient(wk *WrappedObjectKey, kp *ViewingKeyPair) ([]byte, error) {
	if wk.Algorithm != WrapAlgorithmX25519 {
		return nil, fmt.Errorf("%w: unsupported wrap algorithm %q", ErrInvalidEnvelope, wk.Algorithm)
	}
	ephemBytes, err := decodeBase64Flexible(wk.EphemeralPublicKey)
	if err != nil || len(ephemBytes) != 32 {
		return nil, fmt.Errorf("%w: invalid ephemeral public key", ErrInvalidEnvelope)
	}
	ephemPub, err := ecdh.X25519().NewPublicKey(ephemBytes)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid ephemeral public key", ErrInvalidEnvelope)
	}
	shared, err := kp.PrivateKey.ECDH(ephemPub)
	if err != nil {
		return nil, ErrDecryptFailed
	}
	defer zeroBytes(shared)

	kek := deriveWrapKey(shared, kp.ID, ephemPub.Bytes(), kp.PublicKey.Bytes())
	defer zeroBytes(kek)

	nonce, err := decodeBase64Flexible(wk.Nonce)
	if err != nil || len(nonce) != NonceSize {
		return nil, fmt.Errorf("%w: invalid wrap nonce", ErrInvalidEnvelope)
	}
	ct, err := decodeBase64Flexible(wk.Ciphertext)
	if err != nil || len(ct) < 16 {
		return nil, fmt.Errorf("%w: invalid wrap ciphertext", ErrInvalidEnvelope)
	}

	block, err := aes.NewCipher(kek)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	aad := []byte(kp.ID + "\x00" + WrapAlgorithmX25519)
	dek, err := gcm.Open(nil, nonce, ct, aad)
	if err != nil || len(dek) != KeySize {
		return nil, ErrDecryptFailed
	}
	return dek, nil
}

// deriveWrapKey derives a 32-byte KEK using HKDF-SHA256 (extract + single-block expand)
// over the X25519 shared secret, recipient ID, ephemeral public key, and recipient public key.
func deriveWrapKey(shared []byte, recipientID string, ephemPub, recipPub []byte) []byte {
	// HKDF-Extract with domain salt.
	extract := hmac.New(sha256.New, []byte(wrapKDFInfo))
	_, _ = extract.Write(shared)
	prk := extract.Sum(nil)

	// HKDF-Expand (1 block = 32 bytes).
	expand := hmac.New(sha256.New, prk)
	_, _ = expand.Write([]byte(recipientID))
	_, _ = expand.Write([]byte{0})
	_, _ = expand.Write(ephemPub)
	_, _ = expand.Write(recipPub)
	_, _ = expand.Write([]byte{1})
	return expand.Sum(nil)
}

func computeV2AAD(formatVersion int, binding *SessionSnapshotBinding, policyDigest, snapshotDigest string, publicProjection json.RawMessage) ([]byte, error) {
	header := struct {
		FormatVersion    int                     `json:"format_version"`
		SessionBinding   *SessionSnapshotBinding `json:"session_binding,omitempty"`
		PolicyDigest     string                  `json:"policy_digest"`
		SnapshotDigest   string                  `json:"snapshot_digest"`
		PublicProjection json.RawMessage         `json:"public_projection"`
	}{
		FormatVersion:    formatVersion,
		SessionBinding:   binding,
		PolicyDigest:     policyDigest,
		SnapshotDigest:   snapshotDigest,
		PublicProjection: publicProjection,
	}
	raw, err := json.Marshal(header)
	if err != nil {
		return nil, fmt.Errorf("privacy: marshal v2 AAD: %w", err)
	}
	sum := sha256.Sum256(raw)
	return sum[:], nil
}

func decodeBase64Flexible(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	if b, err := base64.StdEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	return base64.RawURLEncoding.DecodeString(s)
}

func zeroBytes(b []byte) {
	for i := range b {
		b[i] = 0
	}
}
