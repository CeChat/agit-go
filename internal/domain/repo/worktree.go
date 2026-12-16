package repo

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// WorktreePointer describes the resolved Git directory layout for a standard repo
// or a linked Git worktree without spawning git or acquiring any locks.
type WorktreePointer struct {
	WorktreeDir string `json:"worktree_dir"`
	GitDir      string `json:"git_dir"`
	CommonDir   string `json:"common_dir"`
	IsLinked    bool   `json:"is_linked"`
}

// ReadWorktreePointer inspects `<dir>/.git` (directory or `gitdir:` file) and resolves
// both the worktree's GitDir and the repository's CommonDir lock-free.
func ReadWorktreePointer(dir string) (*WorktreePointer, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, errors.New("repo: directory is required")
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	dotGit := filepath.Join(absDir, ".git")
	info, err := os.Stat(dotGit)
	if err != nil {
		return nil, fmt.Errorf("repo: stat %s: %w", dotGit, err)
	}

	if info.IsDir() {
		return &WorktreePointer{
			WorktreeDir: absDir,
			GitDir:      dotGit,
			CommonDir:   dotGit,
			IsLinked:    false,
		}, nil
	}

	// Linked worktree: `.git` is a text file containing `gitdir: <path>`.
	raw, err := os.ReadFile(dotGit)
	if err != nil {
		return nil, fmt.Errorf("repo: read %s: %w", dotGit, err)
	}
	line := strings.TrimSpace(string(raw))
	target, ok := strings.CutPrefix(line, "gitdir:")
	if !ok {
		return nil, fmt.Errorf("repo: invalid .git pointer file %s", dotGit)
	}
	target = strings.TrimSpace(target)
	gitDir := target
	if !filepath.IsAbs(gitDir) {
		gitDir = filepath.Clean(filepath.Join(absDir, gitDir))
	}

	commonDir := gitDir
	if commRaw, err := os.ReadFile(filepath.Join(gitDir, "commondir")); err == nil {
		relCommon := strings.TrimSpace(string(commRaw))
		if relCommon != "" {
			if filepath.IsAbs(relCommon) {
				commonDir = filepath.Clean(relCommon)
			} else {
				commonDir = filepath.Clean(filepath.Join(gitDir, relCommon))
			}
		}
	}

	return &WorktreePointer{
		WorktreeDir: absDir,
		GitDir:      gitDir,
		CommonDir:   commonDir,
		IsLinked:    true,
	}, nil
}

// HeadState holds the lock-free resolved HEAD state of a Git worktree.
type HeadState struct {
	Ref      string `json:"ref,omitempty"`
	Branch   string `json:"branch,omitempty"`
	Commit   string `json:"commit,omitempty"`
	Detached bool   `json:"detached"`
	Unborn   bool   `json:"unborn"`
}

// ReadHeadLockFree resolves HEAD (symbolic ref -> loose ref or packed-refs) directly
// from `.git/` files without spawning `git` or taking locks.
func ReadHeadLockFree(dir string) (*HeadState, error) {
	wp, err := ReadWorktreePointer(dir)
	if err != nil {
		return nil, err
	}
	headRaw, err := os.ReadFile(filepath.Join(wp.GitDir, "HEAD"))
	if err != nil {
		return nil, fmt.Errorf("repo: read HEAD: %w", err)
	}
	headLine := strings.TrimSpace(string(headRaw))
	if ref, ok := strings.CutPrefix(headLine, "ref:"); ok {
		ref = strings.TrimSpace(ref)
		branch := strings.TrimPrefix(ref, "refs/heads/")
		if branch == ref {
			branch = ""
		}
		sha, found, err := resolveRefLockFree(wp.GitDir, wp.CommonDir, ref)
		if err != nil {
			return nil, err
		}
		return &HeadState{
			Ref:      ref,
			Branch:   branch,
			Commit:   sha,
			Detached: false,
			Unborn:   !found,
		}, nil
	}
	return &HeadState{
		Commit:   headLine,
		Detached: true,
		Unborn:   headLine == "",
	}, nil
}

func resolveRefLockFree(gitDir, commonDir, ref string) (string, bool, error) {
	// 1. Check loose ref in gitDir, then commonDir.
	for _, base := range []string{gitDir, commonDir} {
		p := filepath.Join(base, filepath.FromSlash(ref))
		if b, err := os.ReadFile(p); err == nil {
			val := strings.TrimSpace(string(b))
			if val != "" {
				return val, true, nil
			}
		}
	}
	// 2. Check packed-refs in commonDir.
	packedPath := filepath.Join(commonDir, "packed-refs")
	f, err := os.Open(packedPath)
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	defer func() { _ = f.Close() }()

	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "^") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[1] == ref {
			return fields[0], true, nil
		}
	}
	return "", false, sc.Err()
}
