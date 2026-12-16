// Package query parses structured search queries and scores candidate sessions.
//
// Supported syntax (upstream Rust parity + backward-compatible extensions):
//   - in:prompt|reply|tool|output|edit|summary (or in:repo / in:owner/repo)
//   - repo:name or repo:owner/name (alias: agent:)
//   - owner:user
//   - runtime:claude-code|codex|omp|...
//   - tool:bash
//   - path:src/main.go
//   - turns:>20, turns:>=10, turns:<5, turns:<=5, turns:10
//   - is:public, is:private, is:fork, -is:fork
//   - category:..., state:..., sort:best|recent|turns, type:sessions|agents|prs|people
//   - -excluded or -"excluded phrase"
//   - "exact phrase"
//   - free terms (with CJK + ASCII mixed tokenization)
package query

import (
	"strconv"
	"strings"
	"unicode"

	"github.com/CeChat/agit-go/internal/domain/text"
)

// SearchType classifies the entity type being searched.
type SearchType string

const (
	SearchSessions SearchType = "sessions"
	SearchAgents   SearchType = "agents"
	SearchPRs      SearchType = "prs"
	SearchPeople   SearchType = "people"
)

// ParseSearchType parses a search type name (singular or plural).
func ParseSearchType(s string) (SearchType, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "sessions", "session":
		return SearchSessions, true
	case "agents", "agent":
		return SearchAgents, true
	case "prs", "pr", "pull_requests":
		return SearchPRs, true
	case "people", "person", "users", "user", "orgs", "org":
		return SearchPeople, true
	default:
		return "", false
	}
}

// EventScope identifies which semantic event class a hit may land on (`in:...`).
type EventScope string

const (
	ScopePrompt  EventScope = "prompt"
	ScopeReply   EventScope = "reply"
	ScopeTool    EventScope = "tool"
	ScopeOutput  EventScope = "output"
	ScopeEdit    EventScope = "edit"
	ScopeSummary EventScope = "summary"
)

// ParseEventScope parses an upstream `in:` scope qualifier value.
func ParseEventScope(s string) (EventScope, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "prompt", "prompts", "user":
		return ScopePrompt, true
	case "reply", "replies", "assistant":
		return ScopeReply, true
	case "tool", "tools":
		return ScopeTool, true
	case "output", "outputs", "result", "results":
		return ScopeOutput, true
	case "edit", "edits", "file":
		return ScopeEdit, true
	case "summary", "compact":
		return ScopeSummary, true
	default:
		return "", false
	}
}

// IsSecondhand reports whether content in this scope is a compact paraphrase.
func (s EventScope) IsSecondhand() bool {
	return s == ScopeSummary
}

// SortOrder defines result ordering (`sort:best|recent|turns`).
type SortOrder string

const (
	SortBest   SortOrder = "best"
	SortRecent SortOrder = "recent"
	SortTurns  SortOrder = "turns"
)

// ParseSortOrder parses a `sort:` qualifier value.
func ParseSortOrder(s string) (SortOrder, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "best", "match", "relevance":
		return SortBest, true
	case "recent", "updated", "new":
		return SortRecent, true
	case "turns", "length":
		return SortTurns, true
	default:
		return "", false
	}
}

// NumOp is the comparison operator for NumFilter.
type NumOp string

const (
	NumAtLeast NumOp = "at_least"
	NumAtMost  NumOp = "at_most"
	NumExactly NumOp = "exactly"
)

// NumFilter represents a numeric qualifier such as `turns:>20`, `turns:<=5`, `turns:10`.
type NumFilter struct {
	Op    NumOp
	Value int
}

// ParseNumFilter parses `>N`, `>=N`, `<N`, `<=N`, or `N`.
func ParseNumFilter(s string) (*NumFilter, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, false
	}
	if rest, ok := strings.CutPrefix(s, ">="); ok {
		n, err := strconv.Atoi(strings.TrimSpace(rest))
		if err != nil || n < 0 {
			return nil, false
		}
		return &NumFilter{Op: NumAtLeast, Value: n}, true
	}
	if rest, ok := strings.CutPrefix(s, "<="); ok {
		n, err := strconv.Atoi(strings.TrimSpace(rest))
		if err != nil || n < 0 {
			return nil, false
		}
		return &NumFilter{Op: NumAtMost, Value: n}, true
	}
	if rest, ok := strings.CutPrefix(s, ">"); ok {
		n, err := strconv.Atoi(strings.TrimSpace(rest))
		if err != nil || n < 0 {
			return nil, false
		}
		return &NumFilter{Op: NumAtLeast, Value: n + 1}, true
	}
	if rest, ok := strings.CutPrefix(s, "<"); ok {
		n, err := strconv.Atoi(strings.TrimSpace(rest))
		if err != nil || n <= 0 {
			return nil, false
		}
		return &NumFilter{Op: NumAtMost, Value: n - 1}, true
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 {
		return nil, false
	}
	return &NumFilter{Op: NumExactly, Value: n}, true
}

