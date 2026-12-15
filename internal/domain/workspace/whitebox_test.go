package workspace

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestBinding_RepoFullName(t *testing.T) {
	if got := (Binding{Owner: "", Repo: "r"}).RepoFullName(); got != "" {
		t.Errorf("RepoFullName(empty owner) = %q, want empty", got)
	}
	if got := (Binding{Owner: "o", Repo: ""}).RepoFullName(); got != "" {
		t.Errorf("RepoFullName(empty repo) = %q, want empty", got)
	}
	if got := (Binding{Owner: "alice", Repo: "demo"}).RepoFullName(); got != "alice/demo" {
		t.Errorf("RepoFullName = %q, want alice/demo", got)
	}
}

func TestRegistry_UpdatePreservesCreatedAtAndMissingDirPaths(t *testing.T) {
	regPath := filepath.Join(t.TempDir(), "workspaces.json")
	reg := New(regPath)

	// Empty registry List returns empty slice.
	list, err := reg.List()
	if err != nil || len(list) != 0 {
		t.Fatalf("empty List() = (%v, %v)", list, err)
	}

	// Validation errors.
	if err := reg.Bind(Binding{Dir: "  ", Owner: "a", Repo: "b"}); err == nil {
		t.Error("Bind(empty dir) expected error")
	}
	if err := reg.Bind(Binding{Dir: "/tmp/x", Owner: "", Repo: "b"}); err == nil {
		t.Error("Bind(empty owner) expected error")
	}
	if err := reg.Bind(Binding{Dir: "/tmp/x", Owner: "a", Repo: ""}); err == nil {
		t.Error("Bind(empty repo) expected error")
	}

	// Empty dir errors on Unbind/Get/Resolve/SetAutoSave.
	if _, err := reg.Unbind(""); err == nil {
		t.Error("Unbind(empty) expected error")
	}
	if _, err := reg.Get("   "); err == nil {
		t.Error("Get(empty) expected error")
	}
	if _, err := reg.Resolve(""); err == nil {
		t.Error("Resolve(empty) expected error")
	}
	if err := reg.SetAutoSave("", true); err == nil {
		t.Error("SetAutoSave(empty) expected error")
	}

	// Missing dir on Unbind/Get/SetAutoSave.
	missingDir := filepath.Join(t.TempDir(), "unbound")
	if removed, err := reg.Unbind(missingDir); err != nil || removed {
		t.Errorf("Unbind(missing) = (%v, %v), want (false, nil)", removed, err)
	}
	if got, err := reg.Get(missingDir); err != nil || got != nil {
		t.Errorf("Get(missing) = (%v, %v), want (nil, nil)", got, err)
	}
	if err := reg.SetAutoSave(missingDir, true); err == nil {
		t.Error("SetAutoSave(missing) expected error")
	}

	// Bind with explicit CreatedAt, then update and verify CreatedAt is preserved.
	dirA := filepath.Join(t.TempDir(), "b-proj")
	dirB := filepath.Join(t.TempDir(), "a-proj")
	origCreated := "2025-01-01T00:00:00Z"
	if err := reg.Bind(Binding{
		Dir:       dirA,
		Owner:     "alice",
		Repo:      "r1",
		CreatedAt: origCreated,
	}); err != nil {
		t.Fatalf("Bind dirA: %v", err)
	}
	if err := reg.Bind(Binding{
		Dir:          dirA,
		Owner:        "alice",
		Repo:         "r1-updated",
		PinnedBranch: "dev",
	}); err != nil {
		t.Fatalf("Bind update dirA: %v", err)
	}
	got, err := reg.Get(dirA)
	if err != nil || got == nil {
		t.Fatalf("Get(dirA): (%v, %v)", got, err)
	}
	if got.CreatedAt != origCreated {
		t.Fatalf("CreatedAt = %q, want preserved %q", got.CreatedAt, origCreated)
	}
	if got.Repo != "r1-updated" || got.PinnedBranch != "dev" {
		t.Fatalf("updated fields mismatch: %+v", got)
	}

	// Bind a second dir to verify List sorts by Dir ascending.
	if err := reg.Bind(Binding{Dir: dirB, Owner: "bob", Repo: "r2"}); err != nil {
		t.Fatalf("Bind dirB: %v", err)
	}
	list, err = reg.List()
	if err != nil || len(list) != 2 {
		t.Fatalf("List() = (%v, %v)", list, err)
	}
	if list[0].Dir >= list[1].Dir {
		t.Fatalf("List not sorted ascending: %q vs %q", list[0].Dir, list[1].Dir)
	}
}

func TestRegistry_CorruptJSONAndReadErrors(t *testing.T) {
	dir := t.TempDir()
	regPath := filepath.Join(dir, "workspaces.json")
	reg := New(regPath)

	// Corrupt JSON.
	if err := os.WriteFile(regPath, []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := reg.Bind(Binding{Dir: dir, Owner: "a", Repo: "b"}); err == nil {
		t.Error("Bind on corrupt JSON expected error")
	}
	if _, err := reg.Unbind(dir); err == nil {
		t.Error("Unbind on corrupt JSON expected error")
	}
	if _, err := reg.Get(dir); err == nil {
		t.Error("Get on corrupt JSON expected error")
	}
	if _, err := reg.Resolve(dir); err == nil {
		t.Error("Resolve on corrupt JSON expected error")
	}
	if _, err := reg.List(); err == nil {
		t.Error("List on corrupt JSON expected error")
	}
	if err := reg.SetAutoSave(dir, true); err == nil {
		t.Error("SetAutoSave on corrupt JSON expected error")
	}

	// Version 0 file with existing binding lacking CreatedAt gets normalized on update.
	if err := os.WriteFile(regPath, []byte(`{"version":0,"workspaces":[{"dir":"`+dir+`","owner":"a","repo":"b"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := reg.Bind(Binding{Dir: dir, Owner: "a", Repo: "b2"}); err != nil {
		t.Fatalf("Bind updating entry with empty CreatedAt: %v", err)
	}
	got, err := reg.Get(dir)
	if err != nil || got == nil || got.CreatedAt == "" {
		t.Fatalf("expected CreatedAt populated, got (%+v, %v)", got, err)
	}

	// Registry path is a directory -> ReadFile error.
	dirAsFile := filepath.Join(t.TempDir(), "workspaces.json")
	if err := os.MkdirAll(dirAsFile, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := New(dirAsFile).List(); err == nil {
		t.Error("List on directory path expected error")
	}
}

func TestRegistry_ConcurrentBindUnbindSetAutoSave(t *testing.T) {
	reg := New(filepath.Join(t.TempDir(), "workspaces.json"))
	base := t.TempDir()

	var wg sync.WaitGroup
	for g := 0; g < 6; g++ {
		g := g
		wg.Add(1)
		go func() {
			defer wg.Done()
			d := filepath.Join(base, fmt.Sprintf("ws-%d", g))
			for i := 0; i < 6; i++ {
				if err := reg.Bind(Binding{Dir: d, Owner: "owner", Repo: fmt.Sprintf("repo-%d", i)}); err != nil {
					t.Errorf("Bind(%s): %v", d, err)
				}
				if err := reg.SetAutoSave(d, i%2 == 0); err != nil {
					t.Errorf("SetAutoSave(%s): %v", d, err)
				}
				if _, err := reg.Unbind(d); err != nil {
					t.Errorf("Unbind(%s): %v", d, err)
				}
			}
		}()
	}
	wg.Wait()
}
