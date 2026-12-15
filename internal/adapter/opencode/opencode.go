// Package opencode implements the runtime adapter for OpenCode.
package opencode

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
	"unicode/utf8"

	"github.com/CeChat/agit-go/internal/adapter"
	"github.com/google/uuid"
)

const (
	RuntimeID    = "opencode"
	RuntimeLabel = "OpenCode"
)

// Adapter implements adapter.Adapter for OpenCode.
type Adapter struct{}

var _ adapter.Adapter = (*Adapter)(nil)

// New returns a new OpenCode adapter.
func New() *Adapter { return &Adapter{} }

// Registration returns the RuntimeRegistration for OpenCode.
func Registration() adapter.RuntimeRegistration {
	return adapter.RuntimeRegistration{
		ID:      RuntimeID,
		Label:   RuntimeLabel,
		Aliases: nil,
		Create:  func() adapter.Adapter { return New() },
	}
}

func (a *Adapter) ID() string        { return RuntimeID }
func (a *Adapter) Label() string     { return RuntimeLabel }
func (a *Adapter) Aliases() []string { return nil }

func (a *Adapter) Capabilities() adapter.Capability {
	return adapter.Capability{
		CanDiscover: true,
		CanParse:    true,
		CanRender:   true,
		CanLaunch:   true,
		CanSetup:    true,
	}
}

// DataDir returns $XDG_DATA_HOME/opencode or ~/.local/share/opencode.
func DataDir() (string, error) {
	if xdg := strings.TrimSpace(os.Getenv("XDG_DATA_HOME")); xdg != "" {
		return filepath.Join(xdg, "opencode"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("opencode: resolve home: %w", err)
	}
	return filepath.Join(home, ".local", "share", "opencode"), nil
}

// ConfigDir returns $XDG_CONFIG_HOME/opencode or ~/.config/opencode.
func ConfigDir() (string, error) {
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		return filepath.Join(xdg, "opencode"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("opencode: resolve home: %w", err)
	}
	return filepath.Join(home, ".config", "opencode"), nil
}

func (a *Adapter) SkillDir() (string, error) {
	dir, err := ConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "skills", "agit"), nil
}

func (a *Adapter) StartCommand(_ string) string {
	return "opencode"
}

func (a *Adapter) ResumeCommand(sessionID string, _ string, _ string, prompt string) string {
	if sessionID == "" {
		return ""
	}
	cmd := "opencode -s " + adapter.ShellQuote(sessionID)
	if prompt != "" {
		cmd += " " + adapter.ShellQuote(prompt)
	}
	return cmd
}

func (a *Adapter) Discover() ([]adapter.SessionRef, error) {
	dataDir, err := DataDir()
	if err != nil {
		return nil, err
	}
	roots := []string{
		filepath.Join(dataDir, "storage", "session"),
		filepath.Join(dataDir, "sessions"),
	}
	var refs []adapter.SessionRef
	seen := make(map[string]struct{})

	for _, root := range roots {
		if _, err := os.Stat(root); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			if !strings.HasSuffix(d.Name(), ".json") && !strings.HasSuffix(d.Name(), ".jsonl") {
				return nil
			}
			abs, err := filepath.Abs(path)
			if err != nil {
				abs = path
			}
			if _, ok := seen[abs]; ok {
				return nil
			}
			if ref, ok := inspectFile(abs); ok {
				seen[abs] = struct{}{}
				refs = append(refs, ref)
			}
			return nil
		})
	}
	if dbRefs, err := discoverSQLite(dataDir); err == nil && len(dbRefs) > 0 {
		refs = mergeSessionRefs(refs, dbRefs)
	} else {
		sort.Slice(refs, func(i, j int) bool {
			return refs[i].UpdatedAt > refs[j].UpdatedAt
		})
	}
	return refs, nil
}

