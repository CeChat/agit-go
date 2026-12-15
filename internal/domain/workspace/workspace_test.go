package workspace

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWorkspaceRegistryBindResolveAndUnbind(t *testing.T) {
	t.Setenv("AGIT_HOME", t.TempDir())

	projRoot := filepath.Join(t.TempDir(), "myproj")
	subDir := filepath.Join(projRoot, "internal", "domain")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	if err := Bind(Binding{
		Dir:          projRoot,
		Owner:        "alice",
		Repo:         "agit-go",
		PinnedBranch: "main",
		AutoSave:     true,
	}); err != nil {
		t.Fatalf("Bind: %v", err)
	}

	got, err := Get(projRoot)
	if err != nil || got == nil {
		t.Fatalf("Get = (%+v, %v)", got, err)
	}
	if got.RepoFullName() != "alice/agit-go" || got.PinnedBranch != "main" || !got.AutoSave {
		t.Fatalf("unexpected binding: %+v", got)
	}

	// Resolve from nested subdirectory must walk up to projRoot.
	resolved, err := Resolve(subDir)
	if err != nil || resolved == nil {
		t.Fatalf("Resolve(subDir) = (%+v, %v)", resolved, err)
	}
	if resolved.Dir != got.Dir {
		t.Fatalf("Resolve dir = %q, want %q", resolved.Dir, got.Dir)
	}

	if err := SetAutoSave(projRoot, false); err != nil {
		t.Fatalf("SetAutoSave: %v", err)
	}
	gotAfter, err := Get(projRoot)
	if err != nil || gotAfter.AutoSave {
		t.Fatalf("expected AutoSave=false, got (%+v, %v)", gotAfter, err)
	}

	list, err := List()
	if err != nil || len(list) != 1 {
		t.Fatalf("List = (%+v, %v)", list, err)
	}

	removed, err := Unbind(projRoot)
	if err != nil || !removed {
		t.Fatalf("Unbind = (%v, %v)", removed, err)
	}
	afterUnbind, err := Resolve(subDir)
	if err != nil || afterUnbind != nil {
		t.Fatalf("expected nil after Unbind, got (%+v, %v)", afterUnbind, err)
	}
}
