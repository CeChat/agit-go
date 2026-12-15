package commands

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/CeChat/agit-go/internal/adapter"
	"github.com/CeChat/agit-go/internal/domain/query"
	"github.com/CeChat/agit-go/internal/domain/redact"
	"github.com/CeChat/agit-go/internal/domain/refs"
	"github.com/CeChat/agit-go/internal/domain/repo"
	"github.com/CeChat/agit-go/internal/domain/secrets"
	"github.com/CeChat/agit-go/internal/domain/store"
	"github.com/CeChat/agit-go/internal/domain/turn"
	"github.com/CeChat/agit-go/internal/infra"
	"github.com/CeChat/agit-go/internal/mcp"
	"github.com/CeChat/agit-go/internal/ui"
)

// RegisterAllMCPTools registers all 8 agit MCP tools on srv:
// agit_status, agit_discover, agit_log, agit_show, agit_search,
// agit_context, agit_diff, and agit_scan.
func RegisterAllMCPTools(srv *mcp.Server, app *App) {
	if srv == nil {
		return
	}
	if app == nil {
		app = NewApp()
	}

	// 1. agit_status — list adopted links
	srv.RegisterTool(mcp.ToolDef{
		Name:        "agit_status",
		Description: "List all adopted agent session links in the local agit store",
		InputSchema: map[string]any{
			"type":       "object",
			"properties": map[string]any{},
		},
	}, func(ctx context.Context, args json.RawMessage) (mcp.ToolResult, error) {
		links, err := store.List()
		if err != nil {
			return mcp.ErrorResult(err.Error()), nil
		}
		if links == nil {
			links = []store.Link{}
		}
		return mcp.JSONResult(map[string]any{
			"count": len(links),
			"links": links,
		}), nil
	})

	// 2. agit_discover — discover native sessions (runtime optional, supports omp)
	srv.RegisterTool(mcp.ToolDef{
		Name:        "agit_discover",
		Description: "Discover native agent sessions on disk for a specific runtime (e.g. omp, claude-code, codex, opencode, pi, gemini-cli) or all runtimes",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"runtime": map[string]any{
					"type":        "string",
					"description": "Optional runtime identifier (e.g. omp, claude-code, codex, pi)",
				},
			},
		},
	}, func(ctx context.Context, args json.RawMessage) (mcp.ToolResult, error) {
		var p struct {
			Runtime string `json:"runtime"`
		}
		_ = json.Unmarshal(args, &p)
		out := make([]adapter.SessionRef, 0)
		if rt := strings.TrimSpace(p.Runtime); rt != "" {
			ad, err := adapter.Get(rt)
			if err != nil {
				return mcp.ErrorResult(err.Error()), nil
			}
			items, err := ad.Discover()
			if err != nil {
				return mcp.ErrorResult(err.Error()), nil
			}
			out = append(out, items...)
		} else {
			for _, reg := range adapter.All() {
				items, _ := reg.Create().Discover()
				out = append(out, items...)
			}
		}
		return mcp.JSONResult(map[string]any{
			"count":    len(out),
			"sessions": out,
		}), nil
	})

	// 3. agit_log — commit history for ref (limit optional)
	srv.RegisterTool(mcp.ToolDef{
		Name:        "agit_log",
		Description: "Show commit history for a saved session ref (owner/repo@branch)",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"ref": map[string]any{
					"type":        "string",
					"description": "Target session ref (e.g. owner/repo@main); optional if workspace is bound",
				},
				"limit": map[string]any{
					"type":        "integer",
					"description": "Maximum number of commits to return (default 20)",
				},
			},
		},
	}, func(ctx context.Context, args json.RawMessage) (mcp.ToolResult, error) {
		var p struct {
			Ref   string `json:"ref"`
			Limit int    `json:"limit"`
		}
		_ = json.Unmarshal(args, &p)
		if p.Limit <= 0 {
			p.Limit = 20
		}
		target, err := app.ResolveTarget(p.Ref)
		if err != nil {
			return mcp.ErrorResult(err.Error()), nil
		}
		rp, err := repo.Open(target.Owner, target.Repo)
		if err != nil {
			return mcp.ErrorResult(err.Error()), nil
		}
		commits, err := rp.Log(ctx, target.Branch, p.Limit)
		if err != nil {
			return mcp.ErrorResult(err.Error()), nil
		}
		if commits == nil {
			commits = []repo.CommitInfo{}
		}
		return mcp.JSONResult(map[string]any{
			"ref":     fmt.Sprintf("%s/%s@%s", target.Owner, target.Repo, target.Branch),
			"count":   len(commits),
			"commits": commits,
		}), nil
	})

	// 4. agit_show — normalized session IR & markdown summary for ref
	srv.RegisterTool(mcp.ToolDef{
		Name:        "agit_show",
		Description: "Retrieve normalized session IR, metadata, and Markdown summary for a saved session ref (owner/repo@branch)",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"ref": map[string]any{
					"type":        "string",
					"description": "Target session ref (e.g. owner/repo@main)",
				},
			},
			"required": []string{"ref"},
		},
	}, func(ctx context.Context, args json.RawMessage) (mcp.ToolResult, error) {
		var p struct {
			Ref string `json:"ref"`
		}
		if err := json.Unmarshal(args, &p); err != nil || strings.TrimSpace(p.Ref) == "" {
			return mcp.ErrorResult("ref is required"), nil
		}
		target, err := app.ResolveTarget(p.Ref)
		if err != nil {
			return mcp.ErrorResult(err.Error()), nil
		}
		rp, err := repo.Open(target.Owner, target.Repo)
		if err != nil {
			return mcp.ErrorResult(err.Error()), nil
		}
		sess, err := rp.ShowSession(ctx, target.Branch)
		if err != nil {
			return mcp.ErrorResult(err.Error()), nil
		}
		m, _ := rp.ShowMeta(ctx, target.Branch)
		turns := turn.Split(sess)
		return mcp.JSONResult(map[string]any{
			"ref":        fmt.Sprintf("%s/%s@%s", target.Owner, target.Repo, target.Branch),
			"session":    sess,
			"meta":       m,
			"turn_count": len(turns),
			"activity":   ui.ActivitySummary(sess),
			"markdown":   ui.ExportMarkdown(sess),
		}), nil
	})

	// 5. agit_search — structured query search across local repos
	srv.RegisterTool(mcp.ToolDef{
		Name:        "agit_search",
		Description: "Search across local AgentGit repositories using structured query syntax (e.g. runtime:omp keyword)",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"query": map[string]any{
					"type":        "string",
					"description": "Structured search query (supports runtime:, owner:, repo:, and free text)",
				},
				"limit": map[string]any{
					"type":        "integer",
					"description": "Maximum number of hits to return (default 20)",
				},
			},
			"required": []string{"query"},
		},
	}, func(ctx context.Context, args json.RawMessage) (mcp.ToolResult, error) {
		var p struct {
			Query string `json:"query"`
			Limit int    `json:"limit"`
		}
		if err := json.Unmarshal(args, &p); err != nil || strings.TrimSpace(p.Query) == "" {
			return mcp.ErrorResult("query is required"), nil
		}
		if p.Limit <= 0 {
			p.Limit = 20
		}
		hits, err := searchLocalRepos(ctx, p.Query, p.Limit)
		if err != nil {
			return mcp.ErrorResult(err.Error()), nil
		}
		return mcp.JSONResult(map[string]any{
			"query": p.Query,
			"count": len(hits),
			"hits":  hits,
		}), nil
	})

	// 6. agit_context — compact LLM-ready handoff context for ref (max_turns, redact)
	srv.RegisterTool(mcp.ToolDef{
		Name:        "agit_context",
		Description: "Generate a compact LLM-ready handoff context summary for a saved session ref",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"ref": map[string]any{
					"type":        "string",
					"description": "Target session ref (e.g. owner/repo@main)",
				},
				"max_turns": map[string]any{
					"type":        "integer",
					"description": "Maximum number of recent turns to include (default 10)",
				},
				"redact": map[string]any{
					"type":        "boolean",
					"description": "When true, redact secrets, emails, paths, and IP addresses",
				},
			},
			"required": []string{"ref"},
		},
	}, func(ctx context.Context, args json.RawMessage) (mcp.ToolResult, error) {
		var p struct {
			Ref      string `json:"ref"`
			MaxTurns int    `json:"max_turns"`
			Redact   bool   `json:"redact"`
		}
		if err := json.Unmarshal(args, &p); err != nil || strings.TrimSpace(p.Ref) == "" {
			return mcp.ErrorResult("ref is required"), nil
		}
		if p.MaxTurns <= 0 {
			p.MaxTurns = 10
		}
		target, err := app.ResolveTarget(p.Ref)
		if err != nil {
			return mcp.ErrorResult(err.Error()), nil
		}
		rp, err := repo.Open(target.Owner, target.Repo)
		if err != nil {
			return mcp.ErrorResult(err.Error()), nil
		}
		sess, err := rp.ShowSession(ctx, target.Branch)
		if err != nil {
			return mcp.ErrorResult(err.Error()), nil
		}
		redactionCount := 0
		if p.Redact {
			sess, redactionCount = redact.Default().RedactSession(sess)
		}
		allTurns := turn.Split(sess)
		totalTurns := len(allTurns)
		included := allTurns
		truncated := false
		if totalTurns > p.MaxTurns {
			included = allTurns[totalTurns-p.MaxTurns:]
			truncated = true
		}
		refStr := fmt.Sprintf("%s/%s@%s", target.Owner, target.Repo, target.Branch)
		ctxText := buildHandoffContext(refStr, sess, included, totalTurns, truncated)
		return mcp.JSONResult(map[string]any{
			"ref":             refStr,
			"session_id":      sess.ID,
			"runtime":         sess.Runtime,
			"title":           sess.Title,
			"total_turns":     totalTurns,
			"included_turns":  len(included),
			"truncated":       truncated,
			"redacted":        p.Redact,
			"redaction_count": redactionCount,
			"context":         ctxText,
		}), nil
	})

	// 7. agit_diff — turn-level diff between base and target refs
	srv.RegisterTool(mcp.ToolDef{
		Name:        "agit_diff",
		Description: "Compute a turn-level diff between a base ref and a target ref",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"base": map[string]any{
					"type":        "string",
					"description": "Base session ref (e.g. owner/repo@main)",
				},
				"target": map[string]any{
					"type":        "string",
					"description": "Target branch or ref (e.g. feature-branch or owner/repo@feature-branch)",
				},
			},
			"required": []string{"base", "target"},
		},
	}, func(ctx context.Context, args json.RawMessage) (mcp.ToolResult, error) {
		var p struct {
			Base   string `json:"base"`
			Target string `json:"target"`
		}
		if err := json.Unmarshal(args, &p); err != nil || strings.TrimSpace(p.Base) == "" || strings.TrimSpace(p.Target) == "" {
			return mcp.ErrorResult("base and target are required"), nil
		}
		baseRef, err := app.ResolveTarget(p.Base)
		if err != nil {
			return mcp.ErrorResult(err.Error()), nil
		}
		targetBranch := strings.TrimSpace(p.Target)
		if strings.Contains(targetBranch, "/") || strings.Contains(targetBranch, "@") {
			parsed, perr := refs.Parse(targetBranch)
			if perr != nil {
				return mcp.ErrorResult(perr.Error()), nil
			}
			if parsed.Owner != "" && parsed.Repo != "" && (parsed.Owner != baseRef.Owner || parsed.Repo != baseRef.Repo) {
				return mcp.ErrorResult(fmt.Sprintf("cross-repository diff not supported (%s/%s vs %s/%s)", baseRef.Owner, baseRef.Repo, parsed.Owner, parsed.Repo)), nil
			}
			if parsed.Branch != "" {
				targetBranch = parsed.Branch
			}
		}
		rp, err := repo.Open(baseRef.Owner, baseRef.Repo)
		if err != nil {
			return mcp.ErrorResult(err.Error()), nil
		}
		bd, err := rp.DiffBranches(ctx, baseRef.Branch, targetBranch)
		if err != nil {
			return mcp.ErrorResult(err.Error()), nil
		}
		return mcp.JSONResult(bd), nil
	})

	// 8. agit_scan — secret scan on ref
	srv.RegisterTool(mcp.ToolDef{
		Name:        "agit_scan",
		Description: "Scan a saved session ref (owner/repo@branch) for secrets and credentials",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"ref": map[string]any{
					"type":        "string",
					"description": "Target session ref (e.g. owner/repo@main)",
				},
			},
			"required": []string{"ref"},
		},
	}, func(ctx context.Context, args json.RawMessage) (mcp.ToolResult, error) {
		var p struct {
			Ref string `json:"ref"`
		}
		if err := json.Unmarshal(args, &p); err != nil || strings.TrimSpace(p.Ref) == "" {
			return mcp.ErrorResult("ref is required"), nil
		}
		target, err := app.ResolveTarget(p.Ref)
		if err != nil {
			return mcp.ErrorResult(err.Error()), nil
		}
		rp, err := repo.Open(target.Owner, target.Repo)
		if err != nil {
			return mcp.ErrorResult(err.Error()), nil
		}
		sess, err := rp.ShowSession(ctx, target.Branch)
		if err != nil {
			return mcp.ErrorResult(err.Error()), nil
		}
		findings := secrets.Default().ScanSession(sess)
		if findings == nil {
			findings = []secrets.Finding{}
		}
		return mcp.JSONResult(map[string]any{
			"ref":      fmt.Sprintf("%s/%s@%s", target.Owner, target.Repo, target.Branch),
			"count":    len(findings),
			"clean":    len(findings) == 0,
			"findings": findings,
		}), nil
	})
}

