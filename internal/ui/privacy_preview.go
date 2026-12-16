package ui

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// NativeRecordOmissionReason is the standard omission reason for runtime-native bookkeeping records.
const NativeRecordOmissionReason = "native runtime bookkeeping record"

// Projection action constants matching upstream Rust ProjectionAction.
const (
	ProjectionActionAllowPath     = "allow_path"
	ProjectionActionExcludeSource = "exclude_source"
	ProjectionActionRewriteText   = "rewrite_text"
	ProjectionActionMaskSecret    = "mask_secret"
)

// ProjectionNotice records a single omitted source record and its reason.
type ProjectionNotice struct {
	Record int    `json:"record"`
	Reason string `json:"reason"`
}

// ProjectionDecision summarizes matches for one privacy rule and action.
type ProjectionDecision struct {
	Action  string `json:"action"`
	Rule    string `json:"rule"`
	Matches int    `json:"matches"`
}

// ProjectionDetails holds policy metadata and per-rule processing decisions.
type ProjectionDetails struct {
	PolicyVersion string               `json:"policy_version"`
	PolicyDigest  string               `json:"policy_digest"`
	Decisions     []ProjectionDecision `json:"decisions"`
}

// ProjectionReport summarizes privacy projection results for a session.
type ProjectionReport struct {
	Records       int                `json:"records"`
	Omissions     []ProjectionNotice `json:"omissions"`
	Replacements  int                `json:"replacements"`
	SecretMatches int                `json:"secret_matches"`
	Details       *ProjectionDetails `json:"details,omitempty"`
}

// BookkeepingCount pairs a runtime bookkeeping record kind with its count.
type BookkeepingCount struct {
	Kind  string `json:"kind"`
	Count int    `json:"count"`
}

// LeftOut tracks records excluded whole from public content, separated into
// runtime bookkeeping and conversation records.
type LeftOut struct {
	Bookkeeping  []BookkeepingCount `json:"bookkeeping"`
	Runtimes     []string           `json:"runtimes"`
	Conversation map[int]string     `json:"conversation"`
}

// PrivacyPreviewRenderer formats privacy preview reports and checked content
// while keeping terminal control characters escaped and content distinct from labels.
type PrivacyPreviewRenderer struct {
	Theme *Theme
}

// NewPrivacyPreviewRenderer creates a PrivacyPreviewRenderer with the given theme
// (defaulting to PlainTheme when nil).
func NewPrivacyPreviewRenderer(theme *Theme) *PrivacyPreviewRenderer {
	if theme == nil {
		theme = PlainTheme()
	}
	return &PrivacyPreviewRenderer{Theme: theme}
}

// RenderReport formats a ProjectionReport and LeftOut summary into a string.
func (r *PrivacyPreviewRenderer) RenderReport(report ProjectionReport, leftOut LeftOut) string {
	var buf bytes.Buffer
	_ = r.WriteReport(&buf, report, leftOut)
	return buf.String()
}

// WriteReport writes a formatted ProjectionReport and LeftOut summary to w.
func (r *PrivacyPreviewRenderer) WriteReport(w io.Writer, report ProjectionReport, leftOut LeftOut) error {
	if _, err := fmt.Fprintf(
		w,
		"Privacy preview: %d records checked, %d omissions, %d replacements, %d secret matches\n",
		report.Records,
		len(report.Omissions),
		report.Replacements,
		report.SecretMatches,
	); err != nil {
		return err
	}
	if err := r.writeLeftOut(w, leftOut); err != nil {
		return err
	}
	for _, notice := range report.Omissions {
		reason := notice.Reason
		if notice.Reason == NativeRecordOmissionReason {
			kind, ok := leftOut.Conversation[notice.Record]
			if !ok {
				continue
			}
			reason = fmt.Sprintf("%s (%s), a record of the conversation", NativeRecordOmissionReason, kind)
		}
		if _, err := fmt.Fprintf(w, "  Source LOG record %d: omitted from public content\n", notice.Record+1); err != nil {
			return err
		}
		if err := r.WriteValue(w, reason, 4); err != nil {
			return err
		}
	}
	if report.Details != nil {
		d := report.Details
		if _, err := fmt.Fprintf(
			w,
			"Policy version %s: %s (%d processing decisions)\n",
			d.PolicyVersion,
			d.PolicyDigest,
			len(d.Decisions),
		); err != nil {
			return err
		}
		for _, action := range []string{
			ProjectionActionAllowPath,
			ProjectionActionExcludeSource,
			ProjectionActionRewriteText,
			ProjectionActionMaskSecret,
		} {
			matches := 0
			for _, dec := range d.Decisions {
				if dec.Action == action {
					matches += dec.Matches
				}
			}
			if matches > 0 {
				if _, err := fmt.Fprintf(w, "  %s: %d matches\n", action, matches); err != nil {
					return err
				}
			}
		}
		rules := make(map[string]int)
		for _, dec := range d.Decisions {
			rules[dec.Rule] += dec.Matches
		}
		ruleNames := make([]string, 0, len(rules))
		for name := range rules {
			ruleNames = append(ruleNames, name)
		}
		sort.Strings(ruleNames)
		for _, name := range ruleNames {
			if _, err := fmt.Fprintf(w, "  Rule %s: %d matches\n", name, rules[name]); err != nil {
				return err
			}
		}
	}
	_, err := fmt.Fprintln(w, "Recovery: this output contains checked public content only; original records are not included.")
	return err
}

