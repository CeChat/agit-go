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

// HermesAdapter implements native Hermes discovery (state.db SQLite + JSONL)
// and session parsing matching upstream Rust src/adapter/hermes.rs.
type HermesAdapter struct{}

var _ adapter.Adapter = (*HermesAdapter)(nil)

// NewHermes returns a new Hermes runtime adapter.
func NewHermes() *HermesAdapter { return &HermesAdapter{} }

func (a *HermesAdapter) ID() string        { return "hermes" }
func (a *HermesAdapter) Label() string     { return "Hermes" }
func (a *HermesAdapter) Aliases() []string { return []string{"hermes-agent"} }

func (a *HermesAdapter) Capabilities() adapter.Capability {
	return adapter.Capability{
		CanDiscover: true,
		CanParse:    true,
		CanRender:   true,
		CanLaunch:   true,
		CanSetup:    true,
	}
}

// HermesHome returns $HERMES_HOME if set, otherwise ~/.hermes.
func HermesHome() (string, error) {
	if v := strings.TrimSpace(os.Getenv("HERMES_HOME")); v != "" {
		return v, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("hermes: resolve home: %w", err)
	}
	return filepath.Join(home, ".hermes"), nil
}

func (a *HermesAdapter) SkillDir() (string, error) {
	root, err := HermesHome()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "skills", "agit"), nil
}

func (a *HermesAdapter) StartCommand(_ string) string { return "hermes" }

func (a *HermesAdapter) ResumeCommand(sessionID string, _ string, _ string, prompt string) string {
	if sessionID == "" {
		return ""
	}
	cmd := "hermes --resume " + adapter.ShellQuote(sessionID)
	if prompt != "" {
		cmd += " " + adapter.ShellQuote(prompt)
	}
	return cmd
}

