// Package storage implements AgentGit storage layout v1 inside a Git repository
// working directory, while preserving backward-compatible reading of Rust v0
// and legacy Go layouts:
//
//	Layout v1 (written):
//	  session/meta.json             session metadata with "layout": "v1"
//	  LOG                           ordered 40-hex event IDs (one per line, LF)
//	  VIEW                          resume VIEW 40-hex event IDs (subset of LOG)
//	  events/a/b/c/d/<event-id>     canonical single-line WireEnvelope + LF
//	  .gitattributes                managed v1 byte-stability rules
//
//	Legacy layouts (read-only backward compatibility):
//	  Rust v0: session/meta.json + session/log.jsonl (+ session/VIEW)
//	  Go legacy: session/meta.json + session/manifest.json + session/raw.jsonl + session/events/<sha256>.json
package storage

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/CeChat/agit-go/internal/adapter"
	"github.com/CeChat/agit-go/internal/domain/meta"
	"github.com/CeChat/agit-go/internal/domain/transcript"
	"github.com/CeChat/agit-go/internal/domain/turn"
)

const (
	// LayoutVersion is the v1 storage format version.
	LayoutVersion = 1

	SessionDirName   = "session"
	MetaFileName     = "meta.json"
	ManifestFileName = "manifest.json"
	RawFileName      = "raw.jsonl"
	EventsDirName    = "events"

	// MaxSequenceEvents is the maximum number of entries allowed in LOG/VIEW.
	MaxSequenceEvents = 1_000_000

	legacyAttrsBegin = "# agit:storage-v1 begin"
	legacyAttrsEnd   = "# agit:storage-v1 end"
	defaultsBegin    = "# agit:storage-v1 defaults begin"
	defaultsEnd      = "# agit:storage-v1 defaults end"
	objectsBegin     = "# agit:storage-v1 objects begin"
	objectsEnd       = "# agit:storage-v1 objects end"

	defaultsContent = "# agit:storage-v1 defaults begin\n" +
		"# Normalize ordinary text to LF.\n" +
		"* text=auto eol=lf\n" +
		"# agit:storage-v1 defaults end\n"

	objectsContent = "# agit:storage-v1 objects begin\n" +
		"# Content-addressed data must remain byte-for-byte stable.\n" +
		"LOG        -text -merge\n" +
		"VIEW       -text -merge\n" +
		"events/**  -text -merge -diff\n" +
		"# agit:storage-v1 objects end\n"
)

// Manifest summarizes the ordered content-addressed event IDs for a stored session.
type Manifest struct {
	Version     int      `json:"version"`
	SessionID   string   `json:"session_id"`
	Runtime     string   `json:"runtime"`
	Cwd         string   `json:"cwd,omitempty"`
	Title       string   `json:"title,omitempty"`
	Model       string   `json:"model,omitempty"`
	TurnCount   int      `json:"turn_count"`
	EventCount  int      `json:"event_count"`
	HeadHash    string   `json:"head_hash,omitempty"`
	EventHashes []string `json:"event_hashes"`
	RawSHA256   string   `json:"raw_sha256,omitempty"`
}

