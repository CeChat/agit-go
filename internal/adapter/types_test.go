package adapter

import (
	"fmt"
	"strings"
	"sync"
	"testing"
)

type stubAdapter struct {
	id      string
	label   string
	aliases []string
}

func (s *stubAdapter) ID() string                      { return s.id }
func (s *stubAdapter) Label() string                   { return s.label }
func (s *stubAdapter) Aliases() []string               { return s.aliases }
func (s *stubAdapter) Capabilities() Capability        { return Capability{} }
func (s *stubAdapter) Discover() ([]SessionRef, error) { return nil, nil }
func (s *stubAdapter) Locate(string) (string, error)   { return "", nil }
func (s *stubAdapter) Parse([]byte) (*Session, error)  { return nil, nil }
func (s *stubAdapter) Render(*Session) ([]byte, error) { return nil, nil }
func (s *stubAdapter) Install(*Session, []byte, string, string) (*Installed, error) {
	return nil, nil
}
func (s *stubAdapter) RecordClass(map[string]any) RecordClass              { return RecordUnknown }
func (s *stubAdapter) StartCommand(string) string                          { return "" }
func (s *stubAdapter) ResumeCommand(string, string, string, string) string { return "" }
func (s *stubAdapter) SkillDir() (string, error)                           { return "", nil }

func isolateRegistry(t *testing.T) {
	t.Helper()
	registryMu.Lock()
	saved := append([]RuntimeRegistration(nil), registered...)
	registered = nil
	registryMu.Unlock()
	t.Cleanup(func() {
		registryMu.Lock()
		registered = saved
		registryMu.Unlock()
	})
}

func TestIsConversation(t *testing.T) {
	cases := []struct {
		kind EventKind
		want bool
	}{
		{EventUserPrompt, true},
		{EventUserInterjection, true},
		{EventAssistantReply, true},
		{EventToolUse, true},
		{EventToolResult, true},
		{EventFileEdit, true},
		{EventCompactFiltered, true},
		{EventCompactSummary, true},
		{EventTurnEnd, false},
		{EventOther, false},
	}
	for _, tc := range cases {
		if got := IsConversation(tc.kind); got != tc.want {
			t.Errorf("IsConversation(%q) = %v, want %v", tc.kind, got, tc.want)
		}
	}
}

func TestSessionGist(t *testing.T) {
	s := &Session{
		Events: []Event{
			{Kind: EventAssistantReply, Text: "ignored assistant"},
			{Kind: EventUserPrompt, Text: "   \t\n  "},
			{Kind: EventUserPrompt, Text: "  first   real\n\tprompt here  "},
			{Kind: EventUserPrompt, Text: "second prompt"},
		},
	}
	if got := s.Gist(50); got != "first real prompt here" {
		t.Fatalf("Gist(50) = %q, want %q", got, "first real prompt here")
	}
	if got := s.Gist(10); got != "first rea…" {
		t.Fatalf("Gist(10) = %q, want %q", got, "first rea…")
	}

	empty := &Session{Events: []Event{{Kind: EventAssistantReply, Text: "only reply"}}}
	if got := empty.Gist(20); got != "" {
		t.Fatalf("empty Gist = %q, want empty", got)
	}
}

func TestSessionCounts(t *testing.T) {
	s := &Session{
		Events: []Event{
			{Kind: EventUserPrompt},
			{Kind: EventUserPrompt},
			{Kind: EventUserInterjection},
			{Kind: EventAssistantReply},
			{Kind: EventToolUse},
			{Kind: EventFileEdit},
			{Kind: EventToolResult},
			{Kind: EventCompactFiltered},
			{Kind: EventCompactSummary},
			{Kind: EventOther},
			{Kind: EventTurnEnd},
		},
	}
	got := s.Counts()
	want := Counts{
		Prompts:       2,
		Interjections: 1,
		Replies:       1,
		Tools:         1,
		Edits:         1,
		Outputs:       1,
		Compactions:   2,
		Dropped:       1,
	}
	if got != want {
		t.Fatalf("Counts() = %+v, want %+v", got, want)
	}
}

func TestSessionLastTimestamp(t *testing.T) {
	if got := (&Session{}).LastTimestamp(); got != "" {
		t.Fatalf("empty LastTimestamp = %q, want empty", got)
	}
	s := &Session{
		Events: []Event{
			{Kind: EventUserPrompt, Timestamp: "2026-01-01T00:00:00Z"},
			{Kind: EventAssistantReply, Timestamp: "2026-01-01T00:01:00Z"},
			{Kind: EventTurnEnd, Timestamp: ""},
		},
	}
	if got := s.LastTimestamp(); got != "2026-01-01T00:01:00Z" {
		t.Fatalf("LastTimestamp() = %q, want %q", got, "2026-01-01T00:01:00Z")
	}
}

