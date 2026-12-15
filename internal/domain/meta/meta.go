// Package meta defines session metadata and Ed25519 signing/verification
// backed by a per-machine signing key stored in $AGIT_HOME/keys/signing.key.
package meta

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/CeChat/agit-go/internal/infra"
)

const (
	// CurrentVersion is the v1 session metadata schema version.
	CurrentVersion = 1
	signingKeyFile = "signing.key"
)

// SessionMeta captures metadata and cryptographic provenance for a stored session.
type SessionMeta struct {
	Version      int    `json:"version"`
	SessionID    string `json:"session_id"`
	Runtime      string `json:"runtime"`
	Cwd          string `json:"cwd,omitempty"`
	Title        string `json:"title,omitempty"`
	Author       string `json:"author,omitempty"`
	Repo         string `json:"repo,omitempty"`
	Branch       string `json:"branch,omitempty"`
	TurnCount    int    `json:"turn_count"`
	EventCount   int    `json:"event_count"`
	HeadTurnHash string `json:"head_turn_hash,omitempty"`
	CreatedAt    string `json:"created_at,omitempty"`
	UpdatedAt    string `json:"updated_at,omitempty"`
	Signature    string `json:"signature,omitempty"`
	PublicKey    string `json:"public_key,omitempty"`
}

// SigningKeyPath returns $AGIT_HOME/keys/signing.key.
func SigningKeyPath() (string, error) {
	dir, err := infra.KeysDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, signingKeyFile), nil
}

// LoadOrGenerateKey loads the machine Ed25519 signing key from
// $AGIT_HOME/keys/signing.key, generating and persisting a new key with 0600
// permissions if it does not yet exist.
func LoadOrGenerateKey() (ed25519.PrivateKey, error) {
	path, err := SigningKeyPath()
	if err != nil {
		return nil, err
	}
	return LoadOrGenerateKeyAt(path)
}

// LoadOrGenerateKeyAt loads or creates an Ed25519 signing key at the given path
// with 0600 permissions.
func LoadOrGenerateKeyAt(path string) (ed25519.PrivateKey, error) {
	data, err := os.ReadFile(path)
	if err == nil {
		return parsePrivateKey(data)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read signing key %s: %w", path, err)
	}

	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate ed25519 key: %w", err)
	}

	encoded := hex.EncodeToString(priv.Seed()) + "\n"
	if err := infra.WriteStateFile(path, []byte(encoded)); err != nil {
		return nil, fmt.Errorf("write signing key %s: %w", path, err)
	}
	return priv, nil
}

// Sign signs m using the machine Ed25519 key in $AGIT_HOME/keys/signing.key,
// populating m.PublicKey and m.Signature (base64 standard encoding).
func Sign(m *SessionMeta) error {
	if m == nil {
		return errors.New("nil session metadata")
	}
	priv, err := LoadOrGenerateKey()
	if err != nil {
		return err
	}
	return SignWithKey(m, priv)
}

// SignWithKey signs m using the provided Ed25519 private key.
func SignWithKey(m *SessionMeta, priv ed25519.PrivateKey) error {
	if m == nil {
		return errors.New("nil session metadata")
	}
	if len(priv) != ed25519.PrivateKeySize {
		return fmt.Errorf("invalid ed25519 private key length %d", len(priv))
	}
	if m.Version == 0 {
		m.Version = CurrentVersion
	}

	pub := priv.Public().(ed25519.PublicKey)
	m.PublicKey = base64.StdEncoding.EncodeToString(pub)

	payload, err := signingPayload(m)
	if err != nil {
		return err
	}
	sig := ed25519.Sign(priv, payload)
	m.Signature = base64.StdEncoding.EncodeToString(sig)
	return nil
}

// Verify verifies m.Signature against m.PublicKey over the canonical metadata payload.
func Verify(m *SessionMeta) (bool, error) {
	if m == nil {
		return false, errors.New("nil session metadata")
	}
	if strings.TrimSpace(m.PublicKey) == "" {
		return false, errors.New("missing public_key")
	}
	if strings.TrimSpace(m.Signature) == "" {
		return false, errors.New("missing signature")
	}

	pubBytes, err := base64.StdEncoding.DecodeString(strings.TrimSpace(m.PublicKey))
	if err != nil {
		return false, fmt.Errorf("decode public_key: %w", err)
	}
	if len(pubBytes) != ed25519.PublicKeySize {
		return false, fmt.Errorf("invalid ed25519 public key length %d", len(pubBytes))
	}

	sigBytes, err := base64.StdEncoding.DecodeString(strings.TrimSpace(m.Signature))
	if err != nil {
		return false, fmt.Errorf("decode signature: %w", err)
	}
	if len(sigBytes) != ed25519.SignatureSize {
		return false, fmt.Errorf("invalid ed25519 signature length %d", len(sigBytes))
	}

	payload, err := signingPayload(m)
	if err != nil {
		return false, err
	}
	return ed25519.Verify(ed25519.PublicKey(pubBytes), payload, sigBytes), nil
}

// signingPayload produces a deterministic JSON representation of SessionMeta
// with Signature cleared (while retaining PublicKey so the key is bound to the signature).
func signingPayload(m *SessionMeta) ([]byte, error) {
	cp := *m
	cp.Signature = ""
	return json.Marshal(cp)
}

func parsePrivateKey(data []byte) (ed25519.PrivateKey, error) {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" {
		return nil, errors.New("empty signing key file")
	}
	raw, err := hex.DecodeString(trimmed)
	if err != nil {
		// Fall back to base64 if not hex.
		raw, err = base64.StdEncoding.DecodeString(trimmed)
		if err != nil {
			return nil, fmt.Errorf("decode signing key: %w", err)
		}
	}
	switch len(raw) {
	case ed25519.SeedSize:
		return ed25519.NewKeyFromSeed(raw), nil
	case ed25519.PrivateKeySize:
		return ed25519.PrivateKey(raw), nil
	default:
		return nil, fmt.Errorf("unexpected signing key size %d bytes", len(raw))
	}
}
