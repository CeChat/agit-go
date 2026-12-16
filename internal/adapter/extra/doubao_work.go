package extra

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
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

const doubaoBundleFormat = "agentgit-doubao-work-v1"

// DoubaoBundleManifest matches upstream Rust src/adapter/doubao_work/bundle.rs.
type DoubaoBundleManifest struct {
	Format             string              `json:"format"`
	ValueCodec         string              `json:"value_codec"`
	ApplicationVersion string              `json:"application_version"`
	ObservedAt         string              `json:"observed_at"`
	Scope              DoubaoBundleScope   `json:"scope"`
	Files              []DoubaoBundleEntry `json:"files"`
}

// DoubaoBundleScope identifies the conversation captured in an offline bundle.
type DoubaoBundleScope struct {
	Product        string `json:"product"`
	SourceInstance string `json:"source_instance"`
	AccountScope   string `json:"account_scope"`
	ConversationID string `json:"conversation_id"`
}

// DoubaoBundleEntry describes one integrity-verified evidence file inside a bundle.
type DoubaoBundleEntry struct {
	Path           string `json:"path"`
	Kind           string `json:"kind"`
	Bytes          int    `json:"bytes"`
	SHA256         string `json:"sha256"`
	OwnerMessageID string `json:"owner_message_id,omitempty"`
	MediaType      string `json:"media_type,omitempty"`
}

// DoubaoWorkAdapter implements offline Doubao Work evidence bundle parsing
// matching upstream Rust src/adapter/doubao_work.rs and bundle.rs.
type DoubaoWorkAdapter struct{}

var _ adapter.Adapter = (*DoubaoWorkAdapter)(nil)

// NewDoubaoWork returns a new Doubao Work runtime adapter.
func NewDoubaoWork() *DoubaoWorkAdapter { return &DoubaoWorkAdapter{} }

func (a *DoubaoWorkAdapter) ID() string        { return "doubao-work" }
func (a *DoubaoWorkAdapter) Label() string     { return "Doubao Work" }
func (a *DoubaoWorkAdapter) Aliases() []string { return []string{"doubao"} }

func (a *DoubaoWorkAdapter) Capabilities() adapter.Capability {
	return adapter.Capability{
		CanDiscover: true,
		CanParse:    true,
		CanRender:   true,
		CanLaunch:   false,
		CanSetup:    false,
	}
}

func (a *DoubaoWorkAdapter) SkillDir() (string, error) { return "", nil }
func (a *DoubaoWorkAdapter) StartCommand(_ string) string {
	return ""
}
func (a *DoubaoWorkAdapter) ResumeCommand(_ string, _ string, _ string, _ string) string {
	return ""
}

// DoubaoWorkHome resolves $DOUBAO_WORK_DIR if set, otherwise ~/.doubao-work.
func DoubaoWorkHome() (string, error) {
	if v := strings.TrimSpace(os.Getenv("DOUBAO_WORK_DIR")); v != "" {
		return v, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("doubao-work: resolve home: %w", err)
	}
	return filepath.Join(home, ".doubao-work"), nil
}