func (r *PrivacyPreviewRenderer) writeLeftOut(w io.Writer, leftOut LeftOut) error {
	const shownMax = 6
	total := 0
	for _, b := range leftOut.Bookkeeping {
		total += b.Count
	}
	if total > 0 {
		whose := "runtime"
		if len(leftOut.Runtimes) == 1 {
			if lbl := runtimeDisplayLabel(leftOut.Runtimes[0]); lbl != "agent" {
				whose = lbl
			}
		}
		shown := len(leftOut.Bookkeeping)
		if shown > shownMax+1 {
			shown = shownMax
		}
		kinds := make([]string, 0, shown+1)
		for _, b := range leftOut.Bookkeeping[:shown] {
			kinds = append(kinds, fmt.Sprintf("%d %s", b.Count, b.Kind))
		}
		if rest := leftOut.Bookkeeping[shown:]; len(rest) > 0 {
			restCount := 0
			for _, b := range rest {
				restCount += b.Count
			}
			kinds = append(kinds, fmt.Sprintf("%d of %d other kinds", restCount, len(rest)))
		}
		if _, err := fmt.Fprintf(
			w,
			"  %d %s bookkeeping record%s left out, not part of the conversation: %s\n",
			total,
			whose,
			pluralSuffix(total),
			strings.Join(kinds, ", "),
		); err != nil {
			return err
		}
	}

	convKinds := make(map[string]int)
	for _, kind := range leftOut.Conversation {
		convKinds[kind]++
	}
	switch n := len(leftOut.Conversation); {
	case n == 0 && total > 0:
		if _, err := fmt.Fprintln(w, "  no record of the conversation itself is left out"); err != nil {
			return err
		}
	case n > 0:
		names := make([]string, 0, len(convKinds))
		for k := range convKinds {
			names = append(names, k)
		}
		sort.Strings(names)
		parts := make([]string, 0, len(names))
		for _, k := range names {
			parts = append(parts, fmt.Sprintf("%d %s", convKinds[k], k))
		}
		if _, err := fmt.Fprintf(
			w,
			"  %d record%s of the conversation left out, in a format agit can't show: %s\n",
			n,
			pluralSuffix(n),
			strings.Join(parts, ", "),
		); err != nil {
			return err
		}
	}
	return nil
}

// RenderSession formats a slice of parsed record contents into preview text.
func (r *PrivacyPreviewRenderer) RenderSession(records []any) string {
	var buf bytes.Buffer
	_ = r.WriteSession(&buf, records)
	return buf.String()
}

// WriteSession writes numbered record contents to w with control characters escaped.
func (r *PrivacyPreviewRenderer) WriteSession(w io.Writer, records []any) error {
	for i, rec := range records {
		if _, err := fmt.Fprintf(w, "  Record %d:\n", i+1); err != nil {
			return err
		}
		if err := r.WriteValue(w, rec, 4); err != nil {
			return err
		}
	}
	return nil
}

// RenderValue formats a single structured value with indentation and escaped controls.
func (r *PrivacyPreviewRenderer) RenderValue(value any, indent int) string {
	var buf bytes.Buffer
	_ = r.WriteValue(&buf, value, indent)
	return buf.String()
}

// WriteValue writes a structured JSON-like value to w, escaping terminal control
// characters in strings and keeping transcript text visually distinct from labels.
func (r *PrivacyPreviewRenderer) WriteValue(w io.Writer, value any, indent int) error {
	pad := strings.Repeat(" ", indent)
	switch v := value.(type) {
	case string:
		for _, line := range strings.Split(v, "\n") {
			if _, err := fmt.Fprintf(w, "%s| %s\n", pad, escapeControls(line)); err != nil {
				return err
			}
		}
	case map[string]any:
		if len(v) == 0 {
			_, err := fmt.Fprintf(w, "%s{}\n", pad)
			return err
		}
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			quoted, _ := json.Marshal(k)
			if _, err := fmt.Fprintf(w, "%s%s:\n", pad, string(quoted)); err != nil {
				return err
			}
			if err := r.WriteValue(w, v[k], indent+2); err != nil {
				return err
			}
		}
	case []any:
		if len(v) == 0 {
			_, err := fmt.Fprintf(w, "%s[]\n", pad)
			return err
		}
		for i, item := range v {
			if _, err := fmt.Fprintf(w, "%s[%d]:\n", pad, i); err != nil {
				return err
			}
			if err := r.WriteValue(w, item, indent+2); err != nil {
				return err
			}
		}
	case nil:
		_, err := fmt.Fprintf(w, "%snull\n", pad)
		return err
	default:
		encoded, err := json.Marshal(v)
		if err != nil {
			_, err = fmt.Fprintf(w, "%s%v\n", pad, v)
			return err
		}
		_, err = fmt.Fprintf(w, "%s%s\n", pad, string(encoded))
		return err
	}
	return nil
}

func escapeControls(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, ch := range s {
		if unicode.IsControl(ch) {
			quoted := strconv.QuoteRuneToASCII(ch)
			// Strip surrounding single quotes from strconv.QuoteRuneToASCII.
			if len(quoted) >= 2 {
				b.WriteString(quoted[1 : len(quoted)-1])
			}
		} else {
			b.WriteRune(ch)
		}
	}
	return b.String()
}

func pluralSuffix(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

func runtimeDisplayLabel(runtime string) string {
	switch strings.ToLower(strings.TrimSpace(runtime)) {
	case "claude-code", "claude":
		return "Claude Code"
	case "codex":
		return "Codex"
	case "cursor":
		return "Cursor"
	case "opencode":
		return "OpenCode"
	case "gemini", "gemini-cli":
		return "Gemini CLI"
	default:
		return "agent"
	}
}