type localSearchHit struct {
	Owner   string  `json:"owner"`
	Repo    string  `json:"repo"`
	Branch  string  `json:"branch"`
	Ref     string  `json:"ref"`
	Runtime string  `json:"runtime"`
	Title   string  `json:"title"`
	Score   float64 `json:"score"`
}

func searchLocalRepos(ctx context.Context, rawQuery string, limit int) ([]localSearchHit, error) {
	q := query.Parse(rawQuery)
	reposDir, err := infra.ReposDir()
	if err != nil {
		return nil, err
	}
	hits := make([]localSearchHit, 0)
	owners, _ := os.ReadDir(reposDir)
	for _, o := range owners {
		if !o.IsDir() {
			continue
		}
		names, _ := os.ReadDir(filepath.Join(reposDir, o.Name()))
		for _, n := range names {
			if !n.IsDir() {
				continue
			}
			rp := repo.OpenAt(o.Name(), n.Name(), filepath.Join(reposDir, o.Name(), n.Name()))
			branches, _ := rp.Branches(ctx)
			for _, br := range branches {
				sess, serr := rp.ShowSession(ctx, br)
				if serr != nil {
					continue
				}
				var body strings.Builder
				for _, ev := range sess.Events {
					body.WriteString(ev.Text)
					body.WriteByte('\n')
				}
				doc := query.Document{
					Owner:   o.Name(),
					Repo:    n.Name(),
					Runtime: sess.Runtime,
					Title:   sess.Title,
					Body:    body.String(),
				}
				if matched, score := q.Matches(doc); matched {
					title := sess.Title
					if title == "" {
						title = sess.Gist(60)
					}
					hits = append(hits, localSearchHit{
						Owner:   o.Name(),
						Repo:    n.Name(),
						Branch:  br,
						Ref:     fmt.Sprintf("%s/%s@%s", o.Name(), n.Name(), br),
						Runtime: sess.Runtime,
						Title:   title,
						Score:   score,
					})
				}
			}
		}
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].Score != hits[j].Score {
			return hits[i].Score > hits[j].Score
		}
		return hits[i].Ref < hits[j].Ref
	})
	if limit > 0 && len(hits) > limit {
		hits = hits[:limit]
	}
	return hits, nil
}

