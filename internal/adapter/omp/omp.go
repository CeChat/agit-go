// Package omp implements the first-class runtime adapter for OMP (oh-my-pi).
package omp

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
	// RuntimeID is the canonical identifier for OMP (oh-my-pi).
	RuntimeID = "omp"
	// RuntimeLabel is the human-readable display name.
	RuntimeLabel = "OMP (oh-my-pi)"
	// SessionVersion is the OMP/Pi JSONL session format version.
	SessionVersion = 3
	// TitleSlotBytes is the fixed-width byte length (including trailing '\n')
	// of the modern OMP title header slot.
	TitleSlotBytes = 256
)

// Adapter implements adapter.Adapter for OMP (oh-my-pi).
type Adapter struct{}

var _ adapter.Adapter = (*Adapter)(nil)

// New returns a new OMP adapter instance.
func New() *Adapter {
	return &Adapter{}
}

// Registration returns the RuntimeRegistration for OMP.
func Registration() adapter.RuntimeRegistration {
	return adapter.RuntimeRegistration{
		ID:      RuntimeID,
		Label:   RuntimeLabel,
		Aliases: []string{"oh-my-pi"},
		Create:  func() adapter.Adapter { return New() },
	}
}

func (a *Adapter) ID() string        { return RuntimeID }
func (a *Adapter) Label() string     { return RuntimeLabel }
func (a *Adapter) Aliases() []string { return []string{"oh-my-pi"} }

func (a *Adapter) Capabilities() adapter.Capability {
	return adapter.Capability{
		CanDiscover: true,
		CanParse:    true,
		CanRender:   true,
		CanLaunch:   true,
		CanSetup:    true,
	}
}

// AgentDir resolves the active OMP agent directory:
//  1. OMP_PROFILE (if set and != "default") -> ~/.omp/profiles/<profile>/agent
//  2. Else if PI_CODING_AGENT_DIR is set and non-empty -> $PI_CODING_AGENT_DIR
//  3. Else -> ~/.omp/agent
func AgentDir() (string, error) {
	if profile := strings.TrimSpace(os.Getenv("OMP_PROFILE")); profile != "" && profile != "default" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("resolve user home for OMP_PROFILE: %w", err)
		}
		return filepath.Join(home, ".omp", "profiles", profile, "agent"), nil
	}
	if dir := strings.TrimSpace(os.Getenv("PI_CODING_AGENT_DIR")); dir != "" {
		return filepath.Clean(dir), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve user home: %w", err)
	}
	return filepath.Join(home, ".omp", "agent"), nil
}

// SessionsDir returns the default OMP sessions directory (<agent_dir>/sessions).
func SessionsDir() (string, error) {
	dir, err := AgentDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "sessions"), nil
}

// FlatSessionDirs returns optional flat session directories configured via
// OMP_SESSION_DIR or PI_CODING_AGENT_SESSION_DIR.
func FlatSessionDirs() []string {
	var dirs []string
	seen := make(map[string]struct{})
	for _, key := range []string{"OMP_SESSION_DIR", "PI_CODING_AGENT_SESSION_DIR"} {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			cleaned := filepath.Clean(v)
			if _, ok := seen[cleaned]; !ok {
				seen[cleaned] = struct{}{}
				dirs = append(dirs, cleaned)
			}
		}
	}
	return dirs
}

// CwdSlug encodes a working directory path into an OMP/Pi session folder slug.
// Leading '/' or '\' are trimmed, and '/', '\', ':' are replaced with '-'.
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

// ProjectDir returns the per-cwd session directory: <sessions_dir>/--<cwd-slug>--.
func ProjectDir(cwd string) (string, error) {
	root, err := SessionsDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "--"+CwdSlug(cwd)+"--"), nil
}

// SkillDir returns <agent_dir>/skills/agit.
func (a *Adapter) SkillDir() (string, error) {
	dir, err := AgentDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "skills", "agit"), nil
}

func (a *Adapter) StartCommand(_ string) string {
	return "omp"
}

func (a *Adapter) ResumeCommand(sessionID string, sessionPath string, _ string, prompt string) string {
	target := sessionPath
	if target == "" {
		target = sessionID
	}
	if target == "" {
		return ""
	}
	cmd := "omp --session " + adapter.ShellQuote(target)
	if prompt != "" {
		cmd += " " + adapter.ShellQuote(prompt)
	}
	return cmd
}

