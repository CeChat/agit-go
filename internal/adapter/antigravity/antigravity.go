// Package antigravity implements runtime adapters for Antigravity CLI and Antigravity IDE.
package antigravity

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
	CLIID    = "antigravity-cli"
	CLILabel = "Antigravity CLI"
	IDEID    = "antigravity-ide"
	IDELabel = "Antigravity IDE"
)

// CLIAdapter implements adapter.Adapter for Antigravity CLI (`agy`).
type CLIAdapter struct{}

// IDEAdapter implements adapter.Adapter for Antigravity IDE.
type IDEAdapter struct{}

var (
	_ adapter.Adapter = (*CLIAdapter)(nil)
	_ adapter.Adapter = (*IDEAdapter)(nil)
)

func NewCLI() *CLIAdapter { return &CLIAdapter{} }
func NewIDE() *IDEAdapter { return &IDEAdapter{} }

// CLIRegistration returns the RuntimeRegistration for Antigravity CLI.
func CLIRegistration() adapter.RuntimeRegistration {
	return adapter.RuntimeRegistration{
		ID:      CLIID,
		Label:   CLILabel,
		Aliases: []string{"agy"},
		Create:  func() adapter.Adapter { return NewCLI() },
	}
}

// IDERegistration returns the RuntimeRegistration for Antigravity IDE.
func IDERegistration() adapter.RuntimeRegistration {
	return adapter.RuntimeRegistration{
		ID:      IDEID,
		Label:   IDELabel,
		Aliases: []string{"antigravity", "antigravity-app"},
		Create:  func() adapter.Adapter { return NewIDE() },
	}
}

// --- CLIAdapter ---

func (a *CLIAdapter) ID() string        { return CLIID }
func (a *CLIAdapter) Label() string     { return CLILabel }
func (a *CLIAdapter) Aliases() []string { return []string{"agy"} }

func (a *CLIAdapter) Capabilities() adapter.Capability {
	return adapter.Capability{
		CanDiscover: true,
		CanParse:    true,
		CanRender:   true,
		CanLaunch:   true,
		CanSetup:    true,
	}
}

func (a *CLIAdapter) SkillDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".gemini", "antigravity-cli", "skills", "agit"), nil
}

func (a *CLIAdapter) StartCommand(_ string) string { return "agy" }

func (a *CLIAdapter) ResumeCommand(sessionID string, _ string, _ string, prompt string) string {
	if sessionID == "" {
		return ""
	}
	cmd := "agy --resume " + adapter.ShellQuote(sessionID)
	if prompt != "" {
		cmd += " " + adapter.ShellQuote(prompt)
	}
	return cmd
}

func (a *CLIAdapter) sessionsDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".gemini", "antigravity-cli", "sessions"), nil
}

func (a *CLIAdapter) Discover() ([]adapter.SessionRef, error) {
	var refs []adapter.SessionRef
	seen := make(map[string]bool)
	if root, err := CLIRoot(); err == nil {
		for _, r := range discoverBrainRoot(root, CLIID, true) {
			seen[r.ID] = true
			refs = append(refs, r)
		}
	}
	if dir, err := a.sessionsDir(); err == nil {
		if legacy, err := discoverDir(dir, CLIID); err == nil {
			for _, r := range legacy {
				if !seen[r.ID] {
					seen[r.ID] = true
					refs = append(refs, r)
				}
			}
		}
	}
	sort.Slice(refs, func(i, j int) bool {
		return refs[i].UpdatedAt > refs[j].UpdatedAt
	})
	return refs, nil
}

func (a *CLIAdapter) Locate(sessionID string) (string, error) {
	if strings.TrimSpace(sessionID) == "" {
		return "", fmt.Errorf("%s: empty session ID", CLIID)
	}
	if root, err := CLIRoot(); err == nil {
		if tpath, ok := TranscriptPathIn(root, sessionID); ok && CheckedFileIn(root, tpath) {
			return tpath, nil
		}
	}
	return locateIn(a, CLIID, sessionID)
}

