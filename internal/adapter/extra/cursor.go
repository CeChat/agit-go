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

const cursorTranscriptsDir = "agent-transcripts"

// CursorAdapter implements native Cursor transcript discovery and parsing
// matching upstream Rust src/adapter/cursor.rs.
type CursorAdapter struct{}

var _ adapter.Adapter = (*CursorAdapter)(nil)

// NewCursor returns a new Cursor runtime adapter.
func NewCursor() *CursorAdapter { return &CursorAdapter{} }

func (a *CursorAdapter) ID() string        { return "cursor" }
func (a *CursorAdapter) Label() string     { return "Cursor" }
func (a *CursorAdapter) Aliases() []string { return nil }

func (a *CursorAdapter) Capabilities() adapter.Capability {
	return adapter.Capability{
		CanDiscover: true,
		CanParse:    true,
		CanRender:   true,
		CanLaunch:   false,
		CanSetup:    true,
	}
}

// CursorProjectsDir returns ~/.cursor/projects.
func CursorProjectsDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("cursor: resolve home: %w", err)
	}
	return filepath.Join(home, ".cursor", "projects"), nil
}

// CursorSlug encodes a working directory into Cursor's project folder name
// (Claude Code's slug with leading '-' stripped).
func CursorSlug(cwd string) string {
	if strings.TrimSpace(cwd) == "" {
		return "default"
	}
	var b strings.Builder
	b.Grow(len(cwd))
	for _, r := range cwd {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	slug := strings.TrimLeft(b.String(), "-")
	if slug == "" {
		return "default"
	}
	return slug
}

func (a *CursorAdapter) SkillDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".cursor", "skills", "agit"), nil
}

func (a *CursorAdapter) StartCommand(_ string) string                                { return "" }
func (a *CursorAdapter) ResumeCommand(_ string, _ string, _ string, _ string) string { return "" }

// Discover walks ~/.cursor/projects/<slug>/agent-transcripts/<uuid>/<uuid>.jsonl
// and ~/.cursor/projects/<slug>/agent-transcripts/<parent>/subagents/<sub>.jsonl.
func (a *CursorAdapter) Discover() ([]adapter.SessionRef, error) {
	projectsRoot, err := CursorProjectsDir()
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(projectsRoot)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}

	var refs []adapter.SessionRef
	for _, proj := range entries {
		if !proj.IsDir() {
			continue
		}
		transcriptsDir := filepath.Join(projectsRoot, proj.Name(), cursorTranscriptsDir)
		sessDirs, err := os.ReadDir(transcriptsDir)
		if err != nil {
			continue
		}
		for _, sd := range sessDirs {
			if !sd.IsDir() {
				continue
			}
			sessID := sd.Name()
			sessDirPath := filepath.Join(transcriptsDir, sessID)

			// Main session: <uuid>/<uuid>.jsonl
			mainFile := filepath.Join(sessDirPath, sessID+".jsonl")
			if ref, ok := a.inspectFile(sessID, mainFile); ok {
				refs = append(refs, ref)
			}

			// Subagents: <parent>/subagents/<sub>.jsonl
			subDir := filepath.Join(sessDirPath, "subagents")
			subEntries, err := os.ReadDir(subDir)
			if err != nil {
				continue
			}
			for _, sub := range subEntries {
				if sub.IsDir() || !strings.HasSuffix(sub.Name(), ".jsonl") {
					continue
				}
				subID := strings.TrimSuffix(sub.Name(), ".jsonl")
				if ref, ok := a.inspectFile(subID, filepath.Join(subDir, sub.Name())); ok {
					refs = append(refs, ref)
				}
			}
		}
	}

	sort.Slice(refs, func(i, j int) bool {
		return refs[i].UpdatedAt > refs[j].UpdatedAt
	})
	return refs, nil
}

func (a *CursorAdapter) inspectFile(fallbackID, path string) (adapter.SessionRef, bool) {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return adapter.SessionRef{}, false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return adapter.SessionRef{}, false
	}
	sess, err := a.ParseAt(path, raw)
	if err != nil {
		return adapter.SessionRef{}, false
	}
	id := firstNonEmpty(sess.ID, fallbackID)
	return adapter.SessionRef{
		ID:        id,
		Runtime:   "cursor",
		Path:      path,
		Cwd:       sess.Cwd,
		Title:     sess.Title,
		Preview:   truncateRunes(sess.Gist(120), 120),
		UpdatedAt: info.ModTime().UTC().Format(time.RFC3339),
		SizeBytes: info.Size(),
	}, true
}