// Matches reports whether v satisfies the numeric filter.
func (f *NumFilter) Matches(v int) bool {
	if f == nil {
		return true
	}
	switch f.Op {
	case NumAtLeast:
		return v >= f.Value
	case NumAtMost:
		return v <= f.Value
	case NumExactly:
		return v == f.Value
	default:
		return true
	}
}

// ScopedEvent represents a single semantic event inside a Document for `in:` / `tool:` / `path:` filtering.
type ScopedEvent struct {
	Scope EventScope
	Text  string
	Tool  string
	Paths []string
}

// Query is a parsed search query.
type Query struct {
	Raw        string
	Repo       string
	Agent      string
	Owner      string
	Runtime    string
	Category   string
	Tool       string
	Path       string
	State      string
	Visibility string
	Fork       *bool
	Turns      *NumFilter
	Sort       SortOrder
	Type       SearchType
	Scopes     []EventScope
	Terms      []string
	Phrases    []string
	Excluded   []string
	Unknown    []string
}

// Document represents a searchable session record.
type Document struct {
	Owner      string
	Repo       string
	Runtime    string
	Branch     string
	Title      string
	Body       string
	Tags       []string
	Turns      int
	Visibility string
	IsFork     bool
	Category   string
	State      string
	Tools      []string
	Paths      []string
	Events     []ScopedEvent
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

		if colon := strings.IndexByte(val, ':'); colon > 0 && colon < len(val)-1 {
			key := strings.ToLower(val[:colon])
			arg := strings.TrimSpace(val[colon+1:])
			argLower := strings.ToLower(arg)

			if tok.negated {
				// Support `-is:fork` specifically (upstream parity).
				if key == "is" && argLower == "fork" {
					f := false
					q.Fork = &f
					continue
				}
				q.Excluded = append(q.Excluded, strings.ToLower(val))
				continue
			}

			switch key {
			case "in":
				if scope, ok := ParseEventScope(arg); ok {
					appendUniqueScope(&q.Scopes, scope)
				} else {
					// Backward-compatible `in:repo` / `in:owner/repo`.
					q.Repo = argLower
				}
				continue
			case "repo", "agent":
				q.Repo = argLower
				q.Agent = argLower
				continue
			case "owner":
				q.Owner = argLower
				continue
			case "runtime":
				q.Runtime = argLower
				continue
			case "tool":
				q.Tool = argLower
				continue
			case "path":
				q.Path = argLower
				continue
			case "category":
				q.Category = argLower
				continue
			case "state":
				q.State = argLower
				continue
			case "turns":
				if nf, ok := ParseNumFilter(arg); ok {
					q.Turns = nf
					continue
				}
			case "is":
				switch argLower {
				case "public", "private", "encrypted", "local_only":
					q.Visibility = argLower
					continue
				case "fork":
					t := true
					q.Fork = &t
					continue
				}
			case "sort":
				if s, ok := ParseSortOrder(arg); ok {
					q.Sort = s
					continue
				}
			case "type":
				if st, ok := ParseSearchType(arg); ok {
					q.Type = st
					continue
				}
			default:
				if looksLikeQualifier(key, arg) {
					q.Unknown = append(q.Unknown, val)
				}
			}
		}

		if tok.negated {
			q.Excluded = append(q.Excluded, strings.ToLower(val))
			continue
		}

		// Split bare terms with CJK + ASCII awareness when CJK characters are present.
		if containsCJK(val) {
			pieces := TokenizeCJKQuery(val)
			if len(pieces) == 0 {
				q.Terms = append(q.Terms, strings.ToLower(val))
			} else {
				for _, p := range pieces {
					appendUniqueString(&q.Terms, p)
				}
			}
		} else {
			q.Terms = append(q.Terms, strings.ToLower(val))
		}
	}

	return q
}

// IsEmpty reports whether the query has no filters, terms, phrases, or exclusions.
func (q Query) IsEmpty() bool {
	return q.Repo == "" &&
		q.Agent == "" &&
		q.Owner == "" &&
		q.Runtime == "" &&
		q.Category == "" &&
		q.Tool == "" &&
		q.Path == "" &&
		q.State == "" &&
		q.Visibility == "" &&
		q.Fork == nil &&
		q.Turns == nil &&
		len(q.Scopes) == 0 &&
		len(q.Terms) == 0 &&
		len(q.Phrases) == 0 &&
		len(q.Excluded) == 0
}