func (a *CLIAdapter) Parse(raw []byte) (*adapter.Session, error) {
	return parseTranscript(CLIID, raw)
}

func (a *CLIAdapter) Render(session *adapter.Session) ([]byte, error) {
	return renderTranscript(CLIID, session)
}

func (a *CLIAdapter) Install(session *adapter.Session, raw []byte, sourceRuntime string, cwd string) (*adapter.Installed, error) {
	dir, err := a.sessionsDir()
	if err != nil {
		return nil, err
	}
	return installTo(dir, CLIID, session, raw, sourceRuntime, cwd, a.Render)
}

func (a *CLIAdapter) RecordClass(record map[string]any) adapter.RecordClass {
	return classifyRecord(record)
}

// --- IDEAdapter ---

func (a *IDEAdapter) ID() string        { return IDEID }
func (a *IDEAdapter) Label() string     { return IDELabel }
func (a *IDEAdapter) Aliases() []string { return []string{"antigravity", "antigravity-app"} }

func (a *IDEAdapter) Capabilities() adapter.Capability {
	return adapter.Capability{
		CanDiscover: true,
		CanParse:    true,
		CanRender:   true,
		CanLaunch:   false,
		CanSetup:    true,
	}
}

func (a *IDEAdapter) SkillDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".gemini", "config", "skills", "agit"), nil
}

func (a *IDEAdapter) StartCommand(_ string) string                                { return "" }
func (a *IDEAdapter) ResumeCommand(_ string, _ string, _ string, _ string) string { return "" }

func (a *IDEAdapter) sessionsDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".gemini", "antigravity", "conversations"), nil
}

func (a *IDEAdapter) Discover() ([]adapter.SessionRef, error) {
	var refs []adapter.SessionRef
	seenPaths := make(map[string]bool)
	if roots, err := IDERoots(); err == nil {
		for _, root := range roots {
			for _, r := range discoverBrainRoot(root, IDEID, true) {
				if !seenPaths[r.Path] {
					seenPaths[r.Path] = true
					refs = append(refs, r)
				}
			}
		}
	}
	if dir, err := a.sessionsDir(); err == nil {
		if legacy, err := discoverDir(dir, IDEID); err == nil {
			for _, r := range legacy {
				if !seenPaths[r.Path] {
					seenPaths[r.Path] = true
					refs = append(refs, r)
				}
			}
		}
	}
	sort.Slice(refs, func(i, j int) bool {
		return refs[i].UpdatedAt > refs[j].UpdatedAt
	})
	return refs, nil
}

func (a *IDEAdapter) Locate(sessionID string) (string, error) {
	if strings.TrimSpace(sessionID) == "" {
		return "", fmt.Errorf("%s: empty session ID", IDEID)
	}
	if path, err := locateIDEBrainFailClosed(sessionID); err != nil {
		return "", err
	} else if path != "" {
		return path, nil
	}
	return locateIn(a, IDEID, sessionID)
}

func (a *IDEAdapter) Parse(raw []byte) (*adapter.Session, error) {
	return parseTranscript(IDEID, raw)
}

func (a *IDEAdapter) Render(session *adapter.Session) ([]byte, error) {
	return renderTranscript(IDEID, session)
}

func (a *IDEAdapter) Install(session *adapter.Session, raw []byte, sourceRuntime string, cwd string) (*adapter.Installed, error) {
	dir, err := a.sessionsDir()
	if err != nil {
		return nil, err
	}
	return installTo(dir, IDEID, session, raw, sourceRuntime, cwd, a.Render)
}

func (a *IDEAdapter) RecordClass(record map[string]any) adapter.RecordClass {
	return classifyRecord(record)
}

// --- shared helpers ---

