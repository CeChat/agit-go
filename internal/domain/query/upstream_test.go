package query

import (
	"reflect"
	"testing"
)

func TestParse_UpstreamQualifiers(t *testing.T) {
	q := Parse(`in:prompt in:output turns:>20 is:public -is:fork tool:bash path:src/main.go repo:alice/demo sort:turns type:sessions runtim:codex "exact phrase" -noise`)

	wantScopes := []EventScope{ScopePrompt, ScopeOutput}
	if !reflect.DeepEqual(q.Scopes, wantScopes) {
		t.Fatalf("Scopes = %v, want %v", q.Scopes, wantScopes)
	}
	if q.Turns == nil || q.Turns.Op != NumAtLeast || q.Turns.Value != 21 {
		t.Fatalf("Turns = %+v, want AtLeast(21)", q.Turns)
	}
	if q.Visibility != "public" {
		t.Fatalf("Visibility = %q, want public", q.Visibility)
	}
	if q.Fork == nil || *q.Fork != false {
		t.Fatalf("Fork = %v, want false", q.Fork)
	}
	if q.Tool != "bash" {
		t.Fatalf("Tool = %q, want bash", q.Tool)
	}
	if q.Path != "src/main.go" {
		t.Fatalf("Path = %q, want src/main.go", q.Path)
	}
	if q.Repo != "alice/demo" {
		t.Fatalf("Repo = %q, want alice/demo", q.Repo)
	}
	if q.Sort != SortTurns {
		t.Fatalf("Sort = %q, want turns", q.Sort)
	}
	if q.Type != SearchSessions {
		t.Fatalf("Type = %q, want sessions", q.Type)
	}
	if len(q.Unknown) != 1 || q.Unknown[0] != "runtim:codex" {
		t.Fatalf("Unknown = %v, want [runtim:codex]", q.Unknown)
	}
	if len(q.Phrases) != 1 || q.Phrases[0] != "exact phrase" {
		t.Fatalf("Phrases = %v", q.Phrases)
	}
	if len(q.Excluded) != 1 || q.Excluded[0] != "noise" {
		t.Fatalf("Excluded = %v", q.Excluded)
	}
}

func TestMatches_ScopedEventsAndFilters(t *testing.T) {
	doc := Document{
		Owner:      "alice",
		Repo:       "demo",
		Runtime:    "claude-code",
		Title:      "Refactor cache",
		Body:       "general body",
		Turns:      25,
		Visibility: "public",
		IsFork:     false,
		Events: []ScopedEvent{
			{Scope: ScopePrompt, Text: "please fix redis cache ttl"},
			{Scope: ScopeTool, Tool: "bash", Text: "go test ./..."},
			{Scope: ScopeOutput, Text: "PASS ok 1.2s"},
			{Scope: ScopeEdit, Paths: []string{"internal/cache/redis.go"}, Text: "updated ttl"},
			{Scope: ScopeSummary, Text: "summary of cache work"},
		},
	}

	if ok, _ := Parse("in:prompt redis turns:>20 is:public -is:fork tool:bash path:cache/redis.go").Matches(doc); !ok {
		t.Fatal("expected scoped query to match")
	}
	if ok, _ := Parse("in:output redis").Matches(doc); ok {
		t.Fatal("redis is in prompt, not output; should not match")
	}
	if ok, _ := Parse("turns:<10").Matches(doc); ok {
		t.Fatal("25 turns should not match turns:<10")
	}
	if ok, _ := Parse("is:private").Matches(doc); ok {
		t.Fatal("public doc should not match is:private")
	}
	if ok, _ := Parse("is:fork").Matches(doc); ok {
		t.Fatal("non-fork doc should not match is:fork")
	}
}

func TestCJKTokenizationAndMatching(t *testing.T) {
	q := Parse("stage1的lr是多少 缓存策略")
	want := []string{"stage1", "lr", "缓存策略"}
	if !reflect.DeepEqual(q.Terms, want) {
		t.Fatalf("CJK Terms = %v, want %v", q.Terms, want)
	}

	doc := Document{
		Title: "训练参数记录",
		Body:  "我们在 stage1 使用了 lr=3e-4，同时调整了缓存策略。",
	}
	if ok, _ := q.Matches(doc); !ok {
		t.Fatal("expected CJK mixed query to match document")
	}
}
