package repo

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	// MergeTxLockFile is the canonical merge transaction lock filename inside `.git/`.
	MergeTxLockFile = "AGIT_MERGE_TX"

	// MergeTxEnv is the environment variable passed to merge agent child processes.
	MergeTxEnv = "AGIT_MERGE_TX"

	// MergeTxGenerationEnv identifies the exact transaction instance for a merge agent.
	MergeTxGenerationEnv = "AGIT_MERGE_GENERATION"
)

var (
	ErrMergeTxExists        = errors.New("repo: merge transaction already active")
	ErrMergeTxNotFound      = errors.New("repo: no active merge transaction")
	ErrMergeTxGenerationBad = errors.New("repo: merge transaction generation mismatch")
)

// MergeTxMode classifies how a merge transaction is being driven.
type MergeTxMode string

const (
	MergeModeManual       MergeTxMode = "manual"
	MergeModeSessionAgent MergeTxMode = "session_agent"
	MergeModeFileAgent    MergeTxMode = "file_agent"
)

// MergeTx is persisted in `.git/AGIT_MERGE_TX` while a merge is in progress.
type MergeTx struct {
	Mode       MergeTxMode `json:"mode,omitempty"`
	Generation string      `json:"generation"`
	Source     string      `json:"source"`
	Target     string      `json:"target"`
	ForkPoint  string      `json:"fork_point,omitempty"`
	TargetHead string      `json:"target_head,omitempty"`
	OwnerRepo  string      `json:"owner_repo,omitempty"`
	CreatedAt  string      `json:"created_at"`
}

func mergeTxPath(repoDir string) (string, error) {
	wp, err := ReadWorktreePointer(repoDir)
	if err != nil {
		return "", err
	}
	return filepath.Join(wp.CommonDir, MergeTxLockFile), nil
}

// AcquireMergeTx atomically creates `.git/AGIT_MERGE_TX` using O_CREATE|O_EXCL.
func AcquireMergeTx(repoDir string, tx MergeTx) (*MergeTx, error) {
	if strings.TrimSpace(tx.Source) == "" || strings.TrimSpace(tx.Target) == "" {
		return nil, errors.New("repo: merge tx source and target branches are required")
	}
	if tx.Mode == "" {
		tx.Mode = MergeModeManual
	}
	if tx.Generation == "" {
		var b [12]byte
		_, _ = rand.Read(b[:])
		tx.Generation = hex.EncodeToString(b[:])
	}
	if tx.CreatedAt == "" {
		tx.CreatedAt = time.Now().UTC().Format(time.RFC3339)
	}

	p, err := mergeTxPath(repoDir)
	if err != nil {
		return nil, err
	}
	data, err := json.MarshalIndent(tx, "", "  ")
	if err != nil {
		return nil, err
	}
	data = append(data, '\n')

	f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return nil, ErrMergeTxExists
		}
		return nil, fmt.Errorf("create %s: %w", MergeTxLockFile, err)
	}
	_, werr := f.Write(data)
	cerr := f.Close()
	if werr != nil {
		_ = os.Remove(p)
		return nil, werr
	}
	if cerr != nil {
		_ = os.Remove(p)
		return nil, cerr
	}
	return &tx, nil
}

// ReadMergeTx reads the active `.git/AGIT_MERGE_TX` if present, returning (nil, nil) if unlocked.
func ReadMergeTx(repoDir string) (*MergeTx, error) {
	p, err := mergeTxPath(repoDir)
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var tx MergeTx
	if err := json.Unmarshal(raw, &tx); err != nil {
		return nil, fmt.Errorf("parse %s: %w", MergeTxLockFile, err)
	}
	return &tx, nil
}

// IsBranchLockedByMergeTx reports whether branch is currently the target of an active merge tx.
// Unrelated branches in the same repository remain unlocked (matching upstream mergetx.rs).
func IsBranchLockedByMergeTx(repoDir, branch string) (*MergeTx, bool, error) {
	tx, err := ReadMergeTx(repoDir)
	if err != nil || tx == nil {
		return nil, false, err
	}
	if tx.Target == strings.TrimSpace(branch) {
		return tx, true, nil
	}
	return tx, false, nil
}

// CommitMergeTx verifies the optional generation matches and removes `.git/AGIT_MERGE_TX`.
func CommitMergeTx(repoDir, generation string) error {
	tx, err := ReadMergeTx(repoDir)
	if err != nil {
		return err
	}
	if tx == nil {
		return ErrMergeTxNotFound
	}
	if generation != "" && tx.Generation != generation {
		return ErrMergeTxGenerationBad
	}
	p, err := mergeTxPath(repoDir)
	if err != nil {
		return err
	}
	return os.Remove(p)
}

// AbortMergeTx unconditionally removes `.git/AGIT_MERGE_TX` if present.
func AbortMergeTx(repoDir string) error {
	p, err := mergeTxPath(repoDir)
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
