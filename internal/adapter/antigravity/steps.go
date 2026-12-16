package antigravity

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/CeChat/agit-go/internal/adapter"
	"github.com/google/uuid"
)

// ErrAmbiguousRoot is returned when both Antigravity IDE and Antigravity 2.0
// roots hold a transcript for the same canonical conversation UUID.
var ErrAmbiguousRoot = errors.New("antigravity-ide: ambiguous session present in both antigravity-ide and antigravity roots")

// CanonicalID reports whether id is a canonical lowercase UUID string.
func CanonicalID(id string) bool {
	parsed, err := uuid.Parse(id)
	return err == nil && parsed.String() == id
}

// TranscriptPathIn returns <root>/brain/<id>/.system_generated/logs/transcript.jsonl
// when id is a canonical UUID.
func TranscriptPathIn(root, id string) (string, bool) {
	if !CanonicalID(id) {
		return "", false
	}
	return filepath.Join(root, "brain", id, ".system_generated", "logs", "transcript.jsonl"), true
}

// CheckedFileIn verifies path is a regular file whose canonicalized path stays
// strictly under canonicalized root (preventing symlink escapes).
func CheckedFileIn(root, path string) bool {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return false
	}
	canonRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return false
	}
	canonPath, err := filepath.EvalSymlinks(path)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(canonRoot, canonPath)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return true
}

// IsNativeStep reports whether rec is an Antigravity step-based JSONL record.
func IsNativeStep(rec map[string]any) bool {
	if rec == nil {
		return false
	}
	if _, ok := rec["step_index"].(float64); !ok {
		return false
	}
	if _, ok := rec["source"].(string); !ok {
		return false
	}
	if _, ok := rec["type"].(string); !ok {
		return false
	}
	if _, ok := rec["status"].(string); !ok {
		return false
	}
	return true
}

// ExtractUserRequest extracts the body inside <USER_REQUEST>\n...\n</USER_REQUEST>.
func ExtractUserRequest(content string) (string, bool) {
	rest, ok := strings.CutPrefix(content, "<USER_REQUEST>\n")
	if !ok {
		return "", false
	}
	body, _, ok := strings.Cut(rest, "\n</USER_REQUEST>")
	if !ok {
		return "", false
	}
	return body, true
}

// ParseSteps parses native Antigravity step-based JSONL bytes into a Session IR.
// Returns (session, true, nil) if the input contains native step records, or
// (nil, false, nil) if the input is not in step-based format.
func ParseSteps(runtimeID string, raw []byte) (*adapter.Session, bool, error) {
	sc := bufio.NewScanner(bytes.NewReader(raw))
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)

	var (
		records       []map[string]any
		lineNums      []int
		sawNativeStep bool
	)
	lineNum := 0
	for sc.Scan() {
		lineNum++
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var rec map[string]any
		if json.Unmarshal([]byte(line), &rec) != nil {
			continue
		}
		if IsNativeStep(rec) {
			sawNativeStep = true
		}
		records = append(records, rec)
		lineNums = append(lineNums, lineNum)
	}
	if err := sc.Err(); err != nil {
		return nil, false, err
	}
	if !sawNativeStep {
		return nil, false, nil
	}

	sess := &adapter.Session{
		Runtime: runtimeID,
		Events:  []adapter.Event{},
	}
	awaitingReply := false

	for i, step := range records {
		ln := lineNums[i]
		linePtr := &ln
		if !IsNativeStep(step) {
			if sess.ID == "" {
				sess.ID = firstNonEmpty(strVal(step["sessionId"]), strVal(step["conversation_id"]), strVal(step["id"]))
			}
			if sess.Cwd == "" {
				sess.Cwd = strVal(step["cwd"])
			}
			if sess.Title == "" {
				sess.Title = strVal(step["title"])
			}
			continue
		}
		if strVal(step["status"]) != "DONE" {
			continue
		}
		ts := firstNonEmpty(strVal(step["created_at"]), strVal(step["timestamp"]))
		source := strVal(step["source"])
		typ := strVal(step["type"])
		content := strVal(step["content"])

		switch {
		case source == "USER_EXPLICIT" && typ == "USER_INPUT":
			req, ok := ExtractUserRequest(content)
			if !ok {
				continue
			}
			kind := adapter.EventUserPrompt
			if awaitingReply {
				kind = adapter.EventUserInterjection
			}
			awaitingReply = true
			sess.Events = append(sess.Events, adapter.Event{
				Kind:      kind,
				Text:      req,
				Timestamp: ts,
				Line:      linePtr,
			})

		case source == "MODEL" && typ == "PLANNER_RESPONSE":
			if content != "" {
				sess.Events = append(sess.Events, adapter.Event{
					Kind:      adapter.EventAssistantReply,
					Text:      content,
					Timestamp: ts,
					Line:      linePtr,
				})
			}
			calls, _ := step["tool_calls"].([]any)
			if len(calls) > 0 {
				for _, item := range calls {
					c, ok := item.(map[string]any)
					if !ok {
						continue
					}
					name := strVal(c["name"])
					if name == "" {
						continue
					}
					argsBytes, _ := json.Marshal(c["args"])
					sess.Events = append(sess.Events, adapter.Event{
						Kind:      adapter.EventToolUse,
						Tool:      name,
						Text:      string(argsBytes),
						Timestamp: ts,
						Line:      linePtr,
					})
				}
			} else if content != "" {
				awaitingReply = false
				sess.Events = append(sess.Events, adapter.Event{
					Kind:      adapter.EventTurnEnd,
					Timestamp: ts,
					Line:      linePtr,
				})
			}

		case source == "MODEL" && typ == "GENERIC":
			if content != "" {
				sess.Events = append(sess.Events, adapter.Event{
					Kind:      adapter.EventToolResult,
					Text:      content,
					Timestamp: ts,
					Line:      linePtr,
				})
			}
		}
	}
	return sess, true, nil
}

