// Package redact provides deterministic content redaction for plain text and
// agent sessions, replacing secrets, user home paths, email addresses, and
// public IPv4 addresses with stable placeholders.
package redact

import (
	"fmt"
	"hash/fnv"
	"net/netip"
	"os"
	"regexp"
	"strings"

	"github.com/CeChat/agit-go/internal/adapter"
	"github.com/CeChat/agit-go/internal/domain/secrets"
)

const (
	// RedactedEmail is the deterministic placeholder for redacted email addresses.
	RedactedEmail = "user@redacted.local"
)

// Options configures a Redactor instance.
type Options struct {
	RedactSecrets bool
	RedactPaths   bool
	RedactEmails  bool
	RedactIPs     bool
	HomeDir       string
	CustomSecrets []string
	// Scanner optionally supplies a pre-configured secrets.Scanner.
	// When nil and RedactSecrets is true, a default scanner is constructed using CustomSecrets.
	Scanner *secrets.Scanner
}

// DefaultOptions returns Options with all redaction categories enabled and
// HomeDir populated from the current environment when available.
func DefaultOptions() Options {
	home := strings.TrimSpace(os.Getenv("HOME"))
	if home == "" {
		if h, err := os.UserHomeDir(); err == nil {
			home = h
		}
	}
	return Options{
		RedactSecrets: true,
		RedactPaths:   true,
		RedactEmails:  true,
		RedactIPs:     true,
		HomeDir:       home,
	}
}

// Redactor scrubs sensitive content from text and agent sessions.
// A Redactor is safe for concurrent use once constructed.
type Redactor struct {
	opts    Options
	scanner *secrets.Scanner
	homeDir string
}

// Default returns a Redactor configured with DefaultOptions().
func Default() *Redactor {
	return New(DefaultOptions())
}

