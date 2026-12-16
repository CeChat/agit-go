// Package meta defines session metadata (aligned with AgentGit storage layout v1)
// and Ed25519 signing/verification backed by a per-machine signing key stored in
// $AGIT_HOME/keys/signing.key.
package meta

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/CeChat/agit-go/internal/infra"
)

const (
	// CurrentVersion is the v1 session metadata schema version.
	CurrentVersion = 1
	signingKeyFile = "signing.key"

	// IDPrefix is the prefix of a version or session identity (`agit-` + 40 lowercase hex).
	IDPrefix = "agit-"
	// IDHexLen is the hex width of a version/session identity (matches Git SHA-1).
	IDHexLen = 40
	// EventIDHexLen is the hex width of a v1 content-addressed event ID.
	EventIDHexLen = 40

	// FilePath is the repository-relative path of session metadata.
	FilePath = "session/meta.json"
	// MaxBytes is the maximum size of session/meta.json accepted by the Hub (1 MiB).
	MaxBytes = 1024 * 1024

	// LogFile is the v1 event-id sequence file at the repository root.
	LogFile = "LOG"
	// ViewFile is the v1 resume VIEW event-id sequence file at the repository root.
	ViewFile = "VIEW"
	// LegacyLogFile is the v0 envelope JSONL file (read-only compatibility).
	LegacyLogFile = "session/log.jsonl"
	// LegacyViewFile is the v0 VIEW JSONL file (read-only compatibility).
	LegacyViewFile = "session/VIEW"
	// EventsDir is the root directory of v1 content-addressed event objects.
	EventsDir = "events"
	// AttrsFile is the Git attributes file protecting v1 content-addressed bytes.
	AttrsFile = ".gitattributes"
)

// LayoutVersion identifies the repository storage layout version in session/meta.json.
// Missing layout defaults to LayoutV0 for backward compatibility with legacy repos;
// every newly written metadata file explicitly records LayoutV1 ("v1").
type LayoutVersion string

const (
	LayoutV0      LayoutVersion = "v0"
	LayoutV1      LayoutVersion = "v1"
	CurrentLayout LayoutVersion = LayoutV1
)

// LineKind distinguishes a session branch from a file-only branch.
type LineKind string

const (
	LineSession LineKind = "session"
	LineFile    LineKind = "file"
)

// CommitKind classifies the commit recorded by session/meta.json.
type CommitKind string

const (
	KindTurn    CommitKind = "turn"
	KindMerge   CommitKind = "merge"
	KindView    CommitKind = "view"
	KindFile    CommitKind = "file"
	KindArchive CommitKind = "archive"
)

// Completeness describes confidence in the code anchor recorded at commit time.
type Completeness string

const (
	CompletenessExact   Completeness = "exact"
	CompletenessPartial Completeness = "partial"
	CompletenessUnknown Completeness = "unknown"
)

// WorktreeStatus summarizes the observed working tree state at capture time.
type WorktreeStatus string

const (
	WorktreeClean      WorktreeStatus = "clean"
	WorktreeDirty      WorktreeStatus = "dirty"
	WorktreeConflicted WorktreeStatus = "conflicted"
	WorktreeUnknown    WorktreeStatus = "unknown"
)

// CwdState is the bounded working-tree summary observed when a turn commit is recorded.
type CwdState struct {
	Origin       string         `json:"origin,omitempty"`
	Head         string         `json:"head,omitempty"`
	Branch       string         `json:"branch,omitempty"`
	Worktree     WorktreeStatus `json:"worktree,omitempty"`
	Staged       uint32         `json:"staged,omitempty"`
	Unstaged     uint32         `json:"unstaged,omitempty"`
	Untracked    uint32         `json:"untracked,omitempty"`
	Conflicted   uint32         `json:"conflicted,omitempty"`
	StatusDigest string         `json:"status_digest,omitempty"`
}

// CaptureOrigin identifies the runtime session whose capture opened a session line.
type CaptureOrigin struct {
	Runtime string `json:"runtime"`
	Session string `json:"session"`
}

