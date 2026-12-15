// Package store manages the local session-to-repository link store persisted
// in $AGIT_HOME/store/links.json and protected by an advisory file lock.
package store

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
	linksFileName = "links.json"
	lockFileName  = "links.lock"
	lockTimeout   = 5 * time.Second
)

// Link binds a native local agent session to an AgentGit repository and branch.
type Link struct {
	SessionID    string `json:"session_id"`
	Runtime      string `json:"runtime"`
	NativePath   string `json:"native_path,omitempty"`
	Cwd          string `json:"cwd,omitempty"`
	Owner        string `json:"owner"`
	Repo         string `json:"repo"`
	Branch       string `json:"branch"`
	LastCommit   string `json:"last_commit,omitempty"`
	LastTurnHash string `json:"last_turn_hash,omitempty"`
	CreatedAt    string `json:"created_at,omitempty"`
	UpdatedAt    string `json:"updated_at,omitempty"`
}

type linksFile struct {
	Version int    `json:"version"`
	Links   []Link `json:"links"`
}

// Store manages persistence of links at a specific path.
type Store struct {
	path     string
	lockPath string
}

// Default opens the link store at $AGIT_HOME/store/links.json.
func Default() (*Store, error) {
	root, err := infra.StoreRoot()
	if err != nil {
		return nil, err
	}
	return New(filepath.Join(root, linksFileName)), nil
}

// New creates a Store backed by the given JSON file path.
func New(path string) *Store {
	dir := filepath.Dir(path)
	return &Store{
		path:     path,
		lockPath: filepath.Join(dir, lockFileName),
	}
}

// Upsert inserts or updates a link keyed by SessionID.
func (s *Store) Upsert(link Link) error {
	if strings.TrimSpace(link.SessionID) == "" {
		return errors.New("link session_id is required")
	}
	if link.NativePath != "" {
		link.NativePath = filepath.Clean(link.NativePath)
	}
	if link.Cwd != "" {
		link.Cwd = filepath.Clean(link.Cwd)
	}

	lock, err := infra.AcquireFileLock(s.lockPath, lockTimeout)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Release() }()

	data, err := s.readUnlocked()
	if err != nil {
		return err
	}

	now := time.Now().UTC().Format(time.RFC3339)
	found := false
	for i := range data.Links {
		if data.Links[i].SessionID == link.SessionID {
			if link.CreatedAt == "" {
				link.CreatedAt = data.Links[i].CreatedAt
			}
			if link.CreatedAt == "" {
				link.CreatedAt = now
			}
			link.UpdatedAt = now
			data.Links[i] = link
			found = true
			break
		}
	}
	if !found {
		if link.CreatedAt == "" {
			link.CreatedAt = now
		}
		link.UpdatedAt = now
		data.Links = append(data.Links, link)
	}

	return s.writeUnlocked(data)
}

// Get retrieves a link by SessionID. Returns (nil, nil) if not found.
func (s *Store) Get(sessionID string) (*Link, error) {
	data, err := s.readUnlocked()
	if err != nil {
		return nil, err
	}
	for i := range data.Links {
		if data.Links[i].SessionID == sessionID {
			cp := data.Links[i]
			return &cp, nil
		}
	}
	return nil, nil
}

// FindByPath locates a link by its native transcript path. Returns (nil, nil) if not found.
func (s *Store) FindByPath(nativePath string) (*Link, error) {
	if strings.TrimSpace(nativePath) == "" {
		return nil, nil
	}
	clean := filepath.Clean(nativePath)
	data, err := s.readUnlocked()
	if err != nil {
		return nil, err
	}
	for i := range data.Links {
		if strings.TrimSpace(data.Links[i].NativePath) == "" {
			continue
		}
		if filepath.Clean(data.Links[i].NativePath) == clean {
			cp := data.Links[i]
			return &cp, nil
		}
	}
	return nil, nil
}

// FindByRepoBranch returns all links matching owner, repo, and branch.
// If branch is empty, all links for owner/repo are returned.
func (s *Store) FindByRepoBranch(owner, repo, branch string) ([]Link, error) {
	data, err := s.readUnlocked()
	if err != nil {
		return nil, err
	}
	var out []Link
	for _, l := range data.Links {
		if l.Owner != owner || l.Repo != repo {
			continue
		}
		if branch != "" && l.Branch != branch {
			continue
		}
		out = append(out, l)
	}
	sortLinks(out)
	return out, nil
}

// List returns all stored links sorted by UpdatedAt descending, then SessionID.
func (s *Store) List() ([]Link, error) {
	data, err := s.readUnlocked()
	if err != nil {
		return nil, err
	}
	out := make([]Link, len(data.Links))
	copy(out, data.Links)
	sortLinks(out)
	return out, nil
}

// Delete removes the link with the given SessionID, reporting whether one was deleted.
func (s *Store) Delete(sessionID string) (bool, error) {
	lock, err := infra.AcquireFileLock(s.lockPath, lockTimeout)
	if err != nil {
		return false, err
	}
	defer func() { _ = lock.Release() }()

	data, err := s.readUnlocked()
	if err != nil {
		return false, err
	}

	idx := -1
	for i := range data.Links {
		if data.Links[i].SessionID == sessionID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return false, nil
	}

	data.Links = append(data.Links[:idx], data.Links[idx+1:]...)
	if err := s.writeUnlocked(data); err != nil {
		return false, err
	}
	return true, nil
}

func (s *Store) readUnlocked() (*linksFile, error) {
	raw, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return &linksFile{Version: 1}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read links store: %w", err)
	}
	var lf linksFile
	if err := json.Unmarshal(raw, &lf); err != nil {
		return nil, fmt.Errorf("parse links store: %w", err)
	}
	if lf.Version == 0 {
		lf.Version = 1
	}
	return &lf, nil
}

func (s *Store) writeUnlocked(lf *linksFile) error {
	lf.Version = 1
	b, err := json.MarshalIndent(lf, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal links store: %w", err)
	}
	b = append(b, '\n')
	return infra.WriteStateFile(s.path, b)
}

func sortLinks(links []Link) {
	sort.Slice(links, func(i, j int) bool {
		if links[i].UpdatedAt != links[j].UpdatedAt {
			return links[i].UpdatedAt > links[j].UpdatedAt
		}
		return links[i].SessionID < links[j].SessionID
	})
}

// Package-level convenience helpers operating on Default().

func Upsert(link Link) error {
	s, err := Default()
	if err != nil {
		return err
	}
	return s.Upsert(link)
}

func Get(sessionID string) (*Link, error) {
	s, err := Default()
	if err != nil {
		return nil, err
	}
	return s.Get(sessionID)
}

func FindByPath(nativePath string) (*Link, error) {
	s, err := Default()
	if err != nil {
		return nil, err
	}
	return s.FindByPath(nativePath)
}

func FindByRepoBranch(owner, repo, branch string) ([]Link, error) {
	s, err := Default()
	if err != nil {
		return nil, err
	}
	return s.FindByRepoBranch(owner, repo, branch)
}

func List() ([]Link, error) {
	s, err := Default()
	if err != nil {
		return nil, err
	}
	return s.List()
}

func Delete(sessionID string) (bool, error) {
	s, err := Default()
	if err != nil {
		return false, err
	}
	return s.Delete(sessionID)
}
