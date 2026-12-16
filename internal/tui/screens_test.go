package tui

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/CeChat/agit-go/internal/ui"
)

func typeString(m Model, s string) Action {
	var act Action
	for _, r := range s {
		act = m.Update(Key{Kind: KeyRune, Rune: r})
	}
	return act
}

func TestAllScreensSatisfyScreenInterfaceAndRenderDeterministically(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	theme := ui.PlainTheme()
	ord1 := 1
	screens := []Screen{
		NewSharingScreen("me/repo@work", theme),
		NewHistoryScreen("agit history", []HistoryRow{{Slug: "me/repo", Branch: "work", Runtime: "codex", Modified: now.Add(-5 * time.Minute)}}, theme),
		NewSelectorScreen("agit", []string{"codex", "claude-code"}, theme),
		NewConfigScreen([]ConfigEntry{{Key: "hub.url", Effective: "https://hub.example", Source: ConfigSourceStored}}, nil, theme),
		NewInitializeScreen("/tmp/proj", "proj", "me", []SeedAsset{{SourcePath: "a.md", TargetPath: "a.md"}}, theme),
		NewReposScreen([]RepoRow{{Owner: "me", Name: "repo", FromRef: "main", FromLine: BranchLineFile, Sessions: 2}}, theme),
		NewTimelineScreen("me/repo", "work", []TimelineTurn{{Ordinal: &ord1, ShortSHA: "abc1234", Kind: "turn", Subject: "initial turn", At: now.Add(-10 * time.Minute)}}, nil, theme),
		NewTranscriptScreen("agit show", []TranscriptEntry{{Label: "#1 abc1234", Note: "initial", When: now, Text: "user: hi\nassistant: hello"}}, theme),
		NewSessionsScreen([]SessionRow{{Badge: BadgeHere, Slug: "me/repo", Branch: "work", Runtime: "codex", Here: true, LastActive: now.Add(-2 * time.Minute)}}, theme),
		NewNamingScreen([]SessionRow{{Badge: BadgeUnnamed, Runtime: "codex", SessionID: "sess-1", LastActive: now}}, []RepoRow{{Owner: "me", Name: "repo"}}, "me/repo", theme),
		NewAdoptScreen([]RepoRow{{Owner: "me", Name: "repo"}}, []AdoptCandidate{{Runtime: "codex", SessionID: "sess-1", LastActive: now}}, theme),
	}

	for _, sc := range screens {
		if sc.Title() == "" {
			t.Fatalf("screen %T has empty Title()", sc)
		}
		frame1 := sc.Render(100, 24)
		frame2 := sc.Render(100, 24)
		if frame1 != frame2 {
			t.Fatalf("screen %T Render is not deterministic", sc)
		}
		if strings.TrimSpace(frame1) == "" {
			t.Fatalf("screen %T rendered empty output", sc)
		}
		// Narrow terminal rendering must not panic.
		narrow := sc.Render(60, 16)
		if strings.TrimSpace(narrow) == "" {
			t.Fatalf("screen %T rendered empty narrow output", sc)
		}
	}
}

func TestSharingScreenFlow(t *testing.T) {
	s := NewSharingScreen("org/repo@topic/work", ui.PlainTheme())
	s.Update(Key{Kind: KeyEnter})           // toggle public = true
	s.Update(Key{Kind: KeyDown})            // row 1: expires
	s.Update(Key{Kind: KeyLeft})            // expires = "never"
	s.Update(Key{Kind: KeyDown})            // row 2: max views
	s.Update(Key{Kind: KeyRight})           // views = 1
	s.Update(Key{Kind: KeyDown})            // row 3: passphrase
	s.Update(Key{Kind: KeyRune, Rune: ' '}) // password = true
	s.Update(Key{Kind: KeyDown})            // row 4: Continue
	act := s.Update(Key{Kind: KeyEnter})    // submit
	if act.Kind != ActionSubmit {
		t.Fatalf("expected ActionSubmit, got %v", act.Kind)
	}
	args := act.Payload.(ShareArgs)
	if !args.Public || args.Expire != "never" || args.MaxViews == nil || *args.MaxViews != 1 || !args.Password {
		t.Fatalf("unexpected ShareArgs: %+v", args)
	}
}