func buildHandoffContext(refStr string, sess *adapter.Session, turns []turn.Turn, totalTurns int, truncated bool) string {
	var b strings.Builder
	title := sess.Title
	if title == "" {
		title = sess.Gist(80)
	}
	fmt.Fprintf(&b, "# Session Handoff Context: %s\n\n", refStr)
	if title != "" {
		fmt.Fprintf(&b, "- **Title**: %s\n", title)
	}
	fmt.Fprintf(&b, "- **Session ID**: `%s`\n", sess.ID)
	fmt.Fprintf(&b, "- **Runtime**: `%s`\n", sess.Runtime)
	if sess.Model != "" {
		fmt.Fprintf(&b, "- **Model**: `%s`\n", sess.Model)
	}
	if sess.Cwd != "" {
		fmt.Fprintf(&b, "- **Workspace**: `%s`\n", sess.Cwd)
	}
	if act := ui.ActivitySummary(sess); act != "" {
		fmt.Fprintf(&b, "- **Activity**: %s\n", act)
	}
	if truncated {
		fmt.Fprintf(&b, "- **Turns**: showing last %d of %d turns\n", len(turns), totalTurns)
	} else {
		fmt.Fprintf(&b, "- **Turns**: %d\n", totalTurns)
	}
	b.WriteByte('\n')

	for _, t := range turns {
		fmt.Fprintf(&b, "## Turn %d\n", t.Index)
		if p := strings.TrimSpace(t.Prompt); p != "" {
			fmt.Fprintf(&b, "**User**: %s\n", compactSnippet(p, 400))
		}
		var replies []string
		var tools []string
		var paths []string
		seenPath := make(map[string]struct{})
		for _, ev := range t.Events {
			switch ev.Kind {
			case adapter.EventAssistantReply:
				if txt := strings.TrimSpace(ev.Text); txt != "" {
					replies = append(replies, compactSnippet(txt, 500))
				}
			case adapter.EventToolUse:
				if ev.Tool != "" {
					tools = append(tools, ev.Tool)
				}
			}
			for _, p := range ev.Paths {
				if p == "" {
					continue
				}
				if _, ok := seenPath[p]; !ok {
					seenPath[p] = struct{}{}
					paths = append(paths, p)
				}
			}
		}
		if len(tools) > 0 {
			fmt.Fprintf(&b, "**Tools**: %s\n", strings.Join(tools, ", "))
		}
		if len(paths) > 0 {
			fmt.Fprintf(&b, "**Files**: %s\n", strings.Join(paths, ", "))
		}
		if len(replies) > 0 {
			fmt.Fprintf(&b, "**Assistant**: %s\n", strings.Join(replies, "\n"))
		}
		b.WriteByte('\n')
	}
	return b.String()
}

func compactSnippet(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	if maxLen <= 0 || len(s) <= maxLen {
		return s
	}
	return s[:maxLen-3] + "..."
}
