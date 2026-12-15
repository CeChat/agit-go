// Package storage implements content-addressed v1 session storage inside
// a Git repository working directory:
//
//	session/meta.json
//	session/manifest.json
//	session/raw.jsonl
//	session/events/<sha256>.json
package storage

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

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
)

// Manifest lists the ordered content-addressed event hashes for a stored session.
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

// WriteSession writes a normalized session, raw JSONL transcript, content-addressed
// event files, manifest, and session metadata into repoDir/session/.
func WriteSession(repoDir string, session *adapter.Session, raw []byte, m *meta.SessionMeta) (*Manifest, error) {
	if repoDir == "" {
		return nil, errors.New("empty repository directory")
	}
	if session == nil {
		return nil, errors.New("nil session")
	}

	sessionDir := filepath.Join(repoDir, SessionDirName)
	eventsDir := filepath.Join(sessionDir, EventsDirName)
	if err := os.MkdirAll(eventsDir, 0o755); err != nil {
		return nil, fmt.Errorf("create session events dir: %w", err)
	}

	turns := turn.Split(session)
	headHash := turn.HeadHash(turns)

	hashes := make([]string, 0, len(session.Events))
	written := make(map[string]bool, len(session.Events))

	for i, ev := range session.Events {
		h := transcript.HashEvent(ev)
		hashes = append(hashes, h)

		if written[h] {
			continue
		}
		written[h] = true

		evPath := filepath.Join(eventsDir, h+".json")
		// Content-addressed: avoid rewriting identical immutable objects if present.
		if _, err := os.Stat(evPath); errors.Is(err, os.ErrNotExist) {
			// Store canonical event without machine-specific Line numbers.
			cleanEv := adapter.Event{
				Kind:      ev.Kind,
				Text:      ev.Text,
				Timestamp: ev.Timestamp,
				Paths:     ev.Paths,
				Tool:      ev.Tool,
			}
			b, err := json.MarshalIndent(cleanEv, "", "  ")
			if err != nil {
				return nil, fmt.Errorf("marshal event %d: %w", i, err)
			}
			b = append(b, '\n')
			if err := writeFileAtomic(evPath, b, 0o644); err != nil {
				return nil, fmt.Errorf("write event %s: %w", h, err)
			}
		}
	}

	// Write raw.jsonl (fallback to canonical JSONL when raw is empty).
	rawData := raw
	if len(rawData) == 0 {
		envs := transcript.FromSession(session)
		var err error
		rawData, err = transcript.EncodeJSONL(envs)
		if err != nil {
			return nil, fmt.Errorf("encode fallback raw jsonl: %w", err)
		}
	}
	rawPath := filepath.Join(sessionDir, RawFileName)
	if err := writeFileAtomic(rawPath, rawData, 0o644); err != nil {
		return nil, fmt.Errorf("write raw.jsonl: %w", err)
	}

	manifest := &Manifest{
		Version:     LayoutVersion,
		SessionID:   session.ID,
		Runtime:     session.Runtime,
		Cwd:         session.Cwd,
		Title:       session.Title,
		Model:       session.Model,
		TurnCount:   len(turns),
		EventCount:  len(session.Events),
		HeadHash:    headHash,
		EventHashes: hashes,
		RawSHA256:   transcript.HashBytes(rawData),
	}
	manifestBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal manifest: %w", err)
	}
	manifestBytes = append(manifestBytes, '\n')
	if err := writeFileAtomic(filepath.Join(sessionDir, ManifestFileName), manifestBytes, 0o644); err != nil {
		return nil, fmt.Errorf("write manifest.json: %w", err)
	}

	if m == nil {
		m = &meta.SessionMeta{}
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
	if m.Cwd == "" {
		m.Cwd = session.Cwd
	}
	if m.Title == "" {
		m.Title = session.Title
	}
	m.TurnCount = len(turns)
	m.EventCount = len(session.Events)
	m.HeadTurnHash = headHash

	metaBytes, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal meta: %w", err)
	}
	metaBytes = append(metaBytes, '\n')
	if err := writeFileAtomic(filepath.Join(sessionDir, MetaFileName), metaBytes, 0o644); err != nil {
		return nil, fmt.Errorf("write meta.json: %w", err)
	}

	return manifest, nil
}

// ReadSession loads the stored session, metadata, and raw JSONL bytes from repoDir/session/.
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

	return sess, &m, raw, nil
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
