package secrets

import (
	"regexp"
	"testing"
)

func TestRulesHelpers_SeverityEntropyMaskAndPlaceholder(t *testing.T) {
	if severityRank(SeverityCritical) != 4 ||
		severityRank(SeverityHigh) != 3 ||
		severityRank(SeverityMedium) != 2 ||
		severityRank(SeverityLow) != 1 ||
		severityRank(Severity("unknown")) != 0 {
		t.Fatal("unexpected severityRank values")
	}

	if got := ShannonEntropy(""); got != 0 {
		t.Fatalf("ShannonEntropy('') = %v, want 0", got)
	}

	if got := MaskSecret(""); got != "" {
		t.Errorf("MaskSecret('') = %q", got)
	}
	if got := MaskSecret("short8"); got != "****" {
		t.Errorf("MaskSecret(short) = %q, want ****", got)
	}
	if got := MaskSecret("1234567890"); got != "12...90" {
		t.Errorf("MaskSecret(10 chars) = %q, want 12...90", got)
	}
	if got := MaskSecret("abcdefghijklmno"); got != "abcd...no" {
		t.Errorf("MaskSecret(15 chars) = %q, want abcd...no", got)
	}
	// UTF-8 multi-byte secret still produces a non-empty masked preview.
	if got := MaskSecret("秘密トークン文字列テスト"); got == "" || got == "秘密トークン文字列テスト" {
		t.Errorf("MaskSecret(utf8) = %q", got)
	}

	for _, ph := range []string{"https://example.org/token", "http://localhost/key", "/usr/local/bin/app", "./rel/path"} {
		if !isLikelyPlaceholder(ph) {
			t.Errorf("isLikelyPlaceholder(%q) = false, want true", ph)
		}
	}
}

func TestScanner_CustomRulesAndResolveOverlapsTieBreaks(t *testing.T) {
	// Invalid ignore pattern returns error.
	if _, err := New(Options{IgnorePatterns: []string{"[unclosed"}}); err == nil {
		t.Fatal("New(invalid ignore pattern) expected error")
	}

	customRules := []Rule{
		{ID: "nil_pattern_rule", Severity: SeverityLow, Pattern: nil},
		{
			ID:            "custom_cap",
			Description:   "capture rule",
			Severity:      SeverityHigh,
			Pattern:       regexp.MustCompile(`tok=([A-Za-z0-9_-]{8,})`),
			CaptureGroup:  1,
			Priority:      80,
			ExcludePrefix: "skip_",
		},
	}

	sc, err := New(Options{
		Rules:            customRules,
		CustomSecrets:    []string{"", "dup-secret", "dup-secret", "longer-dup-secret"},
		Allowlist:        []string{"", "allowed_tok_1234"},
		IgnorePatterns:   []string{"", `^ignored_`},
		EntropyThreshold: 3.6,
		MinEntropyLength: 18,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	if got := sc.ScanText(""); got != nil {
		t.Fatalf("ScanText('') = %v, want nil", got)
	}
	if got := sc.ScanSession(nil); got != nil {
		t.Fatalf("ScanSession(nil) = %v, want nil", got)
	}

	text := "tok=skip_12345678\ntok=allowed_tok_1234\ntok=ignored_12345678\ntok=real_secret_9999\n"
	findings := sc.ScanText(text)
	if len(findings) != 1 || findings[0].RuleID != "custom_cap" || findings[0].Match != "real_secret_9999" {
		t.Fatalf("unexpected findings: %+v", findings)
	}

	// Direct white-box test of resolveOverlaps tie-breakers:
	// priority -> severityRank -> length -> Start -> RuleID.
	cands := []candidate{
		{finding: Finding{RuleID: "r_b", Severity: SeverityMedium, Start: 0, End: 5}, priority: 50},
		{finding: Finding{RuleID: "r_a", Severity: SeverityMedium, Start: 0, End: 5}, priority: 50},
		{finding: Finding{RuleID: "r_long", Severity: SeverityMedium, Start: 10, End: 20}, priority: 50},
		{finding: Finding{RuleID: "r_short", Severity: SeverityMedium, Start: 10, End: 15}, priority: 50},
		{finding: Finding{RuleID: "r_high", Severity: SeverityHigh, Start: 30, End: 35}, priority: 50},
		{finding: Finding{RuleID: "r_low", Severity: SeverityLow, Start: 30, End: 35}, priority: 50},
		{finding: Finding{RuleID: "r_early", Severity: SeverityMedium, Start: 40, End: 45}, priority: 50},
		{finding: Finding{RuleID: "r_late", Severity: SeverityMedium, Start: 50, End: 55}, priority: 50},
	}
	resolved := resolveOverlaps(cands)
	if len(resolved) != 5 {
		t.Fatalf("resolveOverlaps len = %d, want 5: %+v", len(resolved), resolved)
	}
	if resolved[0].RuleID != "r_a" || resolved[1].RuleID != "r_long" || resolved[2].RuleID != "r_high" ||
		resolved[3].RuleID != "r_early" || resolved[4].RuleID != "r_late" {
		t.Fatalf("unexpected resolveOverlaps tie-break winners: %+v", resolved)
	}

	// lineIndex.lineOf negative offset returns 1.
	li := buildLineIndex("line1\nline2")
	if got := li.lineOf(-1); got != 1 {
		t.Errorf("lineOf(-1) = %d, want 1", got)
	}
}
