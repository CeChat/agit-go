// Package claudecode implements the runtime adapter for Claude Code.
package claudecode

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
	RuntimeID    = "claude-code"
	RuntimeLabel = "Claude Code"
)

// Adapter implements adapter.Adapter for Claude Code.
type Adapter struct{}

var _ adapter.Adapter = (*Adapter)(nil)

// New returns a new Claude Code adapter.
func New() *Adapter { return &Adapter{} }

// Registration returns the RuntimeRegistration for Claude Code.
func Registration() adapter.RuntimeRegistration {
	return adapter.RuntimeRegistration{
		ID:      RuntimeID,
		Label:   RuntimeLabel,
		Aliases: []string{"claude", "cc"},
		Create:  func() adapter.Adapter { return New() },
	}
}

func (a *Adapter) ID() string        { return RuntimeID }
func (a *Adapter) Label() string     { return RuntimeLabel }
func (a *Adapter) Aliases() []string { return []string{"claude", "cc"} }

func (a *Adapter) Capabilities() adapter.Capability {
	return adapter.Capability{
		CanDiscover: true,
		CanParse:    true,
		CanRender:   true,
		CanLaunch:   true,
		CanSetup:    true,
	}
}

// ConfigDir resolves CLAUDE_CONFIG_DIR if set, otherwise ~/.claude.
func ConfigDir() (string, error) {
	if dir := strings.TrimSpace(os.Getenv("CLAUDE_CONFIG_DIR")); dir != "" {
		return dir, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("claude-code: resolve home: %w", err)
	}
	return filepath.Join(home, ".claude"), nil
}

// ProjectsDir returns <config_dir>/projects.
func ProjectsDir() (string, error) {
	dir, err := ConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "projects"), nil
}

// EncodeCwd encodes a working directory into Claude Code's project folder name
// by replacing non-alphanumeric ASCII characters with '-'.
func EncodeCwd(cwd string) string {
	if cwd == "" {
		return "-default"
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
	return b.String()
}

func (a *Adapter) SkillDir() (string, error) {
	dir, err := ConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "skills", "agit"), nil
}

func (a *Adapter) StartCommand(cwd string) string {
	return a.StartCommandWith(cwd, "")
}

// StartCommandWith returns the command to start Claude Code with an optional
// --append-system-prompt context string (upstream Rust parity).
func (a *Adapter) StartCommandWith(_ string, systemPrompt string) string {
	if strings.TrimSpace(systemPrompt) == "" {
		return "claude"
	}
	return "claude --append-system-prompt " + adapter.ShellQuote(systemPrompt)
}

func (a *Adapter) ResumeCommand(sessionID string, sessionPath string, cwd string, prompt string) string {
	return a.ResumeCommandWithSystem(sessionID, sessionPath, cwd, prompt, "")
}

// ResumeCommandWithSystem returns the command to resume a Claude Code session
// with optional --append-system-prompt and prompt arguments.
func (a *Adapter) ResumeCommandWithSystem(sessionID string, _ string, _ string, prompt string, systemPrompt string) string {
	if sessionID == "" {
		return ""
	}
	cmd := "claude --resume " + adapter.ShellQuote(sessionID)
	if strings.TrimSpace(systemPrompt) != "" {
		cmd += " --append-system-prompt " + adapter.ShellQuote(systemPrompt)
	}
	if prompt != "" {
		cmd += " " + adapter.ShellQuote(prompt)
	}
	return cmd
}

func (a *Adapter) Discover() ([]adapter.SessionRef, error) {
	root, err := ProjectsDir()
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var refs []adapter.SessionRef
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		dirPath := filepath.Join(root, e.Name())
		files, err := os.ReadDir(dirPath)
		if err != nil {
			continue
		}
		for _, f := range files {
			if f.IsDir() || !strings.HasSuffix(f.Name(), ".jsonl") {
				continue
			}
			if ref, ok := inspectFile(filepath.Join(dirPath, f.Name())); ok {
				refs = append(refs, ref)
			}
		}
	}
	sort.Slice(refs, func(i, j int) bool {
		return refs[i].UpdatedAt > refs[j].UpdatedAt
	})
	return refs, nil
}

