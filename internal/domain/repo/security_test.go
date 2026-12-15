package repo

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/CeChat/agit-go/internal/adapter"
	"github.com/CeChat/agit-go/internal/domain/storage"
	"github.com/CeChat/agit-go/internal/domain/transcript"
	"github.com/CeChat/agit-go/internal/infra"
)

func TestOpen_PathTraversalAndSegmentValidation(t *testing.T) {
	t.Setenv("AGIT_HOME", t.TempDir())

	badSegments := []string{
		"",
		".",
		"..",
		"a/b",
		`a\b`,
		"-evil",
		"--flag",
		"bad\x00null",
		"bad\nline",
		"bad\x7fdel",
	}

	for _, seg := range badSegments {
		if _, err := Open(seg, "valid"); err == nil {
			t.Errorf("Open(%q, %q) succeeded, want error", seg, "valid")
		}
		if _, err := Open("valid", seg); err == nil {
			t.Errorf("Open(%q, %q) succeeded, want error", "valid", seg)
		}
	}

	r, err := Open("alice", "my-repo.1")
	if err != nil {
		t.Fatalf("Open valid repo failed: %v", err)
	}
	if r.Owner != "alice" || r.Name != "my-repo.1" {
		t.Fatalf("unexpected repo: %+v", r)
	}
}

func TestRepo_GitOptionInjectionRejected(t *testing.T) {
	t.Setenv("AGIT_HOME", t.TempDir())
	ctx := context.Background()

	r := OpenAt("alice", "optinj", filepath.Join(t.TempDir(), "repo"))
	if err := r.Init(ctx, "-badbranch"); err == nil {
		t.Error("Init with leading '-' branch expected error")
	}
	if err := r.Init(ctx, "main"); err != nil {
		t.Fatalf("Init: %v", err)
	}
	if _, err := r.CommitSession(ctx, CommitOptions{
		Session:  makeTestSession("s1", "hello", "world"),
		SkipSign: true,
	}); err != nil {
		t.Fatalf("CommitSession: %v", err)
	}

	if err := r.CreateBranch(ctx, "-bad", "main", false); err == nil {
		t.Error("CreateBranch(-bad) expected error")
	}
	if err := r.CreateBranch(ctx, "ok", "--orphan", true); err == nil {
		t.Error("CreateBranch(startPoint=--orphan) expected error")
	}
	if err := r.DeleteBranch(ctx, "-D", false); err == nil {
		t.Error("DeleteBranch(-D) expected error")
	}
	if err := r.Checkout(ctx, "--help"); err == nil {
		t.Error("Checkout(--help) expected error")
	}
	if err := r.CreateTag(ctx, "-d", "HEAD", ""); err == nil {
		t.Error("CreateTag(-d) expected error")
	}
	if err := r.CreateTag(ctx, "v1", "--force", ""); err == nil {
		t.Error("CreateTag(ref=--force) expected error")
	}
	if _, err := r.Log(ctx, "--all", 5); err == nil {
		t.Error("Log(--all) expected error")
	}
	if _, err := r.ShowMeta(ctx, "--stat"); err == nil {
		t.Error("ShowMeta(--stat) expected error")
	}
	if _, err := r.ShowRaw(ctx, "--stat"); err == nil {
		t.Error("ShowRaw(--stat) expected error")
	}
	if _, err := r.ShowSession(ctx, "--stat"); err == nil {
		t.Error("ShowSession(--stat) expected error")
	}
	if _, err := r.DiffBranches(ctx, "--no-index", "main"); err == nil {
		t.Error("DiffBranches(base=--no-index) expected error")
	}
	if _, err := r.DiffBranches(ctx, "main", "--output=/tmp/pwn"); err == nil {
		t.Error("DiffBranches(target=--output=...) expected error")
	}
	if _, err := r.MergeBranch(ctx, "--strategy=ours", ""); err == nil {
		t.Error("MergeBranch(--strategy=ours) expected error")
	}
	if _, err := r.CherryPick(ctx, "--abort"); err == nil {
		t.Error("CherryPick(--abort) expected error")
	}
	if _, err := r.Revert(ctx, "--continue"); err == nil {
		t.Error("Revert(--continue) expected error")
	}
	if err := r.WorktreeAdd(ctx, filepath.Join(t.TempDir(), "wt"), "-bad", true); err == nil {
		t.Error("WorktreeAdd(-bad branch) expected error")
	}
	if err := r.WorktreeAdd(ctx, filepath.Join(t.TempDir(), "wt"), "--detach", false); err == nil {
		t.Error("WorktreeAdd(--detach branch) expected error")
	}
	if err := r.AddRemote(ctx, "-origin", "https://example.com/a.git"); err == nil {
		t.Error("AddRemote(-origin) expected error")
	}
	if err := r.AddRemote(ctx, "origin", "--upload-pack=evil"); err == nil {
		t.Error("AddRemote(--upload-pack=evil) expected error")
	}
}