func (a *CursorAdapter) Locate(sessionID string) (string, error) {
	if strings.TrimSpace(sessionID) == "" {
		return "", errors.New("cursor: empty session ID")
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
	return "", fmt.Errorf("cursor: session %q not found: %w", sessionID, fs.ErrNotExist)
}

// ParseAt parses a Cursor transcript while recovering the session ID from path
// when the JSONL records omit sessionId (matching Rust Cursor::parse_at).
func (a *CursorAdapter) ParseAt(path string, raw []byte) (*adapter.Session, error) {
	sess, err := a.Parse(raw)
	if err != nil {
		return nil, err
	}
	if sess.ID == "" && path != "" {
		sess.ID = strings.TrimSuffix(filepath.Base(path), ".jsonl")
	}
	return sess, nil
}

func (a *CursorAdapter) Parse(raw []byte) (*adapter.Session, error) {
	sess := &adapter.Session{
		Runtime: "cursor",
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
		if sess.ID == "" {
			sess.ID = firstNonEmpty(strVal(rec["sessionId"]), strVal(rec["id"]))
		}
		if sess.Cwd == "" {
			sess.Cwd = strVal(rec["cwd"])
		}
		if sess.Title == "" {
			sess.Title = strVal(rec["title"])
		}
		ln := lineNum
		linePtr := &ln

		// Shape 1: {"type": "turn_ended", "status": "..."}
		if strVal(rec["type"]) == "turn_ended" {
			sess.Events = append(sess.Events, adapter.Event{
				Kind:      adapter.EventTurnEnd,
				Timestamp: strVal(rec["timestamp"]),
				Line:      linePtr,
			})
			continue
		}

		// Shape 2: {"role": "user"|"assistant", "message": {"content": [...]}}
		role := firstNonEmpty(strVal(rec["role"]), strVal(rec["type"]))
		if msg, ok := rec["message"].(map[string]any); ok {
			if role == "" {
				role = strVal(msg["role"])
			}
			ts := strVal(rec["timestamp"])
			switch role {
			case "user":
				txt := extractCursorText(msg["content"])
				if ts == "" {
					if tagTS, cleaned := extractCursorTimestampTag(txt); tagTS != "" {
						ts = tagTS
						txt = cleaned
					}
				}
				if strings.TrimSpace(txt) != "" {
					sess.Events = append(sess.Events, adapter.Event{
						Kind:      adapter.EventUserPrompt,
						Text:      txt,
						Timestamp: ts,
						Line:      linePtr,
					})
				}
			case "assistant":
				appendCursorAssistantBlocks(sess, msg["content"], ts, linePtr)
			}
			continue
		}

		// Fallback for flat records.
		ts := strVal(rec["timestamp"])
		txt := firstNonEmpty(strVal(rec["text"]), strVal(rec["content"]))
		switch role {
		case "user", "user_prompt":
			if strings.TrimSpace(txt) != "" {
				sess.Events = append(sess.Events, adapter.Event{Kind: adapter.EventUserPrompt, Text: txt, Timestamp: ts, Line: linePtr})
			}
		case "assistant", "assistant_reply":
			if strings.TrimSpace(txt) != "" {
				sess.Events = append(sess.Events, adapter.Event{Kind: adapter.EventAssistantReply, Text: txt, Timestamp: ts, Line: linePtr})
			}
		case "tool_use", "tool_call":
			sess.Events = append(sess.Events, adapter.Event{Kind: adapter.EventToolUse, Tool: strVal(rec["tool"]), Text: txt, Timestamp: ts, Line: linePtr})
		}
	}
	return sess, sc.Err()
}

func extractCursorText(content any) string {
	switch c := content.(type) {
	case string:
		return c
	case []any:
		var parts []string
		for _, item := range c {
			b, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if strVal(b["type"]) == "text" {
				if t := strVal(b["text"]); t != "" {
					parts = append(parts, t)
				}
			}
		}
		return strings.Join(parts, "\n")
	default:
		return ""
	}
}

func extractCursorTimestampTag(text string) (ts string, cleaned string) {
	start := strings.Index(text, "<timestamp>")
	if start < 0 {
		return "", text
	}
	end := strings.Index(text[start:], "</timestamp>")
	if end < 0 {
		return "", text
	}
	ts = strings.TrimSpace(text[start+len("<timestamp>") : start+end])
	before := strings.TrimSpace(text[:start])
	after := strings.TrimSpace(text[start+end+len("</timestamp>"):])
	switch {
	case before == "":
		cleaned = after
	case after == "":
		cleaned = before
	default:
		cleaned = before + "\n" + after
	}
	return ts, cleaned
}

func appendCursorAssistantBlocks(sess *adapter.Session, content any, ts string, linePtr *int) {
	switch c := content.(type) {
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
			case "tool_use":
				name := firstNonEmpty(strVal(b["name"]), "unknown")
				inputBytes, _ := json.Marshal(b["input"])
				sess.Events = append(sess.Events, adapter.Event{
					Kind:      adapter.EventToolUse,
					Tool:      name,
					Text:      string(inputBytes),
					Timestamp: ts,
					Line:      linePtr,
				})
			}
		}
	}
}