// SessionMeta captures session metadata aligned with Rust AgentGit storage layout v1
// (`session/meta.json`), while retaining legacy/local Go fields for backward compatibility.
type SessionMeta struct {
	// Canonical AgentGit storage layout v1 fields:
	Layout               LayoutVersion    `json:"layout,omitempty"`
	Line                 LineKind         `json:"line,omitempty"`
	Session              string           `json:"session,omitempty"`
	SessionPrivacy       *SessionPrivacy  `json:"session_privacy,omitempty"`
	CommitterAccount     *AccountIdentity `json:"committer_account,omitempty"`
	ForkOrigin           *ForkOrigin      `json:"fork_origin,omitempty"`
	SourceRef            string           `json:"source_ref,omitempty"`
	SourceCommit         string           `json:"source_commit,omitempty"`
	Runtime              string           `json:"runtime,omitempty"`
	Cwd                  string           `json:"cwd,omitempty"`
	Code                 string           `json:"code,omitempty"`
	CwdState             *CwdState        `json:"cwd_state,omitempty"`
	Kind                 CommitKind       `json:"kind,omitempty"`
	Turn                 int              `json:"turn,omitempty"`
	Completeness         Completeness     `json:"completeness,omitempty"`
	Milestone            string           `json:"milestone,omitempty"`
	Title                string           `json:"title,omitempty"`
	BaselineBytes        *uint64          `json:"baseline_bytes,omitempty"`
	RuntimeInstances     []string         `json:"runtime_instances,omitempty"`
	CwdIsAgentRepository bool             `json:"cwd_is_agent_repository,omitempty"`
	Capture              *CaptureOrigin   `json:"capture,omitempty"`

	// Legacy / local Go metadata fields (omitempty so clean v1 files stay minimal unless populated):
	Version      int    `json:"version,omitempty"`
	SessionID    string `json:"session_id,omitempty"`
	Author       string `json:"author,omitempty"`
	Repo         string `json:"repo,omitempty"`
	Branch       string `json:"branch,omitempty"`
	TurnCount    int    `json:"turn_count,omitempty"`
	EventCount   int    `json:"event_count,omitempty"`
	HeadTurnHash string `json:"head_turn_hash,omitempty"`
	CreatedAt    string `json:"created_at,omitempty"`
	UpdatedAt    string `json:"updated_at,omitempty"`
	Signature    string `json:"signature,omitempty"`
	PublicKey    string `json:"public_key,omitempty"`
}

// EffectiveLayout returns the normalized layout version (empty defaults to LayoutV0).
func (m *SessionMeta) EffectiveLayout() LayoutVersion {
	if m == nil || m.Layout == "" {
		return LayoutV0
	}
	return m.Layout
}

// EffectiveLine returns the normalized branch line kind (empty defaults to LineSession).
func (m *SessionMeta) EffectiveLine() LineKind {
	if m == nil || m.Line == "" {
		return LineSession
	}
	return m.Line
}

// IsFileLine reports whether this metadata declares a file line.
func (m *SessionMeta) IsFileLine() bool {
	return m.EffectiveLine() == LineFile
}

// IsSessionLine reports whether this metadata declares a session line.
func (m *SessionMeta) IsSessionLine() bool {
	return m.EffectiveLine() == LineSession
}

// NewV1 creates a canonical v1 session-line metadata record.
func NewV1(session, runtime, cwd string) *SessionMeta {
	return &SessionMeta{
		Layout:  CurrentLayout,
		Line:    LineSession,
		Session: session,
		Runtime: runtime,
		Cwd:     cwd,
		Kind:    KindTurn,
	}
}

// NewFileLine creates the birth metadata for a v1 file line (e.g. main on init).
func NewFileLine() *SessionMeta {
	return &SessionMeta{
		Layout: CurrentLayout,
		Line:   LineFile,
		Kind:   KindFile,
	}
}

// NewSessionLine creates an unclaimed v1 session-line declaration before its first turn.
func NewSessionLine(runtime, cwd string) *SessionMeta {
	return &SessionMeta{
		Layout:  CurrentLayout,
		Line:    LineSession,
		Runtime: runtime,
		Cwd:     cwd,
		Kind:    KindFile,
	}
}