// HasTerms reports whether the query contains positive terms or phrases.
func (q Query) HasTerms() bool {
	return len(q.Terms) > 0 || len(q.Phrases) > 0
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
	if q.Category != "" && strings.ToLower(strings.TrimSpace(doc.Category)) != q.Category {
		return false, 0
	}
	if q.State != "" && strings.ToLower(strings.TrimSpace(doc.State)) != q.State {
		return false, 0
	}
	if q.Visibility != "" {
		docVis := strings.ToLower(strings.TrimSpace(doc.Visibility))
		if docVis != q.Visibility {
			return false, 0
		}
	}
	if q.Fork != nil && doc.IsFork != *q.Fork {
		return false, 0
	}
	if q.Turns != nil && !q.Turns.Matches(doc.Turns) {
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
	if q.Tool != "" && !docMatchesTool(doc, q.Tool) {
		return false, 0
	}
	if q.Path != "" && !docMatchesPath(doc, q.Path) {
		return false, 0
	}

	// Build effective searchable text (scoped when q.Scopes and doc.Events are present).
	titleNorm := text.Normalize(doc.Title)
	bodyNorm := text.Normalize(doc.Body)
	branchNorm := text.Normalize(doc.Branch)
	tagsNorm := text.Normalize(strings.Join(doc.Tags, " "))

	scopedMode := len(q.Scopes) > 0 && len(doc.Events) > 0
	var scopedBody string
	if scopedMode {
		var parts []string
		for _, ev := range doc.Events {
			if !scopeInList(ev.Scope, q.Scopes) {
				continue
			}
			if q.Tool != "" && ev.Tool != "" && !strings.Contains(strings.ToLower(ev.Tool), q.Tool) {
				continue
			}
			if ev.Text != "" {
				parts = append(parts, text.Normalize(ev.Text))
			}
		}
		if len(parts) == 0 {
			return false, 0
		}
		scopedBody = strings.Join(parts, "\n")
	} else if len(q.Scopes) > 0 && len(doc.Events) == 0 {
		// Document has no event-level breakdown; fall back to matching against body if non-empty.
		scopedBody = bodyNorm
	}

	combined := strings.TrimSpace(strings.Join([]string{titleNorm, branchNorm, tagsNorm, bodyNorm}, " "))
	if scopedMode {
		combined = scopedBody
	}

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

	if scopedMode {
		// Match phrases and terms strictly inside scopedBody.
		for _, phrase := range q.Phrases {
			if !strings.Contains(scopedBody, phrase) {
				return false, 0
			}
			score += 3.0 * float64(minInt(strings.Count(scopedBody, phrase), 5))
		}
		for _, term := range q.Terms {
			if !strings.Contains(scopedBody, term) {
				return false, 0
			}
			score += float64(minInt(strings.Count(scopedBody, term), 5))
		}
		return true, score
	}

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

func docMatchesTool(doc Document, wantTool string) bool {
	for _, t := range doc.Tools {
		if strings.Contains(strings.ToLower(t), wantTool) {
			return true
		}
	}
	for _, ev := range doc.Events {
		if ev.Tool != "" && strings.Contains(strings.ToLower(ev.Tool), wantTool) {
			return true
		}
	}
	return false
}

func docMatchesPath(doc Document, wantPath string) bool {
	for _, p := range doc.Paths {
		if strings.Contains(strings.ToLower(p), wantPath) {
			return true
		}
	}
	for _, ev := range doc.Events {
		for _, p := range ev.Paths {
			if strings.Contains(strings.ToLower(p), wantPath) {
				return true
			}
		}
	}
	return false
}

func scopeInList(s EventScope, list []EventScope) bool {
	for _, item := range list {
		if item == s {
			return true
		}
	}
	return false
}

func appendUniqueScope(dst *[]EventScope, s EventScope) {
	if !scopeInList(s, *dst) {
		*dst = append(*dst, s)
	}
}

func appendUniqueString(dst *[]string, s string) {
	for _, existing := range *dst {
		if existing == s {
			return
		}
	}
	*dst = append(*dst, s)
}

func looksLikeQualifier(key, arg string) bool {
	if key == "http" || key == "https" || key == "file" || key == "ssh" || key == "git" || strings.HasPrefix(arg, "//") {
		return false
	}
	for _, r := range key {
		if !((r >= 'a' && r <= 'z') || r == '_' || r == '-') {
			return false
		}
	}
	return len(key) >= 2 && len(key) <= 16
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
