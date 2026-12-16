// Package codex implements the runtime adapter for Codex (and ChatGPT Desktop / Codex App).
package codex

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
	RuntimeID    = "codex"
	RuntimeLabel = "Codex"
)

// Adapter implements adapter.Adapter for Codex.
type Adapter struct{}

var _ adapter.Adapter = (*Adapter)(nil)

// New returns a new Codex adapter.
func New() *Adapter { return &Adapter{} }

// Registration returns the RuntimeRegistration for Codex.
func Registration() adapter.RuntimeRegistration {
	return adapter.RuntimeRegistration{
		ID:      RuntimeID,
		Label:   RuntimeLabel,
		Aliases: []string{"cx", "chatgpt-desktop", "chatgpt", "chatgpt-app", "codex-app"},
		Create:  func() adapter.Adapter { return New() },
	}
}

func (a *Adapter) ID() string    { return RuntimeID }
func (a *Adapter) Label() string { return RuntimeLabel }
func (a *Adapter) Aliases() []string {
	return []string{"cx", "chatgpt-desktop", "chatgpt", "chatgpt-app", "codex-app"}
}

func (a *Adapter) Capabilities() adapter.Capability {
	return adapter.Capability{
		CanDiscover: true,
		CanParse:    true,
		CanRender:   true,
		CanLaunch:   true,
		CanSetup:    true,
	}
}

// Home resolves CODEX_HOME if set, otherwise ~/.codex.
func Home() (string, error) {
	if dir := strings.TrimSpace(os.Getenv("CODEX_HOME")); dir != "" {
		return dir, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("codex: resolve home: %w", err)
	}
	return filepath.Join(home, ".codex"), nil
}

// SessionsDir returns <codex_home>/sessions.
func SessionsDir() (string, error) {
	dir, err := Home()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "sessions"), nil
}

func (a *Adapter) SkillDir() (string, error) {
	dir, err := Home()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "skills", "agit"), nil
}

func (a *Adapter) StartCommand(_ string) string {
	return "codex"
}

func (a *Adapter) ResumeCommand(sessionID string, _ string, _ string, prompt string) string {
	if sessionID == "" {
		return ""
	}
	cmd := "codex resume " + adapter.ShellQuote(sessionID)
	if prompt != "" {
		cmd += " " + adapter.ShellQuote(prompt)
	}
	return cmd
}