// ExtensionScript returns an OMP extension/hook JS/MJS script that calls
// `agit hooks stop --runtime omp --session <id> --path <file>` on turn completion.
func ExtensionScript() string {
	return `// agit hook extension for OMP (oh-my-pi)
import { spawn } from "node:child_process";

function notifyAgitStop(ctx) {
  const env = { ...process.env };
  const sessionId =
    ctx?.sessionId ??
    ctx?.sessionManager?.getSessionId?.() ??
    ctx?.session?.id ??
    "";
  const sessionPath =
    ctx?.sessionPath ??
    ctx?.sessionFile ??
    ctx?.sessionManager?.getSessionFile?.() ??
    ctx?.session?.path ??
    "";
  const cwd = ctx?.cwd ?? "";

  const args = ["hooks", "stop", "--runtime", "omp"];
  if (sessionId) {
    args.push("--session", String(sessionId));
    env.AGIT_SESSION_ID = String(sessionId);
  }
  if (sessionPath) {
    args.push("--path", String(sessionPath));
    env.AGIT_SESSION_PATH = String(sessionPath);
  }
  if (cwd) {
    env.AGIT_CWD = String(cwd);
  }

  try {
    const child = spawn("agit", args, {
      stdio: "ignore",
      detached: true,
      env,
    });
    child.on("error", () => {
      // Missing agit binary or spawn failure: ignore so OMP never crashes.
    });
    child.unref();
  } catch {
    // Best-effort hook notification; never block OMP turn completion.
  }
}

export default function agitExtension(api) {
  if (api && typeof api.on === "function") {
    api.on("agent_end", (event, ctx) => notifyAgitStop(ctx || event));
    api.on("turn_end", (event, ctx) => notifyAgitStop(ctx || event));
  }
}
`
}

// Discover lists OMP sessions on disk without parsing full transcripts.
func (a *Adapter) Discover() ([]adapter.SessionRef, error) {
	var refs []adapter.SessionRef
	seenPath := make(map[string]struct{})

	addFile := func(path string) {
		abs, err := filepath.Abs(path)
		if err != nil {
			abs = path
		}
		if _, ok := seenPath[abs]; ok {
			return
		}
		ref, ok := inspectSessionFile(abs)
		if !ok {
			return
		}
		seenPath[abs] = struct{}{}
		refs = append(refs, ref)
	}

	if root, err := SessionsDir(); err == nil {
		if info, statErr := os.Stat(root); statErr == nil && info.IsDir() {
			entries, readErr := os.ReadDir(root)
			if readErr == nil {
				for _, entry := range entries {
					p := filepath.Join(root, entry.Name())
					if entry.IsDir() {
						subEntries, err := os.ReadDir(p)
						if err != nil {
							continue
						}
						for _, sub := range subEntries {
							if !sub.IsDir() && strings.HasSuffix(sub.Name(), ".jsonl") {
								addFile(filepath.Join(p, sub.Name()))
							}
						}
					} else if strings.HasSuffix(entry.Name(), ".jsonl") {
						addFile(p)
					}
				}
			}
		}
	}

	for _, flatDir := range FlatSessionDirs() {
		entries, err := os.ReadDir(flatDir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".jsonl") {
				addFile(filepath.Join(flatDir, entry.Name()))
			}
		}
	}

	sort.Slice(refs, func(i, j int) bool {
		return refs[i].UpdatedAt > refs[j].UpdatedAt
	})
	return refs, nil
}

// Locate finds the native transcript file for a given session ID.
func (a *Adapter) Locate(sessionID string) (string, error) {
	if strings.TrimSpace(sessionID) == "" {
		return "", errors.New("omp: empty session ID")
	}
	refs, err := a.Discover()
	if err != nil {
		return "", err
	}
	for _, ref := range refs {
		if ref.ID == sessionID {
			return ref.Path, nil
		}
	}
	// Fallback: check filename suffix _<id>.jsonl or <id>.jsonl
	suffixUnderscore := "_" + sessionID + ".jsonl"
	exactName := sessionID + ".jsonl"
	for _, ref := range refs {
		base := filepath.Base(ref.Path)
		if base == exactName || strings.HasSuffix(base, suffixUnderscore) {
			return ref.Path, nil
		}
	}
	return "", fmt.Errorf("omp: session %q not found: %w", sessionID, fs.ErrNotExist)
}

