package text

import (
	"strings"
	"testing"
)

func TestTruncateRunesAndExtractSnippet_Boundaries(t *testing.T) {
	if got := TruncateRunes("hello world", 0); got != "hello world" {
		t.Errorf("TruncateRunes(0) = %q", got)
	}
	if got := TruncateRunes("hello world", 1); got != "h" {
		t.Errorf("TruncateRunes(1) = %q, want h", got)
	}

	// Empty body and short body.
	if got := ExtractSnippet("   ", []string{"a"}, 20); got != "" {
		t.Errorf("ExtractSnippet(empty) = %q", got)
	}
	if got := ExtractSnippet("short text", []string{"short"}, 0); got != "short text" {
		t.Errorf("ExtractSnippet(maxRunes=0) = %q", got)
	}

	body := "alpha beta gamma delta epsilon zeta eta theta iota kappa lambda mu nu xi omicron pi rho sigma tau upsilon"

	// Empty/whitespace terms and no match fall back to TruncateRunes.
	got := ExtractSnippet(body, []string{"  ", "notfound"}, 20)
	if !strings.HasSuffix(got, "…") {
		t.Errorf("ExtractSnippet(no match) = %q, want trailing ellipsis", got)
	}

	// Match near the very end clamps window and snaps start forward to a space.
	endSnip := ExtractSnippet(body, []string{"upsilon"}, 25)
	if !strings.HasPrefix(endSnip, "…") || !strings.Contains(endSnip, "upsilon") {
		t.Errorf("ExtractSnippet(end match) = %q", endSnip)
	}

	// Very small maxRunes (1 and 2) triggers avail < 1 floor without panicking.
	tiny1 := ExtractSnippet(body, []string{"theta"}, 1)
	if tiny1 == "" {
		t.Error("ExtractSnippet(maxRunes=1) returned empty")
	}
	tiny2 := ExtractSnippet(body, []string{"theta"}, 2)
	if tiny2 == "" {
		t.Error("ExtractSnippet(maxRunes=2) returned empty")
	}

	// indexRunes edge cases: empty needle and needle longer than haystack.
	if idx := indexRunes([]rune("abc"), nil); idx != -1 {
		t.Errorf("indexRunes(empty needle) = %d, want -1", idx)
	}
	if idx := indexRunes([]rune("ab"), []rune("abcd")); idx != -1 {
		t.Errorf("indexRunes(long needle) = %d, want -1", idx)
	}
}
