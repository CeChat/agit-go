package secrets

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/CeChat/agit-go/internal/infra"
)

const (
	stateFileName    = "secrets-state.json"
	stateLockName    = "secrets-state.lock"
	stateFormatVer   = 1
	stateLockTimeout = 5 * time.Second
	ScopeGlobal      = "global"
)

// ReviewStatus classifies the disposition of a secret finding under review.
type ReviewStatus string

const (
	ReviewPending  ReviewStatus = "pending"
	ReviewApproved ReviewStatus = "approved"
	ReviewBlocked  ReviewStatus = "blocked"
	ReviewRedacted ReviewStatus = "redacted"
)

// AllowEntry records a device-local allowlist decision for a secret value.
// Allows never leave the device (matching upstream Rust decisions.rs).
type AllowEntry struct {
	ID        string `json:"id"`
	Scope     string `json:"scope"`
	ValueHash string `json:"value_hash"`
	Masked    string `json:"masked"`
	Reason    string `json:"reason,omitempty"`
	CreatedAt string `json:"created_at"`
}

// BlockEntry records an explicit user blocklist literal (observed-remove set).
type BlockEntry struct {
	ID        string `json:"id"`
	Scope     string `json:"scope"`
	Name      string `json:"name"`
	Value     string `json:"value,omitempty"`
	ValueHash string `json:"value_hash"`
	Masked    string `json:"masked"`
	Active    bool   `json:"active"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

// ReviewItem tracks a detected finding awaiting or resolved by user review.
type ReviewItem struct {
	ID          string       `json:"id"`
	Scope       string       `json:"scope"`
	Source      string       `json:"source,omitempty"`
	RuleID      string       `json:"rule_id"`
	Description string       `json:"description,omitempty"`
	Severity    Severity     `json:"severity"`
	ValueHash   string       `json:"value_hash"`
	Masked      string       `json:"masked"`
	Line        int          `json:"line,omitempty"`
	Status      ReviewStatus `json:"status"`
	Note        string       `json:"note,omitempty"`
	CreatedAt   string       `json:"created_at"`
	ReviewedAt  string       `json:"reviewed_at,omitempty"`
}

// PolicyStatus summarizes the persisted secret policy and review queue.
type PolicyStatus struct {
	TotalRules      int    `json:"total_rules"`
	AllowlistCount  int    `json:"allowlist_count"`
	BlocklistCount  int    `json:"blocklist_count"`
	PendingReviews  int    `json:"pending_reviews"`
	ApprovedReviews int    `json:"approved_reviews"`
	BlockedReviews  int    `json:"blocked_reviews"`
	RedactedReviews int    `json:"redacted_reviews"`
	Generation      int64  `json:"generation"`
	UpdatedAt       string `json:"updated_at,omitempty"`
}

type policyStateDisk struct {
	Version    int          `json:"version"`
	Generation int64        `json:"generation"`
	UpdatedAt  string       `json:"updated_at,omitempty"`
	Allowlist  []AllowEntry `json:"allowlist,omitempty"`
	Blocklist  []BlockEntry `json:"blocklist,omitempty"`
	Reviews    []ReviewItem `json:"reviews,omitempty"`
}

// PolicyStore manages durable allowlist, blocklist, and review state on disk.
// Safe for concurrent use within a process and across processes via file locking.
type PolicyStore struct {
	mu       sync.RWMutex
	path     string
	lockPath string
}

// OpenDefaultState opens the default secret policy state store under $AGIT_HOME.
func OpenDefaultState() (*PolicyStore, error) {
	home, err := infra.AgitHome()
	if err != nil {
		return nil, err
	}
	return OpenState(filepath.Join(home, stateFileName)), nil
}

// OpenState opens a secret policy state store backed by path.
func OpenState(path string) *PolicyStore {
	return &PolicyStore{
		path:     path,
		lockPath: filepath.Join(filepath.Dir(path), stateLockName),
	}
}

func normalizeScope(scope string) string {
	s := strings.TrimSpace(scope)
	if s == "" {
		return ScopeGlobal
	}
	return s
}

func scopeMatches(entryScope, targetScope string) bool {
	if entryScope == ScopeGlobal {
		return true
	}
	return entryScope == normalizeScope(targetScope)
}

func makeStateID(prefix, scope, hash string) string {
	sum := sha256.Sum256([]byte(prefix + "\x00" + scope + "\x00" + hash))
	return prefix + "_" + hex.EncodeToString(sum[:8])
}

// Allow adds a secret value (stored by hash + masked preview) to the device-local allowlist.
func (ps *PolicyStore) Allow(scope, value, reason string) (AllowEntry, error) {
	if value == "" {
		return AllowEntry{}, errors.New("secrets: allowlist value must not be empty")
	}
	scope = normalizeScope(scope)
	hash := HashSecret(value)
	id := makeStateID("allow", scope, hash)
	now := time.Now().UTC().Format(time.RFC3339)

	ps.mu.Lock()
	defer ps.mu.Unlock()

	var result AllowEntry
	err := ps.withLockedDisk(func(d *policyStateDisk) error {
		for i := range d.Allowlist {
			if d.Allowlist[i].Scope == scope && d.Allowlist[i].ValueHash == hash {
				d.Allowlist[i].Reason = reason
				result = d.Allowlist[i]
				return nil
			}
		}
		entry := AllowEntry{
			ID:        id,
			Scope:     scope,
			ValueHash: hash,
			Masked:    MaskSecret(value),
			Reason:    reason,
			CreatedAt: now,
		}
		d.Allowlist = append(d.Allowlist, entry)
		result = entry
		return nil
	})
	return result, err
}

// Unallow removes an allowlist entry by ID, value hash, or raw value.
func (ps *PolicyStore) Unallow(idOrValue string) (bool, error) {
	target := strings.TrimSpace(idOrValue)
	if target == "" {
		return false, nil
	}
	targetHash := HashSecret(target)

	ps.mu.Lock()
	defer ps.mu.Unlock()

	removed := false
	err := ps.withLockedDisk(func(d *policyStateDisk) error {
		kept := make([]AllowEntry, 0, len(d.Allowlist))
		for _, e := range d.Allowlist {
			if e.ID == target || e.ValueHash == target || e.ValueHash == targetHash {
				removed = true
				continue
			}
			kept = append(kept, e)
		}
		d.Allowlist = kept
		return nil
	})
	return removed, err
}

// ListAllowlist returns allowlist entries applicable to scope (or all if scope == "").
func (ps *PolicyStore) ListAllowlist(scope string) ([]AllowEntry, error) {
	ps.mu.RLock()
	defer ps.mu.RUnlock()

	d, err := ps.readDisk()
	if err != nil {
		return nil, err
	}
	var out []AllowEntry
	for _, e := range d.Allowlist {
		if scope == "" || scopeMatches(e.Scope, scope) {
			out = append(out, e)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// Block adds or reactivates a literal secret in the explicit blocklist.
func (ps *PolicyStore) Block(scope, name, value string) (BlockEntry, error) {
	if value == "" {
		return BlockEntry{}, errors.New("secrets: blocklist value must not be empty")
	}
	scope = normalizeScope(scope)
	name = strings.TrimSpace(name)
	if name == "" {
		name = "blocked_secret"
	}
	hash := HashSecret(value)
	id := makeStateID("block", scope, hash)
	now := time.Now().UTC().Format(time.RFC3339)

	ps.mu.Lock()
	defer ps.mu.Unlock()

	var result BlockEntry
	err := ps.withLockedDisk(func(d *policyStateDisk) error {
		for i := range d.Blocklist {
			if d.Blocklist[i].Scope == scope && d.Blocklist[i].ValueHash == hash {
				d.Blocklist[i].Name = name
				d.Blocklist[i].Value = value
				d.Blocklist[i].Active = true
				d.Blocklist[i].UpdatedAt = now
				result = d.Blocklist[i]
				result.Value = ""
				return nil
			}
		}
		entry := BlockEntry{
			ID:        id,
			Scope:     scope,
			Name:      name,
			Value:     value,
			ValueHash: hash,
			Masked:    MaskSecret(value),
			Active:    true,
			CreatedAt: now,
			UpdatedAt: now,
		}
		d.Blocklist = append(d.Blocklist, entry)
		result = entry
		result.Value = ""
		return nil
	})
	return result, err
}

// Unblock marks matching blocklist entries inactive (observed-remove) by ID, name, or value.
func (ps *PolicyStore) Unblock(scope, idOrNameOrValue string) (bool, error) {
	target := strings.TrimSpace(idOrNameOrValue)
	if target == "" {
		return false, nil
	}
	targetHash := HashSecret(target)
	now := time.Now().UTC().Format(time.RFC3339)

	ps.mu.Lock()
	defer ps.mu.Unlock()

	removed := false
	err := ps.withLockedDisk(func(d *policyStateDisk) error {
		for i := range d.Blocklist {
			if !d.Blocklist[i].Active {
				continue
			}
			if scope != "" && d.Blocklist[i].Scope != normalizeScope(scope) {
				continue
			}
			if d.Blocklist[i].ID == target || d.Blocklist[i].Name == target || d.Blocklist[i].ValueHash == targetHash {
				d.Blocklist[i].Active = false
				d.Blocklist[i].Value = ""
				d.Blocklist[i].UpdatedAt = now
				removed = true
			}
		}
		return nil
	})
	return removed, err
}

// ListBlocklist returns active blocklist entries (with raw values stripped for safety).
func (ps *PolicyStore) ListBlocklist(scope string) ([]BlockEntry, error) {
	ps.mu.RLock()
	defer ps.mu.RUnlock()

	d, err := ps.readDisk()
	if err != nil {
		return nil, err
	}
	var out []BlockEntry
	for _, e := range d.Blocklist {
		if !e.Active {
			continue
		}
		if scope == "" || scopeMatches(e.Scope, scope) {
			cp := e
			cp.Value = ""
			out = append(out, cp)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// RecordReview adds findings to the persistent review queue (deduplicating by scope + value hash).
func (ps *PolicyStore) RecordReview(source, scope string, findings []Finding) ([]ReviewItem, error) {
	scope = normalizeScope(scope)
	now := time.Now().UTC().Format(time.RFC3339)

	ps.mu.Lock()
	defer ps.mu.Unlock()

	var recorded []ReviewItem
	err := ps.withLockedDisk(func(d *policyStateDisk) error {
		existing := make(map[string]int, len(d.Reviews))
		for i, r := range d.Reviews {
			existing[r.Scope+"\x00"+r.ValueHash] = i
		}
		for _, f := range findings {
			hash := HashSecret(f.Match)
			key := scope + "\x00" + hash
			if idx, ok := existing[key]; ok {
				recorded = append(recorded, d.Reviews[idx])
				continue
			}
			item := ReviewItem{
				ID:          makeStateID("rev", scope, hash),
				Scope:       scope,
				Source:      source,
				RuleID:      f.RuleID,
				Description: f.Description,
				Severity:    f.Severity,
				ValueHash:   hash,
				Masked:      f.Masked,
				Line:        f.Line,
				Status:      ReviewPending,
				CreatedAt:   now,
			}
			d.Reviews = append(d.Reviews, item)
			existing[key] = len(d.Reviews) - 1
			recorded = append(recorded, item)
		}
		return nil
	})
	return recorded, err
}

// ResolveReview updates a review item's status (approved, blocked, redacted, pending).
// If status is ReviewApproved, the finding's hash is also added to the allowlist for its scope.
func (ps *PolicyStore) ResolveReview(id string, status ReviewStatus, note string) (ReviewItem, error) {
	switch status {
	case ReviewPending, ReviewApproved, ReviewBlocked, ReviewRedacted:
	default:
		return ReviewItem{}, fmt.Errorf("secrets: invalid review status %q", status)
	}
	now := time.Now().UTC().Format(time.RFC3339)

	ps.mu.Lock()
	defer ps.mu.Unlock()

	var resolved ReviewItem
	found := false
	err := ps.withLockedDisk(func(d *policyStateDisk) error {
		for i := range d.Reviews {
			if d.Reviews[i].ID == id {
				d.Reviews[i].Status = status
				d.Reviews[i].Note = note
				d.Reviews[i].ReviewedAt = now
				resolved = d.Reviews[i]
				found = true

				if status == ReviewApproved {
					hasAllow := false
					for _, a := range d.Allowlist {
						if a.Scope == resolved.Scope && a.ValueHash == resolved.ValueHash {
							hasAllow = true
							break
						}
					}
					if !hasAllow {
						d.Allowlist = append(d.Allowlist, AllowEntry{
							ID:        makeStateID("allow", resolved.Scope, resolved.ValueHash),
							Scope:     resolved.Scope,
							ValueHash: resolved.ValueHash,
							Masked:    resolved.Masked,
							Reason:    note,
							CreatedAt: now,
						})
					}
				}
				return nil
			}
		}
		return fmt.Errorf("secrets: review item %q not found", id)
	})
	if err != nil {
		return ReviewItem{}, err
	}
	if !found {
		return ReviewItem{}, fmt.Errorf("secrets: review item %q not found", id)
	}
	return resolved, nil
}

// ListReviews returns review items filtered by optional status (empty = all).
func (ps *PolicyStore) ListReviews(status ReviewStatus) ([]ReviewItem, error) {
	ps.mu.RLock()
	defer ps.mu.RUnlock()

	d, err := ps.readDisk()
	if err != nil {
		return nil, err
	}
	var out []ReviewItem
	for _, r := range d.Reviews {
		if status == "" || r.Status == status {
			out = append(out, r)
		}
	}
	return out, nil
}

// Status returns an aggregate PolicyStatus snapshot.
func (ps *PolicyStore) Status() (PolicyStatus, error) {
	ps.mu.RLock()
	defer ps.mu.RUnlock()

	d, err := ps.readDisk()
	if err != nil {
		return PolicyStatus{}, err
	}
	st := PolicyStatus{
		TotalRules:     len(DefaultRules()),
		AllowlistCount: len(d.Allowlist),
		Generation:     d.Generation,
		UpdatedAt:      d.UpdatedAt,
	}
	for _, b := range d.Blocklist {
		if b.Active {
			st.BlocklistCount++
		}
	}
	for _, r := range d.Reviews {
		switch r.Status {
		case ReviewPending:
			st.PendingReviews++
		case ReviewApproved:
			st.ApprovedReviews++
		case ReviewBlocked:
			st.BlockedReviews++
		case ReviewRedacted:
			st.RedactedReviews++
		}
	}
	return st, nil
}

// BuildScanner constructs a Scanner merged with the store's active blocklist literals
// and allowlist hashes for the given scope.
func (ps *PolicyStore) BuildScanner(scope string, opts Options) (*Scanner, error) {
	ps.mu.RLock()
	defer ps.mu.RUnlock()

	d, err := ps.readDisk()
	if err != nil {
		return nil, err
	}
	merged := opts
	for _, b := range d.Blocklist {
		if b.Active && b.Value != "" && scopeMatches(b.Scope, scope) {
			merged.CustomSecrets = append(merged.CustomSecrets, b.Value)
		}
	}
	for _, a := range d.Allowlist {
		if a.ValueHash != "" && scopeMatches(a.Scope, scope) {
			merged.AllowlistHashes = append(merged.AllowlistHashes, a.ValueHash)
		}
	}
	return New(merged)
}

func (ps *PolicyStore) readDisk() (*policyStateDisk, error) {
	raw, err := os.ReadFile(ps.path)
	if errors.Is(err, os.ErrNotExist) {
		return &policyStateDisk{Version: stateFormatVer}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("secrets: read state %s: %w", ps.path, err)
	}
	var d policyStateDisk
	if err := json.Unmarshal(raw, &d); err != nil {
		return nil, fmt.Errorf("secrets: parse state %s: %w", ps.path, err)
	}
	if d.Version == 0 {
		d.Version = stateFormatVer
	}
	return &d, nil
}

func (ps *PolicyStore) withLockedDisk(fn func(d *policyStateDisk) error) error {
	lock, err := infra.AcquireFileLock(ps.lockPath, stateLockTimeout)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Release() }()

	d, err := ps.readDisk()
	if err != nil {
		return err
	}
	if err := fn(d); err != nil {
		return err
	}
	d.Version = stateFormatVer
	d.Generation++
	d.UpdatedAt = time.Now().UTC().Format(time.RFC3339)

	data, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return fmt.Errorf("secrets: marshal state: %w", err)
	}
	data = append(data, '\n')
	return infra.WriteStateFile(ps.path, data)
}
