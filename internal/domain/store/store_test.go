package store

import (
	"fmt"
	"sync"
	"testing"
)

func TestStoreCRUDAndConcurrency(t *testing.T) {
	t.Setenv("AGIT_HOME", t.TempDir())

	l1 := Link{
		SessionID:    "sess-1",
		Runtime:      "omp",
		NativePath:   "/tmp/sessions/sess-1.jsonl",
		Cwd:          "/workspace/app",
		Owner:        "alice",
		Repo:         "app",
		Branch:       "main",
		LastCommit:   "abc123",
		LastTurnHash: "hash1",
	}
	if err := Upsert(l1); err != nil {
		t.Fatalf("Upsert l1: %v", err)
	}

	got, err := Get("sess-1")
	if err != nil || got == nil {
		t.Fatalf("Get(sess-1) = (%v, %v)", got, err)
	}
	if got.Owner != "alice" || got.CreatedAt == "" || got.UpdatedAt == "" {
		t.Fatalf("unexpected link: %+v", got)
	}

	// Update preserves CreatedAt.
	origCreated := got.CreatedAt
	l1.LastCommit = "def456"
	if err := Upsert(l1); err != nil {
		t.Fatalf("Upsert update: %v", err)
	}
	got2, err := FindByPath("/tmp/sessions/../sessions/sess-1.jsonl")
	if err != nil || got2 == nil || got2.LastCommit != "def456" {
		t.Fatalf("FindByPath = (%+v, %v)", got2, err)
	}
	if got2.CreatedAt != origCreated {
		t.Errorf("CreatedAt changed: %q -> %q", origCreated, got2.CreatedAt)
	}

	l2 := Link{
		SessionID: "sess-2",
		Runtime:   "claude-code",
		Owner:     "alice",
		Repo:      "app",
		Branch:    "feat/x",
	}
	if err := Upsert(l2); err != nil {
		t.Fatalf("Upsert l2: %v", err)
	}

	mainLinks, err := FindByRepoBranch("alice", "app", "main")
	if err != nil || len(mainLinks) != 1 || mainLinks[0].SessionID != "sess-1" {
		t.Fatalf("FindByRepoBranch(main) = (%+v, %v)", mainLinks, err)
	}
	allRepoLinks, err := FindByRepoBranch("alice", "app", "")
	if err != nil || len(allRepoLinks) != 2 {
		t.Fatalf("FindByRepoBranch(all) = (%+v, %v)", allRepoLinks, err)
	}

	deleted, err := Delete("sess-2")
	if err != nil || !deleted {
		t.Fatalf("Delete(sess-2) = (%v, %v)", deleted, err)
	}
	deletedAgain, err := Delete("sess-2")
	if err != nil || deletedAgain {
		t.Fatalf("Delete(sess-2) second time = (%v, %v)", deletedAgain, err)
	}

	// Concurrent upserts protected by file lock.
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			err := Upsert(Link{
				SessionID: fmt.Sprintf("conc-%d", idx),
				Runtime:   "omp",
				Owner:     "bob",
				Repo:      "conc",
				Branch:    "main",
			})
			if err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent Upsert error: %v", err)
	}

	all, err := List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(all) != 9 { // sess-1 + 8 conc-*
		t.Fatalf("List len = %d, want 9", len(all))
	}
}