// ParseSequence strictly parses a v1 LOG or VIEW sequence file.
// An empty file is valid; every line of a non-empty file must be 40 lowercase hex
// characters and the file must end with LF.
func ParseSequence(text string) ([]string, error) {
	if text == "" {
		return nil, nil
	}
	if !strings.HasSuffix(text, "\n") {
		return nil, errors.New("event sequence must end with LF")
	}
	body := strings.TrimSuffix(text, "\n")
	lines := strings.Split(body, "\n")
	if len(lines) > MaxSequenceEvents {
		return nil, fmt.Errorf("event sequence exceeds %d entries", MaxSequenceEvents)
	}
	ids := make([]string, 0, len(lines))
	for i, id := range lines {
		if !meta.IsEventID(id) {
			return nil, fmt.Errorf("event sequence line %d must be exactly 40 lowercase hex characters; got %q", i+1, id)
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// SequenceText encodes an ordered slice of 40-hex event IDs into canonical LOG/VIEW bytes.
func SequenceText(ids []string) (string, error) {
	if len(ids) > MaxSequenceEvents {
		return "", fmt.Errorf("event sequence exceeds %d entries", MaxSequenceEvents)
	}
	var b strings.Builder
	b.Grow(len(ids) * (meta.EventIDHexLen + 1))
	for i, id := range ids {
		if !meta.IsEventID(id) {
			return "", fmt.Errorf("invalid event id at index %d: %q", i, id)
		}
		b.WriteString(id)
		b.WriteByte('\n')
	}
	return b.String(), nil
}

// AttributesText normalizes the agit-managed v1 `.gitattributes` blocks while
// preserving any unrelated user rules between defaults and objects.
func AttributesText(existing string) (string, error) {
	blocks := [][2]string{
		{legacyAttrsBegin, legacyAttrsEnd},
		{defaultsBegin, defaultsEnd},
		{objectsBegin, objectsEnd},
	}
	for _, blk := range blocks {
		if err := validateAttrBlocks(existing, blk[0], blk[1]); err != nil {
			return "", err
		}
	}
	unrelated := existing
	for _, blk := range blocks {
		unrelated = removeAttrBlock(unrelated, blk[0], blk[1])
	}
	unrelated = strings.Trim(unrelated, "\r\n")
	if unrelated == "" {
		return defaultsContent + "\n" + objectsContent, nil
	}
	return defaultsContent + "\n" + unrelated + "\n\n" + objectsContent, nil
}

func validateAttrBlocks(text, begin, end string) error {
	cursor := 0
	open := false
	for cursor < len(text) {
		relBegin := strings.Index(text[cursor:], begin)
		relEnd := strings.Index(text[cursor:], end)
		if relBegin < 0 && relEnd < 0 {
			break
		}
		isBegin := false
		pos := 0
		switch {
		case relBegin >= 0 && relEnd < 0:
			isBegin = true
			pos = cursor + relBegin
		case relBegin < 0 && relEnd >= 0:
			isBegin = false
			pos = cursor + relEnd
		case relBegin < relEnd:
			isBegin = true
			pos = cursor + relBegin
		default:
			isBegin = false
			pos = cursor + relEnd
		}
		switch {
		case !open && isBegin:
			open = true
		case open && !isBegin:
			open = false
		case !open && !isBegin:
			return fmt.Errorf("managed attributes end marker %q has no begin", end)
		case open && isBegin:
			return fmt.Errorf("managed attributes begin marker %q is nested", begin)
		}
		if isBegin {
			cursor = pos + len(begin)
		} else {
			cursor = pos + len(end)
		}
	}
	if open {
		return fmt.Errorf("managed attributes begin marker %q has no end marker %q", begin, end)
	}
	return nil
}

func removeAttrBlock(text, begin, end string) string {
	for {
		start := strings.Index(text, begin)
		if start < 0 {
			return text
		}
		searchFrom := start + len(begin)
		relEnd := strings.Index(text[searchFrom:], end)
		endPos := len(text)
		if relEnd >= 0 {
			endPos = searchFrom + relEnd + len(end)
		}
		if endPos+1 < len(text) && text[endPos] == '\r' && text[endPos+1] == '\n' {
			endPos += 2
		} else if endPos < len(text) && text[endPos] == '\n' {
			endPos++
		}
		text = text[:start] + text[endPos:]
	}
}

// EnsureAttributes writes or updates `.gitattributes` with the v1 managed blocks.
func EnsureAttributes(repoDir string) (string, error) {
	if repoDir == "" {
		return "", errors.New("empty repository directory")
	}
	attrPath := filepath.Join(repoDir, meta.AttrsFile)
	existingBytes, err := os.ReadFile(attrPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("read %s: %w", meta.AttrsFile, err)
	}
	next, err := AttributesText(string(existingBytes))
	if err != nil {
		return "", err
	}
	if !bytes.Equal(existingBytes, []byte(next)) {
		if err := writeFileAtomic(attrPath, []byte(next), 0o644); err != nil {
			return "", fmt.Errorf("write %s: %w", meta.AttrsFile, err)
		}
	}
	return attrPath, nil
}

// WriteFileLine writes the v1 file-line form (`session/meta.json` with line="file",
// kind="file", layout="v1", plus `.gitattributes`).
func WriteFileLine(repoDir string) error {
	if repoDir == "" {
		return errors.New("empty repository directory")
	}
	sessionDir := filepath.Join(repoDir, SessionDirName)
	if err := os.MkdirAll(sessionDir, 0o755); err != nil {
		return fmt.Errorf("create session dir: %w", err)
	}
	metaBytes, err := meta.MarshalV1(meta.NewFileLine())
	if err != nil {
		return err
	}
	if err := writeFileAtomic(filepath.Join(sessionDir, MetaFileName), metaBytes, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", meta.FilePath, err)
	}
	if _, err := EnsureAttributes(repoDir); err != nil {
		return err
	}
	return nil
}

// WriteSnapshot writes canonical v1 LOG, VIEW, sharded events/a/b/c/d/<event-id>,
// and `.gitattributes` into repoDir. Every VIEW event ID must be reachable from LOG.
// Event files are add-only: existing files with identical bytes are skipped, and
// mismatched bytes under the same event ID return an error.
func WriteSnapshot(repoDir, logEnvelopes, viewEnvelopes string) ([]string, error) {
	if repoDir == "" {
		return nil, errors.New("empty repository directory")
	}

	logIDs, eventFiles, err := parseEnvelopeSequence("LOG", logEnvelopes)
	if err != nil {
		return nil, err
	}

	var viewIDs []string
	if logEnvelopes == viewEnvelopes {
		viewIDs = logIDs
	} else {
		var viewFiles map[string][]byte
		viewIDs, viewFiles, err = parseEnvelopeSequence("VIEW", viewEnvelopes)
		if err != nil {
			return nil, err
		}
		for relPath, viewBody := range viewFiles {
			logBody, ok := eventFiles[relPath]
			if !ok {
				return nil, fmt.Errorf("VIEW references event %s which is not reachable from LOG", relPath)
			}
			if !bytes.Equal(logBody, viewBody) {
				return nil, fmt.Errorf("event id collision for %s", relPath)
			}
		}
	}

	// Verify existing event objects before publishing any new bytes.
	for relPath, body := range eventFiles {
		fullPath := filepath.Join(repoDir, filepath.FromSlash(relPath))
		if existing, err := os.ReadFile(fullPath); err == nil {
			if !bytes.Equal(existing, body) {
				return nil, fmt.Errorf("existing event %s has different bytes", relPath)
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("read existing event %s: %w", relPath, err)
		}
	}

	// Publish immutable event objects first.
	for relPath, body := range eventFiles {
		fullPath := filepath.Join(repoDir, filepath.FromSlash(relPath))
		if _, err := os.Stat(fullPath); err == nil {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
			return nil, fmt.Errorf("create event shard dir: %w", err)
		}
		if err := writeFileAtomic(fullPath, body, 0o644); err != nil {
			return nil, fmt.Errorf("write event %s: %w", relPath, err)
		}
	}

	// Write LOG and VIEW sequences.
	logSeq, err := SequenceText(logIDs)
	if err != nil {
		return nil, err
	}
	viewSeq, err := SequenceText(viewIDs)
	if err != nil {
		return nil, err
	}
	if err := writeIfChanged(filepath.Join(repoDir, meta.LogFile), []byte(logSeq), 0o644); err != nil {
		return nil, fmt.Errorf("write %s: %w", meta.LogFile, err)
	}
	if err := writeIfChanged(filepath.Join(repoDir, meta.ViewFile), []byte(viewSeq), 0o644); err != nil {
		return nil, fmt.Errorf("write %s: %w", meta.ViewFile, err)
	}

	// Clean up legacy v0 / Go-custom session files so the v1 tree stays clean.
	for _, legacy := range []string{
		meta.LegacyLogFile,
		meta.LegacyViewFile,
		filepath.Join(SessionDirName, ManifestFileName),
		filepath.Join(SessionDirName, RawFileName),
	} {
		_ = os.Remove(filepath.Join(repoDir, legacy))
	}
	_ = os.RemoveAll(filepath.Join(repoDir, SessionDirName, EventsDirName))

	if _, err := EnsureAttributes(repoDir); err != nil {
		return nil, err
	}
	return logIDs, nil
}

func parseEnvelopeSequence(label, text string) ([]string, map[string][]byte, error) {
	if text == "" {
		return nil, map[string][]byte{}, nil
	}
	if !strings.HasSuffix(text, "\n") {
		return nil, nil, fmt.Errorf("%s envelope JSONL must end with LF", label)
	}
	body := strings.TrimSuffix(text, "\n")
	lines := strings.Split(body, "\n")
	if len(lines) > MaxSequenceEvents {
		return nil, nil, fmt.Errorf("%s exceeds %d events", label, MaxSequenceEvents)
	}
	ids := make([]string, 0, len(lines))
	files := make(map[string][]byte, len(lines))
	for i, raw := range lines {
		line := raw + "\n"
		id, err := transcript.EventID(line)
		if err != nil {
			return nil, nil, fmt.Errorf("invalid %s envelope at line %d: %w", label, i+1, err)
		}
		relPath, err := meta.EventPath(id)
		if err != nil {
			return nil, nil, err
		}
		if prev, exists := files[relPath]; exists && !bytes.Equal(prev, []byte(line)) {
			return nil, nil, fmt.Errorf("event id collision for %s", id)
		}
		files[relPath] = []byte(line)
		ids = append(ids, id)
	}
	return ids, files, nil
}

// WriteSession writes a session in canonical AgentGit storage layout v1:
// `session/meta.json` (with `"layout": "v1"`), `LOG`, `VIEW`, `events/a/b/c/d/<id>`,
// and `.gitattributes`.
func WriteSession(repoDir string, session *adapter.Session, raw []byte, m *meta.SessionMeta) (*Manifest, error) {
	if repoDir == "" {
		return nil, errors.New("empty repository directory")
	}
	if session == nil {
		return nil, errors.New("nil session")
	}

	sessionDir := filepath.Join(repoDir, SessionDirName)
	if err := os.MkdirAll(sessionDir, 0o755); err != nil {
		return nil, fmt.Errorf("create session dir: %w", err)
	}

	turns := turn.Split(session)
	headHash := turn.HeadHash(turns)

	if m == nil {
		m = &meta.SessionMeta{}
	}
	m.Layout = meta.CurrentLayout
	if m.Line == "" {
		m.Line = meta.LineSession
	}
	if m.Kind == "" {
		m.Kind = meta.KindTurn
	}
	if m.Version == 0 {
		m.Version = meta.CurrentVersion
	}
	if m.SessionID == "" {
		m.SessionID = session.ID
	}
	if m.Runtime == "" {
		m.Runtime = session.Runtime
	}
	if m.Runtime != "" {
		if norm, err := adapter.Normalize(m.Runtime); err == nil {
			m.Runtime = norm
		}
	}
	if m.Cwd == "" {
		m.Cwd = session.Cwd
	}
	if m.Title == "" {
		m.Title = session.Title
	}
	if m.Turn == 0 && len(turns) > 0 {
		m.Turn = len(turns)
	}
	m.TurnCount = len(turns)
	m.EventCount = len(session.Events)
	m.HeadTurnHash = headHash

	// Prepare raw JSONL lines to wrap into v1 WireEnvelopes.
	rawData, err := PrepareRawLines(session, raw, m.Runtime)
	if err != nil {
		return nil, err
	}

	// Ensure canonical v1 session identity (`agit-` + 40 lowercase hex).
	if m.IsSessionLine() {
		if !meta.IsBareID(m.Session) {
			if meta.IsBareID(session.ID) {
				m.Session = session.ID
			} else {
				m.Session = meta.SessionHash(m.Cwd, rawData)
			}
		}
		if m.Runtime == "" {
			return nil, errors.New("session runtime is required for layout v1")
		}
	}

	wrapped, err := transcript.WrapLines(string(rawData), m.Runtime, m.Session)
	if err != nil {
		return nil, fmt.Errorf("wrap v1 envelopes: %w", err)
	}

	logIDs, err := WriteSnapshot(repoDir, wrapped, wrapped)
	if err != nil {
		return nil, err
	}

	metaBytes, err := meta.MarshalV1(m)
	if err != nil {
		return nil, fmt.Errorf("marshal meta: %w", err)
	}
	if err := writeFileAtomic(filepath.Join(sessionDir, MetaFileName), metaBytes, 0o644); err != nil {
		return nil, fmt.Errorf("write meta.json: %w", err)
	}

	manifest := &Manifest{
		Version:     LayoutVersion,
		SessionID:   session.ID,
		Runtime:     m.Runtime,
		Cwd:         m.Cwd,
		Title:       m.Title,
		Model:       session.Model,
		TurnCount:   len(turns),
		EventCount:  len(session.Events),
		HeadHash:    headHash,
		EventHashes: logIDs,
		RawSHA256:   transcript.HashBytes(rawData),
	}
	if manifest.SessionID == "" {
		manifest.SessionID = m.Session
	}
	return manifest, nil
}

// PrepareRawLines returns LF-terminated JSONL bytes representing the session transcript.
// When raw contains parseable JSON lines that round-trip to events (either as IR events
// or via the runtime adapter, or when session.Events is empty), raw is preserved verbatim;
// otherwise canonical IR events from session.Events are serialized one per line.
func PrepareRawLines(session *adapter.Session, raw []byte, runtime string) ([]byte, error) {
	if len(raw) > 0 && hasParseableJSONLine(raw) {
		if session == nil || len(session.Events) == 0 {
			return raw, nil
		}
		if _, ok := tryParseIREvents(raw); ok {
			return raw, nil
		}
		rt := runtime
		if rt == "" {
			rt = session.Runtime
		}
		if rt != "" {
			if adp, err := adapter.Get(rt); err == nil {
				if parsed, err := adp.Parse(raw); err == nil && parsed != nil && len(parsed.Events) > 0 {
					return raw, nil
				}
			}
		}
	}
	if session == nil || len(session.Events) == 0 {
		return nil, nil
	}
	var buf bytes.Buffer
	for i, ev := range session.Events {
		cleanEv := adapter.Event{
			Kind:      ev.Kind,
			Text:      ev.Text,
			Timestamp: ev.Timestamp,
			Paths:     ev.Paths,
			Tool:      ev.Tool,
		}
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(cleanEv); err != nil {
			return nil, fmt.Errorf("encode event %d: %w", i, err)
		}
	}
	return buf.Bytes(), nil
}

func hasParseableJSONLine(raw []byte) bool {
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	scanner.Buffer(make([]byte, 0, 64*1024), 64*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		if _, err := transcript.CanonicalizeJSON([]byte(line)); err == nil {
			return true
		}
	}
	return false
}

// ReadSession loads the stored session, metadata, and unwrapped raw JSONL bytes
// from repoDir, supporting layout v1, Rust v0, and legacy Go manifest format.
func ReadSession(repoDir string) (*adapter.Session, *meta.SessionMeta, []byte, error) {
	if repoDir == "" {
		return nil, nil, nil, errors.New("empty repository directory")
	}

	sessionDir := filepath.Join(repoDir, SessionDirName)
	metaBytes, err := os.ReadFile(filepath.Join(sessionDir, MetaFileName))
	if err != nil {
		return nil, nil, nil, fmt.Errorf("read meta.json: %w", err)
	}
	var m meta.SessionMeta
	if err := json.Unmarshal(metaBytes, &m); err != nil {
		return nil, nil, nil, fmt.Errorf("parse meta.json: %w", err)
	}

	// 1. Layout v1: `LOG` + `VIEW` + `events/a/b/c/d/<event-id>`
	if m.EffectiveLayout() == meta.LayoutV1 {
		return readSessionV1(repoDir, &m)
	}

	// 2. Legacy Go layout: `session/manifest.json` + `session/events/<64hex>.json`
	if _, err := os.Stat(filepath.Join(sessionDir, ManifestFileName)); err == nil {
		return readSessionLegacyGo(repoDir, &m)
	}

	// 3. Rust v0 layout: `session/log.jsonl` (+ `session/VIEW`)
	if _, err := os.Stat(filepath.Join(repoDir, meta.LegacyLogFile)); err == nil {
		return readSessionV0(repoDir, &m)
	}

	// Fallback: check if LOG exists at repo root anyway.
	if _, err := os.Stat(filepath.Join(repoDir, meta.LogFile)); err == nil {
		return readSessionV1(repoDir, &m)
	}

	return nil, nil, nil, fmt.Errorf("read manifest.json: %w", os.ErrNotExist)
}

func readSessionV1(repoDir string, m *meta.SessionMeta) (*adapter.Session, *meta.SessionMeta, []byte, error) {
	if m.IsFileLine() {
		return &adapter.Session{
			ID:      m.SessionID,
			Runtime: m.Runtime,
			Cwd:     m.Cwd,
			Title:   m.Title,
		}, m, nil, nil
	}

	logBytes, err := os.ReadFile(filepath.Join(repoDir, meta.LogFile))
	if err != nil {
		return nil, nil, nil, fmt.Errorf("read %s: %w", meta.LogFile, err)
	}
	logIDs, err := ParseSequence(string(logBytes))
	if err != nil {
		return nil, nil, nil, fmt.Errorf("parse %s: %w", meta.LogFile, err)
	}

	// Validate VIEW reachability if present.
	if viewBytes, err := os.ReadFile(filepath.Join(repoDir, meta.ViewFile)); err == nil {
		viewIDs, err := ParseSequence(string(viewBytes))
		if err != nil {
			return nil, nil, nil, fmt.Errorf("parse %s: %w", meta.ViewFile, err)
		}
		reachable := make(map[string]struct{}, len(logIDs))
		for _, id := range logIDs {
			reachable[id] = struct{}{}
		}
		for _, id := range viewIDs {
			if _, ok := reachable[id]; !ok {
				return nil, nil, nil, fmt.Errorf("VIEW references event %s not reachable from LOG", id)
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil, fmt.Errorf("read %s: %w", meta.ViewFile, err)
	}

	cache := make(map[string]*transcript.WireEnvelope, len(logIDs))
	var rawBuf bytes.Buffer
	for i, id := range logIDs {
		env, ok := cache[id]
		if !ok {
			relPath, err := meta.EventPath(id)
			if err != nil {
				return nil, nil, nil, err
			}
			evBytes, err := os.ReadFile(filepath.Join(repoDir, filepath.FromSlash(relPath)))
			if err != nil {
				return nil, nil, nil, fmt.Errorf("read event %d (%s): %w", i, id, err)
			}
			line := string(evBytes)
			parsed, err := transcript.ParseWireEnvelopeLine(line)
			if err != nil {
				return nil, nil, nil, fmt.Errorf("parse event %d (%s): %w", i, id, err)
			}
			actualID := transcript.CanonicalEventID(line)
			if actualID != id {
				return nil, nil, nil, fmt.Errorf("event %d hash mismatch: expected %s, got %s", i, id, actualID)
			}
			cache[id] = parsed
			env = parsed
		}
		rawBuf.Write(env.Content)
		rawBuf.WriteByte('\n')
	}

	raw := rawBuf.Bytes()
	sess := ReconstructSessionFromRaw(raw, m)
	return sess, m, raw, nil
}

func readSessionV0(repoDir string, m *meta.SessionMeta) (*adapter.Session, *meta.SessionMeta, []byte, error) {
	logBytes, err := os.ReadFile(filepath.Join(repoDir, meta.LegacyLogFile))
	if err != nil {
		return nil, nil, nil, fmt.Errorf("read %s: %w", meta.LegacyLogFile, err)
	}
	raw, err := UnwrapLegacyEnvelopes(string(logBytes))
	if err != nil {
		return nil, nil, nil, fmt.Errorf("parse %s: %w", meta.LegacyLogFile, err)
	}
	sess := ReconstructSessionFromRaw(raw, m)
	return sess, m, raw, nil
}

// UnwrapLegacyEnvelopes parses a v0 envelope JSONL file and returns the unwrapped
// canonical content lines.
func UnwrapLegacyEnvelopes(text string) ([]byte, error) {
	if text == "" {
		return nil, nil
	}
	var rawBuf bytes.Buffer
	scanner := bufio.NewScanner(strings.NewReader(text))
	scanner.Buffer(make([]byte, 0, 64*1024), 64*1024*1024)
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		line := scanner.Text()
		if line == "" {
			continue
		}
		env, err := transcript.ParseLegacyWireEnvelopeLine(line + "\n")
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", lineNo, err)
		}
		rawBuf.Write(env.Content)
		rawBuf.WriteByte('\n')
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return rawBuf.Bytes(), nil
}

// ReconstructSessionFromRaw builds an *adapter.Session from unwrapped JSONL content
// lines and session metadata. It handles both canonical IR event JSONL and native
// runtime transcript JSONL via the registered adapter.
func ReconstructSessionFromRaw(raw []byte, m *meta.SessionMeta) *adapter.Session {
	sess := &adapter.Session{}
	if m != nil {
		sess.ID = m.SessionID
		if sess.ID == "" {
			sess.ID = m.Session
		}
		sess.Runtime = m.Runtime
		sess.Cwd = m.Cwd
		sess.Title = m.Title
	}

	if len(raw) > 0 {
		if irEvents, ok := tryParseIREvents(raw); ok {
			sess.Events = irEvents
		} else if sess.Runtime != "" {
			if adp, err := adapter.Get(sess.Runtime); err == nil {
				if parsed, err := adp.Parse(raw); err == nil && parsed != nil {
					sess.Events = parsed.Events
					if sess.ID == "" {
						sess.ID = parsed.ID
					}
					if sess.Cwd == "" {
						sess.Cwd = parsed.Cwd
					}
					if sess.Title == "" {
						sess.Title = parsed.Title
					}
					if sess.Model == "" {
						sess.Model = parsed.Model
					}
				}
			}
		}
	}

	if m != nil {
		if m.SessionID == "" && sess.ID != "" {
			m.SessionID = sess.ID
		}
		if len(sess.Events) > 0 {
			turns := turn.Split(sess)
			if m.TurnCount == 0 {
				m.TurnCount = len(turns)
			}
			if m.EventCount == 0 {
				m.EventCount = len(sess.Events)
			}
			if m.HeadTurnHash == "" {
				m.HeadTurnHash = turn.HeadHash(turns)
			}
		}
	}
	return sess
}

func tryParseIREvents(raw []byte) ([]adapter.Event, bool) {
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	scanner.Buffer(make([]byte, 0, 64*1024), 64*1024*1024)
	var events []adapter.Event
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var ev adapter.Event
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			return nil, false
		}
		if !isKnownEventKind(ev.Kind) {
			return nil, false
		}
		events = append(events, ev)
	}
	if err := scanner.Err(); err != nil || len(events) == 0 {
		return nil, false
	}
	return events, true
}

func isKnownEventKind(k adapter.EventKind) bool {
	switch k {
	case adapter.EventUserPrompt,
		adapter.EventUserInterjection,
		adapter.EventAssistantReply,
		adapter.EventToolUse,
		adapter.EventToolResult,
		adapter.EventFileEdit,
		adapter.EventCompactFiltered,
		adapter.EventCompactSummary,
		adapter.EventTurnEnd,
		adapter.EventOther:
		return true
	default:
		return false
	}
}

func readSessionLegacyGo(repoDir string, m *meta.SessionMeta) (*adapter.Session, *meta.SessionMeta, []byte, error) {
	sessionDir := filepath.Join(repoDir, SessionDirName)

	manifestBytes, err := os.ReadFile(filepath.Join(sessionDir, ManifestFileName))
	if err != nil {
		return nil, nil, nil, fmt.Errorf("read manifest.json: %w", err)
	}
	var manifest Manifest
	if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
		return nil, nil, nil, fmt.Errorf("parse manifest.json: %w", err)
	}

	eventsDir := filepath.Join(sessionDir, EventsDirName)
	cache := make(map[string]adapter.Event, len(manifest.EventHashes))
	events := make([]adapter.Event, 0, len(manifest.EventHashes))

	for i, h := range manifest.EventHashes {
		if !isValidSHA256Hex(h) {
			return nil, nil, nil, fmt.Errorf("invalid event %d hash %q: must be 64-char lowercase hex", i, h)
		}
		if cached, ok := cache[h]; ok {
			events = append(events, cached)
			continue
		}
		evPath := filepath.Join(eventsDir, h+".json")
		evBytes, err := os.ReadFile(evPath)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("read event %d (%s): %w", i, h, err)
		}
		var ev adapter.Event
		if err := json.Unmarshal(evBytes, &ev); err != nil {
			return nil, nil, nil, fmt.Errorf("parse event %d (%s): %w", i, h, err)
		}
		actualHash := transcript.HashEvent(ev)
		if actualHash != h {
			return nil, nil, nil, fmt.Errorf("event %d hash mismatch: expected %s, got %s", i, h, actualHash)
		}
		cache[h] = ev
		events = append(events, ev)
	}

	var raw []byte
	rawBytes, err := os.ReadFile(filepath.Join(sessionDir, RawFileName))
	if err == nil {
		if manifest.RawSHA256 != "" {
			actualRawHash := transcript.HashBytes(rawBytes)
			if actualRawHash != manifest.RawSHA256 {
				return nil, nil, nil, fmt.Errorf("raw.jsonl hash mismatch: expected %s, got %s", manifest.RawSHA256, actualRawHash)
			}
		}
		raw = rawBytes
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil, fmt.Errorf("read raw.jsonl: %w", err)
	}

	sess := &adapter.Session{
		ID:      manifest.SessionID,
		Runtime: manifest.Runtime,
		Cwd:     manifest.Cwd,
		Title:   manifest.Title,
		Model:   manifest.Model,
		Events:  events,
	}
	if sess.ID == "" {
		sess.ID = m.SessionID
	}
	if sess.Runtime == "" {
		sess.Runtime = m.Runtime
	}
	if sess.Cwd == "" {
		sess.Cwd = m.Cwd
	}
	if sess.Title == "" {
		sess.Title = m.Title
	}

	return sess, m, raw, nil
}

func writeIfChanged(path string, data []byte, perm os.FileMode) error {
	if existing, err := os.ReadFile(path); err == nil && bytes.Equal(existing, data) {
		return nil
	}
	return writeFileAtomic(path, data, perm)
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func isValidSHA256Hex(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}
