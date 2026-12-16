package extra

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/CeChat/agit-go/internal/adapter"
	"github.com/google/uuid"
)

// OpenClawAdapter implements native OpenClaw discovery ($OPENCLAW_STATE_DIR +
// agents/*/agent/openclaw-agent.sqlite + sessions JSONL) matching upstream Rust
// src/adapter/openclaw.rs.
type OpenClawAdapter struct{}

var _ adapter.Adapter = (*OpenClawAdapter)(nil)

// NewOpenClaw returns a new OpenClaw runtime adapter.
func NewOpenClaw() *OpenClawAdapter { return &OpenClawAdapter{} }

func (a *OpenClawAdapter) ID() string        { return "openclaw" }
func (a *OpenClawAdapter) Label() string     { return "OpenClaw" }
func (a *OpenClawAdapter) Aliases() []string { return nil }

func (a *OpenClawAdapter) Capabilities() adapter.Capability {
	return adapter.Capability{
		CanDiscover: true,
		CanParse:    true,
		CanRender:   true,
		CanLaunch:   true,
		CanSetup:    true,
	}
}

// OpenClawStateDir resolves $OPENCLAW_STATE_DIR, then $OPENCLAW_HOME, otherwise ~/.openclaw.
func OpenClawStateDir() (string, error) {
	for _, env := range []string{"OPENCLAW_STATE_DIR", "OPENCLAW_HOME"} {
		if v := strings.TrimSpace(os.Getenv(env)); v != "" {
			return v, nil
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("openclaw: resolve home: %w", err)
	}
	return filepath.Join(home, ".openclaw"), nil
}

func (a *OpenClawAdapter) SkillDir() (string, error) {
	root, err := OpenClawStateDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "skills", "agit"), nil
}

func (a *OpenClawAdapter) StartCommand(_ string) string { return "openclaw" }

func (a *OpenClawAdapter) ResumeCommand(sessionID string, _ string, _ string, prompt string) string {
	if sessionID == "" {
		return ""
	}
	cmd := "openclaw --session " + adapter.ShellQuote(sessionID)
	if prompt != "" {
		cmd += " " + adapter.ShellQuote(prompt)
	}
	return cmd
}

// Discover scans <stateDir>/agents/*/agent/openclaw-agent.sqlite (pure-Go
// SQLite reader via adapter.QuerySQLiteJSON) and <stateDir>/sessions/*.jsonl.
func (a *OpenClawAdapter) Discover() ([]adapter.SessionRef, error) {
	root, err := OpenClawStateDir()
	if err != nil {
		return nil, err
	}
	var refs []adapter.SessionRef
	seenIDs := make(map[string]bool)

	// 1. Native SQLite discovery: <stateDir>/agents/<agent>/agent/openclaw-agent.sqlite
	agentsDir := filepath.Join(root, "agents")
	if entries, err := os.ReadDir(agentsDir); err == nil {
		var dbPaths []string
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			dbPath := filepath.Join(agentsDir, e.Name(), "agent", "openclaw-agent.sqlite")
			if st, err := os.Stat(dbPath); err == nil && !st.IsDir() {
				dbPaths = append(dbPaths, dbPath)
			}
		}
		sort.Strings(dbPaths)
		for _, dbPath := range dbPaths {
			dbRefs, err := a.discoverSQLite(root, dbPath)
			if err != nil {
				continue
			}
			for _, r := range dbRefs {
				if !seenIDs[r.ID] {
					seenIDs[r.ID] = true
					refs = append(refs, r)
				}
			}
		}
	}

	// 2. Fallback JSONL/JSON files under <stateDir>/sessions.
	sessDir := filepath.Join(root, "sessions")
	if _, err := os.Stat(sessDir); err == nil {
		_ = filepath.WalkDir(sessDir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			if !strings.HasSuffix(d.Name(), ".jsonl") && !strings.HasSuffix(d.Name(), ".json") {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return nil
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				return nil
			}
			sess, err := a.Parse(raw)
			if err != nil {
				return nil
			}
			id := firstNonEmpty(sess.ID, strings.TrimSuffix(strings.TrimSuffix(d.Name(), ".jsonl"), ".json"))
			if seenIDs[id] {
				return nil
			}
			seenIDs[id] = true
			refs = append(refs, adapter.SessionRef{
				ID:        id,
				Runtime:   "openclaw",
				Path:      path,
				Cwd:       sess.Cwd,
				Title:     sess.Title,
				Preview:   truncateRunes(sess.Gist(120), 120),
				UpdatedAt: info.ModTime().UTC().Format(time.RFC3339),
				SizeBytes: info.Size(),
			})
			return nil
		})
	}

	sort.Slice(refs, func(i, j int) bool {
		return refs[i].UpdatedAt > refs[j].UpdatedAt
	})
	return refs, nil
}

