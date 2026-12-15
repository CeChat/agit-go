package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CeChat/agit-go/internal/adapter"
	"github.com/CeChat/agit-go/internal/adapter/all"
	"github.com/CeChat/agit-go/internal/domain/repo"
	"github.com/CeChat/agit-go/internal/domain/turn"
	"github.com/CeChat/agit-go/internal/mcp"
)

func callMCPToolRaw(t *testing.T, srv *mcp.Server, id int, name string, rawArgs string) (string, bool) {
	t.Helper()
	if rawArgs == "" {
		rawArgs = "{}"
	}
	rawReq := fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":%q,"arguments":%s}}`, id, name, rawArgs)
	rawResp, ok := srv.HandleRequest(context.Background(), []byte(rawReq))
	if !ok {
		t.Fatalf("expected response for tool %s", name)
	}
	var env struct {
		Result struct {
			Content []mcp.ContentBlock `json:"content"`
			IsError bool               `json:"isError"`
		} `json:"result"`
		Error *mcp.RPCError `json:"error"`
	}
	if err := json.Unmarshal(rawResp, &env); err != nil {
		t.Fatalf("unmarshal response for %s: %v\nraw=%s", name, err, string(rawResp))
	}
	if env.Error != nil {
		t.Fatalf("unexpected RPC error for %s: %+v", name, env.Error)
	}
	if len(env.Result.Content) == 0 {
		t.Fatalf("empty content for %s", name)
	}
	return env.Result.Content[0].Text, env.Result.IsError
}

func newTestMCPServer(t *testing.T) *mcp.Server {
	t.Helper()
	app := &App{
		Out:    &bytes.Buffer{},
		ErrOut: &bytes.Buffer{},
		In:     strings.NewReader(""),
	}
	srv := mcp.NewServer("agit-go", Version)
	RegisterAllMCPTools(srv, app)
	return srv
}

func TestMCPToolsError_RegisterGuard(t *testing.T) {
	// Must not panic when server and app are nil.
	RegisterAllMCPTools(nil, nil)

	// Nil app should fall back to NewApp() and register all 8 tools.
	srv := mcp.NewServer("agit-go", Version)
	RegisterAllMCPTools(srv, nil)
	if got := len(srv.Tools()); got != 8 {
		t.Fatalf("expected 8 registered MCP tools with nil app, got %d", got)
	}
}

