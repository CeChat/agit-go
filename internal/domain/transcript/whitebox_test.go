package transcript

import (
	"testing"

	"github.com/CeChat/agit-go/internal/adapter"
)

func TestHashBytesFromSessionAndPreambleSlicing(t *testing.T) {
	h1 := HashBytes([]byte("hello"))
	h2 := HashBytes([]byte("hello"))
	h3 := HashBytes([]byte("world"))
	if len(h1) != 64 || h1 != h2 || h1 == h3 {
		t.Fatalf("HashBytes unexpected: h1=%q h2=%q h3=%q", h1, h2, h3)
	}

	if got := FromSession(nil); got != nil {
		t.Fatalf("FromSession(nil) = %v, want nil", got)
	}
	if got := FromSession(&adapter.Session{}); got != nil {
		t.Fatalf("FromSession(empty) = %v, want nil", got)
	}

	// FromSession deep-copies Paths and Line.
	lineNo := 7
	sess := &adapter.Session{
		ID:      "s-preamble",
		Runtime: "omp",
		Events: []adapter.Event{
			// Preamble event before first EventUserPrompt.
			{Kind: adapter.EventAssistantReply, Text: "system preamble", Paths: []string{"a.go"}, Line: &lineNo},
			{Kind: adapter.EventAssistantReply, Text: "assistant preamble"},
			{Kind: adapter.EventUserPrompt, Text: "user turn 2"},
			{Kind: adapter.EventAssistantReply, Text: "reply turn 2"},
		},
	}
	envs := FromSession(sess)
	if len(envs) != 4 || envs[0].Event.Line == &lineNo || *envs[0].Event.Line != 7 {
		t.Fatalf("FromSession deep-copy failed: %+v", envs[0])
	}

	// DecodeJSONL with blank lines and invalid JSON.
	raw, err := EncodeJSONL(envs)
	if err != nil {
		t.Fatalf("EncodeJSONL: %v", err)
	}
	withBlanks := append([]byte("\n\n"), raw...)
	decoded, err := DecodeJSONL(withBlanks)
	if err != nil || len(decoded) != 4 {
		t.Fatalf("DecodeJSONL(with blanks) = (%d, %v)", len(decoded), err)
	}
	if _, err := DecodeJSONL([]byte("{not-valid-json}\n")); err == nil {
		t.Fatal("DecodeJSONL(invalid JSON) expected error")
	}

	// SliceByTurn edge cases & preamble events.
	if got := SliceByTurn(nil, 1, 1); got != nil {
		t.Errorf("SliceByTurn(nil) = %v, want nil", got)
	}
	if got := SliceByTurn(envs, 3, 1); got != nil {
		t.Errorf("SliceByTurn(end < start) = %v, want nil", got)
	}
	turn1 := SliceByTurn(envs, 0, 1) // startTurn <= 0 -> 1; preamble belongs to turn 1
	if len(turn1) != 2 || turn1[0].Kind != adapter.EventAssistantReply {
		t.Fatalf("SliceByTurn(preamble turn 1) = %+v", turn1)
	}

	// SliceSubTurn invalid bounds.
	if _, ok := SliceSubTurn(envs, 0, 1); ok {
		t.Error("SliceSubTurn(turn=0) expected false")
	}
	if _, ok := SliceSubTurn(envs, 1, 0); ok {
		t.Error("SliceSubTurn(sub=0) expected false")
	}
	if _, ok := SliceSubTurn(envs, 1, 99); ok {
		t.Error("SliceSubTurn(sub out of bounds) expected false")
	}

	// SliceSession(nil).
	if got := SliceSession(nil, 1, 1); got != nil {
		t.Errorf("SliceSession(nil) = %v, want nil", got)
	}
}
