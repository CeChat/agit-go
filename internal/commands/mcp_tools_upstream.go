package commands

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/CeChat/agit-go/internal/adapter"
	"github.com/CeChat/agit-go/internal/domain/query"
	"github.com/CeChat/agit-go/internal/domain/refs"
	"github.com/CeChat/agit-go/internal/domain/repo"
	"github.com/CeChat/agit-go/internal/domain/store"
	"github.com/CeChat/agit-go/internal/domain/turn"
	"github.com/CeChat/agit-go/internal/hub"
	"github.com/CeChat/agit-go/internal/infra"
	"github.com/CeChat/agit-go/internal/mcp"
	"github.com/CeChat/agit-go/internal/rc"
)

func registerUpstreamMCPTools(srv *mcp.Server, app *App) {
	srv.RegisterUpstreamTools(mcp.UpstreamHandlers{
		Activity: func(ctx context.Context, args mcp.ActivityArgs) (mcp.ToolResult, error) {
			r, err := refs.Parse(args.Repo)
			if err != nil || r.Owner == "" || r.Repo == "" {
				return mcp.ErrorResult(fmt.Sprintf("invalid repo %q", args.Repo)), nil
			}
			client, err := hub.NewClient(infra.HubURL())
			if err == nil {
				limit := 20
				if args.Limit != nil && *args.Limit > 0 {
					limit = *args.Limit
				}
				page, herr := client.GetActivity(ctx, r.Owner, r.Repo, hub.ActivityQuery{
					Author: args.Author,
					Since:  args.Since,
					Before: args.Before,
					Limit:  limit,
					Cursor: args.Cursor,
				})
				if herr == nil {
					return mcp.JSONResult(page), nil
				}
			}
			rp, err := repo.Open(r.Owner, r.Repo)
			if err != nil {
				return mcp.ErrorResult(err.Error()), nil
			}
			branch := r.Branch
			if branch == "" {
				branch = "main"
			}
			commits, err := rp.Log(ctx, branch, 20)
			if err != nil {
				return mcp.ErrorResult(err.Error()), nil
			}
			return mcp.JSONResult(map[string]any{
				"owner":   r.Owner,
				"repo":    r.Repo,
				"branch":  branch,
				"commits": commits,
			}), nil
		},

		Search: func(ctx context.Context, args mcp.SearchArgs) (mcp.ToolResult, error) {
			rawQuery := strings.TrimSpace(args.Query)
			if rawQuery == "" && len(args.Queries) > 0 {
				rawQuery = strings.Join(args.Queries, " ")
			}
			var parts []string
			if rawQuery != "" {
				parts = append(parts, rawQuery)
			}
			if args.Repo != "" {
				parts = append(parts, "repo:"+args.Repo)
			}
			if args.Owner != "" {
				parts = append(parts, "owner:"+args.Owner)
			}
			if args.Runtime != "" {
				parts = append(parts, "runtime:"+args.Runtime)
			}
			if args.Tool != "" {
				parts = append(parts, "tool:"+args.Tool)
			}
			if args.Path != "" {
				parts = append(parts, "path:"+args.Path)
			}
			q := query.Parse(strings.Join(parts, " "))
			reposDir, err := infra.ReposDir()
			if err != nil {
				return mcp.ErrorResult(err.Error()), nil
			}
			type hit struct {
				Owner   string  `json:"owner"`
				Repo    string  `json:"repo"`
				Branch  string  `json:"branch"`
				Runtime string  `json:"runtime"`
				Title   string  `json:"title"`
				Score   float64 `json:"score"`
			}
			var hits []hit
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
							Turns:   len(turn.Split(sess)),
						}
						if matched, score := q.Matches(doc); matched {
							title := sess.Title
							if title == "" {
								title = sess.Gist(60)
							}
							hits = append(hits, hit{
								Owner:   o.Name(),
								Repo:    n.Name(),
								Branch:  br,
								Runtime: sess.Runtime,
								Title:   title,
								Score:   score,
							})
						}
					}
				}
			}
			sort.Slice(hits, func(i, j int) bool { return hits[i].Score > hits[j].Score })
			if args.Limit != nil && *args.Limit > 0 && len(hits) > *args.Limit {
				hits = hits[:*args.Limit]
			}
			return mcp.JSONResult(hits), nil
		},

		Show: func(ctx context.Context, args mcp.ShowViewArgs) (mcp.ToolResult, error) {
			target, err := app.ResolveTarget(args.Ref)
			if err != nil {
				return mcp.ErrorResult(err.Error()), nil
			}
			rp, err := repo.Open(target.Owner, target.Repo)
			if err != nil {
				return mcp.ErrorResult(err.Error()), nil
			}
			sess, err := rp.ShowSession(ctx, target.GitRev())
			if err != nil {
				return mcp.ErrorResult(err.Error()), nil
			}
			return mcp.EnforceShowSizeLimit(mcp.JSONResult(sess)), nil
		},

		View: func(ctx context.Context, args mcp.ShowViewArgs) (mcp.ToolResult, error) {
			target, err := app.ResolveTarget(args.Ref)
			if err != nil {
				return mcp.ErrorResult(err.Error()), nil
			}
			rp, err := repo.Open(target.Owner, target.Repo)
			if err != nil {
				return mcp.ErrorResult(err.Error()), nil
			}
			sess, err := rp.ShowSession(ctx, target.GitRev())
			if err != nil {
				return mcp.ErrorResult(err.Error()), nil
			}
			turns := turn.Split(sess)
			return mcp.EnforceShowSizeLimit(mcp.JSONResult(map[string]any{
				"owner": target.Owner,
				"repo":  target.Repo,
				"ref":   target.GitRev(),
				"turns": turns,
				"count": len(turns),
			})), nil
		},

		Status: func(ctx context.Context) (mcp.ToolResult, error) {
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
		},

		Commit: func(ctx context.Context, args mcp.CommitArgs) (mcp.ToolResult, error) {
			target, err := app.ResolveTarget(args.Target)
			if err != nil {
				return mcp.ErrorResult(err.Error()), nil
			}
			links, err := store.List()
			if err != nil {
				return mcp.ErrorResult(err.Error()), nil
			}
			rp, err := repo.Open(target.Owner, target.Repo)
			if err != nil {
				return mcp.ErrorResult(err.Error()), nil
			}
			var link *store.Link
			for i := range links {
				if links[i].Owner == target.Owner && links[i].Repo == target.Repo && links[i].Branch == target.Branch {
					link = &links[i]
					break
				}
			}
			if link == nil {
				return mcp.ErrorResult(fmt.Sprintf("no adopted session for %s/%s@%s", target.Owner, target.Repo, target.Branch)), nil
			}
			ad, err := adapter.Get(link.Runtime)
			if err != nil {
				return mcp.ErrorResult(err.Error()), nil
			}
			raw, err := os.ReadFile(link.NativePath)
			if err != nil {
				return mcp.ErrorResult(err.Error()), nil
			}
			sess, err := ad.Parse(raw)
			if err != nil {
				return mcp.ErrorResult(err.Error()), nil
			}
			_ = rp.Checkout(ctx, target.Branch)
			res, err := rp.CommitSession(ctx, repo.CommitOptions{
				Session: sess,
				Raw:     raw,
				Message: args.Milestone,
				Author:  app.DefaultAuthor(),
			})
			if err != nil {
				return mcp.ErrorResult(err.Error()), nil
			}
			return mcp.JSONResult(res), nil
		},

		RCStatus: func(ctx context.Context) (mcp.ToolResult, error) {
			state, _ := rc.ReadDaemonState()
			return mcp.JSONResult(map[string]any{
				"running":      rc.IsRunning(),
				"state":        state,
				"capabilities": rc.RuntimeCapabilities(),
			}), nil
		},

		RCLIST: func(ctx context.Context) (mcp.ToolResult, error) {
			reg := rc.NewSourceRegistry()
			_ = reg.Load()
			return mcp.JSONResult(map[string]any{
				"sources":      reg.List(),
				"capabilities": rc.RuntimeCapabilities(),
			}), nil
		},
	}, true)
}
