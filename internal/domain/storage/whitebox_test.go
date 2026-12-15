package storage

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CeChat/agit-go/internal/adapter"
	"github.com/CeChat/agit-go/internal/domain/meta"
	"github.com/CeChat/agit-go/internal/domain/transcript"
)

func TestWriteSession_EmptyRawFallbackAndNilMetaDefaults(t *testing.T) {
	if _, err := WriteSession("", &adapter.Session{}, nil, nil); err == nil {
		t.Fatal("WriteSession(empty repoDir) expected error")
	}
	if _, err := WriteSession(t.TempDir(), nil, nil, nil); err == nil {
		t.Fatal("WriteSession(nil session) expected error")
	}

	// repoDir is a regular file -> MkdirAll fails.
	fileAsDir := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(fileAsDir, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteSession(fileAsDir, &adapter.Session{ID: "s1"}, nil, nil); err == nil {
		t.Fatal("WriteSession(file as repoDir) expected error")
	}

	repoDir := t.TempDir()
	sess := &adapter.Session{
		ID:      "sess-fallback",
		Runtime: "claude-code",
		Cwd:     "/repo/demo",
		Title:   "Fallback test",
		Events: []adapter.Event{
			{Kind: adapter.EventUserPrompt, Text: "ping"},
			{Kind: adapter.EventAssistantReply, Text: "pong"},
		},
	}

	// Pass raw=nil and m=nil.
	manifest, err := WriteSession(repoDir, sess, nil, nil)
	if err != nil {
		t.Fatalf("WriteSession(nil raw, nil meta): %v", err)
	}
	if manifest.RawSHA256 == "" {
		t.Fatal("expected non-empty RawSHA256 for fallback JSONL")
	}

	gotSess, gotMeta, gotRaw, err := ReadSession(repoDir)
	if err != nil {
		t.Fatalf("ReadSession: %v", err)
	}
	if len(gotRaw) == 0 || transcript.HashBytes(gotRaw) != manifest.RawSHA256 {
		t.Fatalf("fallback raw hash mismatch: got %s, want %s", transcript.HashBytes(gotRaw), manifest.RawSHA256)
	}
	if gotMeta.Version != meta.CurrentVersion || gotMeta.SessionID != sess.ID ||
		gotMeta.Runtime != sess.Runtime || gotMeta.Cwd != sess.Cwd || gotMeta.Title != sess.Title {
		t.Fatalf("default meta fields not populated: %+v", gotMeta)
	}
	if gotSess.ID != sess.ID || len(gotSess.Events) != 2 {
		t.Fatalf("unexpected session: %+v", gotSess)
	}

	// Rewriting identical session hits the existing-event os.Stat skip path.
	if _, err := WriteSession(repoDir, sess, gotRaw, gotMeta); err != nil {
		t.Fatalf("second WriteSession: %v", err)
	}
}

func TestReadSession_ErrorsTraversalAndRawIntegrity(t *testing.T) {
	if _, _, _, err := ReadSession(""); err == nil {
		t.Fatal("ReadSession(empty) expected error")
	}

	// Missing meta.json.
	emptyRepo := t.TempDir()
	if _, _, _, err := ReadSession(emptyRepo); err == nil {
		t.Fatal("ReadSession(missing meta) expected error")
	}

	// Corrupt meta.json.
	sessDir := filepath.Join(emptyRepo, SessionDirName)
	if err := os.MkdirAll(sessDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sessDir, MetaFileName), []byte("{bad"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := ReadSession(emptyRepo); err == nil {
		t.Fatal("ReadSession(corrupt meta) expected error")
	}

	// Valid meta.json, missing manifest.json.
	validMeta, _ := json.Marshal(meta.SessionMeta{Version: 1, SessionID: "s-m", Runtime: "omp", Cwd: "/c", Title: "T"})
	if err := os.WriteFile(filepath.Join(sessDir, MetaFileName), validMeta, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := ReadSession(emptyRepo); err == nil {
		t.Fatal("ReadSession(missing manifest) expected error")
	}

	// Corrupt manifest.json.
	if err := os.WriteFile(filepath.Join(sessDir, ManifestFileName), []byte("{bad"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := ReadSession(emptyRepo); err == nil {
		t.Fatal("ReadSession(corrupt manifest) expected error")
	}

	// Path-traversal and malformed hashes in manifest.EventHashes must be rejected.
	badHashes := []string{
		"../meta",
		"sub/hash",
		strings.Repeat("A", 64), // uppercase rejected
		strings.Repeat("a", 63), // too short
		strings.Repeat("g", 64), // non-hex
		"",
	}
	for _, bh := range badHashes {
		mb, _ := json.Marshal(Manifest{Version: 1, EventHashes: []string{bh}})
		if err := os.WriteFile(filepath.Join(sessDir, ManifestFileName), mb, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, _, _, err := ReadSession(emptyRepo); err == nil {
			t.Errorf("ReadSession accepted invalid hash %q", bh)
		}
	}

	// Missing event file for valid 64-char hex hash.
	missingHash := strings.Repeat("0", 64)
	mb, _ := json.Marshal(Manifest{Version: 1, EventHashes: []string{missingHash}})
	if err := os.WriteFile(filepath.Join(sessDir, ManifestFileName), mb, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := ReadSession(emptyRepo); err == nil {
		t.Fatal("ReadSession(missing event file) expected error")
	}

	// Corrupt JSON inside event file.
	evDir := filepath.Join(sessDir, EventsDirName)
	if err := os.MkdirAll(evDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(evDir, missingHash+".json"), []byte("{not-json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := ReadSession(emptyRepo); err == nil {
		t.Fatal("ReadSession(corrupt event JSON) expected error")
	}

	// Manifest with empty metadata fields falls back to meta.json, and missing raw.jsonl is allowed.
	mb, _ = json.Marshal(Manifest{Version: 1, EventHashes: nil})
	if err := os.WriteFile(filepath.Join(sessDir, ManifestFileName), mb, 0o644); err != nil {
		t.Fatal(err)
	}
	gotSess, _, gotRaw, err := ReadSession(emptyRepo)
	if err != nil {
		t.Fatalf("ReadSession(meta fallback, no raw): %v", err)
	}
	if gotSess.ID != "s-m" || gotSess.Runtime != "omp" || gotSess.Cwd != "/c" || gotSess.Title != "T" {
		t.Fatalf("meta fallback failed: %+v", gotSess)
	}
	if gotRaw != nil {
		t.Fatalf("expected nil raw when raw.jsonl absent, got %q", gotRaw)
	}

	// raw.jsonl is a directory -> ReadFile error (!ErrNotExist).
	rawPath := filepath.Join(sessDir, RawFileName)
	if err := os.MkdirAll(rawPath, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := ReadSession(emptyRepo); err == nil {
		t.Fatal("ReadSession(raw.jsonl is dir) expected error")
	}
	_ = os.RemoveAll(rawPath)

	// Tampered raw.jsonl in legacy Go layout detected via manifest.RawSHA256.
	repoDir := t.TempDir()
	legacySessDir := filepath.Join(repoDir, SessionDirName)
	if err := os.MkdirAll(filepath.Join(legacySessDir, EventsDirName), 0o755); err != nil {
		t.Fatal(err)
	}
	legacyMeta, _ := json.Marshal(meta.SessionMeta{Version: 1, SessionID: "sess-raw-check", Runtime: "omp"})
	if err := os.WriteFile(filepath.Join(legacySessDir, MetaFileName), legacyMeta, 0o644); err != nil {
		t.Fatal(err)
	}
	legacyManifest, _ := json.Marshal(Manifest{Version: 1, SessionID: "sess-raw-check", Runtime: "omp", RawSHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"})
	if err := os.WriteFile(filepath.Join(legacySessDir, ManifestFileName), legacyManifest, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacySessDir, RawFileName), []byte("tampered-raw\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := ReadSession(repoDir); err == nil || !strings.Contains(err.Error(), "raw.jsonl hash mismatch") {
		t.Fatalf("expected raw.jsonl hash mismatch error, got: %v", err)
	}
}

func TestWriteFileAtomic_ErrorPaths(t *testing.T) {
	// Non-existent directory -> CreateTemp fails.
	missingDir := filepath.Join(t.TempDir(), "does-not-exist", "file.txt")
	if err := writeFileAtomic(missingDir, []byte("data"), 0o644); err == nil {
		t.Fatal("writeFileAtomic(missing dir) expected error")
	}

	// Target path is an existing directory -> Rename fails and temp file is cleaned up.
	targetDir := filepath.Join(t.TempDir(), "existing-dir")
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeFileAtomic(targetDir, []byte("data"), 0o644); err == nil {
		t.Fatal("writeFileAtomic(target is dir) expected error")
	}
}
