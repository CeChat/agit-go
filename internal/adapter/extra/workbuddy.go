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

// WorkBuddyAdapter implements native WorkBuddy discovery (~/.workbuddy-ai/projects/<slug>/)
// and message/function_call/function_call_result JSONL parsing matching upstream Rust
// src/adapter/workbuddy.rs.
type WorkBuddyAdapter struct{}

var _ adapter.Adapter = (*WorkBuddyAdapter)(nil)

// NewWorkBuddy returns a new WorkBuddy runtime adapter.
func NewWorkBuddy() *WorkBuddyAdapter { return &WorkBuddyAdapter{} }

func (a *WorkBuddyAdapter) ID() string        { return "workbuddy" }
func (a *WorkBuddyAdapter) Label() string     { return "WorkBuddy" }
func (a *WorkBuddyAdapter) Aliases() []string { return []string{"workbuddy-ai"} }

func (a *WorkBuddyAdapter) Capabilities() adapter.Capability {
	return adapter.Capability{
		CanDiscover: true,
		CanParse:    true,
		CanRender:   true,
		CanLaunch:   true,
		CanSetup:    true,
	}
}

// WorkBuddyHome resolves WORKBUDDY_CONFIG_DIR, CODEBUDDY_CONFIG_DIR, WORKBUDDY_HOME,
// or defaults to ~/.workbuddy-ai (matching upstream Rust workbuddy.rs).
func WorkBuddyHome() (string, error) {
	for _, env := range []string{"WORKBUDDY_CONFIG_DIR", "CODEBUDDY_CONFIG_DIR", "WORKBUDDY_HOME"} {
		if v := strings.TrimSpace(os.Getenv(env)); v != "" {
			return v, nil
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("workbuddy: resolve home: %w", err)
	}
	return filepath.Join(home, ".workbuddy-ai"), nil
}

// WorkBuddySlug encodes cwd into WorkBuddy's project directory name by splitting
// on '/', '\', ':', and '-' and joining non-empty parts with '-'.
func WorkBuddySlug(cwd string) string {
	fields := strings.FieldsFunc(strings.TrimSpace(cwd), func(r rune) bool {
		return r == '/' || r == '\\' || r == ':' || r == '-'
	})
	if len(fields) == 0 {
		return "default"
	}
	return strings.Join(fields, "-")
}

func (a *WorkBuddyAdapter) SkillDir() (string, error) {
	root, err := WorkBuddyHome()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "skills", "agit"), nil
}

func (a *WorkBuddyAdapter) StartCommand(_ string) string { return "workbuddy" }

func (a *WorkBuddyAdapter) ResumeCommand(sessionID string, _ string, _ string, prompt string) string {
	if sessionID == "" {
		return ""
	}
	cmd := "workbuddy --resume " + adapter.ShellQuote(sessionID)
	if prompt != "" {
		cmd += " " + adapter.ShellQuote(prompt)
	}
	return cmd
}

