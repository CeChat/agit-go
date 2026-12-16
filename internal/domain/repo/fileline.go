package repo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/CeChat/agit-go/internal/domain/meta"
	"github.com/CeChat/agit-go/internal/domain/storage"
	"github.com/CeChat/agit-go/internal/infra"
)

// FileStatusEntry represents a single changed file in a file-line repository.
type FileStatusEntry struct {
	Path     string `json:"path"`
	Index    string `json:"index"`
	Worktree string `json:"worktree"`
}

// FileLinkRecord is written by FileLink to bind a file-line path to a target ref/path.
type FileLinkRecord struct {
	Version    int    `json:"version"`
	TargetRef  string `json:"target_ref"`
	TargetPath string `json:"target_path"`
}

func sanitizeFileLinePath(relPath string) (string, error) {
	p := filepath.ToSlash(strings.TrimSpace(relPath))
	p = strings.TrimPrefix(p, "./")
	if p == "" || p == "." || strings.HasPrefix(p, "/") || strings.HasPrefix(p, "../") || strings.Contains(p, "/../") || p == ".." {
		return "", fmt.Errorf("repo: invalid file-line path %q", relPath)
	}
	if p == ".git" || strings.HasPrefix(p, ".git/") || meta.IsStoragePath(p) || p == meta.AttrsFile {
		return "", fmt.Errorf("repo: path %q is reserved for AgentGit storage", relPath)
	}
	return p, nil
}

// FileAdd writes content to relPath in the repository working tree and stages it.
func (r *Repo) FileAdd(ctx context.Context, relPath string, content []byte) error {
	clean, err := sanitizeFileLinePath(relPath)
	if err != nil {
		return err
	}
	full := filepath.Join(r.Dir, filepath.FromSlash(clean))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return fmt.Errorf("create parent dir for %s: %w", clean, err)
	}
	if err := os.WriteFile(full, content, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", clean, err)
	}
	if _, err := infra.RunGit(ctx, r.Dir, nil, "add", "--", clean); err != nil {
		return fmt.Errorf("git add %s: %w", clean, err)
	}
	return nil
}

// FileStatus returns modified, staged, or untracked user files in the repository.
func (r *Repo) FileStatus(ctx context.Context) ([]FileStatusEntry, error) {
	out, err := infra.RunGit(ctx, r.Dir, nil, "status", "--porcelain")
	if err != nil {
		return nil, fmt.Errorf("git status: %w", err)
	}
	var entries []FileStatusEntry
	for _, line := range strings.Split(out.Stdout, "\n") {
		if len(line) < 4 {
			continue
		}
		idx := string(line[0])
		wt := string(line[1])
		p := strings.TrimSpace(line[3:])
		if arrow := strings.Index(p, " -> "); arrow >= 0 {
			p = strings.TrimSpace(p[arrow+4:])
		}
		p = strings.Trim(p, `"`)
		entries = append(entries, FileStatusEntry{
			Path:     filepath.ToSlash(p),
			Index:    idx,
			Worktree: wt,
		})
	}
	return entries, nil
}

// FileDiff returns the unified diff of staged/unstaged file-line changes.
func (r *Repo) FileDiff(ctx context.Context, paths ...string) (string, error) {
	hasHead := false
	if sha, err := r.headCommit(ctx); err == nil && sha != "" {
		hasHead = true
	}
	args := []string{"diff"}
	if hasHead {
		args = append(args, "HEAD")
	} else {
		args = append(args, "--cached")
	}
	if len(paths) > 0 {
		args = append(args, "--")
		for _, p := range paths {
			clean, err := sanitizeFileLinePath(p)
			if err != nil {
				return "", err
			}
			args = append(args, clean)
		}
	}
	out, err := infra.RunGit(ctx, r.Dir, nil, args...)
	if err != nil {
		return "", fmt.Errorf("git diff: %w", err)
	}
	return out.Stdout, nil
}

// FileCommit ensures file-line metadata exists, stages pending changes, and commits.
func (r *Repo) FileCommit(ctx context.Context, message string) (string, error) {
	msg := strings.TrimSpace(message)
	if msg == "" {
		msg = "agit: update files"
	}
	// Ensure v1 file-line metadata exists if no session/meta.json is present yet.
	if _, err := os.Stat(filepath.Join(r.Dir, filepath.FromSlash(meta.FilePath))); errors.Is(err, os.ErrNotExist) {
		if err := storage.WriteFileLine(r.Dir); err != nil {
			return "", err
		}
	}
	if _, err := infra.RunGit(ctx, r.Dir, nil, "add", "-A"); err != nil {
		return "", fmt.Errorf("git add -A: %w", err)
	}
	status, err := infra.RunGit(ctx, r.Dir, nil, "status", "--porcelain")
	if err != nil {
		return "", fmt.Errorf("git status: %w", err)
	}
	if strings.TrimSpace(status.Stdout) == "" {
		return r.headCommit(ctx)
	}
	if _, err := infra.RunGit(ctx, r.Dir, nil, "commit", "-m", msg); err != nil {
		return "", fmt.Errorf("git commit: %w", err)
	}
	return r.headCommit(ctx)
}

