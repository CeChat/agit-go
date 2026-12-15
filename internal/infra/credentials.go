package infra

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const credentialsLockTimeout = 10 * time.Second

// Credential stores authentication state for a Hub endpoint.
type Credential struct {
	Hub              string     `json:"hub"`
	AccessToken      string     `json:"access_token"`
	RefreshToken     string     `json:"refresh_token,omitempty"`
	Username         string     `json:"username,omitempty"`
	Email            string     `json:"email,omitempty"`
	ExpiresAt        *time.Time `json:"expires_at,omitempty"`
	RefreshExpiresAt *time.Time `json:"refresh_expires_at,omitempty"`
	UpdatedAt        time.Time  `json:"updated_at"`
}

// IsExpired reports whether the access token is past its expiration timestamp.
func (c *Credential) IsExpired(now time.Time) bool {
	if c == nil || c.ExpiresAt == nil {
		return false
	}
	return now.After(*c.ExpiresAt)
}

// NeedsRefresh reports whether the credential has a refresh token and its access
// token is expired or within leeway of expiring.
func (c *Credential) NeedsRefresh(now time.Time, leeway time.Duration) bool {
	if c == nil || strings.TrimSpace(c.RefreshToken) == "" || c.ExpiresAt == nil {
		return false
	}
	return now.Add(leeway).After(*c.ExpiresAt)
}

// CredentialStore maps canonical hub URLs to stored credentials.
type CredentialStore struct {
	Hubs map[string]*Credential `json:"hubs"`
}

// CredentialsPath returns $AGIT_HOME/credentials.json.
func CredentialsPath() (string, error) {
	h, err := AgitHome()
	if err != nil {
		return "", err
	}
	return filepath.Join(h, "credentials.json"), nil
}

// CredentialsLockPath returns $AGIT_HOME/credentials.lock.
func CredentialsLockPath() (string, error) {
	h, err := AgitHome()
	if err != nil {
		return "", err
	}
	return filepath.Join(h, "credentials.lock"), nil
}

// CanonicalHub normalizes a hub URL for credential lookup.
func CanonicalHub(hub string) string {
	return strings.TrimRight(strings.ToLower(strings.TrimSpace(hub)), "/")
}

// LoadCredentials reads all stored credentials.
func LoadCredentials() (*CredentialStore, error) {
	p, err := CredentialsPath()
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return &CredentialStore{Hubs: map[string]*Credential{}}, nil
	}
	if err != nil {
		return nil, err
	}
	var store CredentialStore
	if err := json.Unmarshal(data, &store); err != nil {
		return nil, fmt.Errorf("invalid credentials.json: %w", err)
	}
	if store.Hubs == nil {
		store.Hubs = map[string]*Credential{}
	}
	return &store, nil
}

// SaveCredentialUnlocked persists credentials for a hub assuming the caller
// already holds the file lock at CredentialsLockPath().
func SaveCredentialUnlocked(cred *Credential) error {
	if cred == nil || strings.TrimSpace(cred.Hub) == "" {
		return errors.New("credential hub is required")
	}
	store, err := LoadCredentials()
	if err != nil {
		return err
	}
	key := CanonicalHub(cred.Hub)
	cp := *cred
	cp.Hub = key
	if cp.UpdatedAt.IsZero() {
		cp.UpdatedAt = time.Now().UTC()
	}
	store.Hubs[key] = &cp
	data, err := json.MarshalIndent(store, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	p, err := CredentialsPath()
	if err != nil {
		return err
	}
	return WriteStateFile(p, data)
}

// SaveCredential stores or updates credentials for a hub under credentials.lock.
func SaveCredential(cred *Credential) error {
	if cred == nil || strings.TrimSpace(cred.Hub) == "" {
		return errors.New("credential hub is required")
	}
	lockPath, err := CredentialsLockPath()
	if err != nil {
		return err
	}
	lock, err := AcquireFileLock(lockPath, credentialsLockTimeout)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Release() }()
	return SaveCredentialUnlocked(cred)
}

// GetCredential retrieves credentials for the specified hub, checking AGIT_TOKEN first.
func GetCredential(hub string) (*Credential, error) {
	key := CanonicalHub(hub)
	if tok := strings.TrimSpace(os.Getenv("AGIT_TOKEN")); tok != "" {
		return &Credential{
			Hub:         key,
			AccessToken: tok,
			Username:    strings.TrimSpace(os.Getenv("AGIT_USER")),
			UpdatedAt:   time.Now().UTC(),
		}, nil
	}
	store, err := LoadCredentials()
	if err != nil {
		return nil, err
	}
	cred, ok := store.Hubs[key]
	if !ok {
		return nil, nil
	}
	return cred, nil
}

// DeleteCredential removes stored credentials for a hub under credentials.lock.
func DeleteCredential(hub string) error {
	lockPath, err := CredentialsLockPath()
	if err != nil {
		return err
	}
	lock, err := AcquireFileLock(lockPath, credentialsLockTimeout)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Release() }()

	store, err := LoadCredentials()
	if err != nil {
		return err
	}
	delete(store.Hubs, CanonicalHub(hub))
	data, err := json.MarshalIndent(store, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	p, err := CredentialsPath()
	if err != nil {
		return err
	}
	return WriteStateFile(p, data)
}
