package geminicli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CeChat/agit-go/internal/adapter"
)

func TestProjectsJSONMappingAndDiscovery(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GEMINI_HOME", home)

	projJSON := `{"projects":{"/workspace/my-repo":"short123"}}`
	if err := os.WriteFile(filepath.Join(home, "projects.json"), []byte(projJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	chatsDir, ok := ChatsDirFor(home, "/workspace/my-repo")
	if !ok || chatsDir != filepath.Join(home, "tmp", "short123", "chats") {
		t.Fatalf("ChatsDirFor = (%q, %v)", chatsDir, ok)
	}
	if h := ProjectHash("/workspace/my-repo"); len(h) != 64 {
		t.Fatalf("ProjectHash len = %d, want 64 hex chars", len(h))
	}

	if err := os.MkdirAll(chatsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	sessionFile := filepath.Join(chatsDir, "session-2026-12-15-abc.jsonl")
	content := strings.Join([]string{
		`{"sessionId":"gem-proj-1","projectHash":"` + ProjectHash("/workspace/my-repo") + `"}`,
		`{"id":"m1","type":"user","content":"Hello mapped project"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(sessionFile, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	refs, err := New().Discover()
	if err != nil || len(refs) != 1 {
		t.Fatalf("Discover = (%+v, %v)", refs, err)
	}
	if refs[0].ID != "gem-proj-1" || refs[0].Cwd != "/workspace/my-repo" {
		t.Fatalf("expected Cwd resolved from projects.json, got %+v", refs[0])
	}
}

func TestJSONLReplayPatchRewindToAndSet(t *testing.T) {
	jsonl := strings.Join([]string{
		`{"sessionId":"gem-orig","projectHash":"deadbeef"}`,
		`{"$set":{"sessionId":"gem-renamed","title":"Replayed Session"}}`,
		`{"id":"m1","type":"user","content":"First draft"}`,
		`{"id":"m1","type":"user","content":"First final"}`,
		`{"id":"m2","type":"gemini","content":"Drop me via patch"}`,
		`{"id":"m3","type":"gemini","content":"Keep me"}`,
		`{"id":"m4","type":"user","content":"Will be rewound"}`,
		`{"id":"m5","type":"gemini","content":"Also rewound"}`,
		`{"$rewindTo":"m4"}`,
		`{"$patch":{"removeIds":["m2"]}}`,
		`{"id":"m6","type":"user","content":"After rewind"}`,
		`{"$patch":{"orderIds":["m3"]}}`,
	}, "\n") + "\n"

	sess, err := New().Parse([]byte(jsonl))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if sess.ID != "gem-renamed" || sess.Title != "Replayed Session" {
		t.Fatalf("metadata mismatch: id=%q title=%q", sess.ID, sess.Title)
	}
	// Expected final order: m1 ("First final"), m6 ("After rewind"), m3 ("Keep me").
	if len(sess.Events) != 3 {
		t.Fatalf("expected 3 replayed events, got %d: %+v", len(sess.Events), sess.Events)
	}
	if sess.Events[0].Text != "First final" ||
		sess.Events[1].Text != "After rewind" ||
		sess.Events[2].Text != "Keep me" ||
		sess.Events[2].Kind != adapter.EventAssistantReply {
		t.Fatalf("unexpected replayed order/content: %+v", sess.Events)
	}
}
