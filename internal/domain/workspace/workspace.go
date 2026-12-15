// Package workspace manages the workspace binding registry in
// $AGIT_HOME/workspaces.json, mapping local project directories to AgentGit
// repositories, pinned branches, and auto-save settings.
package workspace

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/CeChat/agit-go/internal/infra"
)

const (
	workspacesFileName = "workspaces.json"
	lockFileName       = "workspaces.lock"
	lockTimeout        = 5 * time.Second
)

// Binding maps a local project directory to an AgentGit repository and branch.
type Binding struct {
	Dir          string `json:"dir"`
	Owner        string `json:"owner"`
	Repo         string `json:"repo"`
	PinnedBranch string `json:"pinned_branch,omitempty"`
	AutoSave     bool   `json:"auto_save"`
	CreatedAt    string `json:"created_at,omitempty"`
	UpdatedAt    string `json:"updated_at,omitempty"`
}

// RepoFullName returns "owner/repo".
func (b Binding) RepoFullName() string {
	if b.Owner == "" || b.Repo == "" {
		return ""
	}
	return b.Owner + "/" + b.Repo
}

type registryFile struct {
	Version    int       `json:"version"`
	Workspaces []Binding `json:"workspaces"`
}

// Registry manages workspace bindings at a given file path.
type Registry struct {
	path     string
	lockPath string
}

// Default opens the workspace registry at $AGIT_HOME/workspaces.json.
func Default() (*Registry, error) {
	home, err := infra.AgitHome()
	if err != nil {
		return nil, err
	}
	return New(filepath.Join(home, workspacesFileName)), nil
}

// New creates a Registry backed by path.
func New(path string) *Registry {
	return &Registry{
		path:     path,
		lockPath: filepath.Join(filepath.Dir(path), lockFileName),
	}
}

// Bind creates or updates the workspace binding for b.Dir.
func (r *Registry) Bind(b Binding) error {
	if strings.TrimSpace(b.Dir) == "" {
		return errors.New("workspace dir is required")
	}
	if strings.TrimSpace(b.Owner) == "" || strings.TrimSpace(b.Repo) == "" {
		return errors.New("workspace owner and repo are required")
	}
	absDir, err := normalizeDir(b.Dir)
	if err != nil {
		return err
	}
	b.Dir = absDir

	lock, err := infra.AcquireFileLock(r.lockPath, lockTimeout)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Release() }()

	rf, err := r.readUnlocked()
	if err != nil {
		return err
	}

	now := time.Now().UTC().Format(time.RFC3339)
	found := false
	for i := range rf.Workspaces {
		if rf.Workspaces[i].Dir == b.Dir {
			if b.CreatedAt == "" {
				b.CreatedAt = rf.Workspaces[i].CreatedAt
			}
			if b.CreatedAt == "" {
				b.CreatedAt = now
			}
			b.UpdatedAt = now
			rf.Workspaces[i] = b
			found = true
			break
		}
	}
	if !found {
		if b.CreatedAt == "" {
			b.CreatedAt = now
		}
		b.UpdatedAt = now
		rf.Workspaces = append(rf.Workspaces, b)
	}
	return r.writeUnlocked(rf)
}

// Unbind removes the binding for dir, returning true if a binding was removed.
func (r *Registry) Unbind(dir string) (bool, error) {
	absDir, err := normalizeDir(dir)
	if err != nil {
		return false, err
	}

	lock, err := infra.AcquireFileLock(r.lockPath, lockTimeout)
	if err != nil {
		return false, err
	}
	defer func() { _ = lock.Release() }()

	rf, err := r.readUnlocked()
	if err != nil {
		return false, err
	}

	idx := -1
	for i := range rf.Workspaces {
		if rf.Workspaces[i].Dir == absDir {
			idx = i
			break
		}
	}
	if idx < 0 {
		return false, nil
	}
	rf.Workspaces = append(rf.Workspaces[:idx], rf.Workspaces[idx+1:]...)
	if err := r.writeUnlocked(rf); err != nil {
		return false, err
	}
	return true, nil
}