func inspectSessionFile(path string) (adapter.SessionRef, bool) {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return adapter.SessionRef{}, false
	}
	f, err := os.Open(path)
	if err != nil {
		return adapter.SessionRef{}, false
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)

	var (
		title      string
		sessionID  string
		cwd        string
		preview    string
		foundHdr   bool
		linesRead  int
	)

	for scanner.Scan() && linesRead < 40 {
		linesRead++
		line := trimJSONLine(scanner.Text())
		if line == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			continue
		}
		recType := strVal(rec["type"])
		switch recType {
		case "title":
			if t := strVal(rec["title"]); t != "" {
				title = t
			}
		case "session":
			foundHdr = true
			if id := strVal(rec["id"]); id != "" {
				sessionID = id
			}
			if c := strVal(rec["cwd"]); c != "" {
				cwd = c
			}
			if t := strVal(rec["title"]); t != "" && title == "" {
				title = t
			}
		case "session_info":
			if t := firstNonEmpty(strVal(rec["name"]), strVal(rec["title"])); t != "" {
				title = t
			}
		case "message":
			if preview == "" {
				if msg, ok := rec["message"].(map[string]any); ok && strVal(msg["role"]) == "user" {
					preview = extractMessageText(msg["content"])
				}
			}
		}
		if foundHdr && preview != "" && title != "" {
			break
		}
	}

	if !foundHdr {
		return adapter.SessionRef{}, false
	}
	if sessionID == "" {
		sessionID = sessionIDFromFilename(path)
	}
	if preview != "" {
		preview = truncateRunes(preview, 120)
	}
	return adapter.SessionRef{
		ID:        sessionID,
		Runtime:   RuntimeID,
		Path:      path,
		Cwd:       cwd,
		Title:     title,
		Preview:   preview,
		UpdatedAt: info.ModTime().UTC().Format(time.RFC3339),
		SizeBytes: info.Size(),
	}, true
}

func sessionIDFromFilename(path string) string {
	base := strings.TrimSuffix(filepath.Base(path), ".jsonl")
	if idx := strings.LastIndex(base, "_"); idx >= 0 && idx+1 < len(base) {
		return base[idx+1:]
	}
	return base
}

type rawEntry struct {
	lineNum  int
	rec      map[string]any
	recType  string
	id       string
	parentID string
}

