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

func TestWireEnvelopeCanonicalizationAndHashes(t *testing.T) {
	sessionID := "agit-0123456789abcdef0123456789abcdef01234567"
	// Keys unsorted + HTML characters (<, >, &) that Rust serde_json does NOT escape.
	raw1 := `{"z":"a<b>c&d","a":1}`
	raw2 := `{"a":1,"z":"a<b>c&d"}`

	w1, err := WrapLine([]byte(raw1), "claude-code", sessionID)
	if err != nil {
		t.Fatalf("WrapLine(raw1): %v", err)
	}
	w2, err := WrapLine([]byte(raw2), "claude-code", sessionID)
	if err != nil {
		t.Fatalf("WrapLine(raw2): %v", err)
	}
	if w1 != w2 {
		t.Fatalf("canonical wire envelopes differ:\n%s\nvs\n%s", w1, w2)
	}
	// Verify exact field order and unescaped HTML chars.
	wantPrefix := `{"_source":"claude-code","_session_id":"` + sessionID + `","_object_hash":"`
	if len(w1) < len(wantPrefix) || w1[:len(wantPrefix)] != wantPrefix {
		t.Fatalf("unexpected wire envelope prefix: %s", w1)
	}
	if w1[len(w1)-1] != '\n' {
		t.Fatalf("wire envelope must end with LF")
	}

	// Verify strict parse + event ID.
	env, err := ParseWireEnvelopeLine(w1)
	if err != nil {
		t.Fatalf("ParseWireEnvelopeLine: %v", err)
	}
	if string(env.Content) != `{"a":1,"z":"a<b>c&d"}` {
		t.Fatalf("unexpected canonical content: %s", string(env.Content))
	}
	evID, err := EventID(w1)
	if err != nil {
		t.Fatalf("EventID: %v", err)
	}
	if len(evID) != 40 {
		t.Fatalf("expected 40-char hex event ID, got %q", evID)
	}

	// Non-canonical whitespace or tampered _object_hash must fail strict parse.
	if _, err := ParseWireEnvelopeLine(" " + w1); err == nil {
		t.Fatal("expected non-canonical wire envelope to fail")
	}
}

func TestCanonicalizeJSON_SerdeFloatParity(t *testing.T) {
	// Real OMP session cost field that triggers default serde_json (no float_roundtrip)
	// 1-ULP rounding: 0.00037000000000000005 -> 0.0003700000000000001.
	in := []byte(`{"output":0.00037000000000000005,"whole":0.0,"int":42,"tiny":5.6832e-5,"micro":1e-6}`)
	got, err := CanonicalizeJSON(in)
	if err != nil {
		t.Fatalf("CanonicalizeJSON error: %v", err)
	}
	want := `{"int":42,"micro":1.0e-6,"output":0.0003700000000000001,"tiny":0.000056832,"whole":0.0}`
	if string(got) != want {
		t.Fatalf("CanonicalizeJSON mismatch:\n got: %s\nwant: %s", string(got), want)
	}
}
