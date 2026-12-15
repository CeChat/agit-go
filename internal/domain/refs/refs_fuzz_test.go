package refs

import "testing"

func FuzzParseRef(f *testing.F) {
	seeds := []string{
		// Valid forms.
		"alice/project",
		"alice/project@main",
		"alice/project@feat/auth~3",
		"alice/project@main#4",
		"alice/project@main#4.2",
		"alice/project@main:session/meta.json",
		"alice/project@feat/v2~2#5.1:src/main.go",
		"alice/project@",
		"@",
		"@main",
		"@~1#2.3:a/b/c",
		"@:path/with:colon#1~2",
		"  alice/project@main  ",
		// Invalid forms.
		"",
		"   ",
		"onlyowner",
		"a/b/c",
		"/repo",
		"owner/",
		"../repo@main",
		"alice/..@main",
		"alice/repo@main:",
		"alice/repo@main#",
		"alice/repo@main#0",
		"alice/repo@main#1.0",
		"alice/repo@main#1.",
		"alice/repo@main#.2",
		"alice/repo@main~",
		"alice/repo@main~0",
		"alice/repo@main~abc",
		"alice/repo@/leading",
		"alice/repo@trailing/",
		"alice/repo@a//b",
		"alice/repo@a..b",
		"alice/repo@bad*branch",
		"alice/repo@bad?branch",
		"alice/repo@bad[branch",
		"alice/repo@bad^branch",
		"alice/repo@a@b",
		"alice/repo@bad\x00branch",
	}
	for _, s := range seeds {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, input string) {
		r, err := Parse(input)
		if err != nil {
			return
		}

		formatted := r.Format()
		if r.String() != formatted {
			t.Fatalf("String()=%q != Format()=%q for input %q", r.String(), formatted, input)
		}

		roundTrip, err := Parse(formatted)
		if err != nil {
			t.Fatalf("round-trip Parse(%q) failed for input %q (ref=%+v): %v", formatted, input, r, err)
		}
		if roundTrip != r {
			t.Fatalf("round-trip mismatch for input %q: first=%+v formatted=%q second=%+v", input, r, formatted, roundTrip)
		}
		if roundTrip.Format() != formatted {
			t.Fatalf("canonical Format() mismatch: %q != %q", roundTrip.Format(), formatted)
		}
		if r.GitRev() == "" {
			t.Fatalf("GitRev() returned empty string for %+v", r)
		}
	})
}
