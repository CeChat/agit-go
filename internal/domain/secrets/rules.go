// Package secrets provides high-speed secret detection for text and agent sessions,
// combining built-in provider rules, the full Gitleaks-compatible rule set (~235+ rules),
// Shannon entropy analysis, custom literal dictionaries, allowlist/blocklist/review state
// persistence, and inline-pragma filtering.
package secrets

import (
	"math"
	"regexp"
	"strings"
)

// Severity classifies the confidence and risk level of a secret finding.
type Severity string

const (
	SeverityCritical Severity = "critical"
	SeverityHigh     Severity = "high"
	SeverityMedium   Severity = "medium"
	SeverityLow      Severity = "low"
)

// severityRank orders severities for deduplication and policy comparisons.
func severityRank(s Severity) int {
	switch s {
	case SeverityCritical:
		return 4
	case SeverityHigh:
		return 3
	case SeverityMedium:
		return 2
	case SeverityLow:
		return 1
	default:
		return 0
	}
}

// Rule defines a compiled regex-based secret detection rule.
type Rule struct {
	ID          string
	Description string
	Severity    Severity
	Pattern     *regexp.Regexp
	// CaptureGroup selects which submatch group holds the secret span (0 = full match).
	CaptureGroup int
	// Priority resolves overlapping matches (higher wins).
	Priority int
	// ExcludePrefix optionally skips matches beginning with this prefix.
	ExcludePrefix string
	// MinEntropy optionally requires matched values to have Shannon entropy >= MinEntropy.
	MinEntropy float64
	// Keywords are lowercase substrings used as a fast prefilter before executing Pattern.
	// When non-empty, at least one keyword must appear in the lowercased text.
	Keywords []string
	// AllowRegexes optionally skip matches whose value matches any pattern here.
	AllowRegexes []*regexp.Regexp
	// Stopwords optionally skip matches whose lowercased value contains any stopword.
	Stopwords []string
}

// DefaultRules returns all built-in and Gitleaks-compatible secret detection rules.
func DefaultRules() []Rule {
	return loadAllDefaultRules()
}

// CoreBuiltinRules returns only the original 14 high-priority canonical rules.
func CoreBuiltinRules() []Rule {
	cp := make([]Rule, len(builtinRules))
	copy(cp, builtinRules)
	return cp
}

