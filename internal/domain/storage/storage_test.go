package storage

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/CeChat/agit-go/internal/adapter"
	"github.com/CeChat/agit-go/internal/domain/meta"
)

func TestWriteAndReadSession(t *testing.T) {
	agitHome := t.TempDir()
	t.Setenv("AGIT_HOME", agitHome)
	repoDir := t.TempDir()

	sess := &adapter.Session{
		ID:      "sess-storage-1",
		Runtime: "omp",
		Cwd:     "/workspace/demo",
		Title:   "Storage roundtrip",
		Model:   "claude-sonnet",
		Events: []adapter.Event{
			{Kind: adapter.EventUserPrompt, Text: "Hello", Timestamp: "2026-12-14T10:00:00Z"},
			{Kind: adapter.EventAssistantReply, Text: "Hi there!", Timestamp: "2026-12-14T10:00:01Z"},
			// Duplicate event to verify CAS deduplication + manifest ordering.
			{Kind: adapter.EventAssistantReply, Text: "Hi there!", Timestamp: "2026-12-14T10:00:01Z"},
		},
	}
	raw := []byte(`{"type":"user","text":"Hello"}` + "\n")

	m := &meta.SessionMeta{
		SessionID: sess.ID,
		Runtime:   sess.Runtime,
		Repo:      "alice/demo",
		Branch:    "main",
	}

	manifest, err := WriteSession(repoDir, sess, raw, m)
	if err != nil {
		t.Fatalf("WriteSession failed: %v", err)
	}
	if manifest.EventCount != 3 || manifest.TurnCount != 1 {
		t.Fatalf("manifest counts unexpected: %+v", manifest)
	}
	if len(manifest.EventHashes) != 3 {
		t.Fatalf("manifest.EventHashes len = %d, want 3", len(manifest.EventHashes))
	}
	if manifest.EventHashes[1] != manifest.EventHashes[2] {
		t.Fatalf("expected identical hashes for duplicate events")
	}

	// Verify content-addressed directory has only 2 unique event files.
	entries, err := os.ReadDir(filepath.Join(repoDir, SessionDirName, EventsDirName))
	if err != nil {
		t.Fatalf("ReadDir events: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("expected 2 deduplicated event files, got %d", len(entries))
	}

	gotSess, gotMeta, gotRaw, err := ReadSession(repoDir)
	if err != nil {
		t.Fatalf("ReadSession failed: %v", err)
	}
	if gotSess.ID != sess.ID || len(gotSess.Events) != 3 || gotSess.Model != "claude-sonnet" {
		t.Fatalf("ReadSession session mismatch: %+v", gotSess)
	}
	if gotMeta.TurnCount != 1 || gotMeta.EventCount != 3 || gotMeta.HeadTurnHash == "" {
		t.Fatalf("ReadSession meta mismatch: %+v", gotMeta)
	}
	if string(gotRaw) != string(raw) {
		t.Fatalf("ReadSession raw = %q, want %q", string(gotRaw), string(raw))
	}

	// Corrupt one event file and verify ReadSession detects hash mismatch.
	corruptPath := filepath.Join(repoDir, SessionDirName, EventsDirName, manifest.EventHashes[0]+".json")
	if err := os.WriteFile(corruptPath, []byte(`{"kind":"user_prompt","text":"tampered"}`), 0o644); err != nil {
		t.Fatalf("corrupt event file: %v", err)
	}
	if _, _, _, err := ReadSession(repoDir); err == nil {
		t.Fatalf("expected ReadSession to fail on corrupted content-addressed event")
	}
}
