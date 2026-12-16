// Package geminicli implements the runtime adapter for Gemini CLI.
package geminicli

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
	RuntimeID    = "gemini-cli"
	RuntimeLabel = "Gemini CLI"
)

// Adapter implements adapter.Adapter for Gemini CLI.
type Adapter struct{}

var _ adapter.Adapter = (*Adapter)(nil)

// New returns a new Gemini CLI adapter.
func New() *Adapter { return &Adapter{} }

// Registration returns the RuntimeRegistration for Gemini CLI.
func Registration() adapter.RuntimeRegistration {
	return adapter.RuntimeRegistration{
		ID:      RuntimeID,
		Label:   RuntimeLabel,
		Aliases: []string{"gemini"},
		Create:  func() adapter.Adapter { return New() },
	}
}

func (a *Adapter) ID() string        { return RuntimeID }
func (a *Adapter) Label() string     { return RuntimeLabel }
func (a *Adapter) Aliases() []string { return []string{"gemini"} }

func (a *Adapter) Capabilities() adapter.Capability {
	return adapter.Capability{
		CanDiscover: true,
		CanParse:    true,
		CanRender:   true,
		CanLaunch:   true,
		CanSetup:    true,
	}
}

// Home returns $GEMINI_HOME if set, otherwise ~/.gemini.
func Home() (string, error) {
	if dir := strings.TrimSpace(os.Getenv("GEMINI_HOME")); dir != "" {
		return dir, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("gemini-cli: resolve home: %w", err)
	}
	return filepath.Join(home, ".gemini"), nil
}

func (a *Adapter) SkillDir() (string, error) {
	dir, err := Home()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "skills", "agit"), nil
}

func (a *Adapter) StartCommand(_ string) string {
	return "gemini"
}

func (a *Adapter) ResumeCommand(sessionID string, _ string, _ string, prompt string) string {
	if sessionID == "" {
		return ""
	}
	cmd := "gemini --resume " + adapter.ShellQuote(sessionID)
	if prompt != "" {
		cmd += " " + adapter.ShellQuote(prompt)
	}
	return cmd
}

func (a *Adapter) Discover() ([]adapter.SessionRef, error) {
	root, err := Home()
	if err != nil {
		return nil, err
	}
	var refs []adapter.SessionRef
	seen := make(map[string]struct{})
	revProjects := ReverseProjects(root)

	for _, subName := range []string{"tmp", "sessions"} {
		sub := filepath.Join(root, subName)
		if _, err := os.Stat(sub); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		isTmpDir := subName == "tmp"
		_ = filepath.WalkDir(sub, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			name := d.Name()
			if !strings.HasSuffix(name, ".json") && !strings.HasSuffix(name, ".jsonl") {
				return nil
			}
			if isTmpDir && !strings.HasPrefix(name, "session-") {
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
				if ref.Cwd == "" && isTmpDir {
					// Resolve <home>/tmp/<shortID>/chats/session-*.jsonl via projects.json.
					if rel, rerr := filepath.Rel(sub, abs); rerr == nil {
						parts := strings.Split(filepath.ToSlash(rel), "/")
						if len(parts) > 0 {
							if projCwd, ok := revProjects[parts[0]]; ok {
								ref.Cwd = projCwd
							}
						}
					}
				}
				seen[abs] = struct{}{}
				refs = append(refs, ref)
			}
			return nil
		})
	}
	sort.Slice(refs, func(i, j int) bool {
		return refs[i].UpdatedAt > refs[j].UpdatedAt
	})
	return refs, nil
}