var builtinRules = []Rule{
	{
		ID:          "private_key_pem",
		Description: "PEM private key",
		Severity:    SeverityCritical,
		Pattern:     regexp.MustCompile(`(?s)-----BEGIN (?:[A-Z0-9]+ )*PRIVATE KEY-----.*?-----END (?:[A-Z0-9]+ )*PRIVATE KEY-----`),
		Priority:    100,
		Keywords:    []string{"private key"},
	},
	{
		ID:          "private_key_pem",
		Description: "Truncated PEM private key",
		Severity:    SeverityCritical,
		Pattern:     regexp.MustCompile(`(?m)-----BEGIN (?:[A-Z0-9]+ )*PRIVATE KEY-----(?:(?:[ \t]*\r?\n(?:Proc-Type|DEK-Info):[^\r\n]*)+(?:[ \t]*\r?\n)?)?(?:[ \t]*\r?\n[A-Za-z0-9+/=]{4,}[ \t]*\r?$)*`),
		Priority:    99,
		Keywords:    []string{"private key"},
	},
	{
		ID:          "anthropic_api_key",
		Description: "Anthropic API key",
		Severity:    SeverityCritical,
		Pattern:     regexp.MustCompile(`\bsk-ant-[A-Za-z0-9_-]{20,}\b`),
		Priority:    95,
		Keywords:    []string{"sk-ant-"},
	},
	{
		ID:          "stripe_key",
		Description: "Stripe live API or restricted key",
		Severity:    SeverityCritical,
		Pattern:     regexp.MustCompile(`\b(?:sk|rk)_live_[0-9A-Za-z]{24,}\b`),
		Priority:    95,
		Keywords:    []string{"_live_"},
	},
	{
		ID:          "github_pat",
		Description: "GitHub personal access or OAuth token",
		Severity:    SeverityCritical,
		Pattern:     regexp.MustCompile(`\b(?:ghp_[A-Za-z0-9]{30,255}|github_pat_[A-Za-z0-9_]{22,255}|gho_[A-Za-z0-9]{30,255}|ghs_[A-Za-z0-9]{30,255})\b`),
		Priority:    90,
		Keywords:    []string{"ghp_", "github_pat_", "gho_", "ghs_"},
	},
	{
		ID:          "aws_access_key",
		Description: "AWS Access Key ID",
		Severity:    SeverityCritical,
		Pattern:     regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),
		Priority:    90,
		Keywords:    []string{"akia"},
	},
	{
		ID:           "aws_secret_key",
		Description:  "AWS Secret Access Key",
		Severity:     SeverityCritical,
		Pattern:      regexp.MustCompile(`(?i)(?:aws_secret_access_key|aws_secret_key|aws_secret)\s*[:=]\s*["']?([A-Za-z0-9/+=]{40})["']?`),
		CaptureGroup: 1,
		Priority:     90,
		Keywords:     []string{"aws_secret"},
	},
	{
		ID:            "openai_api_key",
		Description:   "OpenAI API key",
		Severity:      SeverityCritical,
		Pattern:       regexp.MustCompile(`\bsk-(?:proj-|svcacct-)?[A-Za-z0-9_-]{20,}\b`),
		Priority:      85,
		ExcludePrefix: "sk-ant-",
		Keywords:      []string{"sk-"},
	},
	{
		ID:          "google_api_key",
		Description: "Google API key",
		Severity:    SeverityHigh,
		Pattern:     regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}\b`),
		Priority:    85,
		Keywords:    []string{"aiza"},
	},
	{
		ID:          "slack_token",
		Description: "Slack API token",
		Severity:    SeverityCritical,
		Pattern:     regexp.MustCompile(`\bxox[baprs]-[0-9A-Za-z-]{10,}\b`),
		Priority:    85,
		Keywords:    []string{"xox"},
	},
	{
		ID:          "database_url",
		Description: "Database connection string with embedded credentials",
		Severity:    SeverityCritical,
		Pattern:     regexp.MustCompile(`\b(?:postgres(?:ql)?|mysql|mongodb(?:\+srv)?|rediss?)://[^\s:@/"']+:[^\s@/"']+@[^\s/"']+`),
		Priority:    80,
		Keywords:    []string{"://"},
	},
	{
		ID:          "jwt_token",
		Description: "JSON Web Token (JWT)",
		Severity:    SeverityHigh,
		Pattern:     regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{4,}\.eyJ[A-Za-z0-9_-]{4,}\.[A-Za-z0-9_-]{10,}\b`),
		Priority:    75,
		Keywords:    []string{"eyj"},
	},
	{
		ID:           "auth_header",
		Description:  "HTTP Bearer or Basic authentication credential",
		Severity:     SeverityHigh,
		Pattern:      regexp.MustCompile(`(?i)\bAuthorization\s*:\s*((?:Bearer|Basic)\s+[A-Za-z0-9._~+/=-]{8,})`),
		CaptureGroup: 1,
		Priority:     70,
		Keywords:     []string{"authorization"},
	},
	{
		ID:          "bearer_token",
		Description: "Standalone Bearer or Basic authentication token",
		Severity:    SeverityHigh,
		Pattern:     regexp.MustCompile(`(?i)\b(?:Bearer\s+[A-Za-z0-9._~+/=-]{20,}|Basic\s+[A-Za-z0-9+/=]{16,})`),
		Priority:    65,
		Keywords:    []string{"bearer ", "basic "},
	},
}

// assignmentPattern matches secret-like key/value assignments for entropy analysis.
var assignmentPattern = regexp.MustCompile(
	`(?i)\b(?:[a-z0-9_.-]*(?:api[_-]?key|secret|token|password|passwd|pwd|access[_-]?key|auth[_-]?key|client[_-]?secret|private[_-]?key|signing[_-]?key|encryption[_-]?key))\s*(?:[:=])\s*(?:"([^"\r\n]{12,})"|'([^'\r\n]{12,})'|([A-Za-z0-9_/+=-]{16,}))`,
)

// uuidPattern matches standard RFC 4122 UUIDs to avoid false positives in entropy detection.
var uuidPattern = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// ShannonEntropy computes the Shannon entropy (bits per byte) of s.
func ShannonEntropy(s string) float64 {
	if len(s) == 0 {
		return 0
	}
	var counts [256]int
	for i := 0; i < len(s); i++ {
		counts[s[i]]++
	}
	n := float64(len(s))
	var entropy float64
	for _, c := range counts {
		if c == 0 {
			continue
		}
		p := float64(c) / n
		entropy -= p * math.Log2(p)
	}
	return entropy
}

// MaskSecret returns a safe preview of a matched secret without exposing its full value.
func MaskSecret(s string) string {
	n := len(s)
	if n == 0 {
		return ""
	}
	if n <= 8 {
		return "****"
	}
	if n <= 12 {
		return s[:2] + "..." + s[n-2:]
	}
	return s[:4] + "..." + s[n-2:]
}

// isLikelyPlaceholder filters common non-secret example/dummy values in entropy scans.
func isLikelyPlaceholder(v string) bool {
	if uuidPattern.MatchString(v) {
		return true
	}
	lower := strings.ToLower(v)
	placeholders := []string{
		"example", "placeholder", "changeme", "your_api_key", "your-api-key",
		"your_secret", "your-secret", "your_token", "your-token",
		"redacted", "dummy", "test_key", "test-key", "fake_", "sample",
		"xxxx", "000000", "111111", "abcdef", "12345678",
	}
	for _, p := range placeholders {
		if strings.Contains(lower, p) {
			return true
		}
	}
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		return true
	}
	if strings.Contains(v, "/") && (strings.HasPrefix(v, "/") || strings.HasPrefix(v, "./") || strings.HasPrefix(v, "../")) {
		return true
	}
	return false
}
