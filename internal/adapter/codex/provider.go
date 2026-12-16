package codex

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/CeChat/agit-go/internal/adapter"
)

// HeaderProvider extracts payload.model_provider from the first session_meta
// record in a Codex rollout.
func HeaderProvider(raw []byte) string {
	_, _, val, ok := parseSessionMetaHeader(raw)
	if !ok {
		return ""
	}
	payload, _ := val["payload"].(map[string]any)
	return strVal(payload["model_provider"])
}

// LocalizeProvider rewrites session_meta.payload.model_provider when needed:
//   - Synthesized headers (originator == "agit") take configuredProvider when non-empty.
//   - Display label "OpenAI" is localized to "openai" when openAIRegistered is false.
//
// Returns (rewrittenBytes, true) if modified, or (raw, false) if unchanged.
func LocalizeProvider(raw []byte, configuredProvider string, openAIRegistered bool) ([]byte, bool) {
	start, end, val, ok := parseSessionMetaHeader(raw)
	if !ok {
		return raw, false
	}
	payload, _ := val["payload"].(map[string]any)
	if payload == nil {
		return raw, false
	}
	current := strVal(payload["model_provider"])
	if current == "" {
		return raw, false
	}

	var nextProvider string
	if strVal(payload["originator"]) == "agit" {
		if configuredProvider != "" && configuredProvider != current {
			nextProvider = configuredProvider
		}
	} else if current == "OpenAI" && !openAIRegistered {
		nextProvider = "openai"
	}
	if nextProvider == "" {
		return raw, false
	}

	payload["model_provider"] = nextProvider
	val["payload"] = payload
	encoded, err := json.Marshal(val)
	if err != nil {
		return raw, false
	}

	var buf bytes.Buffer
	buf.Grow(len(raw) + len(encoded))
	buf.Write(raw[:start])
	buf.Write(encoded)
	buf.Write(raw[end:])
	return buf.Bytes(), true
}

// ProviderResumeFlags returns Codex CLI `-c model_provider=...` flags when
// resuming a rollout whose model_provider requires explicit binding (e.g. an
// unregistered "OpenAI" display label normalized to "openai", or an explicit
// provider override).
func ProviderResumeFlags(provider string, registeredProviders map[string]bool) []string {
	provider = strings.TrimSpace(provider)
	if provider == "" {
		return nil
	}
	if provider == "OpenAI" && !registeredProviders["OpenAI"] {
		return []string{"-c", `model_provider="openai"`}
	}
	return nil
}

// ResumeCommandWithProvider builds a Codex resume command including any
// provider override flags (e.g. `-c model_provider="openai"`).
func (a *Adapter) ResumeCommandWithProvider(sessionID string, sessionPath string, _ string, prompt string, provider string, registeredProviders map[string]bool) string {
	if sessionID == "" {
		return ""
	}
	if provider == "" && sessionPath != "" {
		if raw, err := readHeaderChunk(sessionPath); err == nil {
			provider = HeaderProvider(raw)
		}
	}
	flags := ProviderResumeFlags(provider, registeredProviders)
	parts := []string{"codex"}
	for _, f := range flags {
		if strings.HasPrefix(f, "-") {
			parts = append(parts, f)
		} else {
			parts = append(parts, adapter.ShellQuote(f))
		}
	}
	parts = append(parts, "resume", adapter.ShellQuote(sessionID))
	if prompt != "" {
		parts = append(parts, adapter.ShellQuote(prompt))
	}
	return strings.Join(parts, " ")
}

func parseSessionMetaHeader(raw []byte) (start int, end int, val map[string]any, ok bool) {
	offset := 0
	for offset < len(raw) {
		nl := bytes.IndexByte(raw[offset:], '\n')
		var lineEnd int
		if nl < 0 {
			lineEnd = len(raw)
		} else {
			lineEnd = offset + nl
		}
		trimmed := bytes.TrimSpace(raw[offset:lineEnd])
		if len(trimmed) == 0 {
			offset = lineEnd + 1
			continue
		}
		var rec map[string]any
		if json.Unmarshal(trimmed, &rec) != nil {
			return 0, 0, nil, false
		}
		if strVal(rec["type"]) != "session_meta" {
			return 0, 0, nil, false
		}
		return offset, lineEnd, rec, true
	}
	return 0, 0, nil, false
}

func readHeaderChunk(path string) ([]byte, error) {
	f, err := openLimited(path, 64*1024)
	if err != nil {
		return nil, err
	}
	return f, nil
}
