package query

import "testing"

func TestQuery_IsEmptyAndMatchesBranches(t *testing.T) {
	if !(Parse("   ")).IsEmpty() {
		t.Error("empty query should report IsEmpty() == true")
	}
	for _, raw := range []string{"in:repo", "owner:alice", "runtime:omp", "term", `"phrase"`, "-excl"} {
		if Parse(raw).IsEmpty() {
			t.Errorf("Parse(%q).IsEmpty() = true, want false", raw)
		}
	}

	// Empty quoted phrase and escaped quotes/backslashes in lex.
	qEsc := Parse(`"" "foo \"bar\" \\baz" -""`)
	if len(qEsc.Phrases) != 1 || qEsc.Phrases[0] != `foo "bar" \baz` {
		t.Fatalf("unexpected escaped phrase parse: %+v", qEsc)
	}

	doc := Document{
		Owner:   "alice",
		Repo:    "alice/agit-go",
		Runtime: "omp",
		Branch:  "feat/search-meta",
		Title:   "Search engine design",
		Body:    "repeat repeat repeat repeat repeat repeat foo-bar baz",
		Tags:    []string{"v1", "release-tag"},
	}

	// Owner / Runtime / Repo mismatches.
	if ok, _ := Parse("owner:bob").Matches(doc); ok {
		t.Error("expected owner mismatch")
	}
	if ok, _ := Parse("runtime:codex").Matches(doc); ok {
		t.Error("expected runtime mismatch")
	}
	if ok, _ := Parse("in:bob/agit-go").Matches(doc); ok {
		t.Error("expected owner/repo mismatch")
	}
	if ok, _ := Parse("in:other-repo").Matches(doc); ok {
		t.Error("expected short repo mismatch")
	}
	if ok, _ := Parse("in:agit-go").Matches(doc); !ok {
		t.Error("expected short repo match when doc.Repo contains slash")
	}

	// Empty exclusion entry is skipped; matching exclusion rejects.
	qExcl := Query{Excluded: []string{"", "nonexistent"}}
	if ok, _ := qExcl.Matches(doc); !ok {
		t.Error("expected match with empty and non-matching exclusions")
	}
	if ok, _ := Parse("-release-tag").Matches(doc); ok {
		t.Error("expected exclusion match on tag to reject")
	}

	// Phrase in meta (branch/tags), phrase in body >5 times (minInt returns b), missing phrase.
	if ok, score := Parse(`"search-meta" "repeat"`).Matches(doc); !ok || score <= 1.0 {
		t.Errorf("expected phrase meta+body match, got (%v, %v)", ok, score)
	}
	if ok, _ := Parse(`"not present anywhere"`).Matches(doc); ok {
		t.Error("expected missing phrase to fail")
	}

	// Term matching via meta, substring in body, token fallback (punctuation differs), and missing token.
	if ok, _ := Parse("release-tag foo_bar").Matches(doc); !ok {
		t.Error("expected meta term + token-fallback match")
	}
	if ok, _ := Parse("foo_missing").Matches(doc); ok {
		t.Error("expected missing token fallback to fail")
	}
}
