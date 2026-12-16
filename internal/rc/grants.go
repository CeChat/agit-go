package rc

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/CeChat/agit-go/internal/infra"
)

// IsBareCommandName reports whether head is a valid grantable bare command name.
// Matches upstream Rust src/rc/grants.rs: non-empty, <=64 chars, no leading/trailing
// whitespace, only ASCII alphanumeric or '-', '_', '.', '+', and not starting with '.'.
func IsBareCommandName(head string) bool {
	if len(head) == 0 || len(head) > 64 {
		return false
	}
	if head != strings.TrimSpace(head) {
		return false
	}
	if strings.HasPrefix(head, ".") {
		return false
	}
	for i := 0; i < len(head); i++ {
		c := head[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		isAllowedPunct := c == '-' || c == '_' || c == '.' || c == '+'
		if !isAlphaNum && !isAllowedPunct {
			return false
		}
	}
	return true
}

type grantsFile struct {
	Heads map[string][]string `json:"heads"`
}

// GrantStore persists per-workspace operator command grants to $AGIT_HOME/rc/grants.json.
type GrantStore struct {
	mu    sync.RWMutex
	heads map[string]map[string]struct{}
	path  string // optional explicit override; empty resolves dynamically via AgitHome()
}

// NewGrantStore constructs a GrantStore backed by $AGIT_HOME/rc/grants.json (or pathOverride if non-empty).
func NewGrantStore(pathOverride string) *GrantStore {
	gs := &GrantStore{
		heads: make(map[string]map[string]struct{}),
		path:  pathOverride,
	}
	_ = gs.Load()
	return gs
}

func (g *GrantStore) filePath() (string, error) {
	if g.path != "" {
		return g.path, nil
	}
	home, err := infra.AgitHome()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "rc", "grants.json"), nil
}

// Load reads grants from disk. A missing file initializes an empty store.
func (g *GrantStore) Load() error {
	p, err := g.filePath()
	if err != nil {
		return err
	}
	info, err := os.Lstat(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("inspect grant file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return errors.New("the local grant file is not a regular file")
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return fmt.Errorf("read grant file: %w", err)
	}
	var parsed grantsFile
	if err := json.Unmarshal(data, &parsed); err != nil {
		return fmt.Errorf("invalid grant data: %w", err)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.heads = make(map[string]map[string]struct{}, len(parsed.Heads))
	for ws, cmds := range parsed.Heads {
		set := make(map[string]struct{}, len(cmds))
		for _, c := range cmds {
			if IsBareCommandName(c) {
				set[c] = struct{}{}
			}
		}
		if len(set) > 0 {
			g.heads[ws] = set
		}
	}
	return nil
}

func (g *GrantStore) saveLocked() error {
	p, err := g.filePath()
	if err != nil {
		return err
	}
	out := grantsFile{
		Heads: make(map[string][]string, len(g.heads)),
	}
	for ws, set := range g.heads {
		if len(set) == 0 {
			continue
		}
		cmds := make([]string, 0, len(set))
		for c := range set {
			cmds = append(cmds, c)
		}
		sort.Strings(cmds)
		out.Heads[ws] = cmds
	}
	data, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return infra.WriteStateFile(p, data)
}

// Grant allows operators in workspaceID to approve the bare command name head.
func (g *GrantStore) Grant(workspaceID, head string) ([]string, error) {
	workspaceID = strings.TrimSpace(workspaceID)
	if workspaceID == "" {
		return nil, errors.New("workspace_id is required")
	}
	if !IsBareCommandName(head) {
		return nil, fmt.Errorf("`%s` is not a bare command name — grant `git`, not a path or a command line", head)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	set, ok := g.heads[workspaceID]
	if !ok {
		set = make(map[string]struct{})
		g.heads[workspaceID] = set
	}
	set[head] = struct{}{}
	if err := g.saveLocked(); err != nil {
		return nil, err
	}
	return sortedKeys(set), nil
}

// Ungrant revokes a granted bare command name for workspaceID.
// Returns (existed, remainingCommands, error).
func (g *GrantStore) Ungrant(workspaceID, head string) (bool, []string, error) {
	workspaceID = strings.TrimSpace(workspaceID)
	if workspaceID == "" {
		return false, nil, errors.New("workspace_id is required")
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	set, ok := g.heads[workspaceID]
	existed := false
	if ok {
		_, existed = set[head]
		delete(set, head)
		if len(set) == 0 {
			delete(g.heads, workspaceID)
		}
	}
	if err := g.saveLocked(); err != nil {
		return existed, nil, err
	}
	return existed, sortedKeys(g.heads[workspaceID]), nil
}

// IsGranted reports whether operators may approve head in workspaceID.
func (g *GrantStore) IsGranted(workspaceID, head string) bool {
	if g == nil || workspaceID == "" || !IsBareCommandName(head) {
		return false
	}
	g.mu.RLock()
	defer g.mu.RUnlock()
	set, ok := g.heads[workspaceID]
	if !ok {
		return false
	}
	_, granted := set[head]
	return granted
}

// List returns sorted granted commands per workspace (filtered to workspaceID if non-empty).
func (g *GrantStore) List(workspaceID string) map[string][]string {
	g.mu.RLock()
	defer g.mu.RUnlock()
	out := make(map[string][]string)
	if ws := strings.TrimSpace(workspaceID); ws != "" {
		if set, ok := g.heads[ws]; ok && len(set) > 0 {
			out[ws] = sortedKeys(set)
		}
		return out
	}
	for ws, set := range g.heads {
		if len(set) > 0 {
			out[ws] = sortedKeys(set)
		}
	}
	return out
}

func sortedKeys(m map[string]struct{}) []string {
	if len(m) == 0 {
		return []string{}
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
