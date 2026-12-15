package store

import (
	"os"
	"path/filepath"
	"testing"
)

func TestStore_FindByPathDotRegressionAndEdgeCases(t *testing.T) {
	storePath := filepath.Join(t.TempDir(), "links.json")
	s := New(storePath)

	// Upsert validation.
	if err := s.Upsert(Link{SessionID: "  "}); err == nil {
		t.Error("Upsert(empty SessionID) expected error")
	}

	// Regression: a stored link with empty NativePath must NOT match FindByPath(".").
	if err := s.Upsert(Link{
		SessionID:  "no-path-sess",
		Runtime:    "omp",
		NativePath: "",
		Owner:      "alice",
		Repo:       "demo",
		Branch:     "main",
	}); err != nil {
		t.Fatalf("Upsert empty NativePath: %v", err)
	}
	if got, err := s.FindByPath("."); err != nil || got != nil {
		t.Fatalf("FindByPath('.') = (%+v, %v), want (nil, nil)", got, err)
	}
	if got, err := s.FindByPath("   "); err != nil || got != nil {
		t.Fatalf("FindByPath('   ') = (%+v, %v), want (nil, nil)", got, err)
	}

	// Upsert with explicit CreatedAt, then update and verify CreatedAt preserved.
	origCreated := "2025-02-02T00:00:00Z"
	if err := s.Upsert(Link{
		SessionID:  "s-a",
		Runtime:    "omp",
		NativePath: "/tmp/a.jsonl",
		Cwd:        "/tmp/proj",
		Owner:      "alice",
		Repo:       "demo",
		Branch:     "main",
		CreatedAt:  origCreated,
	}); err != nil {
		t.Fatalf("Upsert s-a: %v", err)
	}
	if err := s.Upsert(Link{
		SessionID:  "s-a",
		Runtime:    "omp",
		NativePath: "/tmp/a.jsonl",
		Owner:      "alice",
		Repo:       "demo",
		Branch:     "dev",
	}); err != nil {
		t.Fatalf("Upsert update s-a: %v", err)
	}
	gotA, err := s.Get("s-a")
	if err != nil || gotA == nil || gotA.CreatedAt != origCreated || gotA.Branch != "dev" {
		t.Fatalf("Get(s-a) = (%+v, %v)", gotA, err)
	}

	// Missing Get / Delete.
	if got, err := s.Get("missing"); err != nil || got != nil {
		t.Errorf("Get(missing) = (%+v, %v), want (nil, nil)", got, err)
	}
	if ok, err := s.Delete("missing"); err != nil || ok {
		t.Errorf("Delete(missing) = (%v, %v), want (false, nil)", ok, err)
	}

	// FindByRepoBranch with empty branch and tie-breaking sortLinks by SessionID.
	all, err := s.FindByRepoBranch("alice", "demo", "")
	if err != nil || len(all) != 2 {
		t.Fatalf("FindByRepoBranch(empty branch) = (%+v, %v), want 2", all, err)
	}
	none, err := s.FindByRepoBranch("bob", "other", "main")
	if err != nil || len(none) != 0 {
		t.Fatalf("FindByRepoBranch(other) = (%+v, %v), want 0", none, err)
	}

	links := []Link{
		{SessionID: "z", UpdatedAt: "2026-01-01T00:00:00Z"},
		{SessionID: "a", UpdatedAt: "2026-01-01T00:00:00Z"},
	}
	sortLinks(links)
	if links[0].SessionID != "a" || links[1].SessionID != "z" {
		t.Fatalf("sortLinks tie-break failed: %+v", links)
	}
}

func TestStore_CorruptJSONAndVersionZero(t *testing.T) {
	dir := t.TempDir()
	storePath := filepath.Join(dir, "links.json")
	s := New(storePath)

	// Corrupt JSON.
	if err := os.WriteFile(storePath, []byte("{bad"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.Upsert(Link{SessionID: "x"}); err == nil {
		t.Error("Upsert on corrupt JSON expected error")
	}
	if _, err := s.Get("x"); err == nil {
		t.Error("Get on corrupt JSON expected error")
	}
	if _, err := s.FindByPath("/tmp/x"); err == nil {
		t.Error("FindByPath on corrupt JSON expected error")
	}
	if _, err := s.FindByRepoBranch("a", "b", "c"); err == nil {
		t.Error("FindByRepoBranch on corrupt JSON expected error")
	}
	if _, err := s.List(); err == nil {
		t.Error("List on corrupt JSON expected error")
	}
	if _, err := s.Delete("x"); err == nil {
		t.Error("Delete on corrupt JSON expected error")
	}

	// Version 0 file with existing link missing CreatedAt.
	if err := os.WriteFile(storePath, []byte(`{"version":0,"links":[{"session_id":"s0","owner":"a","repo":"r","branch":"m"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.Upsert(Link{SessionID: "s0", Owner: "a", Repo: "r", Branch: "m2"}); err != nil {
		t.Fatalf("Upsert s0: %v", err)
	}
	got, err := s.Get("s0")
	if err != nil || got == nil || got.CreatedAt == "" {
		t.Fatalf("expected CreatedAt populated, got (%+v, %v)", got, err)
	}

	// Store path is a directory -> read error.
	dirAsFile := filepath.Join(t.TempDir(), "links.json")
	if err := os.MkdirAll(dirAsFile, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := New(dirAsFile).List(); err == nil {
		t.Error("List on directory path expected error")
	}
}