// IsEventID reports whether id is exactly 40 lowercase hex characters.
func IsEventID(id string) bool {
	if len(id) != EventIDHexLen {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

// IsBareID reports whether s is `agit-` followed by exactly 40 lowercase hex characters.
func IsBareID(s string) bool {
	if !strings.HasPrefix(s, IDPrefix) {
		return false
	}
	return IsEventID(strings.TrimPrefix(s, IDPrefix))
}

// EventPath returns the v1 sharded repository path for a 40-hex event ID:
// `events/a/b/c/d/<event-id>`.
func EventPath(eventID string) (string, error) {
	if !IsEventID(eventID) {
		return "", fmt.Errorf("event id must be exactly %d lowercase hex characters; got %q", EventIDHexLen, eventID)
	}
	return fmt.Sprintf("%s/%c/%c/%c/%c/%s", EventsDir, eventID[0], eventID[1], eventID[2], eventID[3], eventID), nil
}

// SessionHash computes the deterministic root session identity:
// `agit-` + hex(SHA256(cwd || 0x00 || transcript))[0:40].
func SessionHash(cwd string, transcript []byte) string {
	h := sha256.New()
	_, _ = h.Write([]byte(cwd))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write(transcript)
	return IDPrefix + hex.EncodeToString(h.Sum(nil))[:IDHexLen]
}

// MintSessionID generates a new random session identity (`agit-` + 40 lowercase hex).
func MintSessionID() string {
	var buf [20]byte
	_, _ = rand.Read(buf[:])
	return IDPrefix + hex.EncodeToString(buf[:])
}

// IDFromSHA turns a 40-char git commit SHA into an `agit-<sha>` version ID.
func IDFromSHA(sha string) string {
	return IDPrefix + sha
}

// SHAFromID strips the `agit-` prefix from a version ID.
func SHAFromID(id string) (string, bool) {
	if !strings.HasPrefix(id, IDPrefix) {
		return "", false
	}
	return strings.TrimPrefix(id, IDPrefix), true
}

// IsStoragePath reports whether path is owned by the storage format in layout v1.
func IsStoragePath(path string) bool {
	switch path {
	case FilePath, LogFile, ViewFile, LegacyLogFile, LegacyViewFile, EventsDir:
		return true
	}
	return strings.HasPrefix(path, EventsDir+"/")
}

// IsStoragePathFor reports whether path is owned by the storage format at the given layout.
func IsStoragePathFor(layout LayoutVersion, path string) bool {
	if layout == LayoutV1 {
		return IsStoragePath(path)
	}
	return path == FilePath || path == LegacyLogFile || path == LegacyViewFile
}

// Validate checks the canonical AgentGit meta invariants.
func Validate(m *SessionMeta) error {
	if m == nil {
		return errors.New("nil session metadata")
	}
	if m.SessionPrivacy != nil {
		if !m.IsSessionLine() {
			return errors.New("file lines cannot own session privacy")
		}
		if err := m.SessionPrivacy.Validate(); err != nil {
			return err
		}
	}
	if m.CommitterAccount != nil {
		if err := m.CommitterAccount.Validate(); err != nil {
			return err
		}
	}
	if m.ForkOrigin != nil {
		if !m.IsSessionLine() {
			return errors.New("file lines cannot carry a fork origin")
		}
		if err := m.ForkOrigin.Validate(); err != nil {
			return err
		}
	}
	if m.SourceRef != "" || m.SourceCommit != "" {
		if !m.IsSessionLine() {
			return errors.New("file lines cannot carry a fork source")
		}
	}
	if m.Kind == KindArchive {
		if !m.IsSessionLine() || m.Session == "" || m.EffectiveLayout() != LayoutV1 {
			return errors.New("an archive requires a claimed session line in storage layout v1")
		}
	}
	if m.IsFileLine() {
		if m.Session != "" {
			return fmt.Errorf("a file line never claims a session; got %q", m.Session)
		}
		return nil
	}
	if m.Session == "" {
		// Unclaimed newborn session line.
		return nil
	}
	if !IsBareID(m.Session) {
		return fmt.Errorf("session must be `agit-` + 40 lowercase hex; got %q", m.Session)
	}
	if strings.TrimSpace(m.Runtime) == "" {
		return errors.New("a claimed session line must record its runtime")
	}
	return nil
}

// MarshalV1 validates m and serializes it as pretty-printed UTF-8 JSON with a single
// trailing newline (HTML escaping disabled to match Rust serde_json::to_string_pretty).
func MarshalV1(m *SessionMeta) ([]byte, error) {
	if err := Validate(m); err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(m); err != nil {
		return nil, fmt.Errorf("marshal session metadata: %w", err)
	}
	if buf.Len() > MaxBytes {
		return nil, fmt.Errorf("session metadata would be %d bytes, over the %d-byte Hub limit", buf.Len(), MaxBytes)
	}
	return buf.Bytes(), nil
}

// SigningKeyPath returns $AGIT_HOME/keys/signing.key.
func SigningKeyPath() (string, error) {
	dir, err := infra.KeysDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, signingKeyFile), nil
}

// LoadOrGenerateKey loads the machine Ed25519 signing key from
// $AGIT_HOME/keys/signing.key, generating and persisting a new key with 0600
// permissions if it does not yet exist.
func LoadOrGenerateKey() (ed25519.PrivateKey, error) {
	path, err := SigningKeyPath()
	if err != nil {
		return nil, err
	}
	return LoadOrGenerateKeyAt(path)
}

// LoadOrGenerateKeyAt loads or creates an Ed25519 signing key at the given path
// with 0600 permissions.
func LoadOrGenerateKeyAt(path string) (ed25519.PrivateKey, error) {
	data, err := os.ReadFile(path)
	if err == nil {
		return parsePrivateKey(data)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read signing key %s: %w", path, err)
	}

	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate ed25519 key: %w", err)
	}

	encoded := hex.EncodeToString(priv.Seed()) + "\n"
	if err := infra.WriteStateFile(path, []byte(encoded)); err != nil {
		return nil, fmt.Errorf("write signing key %s: %w", path, err)
	}
	return priv, nil
}

