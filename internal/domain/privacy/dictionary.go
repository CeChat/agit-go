package privacy

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/CeChat/agit-go/internal/domain/secrets"
	"github.com/CeChat/agit-go/internal/infra"
)

const (
	dictFileName    = "redaction-dict.json"
	dictKeyFileName = "dictionary.key"
	dictFormatVer   = 1
	dictAAD         = "agit-redaction-dictionary-v1"
)

// DictEntry stores a single reversible redaction mapping (token <-> original secret).
type DictEntry struct {
	Token     string `json:"token"`
	Label     string `json:"label"`
	Origin    string `json:"origin,omitempty"`
	Original  string `json:"original,omitempty"`
	Masked    string `json:"masked,omitempty"`
	CreatedAt string `json:"created_at"`
}

type dictDiskFormat struct {
	Version  int       `json:"version"`
	Envelope *Envelope `json:"envelope"`
}

type dictPayload struct {
	Entries []DictEntry `json:"entries"`
}

// RedactionDictionary is an AES-256-GCM encrypted reversible redaction dictionary
// allowing deterministic placeholder replacement and local hydration back to original values.
// Safe for concurrent use.
type RedactionDictionary struct {
	mu       sync.RWMutex
	path     string
	key      []byte
	byToken  map[string]DictEntry
	byOrigin map[string]string // original -> token
}

// OpenDictionaryAt opens (or creates) the reversible redaction dictionary under agitHome.
func OpenDictionaryAt(agitHome string) (*RedactionDictionary, error) {
	if strings.TrimSpace(agitHome) == "" {
		return nil, errors.New("privacy: agitHome must not be empty")
	}
	keyPath := filepath.Join(agitHome, "keys", dictKeyFileName)
	key, err := loadOrCreateDeviceKey(keyPath)
	if err != nil {
		return nil, err
	}
	return OpenDictionary(filepath.Join(agitHome, dictFileName), key)
}

// OpenDictionary opens (or creates) an encrypted redaction dictionary at path using key.
func OpenDictionary(path string, key []byte) (*RedactionDictionary, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("privacy: dictionary path must not be empty")
	}
	if len(key) != KeySize {
		return nil, ErrInvalidKey
	}
	keyCopy := make([]byte, KeySize)
	copy(keyCopy, key)

	d := &RedactionDictionary{
		path:     path,
		key:      keyCopy,
		byToken:  make(map[string]DictEntry),
		byOrigin: make(map[string]string),
	}
	if err := d.loadLocked(); err != nil {
		return nil, err
	}
	return d, nil
}

// TokenFor returns a deterministic reversible placeholder token for original under label,
// persisting the mapping encrypted at rest if not already present.
func (d *RedactionDictionary) TokenFor(label, original, origin string) (string, error) {
	if original == "" {
		return "", errors.New("privacy: original secret value must not be empty")
	}
	label = sanitizeDictLabel(label)

	d.mu.Lock()
	defer d.mu.Unlock()

	if tok, ok := d.byOrigin[original]; ok {
		return tok, nil
	}

	tok := d.computeToken(label, original)
	entry := DictEntry{
		Token:     tok,
		Label:     label,
		Origin:    origin,
		Original:  original,
		Masked:    secrets.MaskSecret(original),
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
	}
	d.byToken[tok] = entry
	d.byOrigin[original] = tok

	if err := d.saveLocked(); err != nil {
		delete(d.byToken, tok)
		delete(d.byOrigin, original)
		return "", err
	}
	return tok, nil
}

// Lookup resolves a reversible placeholder token back to its original value.
func (d *RedactionDictionary) Lookup(token string) (string, bool) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	e, ok := d.byToken[token]
	if !ok {
		return "", false
	}
	return e.Original, true
}

// RedactText replaces all finding spans in text with deterministic reversible tokens
// persisted in the dictionary, returning the redacted text and number of replacements.
func (d *RedactionDictionary) RedactText(text string, findings []secrets.Finding, origin string) (string, int, error) {
	if text == "" || len(findings) == 0 {
		return text, 0, nil
	}
	sorted := make([]secrets.Finding, len(findings))
	copy(sorted, findings)
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].Start < sorted[j].Start
	})

	d.mu.Lock()
	defer d.mu.Unlock()

	var b strings.Builder
	b.Grow(len(text))
	cursor := 0
	count := 0
	dirty := false
	now := time.Now().UTC().Format(time.RFC3339)

	for _, f := range sorted {
		if f.Start < cursor || f.End > len(text) || f.Start >= f.End {
			continue
		}
		orig := text[f.Start:f.End]
		tok, ok := d.byOrigin[orig]
		if !ok {
			label := sanitizeDictLabel(f.RuleID)
			tok = d.computeToken(label, orig)
			d.byToken[tok] = DictEntry{
				Token:     tok,
				Label:     label,
				Origin:    origin,
				Original:  orig,
				Masked:    secrets.MaskSecret(orig),
				CreatedAt: now,
			}
			d.byOrigin[orig] = tok
			dirty = true
		}
		b.WriteString(text[cursor:f.Start])
		b.WriteString(tok)
		cursor = f.End
		count++
	}
	b.WriteString(text[cursor:])

	if dirty {
		if err := d.saveLocked(); err != nil {
			return "", 0, err
		}
	}
	return b.String(), count, nil
}

