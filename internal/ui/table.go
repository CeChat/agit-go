package ui

import (
	"fmt"
	"io"
	"strings"
	"unicode"
)

// RuneWidth returns the terminal column width of a single Unicode rune:
// 0 for control and combining marks, 2 for East Asian Wide / Fullwidth CJK and
// common emoji runes, and 1 for all other printable runes.
func RuneWidth(r rune) int {
	if r == 0 || r < 0x20 || (r >= 0x7f && r < 0xa0) {
		return 0
	}
	if unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r) || unicode.Is(unicode.Cf, r) {
		return 0
	}
	if isWideRune(r) {
		return 2
	}
	return 1
}

// isWideRune reports whether r occupies 2 terminal cells per Unicode East Asian Width (W/F).
func isWideRune(r rune) bool {
	switch {
	case r >= 0x1100 && r <= 0x115f: // Hangul Jamo init. consonants
		return true
	case r == 0x2329 || r == 0x232a:
		return true
	case r >= 0x2e80 && r <= 0x303e: // CJK Radicals, Kangxi, Ideographic, CJK Symbols & Punctuation
		return true
	case r >= 0x3040 && r <= 0x33ff: // Hiragana, Katakana, Bopomofo, Hangul Compat, CJK Compat
		return true
	case r >= 0x3400 && r <= 0x4dbf: // CJK Unified Ideographs Extension A
		return true
	case r >= 0x4e00 && r <= 0xa4cf: // CJK Unified Ideographs, Yi
		return true
	case r >= 0xa960 && r <= 0xa97c: // Hangul Jamo Extended-A
		return true
	case r >= 0xac00 && r <= 0xd7a3: // Hangul Syllables
		return true
	case r >= 0xf900 && r <= 0xfaff: // CJK Compatibility Ideographs
		return true
	case r >= 0xfe10 && r <= 0xfe19: // Vertical Forms
		return true
	case r >= 0xfe30 && r <= 0xfe6f: // CJK Compatibility Forms, Small Form Variants
		return true
	case r >= 0xff00 && r <= 0xff60: // Fullwidth Forms
		return true
	case r >= 0xffe0 && r <= 0xffe6: // Fullwidth Symbol Variants
		return true
	case r >= 0x1f300 && r <= 0x1f64f: // Misc Symbols & Pictographs, Emoticons
		return true
	case r >= 0x1f680 && r <= 0x1f6ff: // Transport & Map Symbols
		return true
	case r >= 0x1f900 && r <= 0x1f9ff: // Supplemental Symbols & Pictographs
		return true
	case r >= 0x20000 && r <= 0x3fffd: // CJK Unified Ideographs Extensions B-I
		return true
	default:
		return false
	}
}

// DisplayWidth returns the visible terminal column width of s, ignoring ANSI escape sequences.
func DisplayWidth(s string) int {
	clean := StripANSI(s)
	w := 0
	for _, r := range clean {
		w += RuneWidth(r)
	}
	return w
}

// TruncateWidth truncates s so its visible display width does not exceed maxWidth.
// If truncated and maxWidth >= 2, an ellipsis ("…" or ".") is appended.
func TruncateWidth(s string, maxWidth int) string {
	if maxWidth <= 0 {
		return ""
	}
	clean := StripANSI(s)
	if DisplayWidth(clean) <= maxWidth {
		return s
	}
	if maxWidth == 1 {
		for _, r := range clean {
			if RuneWidth(r) == 1 {
				return string(r)
			}
			return "."
		}
		return ""
	}
	target := maxWidth - 1
	var b strings.Builder
	w := 0
	for _, r := range clean {
		rw := RuneWidth(r)
		if w+rw > target {
			break
		}
		b.WriteRune(r)
		w += rw
	}
	b.WriteRune('…')
	return b.String()
}

// PadRight pads s on the right with spaces to reach targetWidth visible columns.
func PadRight(s string, targetWidth int) string {
	w := DisplayWidth(s)
	if w >= targetWidth {
		return s
	}
	return s + strings.Repeat(" ", targetWidth-w)
}

// Table renders tabular data either as an aligned bordered table (TTY) or
// tab-separated plain text (non-TTY pipe mode).
type Table struct {
	Headers  []string
	Rows     [][]string
	Theme    *Theme
	Bordered *bool // nil uses Theme.IsTTY
}

// NewTable creates a new Table with the given column headers.
func NewTable(headers ...string) *Table {
	return &Table{
		Headers: headers,
		Theme:   DefaultTheme(),
	}
}

// AddRow appends a row of cell values to the table.
func (t *Table) AddRow(cols ...string) *Table {
	row := make([]string, len(cols))
	copy(row, cols)
	t.Rows = append(t.Rows, row)
	return t
}

