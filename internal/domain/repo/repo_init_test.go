package repo

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CeChat/agit-go/internal/infra"
)

func TestRepoInitBranchesAndErrors(t *testing.T) {
	ctx := context.Background()

	t.Run("nil receiver and empty dir", func(t *testing.T) {
		var nilRepo *Repo
		if err := nilRepo.Init(ctx, "main"); err == nil {
			t.Fatal("expected error for nil Repo")
		}
		emptyRepo := OpenAt("alice", "demo", "")
		if err := emptyRepo.Init(ctx, "main"); err == nil {
			t.Fatal("expected error for empty Repo.Dir")
		}
	})

	t.Run("default branch setup when empty or whitespace", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "default-branch")
		r := OpenAt("alice", "demo", dir)
		if err := r.Init(ctx, "   "); err != nil {
			t.Fatalf("Init with whitespace branch failed: %v", err)
		}
		if !r.Exists() {
			t.Fatal("expected repo to exist after Init")
		}
		head, err := os.ReadFile(filepath.Join(dir, ".git", "HEAD"))
		if err != nil {
			t.Fatalf("read .git/HEAD: %v", err)
		}
		if got := strings.TrimSpace(string(head)); got != "ref: refs/heads/main" {
			t.Fatalf(".git/HEAD = %q, want %q", got, "ref: refs/heads/main")
		}

		// Verify custom default branch as well.
		customDir := filepath.Join(t.TempDir(), "custom-branch")
		customRepo := OpenAt("alice", "custom", customDir)
		if err := customRepo.Init(ctx, "trunk"); err != nil {
			t.Fatalf("Init with custom branch failed: %v", err)
		}
		head, err = os.ReadFile(filepath.Join(customDir, ".git", "HEAD"))
		if err != nil {
			t.Fatalf("read custom .git/HEAD: %v", err)
		}
		if got := strings.TrimSpace(string(head)); got != "ref: refs/heads/trunk" {
			t.Fatalf("custom .git/HEAD = %q, want %q", got, "ref: refs/heads/trunk")
		}
	})

	t.Run("re-initializing existing repo preserves history and restores git config", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "reinit")
		r := OpenAt("alice", "reinit", dir)
		if err := r.Init(ctx, "main"); err != nil {
			t.Fatalf("first Init: %v", err)
		}

		// Create a commit so we can verify re-init is non-destructive.
		res, err := r.CommitSession(ctx, CommitOptions{
			Session: makeTestSession("s-reinit", "first", "reply"),
			Raw:     []byte(`{"prompt":"first"}` + "\n"),
			Author:  "alice",
			Message: "initial commit",
		})
		if err != nil {
			t.Fatalf("CommitSession: %v", err)
		}

		// Override local git user.name to verify re-Init restores defaultGitUser.
		if _, err := infra.RunGit(ctx, dir, nil, "config", "user.name", "SomeoneElse"); err != nil {
			t.Fatalf("override git user.name: %v", err)
		}

		if err := r.Init(ctx, "other-branch"); err != nil {
			t.Fatalf("re-Init: %v", err)
		}

		// Commit history and active branch should remain intact.
		branch, err := r.CurrentBranch(ctx)
		if err != nil {
			t.Fatalf("CurrentBranch: %v", err)
		}
		if branch != "main" {
			t.Fatalf("CurrentBranch after re-Init = %q, want %q", branch, "main")
		}
		head, err := r.headCommit(ctx)
		if err != nil {
			t.Fatalf("headCommit: %v", err)
		}
		if head != res.CommitHash {
			t.Fatalf("headCommit after re-Init = %q, want %q", head, res.CommitHash)
		}

		nameOut, err := infra.RunGit(ctx, dir, nil, "config", "--get", "user.name")
		if err != nil {
			t.Fatalf("read git user.name: %v", err)
		}
		if got := strings.TrimSpace(nameOut.Stdout); got != defaultGitUser {
			t.Fatalf("git user.name = %q, want %q", got, defaultGitUser)
		}
		emailOut, err := infra.RunGit(ctx, dir, nil, "config", "--get", "user.email")
		if err != nil {
			t.Fatalf("read git user.email: %v", err)
		}
		if got := strings.TrimSpace(emailOut.Stdout); got != defaultGitEmail {
			t.Fatalf("git user.email = %q, want %q", got, defaultGitEmail)
		}
	})

	t.Run("invalid or unwritable path returns mkdir error", func(t *testing.T) {
		tmp := t.TempDir()
		blocker := filepath.Join(tmp, "not-a-dir")
		if err := os.WriteFile(blocker, []byte("file"), 0o644); err != nil {
			t.Fatalf("write blocker file: %v", err)
		}

		r := OpenAt("alice", "blocked", filepath.Join(blocker, "nested"))
		err := r.Init(ctx, "main")
		if err == nil {
			t.Fatal("expected Init to fail when parent path is a regular file")
		}
		if !strings.Contains(err.Error(), "create repo dir") {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("git init error with invalid branch name", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "bad-branch")
		r := OpenAt("alice", "bad-branch", dir)
		err := r.Init(ctx, "bad..branch")
		if err == nil {
			t.Fatal("expected Init to fail for invalid git branch name")
		}
		if !strings.Contains(err.Error(), "git init") {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("git config error on corrupted .git file", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "corrupt-git")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		// A regular .git file with invalid content makes r.Exists() == true
		// so Init skips git init and fails on git config user.name.
		if err := os.WriteFile(filepath.Join(dir, ".git"), []byte("not a valid gitdir pointer\n"), 0o644); err != nil {
			t.Fatalf("write corrupt .git: %v", err)
		}

		r := OpenAt("alice", "corrupt", dir)
		err := r.Init(ctx, "main")
		if err == nil {
			t.Fatal("expected Init to fail on corrupted .git file")
		}
		if !strings.Contains(err.Error(), "configure git user.name") {
			t.Fatalf("unexpected error: %v", err)
		}
	})
}
