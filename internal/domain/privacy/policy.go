package privacy

import (
	"fmt"
	"strings"

	"github.com/CeChat/agit-go/internal/domain/secrets"
)

// Mode defines the privacy enforcement level for a repository or global default.
type Mode string

const (
	// ModePublic permits publication only after all secrets are cleared or redacted.
	ModePublic Mode = "public"

	// ModePrivate encrypts publication in a Privacy Envelope; critical/high secrets
	// are still blocked or require redaction (fail-closed for real credentials).
	ModePrivate Mode = "private"

	// ModeStrict blocks publication if any secret finding of any severity is detected.
	ModeStrict Mode = "strict"
)

// ParseMode parses a case-insensitive privacy mode string.
func ParseMode(s string) (Mode, error) {
	switch Mode(strings.ToLower(strings.TrimSpace(s))) {
	case ModePublic:
		return ModePublic, nil
	case ModePrivate:
		return ModePrivate, nil
	case ModeStrict:
		return ModeStrict, nil
	default:
		return "", fmt.Errorf("privacy: unknown mode %q (expected public, private, or strict)", s)
	}
}

// Valid reports whether m is a recognized privacy mode.
func (m Mode) Valid() bool {
	switch m {
	case ModePublic, ModePrivate, ModeStrict:
		return true
	default:
		return false
	}
}

// Action describes the enforcement outcome of a privacy policy check.
type Action string

const (
	ActionAllow  Action = "allow"
	ActionRedact Action = "redact"
	ActionBlock  Action = "block"
)

// Decision is the fail-closed result of evaluating secret findings against a Mode.
type Decision struct {
	Allowed  bool              `json:"allowed"`
	Action   Action            `json:"action"`
	Mode     Mode              `json:"mode"`
	Reason   string            `json:"reason"`
	Findings []secrets.Finding `json:"findings,omitempty"`
	Blocked  []secrets.Finding `json:"blocked,omitempty"`
}

// Evaluate performs a fail-closed publication check on findings under mode.
//
// Enforcement rules:
//   - Unrecognized or empty mode: fail closed (ActionBlock, Allowed=false).
//   - ModeStrict: any finding of any severity blocks publication (ActionBlock).
//   - ModePublic: Critical or High findings block publication (ActionBlock);
//     Medium or Low findings require redaction before publication (ActionRedact, Allowed=false).
//   - ModePrivate: Critical findings block publication (ActionBlock); High findings
//     require redaction (ActionRedact, Allowed=false); Medium or Low findings are
//     allowed under envelope encryption (ActionAllow, Allowed=true).
func Evaluate(findings []secrets.Finding, mode Mode) Decision {
	if !mode.Valid() {
		return Decision{
			Allowed:  false,
			Action:   ActionBlock,
			Mode:     mode,
			Reason:   fmt.Sprintf("fail-closed: unrecognized privacy mode %q", mode),
			Findings: cloneFindings(findings),
			Blocked:  cloneFindings(findings),
		}
	}

	if len(findings) == 0 {
		return Decision{
			Allowed: true,
			Action:  ActionAllow,
			Mode:    mode,
			Reason:  "no secrets detected",
		}
	}

	copied := cloneFindings(findings)

	switch mode {
	case ModeStrict:
		return Decision{
			Allowed:  false,
			Action:   ActionBlock,
			Mode:     mode,
			Reason:   fmt.Sprintf("strict mode blocks publication: %d secret finding(s) detected", len(copied)),
			Findings: copied,
			Blocked:  copied,
		}

	case ModePublic:
		var criticalOrHigh []secrets.Finding
		for _, f := range copied {
			if f.Severity == secrets.SeverityCritical || f.Severity == secrets.SeverityHigh {
				criticalOrHigh = append(criticalOrHigh, f)
			}
		}
		if len(criticalOrHigh) > 0 {
			return Decision{
				Allowed:  false,
				Action:   ActionBlock,
				Mode:     mode,
				Reason:   fmt.Sprintf("public mode blocks publication: %d critical/high secret finding(s) detected", len(criticalOrHigh)),
				Findings: copied,
				Blocked:  criticalOrHigh,
			}
		}
		return Decision{
			Allowed:  false,
			Action:   ActionRedact,
			Mode:     mode,
			Reason:   fmt.Sprintf("public mode requires redaction before publishing: %d finding(s) detected", len(copied)),
			Findings: copied,
			Blocked:  copied,
		}

	case ModePrivate:
		var blocked []secrets.Finding
		var high []secrets.Finding
		for _, f := range copied {
			switch f.Severity {
			case secrets.SeverityLow, secrets.SeverityMedium:
				// Explicitly allowed under envelope encryption.
			case secrets.SeverityHigh:
				high = append(high, f)
			default:
				// SeverityCritical or any unknown/empty severity fails closed.
				blocked = append(blocked, f)
			}
		}
		if len(blocked) > 0 {
			return Decision{
				Allowed:  false,
				Action:   ActionBlock,
				Mode:     mode,
				Reason:   fmt.Sprintf("private mode blocks publication: %d critical/unknown-severity secret finding(s) detected", len(blocked)),
				Findings: copied,
				Blocked:  blocked,
			}
		}
		if len(high) > 0 {
			return Decision{
				Allowed:  false,
				Action:   ActionRedact,
				Mode:     mode,
				Reason:   fmt.Sprintf("private mode requires redaction: %d high-severity finding(s) detected", len(high)),
				Findings: copied,
				Blocked:  high,
			}
		}
		return Decision{
			Allowed:  true,
			Action:   ActionAllow,
			Mode:     mode,
			Reason:   fmt.Sprintf("private mode allows encrypted publication with %d low/medium finding(s)", len(copied)),
			Findings: copied,
		}
	}

	// Unreachable due to mode.Valid() check above, kept fail-closed defensively.
	return Decision{
		Allowed:  false,
		Action:   ActionBlock,
		Mode:     mode,
		Reason:   "fail-closed: unhandled privacy mode",
		Findings: copied,
		Blocked:  copied,
	}
}

// Policy holds global and per-repository privacy mode overrides.
type Policy struct {
	Global Mode            `json:"global"`
	Repos  map[string]Mode `json:"repos,omitempty"`
}

// ModeForRepo resolves the effective privacy Mode for repo.
// Per-repo overrides take precedence over Global; invalid/unset modes fail closed to ModeStrict.
func (p Policy) ModeForRepo(repo string) Mode {
	if repo != "" && p.Repos != nil {
		if m, ok := p.Repos[repo]; ok {
			if m.Valid() {
				return m
			}
			return ModeStrict
		}
	}
	if p.Global.Valid() {
		return p.Global
	}
	return ModeStrict
}

func cloneFindings(in []secrets.Finding) []secrets.Finding {
	if len(in) == 0 {
		return nil
	}
	out := make([]secrets.Finding, len(in))
	copy(out, in)
	return out
}
