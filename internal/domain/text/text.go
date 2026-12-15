// Package text provides Unicode-safe text normalization, tokenization,
// rune-aware truncation, and search snippet extraction.
package text

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Normalize collapses runs of Unicode whitespace into single ASCII spaces,
// trims leading/trailing whitespace, and folds to lowercase.
func Normalize(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

// Tokenize splits text into lowercase Unicode-safe tokens.
// Contiguous runs of non-Han letters/digits become single word tokens, while
// CJK Han ideographs are emitted individually so substring queries match
// naturally without requiring a language-specific segmenter.
func Tokenize(s string) []string {
	var tokens []string
	var buf strings.Builder

	flush := func() {
		if buf.Len() > 0 {
			tokens = append(tokens, buf.String())
			buf.Reset()
		}
	}

	for _, r := range s {
		switch {
		case unicode.Is(unicode.Han, r):
			flush()
			tokens = append(tokens, string(unicode.ToLower(r)))
		case unicode.IsLetter(r) || unicode.IsNumber(r):
			buf.WriteRune(unicode.ToLower(r))
		default:
			flush()
		}
	}
	flush()
	return tokens
}

// TruncateRunes shortens s to at most maxRunes Unicode runes, collapsing
// whitespace and appending "…" when truncated.
func TruncateRunes(s string, maxRunes int) string {
	clean := strings.Join(strings.Fields(s), " ")
	if maxRunes <= 0 || utf8.RuneCountInString(clean) <= maxRunes {
		return clean
	}
	runes := []rune(clean)
	if maxRunes == 1 {
		return string(runes[:1])
	}
	return string(runes[:maxRunes-1]) + "…"
}

// ExtractSnippet extracts a Unicode-safe window of at most maxRunes runes from
// body centered around the earliest case-insensitive match of any term in terms.
// Leading and trailing ellipses ("…") are added when the window is clipped.
func ExtractSnippet(body string, terms []string, maxRunes int) string {
	clean := strings.Join(strings.Fields(body), " ")
	if clean == "" {
		return ""
	}
	runes := []rune(clean)
	if maxRunes <= 0 || len(runes) <= maxRunes {
		return clean
	}

	lowerRunes := []rune(strings.ToLower(clean))
	matchIdx := -1
	matchLen := 0
	for _, rawTerm := range terms {
		term := strings.TrimSpace(strings.ToLower(rawTerm))
		if term == "" {
			continue
		}
		termRunes := []rune(term)
		idx := indexRunes(lowerRunes, termRunes)
		if idx >= 0 && (matchIdx == -1 || idx < matchIdx) {
			matchIdx = idx
			matchLen = len(termRunes)
		}
	}

	if matchIdx < 0 {
		return TruncateRunes(clean, maxRunes)
	}

	// Reserve room for leading/trailing ellipses if clipped.
	start := matchIdx - (maxRunes-matchLen)/2
	if start < 0 {
		start = 0
	}
	end := start + maxRunes
	if end > len(runes) {
		end = len(runes)
		start = end - maxRunes
		if start < 0 {
			start = 0
		}
	}

	// Snap start forward to a space boundary when clipping the left side,
	// unless doing so would exclude the match.
	if start > 0 {
		for i := start; i < matchIdx && i-start < 12; i++ {
			if runes[i] == ' ' {
				start = i + 1
				break
			}
		}
	}

	// Recompute end after snapping start.
	needPrefix := start > 0
	avail := maxRunes
	if needPrefix {
		avail--
	}
	if start+avail < len(runes) {
		avail-- // room for trailing ellipsis
	}
	if avail < 1 {
		avail = 1
	}
	end = start + avail
	if end > len(runes) {
		end = len(runes)
	}

	needSuffix := end < len(runes)
	var out strings.Builder
	if needPrefix {
		out.WriteString("…")
	}
	out.WriteString(string(runes[start:end]))
	if needSuffix {
		out.WriteString("…")
	}
	return out.String()
}

func indexRunes(haystack, needle []rune) int {
	if len(needle) == 0 || len(needle) > len(haystack) {
		return -1
	}
	limit := len(haystack) - len(needle)
	for i := 0; i <= limit; i++ {
		matched := true
		for j := range needle {
			if haystack[i+j] != needle[j] {
				matched = false
				break
			}
		}
		if matched {
			return i
		}
	}
	return -1
}