func TestRepo_ShowSessionLegacyGoHashValidation(t *testing.T) {
	t.Setenv("AGIT_HOME", t.TempDir())
	ctx := context.Background()

	ev := adapter.Event{
		Kind: adapter.EventUserPrompt,
		Text: "hello legacy",
	}
	evHash := transcript.HashEvent(ev)
	evBytes, err := json.Marshal(ev)
	if err != nil {
		t.Fatal(err)
	}

	writeLegacyRepo := func(t *testing.T, hashes []string, eventFiles map[string][]byte) *Repo {
		t.Helper()
		dir := filepath.Join(t.TempDir(), "legacy")
		r := OpenAt("alice", "legacy", dir)
		if err := r.Init(ctx, "main"); err != nil {
			t.Fatalf("Init: %v", err)
		}
		eventsDir := filepath.Join(dir, storage.SessionDirName, storage.EventsDirName)
		if err := os.MkdirAll(eventsDir, 0o755); err != nil {
			t.Fatal(err)
		}
		for name, data := range eventFiles {
			if err := os.WriteFile(filepath.Join(eventsDir, name), data, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		manifest := storage.Manifest{
			Version:     1,
			SessionID:   "legacy-1",
			Runtime:     "omp",
			EventCount:  len(hashes),
			EventHashes: hashes,
		}
		mb, err := json.Marshal(manifest)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, storage.SessionDirName, storage.ManifestFileName), mb, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := infra.RunGit(ctx, dir, nil, "add", "-A"); err != nil {
			t.Fatal(err)
		}
		if _, err := infra.RunGit(ctx, dir, nil, "commit", "-m", "legacy"); err != nil {
			t.Fatal(err)
		}
		return r
	}

	// 1. Valid 64-hex hash matching event content succeeds.
	rValid := writeLegacyRepo(t, []string{evHash}, map[string][]byte{evHash + ".json": evBytes})
	sess, err := rValid.ShowSession(ctx, "HEAD")
	if err != nil {
		t.Fatalf("ShowSession valid legacy failed: %v", err)
	}
	if len(sess.Events) != 1 || sess.Events[0].Text != "hello legacy" {
		t.Fatalf("unexpected legacy session: %+v", sess)
	}

	// 2. Non-64-hex / traversal hash in manifest is rejected.
	for _, badHash := range []string{"../meta", "not-a-hash", "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"} {
		rBad := writeLegacyRepo(t, []string{badHash}, map[string][]byte{evHash + ".json": evBytes})
		if _, err := rBad.ShowSession(ctx, "HEAD"); err == nil {
			t.Errorf("ShowSession with invalid hash %q succeeded, want error", badHash)
		}
	}

	// 3. Tampered event body whose HashEvent(ev) != h is rejected.
	tamperedEv := adapter.Event{Kind: adapter.EventUserPrompt, Text: "tampered content"}
	tamperedBytes, _ := json.Marshal(tamperedEv)
	rTampered := writeLegacyRepo(t, []string{evHash}, map[string][]byte{evHash + ".json": tamperedBytes})
	if _, err := rTampered.ShowSession(ctx, "HEAD"); err == nil {
		t.Error("ShowSession with tampered legacy event succeeded, want hash mismatch error")
	}
}