// Discover reads sessions from <HERMES_HOME>/state.db (SQLite, pure Go via
// adapter.QuerySQLiteJSON) and falls back to / merges JSONL files in <HERMES_HOME>/sessions.
func (a *HermesAdapter) Discover() ([]adapter.SessionRef, error) {
	root, err := HermesHome()
	if err != nil {
		return nil, err
	}
	var refs []adapter.SessionRef
	seenIDs := make(map[string]bool)

	// 1. Native SQLite state.db discovery.
	dbPath := filepath.Join(root, "state.db")
	if st, err := os.Stat(dbPath); err == nil && !st.IsDir() {
		if dbRefs, err := a.discoverStateDB(root, dbPath); err == nil {
			for _, r := range dbRefs {
				seenIDs[r.ID] = true
				refs = append(refs, r)
			}
		}
	}

	// 2. JSONL/JSON files under <HERMES_HOME>/sessions.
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
				Runtime:   "hermes",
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

func (a *HermesAdapter) discoverStateDB(root, dbPath string) ([]adapter.SessionRef, error) {
	rows, err := adapter.QuerySQLiteJSON(dbPath,
		"SELECT id, COALESCE(cwd, '') AS cwd, COALESCE(last_activity_at, ended_at, started_at, 0) AS ts, COALESCE(title, '') AS title, COALESCE(source, '') AS source, COALESCE(started_at, 0) AS started_at, COALESCE(parent_session_id, '') AS parent_session_id FROM sessions ORDER BY ts DESC")
	if err != nil {
		return nil, err
	}
	cacheDir := filepath.Join(root, ".aggo-cache")
	refs := make([]adapter.SessionRef, 0, len(rows))
	for _, r := range rows {
		id := strVal(r["id"])
		if id == "" {
			continue
		}
		tsSec := float64Val(r["ts"])
		modTime := time.Now().UTC()
		if tsSec > 0 && tsSec <= 253402300799 {
			modTime = time.Unix(int64(tsSec), int64((tsSec-float64(int64(tsSec)))*1e9)).UTC()
		}

		// Materialize native hermes_session + hermes_message JSONL snapshot in cache.
		msgRows, err := adapter.QuerySQLiteJSON(dbPath,
			"SELECT * FROM messages WHERE session_id = ? ORDER BY id ASC", id)
		if err != nil {
			continue
		}
		var buf bytes.Buffer
		hdrBytes, _ := json.Marshal(map[string]any{
			"type":    "hermes_session",
			"version": 1,
			"data": map[string]any{
				"id":                id,
				"source":            strVal(r["source"]),
				"cwd":               strVal(r["cwd"]),
				"started_at":        r["started_at"],
				"parent_session_id": strVal(r["parent_session_id"]),
				"title":             strVal(r["title"]),
			},
		})
		buf.Write(hdrBytes)
		buf.WriteByte('\n')
		for _, mr := range msgRows {
			lineBytes, _ := json.Marshal(map[string]any{
				"type": "hermes_message",
				"data": mr,
			})
			buf.Write(lineBytes)
			buf.WriteByte('\n')
		}

		cachePath, err := writeCacheFile(cacheDir, sanitizeSessionID(id)+".jsonl", buf.Bytes(), modTime)
		if err != nil {
			continue
		}
		sess, _ := a.Parse(buf.Bytes())
		preview := strVal(r["title"])
		if sess != nil && preview == "" {
			preview = sess.Gist(120)
		}
		refs = append(refs, adapter.SessionRef{
			ID:        id,
			Runtime:   "hermes",
			Path:      cachePath,
			Cwd:       strVal(r["cwd"]),
			Title:     strVal(r["title"]),
			Preview:   truncateRunes(preview, 120),
			UpdatedAt: modTime.Format(time.RFC3339),
			SizeBytes: int64(buf.Len()),
		})
	}
	return refs, nil
}

func (a *HermesAdapter) Locate(sessionID string) (string, error) {
	if strings.TrimSpace(sessionID) == "" {
		return "", errors.New("hermes: empty session ID")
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
	return "", fmt.Errorf("hermes: session %q not found: %w", sessionID, fs.ErrNotExist)
}

func decodeHermesContent(v any) string {
	if s, ok := v.(string); ok {
		if rest, ok := strings.CutPrefix(s, "\x00json:"); ok {
			var parsed any
			if json.Unmarshal([]byte(rest), &parsed) == nil {
				return decodeHermesContent(parsed)
			}
		}
		return s
	}
	if arr, ok := v.([]any); ok {
		var parts []string
		for _, item := range arr {
			if m, ok := item.(map[string]any); ok {
				if t := firstNonEmpty(strVal(m["text"]), strVal(m["content"])); t != "" {
					parts = append(parts, t)
				}
			} else if s, ok := item.(string); ok && s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

func (a *HermesAdapter) Parse(raw []byte) (*adapter.Session, error) {
	sess := &adapter.Session{
		Runtime: "hermes",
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

		switch strVal(rec["type"]) {
		case "hermes_session":
			if data, ok := rec["data"].(map[string]any); ok {
				if id := strVal(data["id"]); id != "" {
					sess.ID = id
				}
				if cwd := strVal(data["cwd"]); cwd != "" {
					sess.Cwd = cwd
				}
				if title := strVal(data["title"]); title != "" {
					sess.Title = title
				}
			}
		case "hermes_message":
			data, ok := rec["data"].(map[string]any)
			if !ok {
				continue
			}
			if sess.ID == "" {
				sess.ID = strVal(data["session_id"])
			}
			ts := strVal(data["timestamp"])
			if ts == "" {
				if sec := float64Val(data["timestamp"]); sec > 0 {
					ts = time.Unix(int64(sec), 0).UTC().Format(time.RFC3339)
				}
			}
			body := decodeHermesContent(data["content"])
			role := strVal(data["role"])
			switch role {
			case "user":
				if strings.TrimSpace(body) != "" {
					sess.Events = append(sess.Events, adapter.Event{
						Kind:      adapter.EventUserPrompt,
						Text:      body,
						Timestamp: ts,
						Line:      linePtr,
					})
				}
			case "assistant":
				if strings.TrimSpace(body) != "" {
					sess.Events = append(sess.Events, adapter.Event{
						Kind:      adapter.EventAssistantReply,
						Text:      body,
						Timestamp: ts,
						Line:      linePtr,
					})
				}
				var calls []any
				switch tc := data["tool_calls"].(type) {
				case []any:
					calls = tc
				case string:
					_ = json.Unmarshal([]byte(strings.TrimPrefix(tc, "\x00json:")), &calls)
				}
				for _, item := range calls {
					c, ok := item.(map[string]any)
					if !ok {
						continue
					}
					name := strVal(c["name"])
					args := c["arguments"]
					if fn, ok := c["function"].(map[string]any); ok {
						name = firstNonEmpty(name, strVal(fn["name"]))
						if args == nil {
							args = fn["arguments"]
						}
					}
					argText := ""
					if s, ok := args.(string); ok {
						argText = s
					} else if args != nil {
						b, _ := json.Marshal(args)
						argText = string(b)
					}
					sess.Events = append(sess.Events, adapter.Event{
						Kind:      adapter.EventToolUse,
						Tool:      firstNonEmpty(name, "tool"),
						Text:      argText,
						Timestamp: ts,
						Line:      linePtr,
					})
				}
			case "tool":
				sess.Events = append(sess.Events, adapter.Event{
					Kind:      adapter.EventToolResult,
					Tool:      firstNonEmpty(strVal(data["tool_name"]), strVal(data["name"]), strVal(data["tool_call_id"])),
					Text:      body,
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

func (a *HermesAdapter) Render(session *adapter.Session) ([]byte, error) {
	if session == nil {
		return nil, errors.New("hermes: nil session")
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
		"type":    "hermes_session",
		"version": 1,
		"data": map[string]any{
			"id":         sessID,
			"cwd":        session.Cwd,
			"title":      session.Title,
			"started_at": time.Now().UTC().Unix(),
		},
	}); err != nil {
		return nil, err
	}
	for i, ev := range session.Events {
		ts := firstNonEmpty(ev.Timestamp, now)
		switch ev.Kind {
		case adapter.EventUserPrompt, adapter.EventUserInterjection:
			if err := writeLine(map[string]any{
				"type": "hermes_message",
				"data": map[string]any{"id": i + 1, "session_id": sessID, "role": "user", "content": ev.Text, "timestamp": ts},
			}); err != nil {
				return nil, err
			}
		case adapter.EventAssistantReply:
			if err := writeLine(map[string]any{
				"type": "hermes_message",
				"data": map[string]any{"id": i + 1, "session_id": sessID, "role": "assistant", "content": ev.Text, "timestamp": ts},
			}); err != nil {
				return nil, err
			}
		case adapter.EventToolUse, adapter.EventFileEdit:
			if err := writeLine(map[string]any{
				"type": "hermes_message",
				"data": map[string]any{
					"id":         i + 1,
					"session_id": sessID,
					"role":       "assistant",
					"content":    "",
					"tool_calls": []map[string]any{{"id": fmt.Sprintf("call_%d", i+1), "name": firstNonEmpty(ev.Tool, "tool"), "arguments": ev.Text}},
					"timestamp":  ts,
				},
			}); err != nil {
				return nil, err
			}
		case adapter.EventToolResult:
			if err := writeLine(map[string]any{
				"type": "hermes_message",
				"data": map[string]any{"id": i + 1, "session_id": sessID, "role": "tool", "tool_name": ev.Tool, "content": ev.Text, "timestamp": ts},
			}); err != nil {
				return nil, err
			}
		case adapter.EventCompactSummary:
			if err := writeLine(map[string]any{"type": "summary", "summary": ev.Text, "timestamp": ts}); err != nil {
				return nil, err
			}
		}
	}
	return buf.Bytes(), nil
}

func (a *HermesAdapter) Install(session *adapter.Session, raw []byte, sourceRuntime string, cwd string) (*adapter.Installed, error) {
	if session == nil && len(raw) == 0 {
		return nil, errors.New("hermes: empty session and raw")
	}
	if session == nil && sourceRuntime != "hermes" {
		parsed, err := a.Parse(raw)
		if err != nil {
			return nil, err
		}
		if len(parsed.Events) == 0 && parsed.ID == "" {
			return nil, errors.New("hermes: unable to parse raw session")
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
	root, err := HermesHome()
	if err != nil {
		return nil, err
	}
	sessDir := filepath.Join(root, "sessions")
	if err := os.MkdirAll(sessDir, 0o700); err != nil {
		return nil, err
	}
	var data []byte
	if sourceRuntime == "hermes" && len(raw) > 0 {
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
		Runtime:   "hermes",
		SessionID: id,
		Path:      outPath,
		Cwd:       targetCwd,
	}, nil
}

func (a *HermesAdapter) RecordClass(record map[string]any) adapter.RecordClass {
	switch strVal(record["type"]) {
	case "status", "metadata", "usage":
		return adapter.RecordMetadata
	case "hermes_session", "hermes_message", "session", "user", "assistant", "tool_use", "tool_result", "summary", "compaction":
		return adapter.RecordContent
	default:
		return adapter.RecordUnknown
	}
}

func applyGenericFallbackRecord(sess *adapter.Session, rec map[string]any, linePtr *int) {
	if sess.ID == "" {
		sess.ID = firstNonEmpty(strVal(rec["sessionId"]), strVal(rec["id"]))
	}
	if sess.Cwd == "" {
		sess.Cwd = strVal(rec["cwd"])
	}
	if sess.Title == "" {
		sess.Title = strVal(rec["title"])
	}
	ts := strVal(rec["timestamp"])
	role := firstNonEmpty(strVal(rec["role"]), strVal(rec["type"]), strVal(rec["kind"]))
	txt := firstNonEmpty(strVal(rec["text"]), strVal(rec["content"]))
	switch role {
	case "user", "user_prompt":
		if strings.TrimSpace(txt) != "" {
			sess.Events = append(sess.Events, adapter.Event{Kind: adapter.EventUserPrompt, Text: txt, Timestamp: ts, Line: linePtr})
		}
	case "assistant", "model", "agent", "assistant_reply":
		if strings.TrimSpace(txt) != "" {
			sess.Events = append(sess.Events, adapter.Event{Kind: adapter.EventAssistantReply, Text: txt, Timestamp: ts, Line: linePtr})
		}
	case "tool_use", "tool_call":
		sess.Events = append(sess.Events, adapter.Event{Kind: adapter.EventToolUse, Tool: strVal(rec["tool"]), Text: txt, Timestamp: ts, Line: linePtr})
	case "tool_result":
		sess.Events = append(sess.Events, adapter.Event{Kind: adapter.EventToolResult, Tool: strVal(rec["tool"]), Text: txt, Timestamp: ts, Line: linePtr})
	case "summary", "compaction", "compact_summary":
		sess.Events = append(sess.Events, adapter.Event{Kind: adapter.EventCompactSummary, Text: firstNonEmpty(strVal(rec["summary"]), txt), Timestamp: ts, Line: linePtr})
	}
}
