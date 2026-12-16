package secrets

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/CeChat/agit-go/internal/adapter"
)

const (
	// InlineAllowPragma disables non-critical, non-custom secret findings on any line containing this marker.
	InlineAllowPragma = "agit:allow-secret"

	// DefaultEntropyThreshold is the minimum Shannon entropy (bits/byte) for
	// high-entropy assignment values to be flagged.
	DefaultEntropyThreshold = 3.5

	// DefaultMinEntropyLength is the minimum length of an assignment value
	// considered by the entropy detector.
	DefaultMinEntropyLength = 16
)

// Finding describes a single secret match in scanned text.
type Finding struct {
	RuleID      string   `json:"rule_id"`
	Description string   `json:"description"`
	Severity    Severity `json:"severity"`
	Match       string   `json:"-"` // Never serialized to JSON to prevent secret leakage.
	Masked      string   `json:"masked"`
	Line        int      `json:"line"`
	Start       int      `json:"start"`
	End         int      `json:"end"`
	Entropy     float64  `json:"entropy"`
}

// ValueHash returns the deterministic SHA-256 hex digest of the finding's matched secret.
func (f Finding) ValueHash() string {
	return HashSecret(f.Match)
}

// HashSecret computes the SHA-256 hex digest of a secret value for safe state comparison.
func HashSecret(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// Options configures a Scanner instance.
type Options struct {
	// Rules overrides the default built-in rules when non-nil.
	Rules []Rule
	// CustomSecrets registers low-entropy literal secrets that should always be detected.
	CustomSecrets []string
	// Allowlist lists exact secret strings to ignore.
	Allowlist []string
	// AllowlistHashes lists SHA-256 hex hashes of secret values to ignore.
	AllowlistHashes []string
	// IgnorePatterns lists regex patterns; any match whose value matches one is ignored.
	IgnorePatterns []string
	// DisableEntropy disables the Shannon entropy assignment detector when true.
	DisableEntropy bool
	// EntropyThreshold overrides DefaultEntropyThreshold when > 0.
	EntropyThreshold float64
	// MinEntropyLength overrides DefaultMinEntropyLength when > 0.
	MinEntropyLength int
}

// Scanner detects secrets in plain text and agent sessions.
// A Scanner is safe for concurrent use once constructed.
type Scanner struct {
	rules            []Rule
	customLiterals   []string // sorted longest-first for deterministic overlap handling
	allowlist        map[string]struct{}
	allowlistHashes  map[string]struct{}
	ignoreRegexes    []*regexp.Regexp
	disableEntropy   bool
	entropyThreshold float64
	minEntropyLength int
}

// Default returns a Scanner configured with all built-in rules and default entropy settings.
func Default() *Scanner {
	s, _ := New(Options{})
	return s
}

// New constructs a Scanner from Options.
func New(opts Options) (*Scanner, error) {
	rules := opts.Rules
	if rules == nil {
		rules = DefaultRules()
	} else {
		copied := make([]Rule, len(rules))
		copy(copied, rules)
		rules = copied
	}

	allow := make(map[string]struct{}, len(opts.Allowlist))
	for _, a := range opts.Allowlist {
		if a != "" {
			allow[a] = struct{}{}
		}
	}

	allowHashes := make(map[string]struct{}, len(opts.AllowlistHashes))
	for _, h := range opts.AllowlistHashes {
		h = strings.ToLower(strings.TrimSpace(h))
		if h != "" {
			allowHashes[h] = struct{}{}
		}
	}

	ignoreRegexes := make([]*regexp.Regexp, 0, len(opts.IgnorePatterns))
	for _, pat := range opts.IgnorePatterns {
		if pat == "" {
			continue
		}
		re, err := regexp.Compile(pat)
		if err != nil {
			return nil, fmt.Errorf("invalid ignore pattern %q: %w", pat, err)
		}
		ignoreRegexes = append(ignoreRegexes, re)
	}

	seenLiterals := make(map[string]struct{}, len(opts.CustomSecrets))
	literals := make([]string, 0, len(opts.CustomSecrets))
	for _, lit := range opts.CustomSecrets {
		if lit == "" {
			continue
		}
		if _, dup := seenLiterals[lit]; dup {
			continue
		}
		seenLiterals[lit] = struct{}{}
		literals = append(literals, lit)
	}
	sort.Slice(literals, func(i, j int) bool {
		if len(literals[i]) != len(literals[j]) {
			return len(literals[i]) > len(literals[j])
		}
		return literals[i] < literals[j]
	})

	threshold := opts.EntropyThreshold
	if threshold <= 0 {
		threshold = DefaultEntropyThreshold
	}
	minLen := opts.MinEntropyLength
	if minLen <= 0 {
		minLen = DefaultMinEntropyLength
	}

	return &Scanner{
		rules:            rules,
		customLiterals:   literals,
		allowlist:        allow,
		allowlistHashes:  allowHashes,
		ignoreRegexes:    ignoreRegexes,
		disableEntropy:   opts.DisableEntropy,
		entropyThreshold: threshold,
		minEntropyLength: minLen,
	}, nil
}

type candidate struct {
	finding  Finding
	priority int
}

// ScanText scans text for secrets using built-in rules, custom literals,
// and the Shannon entropy assignment detector.
func (s *Scanner) ScanText(text string) []Finding {
	if text == "" {
		return nil
	}

	lineIndex := buildLineIndex(text)
	lowerText := strings.ToLower(text)
	var candidates []candidate

	// 1. Custom literal dictionary (highest priority so registered low-entropy
	//    secrets are always caught accurately).
	for _, lit := range s.customLiterals {
		offset := 0
		for offset < len(text) {
			idx := strings.Index(text[offset:], lit)
			if idx < 0 {
				break
			}
			start := offset + idx
			end := start + len(lit)
			offset = end

			if s.isIgnored(text, lineIndex, start, lit, "custom_secret", SeverityCritical) {
				continue
			}
			candidates = append(candidates, candidate{
				finding: Finding{
					RuleID:      "custom_secret",
					Description: "User-registered custom secret",
					Severity:    SeverityCritical,
					Match:       lit,
					Masked:      MaskSecret(lit),
					Line:        lineIndex.lineOf(start),
					Start:       start,
					End:         end,
					Entropy:     ShannonEntropy(lit),
				},
				priority: 110,
			})
		}
	}

	// 2. Built-in / configured regex rules (with fast keyword prefiltering).
	for _, rule := range s.rules {
		if rule.Pattern == nil {
			continue
		}
		if len(rule.Keywords) > 0 && !containsAny(lowerText, rule.Keywords) {
			continue
		}
		if rule.CaptureGroup > 0 {
			matches := rule.Pattern.FindAllStringSubmatchIndex(text, -1)
			for _, loc := range matches {
				gIdx := rule.CaptureGroup * 2
				if gIdx+1 >= len(loc) || loc[gIdx] < 0 || loc[gIdx+1] < 0 {
					continue
				}
				start, end := loc[gIdx], loc[gIdx+1]
				val := text[start:end]
				ent := ShannonEntropy(val)
				if !ruleAcceptsMatch(rule, val, ent) {
					continue
				}
				if s.isIgnored(text, lineIndex, start, val, rule.ID, rule.Severity) {
					continue
				}
				candidates = append(candidates, candidate{
					finding: Finding{
						RuleID:      rule.ID,
						Description: rule.Description,
						Severity:    rule.Severity,
						Match:       val,
						Masked:      MaskSecret(val),
						Line:        lineIndex.lineOf(start),
						Start:       start,
						End:         end,
						Entropy:     ent,
					},
					priority: rule.Priority,
				})
			}
		} else {
			matches := rule.Pattern.FindAllStringIndex(text, -1)
			for _, loc := range matches {
				start, end := loc[0], loc[1]
				val := text[start:end]
				ent := ShannonEntropy(val)
				if !ruleAcceptsMatch(rule, val, ent) {
					continue
				}
				if s.isIgnored(text, lineIndex, start, val, rule.ID, rule.Severity) {
					continue
				}
				candidates = append(candidates, candidate{
					finding: Finding{
						RuleID:      rule.ID,
						Description: rule.Description,
						Severity:    rule.Severity,
						Match:       val,
						Masked:      MaskSecret(val),
						Line:        lineIndex.lineOf(start),
						Start:       start,
						End:         end,
						Entropy:     ent,
					},
					priority: rule.Priority,
				})
			}
		}
	}

	// 3. Shannon entropy detector in assignment contexts.
	if !s.disableEntropy {
		matches := assignmentPattern.FindAllStringSubmatchIndex(text, -1)
		for _, loc := range matches {
			start, end := -1, -1
			for g := 1; g <= 3; g++ {
				if g*2+1 < len(loc) && loc[g*2] >= 0 && loc[g*2+1] >= 0 {
					start, end = loc[g*2], loc[g*2+1]
					break
				}
			}
			if start < 0 || end-start < s.minEntropyLength {
				continue
			}
			val := text[start:end]
			if isLikelyPlaceholder(val) {
				continue
			}
			ent := ShannonEntropy(val)
			if ent < s.entropyThreshold {
				continue
			}
			sev := SeverityMedium
			if ent >= 4.2 && len(val) >= 24 {
				sev = SeverityHigh
			}
			if s.isIgnored(text, lineIndex, start, val, "high_entropy_secret", sev) {
				continue
			}
			candidates = append(candidates, candidate{
				finding: Finding{
					RuleID:      "high_entropy_secret",
					Description: "High-entropy secret in assignment context",
					Severity:    sev,
					Match:       val,
					Masked:      MaskSecret(val),
					Line:        lineIndex.lineOf(start),
					Start:       start,
					End:         end,
					Entropy:     ent,
				},
				priority: 40,
			})
		}
	}

	if len(candidates) == 0 {
		return nil
	}

	return resolveOverlaps(candidates)
}

func containsAny(lowerText string, keywords []string) bool {
	for _, kw := range keywords {
		if kw != "" && strings.Contains(lowerText, kw) {
			return true
		}
	}
	return false
}

func ruleAcceptsMatch(rule Rule, val string, ent float64) bool {
	if val == "" {
		return false
	}
	if rule.ExcludePrefix != "" && strings.HasPrefix(val, rule.ExcludePrefix) {
		return false
	}
	if rule.MinEntropy > 0 && ent < rule.MinEntropy {
		return false
	}
	if len(rule.Stopwords) > 0 {
		lv := strings.ToLower(val)
		for _, sw := range rule.Stopwords {
			if sw != "" && strings.Contains(lv, sw) {
				return false
			}
		}
	}
	for _, are := range rule.AllowRegexes {
		if are != nil && are.MatchString(val) {
			return false
		}
	}
	return true
}

// ScanSession scans all textual fields of an adapter.Session (title, cwd, event text, and paths).
func (s *Scanner) ScanSession(session *adapter.Session) []Finding {
	if session == nil {
		return nil
	}
	var all []Finding
	if session.Title != "" {
		all = append(all, s.ScanText(session.Title)...)
	}
	if session.Cwd != "" {
		all = append(all, s.ScanText(session.Cwd)...)
	}
	for _, ev := range session.Events {
		if ev.Text != "" {
			all = append(all, s.ScanText(ev.Text)...)
		}
		for _, p := range ev.Paths {
			if p != "" {
				all = append(all, s.ScanText(p)...)
			}
		}
	}
	return all
}

func (s *Scanner) isIgnored(text string, li lineIndex, start int, val, ruleID string, severity Severity) bool {
	if _, ok := s.allowlist[val]; ok {
		return true
	}
	if len(s.allowlistHashes) > 0 {
		if _, ok := s.allowlistHashes[HashSecret(val)]; ok {
			return true
		}
	}
	if ruleID != "custom_secret" && severity != SeverityCritical {
		lineText := li.lineText(text, start)
		if strings.Contains(lineText, InlineAllowPragma) {
			return true
		}
	}
	for _, re := range s.ignoreRegexes {
		if re.MatchString(val) {
			return true
		}
	}
	return false
}

// resolveOverlaps picks non-overlapping findings, preferring higher priority,
// higher severity, and longer spans, then returns them sorted by Start offset.
func resolveOverlaps(candidates []candidate) []Finding {
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].priority != candidates[j].priority {
			return candidates[i].priority > candidates[j].priority
		}
		ri, rj := severityRank(candidates[i].finding.Severity), severityRank(candidates[j].finding.Severity)
		if ri != rj {
			return ri > rj
		}
		lenI := candidates[i].finding.End - candidates[i].finding.Start
		lenJ := candidates[j].finding.End - candidates[j].finding.Start
		if lenI != lenJ {
			return lenI > lenJ
		}
		if candidates[i].finding.Start != candidates[j].finding.Start {
			return candidates[i].finding.Start < candidates[j].finding.Start
		}
		return candidates[i].finding.RuleID < candidates[j].finding.RuleID
	})

	selected := make([]Finding, 0, len(candidates))
	for _, c := range candidates {
		overlaps := false
		for _, kept := range selected {
			if c.finding.Start < kept.End && kept.Start < c.finding.End {
				overlaps = true
				break
			}
		}
		if !overlaps {
			selected = append(selected, c.finding)
		}
	}

	sort.Slice(selected, func(i, j int) bool {
		if selected[i].Start != selected[j].Start {
			return selected[i].Start < selected[j].Start
		}
		if selected[i].End != selected[j].End {
			return selected[i].End < selected[j].End
		}
		return selected[i].RuleID < selected[j].RuleID
	})

	return selected
}

type lineIndex struct {
	starts []int
}

func buildLineIndex(text string) lineIndex {
	starts := []int{0}
	for i := 0; i < len(text); i++ {
		if text[i] == '\n' && i+1 <= len(text) {
			starts = append(starts, i+1)
		}
	}
	return lineIndex{starts: starts}
}

func (li lineIndex) lineOf(offset int) int {
	idx := sort.Search(len(li.starts), func(i int) bool {
		return li.starts[i] > offset
	})
	if idx == 0 {
		return 1
	}
	return idx
}

func (li lineIndex) lineText(text string, offset int) string {
	lineNum := li.lineOf(offset)
	start := li.starts[lineNum-1]
	end := len(text)
	if lineNum < len(li.starts) {
		end = li.starts[lineNum]
	}
	return text[start:end]
}
