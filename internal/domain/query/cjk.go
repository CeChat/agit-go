package query

import (
	"strings"
	"unicode"
)

// Common Chinese/Japanese/Korean query filler particles and question words stripped
// when splitting bare natural-language CJK search queries (mirrors Rust text::query_terms).
var cjkStopwords = []string{
	"为什么", "怎么样", "是什么", "有多少", "在哪里",
	"什么", "多少", "怎么", "如何", "哪里", "哪些", "哪个", "可以", "是否", "有没有",
	"的", "了", "是", "在", "和", "与", "吗", "呢", "啊", "把", "被", "让", "给", "对", "从", "到",
	"の", "は", "が", "を", "に", "で", "と", "か",
}

// isCJKRune reports whether r is a CJK Unified Ideograph, Hiragana, Katakana, or Hangul rune.
func isCJKRune(r rune) bool {
	return unicode.Is(unicode.Han, r) ||
		unicode.Is(unicode.Hiragana, r) ||
		unicode.Is(unicode.Katakana, r) ||
		unicode.Is(unicode.Hangul, r)
}

func containsCJK(s string) bool {
	for _, r := range s {
		if isCJKRune(r) {
			return true
		}
	}
	return false
}

// TokenizeCJKQuery splits a bare mixed CJK/ASCII query term into searchable pieces:
//   - Separates ASCII/Latin identifier runs from CJK runs (e.g. "stage1的lr是多少" -> ["stage1", "lr"]).
//   - Splits CJK runs around common particles/stopwords (e.g. "缓存的策略" -> ["缓存", "策略"]).
//   - Drops empty segments and punctuation.
func TokenizeCJKQuery(s string) []string {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return nil
	}

	// First split into contiguous runs of (ASCII word) vs (CJK) vs (separators).
	type run struct {
		text string
		cjk  bool
	}
	var runs []run
	var cur strings.Builder
	curKind := 0 // 0=none, 1=ascii, 2=cjk
	flush := func() {
		if cur.Len() > 0 {
			runs = append(runs, run{text: cur.String(), cjk: curKind == 2})
			cur.Reset()
		}
		curKind = 0
	}

	for _, r := range s {
		switch {
		case isCJKRune(r):
			if curKind != 2 {
				flush()
				curKind = 2
			}
			cur.WriteRune(r)
		case unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-' || r == '.':
			if curKind != 1 {
				flush()
				curKind = 1
			}
			cur.WriteRune(r)
		default:
			flush()
		}
	}
	flush()

	var out []string
	seen := make(map[string]struct{})
	add := func(piece string) {
		piece = strings.TrimSpace(piece)
		if piece == "" {
			return
		}
		if _, dup := seen[piece]; dup {
			return
		}
		seen[piece] = struct{}{}
		out = append(out, piece)
	}

	for _, r := range runs {
		if !r.cjk {
			add(r.text)
			continue
		}
		// Split CJK run by stopwords (longest-first).
		parts := splitCJKByStopwords(r.text)
		for _, p := range parts {
			add(p)
		}
	}
	return out
}

func splitCJKByStopwords(s string) []string {
	segments := []string{s}
	for _, sw := range cjkStopwords {
		var next []string
		for _, seg := range segments {
			if seg == "" {
				continue
			}
			if !strings.Contains(seg, sw) {
				next = append(next, seg)
				continue
			}
			for _, part := range strings.Split(seg, sw) {
				if part != "" {
					next = append(next, part)
				}
			}
		}
		segments = next
	}
	return segments
}