func TestShortenRunes(t *testing.T) {
	cases := []struct {
		name string
		in   string
		max  int
		want string
	}{
		{"ascii_fits", "hello world", 20, "hello world"},
		{"ascii_exact", "hello", 5, "hello"},
		{"ascii_truncate", "hello world", 5, "hell…"},
		{"whitespace_collapse", "  a\tb\n\nc  ", 10, "a b c"},
		{"cjk_truncate", "你好世界测试文本", 5, "你好世界…"},
		{"emoji_truncate", "🚀🔥🎉✨🌟", 3, "🚀🔥…"},
		{"max_zero", "hello world", 0, "hello world"},
		{"max_negative", "hello world", -3, "hello world"},
		{"max_one_ascii", "hello", 1, "h"},
		{"max_one_cjk", "你好", 1, "你"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := shortenRunes(tc.in, tc.max); got != tc.want {
				t.Errorf("shortenRunes(%q, %d) = %q, want %q", tc.in, tc.max, got, tc.want)
			}
		})
	}
}

func TestRegistryRegisterOverwriteNormalizeGetLabel(t *testing.T) {
	isolateRegistry(t)

	Register(RuntimeRegistration{
		ID:      "alpha",
		Label:   "Alpha v1",
		Aliases: []string{"a1"},
		Create:  func() Adapter { return &stubAdapter{id: "alpha", label: "Alpha v1"} },
	})
	Register(RuntimeRegistration{
		ID:      "beta",
		Label:   "Beta",
		Aliases: []string{"b"},
		Create:  func() Adapter { return &stubAdapter{id: "beta", label: "Beta"} },
	})
	// Overwrite alpha in place.
	Register(RuntimeRegistration{
		ID:      "alpha",
		Label:   "Alpha v2",
		Aliases: []string{"a2", "alp"},
		Create:  func() Adapter { return &stubAdapter{id: "alpha", label: "Alpha v2"} },
	})

	all := All()
	if len(all) != 2 || all[0].ID != "alpha" || all[0].Label != "Alpha v2" || all[1].ID != "beta" {
		t.Fatalf("All() = %+v, unexpected order or overwrite", all)
	}
	// Mutating returned slice must not affect global registry.
	all[0].ID = "mutated"
	if All()[0].ID != "alpha" {
		t.Fatalf("All() did not return a defensive copy")
	}

	// Normalize canonical ID, alias, case/whitespace.
	if id, err := Normalize("  ALP "); err != nil || id != "alpha" {
		t.Fatalf("Normalize(ALP) = (%q, %v), want (alpha, nil)", id, err)
	}
	if id, err := Normalize("BETA"); err != nil || id != "beta" {
		t.Fatalf("Normalize(BETA) = (%q, %v), want (beta, nil)", id, err)
	}
	if _, err := Normalize("a1"); err == nil {
		t.Fatalf("Normalize(old alias a1) expected error after overwrite")
	}
	if _, err := Normalize("unknown"); err == nil || !strings.Contains(err.Error(), "alpha, beta") {
		t.Fatalf("Normalize(unknown) = %v, want error listing registered IDs", err)
	}

	// Get via alias and canonical ID.
	ad, err := Get("a2")
	if err != nil || ad.Label() != "Alpha v2" {
		t.Fatalf("Get(a2) = (%v, %v), want Alpha v2", ad, err)
	}
	if _, err := Get("missing"); err == nil {
		t.Fatalf("Get(missing) expected error")
	}

	// Nil Create callback returns clean error.
	Register(RuntimeRegistration{ID: "nocreate", Label: "No Create"})
	if _, err := Get("nocreate"); err == nil {
		t.Fatalf("Get(nocreate) expected error for nil Create")
	}

	// RuntimeLabel hit and fallback.
	if got := RuntimeLabel("alp"); got != "Alpha v2" {
		t.Fatalf("RuntimeLabel(alp) = %q, want Alpha v2", got)
	}
	if got := RuntimeLabel("does-not-exist"); got != "agent" {
		t.Fatalf("RuntimeLabel(does-not-exist) = %q, want agent", got)
	}
}

func TestRegistryConcurrentRace(t *testing.T) {
	isolateRegistry(t)

	const workers = 12
	const iters = 50
	var wg sync.WaitGroup
	wg.Add(workers)
	for w := 0; w < workers; w++ {
		w := w
		go func() {
			defer wg.Done()
			for i := 0; i < iters; i++ {
				id := fmt.Sprintf("rt-%d", i%5)
				alias := fmt.Sprintf("alias-%d-%d", w, i%3)
				Register(RuntimeRegistration{
					ID:      id,
					Label:   "Label " + id,
					Aliases: []string{alias},
					Create:  func() Adapter { return &stubAdapter{id: id} },
				})
				_ = All()
				_, _ = Normalize(id)
				_, _ = Get(id)
				_ = RuntimeLabel(id)
			}
		}()
	}
	wg.Wait()

	if len(All()) != 5 {
		t.Fatalf("expected 5 unique runtimes after concurrent Register, got %d", len(All()))
	}
}

func TestShellQuote(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", "''"},
		{"simple", "'simple'"},
		{"hello world", "'hello world'"},
		{"it's", `'it'\''s'`},
		{"'", `''\'''`},
		{"$(rm -rf /); `id`", "'$(rm -rf /); `id`'"},
		{"a\nb", "'a\nb'"},
	}
	for _, tc := range cases {
		if got := ShellQuote(tc.in); got != tc.want {
			t.Errorf("ShellQuote(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