func TestHistoryScreenRankingAndFilter(t *testing.T) {
	now := time.Unix(1000, 0)
	rows := []HistoryRow{
		{Slug: "org/repo", Branch: "work", Runtime: "codex", Modified: now.Add(10 * time.Second)},
		{Slug: "me/repo", Branch: "old", Runtime: "codex", Modified: now.Add(1 * time.Second)},
		{Slug: "me/repo", Branch: "new", Runtime: "claude-code", Modified: now.Add(5 * time.Second)},
	}
	RankHistoryRows(rows, "me/repo")
	if rows[0].Target() != "me/repo@new" || rows[2].Target() != "org/repo@work" {
		t.Fatalf("unexpected ranking: %+v", rows)
	}

	s := NewHistoryScreen("", rows, ui.PlainTheme())
	s.Now = now.Add(30 * time.Second)
	s.Update(Key{Kind: KeyRune, Rune: '/'})
	typeString(s, "claude")
	s.Update(Key{Kind: KeyEnter})
	act := s.Update(Key{Kind: KeyEnter})
	if act.Kind != ActionSubmit || act.Target != "me/repo@new" {
		t.Fatalf("expected me/repo@new submit, got %+v", act)
	}
}

func TestSelectorScreenScopeAndKeys(t *testing.T) {
	s := NewSelectorScreen("agit", []string{"codex", "claude-code", "codex"}, ui.PlainTheme())
	if len(s.Runtimes) != 2 || s.Runtimes[0] != "claude-code" {
		t.Fatalf("unexpected normalized runtimes: %v", s.Runtimes)
	}
	s.Update(Key{Kind: KeyTab}) // claude-code
	act := s.Update(Key{Kind: KeyEnter})
	if act.Kind != ActionSubmit {
		t.Fatalf("expected submit, got %v", act.Kind)
	}
	scope := act.Payload.(SelectorScope)
	if scope.Runtime != "claude-code" || !scope.Includes("claude-code", true) || scope.Includes("codex", true) || scope.Includes("claude-code", false) {
		t.Fatalf("unexpected scope behavior: %+v", scope)
	}
	scope.CycleRuntime(s.Runtimes)
	if scope.Runtime != "codex" {
		t.Fatalf("expected codex after cycle, got %q", scope.Runtime)
	}
}

func TestConfigScreenEditAndUnset(t *testing.T) {
	var savedKey string
	var savedVal *string
	apply := func(k string, v *string) error {
		savedKey = k
		savedVal = v
		if v != nil && *v == "bad" {
			return errors.New("invalid value")
		}
		return nil
	}
	entries := []ConfigEntry{
		{Key: "hub.url", Effective: "https://old", Stored: "https://old", Source: ConfigSourceStored, Description: "Hub URL"},
		{Key: "user.name", Effective: "env-user", EnvironmentName: "AGIT_USER", Environment: "env-user", Source: ConfigSourceEnvironment},
	}
	s := NewConfigScreen(entries, apply, ui.PlainTheme())
	s.Update(Key{Kind: KeyRune, Rune: 'e'})
	// Clear buffer and type new value
	for range entries[0].Stored {
		s.Update(Key{Kind: KeyBackspace})
	}
	typeString(s, "https://new")
	s.Update(Key{Kind: KeyEnter})
	if savedKey != "hub.url" || savedVal == nil || *savedVal != "https://new" {
		t.Fatalf("unexpected apply call: %q %v", savedKey, savedVal)
	}
	if !strings.Contains(s.Render(100, 20), "saved hub.url") {
		t.Fatalf("expected saved notice in rendered frame")
	}
	s.Update(Key{Kind: KeyRune, Rune: 'u'})
	if savedVal != nil || s.Entries[0].Source != ConfigSourceUnset {
		t.Fatalf("expected unset to clear stored value")
	}
}

