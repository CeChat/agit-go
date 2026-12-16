package secrets

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestDefaultRules_ExpandedGitleaksRuleSet(t *testing.T) {
	rules := DefaultRules()
	if len(rules) < 220 {
		t.Fatalf("expected >= 220 rules (full Gitleaks + Agit rule set), got %d", len(rules))
	}

	scanner := Default()
	cases := []struct {
		name  string
		input string
		want  string
	}{
		{
			name:  "AgentGit PAT token",
			input: "AGIT_TOKEN=agit_pat_" + strings.Repeat("a1b2c3d4", 8),
			want:  "agit-token",
		},
		{
			name:  "GitLab personal access token",
			input: "GITLAB_TOKEN=" + "glpat-" + "AbCdEfGhIjKlMnOpQrSt",
			want:  "gitlab-pat",
		},
		{
			name:  "NPM access token",
			input: "//registry.npmjs.org/:_authToken=" + "npm_" + "AbCdEfGhIjKlMnOpQrStUvWxYz0123456789",
			want:  "npm-access-token",
		},
		{
			name:  "PyPI upload token",
			input: "password = " + "pypi-" + "AgEIcHlwaS5vcmcCJDEyMzQ1Njc4LTkwYWItY2RlZi0xMjM0LTU2Nzg5MGFiY2RlZgACFVsxLFsiZXhhbXBsZSJdXQAA",
			want:  "pypi-upload-token",
		},
		{
			name:  "HuggingFace access token",
			input: "HF_TOKEN=" + "hf_" + "AbCdEfGhIjKlMnOpQrStUvWxYzAbCdEfGh",
			want:  "huggingface-access-token",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			findings := scanner.ScanText(tc.input)
			if len(findings) == 0 {
				t.Fatalf("expected finding for %s, got none", tc.name)
			}
			found := false
			for _, f := range findings {
				if f.RuleID == tc.want {
					found = true
					break
				}
			}
			if !found {
				t.Errorf("expected rule %q in findings %+v", tc.want, findings)
			}
		})
	}
}

func TestPolicyStore_AllowBlockReviewStatus(t *testing.T) {
	dir := t.TempDir()
	store := OpenState(filepath.Join(dir, "secrets-state.json"))

	// Block a custom low-entropy secret.
	blk, err := store.Block("repo:test", "internal_codeword", "apollo-secret-99")
	if err != nil {
		t.Fatalf("Block: %v", err)
	}
	if blk.Value != "" {
		t.Fatalf("Block returned raw value; must be stripped")
	}
	if blk.Masked == "" || blk.ValueHash == "" {
		t.Fatalf("expected masked and hash to be populated: %+v", blk)
	}

	// Build scanner for repo:test and verify it detects the blocked literal.
	sc, err := store.BuildScanner("repo:test", Options{})
	if err != nil {
		t.Fatalf("BuildScanner: %v", err)
	}
	findings := sc.ScanText("using apollo-secret-99 in config")
	if len(findings) != 1 || findings[0].RuleID != "custom_secret" {
		t.Fatalf("expected custom_secret finding, got %+v", findings)
	}

	// Record review and resolve as approved -> auto-allowlists by hash.
	items, err := store.RecordReview("stdin", "repo:test", findings)
	if err != nil || len(items) != 1 {
		t.Fatalf("RecordReview: err=%v items=%+v", err, items)
	}
	if items[0].Status != ReviewPending {
		t.Fatalf("expected pending review, got %s", items[0].Status)
	}

	st, err := store.Status()
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if st.BlocklistCount != 1 || st.PendingReviews != 1 || st.TotalRules < 220 {
		t.Fatalf("unexpected status: %+v", st)
	}

	resolved, err := store.ResolveReview(items[0].ID, ReviewApproved, "verified test fixture")
	if err != nil {
		t.Fatalf("ResolveReview: %v", err)
	}
	if resolved.Status != ReviewApproved {
		t.Fatalf("expected approved, got %s", resolved.Status)
	}

	// Rebuilding scanner now ignores the approved secret via AllowlistHashes.
	sc2, err := store.BuildScanner("repo:test", Options{})
	if err != nil {
		t.Fatalf("BuildScanner after approve: %v", err)
	}
	if got := sc2.ScanText("using apollo-secret-99 in config"); len(got) != 0 {
		t.Fatalf("expected approved secret to be ignored, got %+v", got)
	}

	// Unallow & Unblock.
	if ok, err := store.Unallow("apollo-secret-99"); err != nil || !ok {
		t.Fatalf("Unallow: ok=%v err=%v", ok, err)
	}
	if ok, err := store.Unblock("repo:test", "internal_codeword"); err != nil || !ok {
		t.Fatalf("Unblock: ok=%v err=%v", ok, err)
	}
	bl, err := store.ListBlocklist("")
	if err != nil || len(bl) != 0 {
		t.Fatalf("expected empty active blocklist, got %+v err=%v", bl, err)
	}
}

func TestScanReaderAndState(t *testing.T) {
	input := "line1 ok\nTOKEN=ghp_1234567890abcdefghijklmnopqrstuvwxyz\nline3\n"
	rep, err := ScanReader(strings.NewReader(input), Options{}, 0)
	if err != nil {
		t.Fatalf("ScanReader: %v", err)
	}
	if rep.Clean || !rep.HasCritical || rep.LineCount != 3 || len(rep.Findings) != 1 {
		t.Fatalf("unexpected report: %+v", rep)
	}

	// Oversized input check.
	if _, err := ScanReader(strings.NewReader("0123456789"), Options{}, 5); err == nil {
		t.Fatal("expected error for input exceeding maxBytes")
	}

	// Clean input check.
	cleanRep, err := ScanReader(strings.NewReader("hello world\n"), Options{}, 0)
	if err != nil {
		t.Fatalf("ScanReader clean: %v", err)
	}
	if !cleanRep.Clean || cleanRep.HasCritical || cleanRep.HasHigh {
		t.Fatalf("expected clean report, got %+v", cleanRep)
	}
}