// Discover walks <WORKBUDDY_HOME>/projects/<slug>/*.jsonl (and <WORKBUDDY_HOME>/sessions).
func (a *WorkBuddyAdapter) Discover() ([]adapter.SessionRef, error) {
	root, err := WorkBuddyHome()
	if err != nil {
		return nil, err
	}
	var refs []adapter.SessionRef
	seen := make(map[string]bool)

	for _, sub := range []string{"projects", "sessions"} {
		dir := filepath.Join(root, sub)
		if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			if !strings.HasSuffix(d.Name(), ".jsonl") {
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
			id := firstNonEmpty(sess.ID, strings.TrimSuffix(d.Name(), ".jsonl"))
			if seen[id] {
				return nil
			}
			seen[id] = true
			refs = append(refs, adapter.SessionRef{
				ID:        id,
				Runtime:   "workbuddy",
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

func (a *WorkBuddyAdapter) Locate(sessionID string) (string, error) {
	if strings.TrimSpace(sessionID) == "" {
		return "", errors.New("workbuddy: empty session ID")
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
	return "", fmt.Errorf("workbuddy: session %q not found: %w", sessionID, fs.ErrNotExist)
}

func (a *WorkBuddyAdapter) Parse(raw []byte) (*adapter.Session, error) {
	sess := &adapter.Session{
		Runtime: "workbuddy",
		Events:  []adapter.Event{},
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return sess, nil
	}

	toolNames := make(map[string]string)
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
		if sid := firstNonEmpty(strVal(rec["sessionId"]), strVal(rec["session_id"])); sid != "" && sess.ID == "" {
			sess.ID = sid
		}
		if cwd := strVal(rec["cwd"]); cwd != "" && sess.Cwd == "" {
			sess.Cwd = cwd
		}
		if title := strVal(rec["title"]); title != "" && sess.Title == "" {
			sess.Title = title
		}

		ln := lineNum
		linePtr := &ln
		ts := strVal(rec["timestamp"])

		switch strVal(rec["type"]) {
		case "message":
			role := strVal(rec["role"])
			txt := extractWorkBuddyText(rec["content"])
			switch {
			case role == "user" && boolVal(rec["isCompactSummary"]):
				if strings.TrimSpace(txt) != "" {
					sess.Events = append(sess.Events, adapter.Event{Kind: adapter.EventCompactSummary, Text: txt, Timestamp: ts, Line: linePtr})
				}
			case role == "user":
				if strings.TrimSpace(txt) != "" {
					sess.Events = append(sess.Events, adapter.Event{Kind: adapter.EventUserPrompt, Text: txt, Timestamp: ts, Line: linePtr})
				}
			case role == "assistant":
				if strings.TrimSpace(txt) != "" {
					sess.Events = append(sess.Events, adapter.Event{Kind: adapter.EventAssistantReply, Text: txt, Timestamp: ts, Line: linePtr})
				}
				if strVal(rec["status"]) == "completed" {
					hasUsage := false
					if pd, ok := rec["providerData"].(map[string]any); ok {
						if _, ok := pd["rawUsage"].(map[string]any); ok {
							hasUsage = true
						}
					}
					if msg, ok := rec["message"].(map[string]any); ok {
						if _, ok := msg["usage"].(map[string]any); ok {
							hasUsage = true
						}
					}
					if hasUsage {
						sess.Events = append(sess.Events, adapter.Event{Kind: adapter.EventTurnEnd, Timestamp: ts, Line: linePtr})
					}
				}
			}
		case "function_call":
			callID := strVal(rec["callId"])
			name := firstNonEmpty(strVal(rec["name"]), "tool")
			if callID != "" {
				toolNames[callID] = name
			}
			args := ""
			if s, ok := rec["arguments"].(string); ok {
				args = s
			} else if rec["arguments"] != nil {
				b, _ := json.Marshal(rec["arguments"])
				args = string(b)
			}
			sess.Events = append(sess.Events, adapter.Event{
				Kind:      adapter.EventToolUse,
				Tool:      name,
				Text:      args,
				Timestamp: ts,
				Line:      linePtr,
			})
		case "function_call_result":
			callID := strVal(rec["callId"])
			name := toolNames[callID]
			if name == "" {
				name = firstNonEmpty(strVal(rec["name"]), callID)
			}
			out := firstNonEmpty(strVal(rec["output"]), extractWorkBuddyText(rec["content"]))
			sess.Events = append(sess.Events, adapter.Event{
				Kind:      adapter.EventToolResult,
				Tool:      name,
				Text:      out,
				Timestamp: ts,
				Line:      linePtr,
			})
		default:
			applyGenericFallbackRecord(sess, rec, linePtr)
		}
	}
	return sess, sc.Err()
}

func extractWorkBuddyText(content any) string {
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
			switch strVal(b["type"]) {
			case "text", "input_text", "output_text":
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

func (a *WorkBuddyAdapter) Render(session *adapter.Session) ([]byte, error) {
	if session == nil {
		return nil, errors.New("workbuddy: nil session")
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
	for i, ev := range session.Events {
		ts := firstNonEmpty(ev.Timestamp, now)
		switch ev.Kind {
		case adapter.EventUserPrompt, adapter.EventUserInterjection:
			if err := writeLine(map[string]any{
				"type":      "message",
				"role":      "user",
				"sessionId": sessID,
				"cwd":       session.Cwd,
				"title":     session.Title,
				"content":   []map[string]any{{"type": "input_text", "text": ev.Text}},
				"timestamp": ts,
			}); err != nil {
				return nil, err
			}
		case adapter.EventAssistantReply:
			if err := writeLine(map[string]any{
				"type":      "message",
				"role":      "assistant",
				"sessionId": sessID,
				"cwd":       session.Cwd,
				"content":   []map[string]any{{"type": "output_text", "text": ev.Text}},
				"timestamp": ts,
			}); err != nil {
				return nil, err
			}
		case adapter.EventToolUse, adapter.EventFileEdit:
			if err := writeLine(map[string]any{
				"type":      "function_call",
				"sessionId": sessID,
				"callId":    fmt.Sprintf("call_%d", i+1),
				"name":      firstNonEmpty(ev.Tool, "tool"),
				"arguments": ev.Text,
				"timestamp": ts,
			}); err != nil {
				return nil, err
			}
		case adapter.EventToolResult:
			if err := writeLine(map[string]any{
				"type":      "function_call_result",
				"sessionId": sessID,
				"callId":    fmt.Sprintf("call_%d", i),
				"name":      ev.Tool,
				"output":    ev.Text,
				"timestamp": ts,
			}); err != nil {
				return nil, err
			}
		case adapter.EventCompactSummary:
			if err := writeLine(map[string]any{
				"type":             "message",
				"role":             "user",
				"isCompactSummary": true,
				"sessionId":        sessID,
				"content":          []map[string]any{{"type": "text", "text": ev.Text}},
				"timestamp":        ts,
			}); err != nil {
				return nil, err
			}
		}
	}
	if buf.Len() == 0 {
		if err := writeLine(map[string]any{
			"type":      "session",
			"sessionId": sessID,
			"cwd":       session.Cwd,
			"title":     session.Title,
			"timestamp": now,
		}); err != nil {
			return nil, err
		}
	}
	return buf.Bytes(), nil
}

func (a *WorkBuddyAdapter) Install(session *adapter.Session, raw []byte, sourceRuntime string, cwd string) (*adapter.Installed, error) {
	if session == nil && len(raw) == 0 {
		return nil, errors.New("workbuddy: empty session and raw")
	}
	if session == nil && sourceRuntime != "workbuddy" {
		parsed, err := a.Parse(raw)
		if err != nil {
			return nil, err
		}
		if len(parsed.Events) == 0 && parsed.ID == "" {
			return nil, errors.New("workbuddy: unable to parse raw session")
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
	root, err := WorkBuddyHome()
	if err != nil {
		return nil, err
	}
	projDir := filepath.Join(root, "projects", WorkBuddySlug(targetCwd))
	if err := os.MkdirAll(projDir, 0o700); err != nil {
		return nil, err
	}
	var data []byte
	if sourceRuntime == "workbuddy" && len(raw) > 0 {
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
	outPath := filepath.Join(projDir, id+".jsonl")
	if err := os.WriteFile(outPath, data, 0o600); err != nil {
		return nil, err
	}
	return &adapter.Installed{
		Runtime:   "workbuddy",
		SessionID: id,
		Path:      outPath,
		Cwd:       targetCwd,
	}, nil
}

func (a *WorkBuddyAdapter) RecordClass(record map[string]any) adapter.RecordClass {
	switch strVal(record["type"]) {
	case "status", "metadata", "usage":
		return adapter.RecordMetadata
	case "session", "message", "function_call", "function_call_result", "user", "assistant", "tool_use", "tool_result", "summary":
		return adapter.RecordContent
	default:
		return adapter.RecordUnknown
	}
}