func (a *OpenClawAdapter) discoverSQLite(root, dbPath string) ([]adapter.SessionRef, error) {
	rows, err := adapter.QuerySQLiteJSON(dbPath, `
SELECT w.session_id,
       COALESCE(w.transcript_updated_at, w.updated_at, 0) AS updated_ms,
       COALESCE(json_extract(e.event_json, '$.cwd'), '') AS cwd,
       COALESCE(w.display_name, '') AS display_name
FROM session_windows w
JOIN transcript_events e
  ON e.session_id = w.session_id
 AND e.seq = (SELECT MIN(first.seq) FROM transcript_events first WHERE first.session_id = w.session_id)
ORDER BY updated_ms DESC`)
	if err != nil {
		return nil, err
	}
	cacheDir := filepath.Join(root, ".aggo-cache")
	refs := make([]adapter.SessionRef, 0, len(rows))
	for _, r := range rows {
		id := strVal(r["session_id"])
		if id == "" {
			continue
		}
		evRows, err := adapter.QuerySQLiteJSON(dbPath,
			"SELECT event_json FROM transcript_events WHERE session_id = ? ORDER BY seq ASC", id)
		if err != nil || len(evRows) == 0 {
			continue
		}
		var buf bytes.Buffer
		for _, er := range evRows {
			line := strings.TrimSpace(strVal(er["event_json"]))
			if line == "" {
				continue
			}
			buf.WriteString(line)
			buf.WriteByte('\n')
		}
		if buf.Len() == 0 {
			continue
		}
		updatedMs := int64Val(r["updated_ms"])
		modTime := time.Now().UTC()
		if updatedMs > 0 {
			modTime = time.UnixMilli(updatedMs).UTC()
		}
		cachePath, err := writeCacheFile(cacheDir, sanitizeSessionID(id)+".jsonl", buf.Bytes(), modTime)
		if err != nil {
			continue
		}
		sess, _ := a.Parse(buf.Bytes())
		preview := strVal(r["display_name"])
		if preview == "" && sess != nil {
			preview = sess.Gist(120)
		}
		refs = append(refs, adapter.SessionRef{
			ID:        id,
			Runtime:   "openclaw",
			Path:      cachePath,
			Cwd:       strVal(r["cwd"]),
			Title:     strVal(r["display_name"]),
			Preview:   truncateRunes(preview, 120),
			UpdatedAt: modTime.Format(time.RFC3339),
			SizeBytes: int64(buf.Len()),
		})
	}
	return refs, nil
}

func (a *OpenClawAdapter) Locate(sessionID string) (string, error) {
	if strings.TrimSpace(sessionID) == "" {
		return "", errors.New("openclaw: empty session ID")
	}
	refs, err := a.Discover()
	if err != nil {
		return "", err
	}
	for _, r := range refs {
		if r.ID == sessionID {
			return r.Path, nil
		}
	}
	return "", fmt.Errorf("openclaw: session %q not found: %w", sessionID, fs.ErrNotExist)
}

