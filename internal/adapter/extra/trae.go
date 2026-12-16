package extra

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/binary"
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

const (
	traeSimpleCacheFileMagic uint64 = 0xfcfb6d1ba7725c30
	traeSimpleCacheEOFMagic  uint64 = 0xf4fa6f45970d41d8
	traeMaxImageBytes               = 16 * 1024 * 1024
)

// TraeMediaImage represents a validated PNG image extracted from Trae's cache.
type TraeMediaImage struct {
	MimeType string `json:"mimeType"`
	Data     string `json:"data"` // base64
}

// TraeAdapter implements native Trae and Trae CN discovery (SQLite database.db +
// sessions JSONL + SimpleCache PNG media extraction) with strictly isolated
// namespaces matching upstream Rust src/adapter/trae.rs.
type TraeAdapter struct {
	id    string
	label string
	cn    bool
}

var _ adapter.Adapter = (*TraeAdapter)(nil)

// NewTrae returns the Trae (international) runtime adapter.
func NewTrae() *TraeAdapter {
	return &TraeAdapter{id: "trae", label: "Trae", cn: false}
}

// NewTraeCN returns the Trae CN runtime adapter.
func NewTraeCN() *TraeAdapter {
	return &TraeAdapter{id: "trae-cn", label: "Trae CN", cn: true}
}

func (a *TraeAdapter) ID() string        { return a.id }
func (a *TraeAdapter) Label() string     { return a.label }
func (a *TraeAdapter) Aliases() []string { return nil }

func (a *TraeAdapter) Capabilities() adapter.Capability {
	return adapter.Capability{
		CanDiscover: true,
		CanParse:    true,
		CanRender:   true,
		CanLaunch:   false,
		CanSetup:    false,
	}
}

func (a *TraeAdapter) SkillDir() (string, error) { return "", nil }
func (a *TraeAdapter) StartCommand(_ string) string {
	return ""
}
func (a *TraeAdapter) ResumeCommand(_ string, _ string, _ string, _ string) string {
	return ""
}

// HomeDir resolves $TRAE_HOME / $TRAE_CN_HOME or defaults to ~/.trae / ~/.trae-cn.
func (a *TraeAdapter) HomeDir() (string, error) {
	envKey := "TRAE_HOME"
	dotDir := ".trae"
	if a.cn {
		envKey = "TRAE_CN_HOME"
		dotDir = ".trae-cn"
	}
	if v := strings.TrimSpace(os.Getenv(envKey)); v != "" {
		return v, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("%s: resolve home: %w", a.id, err)
	}
	return filepath.Join(home, dotDir), nil
}

// NativeDatabaseCandidates returns candidate paths for Trae's native SQLite
// ModularData/ai-agent/database.db (both env/home-local and macOS Application Support).
func (a *TraeAdapter) NativeDatabaseCandidates() []string {
	var paths []string
	if root, err := a.HomeDir(); err == nil {
		paths = append(paths,
			filepath.Join(root, "ModularData", "ai-agent", "database.db"),
			filepath.Join(root, "database.db"),
		)
	}
	if home, err := os.UserHomeDir(); err == nil {
		appName := "Trae"
		if a.cn {
			appName = "Trae CN"
		}
		paths = append(paths,
			filepath.Join(home, "Library", "Application Support", appName, "ModularData", "ai-agent", "database.db"),
		)
	}
	return paths
}

