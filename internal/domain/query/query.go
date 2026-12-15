// Package query parses structured search queries and scores candidate sessions.
//
// Supported syntax:
//   - in:repo or in:owner/repo
//   - owner:user
//   - runtime:omp
//   - -excluded or -"excluded phrase"
//   - "exact phrase"
//   - free terms
package query

import (
	"strings"
	"unicode"

	"github.com/CeChat/agit-go/internal/domain/text"
)

// Query is a parsed search query.
type Query struct {
	Raw      string
	Repo     string
	Owner    string
	Runtime  string
	Terms    []string
	Phrases  []string
	Excluded []string
}

// Document represents a searchable session record.
type Document struct {
	Owner   string
	Repo    string
	Runtime string
	Branch  string
	Title   string
	Body    string
	Tags    []string
}

// Parse parses a raw search query string into a structured Query.
func Parse(raw string) Query {
	q := Query{Raw: raw}
	tokens := lex(raw)

	for _, tok := range tokens {
		if tok.quoted {
			phrase := strings.TrimSpace(tok.value)
			if phrase == "" {
				continue
			}
			if tok.negated {
				q.Excluded = append(q.Excluded, strings.ToLower(phrase))
			} else {
				q.Phrases = append(q.Phrases, strings.ToLower(phrase))
			}
			continue
		}

		val := strings.TrimSpace(tok.value)
		if val == "" {
			continue
		}

		if tok.negated {
			q.Excluded = append(q.Excluded, strings.ToLower(val))
			continue
		}

		if colon := strings.IndexByte(val, ':'); colon > 0 && colon < len(val)-1 {
			key := strings.ToLower(val[:colon])
			arg := strings.TrimSpace(val[colon+1:])
			switch key {
			case "in":
				q.Repo = strings.ToLower(arg)
				continue
			case "owner":
				q.Owner = strings.ToLower(arg)
				continue
			case "runtime":
				q.Runtime = strings.ToLower(arg)
				continue
			}
		}

		q.Terms = append(q.Terms, strings.ToLower(val))
	}

	return q
}

// IsEmpty reports whether the query has no filters, terms, phrases, or exclusions.
func (q Query) IsEmpty() bool {
	return q.Repo == "" &&
		q.Owner == "" &&
		q.Runtime == "" &&
		len(q.Terms) == 0 &&
		len(q.Phrases) == 0 &&
		len(q.Excluded) == 0
}

