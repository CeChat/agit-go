package repo

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CeChat/agit-go/internal/adapter"
	"github.com/CeChat/agit-go/internal/domain/meta"
	"github.com/CeChat/agit-go/internal/infra"
)

func TestOpenAt_InitAndCommitSessionEdgeCases(t *testing.T) {
	t.Setenv("AGIT_HOME", t.TempDir())
	ctx := context.Background()

	// Nil / empty Repo checks.
	var nilRepo *Repo
	if nilRepo.Exists() {
		t.Fatal("nil Repo.Exists() should be false")
	}
	if err := nilRepo.Init(ctx, "main"); err == nil {
		t.Fatal("nil Repo.Init expected error")
	}
	if (&Repo{}).Exists() {
		t.Fatal("empty Repo.Exists() should be false")
	}
	if _, err := Open("", ""); err == nil {
		t.Fatal("Open('', '') expected error")
	}

	// OpenAt + CommitSession auto-Init + nil session error.
	dir := filepath.Join(t.TempDir(), "custom-repo")
	r := OpenAt("alice", "auto", dir)
	if _, err := r.CommitSession(ctx, CommitOptions{}); err == nil {
		t.Fatal("CommitSession(nil session) expected error")
	}

	// Session with empty Title and no events -> default message "session(omp): 0 turns".
	emptySess := &adapter.Session{ID: "s-empty", Runtime: "omp"}
	cEmpty, err := r.CommitSession(ctx, CommitOptions{
		Session:  emptySess,
		SkipSign: true,
	})
	if err != nil {
		t.Fatalf("CommitSession auto-init: %v", err)
	}
	if !r.Exists() || cEmpty.CommitHash == "" || cEmpty.NoChange {
		t.Fatalf("unexpected auto-init commit result: %+v", cEmpty)
	}
	logs, err := r.Log(ctx, "", 1)
	if err != nil || len(logs) != 1 || !strings.Contains(logs[0].Subject, "0 turns") {
		t.Fatalf("expected default turns subject, got (%+v, %v)", logs, err)
	}

	// Session with duplicate events and empty Title (uses Gist) -> default message with title.
	dupEv := adapter.Event{Kind: adapter.EventUserPrompt, Text: "Hello duplicate"}
	dupSess := &adapter.Session{
		ID:      "s-dup",
		Runtime: "omp",
		Events:  []adapter.Event{dupEv, dupEv},
	}
	cDup, err := r.CommitSession(ctx, CommitOptions{
		Session:  dupSess,
		Meta:     &meta.SessionMeta{Author: "bob", CreatedAt: "2026-01-01T00:00:00Z"},
		SkipSign: true,
	})
	if err != nil {
		t.Fatalf("CommitSession dup: %v", err)
	}
	logs, err = r.Log(ctx, "", 1)
	if err != nil || len(logs) != 1 || !strings.Contains(logs[0].Subject, "Hello duplicate") {
		t.Fatalf("expected title subject, got (%+v, %v)", logs, err)
	}

	// ShowSession / ShowMeta / ShowRaw with empty ref (defaults to HEAD) & duplicate event cache.
	shown, err := r.ShowSession(ctx, "")
	if err != nil || len(shown.Events) != 2 {
		t.Fatalf("ShowSession('') = (%+v, %v)", shown, err)
	}
	if _, err := r.ShowMeta(ctx, ""); err != nil {
		t.Fatalf("ShowMeta(''): %v", err)
	}
	if _, err := r.ShowRaw(ctx, ""); err != nil {
		t.Fatalf("ShowRaw(''): %v", err)
	}

	// NoChange (without tag, then with tag). Retry once in case RFC3339 second ticks over.
	sameOpts := CommitOptions{
		Session:  dupSess,
		Meta:     &meta.SessionMeta{Author: "bob", CreatedAt: "2026-01-01T00:00:00Z"},
		SkipSign: true,
	}
	var noChangeRes *CommitResult
	for attempt := 0; attempt < 2; attempt++ {
		noChangeRes, err = r.CommitSession(ctx, sameOpts)
		if err != nil {
			t.Fatalf("CommitSession NoChange attempt %d: %v", attempt, err)
		}
		if noChangeRes.NoChange {
			break
		}
	}
	if !noChangeRes.NoChange {
		t.Fatal("expected NoChange=true on identical session commit")
	}

	// NoChange with Tag creates the tag on HEAD.
	sameOpts.Tag = "tag-on-nochange"
	sameOpts.TagMessage = "nochange tag"
	var taggedRes *CommitResult
	for attempt := 0; attempt < 2; attempt++ {
		taggedRes, err = r.CommitSession(ctx, sameOpts)
		if err != nil {
			t.Fatalf("CommitSession NoChange+Tag: %v", err)
		}
		if taggedRes.NoChange {
			break
		}
		sameOpts.Tag = "tag-on-nochange-2"
	}
	if !taggedRes.NoChange || taggedRes.Tag == "" {
		t.Fatalf("expected NoChange with tag, got %+v", taggedRes)
	}

	// AllowEmpty creates a new commit even when nothing changed.
	allowEmptyOpts := CommitOptions{
		Session:    dupSess,
		Meta:       &meta.SessionMeta{Author: "bob", CreatedAt: "2026-01-01T00:00:00Z"},
		Message:    "forced empty commit",
		AllowEmpty: true,
		SkipSign:   true,
	}
	cAllow, err := r.CommitSession(ctx, allowEmptyOpts)
	if err != nil {
		t.Fatalf("CommitSession AllowEmpty: %v", err)
	}
	if cAllow.NoChange || cAllow.CommitHash == cDup.CommitHash {
		t.Fatalf("AllowEmpty should create new commit, got %+v", cAllow)
	}

	// Init with empty defaultBranch on a fresh dir.
	r2 := OpenAt("alice", "defbranch", filepath.Join(t.TempDir(), "r2"))
	if err := r2.Init(ctx, ""); err != nil {
		t.Fatalf("Init default branch: %v", err)
	}
}