func (a *Adapter) Locate(sessionID string) (string, error) {
	if strings.TrimSpace(sessionID) == "" {
		return "", errors.New("gemini-cli: empty session ID")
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
	return "", fmt.Errorf("gemini-cli: session %q not found: %w", sessionID, fs.ErrNotExist)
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
	sess, err := New().Parse(raw)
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

	var doc map[string]any
	if err := json.Unmarshal(trimmed, &doc); err == nil && doc != nil {
		sess.ID = firstNonEmpty(strVal(doc["sessionId"]), strVal(doc["id"]))
		sess.Cwd = strVal(doc["cwd"])
		sess.Title = strVal(doc["title"])
		if msgs, ok := doc["messages"].([]any); ok {
			for i, item := range msgs {
				m, ok := item.(map[string]any)
				if !ok {
					continue
				}
				ln := i + 1
				sess.Events = append(sess.Events, parseMsg(m, &ln)...)
			}
			return sess, nil
		}
	}

	replay := NewReplay()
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
		if setObj, ok := rec["$set"].(map[string]any); ok {
			if sid := strVal(setObj["sessionId"]); sid != "" {
				sess.ID = sid
			}
			if title := strVal(setObj["title"]); title != "" {
				sess.Title = title
			}
			if cwd := strVal(setObj["cwd"]); cwd != "" {
				sess.Cwd = cwd
			}
		} else {
			if sid := strVal(rec["sessionId"]); sid != "" && sess.ID == "" {
				sess.ID = sid
			} else if sess.ID == "" && strVal(rec["type"]) == "" && strVal(rec["role"]) == "" {
				sess.ID = strVal(rec["id"])
			}
			if sess.Cwd == "" {
				sess.Cwd = strVal(rec["cwd"])
			}
			if sess.Title == "" {
				sess.Title = strVal(rec["title"])
			}
		}
		replay.Apply(rec, lineNum)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	msgs, lines := replay.Messages()
	for i, m := range msgs {
		ln := lines[i]
		sess.Events = append(sess.Events, parseMsg(m, &ln)...)
	}
	return sess, nil
}

func parseMsg(m map[string]any, ln *int) []adapter.Event {
	ts := strVal(m["timestamp"])
	kindStr := firstNonEmpty(strVal(m["type"]), strVal(m["role"]))
	content := extractContent(m["content"])
	var out []adapter.Event

	switch kindStr {
	case "user":
		if strings.TrimSpace(content) != "" {
			out = append(out, adapter.Event{Kind: adapter.EventUserPrompt, Text: content, Timestamp: ts, Line: ln})
		}
	case "gemini", "model", "assistant":
		if strings.TrimSpace(content) != "" {
			out = append(out, adapter.Event{Kind: adapter.EventAssistantReply, Text: content, Timestamp: ts, Line: ln})
		}
		if calls, ok := m["toolCalls"].([]any); ok {
			for _, item := range calls {
				c, ok := item.(map[string]any)
				if !ok {
					continue
				}
				name := firstNonEmpty(strVal(c["name"]), "unknown")
				args, _ := json.Marshal(c["args"])
				out = append(out, adapter.Event{Kind: adapter.EventToolUse, Tool: name, Text: string(args), Timestamp: ts, Line: ln})
				if res := c["result"]; res != nil {
					resBytes, _ := json.Marshal(res)
					out = append(out, adapter.Event{Kind: adapter.EventToolResult, Tool: name, Text: string(resBytes), Timestamp: ts, Line: ln})
				}
			}
		}
	case "summary", "compaction":
		out = append(out, adapter.Event{Kind: adapter.EventCompactSummary, Text: firstNonEmpty(strVal(m["summary"]), content), Timestamp: ts, Line: ln})
	}
	return out
}

func (a *Adapter) Render(session *adapter.Session) ([]byte, error) {
	if session == nil {
		return nil, errors.New("gemini-cli: nil session")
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
				"id":        fmt.Sprintf("m_%06d", i+1),
				"type":      "user",
				"timestamp": ts,
				"content":   ev.Text,
			})
		case adapter.EventAssistantReply:
			msgs = append(msgs, map[string]any{
				"id":        fmt.Sprintf("m_%06d", i+1),
				"type":      "gemini",
				"timestamp": ts,
				"content":   ev.Text,
			})
		case adapter.EventToolUse, adapter.EventFileEdit:
			var args any = map[string]any{}
			if strings.TrimSpace(ev.Text) != "" {
				var m map[string]any
				if json.Unmarshal([]byte(ev.Text), &m) == nil && m != nil {
					args = m
				} else {
					args = map[string]any{"input": ev.Text}
				}
			}
			msgs = append(msgs, map[string]any{
				"id":        fmt.Sprintf("m_%06d", i+1),
				"type":      "gemini",
				"timestamp": ts,
				"toolCalls": []map[string]any{{
					"name": firstNonEmpty(ev.Tool, "unknown"),
					"args": args,
				}},
			})
		case adapter.EventCompactSummary:
			msgs = append(msgs, map[string]any{
				"id":        fmt.Sprintf("m_%06d", i+1),
				"type":      "summary",
				"timestamp": ts,
				"summary":   ev.Text,
			})
		}
	}

	doc := map[string]any{
		"sessionId":   sessID,
		"cwd":         session.Cwd,
		"title":       session.Title,
		"startTime":   now,
		"lastUpdated": now,
		"messages":    msgs,
	}
	b, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

func (a *Adapter) Install(session *adapter.Session, raw []byte, sourceRuntime string, cwd string) (*adapter.Installed, error) {
	if session == nil && len(raw) == 0 {
		return nil, errors.New("gemini-cli: empty session and raw")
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

	root, err := Home()
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(root, "sessions")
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

	outPath := filepath.Join(dir, fmt.Sprintf("session-%s.json", sanitizeFilenameID(id)))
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
	case "info", "stats", "telemetry":
		return adapter.RecordMetadata
	case "user", "gemini", "model", "assistant", "summary", "compaction":
		return adapter.RecordContent
	default:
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

func extractContent(v any) string {
	switch c := v.(type) {
	case string:
		return c
	case []any:
		var parts []string
		for _, item := range c {
			if m, ok := item.(map[string]any); ok {
				if t := strVal(m["text"]); t != "" {
					parts = append(parts, t)
				}
			}
		}
		return strings.Join(parts, "\n")
	default:
		return ""
	}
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
