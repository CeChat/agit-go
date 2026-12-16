package repo

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/CeChat/agit-go/internal/domain/meta"
	"github.com/CeChat/agit-go/internal/domain/storage"
	"github.com/CeChat/agit-go/internal/infra"
)

// InitOptions configures repository initialization with optional birth file-line commit.
type InitOptions struct {
	DefaultBranch string
	BirthFileLine bool
	Message       string
}

// InitWithOptions initializes the Git repository and, when opts.BirthFileLine is true
// and no commits exist yet, creates the canonical v1 file-line birth commit containing
// `session/meta.json` (line="file", kind="file", layout="v1") and `.gitattributes`.
// Returns the birth commit SHA (or existing HEAD SHA if already initialized).
func (r *Repo) InitWithOptions(ctx context.Context, opts InitOptions) (string, error) {
	if r == nil || r.Dir == "" {
		return "", errors.New("repository directory is empty")
	}
	if err := r.Init(ctx, opts.DefaultBranch); err != nil {
		return "", err
	}
	if !opts.BirthFileLine {
		sha, _ := r.headCommit(ctx)
		return sha, nil
	}

	// If HEAD already exists, return it idempotently.
	if head, err := r.headCommit(ctx); err == nil && head != "" {
		return head, nil
	}

	if err := storage.WriteFileLine(r.Dir); err != nil {
		return "", fmt.Errorf("write birth file-line: %w", err)
	}
	if _, err := infra.RunGit(ctx, r.Dir, nil, "add", "--", meta.FilePath, meta.AttrsFile); err != nil {
		return "", fmt.Errorf("stage birth file-line: %w", err)
	}

	msg := strings.TrimSpace(opts.Message)
	if msg == "" {
		msg = "agit: initialize file-line repository"
	}
	if _, err := infra.RunGit(ctx, r.Dir, nil, "commit", "-m", msg); err != nil {
		return "", fmt.Errorf("commit birth file-line: %w", err)
	}
	return r.headCommit(ctx)
}