// Get returns the exact binding for dir, or (nil, nil) if none exists.
func (r *Registry) Get(dir string) (*Binding, error) {
	absDir, err := normalizeDir(dir)
	if err != nil {
		return nil, err
	}
	rf, err := r.readUnlocked()
	if err != nil {
		return nil, err
	}
	for i := range rf.Workspaces {
		if rf.Workspaces[i].Dir == absDir {
			cp := rf.Workspaces[i]
			return &cp, nil
		}
	}
	return nil, nil
}

// Resolve finds the binding matching cwd or its nearest bound ancestor directory.
// Returns (nil, nil) if no bound directory encloses cwd.
func (r *Registry) Resolve(cwd string) (*Binding, error) {
	absDir, err := normalizeDir(cwd)
	if err != nil {
		return nil, err
	}
	rf, err := r.readUnlocked()
	if err != nil {
		return nil, err
	}
	byDir := make(map[string]Binding, len(rf.Workspaces))
	for _, w := range rf.Workspaces {
		byDir[w.Dir] = w
	}

	cur := absDir
	for {
		if b, ok := byDir[cur]; ok {
			cp := b
			return &cp, nil
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return nil, nil
		}
		cur = parent
	}
}

// List returns all workspace bindings sorted by Dir ascending.
func (r *Registry) List() ([]Binding, error) {
	rf, err := r.readUnlocked()
	if err != nil {
		return nil, err
	}
	out := make([]Binding, len(rf.Workspaces))
	copy(out, rf.Workspaces)
	sort.Slice(out, func(i, j int) bool {
		return out[i].Dir < out[j].Dir
	})
	return out, nil
}

// SetAutoSave updates the AutoSave flag for an existing workspace binding.
func (r *Registry) SetAutoSave(dir string, enabled bool) error {
	absDir, err := normalizeDir(dir)
	if err != nil {
		return err
	}

	lock, err := infra.AcquireFileLock(r.lockPath, lockTimeout)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Release() }()

	rf, err := r.readUnlocked()
	if err != nil {
		return err
	}
	for i := range rf.Workspaces {
		if rf.Workspaces[i].Dir == absDir {
			rf.Workspaces[i].AutoSave = enabled
			rf.Workspaces[i].UpdatedAt = time.Now().UTC().Format(time.RFC3339)
			return r.writeUnlocked(rf)
		}
	}
	return fmt.Errorf("workspace binding not found for %s", absDir)
}

func (r *Registry) readUnlocked() (*registryFile, error) {
	raw, err := os.ReadFile(r.path)
	if errors.Is(err, os.ErrNotExist) {
		return &registryFile{Version: 1}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read workspaces registry: %w", err)
	}
	var rf registryFile
	if err := json.Unmarshal(raw, &rf); err != nil {
		return nil, fmt.Errorf("parse workspaces registry: %w", err)
	}
	if rf.Version == 0 {
		rf.Version = 1
	}
	return &rf, nil
}

func (r *Registry) writeUnlocked(rf *registryFile) error {
	rf.Version = 1
	b, err := json.MarshalIndent(rf, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal workspaces registry: %w", err)
	}
	b = append(b, '\n')
	return infra.WriteStateFile(r.path, b)
}

func normalizeDir(dir string) (string, error) {
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" {
		return "", errors.New("empty directory path")
	}
	abs, err := filepath.Abs(trimmed)
	if err != nil {
		return "", fmt.Errorf("resolve directory %q: %w", dir, err)
	}
	return filepath.Clean(abs), nil
}

// Package-level convenience helpers operating on Default().

func Bind(b Binding) error {
	r, err := Default()
	if err != nil {
		return err
	}
	return r.Bind(b)
}

func Unbind(dir string) (bool, error) {
	r, err := Default()
	if err != nil {
		return false, err
	}
	return r.Unbind(dir)
}

func Get(dir string) (*Binding, error) {
	r, err := Default()
	if err != nil {
		return nil, err
	}
	return r.Get(dir)
}

func Resolve(cwd string) (*Binding, error) {
	r, err := Default()
	if err != nil {
		return nil, err
	}
	return r.Resolve(cwd)
}

func List() ([]Binding, error) {
	r, err := Default()
	if err != nil {
		return nil, err
	}
	return r.List()
}

func SetAutoSave(dir string, enabled bool) error {
	r, err := Default()
	if err != nil {
		return err
	}
	return r.SetAutoSave(dir, enabled)
}
