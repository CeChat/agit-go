package refs

import (
	"testing"
)

func TestParseAndFormat(t *testing.T) {
	tests := []struct {
		name      string
		input     string
		want      Ref
		wantFmt   string
		wantRev   string
		wantBare  bool
		wantLocal bool
	}{
		{
			name:     "bare owner/repo",
			input:    "alice/project",
			want:     Ref{Owner: "alice", Repo: "project"},
			wantFmt:  "alice/project",
			wantRev:  "HEAD",
			wantBare: true,
		},
		{
			name:    "owner/repo@branch",
			input:   "alice/project@main",
			want:    Ref{Owner: "alice", Repo: "project", Branch: "main", HasAt: true},
			wantFmt: "alice/project@main",
			wantRev: "main",
		},
		{
			name:    "owner/repo@ref~n",
			input:   "alice/project@feat/auth~3",
			want:    Ref{Owner: "alice", Repo: "project", Branch: "feat/auth", Ancestor: 3, HasAt: true},
			wantFmt: "alice/project@feat/auth~3",
			wantRev: "feat/auth~3",
		},
		{
			name:    "owner/repo@ref#n",
			input:   "alice/project@main#4",
			want:    Ref{Owner: "alice", Repo: "project", Branch: "main", Turn: 4, HasAt: true},
			wantFmt: "alice/project@main#4",
			wantRev: "main",
		},
		{
			name:    "owner/repo@ref#n.k",
			input:   "alice/project@main#4.2",
			want:    Ref{Owner: "alice", Repo: "project", Branch: "main", Turn: 4, SubTurn: 2, HasAt: true},
			wantFmt: "alice/project@main#4.2",
			wantRev: "main",
		},
		{
			name:    "owner/repo@ref:path",
			input:   "alice/project@main:session/meta.json",
			want:    Ref{Owner: "alice", Repo: "project", Branch: "main", Path: "session/meta.json", HasAt: true},
			wantFmt: "alice/project@main:session/meta.json",
			wantRev: "main",
		},
		{
			name:    "combined modifiers",
			input:   "alice/project@dev~2#5.1:session/raw.jsonl",
			want:    Ref{Owner: "alice", Repo: "project", Branch: "dev", Ancestor: 2, Turn: 5, SubTurn: 1, Path: "session/raw.jsonl", HasAt: true},
			wantFmt: "alice/project@dev~2#5.1:session/raw.jsonl",
			wantRev: "dev~2",
		},
		{
			name:      "local @branch",
			input:     "@feature-x",
			want:      Ref{Branch: "feature-x", HasAt: true},
			wantFmt:   "@feature-x",
			wantRev:   "feature-x",
			wantLocal: true,
		},
		{
			name:      "local @",
			input:     "@",
			want:      Ref{HasAt: true},
			wantFmt:   "@",
			wantRev:   "HEAD",
			wantLocal: true,
		},
		{
			name:      "local @~1#2",
			input:     "@~1#2",
			want:      Ref{Ancestor: 1, Turn: 2, HasAt: true},
			wantFmt:   "@~1#2",
			wantRev:   "HEAD~1",
			wantLocal: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Parse(tc.input)
			if err != nil {
				t.Fatalf("Parse(%q) unexpected error: %v", tc.input, err)
			}
			if got != tc.want {
				t.Fatalf("Parse(%q) = %+v, want %+v", tc.input, got, tc.want)
			}
			if gotFmt := got.Format(); gotFmt != tc.wantFmt {
				t.Errorf("Format() = %q, want %q", gotFmt, tc.wantFmt)
			}
			if got.String() != tc.wantFmt {
				t.Errorf("String() = %q, want %q", got.String(), tc.wantFmt)
			}
			if gotRev := got.GitRev(); gotRev != tc.wantRev {
				t.Errorf("GitRev() = %q, want %q", gotRev, tc.wantRev)
			}
			if got.IsBareRepo() != tc.wantBare {
				t.Errorf("IsBareRepo() = %v, want %v", got.IsBareRepo(), tc.wantBare)
			}
			if got.IsLocal() != tc.wantLocal {
				t.Errorf("IsLocal() = %v, want %v", got.IsLocal(), tc.wantLocal)
			}
		})
	}
}

func TestParseErrors(t *testing.T) {
	bad := []string{
		"",
		"   ",
		"justrepo",
		"a/b/c",
		"/repo",
		"owner/",
		"../repo",
		"owner/repo@main~0",
		"owner/repo@main~abc",
		"owner/repo@main~",
		"owner/repo@main#0",
		"owner/repo@main#1.0",
		"owner/repo@main#1.",
		"owner/repo@main#.1",
		"owner/repo@main#",
		"owner/repo@main:",
		"owner/repo@bad..branch",
		"owner/repo@bad branch",
		"-owner/repo",
		"owner/-repo",
		"owner/repo@-main",
		"@--upload-pack",
		"owner/repo@main:../secret",
		"owner/repo@main:a/../b",
		`owner/repo@main:a\..\b`,
		"owner/repo@main:/etc/passwd",
		`owner/repo@main:\windows\system32`,
		`owner/repo@main:C:\secret.txt`,
		"owner/repo@main:foo\x00bar",
		"owner/repo@main:foo\nbar",
	}

	for _, in := range bad {
		if _, err := Parse(in); err == nil {
			t.Errorf("Parse(%q) succeeded, want error", in)
		}
	}
}
