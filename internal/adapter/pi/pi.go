// Package pi implements the runtime adapter for Pi (pi-coding-agent).
package pi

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
	RuntimeID      = "pi"
	RuntimeLabel   = "Pi"
	SessionVersion = 3
)

// Adapter implements adapter.Adapter for Pi.
type Adapter struct{}

var _ adapter.Adapter = (*Adapter)(nil)

// New returns a new Pi adapter.
func New() *Adapter { return &Adapter{} }

// Registration returns the RuntimeRegistration for Pi.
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

// AgentDir resolves PI_CODING_AGENT_DIR if set and non-empty, otherwise ~/.pi/agent.
func AgentDir() (string, error) {
	if dir := strings.TrimSpace(os.Getenv("PI_CODING_AGENT_DIR")); dir != "" {
		return dir, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("pi: resolve home: %w", err)
	}
	return filepath.Join(home, ".pi", "agent"), nil
}

// SessionsDir returns <agent_dir>/sessions.
func SessionsDir() (string, error) {
	dir, err := AgentDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "sessions"), nil
}

// CwdSlug encodes a cwd into Pi's --<slug>-- directory segment.
func CwdSlug(cwd string) string {
	trimmed := strings.TrimLeft(cwd, `/\`)
	if trimmed == "" {
		return "default"
	}
	var b strings.Builder
	b.Grow(len(trimmed))
	for _, r := range trimmed {
		switch r {
		case '/', '\\', ':':
			b.WriteByte('-')
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func (a *Adapter) SkillDir() (string, error) {
	dir, err := AgentDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "skills", "agit"), nil
}

func (a *Adapter) StartCommand(_ string) string {
	return "pi"
}

func (a *Adapter) ResumeCommand(sessionID string, sessionPath string, _ string, prompt string) string {
	target := sessionPath
	if target == "" {
		target = sessionID
	}
	if target == "" {
		return ""
	}
	cmd := "pi --session " + adapter.ShellQuote(target)
	if prompt != "" {
		cmd += " " + adapter.ShellQuote(prompt)
	}
	return cmd
}

func (a *Adapter) Discover() ([]adapter.SessionRef, error) {
	var refs []adapter.SessionRef
	seen := make(map[string]struct{})

	addFile := func(path string) {
		abs, err := filepath.Abs(path)
		if err != nil {
			abs = path
		}
		if isUnderOMPHome(abs) {
			return
		}
		if _, ok := seen[abs]; ok {
			return
		}
		ref, ok := inspectFile(abs)
		if !ok {
			return
		}
		seen[abs] = struct{}{}
		refs = append(refs, ref)
	}

	if root, err := SessionsDir(); err == nil {
		if entries, err := os.ReadDir(root); err == nil {
			for _, e := range entries {
				p := filepath.Join(root, e.Name())
				if e.IsDir() {
					if subs, err := os.ReadDir(p); err == nil {
						for _, s := range subs {
							if !s.IsDir() && strings.HasSuffix(s.Name(), ".jsonl") {
								addFile(filepath.Join(p, s.Name()))
							}
						}
					}
				} else if strings.HasSuffix(e.Name(), ".jsonl") {
					addFile(p)
				}
			}
		}
	}

	if moved := strings.TrimSpace(os.Getenv("PI_CODING_AGENT_SESSION_DIR")); moved != "" {
		if entries, err := os.ReadDir(moved); err == nil {
			for _, e := range entries {
				if !e.IsDir() && strings.HasSuffix(e.Name(), ".jsonl") {
					addFile(filepath.Join(moved, e.Name()))
				}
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
		return "", errors.New("pi: empty session ID")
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
	suffix := "_" + sessionID + ".jsonl"
	for _, r := range refs {
		base := filepath.Base(r.Path)
		if base == sessionID+".jsonl" || strings.HasSuffix(base, suffix) {
			return r.Path, nil
		}
	}
	return "", fmt.Errorf("pi: session %q not found: %w", sessionID, fs.ErrNotExist)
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

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	var id, cwd, title, preview string
	var foundHdr bool
	for n := 0; sc.Scan() && n < 40; n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var rec map[string]any
		if json.Unmarshal([]byte(line), &rec) != nil {
			continue
		}
		if isOMPRecordSignature(rec) {
			return adapter.SessionRef{}, false
		}
		switch strVal(rec["type"]) {
		case "session":
			foundHdr = true
			id = strVal(rec["id"])
			cwd = strVal(rec["cwd"])
		case "session_info":
			if t := firstNonEmpty(strVal(rec["name"]), strVal(rec["title"])); t != "" {
				title = t
			}
		case "message":
			if preview == "" {
				if m, ok := rec["message"].(map[string]any); ok && strVal(m["role"]) == "user" {
					preview = extractText(m["content"])
				}
			}
		}
	}
	if !foundHdr {
		return adapter.SessionRef{}, false
	}
	if id == "" {
		base := strings.TrimSuffix(filepath.Base(path), ".jsonl")
		if idx := strings.LastIndex(base, "_"); idx >= 0 {
			id = base[idx+1:]
		} else {
			id = base
		}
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

type node struct {
	lineNum  int
	rec      map[string]any
	id       string
	parentID string
}

func (a *Adapter) Parse(raw []byte) (*adapter.Session, error) {
	sess := &adapter.Session{
		Runtime: RuntimeID,
		Events:  []adapter.Event{},
	}
	var (
		nodes          []node
		byID           = make(map[string]node)
		lastID         string
		explicitLeafID string
	)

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
		switch strVal(rec["type"]) {
		case "session":
			if id := strVal(rec["id"]); id != "" {
				sess.ID = id
			}
			if cwd := strVal(rec["cwd"]); cwd != "" {
				sess.Cwd = cwd
			}
			continue
		case "leaf":
			if lid := firstNonEmpty(strVal(rec["leafId"]), strVal(rec["id"])); lid != "" {
				explicitLeafID = lid
			}
			continue
		case "session_info":
			if t := firstNonEmpty(strVal(rec["name"]), strVal(rec["title"])); t != "" {
				sess.Title = t
			}
		case "model_change":
			if m := firstNonEmpty(strVal(rec["modelId"]), strVal(rec["model"])); m != "" {
				sess.Model = m
			}
		}

		nd := node{
			lineNum:  lineNum,
			rec:      rec,
			id:       strVal(rec["id"]),
			parentID: strVal(rec["parentId"]),
		}
		nodes = append(nodes, nd)
		if nd.id != "" {
			byID[nd.id] = nd
			lastID = nd.id
			// A tree node appended after a leaf pointer supersedes it.
			explicitLeafID = ""
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("pi: scan transcript: %w", err)
	}

	active := nodes
	leafID := explicitLeafID
	if leafID == "" {
		leafID = lastID
	}
	if leafID != "" {
		if _, ok := byID[leafID]; !ok && lastID != "" {
			leafID = lastID
		}
		if _, ok := byID[leafID]; ok {
			var path []node
			seen := make(map[string]bool)
			for curr := leafID; curr != "" && !seen[curr]; {
				seen[curr] = true
				nd, ok := byID[curr]
				if !ok {
					break
				}
				path = append(path, nd)
				curr = nd.parentID
			}
			for i, j := 0, len(path)-1; i < j; i, j = i+1, j-1 {
				path[i], path[j] = path[j], path[i]
			}
			active = path
		}
	}

	for _, nd := range active {
		rec := nd.rec
		ts := strVal(rec["timestamp"])
		ln := nd.lineNum
		linePtr := &ln

		switch strVal(rec["type"]) {
		case "message":
			msg, ok := rec["message"].(map[string]any)
			if !ok {
				continue
			}
			if ts == "" {
				ts = strVal(msg["timestamp"])
			}
			switch strVal(msg["role"]) {
			case "user":
				if txt := extractText(msg["content"]); txt != "" || hasImageBlock(msg["content"]) {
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
				sess.Events = append(sess.Events, parseAssistant(msg["content"], ts, linePtr)...)
			case "toolResult", "tool_result", "tool":
				sess.Events = append(sess.Events, adapter.Event{
					Kind:      adapter.EventToolResult,
					Tool:      firstNonEmpty(strVal(msg["toolName"]), strVal(msg["tool"]), strVal(msg["name"])),
					Text:      extractText(msg["content"]),
					Timestamp: ts,
					Line:      linePtr,
				})
			}
		case "compaction", "branch_summary":
			sess.Events = append(sess.Events, adapter.Event{
				Kind:      adapter.EventCompactSummary,
				Text:      firstNonEmpty(strVal(rec["summary"]), strVal(rec["text"])),
				Timestamp: ts,
				Line:      linePtr,
			})
		case "custom_message":
			sess.Events = append(sess.Events, adapter.Event{
				Kind:      adapter.EventOther,
				Tool:      firstNonEmpty(strVal(rec["customType"]), "custom_message"),
				Text:      extractText(rec["content"]),
				Timestamp: ts,
				Line:      linePtr,
			})
		}
	}

	return sess, nil
}

func parseAssistant(content any, ts string, ln *int) []adapter.Event {
	switch c := content.(type) {
	case string:
		if strings.TrimSpace(c) == "" {
			return nil
		}
		return []adapter.Event{{Kind: adapter.EventAssistantReply, Text: c, Timestamp: ts, Line: ln}}
	case []any:
		var out []adapter.Event
		for _, item := range c {
			b, ok := item.(map[string]any)
			if !ok {
				continue
			}
			switch strVal(b["type"]) {
			case "text":
				if t := strVal(b["text"]); strings.TrimSpace(t) != "" {
					out = append(out, adapter.Event{Kind: adapter.EventAssistantReply, Text: t, Timestamp: ts, Line: ln})
				}
			case "toolCall", "tool_use":
				name := firstNonEmpty(strVal(b["name"]), "unknown")
				args := b["arguments"]
				if args == nil {
					args = b["input"]
				}
				rawArgs, _ := json.Marshal(args)
				kind := adapter.EventToolUse
				if isEditTool(name) {
					kind = adapter.EventFileEdit
				}
				out = append(out, adapter.Event{
					Kind:      kind,
					Tool:      name,
					Text:      string(rawArgs),
					Paths:     extractPaths(args),
					Timestamp: ts,
					Line:      ln,
				})
			}
		}
		return out
	default:
		return nil
	}
}

func (a *Adapter) Render(session *adapter.Session) ([]byte, error) {
	if session == nil {
		return nil, errors.New("pi: nil session")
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
		"version":   SessionVersion,
		"id":        sessID,
		"timestamp": now,
		"cwd":       session.Cwd,
	}); err != nil {
		return nil, err
	}

	var prevID string
	type pendingCall struct {
		id   string
		tool string
	}
	var pendingCalls []pendingCall
	popCallID := func(toolName string) string {
		for i, pc := range pendingCalls {
			if toolName == "" || pc.tool == toolName {
				pendingCalls = append(pendingCalls[:i], pendingCalls[i+1:]...)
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
	nodeIdx := 0
	if session.Title != "" {
		nodeIdx++
		id := fmt.Sprintf("n%06d", nodeIdx)
		if err := writeLine(map[string]any{
			"type":      "session_info",
			"id":        id,
			"parentId":  nullable(prevID),
			"timestamp": now,
			"name":      session.Title,
		}); err != nil {
			return nil, err
		}
		prevID = id
	}

	for _, ev := range session.Events {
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
			nodeIdx++
			id := fmt.Sprintf("n%06d", nodeIdx)
			rec = map[string]any{
				"type":      "message",
				"id":        id,
				"parentId":  nullable(prevID),
				"timestamp": ts,
				"message": map[string]any{
					"role":      "user",
					"content":   []map[string]any{{"type": "text", "text": ev.Text}},
					"timestamp": ts,
				},
			}
			prevID = id
		case adapter.EventAssistantReply:
			nodeIdx++
			id := fmt.Sprintf("n%06d", nodeIdx)
			msg := map[string]any{
				"role":      "assistant",
				"content":   []map[string]any{{"type": "text", "text": ev.Text}},
				"timestamp": ts,
			}
			if session.Model != "" {
				msg["model"] = session.Model
			}
			rec = map[string]any{
				"type":      "message",
				"id":        id,
				"parentId":  nullable(prevID),
				"timestamp": ts,
				"message":   msg,
			}
			prevID = id
		case adapter.EventToolUse, adapter.EventFileEdit:
			nodeIdx++
			id := fmt.Sprintf("n%06d", nodeIdx)
			callID := fmt.Sprintf("call_%06d", nodeIdx)
			toolName := ev.Tool
			if toolName == "" {
				toolName = "unknown"
			}
			pendingCalls = append(pendingCalls, pendingCall{id: callID, tool: toolName})
			var args any = map[string]any{}
			if ev.Text != "" {
				var m map[string]any
				if json.Unmarshal([]byte(ev.Text), &m) == nil && m != nil {
					args = m
				} else {
					args = map[string]any{"input": ev.Text}
				}
			}
			rec = map[string]any{
				"type":      "message",
				"id":        id,
				"parentId":  nullable(prevID),
				"timestamp": ts,
				"message": map[string]any{
					"role": "assistant",
					"content": []map[string]any{{
						"type":      "toolCall",
						"id":        callID,
						"name":      toolName,
						"arguments": args,
					}},
					"timestamp": ts,
				},
			}
			prevID = id
		case adapter.EventToolResult:
			nodeIdx++
			id := fmt.Sprintf("n%06d", nodeIdx)
			callID := popCallID(ev.Tool)
			if callID == "" {
				callID = fmt.Sprintf("call_%06d", nodeIdx)
			}
			rec = map[string]any{
				"type":      "message",
				"id":        id,
				"parentId":  nullable(prevID),
				"timestamp": ts,
				"message": map[string]any{
					"role":       "toolResult",
					"toolCallId": callID,
					"toolName":   firstNonEmpty(ev.Tool, "unknown"),
					"content":    []map[string]any{{"type": "text", "text": ev.Text}},
					"timestamp":  ts,
				},
			}
			prevID = id
		case adapter.EventCompactSummary, adapter.EventCompactFiltered:
			nodeIdx++
			id := fmt.Sprintf("n%06d", nodeIdx)
			rec = map[string]any{
				"type":      "compaction",
				"id":        id,
				"parentId":  nullable(prevID),
				"timestamp": ts,
				"summary":   ev.Text,
			}
			prevID = id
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
		return nil, errors.New("pi: empty session and raw")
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
	dir := filepath.Join(root, "--"+CwdSlug(targetCwd)+"--")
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

	ts := time.Now().UTC().Format("2006-01-02T15-04-05-000Z")
	outPath := filepath.Join(dir, fmt.Sprintf("%s_%s.jsonl", ts, sanitizeFilenameID(id)))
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
	case "thinking_level_change", "model_change", "usage", "label", "session_info", "leaf", "context_edit":
		return adapter.RecordMetadata
	case "session", "message", "compaction", "branch_summary", "custom", "custom_message":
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
	for _, k := range []string{"path", "file_path", "filePath"} {
		if p := strVal(m[k]); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func isEditTool(name string) bool {
	switch strings.ToLower(name) {
	case "edit", "write", "multiedit", "write_file", "edit_file", "apply_patch":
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

// isOMPRecordSignature reports whether a JSONL record carries an OMP-exclusive
// signature so Pi does not claim OMP transcripts inside shared PI_CODING_AGENT_*
// directories.
func isOMPRecordSignature(rec map[string]any) bool {
	if rec == nil {
		return false
	}
	if _, ok := rec["activeLeafId"]; ok {
		return true
	}
	switch strVal(rec["type"]) {
	case "title", "title_change", "session_init", "service_tier_change",
		"model_usage", "model_preset", "sampling_change", "mode_change",
		"reset_boundary", "ttsr_injection", "credential_pin":
		return true
	case "session":
		if strVal(rec["forkTrigger"]) != "" {
			return true
		}
		if hasOMPRuntimeField(rec["runtime"]) {
			return true
		}
	case "message":
		if msg, ok := rec["message"].(map[string]any); ok {
			switch strVal(msg["role"]) {
			case "bashExecution", "pythonExecution", "hookMessage",
				"fileMention", "branchSummary", "compactionSummary":
				return true
			}
		}
	}
	return false
}

func hasOMPRuntimeField(v any) bool {
	switch rt := v.(type) {
	case string:
		low := strings.ToLower(strings.TrimSpace(rt))
		return strings.Contains(low, "omp") || strings.Contains(low, "oh-my-pi")
	case map[string]any:
		name := strings.ToLower(strings.TrimSpace(firstNonEmpty(strVal(rt["name"]), strVal(rt["id"]))))
		if name != "" {
			return strings.Contains(name, "omp") || strings.Contains(name, "oh-my-pi")
		}
		return strings.TrimSpace(strVal(rt["version"])) != ""
	default:
		return false
	}
}

func isUnderOMPHome(path string) bool {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return false
	}
	ompHome := filepath.Clean(filepath.Join(home, ".omp"))
	if resolved, err := filepath.EvalSymlinks(ompHome); err == nil {
		ompHome = filepath.Clean(resolved)
	}
	target := filepath.Clean(path)
	if resolved, err := filepath.EvalSymlinks(target); err == nil {
		target = filepath.Clean(resolved)
	}
	rel, err := filepath.Rel(ompHome, target)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel))
}
