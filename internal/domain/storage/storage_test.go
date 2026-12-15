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
			// Duplicate event to verify CAS deduplication + LOG sequence ordering.
			{Kind: adapter.EventAssistantReply, Text: "Hi there!", Timestamp: "2026-12-14T10:00:01Z"},
		},
	}

	m := &meta.SessionMeta{
		SessionID: sess.ID,
		Runtime:   sess.Runtime,
		Repo:      "alice/demo",
		Branch:    "main",
	}

	manifest, err := WriteSession(repoDir, sess, nil, m)
	if err != nil {
		t.Fatalf("WriteSession failed: %v", err)
	}
	if manifest.EventCount != 3 || manifest.TurnCount != 1 {
		t.Fatalf("manifest counts unexpected: %+v", manifest)
	}
	if len(manifest.EventHashes) != 3 {
		t.Fatalf("manifest.EventHashes len = %d, want 3", len(manifest.EventHashes))
	}
	if !meta.IsEventID(manifest.EventHashes[0]) {
		t.Fatalf("expected 40-hex v1 event ID, got %q", manifest.EventHashes[0])
	}
	if manifest.EventHashes[1] != manifest.EventHashes[2] {
		t.Fatalf("expected identical event IDs for duplicate events")
	}

	// Verify layout v1 files exist: LOG, VIEW, .gitattributes, session/meta.json, events/a/b/c/d/<id>.
	for _, rel := range []string{meta.LogFile, meta.ViewFile, meta.AttrsFile, meta.FilePath} {
		if _, err := os.Stat(filepath.Join(repoDir, rel)); err != nil {
			t.Fatalf("expected v1 file %s to exist: %v", rel, err)
		}
	}
	// Verify sharded events directory has exactly 2 deduplicated event files.
	uniqueFiles := 0
	if err := filepath.WalkDir(filepath.Join(repoDir, meta.EventsDir), func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			uniqueFiles++
		}
		return nil
	}); err != nil {
		t.Fatalf("walk events dir: %v", err)
	}
	if uniqueFiles != 2 {
		t.Fatalf("expected 2 deduplicated v1 event files, got %d", uniqueFiles)
	}

	// Verify .gitattributes contains managed v1 blocks.
	attrBytes, err := os.ReadFile(filepath.Join(repoDir, meta.AttrsFile))
	if err != nil {
		t.Fatalf("read .gitattributes: %v", err)
	}
	if !strings.Contains(string(attrBytes), "events/**  -text -merge -diff") {
		t.Fatalf("missing managed v1 .gitattributes rules: %s", string(attrBytes))
	}

	gotSess, gotMeta, gotRaw, err := ReadSession(repoDir)
	if err != nil {
		t.Fatalf("ReadSession failed: %v", err)
	}
	if gotSess.ID != sess.ID || len(gotSess.Events) != 3 {
		t.Fatalf("ReadSession session mismatch: %+v", gotSess)
	}
	if gotMeta.Layout != meta.LayoutV1 || gotMeta.Line != meta.LineSession || !meta.IsBareID(gotMeta.Session) {
		t.Fatalf("ReadSession v1 meta fields mismatch: %+v", gotMeta)
	}
	if gotMeta.TurnCount != 1 || gotMeta.EventCount != 3 || gotMeta.HeadTurnHash == "" {
		t.Fatalf("ReadSession meta mismatch: %+v", gotMeta)
	}
	if !strings.Contains(string(gotRaw), `"Hello"`) {
		t.Fatalf("ReadSession raw missing prompt: %q", string(gotRaw))
	}

	// Corrupt one sharded event file and verify ReadSession detects hash mismatch.
	evRel, err := meta.EventPath(manifest.EventHashes[0])
	if err != nil {
		t.Fatalf("EventPath: %v", err)
	}
	corruptPath := filepath.Join(repoDir, filepath.FromSlash(evRel))
	if err := os.WriteFile(corruptPath, []byte(`{"kind":"user_prompt","text":"tampered"}`+"\n"), 0o644); err != nil {
		t.Fatalf("corrupt event file: %v", err)
	}
	if _, _, _, err := ReadSession(repoDir); err == nil {
		t.Fatalf("expected ReadSession to fail on corrupted content-addressed v1 event")
	}
}

func TestReadSession_BackwardCompatV0(t *testing.T) {
	repoDir := t.TempDir()
	sessDir := filepath.Join(repoDir, SessionDirName)
	if err := os.MkdirAll(sessDir, 0o755); err != nil {
		t.Fatal(err)
	}

	sessionID := meta.SessionHash("/workspace/v0", []byte("v0"))
	v0Meta := map[string]any{
		"line":    "session",
		"session": sessionID,
		"runtime": "omp",
		"cwd":     "/workspace/v0",
		"kind":    "turn",
		"turn":    1,
		"title":   "Legacy V0 Session",
	}
	mb, _ := json.MarshalIndent(v0Meta, "", "  ")
	if err := os.WriteFile(filepath.Join(sessDir, MetaFileName), append(mb, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}

	line1, err := transcript.WrapLine([]byte(`{"kind":"user_prompt","text":"Hello from v0"}`), "omp", sessionID)
	if err != nil {
		t.Fatalf("WrapLine 1: %v", err)
	}
	line2, err := transcript.WrapLine([]byte(`{"kind":"assistant_reply","text":"Hi from v0"}`), "omp", sessionID)
	if err != nil {
		t.Fatalf("WrapLine 2: %v", err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, meta.LegacyLogFile), []byte(line1+line2), 0o644); err != nil {
		t.Fatal(err)
	}

	gotSess, gotMeta, gotRaw, err := ReadSession(repoDir)
	if err != nil {
		t.Fatalf("ReadSession(v0) failed: %v", err)
	}
	if gotMeta.EffectiveLayout() != meta.LayoutV0 {
		t.Fatalf("expected v0 layout, got %q", gotMeta.EffectiveLayout())
	}
	if gotSess.ID != sessionID || len(gotSess.Events) != 2 || gotSess.Events[0].Text != "Hello from v0" {
		t.Fatalf("unexpected v0 session: %+v", gotSess)
	}
	if !strings.Contains(string(gotRaw), "Hello from v0") {
		t.Fatalf("unexpected v0 raw: %q", string(gotRaw))
	}
}

func TestAttributesText_IdempotentAndPreservesUserRules(t *testing.T) {
	initial, err := AttributesText("*.bin binary\n")
	if err != nil {
		t.Fatalf("AttributesText: %v", err)
	}
	if !strings.Contains(initial, "*.bin binary") {
		t.Fatalf("user rule lost:\n%s", initial)
	}
	if !strings.Contains(initial, "events/**  -text -merge -diff") {
		t.Fatalf("objects block missing:\n%s", initial)
	}
	again, err := AttributesText(initial)
	if err != nil {
		t.Fatalf("AttributesText idempotent: %v", err)
	}
	if again != initial {
		t.Fatalf("AttributesText not idempotent:\ngot:\n%s\nwant:\n%s", again, initial)
	}
}

func TestPrepareRawLines_NilSession(t *testing.T) {
	got, err := PrepareRawLines(nil, nil, "")
	if err != nil || got != nil {
		t.Fatalf("PrepareRawLines(nil, nil, '') = (%q, %v), want (nil, nil)", got, err)
	}
	got, err = PrepareRawLines(nil, []byte("not json at all"), "omp")
	if err != nil || got != nil {
		t.Fatalf("PrepareRawLines(nil, non-json, 'omp') = (%q, %v), want (nil, nil)", got, err)
	}
}