// IDERoots returns the dual non-CLI Antigravity roots:
// ~/.gemini/antigravity-ide and ~/.gemini/antigravity.
func IDERoots() ([]string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	return []string{
		filepath.Join(home, ".gemini", "antigravity-ide"),
		filepath.Join(home, ".gemini", "antigravity"),
	}, nil
}

// CLIRoot returns ~/.gemini/antigravity-cli.
func CLIRoot() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".gemini", "antigravity-cli"), nil
}

// discoverBrainRoot discovers native Antigravity sessions under <root> using
// conversation_summaries.db (filtering out child subagent rows) and optionally
// scanning unindexed <root>/brain/<uuid>/.system_generated/logs/transcript.jsonl.
func discoverBrainRoot(root, runtimeID string, includeUnindexed bool) []adapter.SessionRef {
	if st, err := os.Stat(root); err != nil || !st.IsDir() {
		return nil
	}
	var refs []adapter.SessionRef
	seen := make(map[string]bool)

	dbPath := filepath.Join(root, "conversation_summaries.db")
	if CheckedFileIn(root, dbPath) {
		if childRows, err := adapter.QuerySQLiteJSON(dbPath,
			"SELECT conversation_id FROM conversation_summaries WHERE parent_conversation_id != ''"); err == nil {
			for _, r := range childRows {
				if cid := strVal(r["conversation_id"]); cid != "" {
					seen[cid] = true
				}
			}
		}
		if rows, err := adapter.QuerySQLiteJSON(dbPath,
			"SELECT conversation_id, COALESCE(workspace_uris, '') AS workspace_uris, COALESCE(title, '') AS title FROM conversation_summaries WHERE COALESCE(parent_conversation_id, '') = '' ORDER BY last_modified_time DESC"); err == nil {
			for _, r := range rows {
				id := strVal(r["conversation_id"])
				if id == "" || seen[id] {
					continue
				}
				seen[id] = true
				tpath, ok := TranscriptPathIn(root, id)
				if !ok || !CheckedFileIn(root, tpath) {
					continue
				}
				info, err := os.Stat(tpath)
				if err != nil {
					continue
				}
				refs = append(refs, adapter.SessionRef{
					ID:        id,
					Runtime:   runtimeID,
					Path:      tpath,
					Cwd:       singleWorkspaceFromURIs(strVal(r["workspace_uris"])),
					Title:     truncateRunes(strVal(r["title"]), 200),
					Preview:   firstUserGist(tpath),
					UpdatedAt: info.ModTime().UTC().Format(time.RFC3339),
					SizeBytes: info.Size(),
				})
			}
		}
	}

	if includeUnindexed {
		brainDir := filepath.Join(root, "brain")
		entries, err := os.ReadDir(brainDir)
		if err == nil {
			for _, e := range entries {
				if !e.IsDir() {
					continue
				}
				id := e.Name()
				if seen[id] || !CanonicalID(id) {
					continue
				}
				tpath, ok := TranscriptPathIn(root, id)
				if !ok || !CheckedFileIn(root, tpath) {
					continue
				}
				info, err := os.Stat(tpath)
				if err != nil {
					continue
				}
				gist := firstUserGist(tpath)
				if gist == "" {
					continue
				}
				seen[id] = true
				refs = append(refs, adapter.SessionRef{
					ID:        id,
					Runtime:   runtimeID,
					Path:      tpath,
					Preview:   gist,
					UpdatedAt: info.ModTime().UTC().Format(time.RFC3339),
					SizeBytes: info.Size(),
				})
			}
		}
	}

	return refs
}

func singleWorkspaceFromURIs(raw string) string {
	var uris []string
	if json.Unmarshal([]byte(raw), &uris) != nil || len(uris) != 1 {
		return ""
	}
	u, err := url.Parse(uris[0])
	if err != nil || u.Scheme != "file" {
		return ""
	}
	return u.Path
}

func firstUserGist(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	buf := make([]byte, 64*1024)
	n, _ := f.Read(buf)
	if n == 0 {
		return ""
	}
	for _, line := range strings.Split(string(buf[:n]), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var step map[string]any
		if json.Unmarshal([]byte(line), &step) != nil || !IsNativeStep(step) {
			continue
		}
		if strVal(step["source"]) == "USER_EXPLICIT" && strVal(step["type"]) == "USER_INPUT" {
			if req, ok := ExtractUserRequest(strVal(step["content"])); ok && strings.TrimSpace(req) != "" {
				return truncateRunes(req, 120)
			}
		}
	}
	return ""
}

// locateIDEBrainFailClosed resolves a canonical UUID across both Antigravity IDE
// and Antigravity 2.0 roots, returning ErrAmbiguousRoot if present in both.
func locateIDEBrainFailClosed(sessionID string) (string, error) {
	if !CanonicalID(sessionID) {
		return "", nil
	}
	roots, err := IDERoots()
	if err != nil {
		return "", err
	}
	var matched string
	for _, root := range roots {
		tpath, ok := TranscriptPathIn(root, sessionID)
		if !ok || !CheckedFileIn(root, tpath) {
			continue
		}
		if matched != "" {
			return "", fmt.Errorf("%w: %s", ErrAmbiguousRoot, sessionID)
		}
		matched = tpath
	}
	return matched, nil
}
