// Package infra provides cross-domain infrastructure: path resolution,
// credentials storage, file locking, and git subprocess execution.
package infra

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	// DefaultHubURL is the built-in AgentGit Hub endpoint.
	DefaultHubURL = "https://agent-git.com"
)

// UserHome returns the user's home directory, preferring HOME on all platforms
// and falling back to os.UserHomeDir().
func UserHome() (string, error) {
	if h := strings.TrimSpace(os.Getenv("HOME")); h != "" {
		return h, nil
	}
	h, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(h) == "" {
		return "", errors.New("no user home directory is set")
	}
	return h, nil
}

// AgitHome returns $AGIT_HOME if set and non-empty, otherwise ~/.agit.
func AgitHome() (string, error) {
	if h := strings.TrimSpace(os.Getenv("AGIT_HOME")); h != "" {
		return h, nil
	}
	home, err := UserHome()
	if err != nil {
		return "", fmt.Errorf("cannot locate agit home: %w", err)
	}
	return filepath.Join(home, ".agit"), nil
}

// StoreRoot returns $AGIT_HOME/store.
func StoreRoot() (string, error) {
	h, err := AgitHome()
	if err != nil {
		return "", err
	}
	return filepath.Join(h, "store"), nil
}

// ReposDir returns $AGIT_HOME/repos.
func ReposDir() (string, error) {
	h, err := AgitHome()
	if err != nil {
		return "", err
	}
	return filepath.Join(h, "repos"), nil
}

// ValidatePathSegment validates a single path segment (e.g., owner, repo, or org)
// against traversal, option injection, path separators, and control characters.
func ValidatePathSegment(seg string) error {
	if seg == "" || seg == "." || seg == ".." || strings.HasPrefix(seg, "-") {
		return fmt.Errorf("invalid path segment %q", seg)
	}
	if strings.ContainsAny(seg, "/\\") {
		return fmt.Errorf("invalid path segment %q", seg)
	}
	for i := 0; i < len(seg); i++ {
		if seg[i] < 0x20 || seg[i] == 0x7f {
			return fmt.Errorf("invalid path segment %q: contains control character", seg)
		}
	}
	return nil
}

// RepoDir returns $AGIT_HOME/repos/<owner>/<name>.
func RepoDir(owner, name string) (string, error) {
	if err := ValidatePathSegment(owner); err != nil {
		return "", fmt.Errorf("invalid repository coordinates %q/%q", owner, name)
	}
	if err := ValidatePathSegment(name); err != nil {
		return "", fmt.Errorf("invalid repository coordinates %q/%q", owner, name)
	}
	dir, err := ReposDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, owner, name), nil
}

// ConfigPath returns $AGIT_HOME/config.json.
func ConfigPath() (string, error) {
	h, err := AgitHome()
	if err != nil {
		return "", err
	}
	return filepath.Join(h, "config.json"), nil
}

// KeysDir returns $AGIT_HOME/keys.
func KeysDir() (string, error) {
	h, err := AgitHome()
	if err != nil {
		return "", err
	}
	return filepath.Join(h, "keys"), nil
}

// EnsureStateDir creates a private state directory with 0700 permissions.
func EnsureStateDir(path string) error {
	return os.MkdirAll(path, 0o700)
}

// WriteStateFile atomically writes a private state file with 0600 permissions.
func WriteStateFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := EnsureStateDir(dir); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// Config holds user-configurable agit settings persisted in $AGIT_HOME/config.json.
type Config struct {
	HubURL         string            `json:"hub_url,omitempty"`
	DefaultRuntime string            `json:"default_runtime,omitempty"`
	DefaultRepo    string            `json:"default_repo,omitempty"`
	AutoPush       bool              `json:"auto_push,omitempty"`
	Extra          map[string]string `json:"extra,omitempty"`
}

// LoadConfig reads $AGIT_HOME/config.json, returning defaults when absent.
func LoadConfig() (*Config, error) {
	p, err := ConfigPath()
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return &Config{}, nil
	}
	if err != nil {
		return nil, err
	}
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("invalid config.json: %w", err)
	}
	return &cfg, nil
}

// SaveConfig persists $AGIT_HOME/config.json.
func SaveConfig(cfg *Config) error {
	p, err := ConfigPath()
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return WriteStateFile(p, data)
}

// HubURL resolves the active Hub URL: AGIT_HUB_URL env > config.json > DefaultHubURL.
func HubURL() string {
	if env := strings.TrimSpace(os.Getenv("AGIT_HUB_URL")); env != "" {
		return strings.TrimRight(env, "/")
	}
	if cfg, err := LoadConfig(); err == nil && strings.TrimSpace(cfg.HubURL) != "" {
		return strings.TrimRight(strings.TrimSpace(cfg.HubURL), "/")
	}
	return DefaultHubURL
}