func TestRepo_DetachedHeadWorktreesStatusAndValidation(t *testing.T) {
	t.Setenv("AGIT_HOME", t.TempDir())
	ctx := context.Background()

	dir := filepath.Join(t.TempDir(), "main-repo")
	r := OpenAt("alice", "wt", dir)
	if err := r.Init(ctx, "main"); err != nil {
		t.Fatalf("Init: %v", err)
	}

	sess := makeTestSession("s1", "First", "Reply")
	c1, err := r.CommitSession(ctx, CommitOptions{Session: sess, SkipSign: true})
	if err != nil {
		t.Fatalf("CommitSession: %v", err)
	}

	// Validation errors on empty args.
	if err := r.CreateBranch(ctx, "", "", false); err == nil {
		t.Error("CreateBranch empty name expected error")
	}
	if err := r.DeleteBranch(ctx, "", false); err == nil {
		t.Error("DeleteBranch empty name expected error")
	}
	if err := r.Checkout(ctx, ""); err == nil {
		t.Error("Checkout empty ref expected error")
	}
	if err := r.CreateTag(ctx, "", "", ""); err == nil {
		t.Error("CreateTag empty name expected error")
	}
	if _, err := r.DiffBranches(ctx, "", "main"); err == nil {
		t.Error("DiffBranches empty base expected error")
	}
	if _, err := r.DiffBranches(ctx, "no-such-ref", "main"); err == nil {
		t.Error("DiffBranches bad base expected error")
	}
	if _, err := r.DiffBranches(ctx, "main", "no-such-ref"); err == nil {
		t.Error("DiffBranches bad target expected error")
	}
	if err := r.ForkBranch(ctx, "main", ""); err == nil {
		t.Error("ForkBranch empty name expected error")
	}
	if _, err := r.MergeBranch(ctx, "", ""); err == nil {
		t.Error("MergeBranch empty source expected error")
	}
	if _, err := r.CherryPick(ctx, ""); err == nil {
		t.Error("CherryPick empty ref expected error")
	}
	if _, err := r.Revert(ctx, ""); err == nil {
		t.Error("Revert empty ref expected error")
	}
	if err := r.WorktreeAdd(ctx, "", "b", true); err == nil {
		t.Error("WorktreeAdd empty path expected error")
	}
	if err := r.WorktreeAdd(ctx, filepath.Join(t.TempDir(), "x"), "", true); err == nil {
		t.Error("WorktreeAdd createBranch=true empty branch expected error")
	}
	if err := r.WorktreeRemove(ctx, "", false); err == nil {
		t.Error("WorktreeRemove empty path expected error")
	}
	if err := r.AddRemote(ctx, "", "https://example.com/a.git"); err == nil {
		t.Error("AddRemote empty name expected error")
	}
	if _, err := r.ShowMeta(ctx, "nonexistent-ref"); err == nil {
		t.Error("ShowMeta bad ref expected error")
	}
	if _, err := r.ShowRaw(ctx, "nonexistent-ref"); err == nil {
		t.Error("ShowRaw bad ref expected error")
	}
	if _, err := r.ShowSession(ctx, "nonexistent-ref"); err == nil {
		t.Error("ShowSession bad ref expected error")
	}

	// Detached HEAD CurrentBranch returns ("", nil).
	if err := r.Checkout(ctx, c1.CommitHash); err != nil {
		t.Fatalf("Checkout detached: %v", err)
	}
	cur, err := r.CurrentBranch(ctx)
	if err != nil || cur != "" {
		t.Fatalf("CurrentBranch on detached HEAD = (%q, %v), want ('', nil)", cur, err)
	}
	if err := r.Checkout(ctx, "main"); err != nil {
		t.Fatalf("Checkout main: %v", err)
	}

	// WorktreeAdd with createBranch=false (detached and existing branch) + WorktreeList detached + WorktreeRemove force=true.
	if err := r.CreateBranch(ctx, "existing-wt-branch", "main", false); err != nil {
		t.Fatalf("CreateBranch: %v", err)
	}
	wtExisting := filepath.Join(t.TempDir(), "wt-existing")
	if err := r.WorktreeAdd(ctx, wtExisting, "existing-wt-branch", false); err != nil {
		t.Fatalf("WorktreeAdd existing branch: %v", err)
	}
	wtDetached := filepath.Join(t.TempDir(), "wt-detached")
	if err := r.WorktreeAdd(ctx, wtDetached, c1.CommitHash, false); err != nil {
		t.Fatalf("WorktreeAdd detached: %v", err)
	}
	wts, err := r.WorktreeList(ctx)
	if err != nil || len(wts) != 3 {
		t.Fatalf("WorktreeList = (%+v, %v), want 3", wts, err)
	}
	foundDetached := false
	for _, wt := range wts {
		if wt.Detached {
			foundDetached = true
		}
	}
	if !foundDetached {
		t.Fatalf("expected a detached worktree in %+v", wts)
	}
	if err := r.WorktreeRemove(ctx, wtExisting, true); err != nil {
		t.Fatalf("WorktreeRemove force: %v", err)
	}
	if err := r.WorktreeRemove(ctx, wtDetached, true); err != nil {
		t.Fatalf("WorktreeRemove detached: %v", err)
	}

	// WorktreeList on a bare repo sets Bare=true.
	bareDir := filepath.Join(t.TempDir(), "bare.git")
	if err := os.MkdirAll(bareDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := infra.RunGit(ctx, bareDir, nil, "init", "--bare"); err != nil {
		t.Fatalf("git init --bare: %v", err)
	}
	bareRepo := OpenAt("alice", "bare", bareDir)
	bareWts, err := bareRepo.WorktreeList(ctx)
	if err != nil || len(bareWts) != 1 || !bareWts[0].Bare {
		t.Fatalf("WorktreeList(bare) = (%+v, %v), want Bare=true", bareWts, err)
	}

	// Status with tracking branch, staged, modified, and untracked files.
	if err := r.AddRemote(ctx, "origin", bareDir); err != nil {
		t.Fatalf("AddRemote: %v", err)
	}
	if _, err := infra.RunGit(ctx, r.Dir, nil, "push", "-u", "origin", "main"); err != nil {
		t.Fatalf("git push -u: %v", err)
	}
	// Create untracked file, modify tracked file, and stage a new file.
	if err := os.WriteFile(filepath.Join(r.Dir, "untracked.txt"), []byte("u\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.Dir, "staged.txt"), []byte("s\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := infra.RunGit(ctx, r.Dir, nil, "add", "staged.txt"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.Dir, "session", "raw.jsonl"), []byte("modified\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := r.Status(ctx)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if st.Clean || st.Branch != "main" || len(st.Untracked) == 0 || len(st.Staged) == 0 || len(st.Modified) == 0 {
		t.Fatalf("unexpected Status: %+v", st)
	}

	// Non-repo directory returns errors on git read operations.
	nonRepo := OpenAt("alice", "nope", t.TempDir())
	if _, err := nonRepo.CurrentBranch(ctx); err == nil {
		t.Error("CurrentBranch on non-repo expected error")
	}
	if _, err := nonRepo.Branches(ctx); err == nil {
		t.Error("Branches on non-repo expected error")
	}
	if _, err := nonRepo.Tags(ctx); err == nil {
		t.Error("Tags on non-repo expected error")
	}
	if _, err := nonRepo.Remotes(ctx); err == nil {
		t.Error("Remotes on non-repo expected error")
	}
	if _, err := nonRepo.Status(ctx); err == nil {
		t.Error("Status on non-repo expected error")
	}
	if _, err := nonRepo.WorktreeList(ctx); err == nil {
		t.Error("WorktreeList on non-repo expected error")
	}
	if _, err := nonRepo.Log(ctx, "", 0); err == nil {
		t.Error("Log on non-repo expected error")
	}
}

func TestRepo_ConflictsAndForceDeleteBranch(t *testing.T) {
	t.Setenv("AGIT_HOME", t.TempDir())
	ctx := context.Background()

	r := OpenAt("alice", "conflicts", filepath.Join(t.TempDir(), "repo"))
	if err := r.Init(ctx, "main"); err != nil {
		t.Fatalf("Init: %v", err)
	}

	// Base commit with conflict.txt = "base\n".
	conflictFile := filepath.Join(r.Dir, "conflict.txt")
	if err := os.WriteFile(conflictFile, []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := infra.RunGit(ctx, r.Dir, nil, "add", "conflict.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := infra.RunGit(ctx, r.Dir, nil, "commit", "-m", "base"); err != nil {
		t.Fatal(err)
	}

	// Branch side-a modifies conflict.txt -> "side-a\n".
	if err := r.CreateBranch(ctx, "side-a", "main", true); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(conflictFile, []byte("side-a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := infra.RunGit(ctx, r.Dir, nil, "commit", "-am", "side-a change"); err != nil {
		t.Fatal(err)
	}
	sideACommit, err := r.headCommit(ctx)
	if err != nil {
		t.Fatal(err)
	}

	// Switch to main and modify conflict.txt -> "main-change\n".
	if err := r.Checkout(ctx, "main"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(conflictFile, []byte("main-change\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := infra.RunGit(ctx, r.Dir, nil, "commit", "-am", "main change"); err != nil {
		t.Fatal(err)
	}
	mainCommit1, err := r.headCommit(ctx)
	if err != nil {
		t.Fatal(err)
	}

	// MergeBranch conflict error (with empty message -> --no-edit path).
	if _, err := r.MergeBranch(ctx, "side-a", ""); err == nil {
		t.Fatal("MergeBranch expected conflict error")
	}
	_, _ = infra.RunGit(ctx, r.Dir, nil, "merge", "--abort")

	// CherryPick conflict error.
	if _, err := r.CherryPick(ctx, sideACommit); err == nil {
		t.Fatal("CherryPick expected conflict error")
	}
	_, _ = infra.RunGit(ctx, r.Dir, nil, "cherry-pick", "--abort")

	// Second commit on main overwriting conflict.txt -> "main-v2\n", then Revert mainCommit1 conflicts.
	if err := os.WriteFile(conflictFile, []byte("main-v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := infra.RunGit(ctx, r.Dir, nil, "commit", "-am", "main v2"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Revert(ctx, mainCommit1); err == nil {
		t.Fatal("Revert expected conflict error")
	}
	_, _ = infra.RunGit(ctx, r.Dir, nil, "revert", "--abort")

	// DeleteBranch(force=true) deletes unmerged side-a branch.
	if err := r.DeleteBranch(ctx, "side-a", true); err != nil {
		t.Fatalf("DeleteBranch(force=true): %v", err)
	}
}