func (a *Adapter) Locate(sessionID string) (string, error) {
	if strings.TrimSpace(sessionID) == "" {
		return "", errors.New("claude-code: empty session ID")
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
	return "", fmt.Errorf("claude-code: session %q not found: %w", sessionID, fs.ErrNotExist)
}

func inspectFile(path string) (adapter.SessionRef, bool) {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return adapter.SessionRef{}, false
	}
	f, err := os.Open(path)
	if err != nil {
		return adapter.SessionRef{}, false
	}
	defer f.Close()

	baseID := strings.TrimSuffix(filepath.Base(path), ".jsonl")
	if strings.HasPrefix(baseID, "agent-") {
		return adapter.SessionRef{}, false
	}
	id := baseID
	var cwd, title, preview string
	sawSidechainField := false
	isSidechainSession := false
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for n := 0; sc.Scan() && n < 40; n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var rec map[string]any
		if json.Unmarshal([]byte(line), &rec) != nil {
			continue
		}
		if !sawSidechainField {
			if scFlag, ok := rec["isSidechain"].(bool); ok {
				sawSidechainField = true
				isSidechainSession = scFlag
			}
		}
		if boolVal(rec["isSidechain"]) || boolVal(rec["isMeta"]) {
			continue
		}
		if sid := strVal(rec["sessionId"]); sid != "" {
			id = sid
		}
		if c := strVal(rec["cwd"]); c != "" && cwd == "" {
			cwd = c
		}
		switch strVal(rec["type"]) {
		case "custom-title", "ai-title":
			if t := firstNonEmpty(strVal(rec["customTitle"]), strVal(rec["aiTitle"]), strVal(rec["title"])); t != "" {
				title = t
			}
		case "summary":
			if t := strVal(rec["summary"]); t != "" && title == "" {
				title = t
			}
		case "user":
			if preview == "" {
				if m, ok := rec["message"].(map[string]any); ok {
					preview = extractText(m["content"])
				}
			}
		}
	}
	if isSidechainSession || strings.HasPrefix(id, "agent-") {
		return adapter.SessionRef{}, false
	}
	return adapter.SessionRef{
		ID:        id,
		Runtime:   RuntimeID,
		Path:      path,
		Cwd:       cwd,
		Title:     title,
		Preview:   truncateRunes(preview, 120),
		UpdatedAt: info.ModTime().UTC().Format(time.RFC3339),
		SizeBytes: info.Size(),
	}, true
}

