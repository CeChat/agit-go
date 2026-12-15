// Package extra implements the remaining 8 runtime adapters from agent-git:
// cursor, claude-desktop, hermes, openclaw, workbuddy, doubao-work, trae, and trae-cn.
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
	"unicode/utf8"

	"github.com/CeChat/agit-go/internal/adapter"
	"github.com/google/uuid"
)

type spec struct {
	id          string
	label       string
	aliases     []string
	envHome     string
	relSessions []string
	relSkill    []string
	startCmd    string
	resumeFlag  string
	canLaunch   bool
	canSetup    bool
}

// GenericAdapter implements adapter.Adapter for an extra runtime configured by spec.
type GenericAdapter struct {
	spec spec
}

var _ adapter.Adapter = (*GenericAdapter)(nil)

func newAdapter(s spec) *GenericAdapter {
	return &GenericAdapter{spec: s}
}

func (a *GenericAdapter) ID() string        { return a.spec.id }
func (a *GenericAdapter) Label() string     { return a.spec.label }
func (a *GenericAdapter) Aliases() []string { return append([]string(nil), a.spec.aliases...) }

func (a *GenericAdapter) Capabilities() adapter.Capability {
	return adapter.Capability{
		CanDiscover: true,
		CanParse:    true,
		CanRender:   true,
		CanLaunch:   a.spec.canLaunch,
		CanSetup:    a.spec.canSetup,
	}
}