// LoadDoubaoBundle validates an offline Doubao Work evidence bundle directory
// (verifying manifest format, relative paths, byte lengths, and SHA-256 digests)
// and returns the parsed Session IR.
func LoadDoubaoBundle(bundleDir string) (*adapter.Session, *DoubaoBundleManifest, error) {
	manifestPath := filepath.Join(bundleDir, "manifest.json")
	mbytes, err := os.ReadFile(manifestPath)
	if err != nil {
		return nil, nil, fmt.Errorf("doubao-work: read manifest: %w", err)
	}
	var manifest DoubaoBundleManifest
	if err := json.Unmarshal(mbytes, &manifest); err != nil {
		return nil, nil, fmt.Errorf("doubao-work: parse manifest: %w", err)
	}
	if manifest.Format != doubaoBundleFormat {
		return nil, nil, fmt.Errorf("doubao-work: unsupported bundle format %q (want %q)", manifest.Format, doubaoBundleFormat)
	}
	if strings.TrimSpace(manifest.Scope.ConversationID) == "" {
		return nil, nil, errors.New("doubao-work: manifest missing scope.conversation_id")
	}

	var combined bytes.Buffer
	for _, entry := range manifest.Files {
		cleanRel := filepath.Clean(entry.Path)
		if filepath.IsAbs(cleanRel) || cleanRel == ".." || strings.HasPrefix(cleanRel, ".."+string(filepath.Separator)) {
			return nil, nil, fmt.Errorf("doubao-work: unsafe bundle path %q", entry.Path)
		}
		fullPath := filepath.Join(bundleDir, cleanRel)
		data, err := os.ReadFile(fullPath)
		if err != nil {
			return nil, nil, fmt.Errorf("doubao-work: read bundle entry %q: %w", entry.Path, err)
		}
		if entry.Bytes > 0 && len(data) != entry.Bytes {
			return nil, nil, fmt.Errorf("doubao-work: size mismatch for %q: got %d, want %d", entry.Path, len(data), entry.Bytes)
		}
		if entry.SHA256 != "" {
			sum := sha256.Sum256(data)
			got := hex.EncodeToString(sum[:])
			if !strings.EqualFold(got, entry.SHA256) {
				return nil, nil, fmt.Errorf("doubao-work: sha256 mismatch for %q: got %s, want %s", entry.Path, got, entry.SHA256)
			}
		}
		if strings.HasSuffix(cleanRel, ".jsonl") || strings.HasSuffix(cleanRel, ".json") {
			combined.Write(data)
			if len(data) > 0 && data[len(data)-1] != '\n' {
				combined.WriteByte('\n')
			}
		}
	}

	sess, err := NewDoubaoWork().Parse(combined.Bytes())
	if err != nil {
		return nil, nil, err
	}
	if sess.ID == "" {
		sess.ID = manifest.Scope.ConversationID
	}
	return sess, &manifest, nil
}