// Parse parses raw OMP JSONL transcript bytes into the unified Session IR.
// Supports both modern files (256-byte title slot + session header) and legacy
// files starting directly with the session header, and reconstructs the active
// branch by walking the id/parentId tree from root to leaf.
func (a *Adapter) Parse(raw []byte) (*adapter.Session, error) {
	sess := &adapter.Session{
		Runtime: RuntimeID,
		Events:  []adapter.Event{},
	}

	var (
		entries        []rawEntry
		treeNodes      = make(map[string]rawEntry)
		lastTreeID     string
		explicitLeafID string
	)

	scanner := bufio.NewScanner(bytes.NewReader(raw))
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)

	lineNum := 0
	for scanner.Scan() {
		lineNum++
		trimmed := trimJSONLine(scanner.Text())
		if trimmed == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(trimmed), &rec); err != nil {
			continue
		}
		recType := strVal(rec["type"])
		switch recType {
		case "title":
			if t := strVal(rec["title"]); t != "" {
				sess.Title = t
			}
			continue
		case "session":
			if id := strVal(rec["id"]); id != "" {
				sess.ID = id
			}
			if cwd := strVal(rec["cwd"]); cwd != "" {
				sess.Cwd = cwd
			}
			if t := strVal(rec["title"]); t != "" && sess.Title == "" {
				sess.Title = t
			}
			continue
		case "leaf":
			if lid := firstNonEmpty(strVal(rec["leafId"]), strVal(rec["id"])); lid != "" {
				explicitLeafID = lid
			}
			continue
		}

		e := rawEntry{
			lineNum:  lineNum,
			rec:      rec,
			recType:  recType,
			id:       strVal(rec["id"]),
			parentID: strVal(rec["parentId"]),
		}
		entries = append(entries, e)
		if e.id != "" {
			treeNodes[e.id] = e
			lastTreeID = e.id
			// A tree entry appended after a leaf pointer supersedes it.
			explicitLeafID = ""
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("omp: scan transcript: %w", err)
	}

	// Reconstruct active branch if tree IDs are present.
	active := entries
	leafID := explicitLeafID
	if leafID == "" {
		leafID = lastTreeID
	}
	if leafID != "" && len(treeNodes) > 0 {
		if _, exists := treeNodes[leafID]; exists {
			var branch []rawEntry
			visited := make(map[string]bool)
			curr := leafID
			for curr != "" && !visited[curr] {
				visited[curr] = true
				node, ok := treeNodes[curr]
				if !ok {
					break
				}
				branch = append(branch, node)
				curr = node.parentID
			}
			// Reverse to root-to-leaf order.
			for i, j := 0, len(branch)-1; i < j; i, j = i+1, j-1 {
				branch[i], branch[j] = branch[j], branch[i]
			}
			// Also include any non-tree entries (like session_init without id) in line order.
			inBranch := make(map[int]bool, len(branch))
			for _, b := range branch {
				inBranch[b.lineNum] = true
			}
			var merged []rawEntry
			for _, e := range entries {
				if inBranch[e.lineNum] || e.id == "" {
					merged = append(merged, e)
				}
			}
			active = merged
		}
	}

	calls := make(map[string]toolCallMeta)
	for _, e := range active {
		events := parseRecord(e.rec, e.lineNum, sess, calls)
		sess.Events = append(sess.Events, events...)
	}

	return sess, nil
}

type toolCallMeta struct {
	name  string
	paths []string
}

