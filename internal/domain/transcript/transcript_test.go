package transcript

import (
	"testing"

	"github.com/CeChat/agit-go/internal/adapter"
)

func intPtr(v int) *int { return &v }

func TestEnvelopeRoundTripAndDeterministicHash(t *testing.T) {
	s1 := &adapter.Session{
		ID:      "s1",
		Runtime: "omp",
		Events: []adapter.Event{
			{Kind: adapter.EventUserPrompt, Text: "Turn 1", Timestamp: "2026-12-14T10:00:00Z", Line: intPtr(1)},
			{Kind: adapter.EventAssistantReply, Text: "Reply 1", Timestamp: "2026-12-14T10:00:05Z", Line: intPtr(2)},
			{Kind: adapter.EventUserPrompt, Text: "Turn 2", Timestamp: "2026-12-14T10:01:00Z", Line: intPtr(3)},
			{Kind: adapter.EventToolUse, Tool: "bash", Text: "go test", Line: intPtr(4)},
			{Kind: adapter.EventAssistantReply, Text: "Reply 2", Line: intPtr(5)},
			{Kind: adapter.EventUserPrompt, Text: "Turn 3", Line: intPtr(6)},
			{Kind: adapter.EventAssistantReply, Text: "Reply 3", Line: intPtr(7)},
		},
	}

	envs := FromSession(s1)
	if len(envs) != 7 {
		t.Fatalf("len(envs) = %d, want 7", len(envs))
	}

	// Changing Line must not change HashEvent.
	evA := s1.Events[0]
	evB := evA
	evB.Line = intPtr(999)
	if HashEvent(evA) != HashEvent(evB) {
		t.Fatalf("HashEvent changed when Line changed")
	}

	encoded, err := EncodeJSONL(envs)
	if err != nil {
		t.Fatalf("EncodeJSONL: %v", err)
	}
	decoded, err := DecodeJSONL(encoded)
	if err != nil {
		t.Fatalf("DecodeJSONL: %v", err)
	}
	if len(decoded) != len(envs) {
		t.Fatalf("decoded len = %d, want %d", len(decoded), len(envs))
	}
	for i := range envs {
		if decoded[i].Seq != envs[i].Seq || decoded[i].Hash != envs[i].Hash || decoded[i].Kind != envs[i].Kind {
			t.Fatalf("envelope %d mismatch: got %+v, want %+v", i, decoded[i], envs[i])
		}
	}

	// Slice turn 2 only.
	t2 := SliceByTurn(decoded, 2, 2)
	if len(t2) != 3 || t2[0].Event.Text != "Turn 2" || t2[2].Event.Text != "Reply 2" {
		t.Fatalf("SliceByTurn(2,2) unexpected: %+v", t2)
	}

	// Slice turns 2..end.
	t2End := SliceByTurn(decoded, 2, 0)
	if len(t2End) != 5 {
		t.Fatalf("SliceByTurn(2,0) len = %d, want 5", len(t2End))
	}

	// Sub-turn #2.2 should be the bash tool_use event.
	sub, ok := SliceSubTurn(decoded, 2, 2)
	if !ok || sub.Kind != adapter.EventToolUse || sub.Event.Tool != "bash" {
		t.Fatalf("SliceSubTurn(2,2) = (%+v, %v)", sub, ok)
	}

	// SliceSession convenience.
	slicedSess := SliceSession(s1, 1, 1)
	if len(slicedSess.Events) != 2 {
		t.Fatalf("SliceSession(1,1) events = %d, want 2", len(slicedSess.Events))
	}
}
