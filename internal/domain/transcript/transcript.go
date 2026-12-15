// Package transcript defines the canonical JSONL envelope (both legacy IR and
// Rust AgentGit v0/v1 wire format), deterministic content hashing, and
// turn/range VIEW slicing for agent session transcripts.
package transcript

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"

	"github.com/CeChat/agit-go/internal/adapter"
)

const (
	wireIDPrefix  = "agit-"
	wireHexLength = 40
)

// WireEnvelope is the canonical Rust AgentGit v0/v1 JSONL envelope stored in
// `events/a/b/c/d/<event-id>` (v1) and `session/log.jsonl` (v0).
// Field declaration order is exact wire byte order and MUST NOT be reordered.
type WireEnvelope struct {
	Source     string          `json:"_source"`
	SessionID  string          `json:"_session_id"`
	ObjectHash string          `json:"_object_hash"`
	Content    json.RawMessage `json:"content"`
}

// CanonicalizeJSON parses a single JSON value and re-encodes it in compact
// canonical form (lexicographically sorted object keys, no HTML escaping, no
// trailing newline), matching Rust serde_json::to_string(&Value).
func CanonicalizeJSON(raw []byte) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var val any
	if err := dec.Decode(&val); err != nil {
		return nil, fmt.Errorf("invalid json: %w", err)
	}
	// Reject trailing tokens on the same line.
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, errors.New("unexpected trailing JSON data")
	}
	val = normalizeSerdeJSONValue(val)
	return encodeCompactNoEscape(val)
}

// serdePow10 matches serde_json's POW10 lookup table used in default f64_from_parts
// (when serde_json's float_roundtrip feature is disabled, as in AgentGit).
var serdePow10 = [...]float64{
	1e0, 1e1, 1e2, 1e3, 1e4, 1e5, 1e6, 1e7, 1e8, 1e9, 1e10,
	1e11, 1e12, 1e13, 1e14, 1e15, 1e16, 1e17, 1e18, 1e19, 1e20,
	1e21, 1e22,
}

func normalizeSerdeJSONValue(val any) any {
	switch v := val.(type) {
	case map[string]any:
		for k, item := range v {
			v[k] = normalizeSerdeJSONValue(item)
		}
		return v
	case []any:
		for i, item := range v {
			v[i] = normalizeSerdeJSONValue(item)
		}
		return v
	case json.Number:
		s := string(v)
		if !strings.ContainsAny(s, ".eE") {
			return v
		}
		f, ok := parseSerdeJSONFloat64(s)
		if !ok || math.IsNaN(f) || math.IsInf(f, 0) {
			return v
		}
		return json.Number(formatRyuFloat64(f))
	default:
		return v
	}
}

// parseSerdeJSONFloat64 reproduces serde_json::de::Read::f64_from_parts for
// default serde_json (without float_roundtrip), ensuring _object_hash parity
// with the AgentGit server on floats with >53 bits of significand.
func parseSerdeJSONFloat64(s string) (float64, bool) {
	if s == "" {
		return 0, false
	}
	neg := false
	i := 0
	if s[i] == '-' {
		neg = true
		i++
	} else if s[i] == '+' {
		i++
	}
	var sig uint64
	sigDigits := 0
	exp := 0
	inFrac := false
	overflow := false
	for ; i < len(s); i++ {
		c := s[i]
		if c == '.' {
			inFrac = true
			continue
		}
		if c == 'e' || c == 'E' {
			eVal, err := strconv.Atoi(s[i+1:])
			if err != nil {
				return 0, false
			}
			exp += eVal
			break
		}
		if c < '0' || c > '9' {
			return 0, false
		}
		d := uint64(c - '0')
		if sig == 0 && d == 0 {
			if inFrac {
				exp--
			}
			continue
		}
		if sigDigits < 19 && sig <= (math.MaxUint64-9)/10 {
			sig = sig*10 + d
			sigDigits++
			if inFrac {
				exp--
			}
		} else {
			overflow = true
			if !inFrac {
				exp++
			}
		}
	}
	_ = overflow
	var f float64
	if sig == 0 {
		f = 0
	} else if exp >= 0 && exp < len(serdePow10) {
		f = float64(sig) * serdePow10[exp]
	} else if exp < 0 && -exp < len(serdePow10) {
		f = float64(sig) / serdePow10[-exp]
	} else {
		parsed, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return 0, false
		}
		return parsed, true
	}
	if neg {
		f = -f
	}
	return f, true
}