func TestInitializeScreenWizard(t *testing.T) {
	assets := []SeedAsset{
		{SourcePath: "/p/CLAUDE.md", TargetPath: "CLAUDE.md"},
		{SourcePath: "/p/SKILL.md", TargetPath: "SKILL.md"},
	}
	s := NewInitializeScreen("/p", "proj", "me", assets, ui.PlainTheme())
	// Try create without name
	s.Update(Key{Kind: KeyBackTab}) // Create
	s.Update(Key{Kind: KeyEnter})
	if !strings.Contains(s.Render(100, 20), "type a repository name first") {
		t.Fatalf("expected missing name notice")
	}
	// Move to Name, edit, type "my-repo"
	s.Update(Key{Kind: KeyTab})
	s.Update(Key{Kind: KeyEnter})
	typeString(s, "my-repo")
	s.Update(Key{Kind: KeyEnter})
	// Enable Seed
	s.Update(Key{Kind: KeyDown}) // Bind
	s.Update(Key{Kind: KeyDown}) // Seed
	s.Update(Key{Kind: KeyRune, Rune: ' '})
	s.Update(Key{Kind: KeyDown}) // AutoPush
	s.Update(Key{Kind: KeyRight})
	s.Update(Key{Kind: KeyDown}) // Create -> enters asset stage
	s.Update(Key{Kind: KeyEnter})
	if !s.InAssetStage {
		t.Fatalf("expected to enter asset stage")
	}
	s.Update(Key{Kind: KeyRune, Rune: ' '}) // select first asset
	act := s.Update(Key{Kind: KeyEnter})
	if act.Kind != ActionSubmit {
		t.Fatalf("expected submit, got %v", act.Kind)
	}
	picked := act.Payload.(InitPicked)
	if picked.Name != "my-repo" || len(picked.SeedAssets) != 1 || picked.SeedAssets[0].TargetPath != "CLAUDE.md" {
		t.Fatalf("unexpected InitPicked: %+v", picked)
	}
}

func TestReposScreenAssembleAndChoose(t *testing.T) {
	rows := AssembleRepos("me", "main", []RepoScan{
		{Owner: "org", Name: "b", FromLine: BranchLineFile, HasUpstream: true, Lines: []BranchLineKind{BranchLineFile, BranchLineSession}},
		{Owner: "me", Name: "a", FromLine: BranchLineSession},
	})
	if len(rows) != 2 || rows[0].Slug() != "me/a" || !rows[1].ReadOnly || rows[1].Sessions != 1 {
		t.Fatalf("unexpected assembled repos: %+v", rows)
	}
	s := NewReposScreen(rows, ui.PlainTheme())
	// Selecting me/a (session line) should block with notice
	act := s.Update(Key{Kind: KeyEnter})
	if act.Kind != ActionStay || !strings.Contains(s.Notice, "agit fork") {
		t.Fatalf("expected session-line block notice, got act=%+v notice=%q", act, s.Notice)
	}
	s.Update(Key{Kind: KeyDown}) // org/b (file line)
	act = s.Update(Key{Kind: KeyEnter})
	if act.Kind != ActionSubmit || act.Target != "org/b" {
		t.Fatalf("expected submit org/b, got %+v", act)
	}
}

func TestTimelineScreenYieldingAndViewSwitch(t *testing.T) {
	now := time.Unix(2000, 0)
	ord := 12
	turn := TimelineTurn{
		Ordinal:  &ord,
		ShortSHA: "1234567",
		Kind:     "turn",
		Activity: "+5 -1",
		Subject:  "a very long commit subject that should be truncated on narrow widths",
		At:       now.Add(-5 * time.Minute),
		Tags:     []string{"v1"},
	}
	lineWide := FormatTurnLine(turn, 120, now)
	if !strings.Contains(lineWide, "#12") || !strings.Contains(lineWide, "⌂ v1") {
		t.Fatalf("expected full turn line on wide terminal: %q", lineWide)
	}
	lineNarrow := FormatTurnLine(turn, 48, now)
	if !strings.Contains(lineNarrow, "#12") || ui.DisplayWidth(lineNarrow) > 44 {
		t.Fatalf("expected bounded narrow turn line with #12 preserved: %q", lineNarrow)
	}

	s := NewTimelineScreen("me/repo", "work", []TimelineTurn{turn}, []TimelineBranch{{Name: "work", Turns: 1, At: now}}, ui.PlainTheme())
	if !strings.Contains(s.Render(40, 15), "terminal too narrow") {
		t.Fatalf("expected narrow terminal message below 44 cols")
	}
	act := s.Update(Key{Kind: KeyTab})
	if act.Kind != ActionSwitch || s.View != TimelineViewBranches {
		t.Fatalf("expected switch to branches view, got %+v", act)
	}
}