// Discover reads native Trae SQLite databases (chat_message / chat_session tables,
// filtering live rows where deleted_at == 0 && is_archived == 0) and sessions JSONL.
func (a *TraeAdapter) Discover() ([]adapter.SessionRef, error) {
	root, err := a.HomeDir()
	if err != nil {
		return nil, err
	}
	var refs []adapter.SessionRef
	seenIDs := make(map[string]bool)

	// 1. Native SQLite storage discovery.
	for _, dbPath := range a.NativeDatabaseCandidates() {
		if st, err := os.Stat(dbPath); err != nil || st.IsDir() {
			continue
		}
		dbRefs, err := a.discoverSQLite(root, dbPath)
		if err != nil {
			continue
		}
		for _, r := range dbRefs {
			if !seenIDs[r.ID] {
				seenIDs[r.ID] = true
				refs = append(refs, r)
			}
		}
	}

	// 2. Fallback JSONL files under <home>/sessions.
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
			if seenIDs[id] {
				return nil
			}
			seenIDs[id] = true
			refs = append(refs, adapter.SessionRef{
				ID:        id,
				Runtime:   a.id,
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

func (a *TraeAdapter) discoverSQLite(root, dbPath string) ([]adapter.SessionRef, error) {
	tables, err := adapter.SQLiteTables(dbPath)
	if err != nil || !tables["chat_message"] {
		return nil, err
	}
	sessRows, err := adapter.QuerySQLiteJSON(dbPath,
		"SELECT session_id, MAX(COALESCE(created_at, 0)) AS max_ts FROM chat_message WHERE COALESCE(deleted_at, 0) = 0 AND COALESCE(is_archived, 0) = 0 GROUP BY session_id ORDER BY max_ts DESC")
	if err != nil {
		return nil, err
	}
	cacheDir := filepath.Join(root, ".aggo-cache")
	refs := make([]adapter.SessionRef, 0, len(sessRows))
	for _, sr := range sessRows {
		sid := strVal(sr["session_id"])
		if sid == "" {
			continue
		}
		msgs, err := adapter.QuerySQLiteJSON(dbPath,
			"SELECT * FROM chat_message WHERE session_id = ? ORDER BY COALESCE(message_index, 0) ASC, COALESCE(created_at, 0) ASC", sid)
		if err != nil || len(msgs) == 0 {
			continue
		}
		var buf bytes.Buffer
		for _, mr := range msgs {
			b, _ := json.Marshal(map[string]any{
				"table": "chat_message",
				"data":  mr,
			})
			buf.Write(b)
			buf.WriteByte('\n')
		}
		if tables["chat_message_task"] {
			if tasks, terr := adapter.QuerySQLiteJSON(dbPath,
				"SELECT * FROM chat_message_task WHERE session_id = ?", sid); terr == nil {
				for _, tr := range tasks {
					b, _ := json.Marshal(map[string]any{
						"table": "chat_message_task",
						"data":  tr,
					})
					buf.Write(b)
					buf.WriteByte('\n')
				}
			}
		}

		maxTS := int64Val(sr["max_ts"])
		modTime := time.Now().UTC()
		if maxTS > 0 {
			modTime = time.Unix(maxTS, 0).UTC()
		}
		cachePath, err := writeCacheFile(cacheDir, sanitizeSessionID(sid)+".jsonl", buf.Bytes(), modTime)
		if err != nil {
			continue
		}
		sess, _ := a.Parse(buf.Bytes())
		preview := ""
		if sess != nil {
			preview = sess.Gist(120)
		}
		refs = append(refs, adapter.SessionRef{
			ID:        sid,
			Runtime:   a.id,
			Path:      cachePath,
			Cwd:       firstNonEmpty(sess.Cwd),
			Title:     firstNonEmpty(sess.Title),
			Preview:   truncateRunes(preview, 120),
			UpdatedAt: modTime.Format(time.RFC3339),
			SizeBytes: int64(buf.Len()),
		})
	}
	return refs, nil
}

func (a *TraeAdapter) Locate(sessionID string) (string, error) {
	if strings.TrimSpace(sessionID) == "" {
		return "", fmt.Errorf("%s: empty session ID", a.id)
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
	return "", fmt.Errorf("%s: session %q not found: %w", a.id, sessionID, fs.ErrNotExist)
}

func (a *TraeAdapter) Parse(raw []byte) (*adapter.Session, error) {
	sess := &adapter.Session{
		Runtime: a.id,
		Events:  []adapter.Event{},
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return sess, nil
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
		ln := lineNum
		linePtr := &ln

		table := strVal(rec["table"])
		data, _ := rec["data"].(map[string]any)
		if table != "" && data != nil {
			if int64Val(data["deleted_at"]) != 0 || int64Val(data["is_archived"]) != 0 {
				continue
			}
			if sid := strVal(data["session_id"]); sid != "" && sess.ID == "" {
				sess.ID = sid
			}
			if cwd := strVal(data["cwd"]); cwd != "" && sess.Cwd == "" {
				sess.Cwd = cwd
			}
			ts := ""
			if sec := int64Val(data["created_at"]); sec > 0 {
				ts = time.Unix(sec, 0).UTC().Format(time.RFC3339)
			}

			switch table {
			case "chat_message":
				txt := extractTraeText(data["content"])
				role := strings.ToLower(strVal(data["role"]))
				if role == "" {
					switch int64Val(data["sender_type"]) {
					case 1:
						role = "user"
					case 2:
						role = "assistant"
					}
				}
				switch role {
				case "user":
					if strings.TrimSpace(txt) != "" {
						sess.Events = append(sess.Events, adapter.Event{Kind: adapter.EventUserPrompt, Text: txt, Timestamp: ts, Line: linePtr})
					}
				case "assistant", "agent", "model":
					if strings.TrimSpace(txt) != "" {
						sess.Events = append(sess.Events, adapter.Event{Kind: adapter.EventAssistantReply, Text: txt, Timestamp: ts, Line: linePtr})
					}
				}
			case "chat_message_task":
				txt := extractTraeText(data["content"])
				if strings.TrimSpace(txt) != "" {
					sess.Events = append(sess.Events, adapter.Event{
						Kind:      adapter.EventToolUse,
						Tool:      firstNonEmpty(strVal(data["task_type"]), "task"),
						Text:      txt,
						Timestamp: ts,
						Line:      linePtr,
					})
				}
			}
			continue
		}

		applyGenericFallbackRecord(sess, rec, linePtr)
	}
	return sess, sc.Err()
}

func extractTraeText(v any) string {
	switch c := v.(type) {
	case string:
		trimmed := strings.TrimSpace(c)
		if strings.HasPrefix(trimmed, "[") || strings.HasPrefix(trimmed, "{") {
			var decoded any
			if json.Unmarshal([]byte(trimmed), &decoded) == nil {
				return extractTraeText(decoded)
			}
		}
		return c
	case []any:
		var parts []string
		for _, item := range c {
			b, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if strVal(b["type"]) == "text" {
				if t := firstNonEmpty(strVal(b["text_content"]), strVal(b["text"])); t != "" {
					parts = append(parts, t)
				}
			}
		}
		return strings.Join(parts, "\n")
	case map[string]any:
		return firstNonEmpty(strVal(c["text_content"]), strVal(c["text"]), strVal(c["content"]))
	default:
		return ""
	}
}

// ValidateTraePNG checks that raw is a valid PNG within 16 MiB containing IHDR,
// IDAT, and IEND chunks (matching upstream Rust trae/media.rs).
func ValidateTraePNG(raw []byte) error {
	if len(raw) > traeMaxImageBytes || len(raw) < 8 || !bytes.Equal(raw[:8], []byte("\x89PNG\r\n\x1a\n")) {
		return errors.New("trae: image is not a supported PNG")
	}
	offset := 8
	hasIHDR := false
	hasIDAT := false
	hasIEND := false
	for offset+12 <= len(raw) {
		chunkLen := int(binary.BigEndian.Uint32(raw[offset : offset+4]))
		chunkType := string(raw[offset+4 : offset+8])
		next := offset + 12 + chunkLen
		if chunkLen < 0 || next > len(raw) {
			return errors.New("trae: truncated PNG chunk")
		}
		switch chunkType {
		case "IHDR":
			hasIHDR = true
		case "IDAT":
			hasIDAT = true
		case "IEND":
			hasIEND = true
		}
		offset = next
		if hasIEND {
			break
		}
	}
	if !hasIHDR || !hasIDAT || !hasIEND {
		return errors.New("trae: PNG missing required IHDR/IDAT/IEND chunks")
	}
	return nil
}

// ExtractTraeSimpleCachePNG extracts a PNG payload from a Chromium SimpleCache
// entry file (matching Rust trae/media.rs header magic 0xfcfb6d1ba7725c30 and
// EOF magic 0xf4fa6f45970d41d8) and returns a validated base64 TraeMediaImage.
func ExtractTraeSimpleCachePNG(entryBytes []byte) (*TraeMediaImage, string, error) {
	// SimpleCache header: magic(8) + version(4) + key_length(4) + key_hash(4) + pad(4) = 24 bytes.
	if len(entryBytes) < 24 {
		return nil, "", errors.New("trae: cache entry too small")
	}
	if binary.LittleEndian.Uint64(entryBytes[0:8]) != traeSimpleCacheFileMagic {
		return nil, "", errors.New("trae: invalid SimpleCache header magic")
	}
	keyLen := int(binary.LittleEndian.Uint32(entryBytes[12:16]))
	if keyLen <= 0 || keyLen > 16*1024 || 24+keyLen > len(entryBytes) {
		return nil, "", errors.New("trae: invalid SimpleCache key length")
	}
	key := string(entryBytes[24 : 24+keyLen])
	body := entryBytes[24+keyLen:]

	// Locate PNG signature inside stream data (before any EOF record).
	pngIdx := bytes.Index(body, []byte("\x89PNG\r\n\x1a\n"))
	if pngIdx < 0 {
		return nil, key, errors.New("trae: no PNG payload in SimpleCache entry")
	}
	payload := body[pngIdx:]
	// Trim trailing SimpleCache EOF record if present.
	eofMarker := make([]byte, 8)
	binary.LittleEndian.PutUint64(eofMarker, traeSimpleCacheEOFMagic)
	if eofIdx := bytes.Index(payload, eofMarker); eofIdx > 0 {
		payload = payload[:eofIdx]
	}
	// Trim to exact end of IEND chunk.
	if iendIdx := bytes.Index(payload, []byte("IEND")); iendIdx >= 4 && iendIdx+8 <= len(payload) {
		payload = payload[:iendIdx+8]
	}
	if err := ValidateTraePNG(payload); err != nil {
		return nil, key, err
	}
	return &TraeMediaImage{
		MimeType: "image/png",
		Data:     base64.StdEncoding.EncodeToString(payload),
	}, key, nil
}

func (a *TraeAdapter) Render(session *adapter.Session) ([]byte, error) {
	if session == nil {
		return nil, fmt.Errorf("%s: nil session", a.id)
	}
	sessID := session.ID
	if sessID == "" {
		sessID = uuid.NewString()
	}
	nowUnix := time.Now().UTC().Unix()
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
		tsUnix := nowUnix
		if t, err := time.Parse(time.RFC3339, ev.Timestamp); err == nil {
			tsUnix = t.Unix()
		}
		switch ev.Kind {
		case adapter.EventUserPrompt, adapter.EventUserInterjection:
			contentJSON, _ := json.Marshal([]map[string]any{{"type": "text", "text_content": ev.Text}})
			if err := writeLine(map[string]any{
				"table": "chat_message",
				"data": map[string]any{
					"session_id":    sessID,
					"message_id":    fmt.Sprintf("msg_%d", i+1),
					"message_index": i + 1,
					"role":          "user",
					"cwd":           session.Cwd,
					"content":       string(contentJSON),
					"created_at":    tsUnix,
					"deleted_at":    0,
					"is_archived":   0,
				},
			}); err != nil {
				return nil, err
			}
		case adapter.EventAssistantReply:
			contentJSON, _ := json.Marshal([]map[string]any{{"type": "text", "text_content": ev.Text}})
			if err := writeLine(map[string]any{
				"table": "chat_message",
				"data": map[string]any{
					"session_id":    sessID,
					"message_id":    fmt.Sprintf("msg_%d", i+1),
					"message_index": i + 1,
					"role":          "assistant",
					"cwd":           session.Cwd,
					"content":       string(contentJSON),
					"created_at":    tsUnix,
					"deleted_at":    0,
					"is_archived":   0,
				},
			}); err != nil {
				return nil, err
			}
		case adapter.EventToolUse, adapter.EventFileEdit:
			if err := writeLine(map[string]any{
				"table": "chat_message_task",
				"data": map[string]any{
					"session_id":  sessID,
					"task_type":   firstNonEmpty(ev.Tool, "task"),
					"content":     ev.Text,
					"created_at":  tsUnix,
					"deleted_at":  0,
					"is_archived": 0,
				},
			}); err != nil {
				return nil, err
			}
		}
	}
	if buf.Len() == 0 {
		if err := writeLine(map[string]any{
			"type": "session",
			"id":   sessID,
			"cwd":  session.Cwd,
		}); err != nil {
			return nil, err
		}
	}
	return buf.Bytes(), nil
}

func (a *TraeAdapter) Install(session *adapter.Session, raw []byte, sourceRuntime string, cwd string) (*adapter.Installed, error) {
	if session == nil && len(raw) == 0 {
		return nil, fmt.Errorf("%s: empty session and raw", a.id)
	}
	if session == nil && sourceRuntime != a.id {
		parsed, err := a.Parse(raw)
		if err != nil {
			return nil, err
		}
		if len(parsed.Events) == 0 && parsed.ID == "" {
			return nil, fmt.Errorf("%s: unable to parse raw session", a.id)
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
	root, err := a.HomeDir()
	if err != nil {
		return nil, err
	}
	sessDir := filepath.Join(root, "sessions")
	if err := os.MkdirAll(sessDir, 0o700); err != nil {
		return nil, err
	}
	var data []byte
	if sourceRuntime == a.id && len(raw) > 0 {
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
		Runtime:   a.id,
		SessionID: id,
		Path:      outPath,
		Cwd:       targetCwd,
	}, nil
}

func (a *TraeAdapter) RecordClass(record map[string]any) adapter.RecordClass {
	if record == nil {
		return adapter.RecordUnknown
	}
	switch strVal(record["table"]) {
	case "chat_message", "chat_message_task", "chat_turn", "history_v2":
		return adapter.RecordContent
	case "chat_requirement", "task", "agent_run":
		return adapter.RecordMetadata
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
