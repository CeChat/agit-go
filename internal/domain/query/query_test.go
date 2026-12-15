package query

import (
	"reflect"
	"strings"
	"testing"
)

func TestParseQuery(t *testing.T) {
	q := Parse(`in:alice/agit-go owner:alice runtime:omp "turn hash chain" -wip -"do not match" refactor`)
	if q.Repo != "alice/agit-go" {
		t.Errorf("Repo = %q, want alice/agit-go", q.Repo)
	}
	if q.Owner != "alice" {
		t.Errorf("Owner = %q, want alice", q.Owner)
	}
	if q.Runtime != "omp" {
		t.Errorf("Runtime = %q, want omp", q.Runtime)
	}
	if !reflect.DeepEqual(q.Phrases, []string{"turn hash chain"}) {
		t.Errorf("Phrases = %#v", q.Phrases)
	}
	if !reflect.DeepEqual(q.Excluded, []string{"wip", "do not match"}) {
		t.Errorf("Excluded = %#v", q.Excluded)
	}
	if !reflect.DeepEqual(q.Terms, []string{"refactor"}) {
		t.Errorf("Terms = %#v", q.Terms)
	}
}

func TestMatchesAndScoring(t *testing.T) {
	doc1 := Document{
		Owner:   "alice",
		Repo:    "agit-go",
		Runtime: "omp",
		Branch:  "main",
		Title:   "Implement turn hash chain refactor",
		Body:    "We implemented a deterministic turn hash chain in Go and verified refactor tests.",
	}
	doc2 := Document{
		Owner:   "alice",
		Repo:    "agit-go",
		Runtime: "omp",
		Branch:  "main",
		Title:   "Minor note",
		Body:    "Mentioned turn hash chain once during refactor.",
	}
	docExcluded := Document{
		Owner:   "alice",
		Repo:    "agit-go",
		Runtime: "omp",
		Title:   "WIP turn hash chain refactor",
		Body:    "Still wip.",
	}
	docWrongRuntime := Document{
		Owner:   "alice",
		Repo:    "agit-go",
		Runtime: "codex",
		Title:   "Implement turn hash chain refactor",
		Body:    "turn hash chain refactor",
	}

	q := Parse(`in:agit-go owner:alice runtime:omp "turn hash chain" refactor -wip`)

	m1, s1 := q.Matches(doc1)
	if !m1 || s1 <= 0 {
		t.Fatalf("expected doc1 to match with positive score, got (%v, %v)", m1, s1)
	}
	m2, s2 := q.Matches(doc2)
	if !m2 {
		t.Fatalf("expected doc2 to match")
	}
	if s1 <= s2 {
		t.Errorf("expected title match doc1 (%.2f) to outscore body-only doc2 (%.2f)", s1, s2)
	}
	if m, _ := q.Matches(docExcluded); m {
		t.Errorf("expected docExcluded to be rejected by -wip")
	}
	if m, _ := q.Matches(docWrongRuntime); m {
		t.Errorf("expected docWrongRuntime to be rejected by runtime:omp")
	}

	snip := q.Snippet(doc1.Body, 45)
	if !strings.Contains(strings.ToLower(snip), "turn hash chain") {
		t.Errorf("Snippet(%q) did not contain phrase", snip)
	}
}
