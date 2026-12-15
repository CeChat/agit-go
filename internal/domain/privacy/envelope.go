// Package privacy implements authenticated Privacy Envelopes (WebCrypto-compatible
// AES-256-GCM), an encrypted local secret vault, and fail-closed privacy policies.
package privacy

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"strings"
)

const (
	// EnvelopeVersion is the current Privacy Envelope wire format version.
	EnvelopeVersion = 1

	// AlgorithmAES256GCM is the WebCrypto-compatible AEAD algorithm identifier.
	AlgorithmAES256GCM = "AES-256-GCM"

	// KeySize is the AES-256 key length in bytes.
	KeySize = 32

	// NonceSize is the standard 96-bit GCM IV/nonce length in bytes.
	NonceSize = 12
)

var (
	ErrInvalidKey       = errors.New("privacy: invalid encryption key (must be 32 bytes)")
	ErrInvalidEnvelope  = errors.New("privacy: invalid envelope")
	ErrKeyMismatch      = errors.New("privacy: key ID mismatch")
	ErrDecryptFailed    = errors.New("privacy: authentication or decryption failed")
	ErrInvalidFragment  = errors.New("privacy: invalid key fragment")
)

// Envelope is a WebCrypto-compatible AES-256-GCM authenticated encryption envelope.
// Nonce, Ciphertext (ciphertext || 16-byte GCM tag), and AAD are encoded with
// unpadded base64url (RFC 4648 §5) for safe JSON and URL transport.
type Envelope struct {
	Version    int    `json:"version"`
	Algorithm  string `json:"algorithm"`
	Nonce      string `json:"nonce"`
	Ciphertext string `json:"ciphertext"`
	AAD        string `json:"aad,omitempty"`
	KeyID      string `json:"key_id,omitempty"`
}

// GenerateKey generates a cryptographically random 256-bit AES key.
func GenerateKey() ([]byte, error) {
	key := make([]byte, KeySize)
	if _, err := io.ReadFull(rand.Reader, key); err != nil {
		return nil, fmt.Errorf("privacy: failed to generate random key: %w", err)
	}
	return key, nil
}

// KeyID computes a short, deterministic, non-secret identifier for a 32-byte key
// (base64url of the first 8 bytes of SHA-256(key)).
func KeyID(key []byte) (string, error) {
	if len(key) != KeySize {
		return "", ErrInvalidKey
	}
	sum := sha256.Sum256(key)
	return base64.RawURLEncoding.EncodeToString(sum[:8]), nil
}

// EncryptEnvelope encrypts plaintext with AES-256-GCM using a fresh 96-bit random
// nonce and optional associated authenticated data (aad).
func EncryptEnvelope(plaintext, key, aad []byte) (*Envelope, error) {
	if len(key) != KeySize {
		return nil, ErrInvalidKey
	}

	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("privacy: cipher init failed: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("privacy: GCM init failed: %w", err)
	}

	nonce := make([]byte, NonceSize)
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, fmt.Errorf("privacy: nonce generation failed: %w", err)
	}

	ciphertext := gcm.Seal(nil, nonce, plaintext, aad)
	kid, err := KeyID(key)
	if err != nil {
		return nil, err
	}

	env := &Envelope{
		Version:    EnvelopeVersion,
		Algorithm:  AlgorithmAES256GCM,
		Nonce:      base64.RawURLEncoding.EncodeToString(nonce),
		Ciphertext: base64.RawURLEncoding.EncodeToString(ciphertext),
		KeyID:      kid,
	}
	if len(aad) > 0 {
		env.AAD = base64.RawURLEncoding.EncodeToString(aad)
	}
	return env, nil
}

// DecryptEnvelope authenticates and decrypts an Envelope with key.
func DecryptEnvelope(env *Envelope, key []byte) ([]byte, error) {
	return decryptEnvelope(env, key, false, nil)
}

// DecryptEnvelopeWithAAD authenticates and decrypts an Envelope with key,
// verifying that the envelope's AAD matches expectedAAD.
func DecryptEnvelopeWithAAD(env *Envelope, key, expectedAAD []byte) ([]byte, error) {
	return decryptEnvelope(env, key, true, expectedAAD)
}

func decryptEnvelope(env *Envelope, key []byte, checkAAD bool, expectedAAD []byte) ([]byte, error) {
	if env == nil {
		return nil, fmt.Errorf("%w: nil envelope", ErrInvalidEnvelope)
	}
	if len(key) != KeySize {
		return nil, ErrInvalidKey
	}
	if env.Version != EnvelopeVersion {
		return nil, fmt.Errorf("%w: unsupported version %d", ErrInvalidEnvelope, env.Version)
	}
	if env.Algorithm != AlgorithmAES256GCM {
		return nil, fmt.Errorf("%w: unsupported algorithm %q", ErrInvalidEnvelope, env.Algorithm)
	}

	if env.KeyID != "" {
		kid, err := KeyID(key)
		if err != nil {
			return nil, err
		}
		if kid != env.KeyID {
			return nil, ErrKeyMismatch
		}
	}

	nonce, err := base64.RawURLEncoding.DecodeString(env.Nonce)
	if err != nil || len(nonce) != NonceSize {
		return nil, fmt.Errorf("%w: invalid nonce", ErrInvalidEnvelope)
	}

	ciphertext, err := base64.RawURLEncoding.DecodeString(env.Ciphertext)
	if err != nil || len(ciphertext) < 16 {
		return nil, fmt.Errorf("%w: invalid ciphertext", ErrInvalidEnvelope)
	}

	var aad []byte
	if env.AAD != "" {
		aad, err = base64.RawURLEncoding.DecodeString(env.AAD)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid AAD", ErrInvalidEnvelope)
		}
	}
	if checkAAD && !bytes.Equal(aad, expectedAAD) {
		return nil, fmt.Errorf("%w: AAD mismatch", ErrDecryptFailed)
	}

	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("privacy: cipher init failed: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("privacy: GCM init failed: %w", err)
	}

	plaintext, err := gcm.Open(nil, nonce, ciphertext, aad)
	if err != nil {
		return nil, ErrDecryptFailed
	}
	return plaintext, nil
}

// EncodeKeyFragment encodes a 32-byte key into a URL-fragment parameter ("k=<base64url>")
// suitable for share links where the fragment is never transmitted to servers.
func EncodeKeyFragment(key []byte) (string, error) {
	if len(key) != KeySize {
		return "", ErrInvalidKey
	}
	return "k=" + base64.RawURLEncoding.EncodeToString(key), nil
}

// DecodeKeyFragment decodes a key from a URL fragment ("#k=<base64url>", "k=<base64url>",
// a full share URL containing "#k=...", or a raw base64url key string).
func DecodeKeyFragment(fragment string) ([]byte, error) {
	s := strings.TrimSpace(fragment)
	if s == "" {
		return nil, ErrInvalidFragment
	}

	// If a full URL was passed, take everything after '#'.
	if idx := strings.IndexByte(s, '#'); idx >= 0 {
		s = s[idx+1:]
	}

	// Support query-like fragment parameters such as "k=...&v=1".
	raw := s
	if strings.Contains(s, "=") {
		found := false
		for _, part := range strings.Split(s, "&") {
			if strings.HasPrefix(part, "k=") {
				raw = strings.TrimPrefix(part, "k=")
				found = true
				break
			}
		}
		if !found {
			return nil, ErrInvalidFragment
		}
	}

	key, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil || len(key) != KeySize {
		return nil, ErrInvalidFragment
	}
	return key, nil
}