func parseRecord(rec map[string]any, lineNum int, sess *adapter.Session, calls map[string]toolCallMeta) []adapter.Event {
	recType := strVal(rec["type"])
	ts := strVal(rec["timestamp"])
	ln := intPtr(lineNum)

	switch recType {
	case "message":
		msg, ok := rec["message"].(map[string]any)
		if !ok {
			return nil
		}
		if ts == "" {
			ts = strVal(msg["timestamp"])
		}
		role := strVal(msg["role"])
		switch role {
		case "user":
			text := extractMessageText(msg["content"])
			if text == "" {
				return nil
			}
			kind := adapter.EventUserPrompt
			if boolVal(msg["interjection"]) || strVal(msg["source"]) == "interjection" {
				kind = adapter.EventUserInterjection
			}
			return []adapter.Event{{
				Kind:      kind,
				Text:      text,
				Timestamp: ts,
				Line:      ln,
			}}

		case "assistant":
			if m := strVal(msg["model"]); m != "" {
				sess.Model = m
			}
			return parseAssistantContent(msg["content"], ts, ln, calls)

		case "toolResult", "tool_result", "tool":
			callID := firstNonEmpty(strVal(msg["toolCallId"]), strVal(msg["tool_call_id"]))
			toolName := firstNonEmpty(strVal(msg["toolName"]), strVal(msg["tool"]), strVal(msg["name"]))
			paths := mergePaths(extractPaths(msg), extractPaths(msg["details"]))
			if callID != "" && calls != nil {
				if meta, ok := calls[callID]; ok {
					if toolName == "" {
						toolName = meta.name
					}
					if len(paths) == 0 && len(meta.paths) > 0 {
						paths = append([]string(nil), meta.paths...)
					}
				}
			}
			text := extractMessageText(msg["content"])
			if text == "" {
				text = strVal(msg["output"])
			}
			if boolVal(msg["isError"]) || boolVal(msg["is_error"]) {
				trimmed := strings.TrimSpace(text)
				lower := strings.ToLower(trimmed)
				if trimmed == "" {
					text = "[error]"
				} else if !strings.HasPrefix(lower, "[error]") {
					text = "[error] " + text
				}
			}
			return []adapter.Event{{
				Kind:      adapter.EventToolResult,
				Tool:      toolName,
				Text:      text,
				Paths:     paths,
				Timestamp: ts,
				Line:      ln,
			}}

		default:
			text := extractMessageText(msg["content"])
			if text == "" {
				return nil
			}
			return []adapter.Event{{
				Kind:      adapter.EventOther,
				Tool:      role,
				Text:      text,
				Timestamp: ts,
				Line:      ln,
			}}
		}

	case "compaction":
		return []adapter.Event{{
			Kind:      adapter.EventCompactSummary,
			Text:      firstNonEmpty(strVal(rec["summary"]), strVal(rec["text"])),
			Timestamp: ts,
			Line:      ln,
		}}

	case "branch_summary":
		return []adapter.Event{{
			Kind:      adapter.EventCompactSummary,
			Tool:      "branch_summary",
			Text:      firstNonEmpty(strVal(rec["summary"]), strVal(rec["text"])),
			Timestamp: ts,
			Line:      ln,
		}}

	case "custom_message":
		text := extractMessageText(rec["content"])
		if text == "" {
			text = strVal(rec["text"])
		}
		return []adapter.Event{{
			Kind:      adapter.EventOther,
			Tool:      firstNonEmpty(strVal(rec["customType"]), "custom_message"),
			Text:      text,
			Timestamp: ts,
			Line:      ln,
		}}

	case "label":
		labelText := firstNonEmpty(strVal(rec["label"]), strVal(rec["name"]))
		return []adapter.Event{{
			Kind:      adapter.EventOther,
			Tool:      "label",
			Text:      labelText,
			Timestamp: ts,
			Line:      ln,
		}}

	case "session_init":
		if cwd := strVal(rec["cwd"]); cwd != "" && sess.Cwd == "" {
			sess.Cwd = cwd
		}
		if m := strVal(rec["model"]); m != "" && sess.Model == "" {
			sess.Model = m
		}
		return []adapter.Event{{
			Kind:      adapter.EventOther,
			Tool:      "session_init",
			Text:      strVal(rec["cwd"]),
			Timestamp: ts,
			Line:      ln,
		}}

	case "session_info":
		if t := firstNonEmpty(strVal(rec["name"]), strVal(rec["title"])); t != "" {
			sess.Title = t
		}
		return nil

	case "model_change":
		m := firstNonEmpty(strVal(rec["modelId"]), strVal(rec["model"]))
		if m != "" {
			sess.Model = m
		}
		return []adapter.Event{{
			Kind:      adapter.EventOther,
			Tool:      "model_change",
			Text:      m,
			Timestamp: ts,
			Line:      ln,
		}}

	case "thinking_level_change":
		level := firstNonEmpty(strVal(rec["thinkingLevel"]), strVal(rec["level"]))
		return []adapter.Event{{
			Kind:      adapter.EventOther,
			Tool:      "thinking_level_change",
			Text:      level,
			Timestamp: ts,
			Line:      ln,
		}}

	case "service_tier_change":
		tier := firstNonEmpty(strVal(rec["serviceTier"]), strVal(rec["tier"]))
		return []adapter.Event{{
			Kind:      adapter.EventOther,
			Tool:      "service_tier_change",
			Text:      tier,
			Timestamp: ts,
			Line:      ln,
		}}

	default:
		return nil
	}
}