func discoverDir(root, runtimeID string) ([]adapter.SessionRef, error) {
	if _, err := os.Stat(root); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	var refs []adapter.SessionRef
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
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
		sess, err := parseTranscript(runtimeID, raw)
		if err != nil {
			return nil
		}
		id := sess.ID
		if id == "" {
			id = strings.TrimSuffix(strings.TrimSuffix(d.Name(), ".jsonl"), ".json")
		}
		refs = append(refs, adapter.SessionRef{
			ID:        id,
			Runtime:   runtimeID,
			Path:      path,
			Cwd:       sess.Cwd,
			Title:     sess.Title,
			Preview:   truncateRunes(sess.Gist(120), 120),
			UpdatedAt: info.ModTime().UTC().Format(time.RFC3339),
			SizeBytes: info.Size(),
		})
		return nil
	})
	sort.Slice(refs, func(i, j int) bool {
		return refs[i].UpdatedAt > refs[j].UpdatedAt
	})
	return refs, nil
}

func locateIn(a adapter.Adapter, runtimeID, sessionID string) (string, error) {
	if strings.TrimSpace(sessionID) == "" {
		return "", fmt.Errorf("%s: empty session ID", runtimeID)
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
	return "", fmt.Errorf("%s: session %q not found: %w", runtimeID, sessionID, fs.ErrNotExist)
}

func applyRecord(sess *adapter.Session, rec map[string]any, lineNum int) {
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
	var ln *int
	if lineNum > 0 {
		v := lineNum
		ln = &v
	}
	role := firstNonEmpty(strVal(rec["role"]), strVal(rec["type"]), strVal(rec["kind"]))
	txt := firstNonEmpty(strVal(rec["text"]), strVal(rec["content"]))

	switch role {
	case "user", "user_prompt":
		if txt != "" {
			sess.Events = append(sess.Events, adapter.Event{Kind: adapter.EventUserPrompt, Text: txt, Timestamp: ts, Line: ln})
		}
	case "assistant", "model", "agent", "assistant_reply":
		if txt != "" {
			sess.Events = append(sess.Events, adapter.Event{Kind: adapter.EventAssistantReply, Text: txt, Timestamp: ts, Line: ln})
		}
	case "tool_use", "tool_call":
		sess.Events = append(sess.Events, adapter.Event{Kind: adapter.EventToolUse, Tool: strVal(rec["tool"]), Text: txt, Timestamp: ts, Line: ln})
	case "tool_result":
		sess.Events = append(sess.Events, adapter.Event{Kind: adapter.EventToolResult, Tool: strVal(rec["tool"]), Text: txt, Timestamp: ts, Line: ln})
	case "summary", "compaction", "compact_summary":
		sess.Events = append(sess.Events, adapter.Event{Kind: adapter.EventCompactSummary, Text: firstNonEmpty(strVal(rec["summary"]), txt), Timestamp: ts, Line: ln})
	}
}

func parseTranscript(runtimeID string, raw []byte) (*adapter.Session, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return &adapter.Session{Runtime: runtimeID, Events: []adapter.Event{}}, nil
	}
	if stepSess, ok, err := ParseSteps(runtimeID, trimmed); err != nil {
		return nil, err
	} else if ok {
		return stepSess, nil
	}
	sess := &adapter.Session{
		Runtime: runtimeID,
		Events:  []adapter.Event{},
	}
	if trimmed[0] == '[' {
		var arr []map[string]any
		if json.Unmarshal(trimmed, &arr) == nil {
			for i, rec := range arr {
				applyRecord(sess, rec, i+1)
			}
			return sess, nil
		}
	} else if trimmed[0] == '{' {
		var doc map[string]any
		if json.Unmarshal(trimmed, &doc) == nil {
			applyRecord(sess, doc, 1)
			for _, key := range []string{"messages", "events", "records", "turns", "history"} {
				if rawList, ok := doc[key].([]any); ok {
					for i, item := range rawList {
						if rec, ok := item.(map[string]any); ok {
							applyRecord(sess, rec, i+1)
						}
					}
					break
				}
			}
			return sess, nil
		}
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
		applyRecord(sess, rec, lineNum)
	}
	return sess, sc.Err()
}

