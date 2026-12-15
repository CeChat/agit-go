package repo

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CeChat/agit-go/internal/adapter"
	"github.com/CeChat/agit-go/internal/domain/meta"
)

func makeTestSession(id, prompt, reply string, extraTurns ...[2]string) *adapter.Session {
	events := []adapter.Event{
		{Kind: adapter.EventUserPrompt, Text: prompt, Timestamp: "2026-12-14T10:00:00Z"},
		{Kind: adapter.EventAssistantReply, Text: reply, Timestamp: "2026-12-14T10:00:05Z"},
	}
	for _, pair := range extraTurns {
		events = append(events,
			adapter.Event{Kind: adapter.EventUserPrompt, Text: pair[0], Timestamp: "2026-12-14T10:01:00Z"},
			adapter.Event{Kind: adapter.EventAssistantReply, Text: pair[1], Timestamp: "2026-12-14T10:01:05Z"},
		)
	}
	return &adapter.Session{
		ID:      id,
		Runtime: "omp",
		Cwd:     "/workspace/demo",
		Title:   prompt,
		Events:  events,
	}
}

func TestRepoLifecycleAndGitOperations(t *testing.T) {
	t.Setenv("AGIT_HOME", t.TempDir())
	ctx := context.Background()

	r, err := Open("alice", "demo")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if r.Exists() {
		t.Fatal("expected repo not to exist before Init")
	}

	if err := r.Init(ctx, "main"); err != nil {
		t.Fatalf("Init: %v", err)
	}
	if !r.Exists() {
		t.Fatal("expected repo to exist after Init")
	}

	// Commit 1 on main with tag v1.
	sess1 := makeTestSession("s1", "Bootstrap project", "Bootstrapped.")
	raw1 := []byte(`{"prompt":"Bootstrap project"}` + "\n")
	c1, err := r.CommitSession(ctx, CommitOptions{
		Session: sess1,
		Raw:     raw1,
		Author:  "alice",
		Message: "initial session",
		Tag:     "v1",
	})
	if err != nil {
		t.Fatalf("CommitSession 1: %v", err)
	}
	if c1.CommitHash == "" || c1.Branch != "main" {
		t.Fatalf("unexpected commit 1 result: %+v", c1)
	}

	// Verify ShowMeta & Ed25519 signature + ShowRaw.
	gotMeta, err := r.ShowMeta(ctx, "v1")
	if err != nil {
		t.Fatalf("ShowMeta(v1): %v", err)
	}
	ok, err := meta.Verify(gotMeta)
	if err != nil || !ok {
		t.Fatalf("meta.Verify(ShowMeta(v1)) = (%v, %v), want (true, nil)", ok, err)
	}
	if gotMeta.Layout != meta.LayoutV1 || gotMeta.Line != meta.LineSession || !meta.IsBareID(gotMeta.Session) {
		t.Fatalf("expected v1 session meta, got: %+v", gotMeta)
	}
	gotRaw, err := r.ShowRaw(ctx, "HEAD")
	if err != nil || !strings.Contains(string(gotRaw), "Bootstrap project") {
		t.Fatalf("ShowRaw = (%q, %v), want content containing Bootstrap project", string(gotRaw), err)
	}

	// Status should be clean after commit.
	st, err := r.Status(ctx)
	if err != nil || !st.Clean || st.Branch != "main" {
		t.Fatalf("Status = (%+v, %v), want clean on main", st, err)
	}

	// Tags & Log.
	tags, err := r.Tags(ctx)
	if err != nil || len(tags) != 1 || tags[0] != "v1" {
		t.Fatalf("Tags = (%v, %v)", tags, err)
	}
	if err := r.CreateTag(ctx, "v1-annotated", c1.CommitHash, "release v1"); err != nil {
		t.Fatalf("CreateTag annotated: %v", err)
	}

	// ForkBranch -> feat/a, add a second turn and commit.
	if err := r.ForkBranch(ctx, "main", "feat/a"); err != nil {
		t.Fatalf("ForkBranch: %v", err)
	}
	cur, err := r.CurrentBranch(ctx)
	if err != nil || cur != "feat/a" {
		t.Fatalf("CurrentBranch = (%q, %v), want feat/a", cur, err)
	}

	sess2 := makeTestSession("s1", "Bootstrap project", "Bootstrapped.", [2]string{"Add feature A", "Feature A added."})
	c2, err := r.CommitSession(ctx, CommitOptions{
		Session: sess2,
		Message: "add feature A",
	})
	if err != nil {
		t.Fatalf("CommitSession 2: %v", err)
	}

	// DiffBranches main vs feat/a.
	diff, err := r.DiffBranches(ctx, "main", "feat/a")
	if err != nil {
		t.Fatalf("DiffBranches: %v", err)
	}
	if diff.TurnDiff.CommonPrefix != 1 || len(diff.TurnDiff.Added) != 1 || len(diff.TurnDiff.Removed) != 0 {
		t.Fatalf("unexpected TurnDiff: %+v", diff.TurnDiff)
	}

	// Switch back to main and MergeBranch feat/a.
	if err := r.Checkout(ctx, "main"); err != nil {
		t.Fatalf("Checkout main: %v", err)
	}
	mergeHash, err := r.MergeBranch(ctx, "feat/a", "merge feat/a")
	if err != nil || mergeHash == "" {
		t.Fatalf("MergeBranch: (%q, %v)", mergeHash, err)
	}

	// CreateBranch + DeleteBranch.
	if err := r.CreateBranch(ctx, "temp-branch", "main", false); err != nil {
		t.Fatalf("CreateBranch: %v", err)
	}
	branches, err := r.Branches(ctx)
	if err != nil || len(branches) != 3 {
		t.Fatalf("Branches = (%v, %v), want 3", branches, err)
	}
	if err := r.DeleteBranch(ctx, "temp-branch", false); err != nil {
		t.Fatalf("DeleteBranch: %v", err)
	}

	// Create a branch from c1, CherryPick c2, then Revert it.
	if err := r.CreateBranch(ctx, "cherry-target", c1.CommitHash, true); err != nil {
		t.Fatalf("CreateBranch cherry-target: %v", err)
	}
	cpHash, err := r.CherryPick(ctx, c2.CommitHash)
	if err != nil || cpHash == "" {
		t.Fatalf("CherryPick: (%q, %v)", cpHash, err)
	}
	revHash, err := r.Revert(ctx, cpHash)
	if err != nil || revHash == "" {
		t.Fatalf("Revert: (%q, %v)", revHash, err)
	}

	logEntries, err := r.Log(ctx, "cherry-target", 5)
	if err != nil || len(logEntries) != 3 {
		t.Fatalf("Log(cherry-target) len=%d err=%v, want 3", len(logEntries), err)
	}
	if !strings.HasPrefix(logEntries[0].Subject, "Revert") {
		t.Errorf("expected top commit to be Revert, got %q", logEntries[0].Subject)
	}

	// WorktreeAdd / WorktreeList / WorktreeRemove.
	wtPath := filepath.Join(t.TempDir(), "wt-exp")
	if err := r.WorktreeAdd(ctx, wtPath, "wt-branch", true); err != nil {
		t.Fatalf("WorktreeAdd: %v", err)
	}
	wts, err := r.WorktreeList(ctx)
	if err != nil || len(wts) != 2 {
		t.Fatalf("WorktreeList = (%+v, %v), want 2", wts, err)
	}
	if err := r.WorktreeRemove(ctx, wtPath, false); err != nil {
		t.Fatalf("WorktreeRemove: %v", err)
	}

	// AddRemote / Remotes.
	if err := r.AddRemote(ctx, "origin", "https://agent-git.com/alice/demo.git"); err != nil {
		t.Fatalf("AddRemote: %v", err)
	}
	remotes, err := r.Remotes(ctx)
	if err != nil || len(remotes) != 1 || remotes[0].Name != "origin" {
		t.Fatalf("Remotes = (%+v, %v)", remotes, err)
	}
}
