// Package transcript defines the canonical JSONL envelope, deterministic
// content hashing, and turn/range VIEW slicing for agent session transcripts.
package transcript

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/CeChat/agit-go/internal/adapter"
)

// Envelope is a single canonical JSONL record representing a normalized event.
type Envelope struct {
	Seq       int               `json:"seq"`
	Kind      adapter.EventKind `json:"kind"`
	Hash      string            `json:"hash"`
	Event     *adapter.Event    `json:"event,omitempty"`
	Raw       json.RawMessage   `json:"raw,omitempty"`
	Timestamp string            `json:"timestamp,omitempty"`
}

// canonicalEvent excludes Line so content hashes are deterministic across machines.
type canonicalEvent struct {
	Kind      adapter.EventKind `json:"kind"`
	Text      string            `json:"text,omitempty"`
	Timestamp string            `json:"timestamp,omitempty"`
	Paths     []string          `json:"paths,omitempty"`
	Tool      string            `json:"tool,omitempty"`
}

// HashEvent computes the deterministic SHA-256 hex digest of an adapter.Event,
// excluding machine-dependent Line numbers.
func HashEvent(ev adapter.Event) string {
	ce := canonicalEvent{
		Kind:      ev.Kind,
		Text:      ev.Text,
		Timestamp: ev.Timestamp,
		Paths:     ev.Paths,
		Tool:      ev.Tool,
	}
	b, _ := json.Marshal(ce)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// HashBytes computes the SHA-256 hex digest of raw bytes.
func HashBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// FromSession builds a slice of canonical Envelopes from an adapter.Session.
func FromSession(session *adapter.Session) []Envelope {
	if session == nil || len(session.Events) == 0 {
		return nil
	}
	out := make([]Envelope, len(session.Events))
	for i, ev := range session.Events {
		evCopy := ev
		if len(ev.Paths) > 0 {
			evCopy.Paths = make([]string, len(ev.Paths))
			copy(evCopy.Paths, ev.Paths)
		}
		if ev.Line != nil {
			v := *ev.Line
			evCopy.Line = &v
		}
		rawBytes, _ := json.Marshal(canonicalEvent{
			Kind:      ev.Kind,
			Text:      ev.Text,
			Timestamp: ev.Timestamp,
			Paths:     ev.Paths,
			Tool:      ev.Tool,
		})
		out[i] = Envelope{
			Seq:       i + 1,
			Kind:      ev.Kind,
			Hash:      HashEvent(ev),
			Event:     &evCopy,
			Raw:       json.RawMessage(rawBytes),
			Timestamp: ev.Timestamp,
		}
	}
	return out
}

// EncodeJSONL serializes envelopes into canonical newline-delimited JSON.
func EncodeJSONL(envelopes []Envelope) ([]byte, error) {
	var buf bytes.Buffer
	for i, env := range envelopes {
		b, err := json.Marshal(env)
		if err != nil {
			return nil, fmt.Errorf("marshal envelope seq %d: %w", i+1, err)
		}
		buf.Write(b)
		buf.WriteByte('\n')
	}
	return buf.Bytes(), nil
}

// DecodeJSONL parses newline-delimited JSON into a slice of Envelopes.
func DecodeJSONL(data []byte) ([]Envelope, error) {
	var out []Envelope
	scanner := bufio.NewScanner(bytes.NewReader(data))
	// Support large event payloads (up to 16 MiB per line).
	scanner.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var env Envelope
		if err := json.Unmarshal([]byte(line), &env); err != nil {
			return nil, fmt.Errorf("decode jsonl line %d: %w", lineNo, err)
		}
		out = append(out, env)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("scan jsonl: %w", err)
	}
	return out, nil
}

// SliceByTurn returns a VIEW slice of envelopes spanning the 1-based inclusive
// turn range [startTurn, endTurn]. If startTurn <= 1, slicing begins at turn 1;
// if endTurn <= 0, slicing extends through the final turn.
func SliceByTurn(envelopes []Envelope, startTurn, endTurn int) []Envelope {
	if len(envelopes) == 0 {
		return nil
	}
	if startTurn <= 0 {
		startTurn = 1
	}
	if endTurn > 0 && endTurn < startTurn {
		return nil
	}

	var out []Envelope
	currentTurn := 0
	for _, env := range envelopes {
		if env.Kind == adapter.EventUserPrompt {
			currentTurn++
		} else if currentTurn == 0 {
			// Preamble events before the first prompt belong to turn 1.
			currentTurn = 1
		}
		if currentTurn < startTurn {
			continue
		}
		if endTurn > 0 && currentTurn > endTurn {
			break
		}
		out = append(out, env)
	}
	return out
}

// SliceSubTurn returns the 1-based k-th event inside the 1-based n-th turn
// (corresponding to ref syntax `#n.k`).
func SliceSubTurn(envelopes []Envelope, turnNum, subTurn int) (Envelope, bool) {
	if turnNum <= 0 || subTurn <= 0 {
		return Envelope{}, false
	}
	turnSlice := SliceByTurn(envelopes, turnNum, turnNum)
	if subTurn > len(turnSlice) {
		return Envelope{}, false
	}
	return turnSlice[subTurn-1], true
}

// SliceSession returns a shallow copy of session whose Events are sliced to the
// 1-based inclusive turn range [startTurn, endTurn].
func SliceSession(session *adapter.Session, startTurn, endTurn int) *adapter.Session {
	if session == nil {
		return nil
	}
	envs := SliceByTurn(FromSession(session), startTurn, endTurn)
	events := make([]adapter.Event, 0, len(envs))
	for _, env := range envs {
		if env.Event != nil {
			events = append(events, *env.Event)
		}
	}
	return &adapter.Session{
		ID:      session.ID,
		Runtime: session.Runtime,
		Cwd:     session.Cwd,
		Title:   session.Title,
		Model:   session.Model,
		Events:  events,
	}
}
