package refs

import "testing"

func TestRef_RepoFullNameAndValidationEdgeCases(t *testing.T) {
	r, err := Parse("alice/agit-go@main~1#2.3:session/meta.json")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if got := r.RepoFullName(); got != "alice/agit-go" {
		t.Errorf("RepoFullName() = %q, want alice/agit-go", got)
	}
	local, err := Parse("@main")
	if err != nil {
		t.Fatalf("Parse(@main): %v", err)
	}
	if got := local.RepoFullName(); got != "" {
		t.Errorf("local RepoFullName() = %q, want empty", got)
	}

	// validateSegment / validateBranch / parseTurnSpec negative cases.
	badInputs := []string{
		"../repo",
		"owner/a..b",
		"owner/re\\po",
		"owner/repo@/leading",
		"owner/repo@trailing/",
		"owner/repo@a//b",
		"owner/repo@a..b",
		"owner/repo@bad*branch",
		"owner/repo@bad?branch",
		"owner/repo@main#1.",
		"owner/repo@main#.2",
		"owner/repo@main#1.abc",
		"owner/repo@main#abc.1",
	}
	for _, in := range badInputs {
		if _, err := Parse(in); err == nil {
			t.Errorf("Parse(%q) expected error", in)
		}
	}

	if err := validateBranch(""); err == nil {
		t.Error("validateBranch('') expected error")
	}
	if err := validateSegment("owner", ""); err == nil {
		t.Error("validateSegment('') expected error")
	}
}