// formatRyuFloat64 formats finite f64 matching Rust ryu/serde_json output.
func formatRyuFloat64(f float64) string {
	if f == 0 {
		if math.Signbit(f) {
			return "-0.0"
		}
		return "0.0"
	}
	abs := math.Abs(f)
	// ryu uses fixed notation for 1e-4 <= |f| < 1e16, scientific otherwise.
	if abs >= 1e-4 && abs < 1e16 {
		s := strconv.FormatFloat(f, 'f', -1, 64)
		if !strings.Contains(s, ".") {
			s += ".0"
		}
		return s
	}
	s := strconv.FormatFloat(f, 'e', -1, 64)
	// Strip leading zero in exponent (e.g., e-05 -> e-5, e+20 -> e20) to match ryu.
	if idx := strings.IndexByte(s, 'e'); idx != -1 {
		mant := s[:idx]
		if !strings.Contains(mant, ".") {
			mant += ".0"
		}
		expPart := s[idx+1:]
		sign := ""
		if len(expPart) > 0 && (expPart[0] == '+' || expPart[0] == '-') {
			if expPart[0] == '-' {
				sign = "-"
			}
			expPart = expPart[1:]
		}
		expPart = strings.TrimLeft(expPart, "0")
		if expPart == "" {
			expPart = "0"
		}
		return mant + "e" + sign + expPart
	}
	return s
}

func encodeCompactNoEscape(val any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(val); err != nil {
		return nil, err
	}
	out := buf.Bytes()
	if len(out) > 0 && out[len(out)-1] == '\n' {
		out = out[:len(out)-1]
	}
	return out, nil
}

// ObjectHash computes the 40-char lowercase hex content address of canonical
// JSON content bytes: hex(SHA256(canonicalContent))[:40].
func ObjectHash(canonicalContent []byte) string {
	sum := sha256.Sum256(canonicalContent)
	return hex.EncodeToString(sum[:])[:wireHexLength]
}

// EncodeWireEnvelope serializes env in exact Rust wire order with a single trailing LF.
func EncodeWireEnvelope(env WireEnvelope) (string, error) {
	canonicalContent, err := CanonicalizeJSON(env.Content)
	if err != nil {
		return "", fmt.Errorf("canonicalize envelope content: %w", err)
	}
	env.Content = json.RawMessage(canonicalContent)
	line, err := encodeCompactNoEscape(env)
	if err != nil {
		return "", fmt.Errorf("marshal wire envelope: %w", err)
	}
	return string(line) + "\n", nil
}

// WrapLine wraps one raw JSON line into a canonical Rust v1 WireEnvelope line
// terminated by a single LF.
func WrapLine(rawLine []byte, source, sessionID string) (string, error) {
	if strings.TrimSpace(source) == "" {
		return "", errors.New("envelope _source must not be empty")
	}
	if !isWireBareID(sessionID) {
		return "", fmt.Errorf("envelope _session_id must be `agit-` + 40 lowercase hex; got %q", sessionID)
	}
	canonicalContent, err := CanonicalizeJSON(rawLine)
	if err != nil {
		return "", err
	}
	env := WireEnvelope{
		Source:     source,
		SessionID:  sessionID,
		ObjectHash: ObjectHash(canonicalContent),
		Content:    json.RawMessage(canonicalContent),
	}
	line, err := encodeCompactNoEscape(env)
	if err != nil {
		return "", err
	}
	return string(line) + "\n", nil
}

// WrapLines wraps every parseable JSON line in text into canonical WireEnvelope
// lines (empty and unparseable lines are skipped per Rust invariant 2).
func WrapLines(text, source, sessionID string) (string, error) {
	if strings.TrimSpace(source) == "" {
		return "", errors.New("envelope _source must not be empty")
	}
	if !isWireBareID(sessionID) {
		return "", fmt.Errorf("envelope _session_id must be `agit-` + 40 lowercase hex; got %q", sessionID)
	}
	var out strings.Builder
	scanner := bufio.NewScanner(strings.NewReader(text))
	scanner.Buffer(make([]byte, 0, 64*1024), 64*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		wrapped, err := WrapLine([]byte(line), source, sessionID)
		if err != nil {
			// Skip unparseable lines (e.g. truncated tail) per Rust invariant 2.
			continue
		}
		out.WriteString(wrapped)
	}
	if err := scanner.Err(); err != nil {
		return "", fmt.Errorf("scan transcript lines: %w", err)
	}
	return out.String(), nil
}