func (a *Adapter) Parse(raw []byte) (*adapter.Session, error) {
	sess := &adapter.Session{
		Runtime: RuntimeID,
		Events:  []adapter.Event{},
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
		if sid := strVal(rec["sessionId"]); sid != "" && sess.ID == "" {
			sess.ID = sid
		}
		if cwd := strVal(rec["cwd"]); cwd != "" && sess.Cwd == "" {
			sess.Cwd = cwd
		}
		if boolVal(rec["isSidechain"]) || boolVal(rec["isMeta"]) {
			continue
		}
		ts := strVal(rec["timestamp"])
		ln := lineNum
		linePtr := &ln

		switch strVal(rec["type"]) {
		case "user":
			msg, ok := rec["message"].(map[string]any)
			if !ok {
				continue
			}
			content := msg["content"]
			switch c := content.(type) {
			case string:
				if strings.TrimSpace(c) != "" {
					sess.Events = append(sess.Events, adapter.Event{
						Kind:      adapter.EventUserPrompt,
						Text:      c,
						Timestamp: ts,
						Line:      linePtr,
					})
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
							sess.Events = append(sess.Events, adapter.Event{
								Kind:      adapter.EventUserPrompt,
								Text:      t,
								Timestamp: ts,
								Line:      linePtr,
							})
						}
					case "tool_result":
						callID := strVal(b["tool_use_id"])
						toolName := toolNames[callID]
						if toolName == "" {
							toolName = callID
						}
						sess.Events = append(sess.Events, adapter.Event{
							Kind:      adapter.EventToolResult,
							Tool:      toolName,
							Text:      extractText(b["content"]),
							Timestamp: ts,
							Line:      linePtr,
						})
					}
				}
			}

		case "assistant":
			msg, ok := rec["message"].(map[string]any)
			if !ok {
				continue
			}
			if m := strVal(msg["model"]); m != "" {
				sess.Model = m
			}
			switch c := msg["content"].(type) {
			case string:
				if strings.TrimSpace(c) != "" {
					sess.Events = append(sess.Events, adapter.Event{
						Kind:      adapter.EventAssistantReply,
						Text:      c,
						Timestamp: ts,
						Line:      linePtr,
					})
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
							sess.Events = append(sess.Events, adapter.Event{
								Kind:      adapter.EventAssistantReply,
								Text:      t,
								Timestamp: ts,
								Line:      linePtr,
							})
						}
					case "tool_use":
						name := firstNonEmpty(strVal(b["name"]), "unknown")
						if callID := strVal(b["id"]); callID != "" {
							toolNames[callID] = name
						}
						inputBytes, _ := json.Marshal(b["input"])
						kind := adapter.EventToolUse
						if isEditTool(name) {
							kind = adapter.EventFileEdit
						}
						sess.Events = append(sess.Events, adapter.Event{
							Kind:      kind,
							Tool:      name,
							Text:      string(inputBytes),
							Paths:     extractPaths(b["input"]),
							Timestamp: ts,
							Line:      linePtr,
						})
					}
				}
			}

		case "summary":
			if s := strVal(rec["summary"]); s != "" {
				sess.Events = append(sess.Events, adapter.Event{
					Kind:      adapter.EventCompactSummary,
					Text:      s,
					Timestamp: ts,
					Line:      linePtr,
				})
				if sess.Title == "" {
					sess.Title = s
				}
			}

		case "custom-title", "ai-title":
			if t := firstNonEmpty(strVal(rec["customTitle"]), strVal(rec["aiTitle"]), strVal(rec["title"])); t != "" {
				sess.Title = t
			}

		case "system":
			switch strVal(rec["subtype"]) {
			case "compact_boundary":
				sess.Events = append(sess.Events, adapter.Event{
					Kind:      adapter.EventCompactFiltered,
					Text:      strVal(rec["content"]),
					Timestamp: ts,
					Line:      linePtr,
				})
			case "turn_duration":
				sess.Events = append(sess.Events, adapter.Event{
					Kind:      adapter.EventTurnEnd,
					Timestamp: ts,
					Line:      linePtr,
				})
			}
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("claude-code: scan transcript: %w", err)
	}
	return sess, nil
}