// SetTheme overrides the theme used for rendering.
func (t *Table) SetTheme(theme *Theme) *Table {
	t.Theme = theme
	return t
}

// SetBordered explicitly forces bordered or plain TSV rendering.
func (t *Table) SetBordered(bordered bool) *Table {
	t.Bordered = &bordered
	return t
}

// Render formats the table into a string.
func (t *Table) Render() string {
	theme := t.Theme
	if theme == nil {
		theme = PlainTheme()
	}
	bordered := theme.IsTTY
	if t.Bordered != nil {
		bordered = *t.Bordered
	}
	if !bordered {
		return t.renderPlain()
	}
	return t.renderBordered(theme)
}

// RenderTo writes the rendered table to w.
func (t *Table) RenderTo(w io.Writer) error {
	_, err := io.WriteString(w, t.Render())
	return err
}

func (t *Table) normalizedRow(row []string) []string {
	n := len(t.Headers)
	out := make([]string, n)
	for i := 0; i < n && i < len(row); i++ {
		out[i] = sanitizeCell(row[i])
	}
	return out
}

func sanitizeCell(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\t", " ")
	return s
}

func (t *Table) renderPlain() string {
	var b strings.Builder
	b.WriteString(strings.Join(t.Headers, "\t"))
	b.WriteByte('\n')
	for _, r := range t.Rows {
		cols := t.normalizedRow(r)
		for i := range cols {
			cols[i] = StripANSI(cols[i])
		}
		b.WriteString(strings.Join(cols, "\t"))
		b.WriteByte('\n')
	}
	return b.String()
}

type boxChars struct {
	tl, tm, tr string
	ml, mm, mr string
	bl, bm, br string
	h, v       string
}

func getBoxChars(unicodeOK bool) boxChars {
	if unicodeOK {
		return boxChars{
			tl: "┌", tm: "┬", tr: "┐",
			ml: "├", mm: "┼", mr: "┤",
			bl: "└", bm: "┴", br: "┘",
			h: "─", v: "│",
		}
	}
	return boxChars{
		tl: "+", tm: "+", tr: "+",
		ml: "+", mm: "+", mr: "+",
		bl: "+", bm: "+", br: "+",
		h: "-", v: "|",
	}
}

func (t *Table) renderBordered(theme *Theme) string {
	n := len(t.Headers)
	if n == 0 {
		return ""
	}
	widths := make([]int, n)
	for i, h := range t.Headers {
		if w := DisplayWidth(h); w > widths[i] {
			widths[i] = w
		}
	}
	normRows := make([][]string, len(t.Rows))
	for rIdx, r := range t.Rows {
		cols := t.normalizedRow(r)
		normRows[rIdx] = cols
		for i, c := range cols {
			if w := DisplayWidth(c); w > widths[i] {
				widths[i] = w
			}
		}
	}

	box := getBoxChars(theme.Unicode)
	drawRule := func(left, mid, right string) string {
		var sb strings.Builder
		sb.WriteString(left)
		for i, w := range widths {
			sb.WriteString(strings.Repeat(box.h, w+2))
			if i+1 < n {
				sb.WriteString(mid)
			}
		}
		sb.WriteString(right)
		sb.WriteByte('\n')
		return sb.String()
	}

	var b strings.Builder
	b.WriteString(drawRule(box.tl, box.tm, box.tr))

	// Header row
	b.WriteString(box.v)
	for i, h := range t.Headers {
		padded := PadRight(theme.Bold(h), widths[i])
		b.WriteByte(' ')
		b.WriteString(padded)
		b.WriteByte(' ')
		b.WriteString(box.v)
	}
	b.WriteByte('\n')
	b.WriteString(drawRule(box.ml, box.mm, box.mr))

	// Data rows
	for _, cols := range normRows {
		b.WriteString(box.v)
		for i, c := range cols {
			b.WriteByte(' ')
			b.WriteString(PadRight(c, widths[i]))
			b.WriteByte(' ')
			b.WriteString(box.v)
		}
		b.WriteByte('\n')
	}

	b.WriteString(drawRule(box.bl, box.bm, box.br))
	return b.String()
}

// KeyValues formats key-value pairs with keys aligned by Unicode display width.
func KeyValues(theme *Theme, pairs [][2]string) string {
	if theme == nil {
		theme = PlainTheme()
	}
	maxW := 0
	for _, p := range pairs {
		if w := DisplayWidth(p[0]); w > maxW {
			maxW = w
		}
	}
	var b strings.Builder
	for _, p := range pairs {
		pad := strings.Repeat(" ", maxW-DisplayWidth(p[0]))
		fmt.Fprintf(&b, "%s%s  %s\n", theme.Dim(p[0]), pad, p[1])
	}
	return b.String()
}