func TestMCPToolsError_TableDrivenNegativeAndEdge(t *testing.T) {
	fx := setupOMPRepoFixture(t)

	// Ensure cwd is unbound so empty ref tests hit missing-ref error paths.
	unboundDir := t.TempDir()
	origCwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(unboundDir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origCwd) })

	srv := newTestMCPServer(t)

	tests := []struct {
		name       string
		tool       string
		rawArgs    string
		wantErr    bool
		wantSubstr string
	}{
		// agit_status
		{
			name:       "status_empty_args_succeeds",
			tool:       "agit_status",
			rawArgs:    `{}`,
			wantErr:    false,
			wantSubstr: `"count": 1`,
		},
		// agit_discover
		{
			name:       "discover_unknown_runtime",
			tool:       "agit_discover",
			rawArgs:    `{"runtime":"does-not-exist"}`,
			wantErr:    true,
			wantSubstr: "does-not-exist",
		},
		{
			name:       "discover_omitted_runtime_all_adapters",
			tool:       "agit_discover",
			rawArgs:    `{}`,
			wantErr:    false,
			wantSubstr: fx.sessionID,
		},
		{
			name:       "discover_malformed_args_falls_back_to_all",
			tool:       "agit_discover",
			rawArgs:    `"not-an-object"`,
			wantErr:    false,
			wantSubstr: `"sessions"`,
		},
		// agit_log
		{
			name:       "log_missing_ref_unbound_workspace",
			tool:       "agit_log",
			rawArgs:    `{}`,
			wantErr:    true,
			wantSubstr: "no target repository",
		},
		{
			name:       "log_invalid_ref_syntax",
			tool:       "agit_log",
			rawArgs:    `{"ref":"just-a-name"}`,
			wantErr:    true,
			wantSubstr: "expected owner/repo",
		},
		{
			name:       "log_nonexistent_repo",
			tool:       "agit_log",
			rawArgs:    `{"ref":"nobody/missing@main"}`,
			wantErr:    true,
		},
		{
			name:       "log_negative_limit_defaults_to_20",
			tool:       "agit_log",
			rawArgs:    `{"ref":"cechat/omp-demo@feature-auth","limit":-5}`,
			wantErr:    false,
			wantSubstr: `"commits"`,
		},
		// agit_show
		{
			name:       "show_malformed_args",
			tool:       "agit_show",
			rawArgs:    `"not-an-object"`,
			wantErr:    true,
			wantSubstr: "ref is required",
		},
		{
			name:       "show_missing_ref",
			tool:       "agit_show",
			rawArgs:    `{}`,
			wantErr:    true,
			wantSubstr: "ref is required",
		},
		{
			name:       "show_whitespace_ref",
			tool:       "agit_show",
			rawArgs:    `{"ref":"   "}`,
			wantErr:    true,
			wantSubstr: "ref is required",
		},
		{
			name:       "show_nonexistent_repo",
			tool:       "agit_show",
			rawArgs:    `{"ref":"nobody/missing@main"}`,
			wantErr:    true,
		},
		// agit_search
		{
			name:       "search_malformed_args",
			tool:       "agit_search",
			rawArgs:    `[1,2,3]`,
			wantErr:    true,
			wantSubstr: "query is required",
		},
		{
			name:       "search_missing_query",
			tool:       "agit_search",
			rawArgs:    `{}`,
			wantErr:    true,
			wantSubstr: "query is required",
		},
		{
			name:       "search_whitespace_query",
			tool:       "agit_search",
			rawArgs:    `{"query":"   "}`,
			wantErr:    true,
			wantSubstr: "query is required",
		},
		// agit_context
		{
			name:       "context_malformed_args",
			tool:       "agit_context",
			rawArgs:    `123`,
			wantErr:    true,
			wantSubstr: "ref is required",
		},
		{
			name:       "context_missing_ref",
			tool:       "agit_context",
			rawArgs:    `{}`,
			wantErr:    true,
			wantSubstr: "ref is required",
		},
		{
			name:       "context_nonexistent_branch",
			tool:       "agit_context",
			rawArgs:    `{"ref":"cechat/omp-demo@no-such-branch"}`,
			wantErr:    true,
		},
		// agit_diff
		{
			name:       "diff_malformed_args",
			tool:       "agit_diff",
			rawArgs:    `"bad"`,
			wantErr:    true,
			wantSubstr: "base and target are required",
		},
		{
			name:       "diff_missing_base",
			tool:       "agit_diff",
			rawArgs:    `{"target":"feature-auth"}`,
			wantErr:    true,
			wantSubstr: "base and target are required",
		},
		{
			name:       "diff_missing_target",
			tool:       "agit_diff",
			rawArgs:    `{"base":"cechat/omp-demo@main"}`,
			wantErr:    true,
			wantSubstr: "base and target are required",
		},
		{
			name:       "diff_cross_repository_rejected",
			tool:       "agit_diff",
			rawArgs:    `{"base":"cechat/omp-demo@main","target":"other/repo@main"}`,
			wantErr:    true,
			wantSubstr: "cross-repository diff not supported",
		},
		{
			name:       "diff_full_owner_repo_branch_target_ref",
			tool:       "agit_diff",
			rawArgs:    `{"base":"cechat/omp-demo@main","target":"cechat/omp-demo@feature-auth"}`,
			wantErr:    false,
			wantSubstr: `"added"`,
		},
		{
			name:       "diff_nonexistent_target_branch",
			tool:       "agit_diff",
			rawArgs:    `{"base":"cechat/omp-demo@main","target":"nonexistent-branch"}`,
			wantErr:    true,
		},
		// agit_scan
		{
			name:       "scan_malformed_args",
			tool:       "agit_scan",
			rawArgs:    `{"ref": 42}`,
			wantErr:    true,
			wantSubstr: "ref is required",
		},
		{
			name:       "scan_missing_ref",
			tool:       "agit_scan",
			rawArgs:    `{}`,
			wantErr:    true,
			wantSubstr: "ref is required",
		},
		{
			name:       "scan_nonexistent_repo",
			tool:       "agit_scan",
			rawArgs:    `{"ref":"nobody/missing@main"}`,
			wantErr:    true,
		},
	}

	for i, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			txt, isErr := callMCPToolRaw(t, srv, i+10, tc.tool, tc.rawArgs)
			if isErr != tc.wantErr {
				t.Fatalf("%s: got isError=%v, want %v; text=%s", tc.tool, isErr, tc.wantErr, txt)
			}
			if tc.wantSubstr != "" && !strings.Contains(txt, tc.wantSubstr) {
				t.Fatalf("%s: expected output to contain %q, got:\n%s", tc.tool, tc.wantSubstr, txt)
			}
		})
	}
}