func (a *OpenClawAdapter) Parse(raw []byte) (*adapter.Session, error) {
	sess := &adapter.Session{
		Runtime: "openclaw",
		Events:  []adapter.Event{},
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return sess, nil
	}

	sc := bufio.NewScanner(bytes.NewReader(raw))
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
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
		ln := lineNum
		linePtr := &ln
		ts := strVal(rec["timestamp"])

		switch strVal(rec["type"]) {
		case "session":
			if id := strVal(rec["id"]); id != "" {
				sess.ID = id
			}
			if cwd := strVal(rec["cwd"]); cwd != "" {
				sess.Cwd = cwd
			}
			if title := strVal(rec["title"]); title != "" {
				sess.Title = title
			}
		case "session_info":
			if t := firstNonEmpty(strVal(rec["name"]), strVal(rec["title"])); t != "" {
				sess.Title = t
			}
		case "compaction":
			if s := firstNonEmpty(strVal(rec["summary"]), strVal(rec["text"])); s != "" {
				sess.Events = append(sess.Events, adapter.Event{
					Kind:      adapter.EventCompactSummary,
					Text:      s,
					Timestamp: ts,
					Line:      linePtr,
				})
			}
		case "message":
			msg, ok := rec["message"].(map[string]any)
			if !ok {
				continue
			}
			role := strVal(msg["role"])
			switch role {
			case "user":
				if txt := extractCursorText(msg["content"]); strings.TrimSpace(txt) != "" {
					sess.Events = append(sess.Events, adapter.Event{
						Kind:      adapter.EventUserPrompt,
						Text:      txt,
						Timestamp: ts,
						Line:      linePtr,
					})
				}
			case "assistant":
				if m := strVal(msg["model"]); m != "" {
					sess.Model = m
				}
				switch c := msg["content"].(type) {
				case string:
					if strings.TrimSpace(c) != "" {
						sess.Events = append(sess.Events, adapter.Event{Kind: adapter.EventAssistantReply, Text: c, Timestamp: ts, Line: linePtr})
					}
				case []any:
					for _, item := range c {
						b, ok := item.(map[string]any)
						if !ok {
							continue
						}
						switch strVal(b["type"]) {
						case "text":
							if t := strVal(b["text"]); strings.TrimSpace(t) != "" {
								sess.Events = append(sess.Events, adapter.Event{Kind: adapter.EventAssistantReply, Text: t, Timestamp: ts, Line: linePtr})
							}
						case "toolCall", "tool_use":
							name := firstNonEmpty(strVal(b["name"]), "tool")
							argVal := b["arguments"]
							if argVal == nil {
								argVal = b["input"]
							}
							argBytes, _ := json.Marshal(argVal)
							sess.Events = append(sess.Events, adapter.Event{Kind: adapter.EventToolUse, Tool: name, Text: string(argBytes), Timestamp: ts, Line: linePtr})
						}
					}
				}
			case "toolResult", "tool":
				sess.Events = append(sess.Events, adapter.Event{
					Kind:      adapter.EventToolResult,
					Tool:      firstNonEmpty(strVal(msg["toolName"]), strVal(msg["toolCallId"])),
					Text:      extractCursorText(msg["content"]),
					Timestamp: ts,
					Line:      linePtr,
				})
			}
		default:
			applyGenericFallbackRecord(sess, rec, linePtr)
		}
	}
	return sess, sc.Err()
}