func renderTranscript(runtimeID string, session *adapter.Session) ([]byte, error) {
	if session == nil {
		return nil, fmt.Errorf("%s: nil session", runtimeID)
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
		"id":        sessID,
		"cwd":       session.Cwd,
		"title":     session.Title,
		"timestamp": now,
	}); err != nil {
		return nil, err
	}
	for _, ev := range session.Events {
		ts := ev.Timestamp
		if ts == "" {
			ts = now
		}
		switch ev.Kind {
		case adapter.EventUserPrompt, adapter.EventUserInterjection:
			if err := writeLine(map[string]any{"type": "user", "text": ev.Text, "timestamp": ts}); err != nil {
				return nil, err
			}
		case adapter.EventAssistantReply:
			if err := writeLine(map[string]any{"type": "assistant", "text": ev.Text, "timestamp": ts}); err != nil {
				return nil, err
			}
		case adapter.EventToolUse, adapter.EventFileEdit:
			if err := writeLine(map[string]any{"type": "tool_use", "tool": ev.Tool, "text": ev.Text, "timestamp": ts}); err != nil {
				return nil, err
			}
		case adapter.EventToolResult:
			if err := writeLine(map[string]any{"type": "tool_result", "tool": ev.Tool, "text": ev.Text, "timestamp": ts}); err != nil {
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

func installTo(dir, runtimeID string, session *adapter.Session, raw []byte, sourceRuntime, cwd string, render func(*adapter.Session) ([]byte, error)) (*adapter.Installed, error) {
	if session == nil && len(raw) == 0 {
		return nil, fmt.Errorf("%s: empty session and raw", runtimeID)
	}
	if session == nil && sourceRuntime != runtimeID {
		parsed, err := parseTranscript(runtimeID, raw)
		if err != nil {
			return nil, fmt.Errorf("%s: parse raw session: %w", runtimeID, err)
		}
		if parsed == nil || (parsed.ID == "" && parsed.Title == "" && parsed.Cwd == "" && len(parsed.Events) == 0) {
			return nil, fmt.Errorf("%s: unable to parse raw session", runtimeID)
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
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	var data []byte
	var err error
	if sourceRuntime == runtimeID && len(raw) > 0 {
		data = raw
	} else {
		cloned := *session
		cloned.ID = id
		if cloned.Cwd == "" {
			cloned.Cwd = targetCwd
		}
		data, err = render(&cloned)
		if err != nil {
			return nil, err
		}
	}
	outPath := filepath.Join(dir, id+".jsonl")
	if err := os.WriteFile(outPath, data, 0o600); err != nil {
		return nil, err
	}
	return &adapter.Installed{
		Runtime:   runtimeID,
		SessionID: id,
		Path:      outPath,
		Cwd:       targetCwd,
	}, nil
}

func classifyRecord(record map[string]any) adapter.RecordClass {
	if IsNativeStep(record) {
		if strVal(record["status"]) != "DONE" {
			return adapter.RecordMetadata
		}
		switch strVal(record["type"]) {
		case "USER_INPUT", "PLANNER_RESPONSE", "GENERIC":
			return adapter.RecordContent
		default:
			return adapter.RecordMetadata
		}
	}
	switch strVal(record["type"]) {
	case "status", "metadata", "usage":
		return adapter.RecordMetadata
	case "session", "user", "assistant", "model", "tool_use", "tool_result", "summary", "compaction":
		return adapter.RecordContent
	default:
		return adapter.RecordUnknown
	}
}

func sanitizeSessionID(id string) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(id))
	for _, r := range id {
		switch {
		case r == '/' || r == '\\' || r == '\x00':
			b.WriteByte('_')
		case r < 0x20 || r == 0x7f:
			continue
		default:
			b.WriteRune(r)
		}
	}
	clean := b.String()
	for strings.Contains(clean, "..") {
		clean = strings.ReplaceAll(clean, "..", "_")
	}
	clean = strings.Trim(clean, ". ")
	return clean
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
	if max <= 1 {
		return string(r[:max])
	}
	return string(r[:max-1]) + "…"
}
