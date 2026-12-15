package turn

import (
	"testing"

	"github.com/CeChat/agit-go/internal/adapter"
)

func TestTurn_HeadHashPreambleAndDiffRemoved(t *testing.T) {
	if got := HeadHash(nil); got != "" {
		t.Errorf("HeadHash(nil) = %q, want empty", got)
	}
	if got := Split(nil); got != nil {
		t.Errorf("Split(nil) = %v, want nil", got)
	}
	if got := Split(&adapter.Session{}); got != nil {
		t.Errorf("Split(empty) = %v, want nil", got)
	}

	// Preamble events prior to first user prompt + timestamp backfilled from later event.
	sess := &adapter.Session{
		ID: "s-preamble",
		Events: []adapter.Event{
			{Kind: adapter.EventAssistantReply, Text: "boot", Timestamp: ""},
			{Kind: adapter.EventAssistantReply, Text: "ready", Timestamp: "2026-12-14T10:00:00Z"},
			{Kind: adapter.EventUserPrompt, Text: "hello", Timestamp: "2026-12-14T10:01:00Z"},
			{Kind: adapter.EventAssistantReply, Text: "hi", Timestamp: "2026-12-14T10:01:01Z"},
		},
	}
	turns := Split(sess)
	if len(turns) != 2 {
		t.Fatalf("Split(preamble) len = %d, want 2", len(turns))
	}
	if turns[0].Timestamp != "2026-12-14T10:00:00Z" || len(turns[0].Events) != 2 {
		t.Fatalf("unexpected preamble turn: %+v", turns[0])
	}
	if got := HeadHash(turns); got == "" || got != turns[1].Hash {
		t.Fatalf("HeadHash = %q, want %q", got, turns[1].Hash)
	}

	// Diff when target is shorter than base (len(target) < len(base)).
	diff := Diff(turns, turns[:1])
	if diff.Identical || diff.CommonPrefix != 1 || len(diff.Removed) != 1 || len(diff.Added) != 0 {
		t.Fatalf("unexpected Diff(shorter target): %+v", diff)
	}
}
