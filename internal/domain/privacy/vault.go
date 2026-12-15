package privacy

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/CeChat/agit-go/internal/domain/secrets"
	"github.com/CeChat/agit-go/internal/infra"
)

const (
	vaultFileName       = "secret-vault.json"
	vaultKeyFileName    = "vault.key"
	vaultFormatVer      = 1
	vaultAAD            = "agit-secret-vault-v1"
	pbkdf2Iterations    = 210_000
	minPBKDF2Iterations = 10_000
	maxPBKDF2Iterations = 5_000_000
	pbkdf2SaltSize      = 16
	kdfDeviceKey        = "device-key"
	kdfPBKDF2SHA256     = "pbkdf2-sha256"
)

// VaultEntry represents a single user-registered secret stored in the encrypted vault.
type VaultEntry struct {
	ID        string    `json:"id"`
	Label     string    `json:"label"`
	Value     string    `json:"value,omitempty"`
	Masked    string    `json:"masked,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

type vaultDiskFormat struct {
	Version    int       `json:"version"`
	KDF        string    `json:"kdf"`
	Salt       string    `json:"salt,omitempty"`
	Iterations int       `json:"iterations,omitempty"`
	Envelope   *Envelope `json:"envelope"`
}

type vaultPayload struct {
	Entries []VaultEntry `json:"entries"`
}

// Vault stores user-registered low-entropy secrets encrypted at rest in
// $AGIT_HOME/secret-vault.json. A Vault is safe for concurrent use.
type Vault struct {
	mu         sync.RWMutex
	vaultPath  string
	key        []byte
	kdf        string
	salt       []byte
	iterations int
	entries    []VaultEntry
}

// OpenVault opens (or initializes) the default local secret vault under $AGIT_HOME,
// using a device-local key stored at $AGIT_HOME/keys/vault.key (0600 permissions).
func OpenVault() (*Vault, error) {
	home, err := infra.AgitHome()
	if err != nil {
		return nil, err
	}
	return OpenVaultAt(home)
}

// OpenVaultAt opens (or initializes) a local secret vault under agitHome,
// storing the encrypted vault at <agitHome>/secret-vault.json and the device key
// at <agitHome>/keys/vault.key (0600 permissions).
func OpenVaultAt(agitHome string) (*Vault, error) {
	if strings.TrimSpace(agitHome) == "" {
		return nil, errors.New("privacy: agitHome must not be empty")
	}
	keyPath := filepath.Join(agitHome, "keys", vaultKeyFileName)
	key, err := loadOrCreateDeviceKey(keyPath)
	if err != nil {
		return nil, err
	}

	vaultPath := filepath.Join(agitHome, vaultFileName)
	v := &Vault{
		vaultPath: vaultPath,
		key:       key,
		kdf:       kdfDeviceKey,
	}
	if err := v.loadLocked(); err != nil {
		return nil, err
	}
	return v, nil
}

// OpenVaultWithPassphrase opens (or initializes) a passphrase-encrypted secret vault
// at vaultPath using PBKDF2-HMAC-SHA256 key derivation.
func OpenVaultWithPassphrase(vaultPath, passphrase string) (*Vault, error) {
	if strings.TrimSpace(vaultPath) == "" {
		return nil, errors.New("privacy: vaultPath must not be empty")
	}
	if passphrase == "" {
		return nil, errors.New("privacy: passphrase must not be empty")
	}

	data, err := os.ReadFile(vaultPath)
	if errors.Is(err, os.ErrNotExist) {
		salt := make([]byte, pbkdf2SaltSize)
		if _, rerr := io.ReadFull(rand.Reader, salt); rerr != nil {
			return nil, fmt.Errorf("privacy: failed to generate vault salt: %w", rerr)
		}
		key, kerr := pbkdf2.Key(sha256.New, passphrase, salt, pbkdf2Iterations, KeySize)
		if kerr != nil {
			return nil, fmt.Errorf("privacy: key derivation failed: %w", kerr)
		}
		return &Vault{
			vaultPath:  vaultPath,
			key:        key,
			kdf:        kdfPBKDF2SHA256,
			salt:       salt,
			iterations: pbkdf2Iterations,
		}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("privacy: failed to read vault: %w", err)
	}

	var disk vaultDiskFormat
	if err := json.Unmarshal(data, &disk); err != nil {
		return nil, fmt.Errorf("privacy: corrupted vault file: %w", err)
	}
	if disk.KDF != kdfPBKDF2SHA256 {
		return nil, fmt.Errorf("privacy: vault uses %q, not passphrase KDF", disk.KDF)
	}
	salt, err := base64.RawURLEncoding.DecodeString(disk.Salt)
	if err != nil || len(salt) < 8 {
		return nil, errors.New("privacy: invalid vault salt")
	}
	iters := disk.Iterations
	if iters == 0 {
		iters = pbkdf2Iterations
	}
	if iters < minPBKDF2Iterations {
		return nil, fmt.Errorf("privacy: PBKDF2 iterations %d below minimum %d", iters, minPBKDF2Iterations)
	}
	if iters > maxPBKDF2Iterations {
		return nil, fmt.Errorf("privacy: PBKDF2 iterations %d exceeds maximum %d", iters, maxPBKDF2Iterations)
	}
	key, err := pbkdf2.Key(sha256.New, passphrase, salt, iters, KeySize)
	if err != nil {
		return nil, fmt.Errorf("privacy: key derivation failed: %w", err)
	}

	v := &Vault{
		vaultPath:  vaultPath,
		key:        key,
		kdf:        kdfPBKDF2SHA256,
		salt:       salt,
		iterations: iters,
	}
	if err := v.decryptDiskLocked(&disk); err != nil {
		return nil, err
	}
	return v, nil
}

// Add registers a secret in the vault (updating any existing entry with the same
// label or identical value) and persists the encrypted vault to disk.
func (v *Vault) Add(label, value string) (VaultEntry, error) {
	label = strings.TrimSpace(label)
	if value == "" {
		return VaultEntry{}, errors.New("privacy: secret value must not be empty")
	}
	if label == "" {
		label = "secret"
	}

	v.mu.Lock()
	defer v.mu.Unlock()

	id := entryID(label, value)
	now := time.Now().UTC()

	next := make([]VaultEntry, len(v.entries))
	copy(next, v.entries)

	entry := VaultEntry{
		ID:        id,
		Label:     label,
		Value:     value,
		Masked:    secrets.MaskSecret(value),
		CreatedAt: now,
	}

	updated := false
	for i := range next {
		if next[i].Label == label || next[i].Value == value {
			next[i] = entry
			updated = true
			break
		}
	}
	if !updated {
		next = append(next, entry)
	}

	if err := v.saveEntriesLocked(next); err != nil {
		return VaultEntry{}, err
	}
	v.entries = next

	// Return entry without exposing raw value in metadata.
	entry.Value = ""
	return entry, nil
}

// Remove deletes a secret by ID or label and persists the updated vault.
// It reports whether an entry was removed.
func (v *Vault) Remove(idOrLabel string) (bool, error) {
	target := strings.TrimSpace(idOrLabel)
	if target == "" {
		return false, nil
	}

	v.mu.Lock()
	defer v.mu.Unlock()

	kept := make([]VaultEntry, 0, len(v.entries))
	removed := false
	for _, e := range v.entries {
		if e.ID == target || e.Label == target {
			removed = true
			continue
		}
		kept = append(kept, e)
	}
	if !removed {
		return false, nil
	}

	if err := v.saveEntriesLocked(kept); err != nil {
		return false, err
	}
	v.entries = kept
	return true, nil
}

// List returns metadata for all registered secrets in deterministic label order.
// Raw secret values are intentionally omitted; use Values() when feeding a scanner.
func (v *Vault) List() ([]VaultEntry, error) {
	v.mu.RLock()
	defer v.mu.RUnlock()

	out := make([]VaultEntry, len(v.entries))
	for i, e := range v.entries {
		masked := e.Masked
		if masked == "" {
			masked = secrets.MaskSecret(e.Value)
		}
		out[i] = VaultEntry{
			ID:        e.ID,
			Label:     e.Label,
			Masked:    masked,
			CreatedAt: e.CreatedAt,
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Label != out[j].Label {
			return out[i].Label < out[j].Label
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// Values returns all decrypted secret values stored in the vault.
func (v *Vault) Values() ([]string, error) {
	v.mu.RLock()
	defer v.mu.RUnlock()

	vals := make([]string, 0, len(v.entries))
	for _, e := range v.entries {
		if e.Value != "" {
			vals = append(vals, e.Value)
		}
	}
	return vals, nil
}

func (v *Vault) loadLocked() error {
	data, err := os.ReadFile(v.vaultPath)
	if errors.Is(err, os.ErrNotExist) {
		v.entries = nil
		return nil
	}
	if err != nil {
		return fmt.Errorf("privacy: failed to read vault: %w", err)
	}
	var disk vaultDiskFormat
	if err := json.Unmarshal(data, &disk); err != nil {
		return fmt.Errorf("privacy: corrupted vault file: %w", err)
	}
	if disk.KDF != kdfDeviceKey {
		return fmt.Errorf("privacy: vault uses %q, expected %q", disk.KDF, kdfDeviceKey)
	}
	return v.decryptDiskLocked(&disk)
}

func (v *Vault) decryptDiskLocked(disk *vaultDiskFormat) error {
	if disk.Version != vaultFormatVer {
		return fmt.Errorf("privacy: unsupported vault version %d", disk.Version)
	}
	if disk.Envelope == nil {
		return errors.New("privacy: vault missing encrypted envelope")
	}
	plain, err := DecryptEnvelopeWithAAD(disk.Envelope, v.key, []byte(vaultAAD))
	if err != nil {
		return fmt.Errorf("privacy: failed to unlock vault: %w", err)
	}
	var payload vaultPayload
	if err := json.Unmarshal(plain, &payload); err != nil {
		return fmt.Errorf("privacy: corrupted vault payload: %w", err)
	}
	v.entries = payload.Entries
	return nil
}

func (v *Vault) saveLocked() error {
	return v.saveEntriesLocked(v.entries)
}

func (v *Vault) saveEntriesLocked(entries []VaultEntry) error {
	plain, err := json.Marshal(vaultPayload{Entries: entries})
	if err != nil {
		return fmt.Errorf("privacy: failed to marshal vault payload: %w", err)
	}
	env, err := EncryptEnvelope(plain, v.key, []byte(vaultAAD))
	if err != nil {
		return fmt.Errorf("privacy: failed to encrypt vault: %w", err)
	}
	disk := vaultDiskFormat{
		Version:  vaultFormatVer,
		KDF:      v.kdf,
		Envelope: env,
	}
	if v.kdf == kdfPBKDF2SHA256 {
		disk.Salt = base64.RawURLEncoding.EncodeToString(v.salt)
		disk.Iterations = v.iterations
	}
	data, err := json.MarshalIndent(disk, "", "  ")
	if err != nil {
		return fmt.Errorf("privacy: failed to marshal vault file: %w", err)
	}
	data = append(data, '\n')
	return infra.WriteStateFile(v.vaultPath, data)
}

func loadOrCreateDeviceKey(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err == nil {
		raw := strings.TrimSpace(string(data))
		key, decErr := base64.RawURLEncoding.DecodeString(raw)
		if decErr != nil || len(key) != KeySize {
			return nil, fmt.Errorf("privacy: invalid device vault key at %s", path)
		}
		return key, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("privacy: failed to read device vault key: %w", err)
	}

	key, err := GenerateKey()
	if err != nil {
		return nil, err
	}
	encoded := base64.RawURLEncoding.EncodeToString(key) + "\n"
	if err := infra.WriteStateFile(path, []byte(encoded)); err != nil {
		return nil, fmt.Errorf("privacy: failed to write device vault key: %w", err)
	}
	return key, nil
}

func entryID(label, value string) string {
	h := sha256.Sum256([]byte(label + "\x00" + value))
	return hex.EncodeToString(h[:8])
}