func (a *Adapter) Locate(sessionID string) (string, error) {
	if strings.TrimSpace(sessionID) == "" {
		return "", errors.New("opencode: empty session ID")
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
	return "", fmt.Errorf("opencode: session %q not found: %w", sessionID, fs.ErrNotExist)
}

func inspectFile(path string) (adapter.SessionRef, bool) {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return adapter.SessionRef{}, false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return adapter.SessionRef{}, false
	}
	a := New()
	sess, err := a.Parse(raw)
	if err != nil {
		return adapter.SessionRef{}, false
	}
	id := sess.ID
	if id == "" {
		base := filepath.Base(path)
		id = strings.TrimSuffix(strings.TrimSuffix(base, ".jsonl"), ".json")
	}
	return adapter.SessionRef{
		ID:        id,
		Runtime:   RuntimeID,
		Path:      path,
		Cwd:       sess.Cwd,
		Title:     sess.Title,
		Preview:   truncateRunes(sess.Gist(120), 120),
		UpdatedAt: info.ModTime().UTC().Format(time.RFC3339),
		SizeBytes: info.Size(),
	}, true
}

func (a *Adapter) Parse(raw []byte) (*adapter.Session, error) {
	sess := &adapter.Session{
		Runtime: RuntimeID,
		Events:  []adapter.Event{},
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return sess, nil
	}

	// Single JSON object format (e.g. OpenCode exported or storage session JSON).
	// Strip any leading CLI banner such as "Exporting session: <id>\n" before '{'.
	candidate := trimmed
	if len(candidate) > 0 && candidate[0] != '{' {
		if stripped := stripJSONPrefix(candidate, '{'); len(stripped) > 0 && stripped[0] == '{' {
			candidate = stripped
		}
	}
	var obj map[string]any
	if err := json.Unmarshal(candidate, &obj); err == nil && obj != nil {
		metaObj := obj
		if infoObj, ok := obj["info"].(map[string]any); ok && infoObj != nil {
			metaObj = infoObj
		}
		if id := firstNonEmpty(strVal(metaObj["id"]), strVal(metaObj["sessionID"]), strVal(obj["id"]), strVal(obj["sessionID"])); id != "" {
			sess.ID = id
		}
		if cwd := firstNonEmpty(strVal(metaObj["directory"]), strVal(metaObj["cwd"]), strVal(obj["directory"]), strVal(obj["cwd"])); cwd != "" {
			sess.Cwd = cwd
		}
		if title := firstNonEmpty(strVal(metaObj["title"]), strVal(obj["title"])); title != "" {
			sess.Title = title
		}
		if msgs, ok := obj["messages"].([]any); ok {
			for i, item := range msgs {
				m, ok := item.(map[string]any)
				if !ok {
					continue
				}
				ln := i + 1
				sess.Events = append(sess.Events, parseMessageObj(m, &ln)...)
			}
			return sess, nil
		}
		// If it's a single-line JSONL record, fall through to JSONL parsing.
	}

	// JSONL format.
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
		switch strVal(rec["type"]) {
		case "session":
			if id := firstNonEmpty(strVal(rec["id"]), strVal(rec["sessionID"])); id != "" {
				sess.ID = id
			}
			if cwd := firstNonEmpty(strVal(rec["directory"]), strVal(rec["cwd"])); cwd != "" {
				sess.Cwd = cwd
			}
			if title := strVal(rec["title"]); title != "" {
				sess.Title = title
			}
		case "summary", "compaction":
			sess.Events = append(sess.Events, adapter.Event{
				Kind:      adapter.EventCompactSummary,
				Text:      firstNonEmpty(strVal(rec["summary"]), strVal(rec["text"])),
				Timestamp: strVal(rec["timestamp"]),
				Line:      &ln,
			})
		default:
			sess.Events = append(sess.Events, parseMessageObj(rec, &ln)...)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("opencode: scan transcript: %w", err)
	}
	return sess, nil
}

