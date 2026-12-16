package storage

import (
	"crypto/rand"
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
	journalLockName    = "stop-journal.lock"
	journalLockTimeout = 5 * time.Second
	defaultClaimTTL    = 2 * time.Minute
)

// StopStatus tracks the durable lifecycle state of a Stop/Save request.
type StopStatus string

const (
	StopPending   StopStatus = "pending"
	StopClaimed   StopStatus = "claimed"
	StopCompleted StopStatus = "completed"
	StopFailed    StopStatus = "failed"
)

// StopRequest records a durable hook Stop/Save intent so interrupted background saves
// can be safely recovered after a crash or process termination.
type StopRequest struct {
	ID         string     `json:"id"`
	Runtime    string     `json:"runtime"`
	SessionID  string     `json:"session_id"`
	Cwd        string     `json:"cwd,omitempty"`
	RepoDir    string     `json:"repo_dir,omitempty"`
	Branch     string     `json:"branch,omitempty"`
	NativePath string     `json:"native_path,omitempty"`
	Status     StopStatus `json:"status"`
	Attempts   int        `json:"attempts"`
	LastError  string     `json:"last_error,omitempty"`
	ClaimedBy  string     `json:"claimed_by,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
}

type journalDisk struct {
	Version  int           `json:"version"`
	Requests []StopRequest `json:"requests"`
}

// StopJournal persists Stop/Save hook requests atomically with file locking and
// supports stale-claim recovery. Safe for concurrent use.
type StopJournal struct {
	mu       sync.Mutex
	path     string
	lockPath string
}

// OpenStopJournal opens (or creates) a Stop/Save durable journal at path.
func OpenStopJournal(path string) *StopJournal {
	return &StopJournal{
		path:     path,
		lockPath: filepath.Join(filepath.Dir(path), journalLockName),
	}
}

// Enqueue durably records a new Stop/Save request in StopPending state.
func (j *StopJournal) Enqueue(req StopRequest) (StopRequest, error) {
	if strings.TrimSpace(req.Runtime) == "" {
		return StopRequest{}, errors.New("storage: stop request runtime is required")
	}
	if strings.TrimSpace(req.SessionID) == "" {
		return StopRequest{}, errors.New("storage: stop request session_id is required")
	}
	if req.ID == "" {
		req.ID = newJournalID()
	}
	now := time.Now().UTC()
	req.Status = StopPending
	req.CreatedAt = now
	req.UpdatedAt = now

	j.mu.Lock()
	defer j.mu.Unlock()

	err := j.withLocked(func(d *journalDisk) error {
		d.Requests = append(d.Requests, req)
		return nil
	})
	return req, err
}

// Claim transitions the oldest pending request to StopClaimed for workerID.
// Returns (nil, nil) if no pending requests exist.
func (j *StopJournal) Claim(workerID string) (*StopRequest, error) {
	if strings.TrimSpace(workerID) == "" {
		workerID = "worker"
	}
	j.mu.Lock()
	defer j.mu.Unlock()

	var claimed *StopRequest
	err := j.withLocked(func(d *journalDisk) error {
		now := time.Now().UTC()
		for i := range d.Requests {
			if d.Requests[i].Status == StopPending {
				d.Requests[i].Status = StopClaimed
				d.Requests[i].ClaimedBy = workerID
				d.Requests[i].Attempts++
				d.Requests[i].UpdatedAt = now
				cp := d.Requests[i]
				claimed = &cp
				return nil
			}
		}
		return nil
	})
	return claimed, err
}

// Complete marks a request as StopCompleted.
func (j *StopJournal) Complete(id string) error {
	return j.setStatus(id, StopCompleted, "")
}

// Fail marks a request as StopFailed with errMsg.
func (j *StopJournal) Fail(id, errMsg string) error {
	return j.setStatus(id, StopFailed, errMsg)
}

func (j *StopJournal) setStatus(id string, status StopStatus, errMsg string) error {
	j.mu.Lock()
	defer j.mu.Unlock()

	return j.withLocked(func(d *journalDisk) error {
		for i := range d.Requests {
			if d.Requests[i].ID == id {
				d.Requests[i].Status = status
				d.Requests[i].LastError = errMsg
				d.Requests[i].UpdatedAt = time.Now().UTC()
				return nil
			}
		}
		return fmt.Errorf("storage: stop request %q not found", id)
	})
}

// RecoverPending resets any StopClaimed requests older than staleAfter (default 2m)
// back to StopPending so crashed workers' saves are retried, returning all pending requests.
func (j *StopJournal) RecoverPending(staleAfter time.Duration) ([]StopRequest, error) {
	if staleAfter <= 0 {
		staleAfter = defaultClaimTTL
	}
	j.mu.Lock()
	defer j.mu.Unlock()

	var pending []StopRequest
	err := j.withLocked(func(d *journalDisk) error {
		now := time.Now().UTC()
		for i := range d.Requests {
			if d.Requests[i].Status == StopClaimed && now.Sub(d.Requests[i].UpdatedAt) >= staleAfter {
				d.Requests[i].Status = StopPending
				d.Requests[i].ClaimedBy = ""
				d.Requests[i].UpdatedAt = now
			}
			if d.Requests[i].Status == StopPending {
				pending = append(pending, d.Requests[i])
			}
		}
		return nil
	})
	sort.Slice(pending, func(i, j int) bool { return pending[i].CreatedAt.Before(pending[j].CreatedAt) })
	return pending, err
}

// Pending returns all currently pending requests without mutating state.
func (j *StopJournal) Pending() ([]StopRequest, error) {
	j.mu.Lock()
	defer j.mu.Unlock()

	d, err := j.readDisk()
	if err != nil {
		return nil, err
	}
	var out []StopRequest
	for _, r := range d.Requests {
		if r.Status == StopPending {
			out = append(out, r)
		}
	}
	return out, nil
}

// PruneCompleted removes StopCompleted requests from the journal and returns how many were pruned.
func (j *StopJournal) PruneCompleted() (int, error) {
	j.mu.Lock()
	defer j.mu.Unlock()

	pruned := 0
	err := j.withLocked(func(d *journalDisk) error {
		kept := make([]StopRequest, 0, len(d.Requests))
		for _, r := range d.Requests {
			if r.Status == StopCompleted {
				pruned++
				continue
			}
			kept = append(kept, r)
		}
		d.Requests = kept
		return nil
	})
	return pruned, err
}

func (j *StopJournal) readDisk() (*journalDisk, error) {
	raw, err := os.ReadFile(j.path)
	if errors.Is(err, os.ErrNotExist) {
		return &journalDisk{Version: 1}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("storage: read stop journal %s: %w", j.path, err)
	}
	var d journalDisk
	if err := json.Unmarshal(raw, &d); err != nil {
		return nil, fmt.Errorf("storage: parse stop journal %s: %w", j.path, err)
	}
	if d.Version == 0 {
		d.Version = 1
	}
	return &d, nil
}

func (j *StopJournal) withLocked(fn func(d *journalDisk) error) error {
	lock, err := infra.AcquireFileLock(j.lockPath, journalLockTimeout)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Release() }()

	d, err := j.readDisk()
	if err != nil {
		return err
	}
	if err := fn(d); err != nil {
		return err
	}
	d.Version = 1
	data, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return fmt.Errorf("storage: marshal stop journal: %w", err)
	}
	data = append(data, '\n')
	return infra.WriteStateFile(j.path, data)
}

func newJournalID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "stop_" + hex.EncodeToString(b[:])
}
