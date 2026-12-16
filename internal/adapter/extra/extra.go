// Package extra implements the 8 native runtime adapters from upstream agent-git:
// cursor, claude-desktop, hermes, openclaw, workbuddy, doubao-work, trae, and trae-cn.
package extra

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/CeChat/agit-go/internal/adapter"
)

// Registrations returns RuntimeRegistrations for all 8 extra runtimes.
func Registrations() []adapter.RuntimeRegistration {
	return []adapter.RuntimeRegistration{
		{
			ID:      "cursor",
			Label:   "Cursor",
			Aliases: nil,
			Create:  func() adapter.Adapter { return NewCursor() },
		},
		{
			ID:      "claude-desktop",
			Label:   "Claude Desktop",
			Aliases: []string{"claude-app"},
			Create:  func() adapter.Adapter { return NewClaudeDesktop() },
		},
		{
			ID:      "hermes",
			Label:   "Hermes",
			Aliases: []string{"hermes-agent"},
			Create:  func() adapter.Adapter { return NewHermes() },
		},
		{
			ID:      "openclaw",
			Label:   "OpenClaw",
			Aliases: nil,
			Create:  func() adapter.Adapter { return NewOpenClaw() },
		},
		{
			ID:      "workbuddy",
			Label:   "WorkBuddy",
			Aliases: []string{"workbuddy-ai"},
			Create:  func() adapter.Adapter { return NewWorkBuddy() },
		},
		{
			ID:      "doubao-work",
			Label:   "Doubao Work",
			Aliases: []string{"doubao"},
			Create:  func() adapter.Adapter { return NewDoubaoWork() },
		},
		{
			ID:      "trae",
			Label:   "Trae",
			Aliases: nil,
			Create:  func() adapter.Adapter { return NewTrae() },
		},
		{
			ID:      "trae-cn",
			Label:   "Trae CN",
			Aliases: nil,
			Create:  func() adapter.Adapter { return NewTraeCN() },
		},
	}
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

func boolVal(v any) bool {
	b, _ := v.(bool)
	return b
}

func int64Val(v any) int64 {
	switch n := v.(type) {
	case float64:
		return int64(n)
	case int64:
		return n
	case int:
		return int64(n)
	case json.Number:
		i, _ := n.Int64()
		return i
	case string:
		i, _ := strconv.ParseInt(strings.TrimSpace(n), 10, 64)
		return i
	default:
		return 0
	}
}

func float64Val(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case int64:
		return float64(n)
	case int:
		return float64(n)
	case string:
		f, _ := strconv.ParseFloat(strings.TrimSpace(n), 64)
		return f
	default:
		return 0
	}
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

func writeCacheFile(cacheDir, fileName string, data []byte, modTime time.Time) (string, error) {
	if err := os.MkdirAll(cacheDir, 0o700); err != nil {
		return "", err
	}
	dest := filepath.Join(cacheDir, fileName)
	tmp, err := os.CreateTemp(cacheDir, ".tmp-*")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if !modTime.IsZero() {
		_ = os.Chtimes(tmpName, modTime, modTime)
	}
	if err := os.Rename(tmpName, dest); err != nil {
		return "", err
	}
	ok = true
	return dest, nil
}