func TestMCPToolsError_StatusCorruptStore(t *testing.T) {
	tmpHome := t.TempDir()
	agitHome := filepath.Join(tmpHome, ".agit")
	t.Setenv("HOME", tmpHome)
	t.Setenv("AGIT_HOME", agitHome)

	storeDir := filepath.Join(agitHome, "store")
	if err := os.MkdirAll(storeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(storeDir, "links.json"), []byte("{corrupt-json"), 0o600); err != nil {
		t.Fatal(err)
	}

	srv := newTestMCPServer(t)
	txt, isErr := callMCPToolRaw(t, srv, 1, "agit_status", `{}`)
	if !isErr {
		t.Fatalf("expected isError=true for corrupt links.json, got text=%s", txt)
	}
}

func TestMCPToolsError_LogDefaultLimit20(t *testing.T) {
	all.RegisterAll()
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	t.Setenv("AGIT_HOME", filepath.Join(tmpHome, ".agit"))
	t.Setenv("GIT_AUTHOR_NAME", "Tester")
	t.Setenv("GIT_AUTHOR_EMAIL", "tester@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "Tester")
	t.Setenv("GIT_COMMITTER_EMAIL", "tester@example.com")

	rp, err := repo.Open("acme", "many-commits")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := rp.Init(ctx, "main"); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 22; i++ {
		sess := &adapter.Session{
			ID:      "sess-log-limit",
			Runtime: "omp",
			Title:   fmt.Sprintf("Commit %d", i),
			Events: []adapter.Event{
				{Kind: adapter.EventUserPrompt, Text: fmt.Sprintf("Prompt %d", i)},
				{Kind: adapter.EventAssistantReply, Text: fmt.Sprintf("Reply %d", i)},
			},
		}
		if _, err := rp.CommitSession(ctx, repo.CommitOptions{
			Session: sess,
			Raw:     []byte(fmt.Sprintf(`{"n":%d}`+"\n", i)),
			Message: fmt.Sprintf("commit %d", i),
			Author:  "Tester",
		}); err != nil {
			t.Fatalf("commit %d: %v", i, err)
		}
	}

	srv := newTestMCPServer(t)
	for _, limit := range []int{0, -1} {
		txt, isErr := callMCPTool(t, srv, 1, "agit_log", map[string]any{
			"ref":   "acme/many-commits@main",
			"limit": limit,
		})
		if isErr {
			t.Fatalf("agit_log limit=%d failed: %s", limit, txt)
		}
		var resp struct {
			Count   int               `json:"count"`
			Commits []repo.CommitInfo `json:"commits"`
		}
		if err := json.Unmarshal([]byte(txt), &resp); err != nil {
			t.Fatalf("unmarshal agit_log: %v", err)
		}
		if resp.Count != 20 || len(resp.Commits) != 20 {
			t.Fatalf("limit=%d: expected default cap of 20 commits, got count=%d len=%d", limit, resp.Count, len(resp.Commits))
		}
	}
}

func TestMCPToolsError_SearchLimitCapAndTieBreaking(t *testing.T) {
	all.RegisterAll()
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	t.Setenv("AGIT_HOME", filepath.Join(tmpHome, ".agit"))
	t.Setenv("GIT_AUTHOR_NAME", "Tester")
	t.Setenv("GIT_AUTHOR_EMAIL", "tester@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "Tester")
	t.Setenv("GIT_COMMITTER_EMAIL", "tester@example.com")

	ctx := context.Background()
	targets := [][2]string{
		{"bob", "alpha"},
		{"alice", "beta"},
		{"alice", "alpha"},
	}
	for _, pair := range targets {
		rp, err := repo.Open(pair[0], pair[1])
		if err != nil {
			t.Fatal(err)
		}
		if err := rp.Init(ctx, "main"); err != nil {
			t.Fatal(err)
		}
		sess := &adapter.Session{
			ID:      fmt.Sprintf("sess-%s-%s", pair[0], pair[1]),
			Runtime: "omp",
			Title:   "Shared Quantum Keyword",
			Events: []adapter.Event{
				{Kind: adapter.EventUserPrompt, Text: "Explain quantum entanglement"},
				{Kind: adapter.EventAssistantReply, Text: "Quantum states are correlated."},
			},
		}
		if _, err := rp.CommitSession(ctx, repo.CommitOptions{
			Session: sess,
			Raw:     []byte(`{"type":"session"}` + "\n"),
			Message: "seed search",
			Author:  "Tester",
		}); err != nil {
			t.Fatal(err)
		}
	}

	srv := newTestMCPServer(t)

	// Limit capping + deterministic Ref tie-breaking (alice/alpha@main before alice/beta@main).
	txt, isErr := callMCPTool(t, srv, 1, "agit_search", map[string]any{
		"query": "quantum",
		"limit": 2,
	})
	if isErr {
		t.Fatalf("agit_search failed: %s", txt)
	}
	var resp struct {
		Count int              `json:"count"`
		Hits  []localSearchHit `json:"hits"`
	}
	if err := json.Unmarshal([]byte(txt), &resp); err != nil {
		t.Fatalf("unmarshal agit_search: %v", err)
	}
	if resp.Count != 2 || len(resp.Hits) != 2 {
		t.Fatalf("expected 2 capped hits, got count=%d len=%d", resp.Count, len(resp.Hits))
	}
	if resp.Hits[0].Ref != "alice/alpha@main" || resp.Hits[1].Ref != "alice/beta@main" {
		t.Fatalf("expected tie-broken order [alice/alpha@main, alice/beta@main], got [%s, %s]", resp.Hits[0].Ref, resp.Hits[1].Ref)
	}
}

func TestMCPToolsError_ScanCleanSession(t *testing.T) {
	all.RegisterAll()
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	t.Setenv("AGIT_HOME", filepath.Join(tmpHome, ".agit"))
	t.Setenv("GIT_AUTHOR_NAME", "Tester")
	t.Setenv("GIT_AUTHOR_EMAIL", "tester@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "Tester")
	t.Setenv("GIT_COMMITTER_EMAIL", "tester@example.com")

	rp, err := repo.Open("clean", "demo")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := rp.Init(ctx, "main"); err != nil {
		t.Fatal(err)
	}
	sess := &adapter.Session{
		ID:      "sess-clean",
		Runtime: "omp",
		Title:   "Clean refactor",
		Events: []adapter.Event{
			{Kind: adapter.EventUserPrompt, Text: "Rename helper function in main.go"},
			{Kind: adapter.EventAssistantReply, Text: "Renamed helper function cleanly."},
		},
	}
	if _, err := rp.CommitSession(ctx, repo.CommitOptions{
		Session: sess,
		Raw:     []byte(`{"type":"session"}` + "\n"),
		Message: "clean commit",
		Author:  "Tester",
	}); err != nil {
		t.Fatal(err)
	}

	srv := newTestMCPServer(t)
	txt, isErr := callMCPTool(t, srv, 1, "agit_scan", map[string]any{
		"ref": "clean/demo@main",
	})
	if isErr {
		t.Fatalf("agit_scan clean failed: %s", txt)
	}
	var resp struct {
		Clean    bool  `json:"clean"`
		Count    int   `json:"count"`
		Findings []any `json:"findings"`
	}
	if err := json.Unmarshal([]byte(txt), &resp); err != nil {
		t.Fatalf("unmarshal agit_scan: %v", err)
	}
	if !resp.Clean || resp.Count != 0 || len(resp.Findings) != 0 {
		t.Fatalf("expected clean=true count=0 empty findings, got %+v", resp)
	}
}

func TestMCPToolsError_BuildHandoffContextAndCompactSnippet(t *testing.T) {
	sess := &adapter.Session{
		ID:      "sess-handoff",
		Runtime: "omp",
		Model:   "claude-sonnet-4-5",
		Cwd:     "/tmp/proj",
		Events: []adapter.Event{
			{Kind: adapter.EventUserPrompt, Text: "First prompt for gist fallback"},
			{Kind: adapter.EventToolUse, Tool: "read", Paths: []string{"a.go", "a.go", "b.go"}},
			{Kind: adapter.EventAssistantReply, Text: "First reply"},
			{Kind: adapter.EventUserPrompt, Text: "Second prompt"},
			{Kind: adapter.EventAssistantReply, Text: "Second reply"},
		},
	}
	turns := turn.Split(sess)

	full := buildHandoffContext("acme/app@main", sess, turns, len(turns), false)
	if !strings.Contains(full, "- **Turns**: 2\n") {
		t.Fatalf("expected non-truncated Turns header, got:\n%s", full)
	}
	if strings.Contains(full, "showing last") {
		t.Fatalf("did not expect 'showing last' in non-truncated header:\n%s", full)
	}
	if !strings.Contains(full, "**Files**: a.go, b.go") {
		t.Fatalf("expected deduplicated files list, got:\n%s", full)
	}
	if !strings.Contains(full, "- **Model**: `claude-sonnet-4-5`") {
		t.Fatalf("expected model header, got:\n%s", full)
	}

	trunc := buildHandoffContext("acme/app@main", sess, turns[1:], len(turns), true)
	if !strings.Contains(trunc, "- **Turns**: showing last 1 of 2 turns\n") {
		t.Fatalf("expected truncated Turns header, got:\n%s", trunc)
	}

	snippetCases := []struct {
		name   string
		in     string
		maxLen int
		want   string
	}{
		{name: "short_unchanged", in: "  hello world  ", maxLen: 20, want: "hello world"},
		{name: "exact_length", in: "12345", maxLen: 5, want: "12345"},
		{name: "non_positive_maxlen", in: "  keep me  ", maxLen: 0, want: "keep me"},
		{name: "truncated_with_ellipsis", in: "abcdefghijklm", maxLen: 10, want: "abcdefg..."},
	}
	for _, sc := range snippetCases {
		t.Run(sc.name, func(t *testing.T) {
			if got := compactSnippet(sc.in, sc.maxLen); got != sc.want {
				t.Fatalf("compactSnippet(%q, %d) = %q, want %q", sc.in, sc.maxLen, got, sc.want)
			}
		})
	}
}