func (a *CursorAdapter) Render(session *adapter.Session) ([]byte, error) {
	if session == nil {
		return nil, errors.New("cursor: nil session")
	}
	sessID := session.ID
	if sessID == "" {
		sessID = uuid.NewString()
	}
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
		"sessionId": sessID,
		"cwd":       session.Cwd,
		"title":     session.Title,
	}); err != nil {
		return nil, err
	}
	for _, ev := range session.Events {
		switch ev.Kind {
		case adapter.EventUserPrompt, adapter.EventUserInterjection:
			body := ev.Text
			if ev.Timestamp != "" {
				body = "<timestamp>" + ev.Timestamp + "</timestamp>\n" + body
			}
			if err := writeLine(map[string]any{
				"role": "user",
				"message": map[string]any{
					"content": []map[string]any{{"type": "text", "text": body}},
				},
			}); err != nil {
				return nil, err
			}
		case adapter.EventAssistantReply:
			if err := writeLine(map[string]any{
				"role": "assistant",
				"message": map[string]any{
					"content": []map[string]any{{"type": "text", "text": ev.Text}},
				},
			}); err != nil {
				return nil, err
			}
		case adapter.EventToolUse, adapter.EventFileEdit:
			var input any = map[string]any{"text": ev.Text}
			var parsed any
			if json.Unmarshal([]byte(ev.Text), &parsed) == nil {
				input = parsed
			}
			if err := writeLine(map[string]any{
				"role": "assistant",
				"message": map[string]any{
					"content": []map[string]any{{"type": "tool_use", "name": firstNonEmpty(ev.Tool, "tool"), "input": input}},
				},
			}); err != nil {
				return nil, err
			}
		case adapter.EventTurnEnd:
			if err := writeLine(map[string]any{"type": "turn_ended", "status": "completed"}); err != nil {
				return nil, err
			}
		}
	}
	return buf.Bytes(), nil
}

func (a *CursorAdapter) Install(session *adapter.Session, raw []byte, sourceRuntime string, cwd string) (*adapter.Installed, error) {
	if session == nil && len(raw) == 0 {
		return nil, errors.New("cursor: empty session and raw")
	}
	if session == nil && sourceRuntime != "cursor" {
		parsed, err := a.Parse(raw)
		if err != nil {
			return nil, err
		}
		if len(parsed.Events) == 0 && parsed.ID == "" {
			return nil, errors.New("cursor: unable to parse raw session")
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
	projectsRoot, err := CursorProjectsDir()
	if err != nil {
		return nil, err
	}
	sessDir := filepath.Join(projectsRoot, CursorSlug(targetCwd), cursorTranscriptsDir, id)
	if err := os.MkdirAll(sessDir, 0o700); err != nil {
		return nil, err
	}
	var data []byte
	if sourceRuntime == "cursor" && len(raw) > 0 {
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
		Runtime:   "cursor",
		SessionID: id,
		Path:      outPath,
		Cwd:       targetCwd,
	}, nil
}

func (a *CursorAdapter) RecordClass(record map[string]any) adapter.RecordClass {
	if record == nil {
		return adapter.RecordUnknown
	}
	switch strVal(record["type"]) {
	case "status", "metadata", "usage":
		return adapter.RecordMetadata
	case "session", "turn_ended", "user", "assistant", "tool_use":
		return adapter.RecordContent
	}
	switch strVal(record["role"]) {
	case "user", "assistant":
		return adapter.RecordContent
	}
	return adapter.RecordUnknown
}