// Discover finds offline Doubao Work bundles (manifest.json) and evidence JSONL
// files under ~/.doubao-work/{bundles,sessions}.
func (a *DoubaoWorkAdapter) Discover() ([]adapter.SessionRef, error) {
	root, err := DoubaoWorkHome()
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(root); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	var refs []adapter.SessionRef
	seen := make(map[string]bool)

	// 1. Offline evidence bundles containing manifest.json.
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if d.Name() != "manifest.json" {
			return nil
		}
		bundleDir := filepath.Dir(path)
		sess, manifest, err := LoadDoubaoBundle(bundleDir)
		if err != nil {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		id := firstNonEmpty(sess.ID, manifest.Scope.ConversationID)
		if seen[id] {
			return nil
		}
		seen[id] = true
		refs = append(refs, adapter.SessionRef{
			ID:        id,
			Runtime:   "doubao-work",
			Path:      path,
			Cwd:       sess.Cwd,
			Title:     sess.Title,
			Preview:   truncateRunes(sess.Gist(120), 120),
			UpdatedAt: firstNonEmpty(manifest.ObservedAt, info.ModTime().UTC().Format(time.RFC3339)),
			SizeBytes: info.Size(),
		})
		return nil
	})

	// 2. Standalone evidence JSONL files under sessions/.
	sessDir := filepath.Join(root, "sessions")
	if _, err := os.Stat(sessDir); err == nil {
		_ = filepath.WalkDir(sessDir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(d.Name(), ".jsonl") {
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
				Runtime:   "doubao-work",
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

func (a *DoubaoWorkAdapter) Locate(sessionID string) (string, error) {
	if strings.TrimSpace(sessionID) == "" {
		return "", errors.New("doubao-work: empty session ID")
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
	return "", fmt.Errorf("doubao-work: session %q not found: %w", sessionID, fs.ErrNotExist)
}

func (a *DoubaoWorkAdapter) Parse(raw []byte) (*adapter.Session, error) {
	sess := &adapter.Session{
		Runtime: "doubao-work",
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
		ln := lineNum
		linePtr := &ln

		kind := strVal(rec["kind"])
		rawBody, _ := rec["raw"].(map[string]any)
		if sid := strVal(rec["session_id"]); sid != "" && sess.ID == "" {
			sess.ID = sid
		}
		if rawBody != nil && sess.ID == "" {
			sess.ID = strVal(rawBody["conversation_id"])
		}

		switch kind {
		case "doubao.message":
			if rawBody == nil {
				continue
			}
			ts := strVal(rawBody["create_time"])
			txt := extractDoubaoContentBlocks(rawBody["content_block"])
			if strings.TrimSpace(txt) == "" {
				continue
			}
			switch int64Val(rawBody["user_type"]) {
			case 1:
				sess.Events = append(sess.Events, adapter.Event{Kind: adapter.EventUserPrompt, Text: txt, Timestamp: ts, Line: linePtr})
			case 2:
				sess.Events = append(sess.Events, adapter.Event{Kind: adapter.EventAssistantReply, Text: txt, Timestamp: ts, Line: linePtr})
			}
		case "doubao.api_message":
			if rawBody == nil {
				continue
			}
			ts := strVal(rawBody["create_time"])
			txt := extractWorkBuddyText(rawBody["content"])
			if strings.TrimSpace(txt) == "" {
				continue
			}
			switch strVal(rawBody["role"]) {
			case "user":
				sess.Events = append(sess.Events, adapter.Event{Kind: adapter.EventUserPrompt, Text: txt, Timestamp: ts, Line: linePtr})
			case "assistant":
				sess.Events = append(sess.Events, adapter.Event{Kind: adapter.EventAssistantReply, Text: txt, Timestamp: ts, Line: linePtr})
			}
		case "doubao.tool_call":
			if rawBody == nil {
				continue
			}
			callID := strVal(rawBody["call_id"])
			name := firstNonEmpty(strVal(rawBody["name"]), "tool")
			if callID != "" {
				toolNames[callID] = name
			}
			inputBytes, _ := json.Marshal(rawBody["input"])
			sess.Events = append(sess.Events, adapter.Event{
				Kind:      adapter.EventToolUse,
				Tool:      name,
				Text:      string(inputBytes),
				Timestamp: strVal(rawBody["create_time"]),
				Line:      linePtr,
			})
		case "doubao.tool_result":
			if rawBody == nil {
				continue
			}
			callID := strVal(rawBody["call_id"])
			name := toolNames[callID]
			if name == "" {
				name = callID
			}
			sess.Events = append(sess.Events, adapter.Event{
				Kind:      adapter.EventToolResult,
				Tool:      name,
				Text:      strVal(rawBody["output"]),
				Timestamp: strVal(rawBody["create_time"]),
				Line:      linePtr,
			})
		case "doubao.api_notice":
			// Diagnostic notice, classified as EventOther.
			if rawBody != nil {
				sess.Events = append(sess.Events, adapter.Event{
					Kind:      adapter.EventOther,
					Text:      strVal(rawBody["reason"]),
					Timestamp: strVal(rawBody["create_time"]),
					Line:      linePtr,
				})
			}
		default:
			applyGenericFallbackRecord(sess, rec, linePtr)
		}
	}
	return sess, sc.Err()
}

func extractDoubaoContentBlocks(v any) string {
	arr, ok := v.([]any)
	if !ok {
		return ""
	}
	var parts []string
	for _, item := range arr {
		b, ok := item.(map[string]any)
		if !ok {
			continue
		}
		content, _ := b["content"].(map[string]any)
		if content == nil {
			continue
		}
		tb, _ := content["text_block"].(map[string]any)
		if tb == nil {
			continue
		}
		if t := strVal(tb["text"]); t != "" {
			parts = append(parts, t)
		}
	}
	return strings.Join(parts, "\n")
}

func (a *DoubaoWorkAdapter) Render(session *adapter.Session) ([]byte, error) {
	if session == nil {
		return nil, errors.New("doubao-work: nil session")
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
				"kind":       "doubao.message",
				"session_id": sessID,
				"raw": map[string]any{
					"conversation_id": sessID,
					"user_type":       1,
					"create_time":     ts,
					"content_block":   []map[string]any{{"content": map[string]any{"text_block": map[string]any{"text": ev.Text}}}},
				},
			}); err != nil {
				return nil, err
			}
		case adapter.EventAssistantReply:
			if err := writeLine(map[string]any{
				"kind":       "doubao.message",
				"session_id": sessID,
				"raw": map[string]any{
					"conversation_id": sessID,
					"user_type":       2,
					"create_time":     ts,
					"content_block":   []map[string]any{{"content": map[string]any{"text_block": map[string]any{"text": ev.Text}}}},
				},
			}); err != nil {
				return nil, err
			}
		case adapter.EventToolUse, adapter.EventFileEdit:
			var input any = ev.Text
			var parsed any
			if json.Unmarshal([]byte(ev.Text), &parsed) == nil {
				input = parsed
			}
			if err := writeLine(map[string]any{
				"kind":       "doubao.tool_call",
				"session_id": sessID,
				"raw": map[string]any{
					"call_id":     fmt.Sprintf("call_%d", i+1),
					"name":        firstNonEmpty(ev.Tool, "tool"),
					"input":       input,
					"create_time": ts,
				},
			}); err != nil {
				return nil, err
			}
		case adapter.EventToolResult:
			if err := writeLine(map[string]any{
				"kind":       "doubao.tool_result",
				"session_id": sessID,
				"raw": map[string]any{
					"call_id":     fmt.Sprintf("call_%d", i),
					"output":      ev.Text,
					"error":       false,
					"create_time": ts,
				},
			}); err != nil {
				return nil, err
			}
		}
	}
	if buf.Len() == 0 {
		if err := writeLine(map[string]any{
			"kind":       "doubao.api_notice",
			"session_id": sessID,
			"raw":        map[string]any{"conversation_id": sessID, "reason": "api_projection", "create_time": now},
		}); err != nil {
			return nil, err
		}
	}
	return buf.Bytes(), nil
}

func (a *DoubaoWorkAdapter) Install(session *adapter.Session, raw []byte, sourceRuntime string, cwd string) (*adapter.Installed, error) {
	if session == nil && len(raw) == 0 {
		return nil, errors.New("doubao-work: empty session and raw")
	}
	if session == nil && sourceRuntime != "doubao-work" {
		parsed, err := a.Parse(raw)
		if err != nil {
			return nil, err
		}
		if len(parsed.Events) == 0 && parsed.ID == "" {
			return nil, errors.New("doubao-work: unable to parse raw session")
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
	root, err := DoubaoWorkHome()
	if err != nil {
		return nil, err
	}
	sessDir := filepath.Join(root, "sessions")
	if err := os.MkdirAll(sessDir, 0o700); err != nil {
		return nil, err
	}
	var data []byte
	if sourceRuntime == "doubao-work" && len(raw) > 0 {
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
		Runtime:   "doubao-work",
		SessionID: id,
		Path:      outPath,
		Cwd:       targetCwd,
	}, nil
}

func (a *DoubaoWorkAdapter) RecordClass(record map[string]any) adapter.RecordClass {
	if record == nil {
		return adapter.RecordUnknown
	}
	switch strVal(record["kind"]) {
	case "doubao.api_notice":
		return adapter.RecordMetadata
	case "doubao.message", "doubao.api_message", "doubao.tool_call", "doubao.tool_result":
		return adapter.RecordContent
	}
	switch strVal(record["type"]) {
	case "status", "metadata", "usage":
		return adapter.RecordMetadata
	case "session", "user", "assistant", "tool_use", "tool_result", "summary":
		return adapter.RecordContent
	default:
		return adapter.RecordUnknown
	}
}
