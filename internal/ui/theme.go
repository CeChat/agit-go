// Package ui provides terminal styling, Unicode-aware table rendering,
// transcript formatting, structured JSON envelopes, and interactive prompts.
package ui

import (
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/term"
)

const (
	ansiReset         = "\x1b[0m"
	ansiBold          = "\x1b[1m"
	ansiRed           = "\x1b[31m"
	ansiGreen         = "\x1b[32m"
	ansiYellow        = "\x1b[33m"
	ansiMagenta       = "\x1b[35m"
	ansiCyan          = "\x1b[36m"
	ansiBrightBlack   = "\x1b[90m"
	ansiBrightMagenta = "\x1b[95m"
	ansiBgDarkGray    = "\x1b[100m"
)

// Symbols holds UI glyphs with automatic ASCII fallbacks for non-UTF-8 locales.
type Symbols struct {
	Active string
	Idle   string
	Check  string
	Cross  string
	Node   string
	VLine  string
	Arrow  string
	Warn   string
	Rule   string
}

// UnicodeSymbols returns the UTF-8 glyph set.
func UnicodeSymbols() Symbols {
	return Symbols{
		Active: "●",
		Idle:   "·",
		Check:  "✓",
		Cross:  "✗",
		Node:   "◆",
		VLine:  "│",
		Arrow:  "→",
		Warn:   "!",
		Rule:   "───",
	}
}

// ASCIISymbols returns the pure-ASCII glyph set.
func ASCIISymbols() Symbols {
	return Symbols{
		Active: "*",
		Idle:   ".",
		Check:  "OK",
		Cross:  "X",
		Node:   "o",
		VLine:  "|",
		Arrow:  "->",
		Warn:   "!",
		Rule:   "---",
	}
}

// Theme controls terminal color, Unicode symbol selection, TTY mode, and quiet output.
type Theme struct {
	Color   bool
	Quiet   bool
	Unicode bool
	IsTTY   bool
}

// IsTTY reports whether f is attached to an interactive terminal.
func IsTTY(f *os.File) bool {
	if f == nil {
		return false
	}
	return term.IsTerminal(int(f.Fd()))
}

// ColorEnabled reports whether ANSI colors should be emitted for f,
// honoring the NO_COLOR environment variable and TTY detection.
func ColorEnabled(f *os.File) bool {
	if _, noColor := os.LookupEnv("NO_COLOR"); noColor {
		return false
	}
	return IsTTY(f)
}

// QuietEnabled reports whether AGIT_QUIET is set in the environment.
func QuietEnabled() bool {
	v, ok := os.LookupEnv("AGIT_QUIET")
	if !ok {
		return false
	}
	v = strings.TrimSpace(strings.ToLower(v))
	return v != "0" && v != "false"
}

// UnicodeOK reports whether the current locale indicates UTF-8 support.
func UnicodeOK() bool {
	for _, key := range []string{"LC_ALL", "LC_CTYPE", "LANG"} {
		val := strings.ToUpper(os.Getenv(key))
		if strings.Contains(val, "UTF-8") || strings.Contains(val, "UTF8") {
			return true
		}
	}
	return false
}

// DefaultTheme constructs a Theme configured for os.Stdout and current environment variables.
func DefaultTheme() *Theme {
	return NewTheme(os.Stdout)
}

// NewTheme constructs a Theme for the given output file.
func NewTheme(out *os.File) *Theme {
	tty := IsTTY(out)
	_, noColor := os.LookupEnv("NO_COLOR")
	return &Theme{
		Color:   tty && !noColor,
		Quiet:   QuietEnabled(),
		Unicode: UnicodeOK(),
		IsTTY:   tty,
	}
}

// PlainTheme returns a non-TTY, colorless Theme suitable for pipes and deterministic tests.
func PlainTheme() *Theme {
	return &Theme{
		Color:   false,
		Quiet:   false,
		Unicode: true,
		IsTTY:   false,
	}
}

// ColorTheme returns an interactive, colored UTF-8 Theme.
func ColorTheme() *Theme {
	return &Theme{
		Color:   true,
		Quiet:   false,
		Unicode: true,
		IsTTY:   true,
	}
}

// Symbols returns the glyph set for this theme.
func (t *Theme) Symbols() Symbols {
	if t != nil && !t.Unicode {
		return ASCIISymbols()
	}
	return UnicodeSymbols()
}

func (t *Theme) wrap(code, s string) string {
	if t == nil || !t.Color || s == "" {
		return s
	}
	return code + s + ansiReset
}

// Accent styles text in cyan.
func (t *Theme) Accent(s string) string { return t.wrap(ansiCyan, s) }

// Dim styles text in dark/bright-black gray.
func (t *Theme) Dim(s string) string { return t.wrap(ansiBrightBlack, s) }

// Bold styles text in bold.
func (t *Theme) Bold(s string) string { return t.wrap(ansiBold, s) }

// OK styles text in green.
func (t *Theme) OK(s string) string { return t.wrap(ansiGreen, s) }

// Warn styles text in yellow.
func (t *Theme) Warn(s string) string { return t.wrap(ansiYellow, s) }

// Err styles text in red.
func (t *Theme) Err(s string) string { return t.wrap(ansiRed, s) }

// Tool styles tool-related labels in magenta.
func (t *Theme) Tool(s string) string { return t.wrap(ansiMagenta, s) }

// Transient styles next-step hints in bright magenta.
func (t *Theme) Transient(s string) string { return t.wrap(ansiBrightMagenta, s) }

// Selected styles a highlighted TUI row.
func (t *Theme) Selected(s string) string { return t.wrap(ansiBold+ansiBgDarkGray, s) }

// Info writes a routine informational line unless Quiet is enabled.
func (t *Theme) Info(w io.Writer, msg string) {
	if t != nil && t.Quiet {
		return
	}
	_, _ = fmt.Fprintln(w, msg)
}

// Error writes a formatted error line to w (typically os.Stderr).
func (t *Theme) Error(w io.Writer, msg string) {
	_, _ = fmt.Fprintf(w, "%s %s\n", t.Err("error"), msg)
}

// Warning writes a formatted warning line to w (typically os.Stderr).
func (t *Theme) Warning(w io.Writer, msg string) {
	if t != nil && t.Quiet {
		return
	}
	_, _ = fmt.Fprintf(w, "%s %s\n", t.Warn("note"), msg)
}

// Hint writes a next-step hint line to w unless Quiet is enabled.
func (t *Theme) Hint(w io.Writer, msg string) {
	if t != nil && t.Quiet {
		return
	}
	sym := t.Symbols()
	_, _ = fmt.Fprintln(w, t.Transient(fmt.Sprintf("  %s %s", sym.Arrow, msg)))
}

// StripANSI removes ANSI CSI escape sequences from s.
func StripANSI(s string) string {
	if !strings.ContainsRune(s, '\x1b') {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] == '\x1b' && i+1 < len(s) && s[i+1] == '[' {
			i += 2
			for i < len(s) {
				c := s[i]
				i++
				if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') {
					break
				}
			}
			continue
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}
