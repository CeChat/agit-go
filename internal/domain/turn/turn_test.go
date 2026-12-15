package turn

import (
	"testing"

	"github.com/CeChat/agit-go/internal/adapter"
)

func intPtr(v int) *int { return &v }

func sampleSession(lineOffset int) *adapter.Session {
	return &adapter.Session{
		ID:      "sess-1",
		Runtime: "omp",
		Events: []adapter.Event{
			{Kind: adapter.EventUserPrompt, Text: "Add refs parser", Timestamp: "2026-12-14T10:00:00Z", Line: intPtr(1 + lineOffset)},
			{Kind: adapter.EventToolUse, Tool: "write_file", Paths: []string{"refs.go"}, Line: intPtr(2 + lineOffset)},
			{Kind: adapter.EventFileEdit, Paths: []string{"refs.go"}, Text: "created", Line: intPtr(3 + lineOffset)},
			{Kind: adapter.EventAssistantReply, Text: "Done.", Timestamp: "2026-12-14T10:01:00Z", Line: intPtr(4 + lineOffset)},
			{Kind: adapter.EventTurnEnd, Line: intPtr(5 + lineOffset)},
			{Kind: adapter.EventUserPrompt, Text: "Add unit tests", Timestamp: "2026-12-14T10:02:00Z", Line: intPtr(6 + lineOffset)},
			{Kind: adapter.EventUserInterjection, Text: "Include edge cases", Line: intPtr(7 + lineOffset)},
			{Kind: adapter.EventAssistantReply, Text: "Added tests.", Timestamp: "2026-12-14T10:03:00Z", Line: intPtr(8 + lineOffset)},
		},
	}
}

func TestSplitAndDeterministicHashChain(t *testing.T) {
	t1 := Split(sampleSession(0))
	t2 := Split(sampleSession(500)) // different Line numbers

	if len(t1) != 2 {
		t.Fatalf("len(turns) = %d, want 2", len(t1))
	}
	if t1[0].Index != 1 || len(t1[0].Events) != 5 || t1[0].Prompt != "Add refs parser" {
		t.Fatalf("turn 1 unexpected: %+v", t1[0])
	}
	if t1[1].Index != 2 || len(t1[1].Events) != 3 || t1[1].Prompt != "Add unit tests" {
		t.Fatalf("turn 2 unexpected: %+v", t1[1])
	}
	if t1[0].ParentHash != "" {
		t.Errorf("turn 1 ParentHash = %q, want empty", t1[0].ParentHash)
	}
	if t1[1].ParentHash != t1[0].Hash {
		t.Errorf("turn 2 ParentHash = %q, want %q", t1[1].ParentHash, t1[0].Hash)
	}
	// Hashes must match despite completely different Line numbers.
	for i := range t1 {
		if t1[i].Hash != t2[i].Hash {
			t.Fatalf("turn %d hash mismatch across line offsets: %s != %s", i+1, t1[i].Hash, t2[i].Hash)
		}
	}
}

func TestDiffTurns(t *testing.T) {
	base := Split(sampleSession(0))

	// Identical
	same := Diff(base, Split(sampleSession(10)))
	if !same.Identical || same.CommonPrefix != 2 || same.DivergenceIndex != -1 {
		t.Fatalf("expected identical diff, got %+v", same)
	}

	// Diverged at turn 2 + extra turn 3
	modSess := sampleSession(0)
	modSess.Events[7].Text = "Added comprehensive tests."
	modSess.Events = append(modSess.Events,
		adapter.Event{Kind: adapter.EventUserPrompt, Text: "Run go test"},
		adapter.Event{Kind: adapter.EventAssistantReply, Text: "All green."},
	)
	target := Split(modSess)

	d := Diff(base, target)
	if d.Identical {
		t.Fatal("expected non-identical diff")
	}
	if d.CommonPrefix != 1 || d.DivergenceIndex != 1 {
		t.Fatalf("CommonPrefix=%d DivergenceIndex=%d, want 1, 1", d.CommonPrefix, d.DivergenceIndex)
	}
	if len(d.Removed) != 1 || len(d.Added) != 2 {
		t.Fatalf("Removed=%d Added=%d, want 1, 2", len(d.Removed), len(d.Added))
	}
}