// Matches evaluates whether doc satisfies all filters, terms, phrases, and
// exclusions in q, returning (matched, score).
func (q Query) Matches(doc Document) (bool, float64) {
	docOwner := strings.ToLower(strings.TrimSpace(doc.Owner))
	docRepo := strings.ToLower(strings.TrimSpace(doc.Repo))
	docRuntime := strings.ToLower(strings.TrimSpace(doc.Runtime))

	// Structured filters.
	if q.Owner != "" && docOwner != q.Owner {
		return false, 0
	}
	if q.Runtime != "" && docRuntime != q.Runtime {
		return false, 0
	}
	if q.Repo != "" {
		full := docRepo
		if docOwner != "" && !strings.Contains(docRepo, "/") {
			full = docOwner + "/" + docRepo
		}
		if strings.Contains(q.Repo, "/") {
			if full != q.Repo {
				return false, 0
			}
		} else {
			shortRepo := docRepo
			if idx := strings.LastIndexByte(shortRepo, '/'); idx >= 0 {
				shortRepo = shortRepo[idx+1:]
			}
			if shortRepo != q.Repo && full != q.Repo {
				return false, 0
			}
		}
	}

	titleNorm := text.Normalize(doc.Title)
	bodyNorm := text.Normalize(doc.Body)
	branchNorm := text.Normalize(doc.Branch)
	tagsNorm := text.Normalize(strings.Join(doc.Tags, " "))
	combined := strings.TrimSpace(strings.Join([]string{titleNorm, branchNorm, tagsNorm, bodyNorm}, " "))

	// Exclusions.
	for _, ex := range q.Excluded {
		if ex == "" {
			continue
		}
		if strings.Contains(combined, ex) {
			return false, 0
		}
	}

	score := 1.0

	// Exact phrases (all must match).
	for _, phrase := range q.Phrases {
		inTitle := strings.Contains(titleNorm, phrase)
		inBody := strings.Contains(bodyNorm, phrase)
		inMeta := strings.Contains(branchNorm, phrase) || strings.Contains(tagsNorm, phrase)
		if !inTitle && !inBody && !inMeta {
			return false, 0
		}
		if inTitle {
			score += 5.0
		}
		if inMeta {
			score += 2.0
		}
		if inBody {
			score += 3.0 * float64(minInt(strings.Count(bodyNorm, phrase), 5))
		}
	}

	// Free terms (all must match either as token or substring).
	titleTokens := tokenSet(text.Tokenize(doc.Title))
	bodyTokens := tokenCount(text.Tokenize(doc.Body))

	for _, term := range q.Terms {
		termTokens := text.Tokenize(term)
		inTitle := strings.Contains(titleNorm, term)
		inMeta := strings.Contains(branchNorm, term) || strings.Contains(tagsNorm, term)
		inBody := strings.Contains(bodyNorm, term)

		if !inTitle && !inMeta && !inBody {
			// Fall back to token-level check when punctuation differs.
			allToks := len(termTokens) > 0
			for _, tt := range termTokens {
				if !titleTokens[tt] && bodyTokens[tt] == 0 {
					allToks = false
					break
				}
			}
			if !allToks {
				return false, 0
			}
		}

		if inTitle || titleTokens[term] {
			score += 3.0
		}
		if inMeta {
			score += 1.5
		}
		if count := bodyTokens[term]; count > 0 {
			score += float64(minInt(count, 5))
		} else if inBody {
			score += 1.0
		}
	}

	return true, score
}

// Snippet extracts a highlighted-window snippet from body using the query's
// positive phrases and terms.
func (q Query) Snippet(body string, maxRunes int) string {
	highlights := make([]string, 0, len(q.Phrases)+len(q.Terms))
	highlights = append(highlights, q.Phrases...)
	highlights = append(highlights, q.Terms...)
	return text.ExtractSnippet(body, highlights, maxRunes)
}

type lexToken struct {
	value   string
	quoted  bool
	negated bool
}

func lex(s string) []lexToken {
	var out []lexToken
	runes := []rune(s)
	n := len(runes)
	i := 0

	for i < n {
		for i < n && unicode.IsSpace(runes[i]) {
			i++
		}
		if i >= n {
			break
		}

		negated := false
		if runes[i] == '-' && i+1 < n && !unicode.IsSpace(runes[i+1]) {
			negated = true
			i++
		}

		if runes[i] == '"' {
			i++ // skip opening quote
			var buf strings.Builder
			for i < n && runes[i] != '"' {
				if runes[i] == '\\' && i+1 < n && (runes[i+1] == '"' || runes[i+1] == '\\') {
					i++
				}
				buf.WriteRune(runes[i])
				i++
			}
			if i < n && runes[i] == '"' {
				i++ // skip closing quote
			}
			out = append(out, lexToken{value: buf.String(), quoted: true, negated: negated})
			continue
		}

		start := i
		for i < n && !unicode.IsSpace(runes[i]) {
			i++
		}
		out = append(out, lexToken{value: string(runes[start:i]), negated: negated})
	}
	return out
}

func tokenSet(toks []string) map[string]bool {
	m := make(map[string]bool, len(toks))
	for _, t := range toks {
		m[t] = true
	}
	return m
}

func tokenCount(toks []string) map[string]int {
	m := make(map[string]int, len(toks))
	for _, t := range toks {
		m[t]++
	}
	return m
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
