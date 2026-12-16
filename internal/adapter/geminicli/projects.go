package geminicli

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

// ProjectRoot normalizes cwd for Gemini CLI's projects.json key and projectHash.
func ProjectRoot(cwd string) string {
	cleaned := filepath.Clean(strings.TrimSpace(cwd))
	if cleaned == "." || cleaned == "" {
		return "/"
	}
	return cleaned
}

// ProjectKey returns the projects.json map key for cwd (lowercased on Windows).
func ProjectKey(cwd string) string {
	root := ProjectRoot(cwd)
	if runtime.GOOS == "windows" {
		return strings.ToLower(root)
	}
	return root
}

// ProjectHash computes Gemini CLI's lowercase hex SHA-256 of the project root.
func ProjectHash(cwd string) string {
	sum := sha256.Sum256([]byte(ProjectRoot(cwd)))
	return hex.EncodeToString(sum[:])
}

// LoadProjects reads <home>/projects.json (read-only) and returns a map of
// project root -> short project ID. Missing or malformed files return an empty map.
func LoadProjects(home string) map[string]string {
	out := make(map[string]string)
	data, err := os.ReadFile(filepath.Join(home, "projects.json"))
	if err != nil {
		return out
	}
	var doc struct {
		Projects map[string]string `json:"projects"`
	}
	if err := json.Unmarshal(data, &doc); err != nil || doc.Projects == nil {
		return out
	}
	for k, v := range doc.Projects {
		if strings.TrimSpace(k) != "" && strings.TrimSpace(v) != "" {
			out[k] = v
		}
	}
	return out
}

// ReverseProjects returns short project ID -> project root path from projects.json.
func ReverseProjects(home string) map[string]string {
	fwd := LoadProjects(home)
	rev := make(map[string]string, len(fwd))
	for root, shortID := range fwd {
		if _, exists := rev[shortID]; !exists {
			rev[shortID] = root
		}
	}
	return rev
}

// ChatsDirFor returns <home>/tmp/<short_id>/chats for cwd if projects.json maps it.
func ChatsDirFor(home, cwd string) (string, bool) {
	projects := LoadProjects(home)
	shortID, ok := projects[ProjectKey(cwd)]
	if !ok || shortID == "" {
		return "", false
	}
	return filepath.Join(home, "tmp", shortID, "chats"), true
}

// Replay tracks Gemini CLI JSONL message ordering across $rewindTo, $patch, and $set.
type Replay struct {
	order []string
	held  map[string]bool
	msgs  map[string]map[string]any
	lines map[string]int
}

// NewReplay creates an empty Gemini CLI JSONL replay state.
func NewReplay() *Replay {
	return &Replay{
		held:  make(map[string]bool),
		msgs:  make(map[string]map[string]any),
		lines: make(map[string]int),
	}
}

// Apply replays one parsed JSONL record in Gemini CLI loader order:
// $rewindTo, then $patch (removeIds, orderIds), then message id, then $set.messages.
func (r *Replay) Apply(rec map[string]any, lineNum int) {
	if target, ok := rec["$rewindTo"].(string); ok && target != "" {
		r.Rewind(target)
		return
	}
	if patch, ok := rec["$patch"].(map[string]any); ok {
		if rem, ok := patch["removeIds"].([]any); ok {
			for _, item := range rem {
				if id, ok := item.(string); ok && id != "" {
					r.Remove(id)
				}
			}
		}
		if ord, ok := patch["orderIds"].([]any); ok {
			ids := make([]string, 0, len(ord))
			for _, item := range ord {
				if id, ok := item.(string); ok && id != "" {
					ids = append(ids, id)
				}
			}
			r.Reorder(ids)
		}
		return
	}
	if setObj, ok := rec["$set"].(map[string]any); ok {
		if msgs, ok := setObj["messages"].([]any); ok {
			r.order = r.order[:0]
			clear(r.held)
			clear(r.msgs)
			clear(r.lines)
			for _, item := range msgs {
				m, ok := item.(map[string]any)
				if !ok {
					continue
				}
				if _, isPatch := m["$patch"]; isPatch {
					continue
				}
				id := strVal(m["id"])
				if id == "" {
					continue
				}
				r.upsert(id, m, lineNum)
			}
		}
		return
	}
	// Skip metadata header record (has sessionId + projectHash and no message role/type).
	if _, hasSID := rec["sessionId"]; hasSID {
		if _, hasHash := rec["projectHash"]; hasHash {
			return
		}
	}
	id := strVal(rec["id"])
	if id == "" {
		// Anonymous message record (legacy tests / simple JSONL).
		id = "__anon_" + strconv.Itoa(lineNum) + "_" + strconv.Itoa(len(r.order))
	}
	r.upsert(id, rec, lineNum)
}

func (r *Replay) upsert(id string, rec map[string]any, lineNum int) {
	if !r.held[id] {
		r.held[id] = true
		r.order = append(r.order, id)
	}
	r.msgs[id] = rec
	r.lines[id] = lineNum
}

// Rewind drops target and every message after it (or empties the replay if target is absent).
func (r *Replay) Rewind(target string) {
	keep := 0
	for i, id := range r.order {
		if id == target {
			keep = i
			break
		}
	}
	for _, gone := range r.order[keep:] {
		delete(r.held, gone)
		delete(r.msgs, gone)
		delete(r.lines, gone)
	}
	r.order = r.order[:keep]
}

// Remove deletes a single message ID if present.
func (r *Replay) Remove(id string) {
	if !r.held[id] {
		return
	}
	delete(r.held, id)
	delete(r.msgs, id)
	delete(r.lines, id)
	filtered := r.order[:0]
	for _, cur := range r.order {
		if cur != id {
			filtered = append(filtered, cur)
		}
	}
	r.order = filtered
}

// Reorder moves the named held IDs to the end in the given order.
func (r *Replay) Reorder(ids []string) {
	moved := make([]string, 0, len(ids))
	movedSet := make(map[string]bool, len(ids))
	for _, id := range ids {
		if r.held[id] && !movedSet[id] {
			moved = append(moved, id)
			movedSet[id] = true
		}
	}
	if len(moved) == 0 {
		return
	}
	kept := make([]string, 0, len(r.order))
	for _, id := range r.order {
		if !movedSet[id] {
			kept = append(kept, id)
		}
	}
	r.order = append(kept, moved...)
}

// Messages returns the replayed messages in final conversation order.
func (r *Replay) Messages() ([]map[string]any, []int) {
	msgs := make([]map[string]any, 0, len(r.order))
	lines := make([]int, 0, len(r.order))
	for _, id := range r.order {
		if m, ok := r.msgs[id]; ok {
			msgs = append(msgs, m)
			lines = append(lines, r.lines[id])
		}
	}
	return msgs, lines
}

// Order returns the current ordered slice of held message IDs.
func (r *Replay) Order() []string {
	out := make([]string, len(r.order))
	copy(out, r.order)
	return out
}