func (a *Adapter) Discover() ([]adapter.SessionRef, error) {
	seenPaths := make(map[string]bool)
	seenIDs := make(map[string]bool)
	var refs []adapter.SessionRef

	// Fast path: SQLite state_<N>.sqlite threads index (matches upstream codex_index.rs).
	if dbPath, ok := IndexPath(); ok {
		if threads, ok := QueryThreads(dbPath); ok {
			for _, th := range threads {
				if th.Archived || isSubagentSource(th.ThreadSource, th.Source) {
					continue
				}
				if ref, ok := threadToSessionRef(th); ok {
					abs, _ := filepath.Abs(ref.Path)
					seenPaths[abs] = true
					seenIDs[ref.ID] = true
					refs = append(refs, ref)
				}
			}
		}
	}

	// Walk sessions/ and archived_sessions/ for any rollouts not present in the SQLite index.
	dirs := []string{}
	if root, err := SessionsDir(); err == nil {
		dirs = append(dirs, root)
	}
	if archived, err := ArchivedSessionsDir(); err == nil {
		dirs = append(dirs, archived)
	}

	for _, dir := range dirs {
		if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			name := d.Name()
			if !strings.HasPrefix(name, "rollout-") || !strings.HasSuffix(name, ".jsonl") {
				return nil
			}
			abs, _ := filepath.Abs(path)
			if seenPaths[abs] {
				return nil
			}
			if ref, ok := inspectFile(path); ok {
				if !seenIDs[ref.ID] {
					seenPaths[abs] = true
					seenIDs[ref.ID] = true
					refs = append(refs, ref)
				}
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
		return "", errors.New("codex: empty session ID")
	}
	// Fast path: SQLite threads index lookup by ID (includes archived rows).
	if dbPath, ok := IndexPath(); ok {
		if th, ok := QueryThreadByID(dbPath, sessionID); ok {
			if st, err := os.Stat(th.RolloutPath); err == nil && !st.IsDir() {
				return th.RolloutPath, nil
			}
		}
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
	suffix := "-" + sessionID + ".jsonl"
	for _, r := range refs {
		if strings.HasSuffix(filepath.Base(r.Path), suffix) {
			return r.Path, nil
		}
	}
	return "", fmt.Errorf("codex: session %q not found: %w", sessionID, fs.ErrNotExist)
}

func openLimited(path string, maxBytes int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	buf := make([]byte, maxBytes)
	n, err := f.Read(buf)
	if err != nil && n == 0 {
		return nil, err
	}
	return buf[:n], nil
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

	var id, cwd, title, preview string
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
		payload, _ := rec["payload"].(map[string]any)
		switch strVal(rec["type"]) {
		case "session_meta":
			if payload != nil {
				id = strVal(payload["id"])
				cwd = strVal(payload["cwd"])
				title = strVal(payload["title"])
			}
		case "event_msg":
			if preview == "" && payload != nil && strVal(payload["type"]) == "user_message" {
				preview = firstNonEmpty(strVal(payload["message"]), strVal(payload["text"]))
			}
		case "response_item":
			if preview == "" && payload != nil && strVal(payload["type"]) == "message" && strVal(payload["role"]) == "user" {
				preview = extractContentText(payload["content"])
			}
		}
	}
	if id == "" {
		base := strings.TrimSuffix(filepath.Base(path), ".jsonl")
		id = strings.TrimPrefix(base, "rollout-")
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
	seenUserResp := make(map[string]bool)
	seenUserEvent := make(map[string]bool)
	seenAsstResp := make(map[string]bool)
	seenAsstEvent := make(map[string]bool)
	resetUserDedup := func() {
		clear(seenUserResp)
		clear(seenUserEvent)
	}
	resetAsstDedup := func() {
		clear(seenAsstResp)
		clear(seenAsstEvent)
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
		ts := strVal(rec["timestamp"])
		ln := lineNum
		linePtr := &ln
		payload, _ := rec["payload"].(map[string]any)

		switch strVal(rec["type"]) {
		case "session_meta":
			if payload != nil {
				if id := strVal(payload["id"]); id != "" {
					sess.ID = id
				}
				if cwd := strVal(payload["cwd"]); cwd != "" {
					sess.Cwd = cwd
				}
				if m := strVal(payload["model"]); m != "" {
					sess.Model = m
				}
				if t := strVal(payload["title"]); t != "" {
					sess.Title = t
				}
			}

		case "response_item":
			if payload == nil {
				continue
			}
			switch strVal(payload["type"]) {
			case "message":
				role := strVal(payload["role"])
				text := extractContentText(payload["content"])
				if strings.TrimSpace(text) == "" {
					continue
				}
				normText := strings.TrimSpace(text)
				switch role {
				case "user":
					if seenUserEvent[normText] {
						delete(seenUserEvent, normText)
						continue
					}
					seenUserResp[normText] = true
					resetAsstDedup()
					sess.Events = append(sess.Events, adapter.Event{
						Kind:      adapter.EventUserPrompt,
						Text:      text,
						Timestamp: ts,
						Line:      linePtr,
					})
				case "assistant":
					if seenAsstEvent[normText] {
						delete(seenAsstEvent, normText)
						continue
					}
					seenAsstResp[normText] = true
					resetUserDedup()
					sess.Events = append(sess.Events, adapter.Event{
						Kind:      adapter.EventAssistantReply,
						Text:      text,
						Timestamp: ts,
						Line:      linePtr,
					})
				}
			case "function_call", "custom_tool_call":
				resetUserDedup()
				name := firstNonEmpty(strVal(payload["name"]), "unknown")
				if callID := strVal(payload["call_id"]); callID != "" {
					toolNames[callID] = name
				}
				args := firstNonEmpty(strVal(payload["arguments"]), strVal(payload["input"]))
				kind := adapter.EventToolUse
				if strings.EqualFold(name, "apply_patch") {
					kind = adapter.EventFileEdit
				}
				sess.Events = append(sess.Events, adapter.Event{
					Kind:      kind,
					Tool:      name,
					Text:      args,
					Timestamp: ts,
					Line:      linePtr,
				})
			case "function_call_output", "custom_tool_call_output":
				callID := strVal(payload["call_id"])
				toolName := toolNames[callID]
				if toolName == "" {
					toolName = callID
				}
				sess.Events = append(sess.Events, adapter.Event{
					Kind:      adapter.EventToolResult,
					Tool:      toolName,
					Text:      strVal(payload["output"]),
					Timestamp: ts,
					Line:      linePtr,
				})
			}

		case "event_msg":
			if payload == nil {
				continue
			}
			switch strVal(payload["type"]) {
			case "user_message":
				if txt := firstNonEmpty(strVal(payload["message"]), strVal(payload["text"])); txt != "" {
					normText := strings.TrimSpace(txt)
					if seenUserResp[normText] {
						delete(seenUserResp, normText)
						continue
					}
					seenUserEvent[normText] = true
					resetAsstDedup()
					sess.Events = append(sess.Events, adapter.Event{
						Kind:      adapter.EventUserPrompt,
						Text:      txt,
						Timestamp: ts,
						Line:      linePtr,
					})
				}
			case "agent_message":
				if txt := firstNonEmpty(strVal(payload["message"]), strVal(payload["text"])); txt != "" {
					normText := strings.TrimSpace(txt)
					if seenAsstResp[normText] {
						delete(seenAsstResp, normText)
						continue
					}
					seenAsstEvent[normText] = true
					resetUserDedup()
					sess.Events = append(sess.Events, adapter.Event{
						Kind:      adapter.EventAssistantReply,
						Text:      txt,
						Timestamp: ts,
						Line:      linePtr,
					})
				}
			case "function_call":
				resetUserDedup()
				name := firstNonEmpty(strVal(payload["name"]), "unknown")
				if callID := strVal(payload["call_id"]); callID != "" {
					toolNames[callID] = name
				}
				sess.Events = append(sess.Events, adapter.Event{
					Kind:      adapter.EventToolUse,
					Tool:      name,
					Text:      strVal(payload["arguments"]),
					Timestamp: ts,
					Line:      linePtr,
				})
			case "function_call_output":
				callID := strVal(payload["call_id"])
				toolName := toolNames[callID]
				if toolName == "" {
					toolName = callID
				}
				sess.Events = append(sess.Events, adapter.Event{
					Kind:      adapter.EventToolResult,
					Tool:      toolName,
					Text:      strVal(payload["output"]),
					Timestamp: ts,
					Line:      linePtr,
				})
			case "patch_apply_end":
				resetUserDedup()
				sess.Events = append(sess.Events, adapter.Event{
					Kind:      adapter.EventFileEdit,
					Tool:      "apply_patch",
					Text:      strVal(payload["stdout"]),
					Timestamp: ts,
					Line:      linePtr,
				})
			case "context_compacted":
				sess.Events = append(sess.Events, adapter.Event{
					Kind:      adapter.EventCompactFiltered,
					Timestamp: ts,
					Line:      linePtr,
				})
			case "task_complete":
				resetUserDedup()
				resetAsstDedup()
				sess.Events = append(sess.Events, adapter.Event{
					Kind:      adapter.EventTurnEnd,
					Timestamp: ts,
					Line:      linePtr,
				})
			}

		case "compacted":
			var summary string
			if payload != nil {
				summary = firstNonEmpty(strVal(payload["message"]), strVal(payload["summary"]))
			}
			sess.Events = append(sess.Events, adapter.Event{
				Kind:      adapter.EventCompactSummary,
				Text:      summary,
				Timestamp: ts,
				Line:      linePtr,
			})
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("codex: scan transcript: %w", err)
	}
	return sess, nil
}

func (a *Adapter) Render(session *adapter.Session) ([]byte, error) {
	if session == nil {
		return nil, errors.New("codex: nil session")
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

	metaPayload := map[string]any{
		"id":         sessID,
		"timestamp":  now,
		"cwd":        session.Cwd,
		"originator": "agit",
	}
	if session.Model != "" {
		metaPayload["model"] = session.Model
	}
	if session.Title != "" {
		metaPayload["title"] = session.Title
	}
	if err := writeLine(map[string]any{
		"timestamp": now,
		"type":      "session_meta",
		"payload":   metaPayload,
	}); err != nil {
		return nil, err
	}

	type pendingCall struct {
		id   string
		tool string
	}
	var pendingCalls []pendingCall
	popCallID := func(toolName string) string {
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
		var rec map[string]any
		switch ev.Kind {
		case adapter.EventUserPrompt, adapter.EventUserInterjection:
			if ev.Kind == adapter.EventUserPrompt {
				pendingCalls = nil
			}
			rec = map[string]any{
				"timestamp": ts,
				"type":      "response_item",
				"payload": map[string]any{
					"type": "message",
					"role": "user",
					"content": []map[string]any{{
						"type": "input_text",
						"text": ev.Text,
					}},
				},
			}
		case adapter.EventAssistantReply:
			rec = map[string]any{
				"timestamp": ts,
				"type":      "response_item",
				"payload": map[string]any{
					"type": "message",
					"role": "assistant",
					"content": []map[string]any{{
						"type": "output_text",
						"text": ev.Text,
					}},
				},
			}
		case adapter.EventToolUse, adapter.EventFileEdit:
			callID := fmt.Sprintf("call_%06d", i+1)
			toolName := firstNonEmpty(ev.Tool, "unknown")
			pendingCalls = append(pendingCalls, pendingCall{id: callID, tool: toolName})
			rec = map[string]any{
				"timestamp": ts,
				"type":      "response_item",
				"payload": map[string]any{
					"type":      "function_call",
					"name":      toolName,
					"arguments": ev.Text,
					"call_id":   callID,
				},
			}
		case adapter.EventToolResult:
			cid := popCallID(ev.Tool)
			if cid == "" {
				cid = fmt.Sprintf("call_%06d", i+1)
			}
			rec = map[string]any{
				"timestamp": ts,
				"type":      "response_item",
				"payload": map[string]any{
					"type":    "function_call_output",
					"call_id": cid,
					"output":  ev.Text,
				},
			}
		case adapter.EventCompactSummary:
			rec = map[string]any{
				"timestamp": ts,
				"type":      "compacted",
				"payload": map[string]any{
					"message": ev.Text,
				},
			}
		case adapter.EventTurnEnd:
			pendingCalls = nil
			rec = map[string]any{
				"timestamp": ts,
				"type":      "event_msg",
				"payload": map[string]any{
					"type": "task_complete",
				},
			}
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
		return nil, errors.New("codex: empty session and raw")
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

	root, err := SessionsDir()
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	dir := filepath.Join(root, now.Format("2006"), now.Format("01"), now.Format("02"))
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

	outPath := filepath.Join(dir, fmt.Sprintf("rollout-%s-%s.jsonl", now.Format("2006-01-02T15-04-05"), sanitizeFilenameID(id)))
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
	case "token_usage_record":
		return adapter.RecordMetadata
	case "session_meta", "compacted", "response_item", "turn_context", "world_state":
		return adapter.RecordContent
	case "event_msg":
		payload, _ := record["payload"].(map[string]any)
		if payload == nil {
			return adapter.RecordUnknown
		}
		switch strVal(payload["type"]) {
		case "token_count":
			return adapter.RecordMetadata
		case "thread_settings_applied", "task_started", "task_complete", "turn_aborted",
			"item_completed", "user_message", "agent_message", "patch_apply_end",
			"context_compacted", "function_call", "function_call_output":
			return adapter.RecordContent
		default:
			return adapter.RecordUnknown
		}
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

func extractContentText(content any) string {
	switch c := content.(type) {
	case string:
		return c
	case []any:
		var parts []string
		for _, item := range c {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if t := strVal(m["text"]); t != "" {
				parts = append(parts, t)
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