func parseAssistantContent(content any, ts string, ln *int, calls map[string]toolCallMeta) []adapter.Event {
	switch c := content.(type) {
	case string:
		if strings.TrimSpace(c) == "" {
			return nil
		}
		return []adapter.Event{{
			Kind:      adapter.EventAssistantReply,
			Text:      c,
			Timestamp: ts,
			Line:      ln,
		}}
	case []any:
		var out []adapter.Event
		for _, item := range c {
			block, ok := item.(map[string]any)
			if !ok {
				continue
			}
			btype := strVal(block["type"])
			switch btype {
			case "text":
				if txt := strVal(block["text"]); strings.TrimSpace(txt) != "" {
					out = append(out, adapter.Event{
						Kind:      adapter.EventAssistantReply,
						Text:      txt,
						Timestamp: ts,
						Line:      ln,
					})
				}
			case "thinking":
				if txt := firstNonEmpty(strVal(block["thinking"]), strVal(block["text"])); strings.TrimSpace(txt) != "" {
					out = append(out, adapter.Event{
						Kind:      adapter.EventOther,
						Tool:      "thinking",
						Text:      txt,
						Timestamp: ts,
						Line:      ln,
					})
				}
			case "toolCall", "tool_use":
				name := firstNonEmpty(strVal(block["name"]), strVal(block["tool"]), "unknown")
				args := block["arguments"]
				if args == nil {
					args = block["input"]
				}
				argsText := formatArgs(args)
				paths := extractPaths(args)
				if callID := strVal(block["id"]); callID != "" && calls != nil {
					calls[callID] = toolCallMeta{name: name, paths: paths}
				}
				kind := adapter.EventToolUse
				if isEditTool(name) {
					kind = adapter.EventFileEdit
				}
				out = append(out, adapter.Event{
					Kind:      kind,
					Tool:      name,
					Text:      argsText,
					Paths:     paths,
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

// FormatTitleSlot formats a fixed-width 256-byte OMP title line ending with '\n'.
func FormatTitleSlot(title string) string {
	// Strip NULs, invalid UTF-8, and collapse newlines/tabs so it stays single-line JSON.
	title = strings.ToValidUTF8(strings.ReplaceAll(title, "\x00", ""), "")
	title = strings.Join(strings.Fields(title), " ")

	type titleRecord struct {
		Type  string `json:"type"`
		Title string `json:"title"`
	}
	encode := func(t string) []byte {
		b, _ := json.Marshal(titleRecord{
			Type:  "title",
			Title: t,
		})
		return b
	}

	maxJSON := TitleSlotBytes - 1 // reserve 1 byte for trailing '\n'
	runes := []rune(title)
	if len(runes) > maxJSON {
		runes = runes[:maxJSON]
	}

	raw := encode(string(runes))
	for len(raw) > maxJSON && len(runes) > 0 {
		runes = runes[:len(runes)-1]
		raw = encode(string(runes))
	}
	if len(raw) > maxJSON {
		raw = encode("")
	}

	var buf bytes.Buffer
	buf.Grow(TitleSlotBytes)
	buf.Write(raw)
	for buf.Len() < maxJSON {
		buf.WriteByte(' ')
	}
	buf.WriteByte('\n')
	return buf.String()
}

// Render converts a Session IR into valid OMP JSONL with:
//  1. 256-byte fixed-width {"type":"title",...} slot
//  2. {"type":"session","version":3,...} header
//  3. Tree-linked entries (id / parentId)
func (a *Adapter) Render(session *adapter.Session) ([]byte, error) {
	if session == nil {
		return nil, errors.New("omp: nil session")
	}

	sessID := session.ID
	if sessID == "" {
		sessID = uuid.NewString()
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	title := session.Title
	if title == "" {
		title = session.Gist(80)
	}

	var buf bytes.Buffer
	// Line 1: fixed-width 256-byte title slot
	buf.WriteString(FormatTitleSlot(title))

	// Line 2: session header (version 3)
	hdr := map[string]any{
		"type":      "session",
		"version":   SessionVersion,
		"id":        sessID,
		"timestamp": now,
		"cwd":       session.Cwd,
	}
	if err := writeJSONLine(&buf, hdr); err != nil {
		return nil, err
	}

	var prevID string
	nextNodeID := func(idx int) string {
		return fmt.Sprintf("n%06d", idx)
	}
	var lastCallID string
	nodeIdx := 0

	for _, ev := range session.Events {
		ts := ev.Timestamp
		if ts == "" {
			ts = now
		}

		var rec map[string]any
		switch ev.Kind {
		case adapter.EventUserPrompt, adapter.EventUserInterjection:
			nodeIdx++
			id := nextNodeID(nodeIdx)
			msg := map[string]any{
				"role":      "user",
				"content":   []map[string]any{{"type": "text", "text": ev.Text}},
				"timestamp": ts,
			}
			if ev.Kind == adapter.EventUserInterjection {
				msg["interjection"] = true
			}
			rec = map[string]any{
				"type":      "message",
				"id":        id,
				"parentId":  nullableStr(prevID),
				"timestamp": ts,
				"message":   msg,
			}
			prevID = id

		case adapter.EventAssistantReply:
			nodeIdx++
			id := nextNodeID(nodeIdx)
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
				"parentId":  nullableStr(prevID),
				"timestamp": ts,
				"message":   msg,
			}
			prevID = id

		case adapter.EventToolUse, adapter.EventFileEdit:
			nodeIdx++
			id := nextNodeID(nodeIdx)
			callID := fmt.Sprintf("call_%06d", nodeIdx)
			lastCallID = callID
			toolName := ev.Tool
			if toolName == "" {
				if ev.Kind == adapter.EventFileEdit {
					toolName = "edit"
				} else {
					toolName = "unknown"
				}
			}
			args := parseArgsForRender(ev.Text, ev.Paths)
			msg := map[string]any{
				"role": "assistant",
				"content": []map[string]any{{
					"type":      "toolCall",
					"id":        callID,
					"name":      toolName,
					"arguments": args,
				}},
				"timestamp": ts,
			}
			rec = map[string]any{
				"type":      "message",
				"id":        id,
				"parentId":  nullableStr(prevID),
				"timestamp": ts,
				"message":   msg,
			}
			prevID = id

		case adapter.EventToolResult:
			nodeIdx++
			id := nextNodeID(nodeIdx)
			callID := lastCallID
			if callID == "" {
				callID = fmt.Sprintf("call_%06d", nodeIdx)
			}
			toolName := ev.Tool
			if toolName == "" {
				toolName = "unknown"
			}
			isErr := false
			resultText := ev.Text
			if strings.HasPrefix(resultText, "[error] ") {
				isErr = true
				resultText = strings.TrimPrefix(resultText, "[error] ")
			} else if resultText == "[error]" {
				isErr = true
				resultText = ""
			}
			msg := map[string]any{
				"role":       "toolResult",
				"toolCallId": callID,
				"toolName":   toolName,
				"content":    []map[string]any{{"type": "text", "text": resultText}},
				"isError":    isErr,
				"timestamp":  ts,
			}
			if len(ev.Paths) > 0 {
				msg["details"] = map[string]any{"path": ev.Paths[0]}
			}
			rec = map[string]any{
				"type":      "message",
				"id":        id,
				"parentId":  nullableStr(prevID),
				"timestamp": ts,
				"message":   msg,
			}
			prevID = id

		case adapter.EventCompactSummary, adapter.EventCompactFiltered:
			nodeIdx++
			id := nextNodeID(nodeIdx)
			recType := "compaction"
			if ev.Tool == "branch_summary" {
				recType = "branch_summary"
			}
			rec = map[string]any{
				"type":      recType,
				"id":        id,
				"parentId":  nullableStr(prevID),
				"timestamp": ts,
				"summary":   ev.Text,
			}
			prevID = id

		case adapter.EventTurnEnd, adapter.EventOther:
			continue
		}

		if rec != nil {
			if err := writeJSONLine(&buf, rec); err != nil {
				return nil, err
			}
		}
	}

	return buf.Bytes(), nil
}

// Install writes a Session IR (or lossless raw bytes when sourceRuntime == "omp"
// and raw != nil) into <sessions_dir>/--<cwd-slug>--/<ts>_<id>.jsonl.
func (a *Adapter) Install(session *adapter.Session, raw []byte, sourceRuntime string, cwd string) (*adapter.Installed, error) {
	if session == nil && len(raw) == 0 {
		return nil, errors.New("omp: session and raw bytes are both empty")
	}
	targetCwd := cwd
	var sessID string
	if session != nil {
		sessID = session.ID
		if targetCwd == "" {
			targetCwd = session.Cwd
		}
	}
	if sessID == "" {
		sessID = uuid.NewString()
	}

	dir, err := ProjectDir(targetCwd)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("omp: create project dir: %w", err)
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
		if cloned.ID == "" {
			cloned.ID = sessID
		}
		if cloned.Cwd == "" {
			cloned.Cwd = targetCwd
		}
		rendered, err := a.Render(&cloned)
		if err != nil {
			return nil, err
		}
		data = rendered
	}

	ts := time.Now().UTC().Format("2006-01-02T15-04-05-000Z")
	outPath := filepath.Join(dir, fmt.Sprintf("%s_%s.jsonl", ts, sanitizeFilenameID(sessID)))
	if err := os.WriteFile(outPath, data, 0o644); err != nil {
		return nil, fmt.Errorf("omp: write session file: %w", err)
	}

	return &adapter.Installed{
		Runtime:   RuntimeID,
		SessionID: sessID,
		Path:      outPath,
		Cwd:       targetCwd,
	}, nil
}

// RecordClass classifies a raw OMP JSONL record for tail settlement.
func (a *Adapter) RecordClass(record map[string]any) adapter.RecordClass {
	switch strVal(record["type"]) {
	case "title", "thinking_level_change", "model_change", "service_tier_change", "usage", "label", "session_info", "leaf", "context_edit", "session_init":
		return adapter.RecordMetadata
	case "session", "message", "compaction", "branch_summary", "custom", "custom_message":
		return adapter.RecordContent
	default:
		return adapter.RecordUnknown
	}
}

// --- helpers ---

func writeJSONLine(buf *bytes.Buffer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	buf.Write(b)
	buf.WriteByte('\n')
	return nil
}

func intPtr(v int) *int { return &v }

func nullableStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func strVal(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func boolVal(v any) bool {
	if b, ok := v.(bool); ok {
		return b
	}
	return false
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func extractMessageText(content any) string {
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
			if strVal(m["type"]) == "text" {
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

func formatArgs(args any) string {
	if args == nil {
		return ""
	}
	if s, ok := args.(string); ok {
		return s
	}
	b, err := json.Marshal(args)
	if err != nil {
		return ""
	}
	return string(b)
}

func parseArgsForRender(text string, paths []string) map[string]any {
	if strings.TrimSpace(text) != "" {
		var m map[string]any
		if err := json.Unmarshal([]byte(text), &m); err == nil && m != nil {
			return m
		}
		out := map[string]any{"input": text}
		if len(paths) > 0 {
			out["path"] = paths[0]
		}
		return out
	}
	out := map[string]any{}
	if len(paths) > 0 {
		out["path"] = paths[0]
	}
	return out
}

func trimJSONLine(line string) string {
	return strings.Trim(line, " \t\r\n\x00")
}

func extractPaths(args any) []string {
	var m map[string]any
	switch v := args.(type) {
	case map[string]any:
		m = v
	case string:
		trimmed := strings.TrimSpace(v)
		if strings.HasPrefix(trimmed, "{") {
			_ = json.Unmarshal([]byte(trimmed), &m)
		}
	}
	if m == nil {
		return nil
	}
	var paths []string
	seen := make(map[string]struct{})
	add := func(p string) {
		if p == "" {
			return
		}
		if _, ok := seen[p]; ok {
			return
		}
		seen[p] = struct{}{}
		paths = append(paths, p)
	}
	for _, key := range []string{"path", "file_path", "filePath", "file", "target_file"} {
		add(strVal(m[key]))
	}
	for _, listKey := range []string{"paths", "files"} {
		if list, ok := m[listKey].([]any); ok {
			for _, item := range list {
				add(strVal(item))
			}
		}
	}
	return paths
}

func mergePaths(groups ...[]string) []string {
	var out []string
	seen := make(map[string]struct{})
	for _, g := range groups {
		for _, p := range g {
			if p == "" {
				continue
			}
			if _, ok := seen[p]; ok {
				continue
			}
			seen[p] = struct{}{}
			out = append(out, p)
		}
	}
	return out
}

func isEditTool(name string) bool {
	switch strings.ToLower(name) {
	case "edit", "write", "multiedit", "write_file", "edit_file", "create_file", "apply_patch", "patch", "str_replace", "str_replace_editor", "notebookedit":
		return true
	default:
		return false
	}
}

func sanitizeFilenameID(id string) string {
	var b strings.Builder
	for _, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '.' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	if b.Len() == 0 {
		return "session"
	}
	return b.String()
}

func truncateRunes(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if max <= 0 || utf8.RuneCountInString(s) <= max {
		return s
	}
	runes := []rune(s)
	if max <= 1 {
		return string(runes[:max])
	}
	return string(runes[:max-1]) + "…"
}