func TestTranscriptScreenNarrowFocusAndScrolling(t *testing.T) {
	loads := 0
	entries := []TranscriptEntry{
		{
			Label: "#1 aaa",
			Note:  "first",
			Loader: func() string {
				loads++
				return "line1\nline2\nline3\nline4\nline5\nline6\nline7\nline8"
			},
		},
	}
	s := NewTranscriptScreen("agit show", entries, ui.PlainTheme())
	_ = s.Render(100, 20)
	_ = s.Render(100, 20)
	if loads != 1 {
		t.Fatalf("expected cached Loader to be called once, called %d times", loads)
	}
	s.Update(Key{Kind: KeyEnter}) // focus conversation
	s.Update(Key{Kind: KeyDown})
	narrow := s.Render(60, 10)
	if !strings.Contains(narrow, "line2") {
		t.Fatalf("expected scrolled conversation in narrow mode:\n%s", narrow)
	}
	s.Update(Key{Kind: KeyEscape})
	if s.Focus != TranscriptFocusList {
		t.Fatalf("expected Escape to return focus to list")
	}
}

func TestSessionsAndNamingAndAdoptScreens(t *testing.T) {
	now := time.Unix(5000, 0)
	assembled := AssembleSessions(SessionsInput{
		Cwd: "/proj",
		Now: now,
		Adopted: []AdoptedLink{
			{Slug: "me/repo", Branch: "work", Runtime: "codex", SessionID: "s1", Cwd: "/proj", Touched: now.Add(-10 * time.Minute)},
		},
		Seen: []SeenSession{
			{ID: "s2", Runtime: "claude-code", Cwd: "/proj", Mtime: now.Add(-5 * time.Minute), Gist: "fix bug", WorthNaming: true},
			{ID: "s3", Runtime: "codex", Cwd: "/proj", Mtime: now.Add(-10 * time.Second), Gist: "active", WorthNaming: true},
		},
	})
	if len(assembled) != 3 || assembled[0].Badge != BadgeHere || !assembled[1].Live {
		t.Fatalf("unexpected assembled sessions: %+v", assembled)
	}
	ss := NewSessionsScreen(assembled, ui.PlainTheme())
	if ss.UnnamedCount() != 2 {
		t.Fatalf("expected 2 unnamed sessions, got %d", ss.UnnamedCount())
	}
	if act := ss.Update(Key{Kind: KeyRune, Rune: 'n'}); act.Kind != ActionSwitch || act.Target != "naming" {
		t.Fatalf("expected switch to naming, got %+v", act)
	}

	ns := NewNamingScreen(assembled, []RepoRow{{Owner: "me", Name: "repo", Branches: []string{"main"}}}, "me/repo", ui.PlainTheme())
	ns.Update(Key{Kind: KeyDown})
	ns.Update(Key{Kind: KeyEnter})
	typeString(ns, "feat/auth")
	act := ns.Update(Key{Kind: KeyEnter})
	if act.Kind != ActionSubmit || act.Target != "me/repo@feat/auth" {
		t.Fatalf("expected naming adopt submit, got %+v", act)
	}

	as := NewAdoptScreen([]RepoRow{{Owner: "me", Name: "repo"}}, []AdoptCandidate{{Runtime: "codex", SessionID: "s2", Cwd: "/proj", LastActive: now.Add(-5 * time.Minute)}}, ui.PlainTheme())
	if mode := ComputeAdoptLayoutMode(130); mode != AdoptThreeColumn {
		t.Fatalf("expected 3-column mode at 130, got %v", mode)
	}
	if mode := ComputeAdoptLayoutMode(90); mode != AdoptTwoColumn {
		t.Fatalf("expected 2-column mode at 90, got %v", mode)
	}
	if mode := ComputeAdoptLayoutMode(70); mode != AdoptSingleStage {
		t.Fatalf("expected single-stage mode at 70, got %v", mode)
	}
	as.Update(Key{Kind: KeyEnter}) // move to destination & editing
	typeString(as, "imported-branch")
	act = as.Update(Key{Kind: KeyEnter})
	if act.Kind != ActionSubmit || act.Target != "me/repo@imported-branch" {
		t.Fatalf("expected adopt submit, got %+v", act)
	}
}