// FileList lists tracked user files (excluding AgentGit internal storage files) at ref
// (defaults to HEAD when empty).
func (r *Repo) FileList(ctx context.Context, ref string) ([]string, error) {
	target := strings.TrimSpace(ref)
	if target == "" {
		target = "HEAD"
	}
	if err := validateGitArg("ref", target); err != nil {
		return nil, err
	}
	out, err := infra.RunGit(ctx, r.Dir, nil, "ls-tree", "-r", "--name-only", target)
	if err != nil {
		return nil, fmt.Errorf("git ls-tree %s: %w", target, err)
	}
	var files []string
	for _, line := range strings.Split(out.Stdout, "\n") {
		p := strings.TrimSpace(line)
		if p == "" || meta.IsStoragePath(p) || p == meta.AttrsFile {
			continue
		}
		files = append(files, p)
	}
	sort.Strings(files)
	return files, nil
}

// FileGet reads a user file from the working tree (when ref == "") or from git ref:relPath.
func (r *Repo) FileGet(ctx context.Context, ref, relPath string) ([]byte, error) {
	clean, err := sanitizeFileLinePath(relPath)
	if err != nil {
		return nil, err
	}
	target := strings.TrimSpace(ref)
	if target == "" {
		return os.ReadFile(filepath.Join(r.Dir, filepath.FromSlash(clean)))
	}
	if err := validateGitArg("ref", target); err != nil {
		return nil, err
	}
	out, err := infra.RunGit(ctx, r.Dir, nil, "show", target+":"+clean)
	if err != nil {
		return nil, fmt.Errorf("git show %s:%s: %w", target, clean, err)
	}
	return []byte(out.Stdout), nil
}

// FileRm removes a file from the working tree and index.
func (r *Repo) FileRm(ctx context.Context, relPath string, cachedOnly bool) error {
	clean, err := sanitizeFileLinePath(relPath)
	if err != nil {
		return err
	}
	args := []string{"rm", "-f"}
	if cachedOnly {
		args = append(args, "--cached")
	}
	args = append(args, "--", clean)
	if _, err := infra.RunGit(ctx, r.Dir, nil, args...); err != nil {
		// Fall back to removing untracked file on disk.
		if !cachedOnly {
			if rmErr := os.Remove(filepath.Join(r.Dir, filepath.FromSlash(clean))); rmErr == nil {
				return nil
			}
		}
		return fmt.Errorf("git rm %s: %w", clean, err)
	}
	return nil
}

// FileMv moves/renames a file within the repository and stages the move.
func (r *Repo) FileMv(ctx context.Context, srcRel, dstRel string) error {
	src, err := sanitizeFileLinePath(srcRel)
	if err != nil {
		return err
	}
	dst, err := sanitizeFileLinePath(dstRel)
	if err != nil {
		return err
	}
	dstFull := filepath.Join(r.Dir, filepath.FromSlash(dst))
	if err := os.MkdirAll(filepath.Dir(dstFull), 0o755); err != nil {
		return fmt.Errorf("create dst dir: %w", err)
	}
	if _, err := infra.RunGit(ctx, r.Dir, nil, "mv", "--", src, dst); err != nil {
		return fmt.Errorf("git mv %s %s: %w", src, dst, err)
	}
	return nil
}

// FileRestore restores relPath in the working tree from ref (defaults to HEAD).
func (r *Repo) FileRestore(ctx context.Context, ref, relPath string) error {
	clean, err := sanitizeFileLinePath(relPath)
	if err != nil {
		return err
	}
	target := strings.TrimSpace(ref)
	if target == "" {
		target = "HEAD"
	}
	if err := validateGitArg("ref", target); err != nil {
		return err
	}
	if _, err := infra.RunGit(ctx, r.Dir, nil, "checkout", target, "--", clean); err != nil {
		return fmt.Errorf("restore %s from %s: %w", clean, target, err)
	}
	return nil
}

// FileLink writes and stages a JSON link descriptor at relPath pointing to targetRef:targetPath.
func (r *Repo) FileLink(ctx context.Context, relPath, targetRef, targetPath string) error {
	if strings.TrimSpace(targetRef) == "" || strings.TrimSpace(targetPath) == "" {
		return errors.New("repo: targetRef and targetPath are required for FileLink")
	}
	rec := FileLinkRecord{
		Version:    1,
		TargetRef:  strings.TrimSpace(targetRef),
		TargetPath: filepath.ToSlash(strings.TrimSpace(targetPath)),
	}
	raw, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return r.FileAdd(ctx, relPath, raw)
}