func parseMessageObj(m map[string]any, ln *int) []adapter.Event {
	switch strVal(m["type"]) {
	case "summary", "compaction":
		if txt := firstNonEmpty(strVal(m["summary"]), strVal(m["text"]), strVal(m["content"])); strings.TrimSpace(txt) != "" {
			return []adapter.Event{{Kind: adapter.EventCompactSummary, Text: txt, Timestamp: strVal(m["timestamp"]), Line: ln}}
		}
		return nil
	}
	role := strVal(m["role"])
	ts := strVal(m["timestamp"])
	if info, ok := m["info"].(map[string]any); ok {
		if role == "" {
			role = strVal(info["role"])
		}
		if ts == "" {
			if tmap, ok := info["time"].(map[string]any); ok {
				ts = numMillisToRFC3339(tmap["created"])
			}
		}
	}

	var out []adapter.Event
	if parts, ok := m["parts"].([]any); ok {
		for _, item := range parts {
			p, ok := item.(map[string]any)
			if !ok {
				continue
			}
			switch strVal(p["type"]) {
			case "text":
				txt := strVal(p["text"])
				if strings.TrimSpace(txt) == "" {
					continue
				}
				kind := adapter.EventAssistantReply
				if role == "user" {
					kind = adapter.EventUserPrompt
				}
				out = append(out, adapter.Event{Kind: kind, Text: txt, Timestamp: ts, Line: ln})
			case "reasoning":
				if txt := strVal(p["text"]); strings.TrimSpace(txt) != "" {
					out = append(out, adapter.Event{Kind: adapter.EventOther, Text: txt, Timestamp: ts, Line: ln})
				}
			case "tool", "tool-invocation", "tool_use":
				toolName := firstNonEmpty(strVal(p["tool"]), strVal(p["name"]), "unknown")
				var argStr string
				if state, ok := p["state"].(map[string]any); ok {
					b, _ := json.Marshal(state["input"])
					argStr = string(b)
				} else if inp := p["input"]; inp != nil {
					b, _ := json.Marshal(inp)
					argStr = string(b)
				}
				out = append(out, adapter.Event{Kind: adapter.EventToolUse, Tool: toolName, Text: argStr, Timestamp: ts, Line: ln})
				if state, ok := p["state"].(map[string]any); ok {
					if outTxt := firstNonEmpty(strVal(state["output"]), strVal(state["error"])); outTxt != "" {
						out = append(out, adapter.Event{Kind: adapter.EventToolResult, Tool: toolName, Text: outTxt, Timestamp: ts, Line: ln})
					}
				}
			}
		}
		return out
	}

	txt := firstNonEmpty(strVal(m["text"]), strVal(m["content"]))
	if strings.TrimSpace(txt) == "" {
		return nil
	}
	switch role {
	case "user":
		return []adapter.Event{{Kind: adapter.EventUserPrompt, Text: txt, Timestamp: ts, Line: ln}}
	case "assistant":
		return []adapter.Event{{Kind: adapter.EventAssistantReply, Text: txt, Timestamp: ts, Line: ln}}
	case "tool":
		return []adapter.Event{{Kind: adapter.EventToolResult, Tool: strVal(m["tool"]), Text: txt, Timestamp: ts, Line: ln}}
	}
	return nil
}