// ParseLegacyWireEnvelopeLine parses a single LF-terminated WireEnvelope line,
// validating schema, session ID, and _object_hash while tolerating legacy key order.
func ParseLegacyWireEnvelopeLine(line string) (*WireEnvelope, error) {
	if !strings.HasSuffix(line, "\n") {
		return nil, errors.New("envelope must end with exactly one LF")
	}
	body := strings.TrimSuffix(line, "\n")
	if body == "" {
		return nil, errors.New("envelope must not be empty")
	}
	if strings.ContainsAny(body, "\r\n") {
		return nil, errors.New("envelope must be one LF-terminated line (CRLF is not canonical)")
	}

	dec := json.NewDecoder(strings.NewReader(body))
	dec.DisallowUnknownFields()
	var env WireEnvelope
	if err := dec.Decode(&env); err != nil {
		return nil, fmt.Errorf("invalid envelope JSON: %w", err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, errors.New("envelope has trailing JSON data")
	}
	if env.Source == "" {
		return nil, errors.New("envelope `_source` must not be empty")
	}
	if !isWireBareID(env.SessionID) {
		return nil, errors.New("envelope `_session_id` must be `agit-` plus 40 lowercase hex characters")
	}
	if !isWireHex40(env.ObjectHash) {
		return nil, errors.New("envelope `_object_hash` must be 40 lowercase hex characters")
	}
	if len(env.Content) == 0 {
		return nil, errors.New("envelope `content` must not be empty")
	}
	canonicalContent, err := CanonicalizeJSON(env.Content)
	if err != nil {
		return nil, fmt.Errorf("invalid envelope content: %w", err)
	}
	expectedHash := ObjectHash(canonicalContent)
	if env.ObjectHash != expectedHash {
		return nil, fmt.Errorf("envelope `_object_hash` mismatch: expected %s, got %s", expectedHash, env.ObjectHash)
	}
	env.Content = json.RawMessage(canonicalContent)
	return &env, nil
}

// ParseWireEnvelopeLine strictly validates a canonical v1 WireEnvelope line
// including byte-for-byte canonical wire form.
func ParseWireEnvelopeLine(line string) (*WireEnvelope, error) {
	env, err := ParseLegacyWireEnvelopeLine(line)
	if err != nil {
		return nil, err
	}
	canonical, err := EncodeWireEnvelope(*env)
	if err != nil {
		return nil, err
	}
	if canonical != line {
		return nil, errors.New("envelope is valid JSON but not in canonical wire form")
	}
	return env, nil
}

// CanonicalEventID computes the 40-char lowercase hex event ID of a canonical
// envelope line (including its trailing LF): hex(SHA256(line))[:40].
func CanonicalEventID(envelopeLine string) string {
	sum := sha256.Sum256([]byte(envelopeLine))
	return hex.EncodeToString(sum[:])[:wireHexLength]
}

// EventID validates envelopeLine as a canonical v1 WireEnvelope and returns its
// 40-char lowercase hex event ID.
func EventID(envelopeLine string) (string, error) {
	if _, err := ParseWireEnvelopeLine(envelopeLine); err != nil {
		return "", err
	}
	return CanonicalEventID(envelopeLine), nil
}

func isWireHex40(s string) bool {
	if len(s) != wireHexLength {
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

func isWireBareID(s string) bool {
	if !strings.HasPrefix(s, wireIDPrefix) {
		return false
	}
	return isWireHex40(strings.TrimPrefix(s, wireIDPrefix))
}

// Envelope is a single canonical JSONL record representing a normalized event.
type Envelope struct {
	Seq       int               `json:"seq"`
	Kind      adapter.EventKind `json:"kind"`
	Hash      string            `json:"hash"`
	Event     *adapter.Event    `json:"event,omitempty"`
	Raw       json.RawMessage   `json:"raw,omitempty"`
	Timestamp string            `json:"timestamp,omitempty"`
}

// canonicalEvent excludes Line so content hashes are deterministic across machines.
type canonicalEvent struct {
	Kind      adapter.EventKind `json:"kind"`
	Text      string            `json:"text,omitempty"`
	Timestamp string            `json:"timestamp,omitempty"`
	Paths     []string          `json:"paths,omitempty"`
	Tool      string            `json:"tool,omitempty"`
}

// HashEvent computes the deterministic SHA-256 hex digest of an adapter.Event,
// excluding machine-dependent Line numbers.
func HashEvent(ev adapter.Event) string {
	ce := canonicalEvent{
		Kind:      ev.Kind,
		Text:      ev.Text,
		Timestamp: ev.Timestamp,
		Paths:     ev.Paths,
		Tool:      ev.Tool,
	}
	b, _ := json.Marshal(ce)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// HashBytes computes the SHA-256 hex digest of raw bytes.
func HashBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// FromSession builds a slice of canonical Envelopes from an adapter.Session.
func FromSession(session *adapter.Session) []Envelope {
	if session == nil || len(session.Events) == 0 {
		return nil
	}
	out := make([]Envelope, len(session.Events))
	for i, ev := range session.Events {
		evCopy := ev
		if len(ev.Paths) > 0 {
			evCopy.Paths = make([]string, len(ev.Paths))
			copy(evCopy.Paths, ev.Paths)
		}
		if ev.Line != nil {
			v := *ev.Line
			evCopy.Line = &v
		}
		rawBytes, _ := json.Marshal(canonicalEvent{
			Kind:      ev.Kind,
			Text:      ev.Text,
			Timestamp: ev.Timestamp,
			Paths:     ev.Paths,
			Tool:      ev.Tool,
		})
		out[i] = Envelope{
			Seq:       i + 1,
			Kind:      ev.Kind,
			Hash:      HashEvent(ev),
			Event:     &evCopy,
			Raw:       json.RawMessage(rawBytes),
			Timestamp: ev.Timestamp,
		}
	}
	return out
}

// EncodeJSONL serializes envelopes into canonical newline-delimited JSON.
func EncodeJSONL(envelopes []Envelope) ([]byte, error) {
	var buf bytes.Buffer
	for i, env := range envelopes {
		b, err := json.Marshal(env)
		if err != nil {
			return nil, fmt.Errorf("marshal envelope seq %d: %w", i+1, err)
		}
		buf.Write(b)
		buf.WriteByte('\n')
	}
	return buf.Bytes(), nil
}

// DecodeJSONL parses newline-delimited JSON into a slice of Envelopes.
func DecodeJSONL(data []byte) ([]Envelope, error) {
	var out []Envelope
	scanner := bufio.NewScanner(bytes.NewReader(data))
	// Support large event payloads (up to 16 MiB per line).
	scanner.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var env Envelope
		if err := json.Unmarshal([]byte(line), &env); err != nil {
			return nil, fmt.Errorf("decode jsonl line %d: %w", lineNo, err)
		}
		out = append(out, env)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("scan jsonl: %w", err)
	}
	return out, nil
}

// SliceByTurn returns a VIEW slice of envelopes spanning the 1-based inclusive
// turn range [startTurn, endTurn]. If startTurn <= 1, slicing begins at turn 1;
// if endTurn <= 0, slicing extends through the final turn.
func SliceByTurn(envelopes []Envelope, startTurn, endTurn int) []Envelope {
	if len(envelopes) == 0 {
		return nil
	}
	if startTurn <= 0 {
		startTurn = 1
	}
	if endTurn > 0 && endTurn < startTurn {
		return nil
	}

	var out []Envelope
	currentTurn := 0
	for _, env := range envelopes {
		if env.Kind == adapter.EventUserPrompt {
			currentTurn++
		} else if currentTurn == 0 {
			// Preamble events before the first prompt belong to turn 1.
			currentTurn = 1
		}
		if currentTurn < startTurn {
			continue
		}
		if endTurn > 0 && currentTurn > endTurn {
			break
		}
		out = append(out, env)
	}
	return out
}

// SliceSubTurn returns the 1-based k-th event inside the 1-based n-th turn
// (corresponding to ref syntax `#n.k`).
func SliceSubTurn(envelopes []Envelope, turnNum, subTurn int) (Envelope, bool) {
	if turnNum <= 0 || subTurn <= 0 {
		return Envelope{}, false
	}
	turnSlice := SliceByTurn(envelopes, turnNum, turnNum)
	if subTurn > len(turnSlice) {
		return Envelope{}, false
	}
	return turnSlice[subTurn-1], true
}

// SliceSession returns a shallow copy of session whose Events are sliced to the
// 1-based inclusive turn range [startTurn, endTurn].
func SliceSession(session *adapter.Session, startTurn, endTurn int) *adapter.Session {
	if session == nil {
		return nil
	}
	envs := SliceByTurn(FromSession(session), startTurn, endTurn)
	events := make([]adapter.Event, 0, len(envs))
	for _, env := range envs {
		if env.Event != nil {
			events = append(events, *env.Event)
		}
	}
	return &adapter.Session{
		ID:      session.ID,
		Runtime: session.Runtime,
		Cwd:     session.Cwd,
		Title:   session.Title,
		Model:   session.Model,
		Events:  events,
	}
}