// New constructs a Redactor from opts.
func New(opts Options) *Redactor {
	sc := opts.Scanner
	if sc == nil && opts.RedactSecrets {
		s, err := secrets.New(secrets.Options{
			CustomSecrets: opts.CustomSecrets,
		})
		if err != nil {
			s = secrets.Default()
		}
		sc = s
	}
	home := strings.TrimRight(strings.TrimSpace(opts.HomeDir), `/\`)
	return &Redactor{
		opts:    opts,
		scanner: sc,
		homeDir: home,
	}
}

var (
	posixHomeRe = regexp.MustCompile(`/(?:Users|home)/[A-Za-z0-9._-]+`)
	winHomeRe   = regexp.MustCompile(`[A-Za-z]:\\Users\\[A-Za-z0-9._-]+`)
	emailRe     = regexp.MustCompile(`\b[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}\b`)
	ipv4Re      = regexp.MustCompile(`\b(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9]?[0-9])(?:\.(?:25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9]?[0-9])){3}\b`)
)

// RedactText applies all enabled redaction passes to text and returns the
// redacted string along with the total number of replacements performed.
func (r *Redactor) RedactText(text string) (string, int) {
	if text == "" {
		return "", 0
	}
	out := text
	total := 0

	if r.opts.RedactSecrets && r.scanner != nil {
		var n int
		out, n = r.redactSecrets(out)
		total += n
	}
	if r.opts.RedactPaths {
		var n int
		out, n = r.redactPaths(out)
		total += n
	}
	if r.opts.RedactEmails {
		var n int
		out, n = r.redactEmails(out)
		total += n
	}
	if r.opts.RedactIPs {
		var n int
		out, n = r.redactIPs(out)
		total += n
	}

	return out, total
}

// RedactSession returns a deep-copied adapter.Session with all textual fields
// and paths redacted, along with the total number of replacements performed.
func (r *Redactor) RedactSession(session *adapter.Session) (*adapter.Session, int) {
	if session == nil {
		return nil, 0
	}

	clone := &adapter.Session{
		ID:      session.ID,
		Runtime: session.Runtime,
		Model:   session.Model,
		Events:  make([]adapter.Event, len(session.Events)),
	}

	total := 0
	var n int

	clone.Title, n = r.RedactText(session.Title)
	total += n

	clone.Cwd, n = r.RedactText(session.Cwd)
	total += n

	for i, ev := range session.Events {
		evCopy := adapter.Event{
			Kind:      ev.Kind,
			Timestamp: ev.Timestamp,
			Tool:      ev.Tool,
		}
		if ev.Line != nil {
			lineVal := *ev.Line
			evCopy.Line = &lineVal
		}
		evCopy.Text, n = r.RedactText(ev.Text)
		total += n

		if len(ev.Paths) > 0 {
			evCopy.Paths = make([]string, len(ev.Paths))
			for j, p := range ev.Paths {
				evCopy.Paths[j], n = r.RedactText(p)
				total += n
			}
		}
		clone.Events[i] = evCopy
	}

	return clone, total
}

func (r *Redactor) redactSecrets(text string) (string, int) {
	findings := r.scanner.ScanText(text)
	if len(findings) == 0 {
		return text, 0
	}

	var b strings.Builder
	b.Grow(len(text))
	last := 0
	count := 0
	for _, f := range findings {
		if f.Start < last || f.End > len(text) || f.Start > f.End {
			continue
		}
		b.WriteString(text[last:f.Start])
		b.WriteString("[REDACTED:")
		b.WriteString(f.RuleID)
		b.WriteByte(']')
		last = f.End
		count++
	}
	b.WriteString(text[last:])
	return b.String(), count
}

func (r *Redactor) redactPaths(text string) (string, int) {
	out := text
	count := 0

	if r.homeDir != "" {
		var n int
		out, n = replaceHomeDir(out, r.homeDir)
		count += n
	}

	out = posixHomeRe.ReplaceAllStringFunc(out, func(m string) string {
		count++
		return "~"
	})
	out = winHomeRe.ReplaceAllStringFunc(out, func(m string) string {
		count++
		return "~"
	})

	return out, count
}

// replaceHomeDir replaces exact path-prefix occurrences of homeDir with "~"
// without matching longer sibling directory names (e.g. /home/alice vs /home/alice2).
func replaceHomeDir(text, homeDir string) (string, int) {
	if homeDir == "" || !strings.Contains(text, homeDir) {
		return text, 0
	}
	var b strings.Builder
	b.Grow(len(text))
	offset := 0
	count := 0
	for offset < len(text) {
		idx := strings.Index(text[offset:], homeDir)
		if idx < 0 {
			b.WriteString(text[offset:])
			break
		}
		start := offset + idx
		end := start + len(homeDir)

		validBefore := start == 0 || !isPathWordChar(text[start-1])
		validAfter := end == len(text) || !isPathWordChar(text[end])
		if validBefore && validAfter {
			b.WriteString(text[offset:start])
			b.WriteByte('~')
			count++
			offset = end
		} else {
			b.WriteString(text[offset:end])
			offset = end
		}
	}
	return b.String(), count
}

func isPathWordChar(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-' || c == '.'
}

func (r *Redactor) redactEmails(text string) (string, int) {
	count := 0
	out := emailRe.ReplaceAllStringFunc(text, func(m string) string {
		if strings.EqualFold(m, RedactedEmail) {
			return m
		}
		count++
		return RedactedEmail
	})
	return out, count
}

func (r *Redactor) redactIPs(text string) (string, int) {
	locs := ipv4Re.FindAllStringIndex(text, -1)
	if len(locs) == 0 {
		return text, 0
	}

	var b strings.Builder
	b.Grow(len(text))
	last := 0
	count := 0

	for _, loc := range locs {
		start, end := loc[0], loc[1]
		// Ensure we are not inside a longer dotted identifier or version string (e.g., 1.2.3.4.5).
		if (start > 0 && (text[start-1] == '.' || (text[start-1] >= '0' && text[start-1] <= '9'))) ||
			(end < len(text) && (text[end] == '.' || (text[end] >= '0' && text[end] <= '9'))) {
			continue
		}
		raw := text[start:end]
		addr, err := netip.ParseAddr(raw)
		if err != nil || !addr.Is4() || isNonPublicIPv4(addr) {
			continue
		}
		b.WriteString(text[last:start])
		b.WriteString(deterministicDocIP(raw))
		last = end
		count++
	}
	if count == 0 {
		return text, 0
	}
	b.WriteString(text[last:])
	return b.String(), count
}

var (
	prefixCGNAT  = netip.MustParsePrefix("100.64.0.0/10")
	prefixDoc1   = netip.MustParsePrefix("192.0.2.0/24")
	prefixDoc2   = netip.MustParsePrefix("198.51.100.0/24")
	prefixDoc3   = netip.MustParsePrefix("203.0.113.0/24")
	prefixThis   = netip.MustParsePrefix("0.0.0.0/8")
	prefixBcast  = netip.MustParsePrefix("255.255.255.255/32")
)

func isNonPublicIPv4(addr netip.Addr) bool {
	if addr.IsPrivate() || addr.IsLoopback() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsMulticast() || addr.IsUnspecified() {
		return true
	}
	return prefixCGNAT.Contains(addr) ||
		prefixDoc1.Contains(addr) ||
		prefixDoc2.Contains(addr) ||
		prefixDoc3.Contains(addr) ||
		prefixThis.Contains(addr) ||
		prefixBcast.Contains(addr)
}

// deterministicDocIP maps any public IPv4 address deterministically into
// RFC 5737 TEST-NET-1 (192.0.2.1 - 192.0.2.254).
func deterministicDocIP(ip string) string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(ip))
	host := 1 + int(h.Sum32()%254)
	return fmt.Sprintf("192.0.2.%d", host)
}