func (a *Adapter) Render(session *adapter.Session) ([]byte, error) {
	if session == nil {
		return nil, errors.New("claude-code: nil session")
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

	if session.Title != "" {
		if err := writeLine(map[string]any{
			"type":        "custom-title",
			"sessionId":   sessID,
			"customTitle": session.Title,
			"timestamp":   now,
		}); err != nil {
			return nil, err
		}
	}

	var prevUUID string
	type pendingCall struct {
		id   string
		tool string
	}
	var pendingCalls []pendingCall
	popToolID := func(toolName string) string {
		for idx, pc := range pendingCalls {
			if toolName == "" || pc.tool == toolName {
				pendingCalls = append(pendingCalls[:idx], pendingCalls[idx+1:]...)
				return pc.id
			}
		}
		if len(pendingCalls) > 0 {
			id := pendingCalls[0].id
			pendingCalls = pendingCalls[1:]
			return id
		}
		return ""
	}

	for i, ev := range session.Events {
		ts := ev.Timestamp
		if ts == "" {
			ts = now
		}
		id := uuid.NewString()
		var rec map[string]any
		switch ev.Kind {
		case adapter.EventUserPrompt, adapter.EventUserInterjection:
			if ev.Kind == adapter.EventUserPrompt {
				pendingCalls = nil
			}
			rec = map[string]any{
				"type":       "user",
				"uuid":       id,
				"parentUuid": nullable(prevUUID),
				"sessionId":  sessID,
				"cwd":        session.Cwd,
				"timestamp":  ts,
				"message": map[string]any{
					"role":    "user",
					"content": ev.Text,
				},
			}
			prevUUID = id
		case adapter.EventAssistantReply:
			msg := map[string]any{
				"role":    "assistant",
				"content": []map[string]any{{"type": "text", "text": ev.Text}},
			}
			if session.Model != "" {
				msg["model"] = session.Model
			}
			rec = map[string]any{
				"type":       "assistant",
				"uuid":       id,
				"parentUuid": nullable(prevUUID),
				"sessionId":  sessID,
				"cwd":        session.Cwd,
				"timestamp":  ts,
				"message":    msg,
			}
			prevUUID = id
		case adapter.EventToolUse, adapter.EventFileEdit:
			toolID := fmt.Sprintf("toolu_%06d", i+1)
			toolName := firstNonEmpty(ev.Tool, "unknown")
			pendingCalls = append(pendingCalls, pendingCall{id: toolID, tool: toolName})
			var input any = map[string]any{}
			if ev.Text != "" {
				var m map[string]any
				if json.Unmarshal([]byte(ev.Text), &m) == nil && m != nil {
					input = m
				} else {
					input = map[string]any{"input": ev.Text}
				}
			}
			rec = map[string]any{
				"type":       "assistant",
				"uuid":       id,
				"parentUuid": nullable(prevUUID),
				"sessionId":  sessID,
				"cwd":        session.Cwd,
				"timestamp":  ts,
				"message": map[string]any{
					"role": "assistant",
					"content": []map[string]any{{
						"type":  "tool_use",
						"id":    toolID,
						"name":  toolName,
						"input": input,
					}},
				},
			}
			prevUUID = id
		case adapter.EventToolResult:
			tid := popToolID(ev.Tool)
			if tid == "" {
				tid = fmt.Sprintf("toolu_%06d", i+1)
			}
			rec = map[string]any{
				"type":       "user",
				"uuid":       id,
				"parentUuid": nullable(prevUUID),
				"sessionId":  sessID,
				"cwd":        session.Cwd,
				"timestamp":  ts,
				"message": map[string]any{
					"role": "user",
					"content": []map[string]any{{
						"type":        "tool_result",
						"tool_use_id": tid,
						"content":     ev.Text,
					}},
				},
			}
			prevUUID = id
		case adapter.EventCompactSummary:
			rec = map[string]any{
				"type":      "summary",
				"summary":   ev.Text,
				"leafUuid":  prevUUID,
				"sessionId": sessID,
				"timestamp": ts,
			}
		case adapter.EventTurnEnd:
			pendingCalls = nil
		}
		if rec != nil {
			if err := writeLine(rec); err != nil {
				return nil, err
			}
		}
	}
	return buf.Bytes(), nil
}

func (a *Adapter) Install(session *adapter.Session, raw []byte, sourceRuntime string, cwd string) (*adapter.Installed, error) {
	if session == nil && len(raw) == 0 {
		return nil, errors.New("claude-code: empty session and raw")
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

	root, err := ProjectsDir()
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(root, EncodeCwd(targetCwd))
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

	outPath := filepath.Join(dir, sanitizeFilenameID(id)+".jsonl")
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
	case "mode", "permission-mode", "atis-latch", "cost-state", "bridge-session":
		return adapter.RecordMetadata
	case "system":
		if strVal(record["subtype"]) == "turn_duration" {
			return adapter.RecordMetadata
		}
		return adapter.RecordContent
	case "user", "assistant", "queue-operation", "attachment", "last-prompt", "file-history-snapshot", "custom-title", "summary":
		return adapter.RecordContent
	default:
		return adapter.RecordUnknown
	}
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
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

func extractText(content any) string {
	switch c := content.(type) {
	case string:
		return c
	case []any:
		var parts []string
		for _, item := range c {
			if m, ok := item.(map[string]any); ok && strVal(m["type"]) == "text" {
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

func extractPaths(args any) []string {
	m, ok := args.(map[string]any)
	if !ok {
		return nil
	}
	var out []string
	for _, k := range []string{"file_path", "path", "notebook_path"} {
		if p := strVal(m[k]); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func isEditTool(name string) bool {
	switch strings.ToLower(name) {
	case "edit", "write", "multiedit", "notebookedit":
		return true
	default:
		return false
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

func boolVal(v any) bool {
	b, _ := v.(bool)
	return b
}