func (a *GenericAdapter) baseDir() (string, error) {
	if a.spec.envHome != "" {
		if v := strings.TrimSpace(os.Getenv(a.spec.envHome)); v != "" {
			return v, nil
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("%s: resolve home: %w", a.spec.id, err)
	}
	return home, nil
}

func (a *GenericAdapter) sessionsDir() (string, error) {
	base, err := a.baseDir()
	if err != nil {
		return "", err
	}
	if a.spec.envHome != "" && strings.TrimSpace(os.Getenv(a.spec.envHome)) != "" {
		return filepath.Join(base, "sessions"), nil
	}
	parts := append([]string{base}, a.spec.relSessions...)
	return filepath.Join(parts...), nil
}

func (a *GenericAdapter) SkillDir() (string, error) {
	if !a.spec.canSetup || len(a.spec.relSkill) == 0 {
		return "", nil
	}
	base, err := a.baseDir()
	if err != nil {
		return "", err
	}
	if a.spec.envHome != "" && strings.TrimSpace(os.Getenv(a.spec.envHome)) != "" {
		return filepath.Join(base, "skills", "agit"), nil
	}
	parts := append([]string{base}, a.spec.relSkill...)
	return filepath.Join(parts...), nil
}

func (a *GenericAdapter) StartCommand(_ string) string {
	if !a.spec.canLaunch {
		return ""
	}
	return a.spec.startCmd
}

func (a *GenericAdapter) ResumeCommand(sessionID string, _ string, _ string, prompt string) string {
	if !a.spec.canLaunch || sessionID == "" {
		return ""
	}
	cmd := a.spec.startCmd + " " + a.spec.resumeFlag + " " + adapter.ShellQuote(sessionID)
	if prompt != "" {
		cmd += " " + adapter.ShellQuote(prompt)
	}
	return cmd
}

func (a *GenericAdapter) Discover() ([]adapter.SessionRef, error) {
	root, err := a.sessionsDir()
	if err != nil {
		return nil, err
	}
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
		sess, err := a.Parse(raw)
		if err != nil {
			return nil
		}
		id := sess.ID
		if id == "" {
			id = strings.TrimSuffix(strings.TrimSuffix(d.Name(), ".jsonl"), ".json")
		}
		refs = append(refs, adapter.SessionRef{
			ID:        id,
			Runtime:   a.spec.id,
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

func (a *GenericAdapter) Locate(sessionID string) (string, error) {
	if strings.TrimSpace(sessionID) == "" {
		return "", fmt.Errorf("%s: empty session ID", a.spec.id)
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
	return "", fmt.Errorf("%s: session %q not found: %w", a.spec.id, sessionID, fs.ErrNotExist)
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

func (a *GenericAdapter) Parse(raw []byte) (*adapter.Session, error) {
	sess := &adapter.Session{
		Runtime: a.spec.id,
		Events:  []adapter.Event{},
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return sess, nil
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

func (a *GenericAdapter) Render(session *adapter.Session) ([]byte, error) {
	if session == nil {
		return nil, fmt.Errorf("%s: nil session", a.spec.id)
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
		"runtime":   a.spec.id,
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

func (a *GenericAdapter) Install(session *adapter.Session, raw []byte, sourceRuntime string, cwd string) (*adapter.Installed, error) {
	if session == nil && len(raw) == 0 {
		return nil, fmt.Errorf("%s: empty session and raw", a.spec.id)
	}
	if session == nil && sourceRuntime != a.spec.id {
		parsed, err := a.Parse(raw)
		if err != nil {
			return nil, fmt.Errorf("%s: parse raw session: %w", a.spec.id, err)
		}
		if parsed == nil || (parsed.ID == "" && parsed.Title == "" && parsed.Cwd == "" && len(parsed.Events) == 0) {
			return nil, fmt.Errorf("%s: unable to parse raw session", a.spec.id)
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
	dir, err := a.sessionsDir()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	var data []byte
	if sourceRuntime == a.spec.id && len(raw) > 0 {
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
	outPath := filepath.Join(dir, id+".jsonl")
	if err := os.WriteFile(outPath, data, 0o644); err != nil {
		return nil, err
	}
	return &adapter.Installed{
		Runtime:   a.spec.id,
		SessionID: id,
		Path:      outPath,
		Cwd:       targetCwd,
	}, nil
}

func (a *GenericAdapter) RecordClass(record map[string]any) adapter.RecordClass {
	switch strVal(record["type"]) {
	case "status", "metadata", "usage":
		return adapter.RecordMetadata
	case "session", "user", "assistant", "tool_use", "tool_result", "summary", "compaction":
		return adapter.RecordContent
	default:
		return adapter.RecordUnknown
	}
}

// Registrations returns RuntimeRegistrations for all 8 extra runtimes.
func Registrations() []adapter.RuntimeRegistration {
	specs := []spec{
		{
			id:          "cursor",
			label:       "Cursor",
			relSessions: []string{".cursor", "sessions"},
			relSkill:    []string{".cursor", "skills", "agit"},
			canLaunch:   false,
			canSetup:    true,
		},
		{
			id:          "claude-desktop",
			label:       "Claude Desktop",
			aliases:     []string{"claude-app"},
			relSessions: []string{".config", "Claude", "sessions"},
			canLaunch:   false,
			canSetup:    false,
		},
		{
			id:          "hermes",
			label:       "Hermes",
			aliases:     []string{"hermes-agent"},
			envHome:     "HERMES_HOME",
			relSessions: []string{".hermes", "sessions"},
			relSkill:    []string{".hermes", "skills", "agit"},
			startCmd:    "hermes",
			resumeFlag:  "--resume",
			canLaunch:   true,
			canSetup:    true,
		},
		{
			id:          "openclaw",
			label:       "OpenClaw",
			envHome:     "OPENCLAW_HOME",
			relSessions: []string{".openclaw", "sessions"},
			relSkill:    []string{".openclaw", "skills", "agit"},
			startCmd:    "openclaw",
			resumeFlag:  "--session",
			canLaunch:   true,
			canSetup:    true,
		},
		{
			id:          "workbuddy",
			label:       "WorkBuddy",
			aliases:     []string{"workbuddy-ai"},
			envHome:     "WORKBUDDY_HOME",
			relSessions: []string{".workbuddy", "sessions"},
			relSkill:    []string{".workbuddy", "skills", "agit"},
			startCmd:    "workbuddy",
			resumeFlag:  "--resume",
			canLaunch:   true,
			canSetup:    true,
		},
		{
			id:          "doubao-work",
			label:       "Doubao Work",
			aliases:     []string{"doubao"},
			relSessions: []string{".doubao-work", "sessions"},
			canLaunch:   false,
			canSetup:    false,
		},
		{
			id:          "trae",
			label:       "Trae",
			relSessions: []string{".trae", "sessions"},
			canLaunch:   false,
			canSetup:    false,
		},
		{
			id:          "trae-cn",
			label:       "Trae CN",
			relSessions: []string{".trae-cn", "sessions"},
			canLaunch:   false,
			canSetup:    false,
		},
	}

	regs := make([]adapter.RuntimeRegistration, 0, len(specs))
	for _, s := range specs {
		sc := s
		regs = append(regs, adapter.RuntimeRegistration{
			ID:      sc.id,
			Label:   sc.label,
			Aliases: append([]string(nil), sc.aliases...),
			Create:  func() adapter.Adapter { return newAdapter(sc) },
		})
	}
	return regs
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