// Sign signs m using the machine Ed25519 key in $AGIT_HOME/keys/signing.key,
// populating m.PublicKey and m.Signature (base64 standard encoding).
func Sign(m *SessionMeta) error {
	if m == nil {
		return errors.New("nil session metadata")
	}
	priv, err := LoadOrGenerateKey()
	if err != nil {
		return err
	}
	return SignWithKey(m, priv)
}

// SignWithKey signs m using the provided Ed25519 private key.
func SignWithKey(m *SessionMeta, priv ed25519.PrivateKey) error {
	if m == nil {
		return errors.New("nil session metadata")
	}
	if len(priv) != ed25519.PrivateKeySize {
		return fmt.Errorf("invalid ed25519 private key length %d", len(priv))
	}
	if m.Version == 0 {
		m.Version = CurrentVersion
	}

	pub := priv.Public().(ed25519.PublicKey)
	m.PublicKey = base64.StdEncoding.EncodeToString(pub)

	payload, err := signingPayload(m)
	if err != nil {
		return err
	}
	sig := ed25519.Sign(priv, payload)
	m.Signature = base64.StdEncoding.EncodeToString(sig)
	return nil
}

// Verify verifies m.Signature against m.PublicKey over the canonical metadata payload.
func Verify(m *SessionMeta) (bool, error) {
	if m == nil {
		return false, errors.New("nil session metadata")
	}
	if strings.TrimSpace(m.PublicKey) == "" {
		return false, errors.New("missing public_key")
	}
	if strings.TrimSpace(m.Signature) == "" {
		return false, errors.New("missing signature")
	}

	pubBytes, err := base64.StdEncoding.DecodeString(strings.TrimSpace(m.PublicKey))
	if err != nil {
		return false, fmt.Errorf("decode public_key: %w", err)
	}
	if len(pubBytes) != ed25519.PublicKeySize {
		return false, fmt.Errorf("invalid ed25519 public key length %d", len(pubBytes))
	}

	sigBytes, err := base64.StdEncoding.DecodeString(strings.TrimSpace(m.Signature))
	if err != nil {
		return false, fmt.Errorf("decode signature: %w", err)
	}
	if len(sigBytes) != ed25519.SignatureSize {
		return false, fmt.Errorf("invalid ed25519 signature length %d", len(sigBytes))
	}

	payload, err := signingPayload(m)
	if err != nil {
		return false, err
	}
	return ed25519.Verify(ed25519.PublicKey(pubBytes), payload, sigBytes), nil
}

// signingPayload produces a deterministic JSON representation of SessionMeta
// with Signature cleared (while retaining PublicKey so the key is bound to the signature).
func signingPayload(m *SessionMeta) ([]byte, error) {
	cp := *m
	cp.Signature = ""
	return json.Marshal(cp)
}

func parsePrivateKey(data []byte) (ed25519.PrivateKey, error) {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" {
		return nil, errors.New("empty signing key file")
	}
	raw, err := hex.DecodeString(trimmed)
	if err != nil {
		// Fall back to base64 if not hex.
		raw, err = base64.StdEncoding.DecodeString(trimmed)
		if err != nil {
			return nil, fmt.Errorf("decode signing key: %w", err)
		}
	}
	switch len(raw) {
	case ed25519.SeedSize:
		return ed25519.NewKeyFromSeed(raw), nil
	case ed25519.PrivateKeySize:
		return ed25519.PrivateKey(raw), nil
	default:
		return nil, fmt.Errorf("unexpected signing key size %d bytes", len(raw))
	}
}
