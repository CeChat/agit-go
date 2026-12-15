// Package turn splits normalized sessions into conversational turns,
// computes deterministic SHA-256 hash chains across turns, and diffs turn lists.
package turn

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	"github.com/CeChat/agit-go/internal/adapter"
)

// Turn represents a single conversational turn starting at an EventUserPrompt
// and encompassing all subsequent events until the next EventUserPrompt.
type Turn struct {
	Index      int             `json:"index"`
	Prompt     string          `json:"prompt,omitempty"`
	Events     []adapter.Event `json:"events"`
	ParentHash string          `json:"parent_hash,omitempty"`
	Hash       string          `json:"hash"`
	Timestamp  string          `json:"timestamp,omitempty"`
}

// DiffResult describes the structural difference between two turn sequences.
type DiffResult struct {
	CommonPrefix    int    `json:"common_prefix"`
	DivergenceIndex int    `json:"divergence_index"` // -1 when sequences are identical
	Removed         []Turn `json:"removed,omitempty"`
	Added           []Turn `json:"added,omitempty"`
	Identical       bool   `json:"identical"`
}

// canonicalEvent strips machine- and runtime-dependent fields (such as Line)
// so turn hashes are identical across machines and runtimes.
type canonicalEvent struct {
	Kind      adapter.EventKind `json:"kind"`
	Text      string            `json:"text,omitempty"`
	Timestamp string            `json:"timestamp,omitempty"`
	Paths     []string          `json:"paths,omitempty"`
	Tool      string            `json:"tool,omitempty"`
}

// Split segments a Session into an ordered slice of Turns with a deterministic
// SHA-256 hash chain.
func Split(session *adapter.Session) []Turn {
	if session == nil || len(session.Events) == 0 {
		return nil
	}

	var turns []Turn
	var current *Turn

	flush := func() {
		if current != nil && len(current.Events) > 0 {
			turns = append(turns, *current)
			current = nil
		}
	}

	for _, ev := range session.Events {
		if ev.Kind == adapter.EventUserPrompt {
			flush()
			current = &Turn{
				Prompt:    ev.Text,
				Timestamp: ev.Timestamp,
				Events:    []adapter.Event{cloneEvent(ev)},
			}
			continue
		}
		if current == nil {
			// Leading events prior to the first user prompt are grouped into
			// an initial turn so no session content is lost.
			current = &Turn{
				Timestamp: ev.Timestamp,
				Events:    []adapter.Event{cloneEvent(ev)},
			}
			continue
		}
		if current.Timestamp == "" && ev.Timestamp != "" {
			current.Timestamp = ev.Timestamp
		}
		current.Events = append(current.Events, cloneEvent(ev))
	}
	flush()

	ComputeChain(turns)
	return turns
}

// ComputeChain populates Index (1-based), ParentHash, and Hash for each turn
// in place using a deterministic SHA-256 chain.
func ComputeChain(turns []Turn) {
	prev := ""
	for i := range turns {
		turns[i].Index = i + 1
		turns[i].ParentHash = prev
		turns[i].Hash = ComputeHash(prev, turns[i].Events)
		prev = turns[i].Hash
	}
}

// ComputeHash computes the deterministic SHA-256 hash for a turn given its
// parent turn hash and events (excluding Line numbers).
func ComputeHash(parentHash string, events []adapter.Event) string {
	canonical := make([]canonicalEvent, len(events))
	for i, ev := range events {
		var paths []string
		if len(ev.Paths) > 0 {
			paths = make([]string, len(ev.Paths))
			copy(paths, ev.Paths)
		}
		canonical[i] = canonicalEvent{
			Kind:      ev.Kind,
			Text:      ev.Text,
			Timestamp: ev.Timestamp,
			Paths:     paths,
			Tool:      ev.Tool,
		}
	}

	payload, _ := json.Marshal(struct {
		Parent string           `json:"parent"`
		Events []canonicalEvent `json:"events"`
	}{
		Parent: parentHash,
		Events: canonical,
	})

	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:])
}

// HeadHash returns the hash of the final turn, or empty string if turns is empty.
func HeadHash(turns []Turn) string {
	if len(turns) == 0 {
		return ""
	}
	return turns[len(turns)-1].Hash
}

// Diff compares two turn lists, finding their common prefix, divergence index,
// removed turns (in base after divergence), and added turns (in target after divergence).
func Diff(base, target []Turn) DiffResult {
	minLen := len(base)
	if len(target) < minLen {
		minLen = len(target)
	}

	common := 0
	for common < minLen && base[common].Hash == target[common].Hash {
		common++
	}

	if common == len(base) && common == len(target) {
		return DiffResult{
			CommonPrefix:    common,
			DivergenceIndex: -1,
			Identical:       true,
		}
	}

	var removed, added []Turn
	if common < len(base) {
		removed = make([]Turn, len(base)-common)
		copy(removed, base[common:])
	}
	if common < len(target) {
		added = make([]Turn, len(target)-common)
		copy(added, target[common:])
	}

	return DiffResult{
		CommonPrefix:    common,
		DivergenceIndex: common,
		Removed:         removed,
		Added:           added,
		Identical:       false,
	}
}

func cloneEvent(ev adapter.Event) adapter.Event {
	out := ev
	if len(ev.Paths) > 0 {
		out.Paths = make([]string, len(ev.Paths))
		copy(out.Paths, ev.Paths)
	}
	if ev.Line != nil {
		v := *ev.Line
		out.Line = &v
	}
	return out
}