func (a *OpenClawAdapter) Render(session *adapter.Session) ([]byte, error) {
	if session == nil {
		return nil, errors.New("openclaw: nil session")
	}
	sessID := session.ID
	if sessID == "" {
		sessID = uuid.NewString()
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	var buf bytes.Buffer
	writeLine := func(v any) error {
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		buf.Write(b)
		buf.WriteByte('\n')
		return nil
	}
	if err := writeLine(map[string]any{
		"type":      "session",
		"version":   3,
		"id":        sessID,
		"cwd":       session.Cwd,
		"title":     session.Title,
		"timestamp": now,
	}); err != nil {
		return nil, err
	}
	for i, ev := range session.Events {
		ts := firstNonEmpty(ev.Timestamp, now)
		switch ev.Kind {
		case adapter.EventUserPrompt, adapter.EventUserInterjection:
			if err := writeLine(map[string]any{
				"type":      "message",
				"id":        fmt.Sprintf("m%d", i+1),
				"timestamp": ts,
				"message":   map[string]any{"role": "user", "content": []map[string]any{{"type": "text", "text": ev.Text}}},
			}); err != nil {
				return nil, err
			}
		case adapter.EventAssistantReply:
			if err := writeLine(map[string]any{
				"type":      "message",
				"id":        fmt.Sprintf("m%d", i+1),
				"timestamp": ts,
				"message":   map[string]any{"role": "assistant", "content": []map[string]any{{"type": "text", "text": ev.Text}}},
			}); err != nil {
				return nil, err
			}
		case adapter.EventToolUse, adapter.EventFileEdit:
			if err := writeLine(map[string]any{
				"type":      "message",
				"id":        fmt.Sprintf("m%d", i+1),
				"timestamp": ts,
				"message": map[string]any{
					"role":    "assistant",
					"content": []map[string]any{{"type": "toolCall", "id": fmt.Sprintf("call_%d", i+1), "name": firstNonEmpty(ev.Tool, "tool"), "arguments": ev.Text}},
				},
			}); err != nil {
				return nil, err
			}
		case adapter.EventToolResult:
			if err := writeLine(map[string]any{
				"type":      "message",
				"id":        fmt.Sprintf("m%d", i+1),
				"timestamp": ts,
				"message":   map[string]any{"role": "toolResult", "toolName": ev.Tool, "content": []map[string]any{{"type": "text", "text": ev.Text}}},
			}); err != nil {
				return nil, err
			}
		case adapter.EventCompactSummary:
			if err := writeLine(map[string]any{"type": "compaction", "summary": ev.Text, "timestamp": ts}); err != nil {
				return nil, err
			}
		}
	}
	return buf.Bytes(), nil
}

func (a *OpenClawAdapter) Install(session *adapter.Session, raw []byte, sourceRuntime string, cwd string) (*adapter.Installed, error) {
	if session == nil && len(raw) == 0 {
		return nil, errors.New("openclaw: empty session and raw")
	}
	if session == nil && sourceRuntime != "openclaw" {
		parsed, err := a.Parse(raw)
		if err != nil {
			return nil, err
		}
		if len(parsed.Events) == 0 && parsed.ID == "" {
			return nil, errors.New("openclaw: unable to parse raw session")
		}
		session = parsed
	}
	targetCwd := cwd
	var id string
	if session != nil {
		id = session.ID
		if targetCwd == "" {
			targetCwd = session.Cwd
		}
	}
	id = sanitizeSessionID(id)
	if id == "" {
		id = uuid.NewString()
	}
	root, err := OpenClawStateDir()
	if err != nil {
		return nil, err
	}
	sessDir := filepath.Join(root, "sessions")
	if err := os.MkdirAll(sessDir, 0o700); err != nil {
		return nil, err
	}
	var data []byte
	if sourceRuntime == "openclaw" && len(raw) > 0 {
		data = raw
	} else {
		cloned := *session
		cloned.ID = id
		if cloned.Cwd == "" {
			cloned.Cwd = targetCwd
		}
		data, err = a.Render(&cloned)
		if err != nil {
			return nil, err
		}
	}
	outPath := filepath.Join(sessDir, id+".jsonl")
	if err := os.WriteFile(outPath, data, 0o600); err != nil {
		return nil, err
	}
	return &adapter.Installed{
		Runtime:   "openclaw",
		SessionID: id,
		Path:      outPath,
		Cwd:       targetCwd,
	}, nil
}

func (a *OpenClawAdapter) RecordClass(record map[string]any) adapter.RecordClass {
	switch strVal(record["type"]) {
	case "status", "metadata", "usage", "session_info":
		return adapter.RecordMetadata
	case "session", "message", "compaction", "user", "assistant", "tool_use", "tool_result", "summary":
		return adapter.RecordContent
	default:
		return adapter.RecordUnknown
	}
}