// HydrateText replaces all known reversible placeholder tokens in text with their
// original values from the dictionary.
func (d *RedactionDictionary) HydrateText(text string) string {
	if text == "" || !strings.Contains(text, "[REDACTED:") {
		return text
	}
	d.mu.RLock()
	defer d.mu.RUnlock()

	if len(d.byToken) == 0 {
		return text
	}
	pairs := make([]string, 0, len(d.byToken)*2)
	for tok, e := range d.byToken {
		pairs = append(pairs, tok, e.Original)
	}
	return strings.NewReplacer(pairs...).Replace(text)
}

// ListEntries returns metadata for all stored redaction entries with raw original values stripped.
func (d *RedactionDictionary) ListEntries() []DictEntry {
	d.mu.RLock()
	defer d.mu.RUnlock()

	out := make([]DictEntry, 0, len(d.byToken))
	for _, e := range d.byToken {
		e.Original = ""
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Token < out[j].Token })
	return out
}

// Len returns the number of entries in the dictionary.
func (d *RedactionDictionary) Len() int {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return len(d.byToken)
}

func (d *RedactionDictionary) computeToken(label, original string) string {
	mac := hmac.New(sha256.New, d.key)
	_, _ = mac.Write([]byte(label))
	_, _ = mac.Write([]byte{0})
	_, _ = mac.Write([]byte(original))
	tag := hex.EncodeToString(mac.Sum(nil)[:6])
	return fmt.Sprintf("[REDACTED:%s:%s]", label, tag)
}

func sanitizeDictLabel(label string) string {
	label = strings.ToUpper(strings.TrimSpace(label))
	if label == "" {
		return "SECRET"
	}
	var b strings.Builder
	for i := 0; i < len(label); i++ {
		c := label[i]
		if (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' {
			b.WriteByte(c)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

func (d *RedactionDictionary) loadLocked() error {
	raw, err := os.ReadFile(d.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("privacy: read dictionary %s: %w", d.path, err)
	}
	var disk dictDiskFormat
	if err := json.Unmarshal(raw, &disk); err != nil {
		return fmt.Errorf("privacy: parse dictionary: %w", err)
	}
	if disk.Version != dictFormatVer || disk.Envelope == nil {
		return fmt.Errorf("privacy: invalid dictionary format version %d", disk.Version)
	}
	plain, err := DecryptEnvelopeWithAAD(disk.Envelope, d.key, []byte(dictAAD))
	if err != nil {
		return fmt.Errorf("privacy: unlock dictionary: %w", err)
	}
	var payload dictPayload
	if err := json.Unmarshal(plain, &payload); err != nil {
		return fmt.Errorf("privacy: decode dictionary payload: %w", err)
	}
	for _, e := range payload.Entries {
		d.byToken[e.Token] = e
		if e.Original != "" {
			d.byOrigin[e.Original] = e.Token
		}
	}
	return nil
}

func (d *RedactionDictionary) saveLocked() error {
	entries := make([]DictEntry, 0, len(d.byToken))
	for _, e := range d.byToken {
		entries = append(entries, e)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Token < entries[j].Token })

	plain, err := json.Marshal(dictPayload{Entries: entries})
	if err != nil {
		return fmt.Errorf("privacy: marshal dictionary payload: %w", err)
	}
	env, err := EncryptEnvelope(plain, d.key, []byte(dictAAD))
	if err != nil {
		return fmt.Errorf("privacy: encrypt dictionary: %w", err)
	}
	disk := dictDiskFormat{
		Version:  dictFormatVer,
		Envelope: env,
	}
	data, err := json.MarshalIndent(disk, "", "  ")
	if err != nil {
		return fmt.Errorf("privacy: marshal dictionary disk: %w", err)
	}
	data = append(data, '\n')
	return infra.WriteStateFile(d.path, data)
}