func (a *Adapter) Render(session *adapter.Session) ([]byte, error) {
	if session == nil {
		return nil, errors.New("opencode: nil session")
	}
	sessID := session.ID
	if sessID == "" {
		sessID = uuid.NewString()
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)

	var msgs []map[string]any
	for i, ev := range session.Events {
		ts := ev.Timestamp
		if ts == "" {
			ts = now
		}
		switch ev.Kind {
		case adapter.EventUserPrompt, adapter.EventUserInterjection:
			msgs = append(msgs, map[string]any{
				"id":        fmt.Sprintf("msg_%06d", i+1),
				"role":      "user",
				"timestamp": ts,
				"parts":     []map[string]any{{"type": "text", "text": ev.Text}},
			})
		case adapter.EventAssistantReply:
			msgs = append(msgs, map[string]any{
				"id":        fmt.Sprintf("msg_%06d", i+1),
				"role":      "assistant",
				"timestamp": ts,
				"parts":     []map[string]any{{"type": "text", "text": ev.Text}},
			})
		case adapter.EventToolUse, adapter.EventFileEdit:
			var input any = map[string]any{}
			if strings.TrimSpace(ev.Text) != "" {
				var m map[string]any
				if json.Unmarshal([]byte(ev.Text), &m) == nil && m != nil {
					input = m
				} else {
					input = map[string]any{"input": ev.Text}
				}
			}
			msgs = append(msgs, map[string]any{
				"id":        fmt.Sprintf("msg_%06d", i+1),
				"role":      "assistant",
				"timestamp": ts,
				"parts": []map[string]any{{
					"type":  "tool",
					"tool":  firstNonEmpty(ev.Tool, "unknown"),
					"input": input,
				}},
			})
		case adapter.EventToolResult:
			msgs = append(msgs, map[string]any{
				"id":        fmt.Sprintf("msg_%06d", i+1),
				"role":      "tool",
				"tool":      ev.Tool,
				"timestamp": ts,
				"text":      ev.Text,
			})
		case adapter.EventCompactSummary:
			msgs = append(msgs, map[string]any{
				"id":        fmt.Sprintf("msg_%06d", i+1),
				"type":      "summary",
				"timestamp": ts,
				"summary":   ev.Text,
			})
		}
	}

	doc := map[string]any{
		"id":        sessID,
		"title":     session.Title,
		"directory": session.Cwd,
		"updatedAt": now,
		"messages":  msgs,
	}
	b, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

func (a *Adapter) Install(session *adapter.Session, raw []byte, sourceRuntime string, cwd string) (*adapter.Installed, error) {
	if session == nil && len(raw) == 0 {
		return nil, errors.New("opencode: empty session and raw")
	}
	targetCwd := cwd
	var id string
	if session != nil {
		id = session.ID
		if targetCwd == "" {
			targetCwd = session.Cwd
		}
	}
	if id == "" {
		id = uuid.NewString()
	}

	dataDir, err := DataDir()
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(dataDir, "sessions")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}

	var data []byte
	if sourceRuntime == RuntimeID && len(raw) > 0 {
		data = raw
	} else {
		toRender := session
		if toRender == nil {
			parsed, err := a.Parse(raw)
			if err != nil {
				return nil, err
			}
			toRender = parsed
		}
		cloned := *toRender
		if session == nil && cloned.ID != "" {
			id = cloned.ID
		} else {
			cloned.ID = id
		}
		if targetCwd == "" && cloned.Cwd != "" {
			targetCwd = cloned.Cwd
		}
		if cloned.Cwd == "" {
			cloned.Cwd = targetCwd
		}
		data, err = a.Render(&cloned)
		if err != nil {
			return nil, err
		}
	}

	outPath := filepath.Join(dir, sanitizeFilenameID(id)+".json")
	if err := os.WriteFile(outPath, data, 0o600); err != nil {
		return nil, err
	}
	return &adapter.Installed{
		Runtime:   RuntimeID,
		SessionID: id,
		Path:      outPath,
		Cwd:       targetCwd,
	}, nil
}

func (a *Adapter) RecordClass(record map[string]any) adapter.RecordClass {
	switch strVal(record["type"]) {
	case "status", "heartbeat", "usage":
		return adapter.RecordMetadata
	case "session", "message", "summary", "compaction":
		return adapter.RecordContent
	default:
		if strVal(record["role"]) != "" {
			return adapter.RecordContent
		}
		return adapter.RecordUnknown
	}
}

func strVal(v any) string {
	s, _ := v.(string)
	return s
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func truncateRunes(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if max <= 0 || utf8.RuneCountInString(s) <= max {
		return s
	}
	r := []rune(s)
	return string(r[:max-1]) + "…"
}

func sanitizeFilenameID(id string) string {
	var b strings.Builder
	for _, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	s := b.String()
	for strings.Contains(s, "..") {
		s = strings.ReplaceAll(s, "..", "-")
	}
	s = strings.Trim(s, ".")
	if s == "" {
		return "session"
	}
	return s
}
