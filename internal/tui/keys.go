// Package tui provides an interactive terminal session picker, scrollable
// transcript viewer, and full upstream TUI screens built on golang.org/x/term raw mode,
// with deterministic headless rendering for testing and non-TTY fallbacks.
package tui

import "unicode/utf8"

// KeyKind classifies a parsed terminal keystroke.
type KeyKind int

const (
	KeyUnknown KeyKind = iota
	KeyRune
	KeyEnter
	KeyEscape
	KeyBackspace
	KeyCtrlC
	KeyUp
	KeyDown
	KeyPageUp
	KeyPageDown
	KeyHome
	KeyEnd
	KeyLeft
	KeyRight
	KeyTab
	KeyBackTab
)

// Key represents a decoded key event from raw terminal bytes.
type Key struct {
	Kind KeyKind
	Rune rune
}

// ParseKey decodes a single keystroke from raw terminal input bytes.
func ParseKey(buf []byte) Key {
	if len(buf) == 0 {
		return Key{Kind: KeyUnknown}
	}
	switch buf[0] {
	case 0x03: // Ctrl-C
		return Key{Kind: KeyCtrlC}
	case '\r', '\n':
		return Key{Kind: KeyEnter}
	case '\t':
		return Key{Kind: KeyTab}
	case 0x7f, 0x08: // DEL or BS
		return Key{Kind: KeyBackspace}
	case 0x1b: // ESC or CSI sequence
		if len(buf) == 1 {
			return Key{Kind: KeyEscape}
		}
		if buf[1] == '[' && len(buf) >= 3 {
			switch buf[2] {
			case 'A':
				return Key{Kind: KeyUp}
			case 'B':
				return Key{Kind: KeyDown}
			case 'C':
				return Key{Kind: KeyRight}
			case 'D':
				return Key{Kind: KeyLeft}
			case 'H':
				return Key{Kind: KeyHome}
			case 'F':
				return Key{Kind: KeyEnd}
			case '5':
				if len(buf) >= 4 && buf[3] == '~' {
					return Key{Kind: KeyPageUp}
				}
			case '6':
				if len(buf) >= 4 && buf[3] == '~' {
					return Key{Kind: KeyPageDown}
				}
			case '1':
				if len(buf) >= 4 && buf[3] == '~' {
					return Key{Kind: KeyHome}
				}
			case '4':
				if len(buf) >= 4 && buf[3] == '~' {
					return Key{Kind: KeyEnd}
				}
			}
		}
		if buf[1] == 'O' && len(buf) >= 3 {
			switch buf[2] {
			case 'H':
				return Key{Kind: KeyHome}
			case 'F':
				return Key{Kind: KeyEnd}
			}
		}
		return Key{Kind: KeyEscape}
	}

	r, _ := utf8.DecodeRune(buf)
	if r == utf8.RuneError && len(buf) == 1 {
		return Key{Kind: KeyUnknown}
	}
	return Key{Kind: KeyRune, Rune: r}
}
