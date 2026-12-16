package commands

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"sort"

	"github.com/CeChat/agit-go/internal/adapter"
	"github.com/CeChat/agit-go/internal/domain/privacy"
	"github.com/CeChat/agit-go/internal/domain/query"
	"github.com/CeChat/agit-go/internal/domain/redact"
	"github.com/CeChat/agit-go/internal/domain/repo"
	"github.com/CeChat/agit-go/internal/domain/secrets"
	"github.com/CeChat/agit-go/internal/domain/turn"
	"github.com/CeChat/agit-go/internal/exitcode"
	"github.com/CeChat/agit-go/internal/hub"
	"github.com/CeChat/agit-go/internal/infra"
	"github.com/CeChat/agit-go/internal/ui"
)

func addInspectCommands(root *cobra.Command, app *App) {
	// log
	var logLimit int
	logCmd := &cobra.Command{
		Use:   "log [owner/repo@ref]",
		Short: "Show version history of a session repository",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var targetArg string
			if len(args) > 0 {
				targetArg = args[0]
			}
			target, err := app.ResolveTarget(targetArg)
			if err != nil {
				return err
			}
			rp, err := repo.Open(target.Owner, target.Repo)
			if err != nil {
				return err
			}
			commits, err := rp.Log(cmd.Context(), target.Branch, logLimit)
			if err != nil {
				return err
			}
			return app.EmitResult("log", commits, func() error {
				if len(commits) == 0 {
					fmt.Fprintln(app.Out, "No commits yet.")
					return nil
				}
				var entries []ui.TimelineEntry
				for _, c := range commits {
					entries = append(entries, ui.TimelineEntry{
						ID:      shortHash(c.Hash),
						When:    c.Timestamp,
						Repo:    fmt.Sprintf("%s/%s@%s", target.Owner, target.Repo, target.Branch),
						Gist:    c.Subject,
						Runtime: c.Author,
					})
				}
				return ui.RenderTimeline(app.Out, entries, app.Theme())
			})
		},
	}
	logCmd.Flags().IntVarP(&logLimit, "limit", "n", 20, "maximum commits to show")
	root.AddCommand(logCmd)

	// show
	var showTools bool
	showCmd := &cobra.Command{
		Use:   "show [owner/repo@ref]",
		Short: "Display a saved session transcript",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var targetArg string
			if len(args) > 0 {
				targetArg = args[0]
			}
			target, err := app.ResolveTarget(targetArg)
			if err != nil {
				return err
			}
			rp, err := repo.Open(target.Owner, target.Repo)
			if err != nil {
				return err
			}
			sess, err := rp.ShowSession(cmd.Context(), target.Branch)
			if err != nil {
				return err
			}
			return app.EmitResult("show", sess, func() error {
				opts := ui.DefaultTranscriptOptions()
				opts.Theme = app.Theme()
				opts.IncludeToolOutput = showTools
				return ui.RenderTranscript(app.Out, sess, opts)
			})
		},
	}
	showCmd.Flags().BoolVar(&showTools, "tools", false, "include tool outputs")
	root.AddCommand(showCmd)

	// diff
	diffCmd := &cobra.Command{
		Use:   "diff <owner/repo@base> <target-ref>",
		Short: "Compare turn histories between two branches or refs",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			target, err := app.ResolveTarget(args[0])
			if err != nil {
				return err
			}
			rp, err := repo.Open(target.Owner, target.Repo)
			if err != nil {
				return err
			}
			bd, err := rp.DiffBranches(cmd.Context(), target.Branch, args[1])
			if err != nil {
				return err
			}
			return app.EmitResult("diff", bd, func() error {
				fmt.Fprintf(app.Out, "Diff %s .. %s\n", bd.BaseRef, bd.TargetRef)
				fmt.Fprintf(app.Out, "  common prefix turns: %d\n", bd.TurnDiff.CommonPrefix)
				fmt.Fprintf(app.Out, "  removed turns:       %d\n", len(bd.TurnDiff.Removed))
				fmt.Fprintf(app.Out, "  added turns:         %d\n", len(bd.TurnDiff.Added))
				for _, t := range bd.TurnDiff.Added {
					fmt.Fprintf(app.Out, "  + turn #%d: %s\n", t.Index+1, firstLine(t.Prompt))
				}
				for _, t := range bd.TurnDiff.Removed {
					fmt.Fprintf(app.Out, "  - turn #%d: %s\n", t.Index+1, firstLine(t.Prompt))
				}
				return nil
			})
		},
	}
	root.AddCommand(diffCmd)

	// activity
	activityCmd := &cobra.Command{
		Use:   "activity [owner/repo@ref]",
		Short: "Summarize turn and tool activity for a saved session",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var targetArg string
			if len(args) > 0 {
				targetArg = args[0]
			}
			target, err := app.ResolveTarget(targetArg)
			if err != nil {
				return err
			}
			rp, err := repo.Open(target.Owner, target.Repo)
			if err != nil {
				return err
			}
			sess, err := rp.ShowSession(cmd.Context(), target.Branch)
			if err != nil {
				return err
			}
			turns := turn.Split(sess)
			counts := sess.Counts()
			return app.EmitResult("activity", map[string]any{
				"session_id": sess.ID,
				"runtime":    sess.Runtime,
				"turns":      len(turns),
				"counts":     counts,
			}, func() error {
				fmt.Fprintf(app.Out, "Session: %s (%s)\n", sess.ID, sess.Runtime)
				fmt.Fprintf(app.Out, "Summary: %s (%d turns)\n", ui.ActivitySummary(sess), len(turns))
				return nil
			})
		},
	}
	root.AddCommand(activityCmd)

	// search
	var (
		searchLocal   bool
		searchHub     bool
		searchType    string
		searchSort    string
		searchLimit   int
		searchPage    int
		searchRepo    string
		searchOwner   string
		searchRuntime string
		searchTool    string
		searchPath    string
		searchScope   string
	)
	searchCmd := &cobra.Command{
		Use:   "search <query...>",
		Short: "Search local AgentGit repositories or Hub using structured query syntax",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			rawQuery := strings.Join(args, " ")
			if searchHub && !searchLocal {
				client, err := hub.NewClient(infra.HubURL())
				if err != nil {
					return exitcode.Wrap(exitcode.Network, err)
				}
				kind := searchType
				if kind == "" {
					kind = "sessions"
				}
				hubQuery := rawQuery
				if searchRepo != "" {
					hubQuery += " repo:" + searchRepo
				}
				if searchOwner != "" {
					hubQuery += " owner:" + searchOwner
				}
				if searchRuntime != "" {
					hubQuery += " runtime:" + searchRuntime
				}
				if searchTool != "" {
					hubQuery += " tool:" + searchTool
				}
				if searchPath != "" {
					hubQuery += " path:" + searchPath
				}
				page, err := client.SearchHub(cmd.Context(), hub.SearchHubRequest{
					Kind:  kind,
					Query: hubQuery,
					Scope: searchScope,
					Sort:  searchSort,
					Page:  searchPage,
					Per:   searchLimit,
				})
				if err != nil {
					return exitcode.Wrap(exitcode.Network, err)
				}
				return app.EmitResult("search", page, func() error {
					fmt.Fprintf(app.Out, "Hub search (%s): %d result(s)\n", kind, len(page.Items))
					return nil
				})
			}

			var parts []string
			parts = append(parts, rawQuery)
			if searchRepo != "" {
				parts = append(parts, "repo:"+searchRepo)
			}
			if searchOwner != "" {
				parts = append(parts, "owner:"+searchOwner)
			}
			if searchRuntime != "" {
				parts = append(parts, "runtime:"+searchRuntime)
			}
			if searchTool != "" {
				parts = append(parts, "tool:"+searchTool)
			}
			if searchPath != "" {
				parts = append(parts, "path:"+searchPath)
			}
			q := query.Parse(strings.Join(parts, " "))
			reposDir, err := infra.ReposDir()
			if err != nil {
				return err
			}
			type hit struct {
				Owner   string  `json:"owner"`
				Repo    string  `json:"repo"`
				Branch  string  `json:"branch"`
				Runtime string  `json:"runtime"`
				Title   string  `json:"title"`
				Score   float64 `json:"score"`
				Turns   int     `json:"turns"`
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
					branches, _ := rp.Branches(cmd.Context())
					for _, br := range branches {
						sess, serr := rp.ShowSession(cmd.Context(), br)
						if serr != nil {
							continue
						}
						var body strings.Builder
						var scoped []query.ScopedEvent
						for _, ev := range sess.Events {
							body.WriteString(ev.Text)
							body.WriteByte('\n')
							scoped = append(scoped, query.ScopedEvent{
								Scope: adapterKindToQueryScope(ev.Kind),
								Text:  ev.Text,
								Tool:  ev.Tool,
								Paths: ev.Paths,
							})
						}
						doc := query.Document{
							Owner:   o.Name(),
							Repo:    n.Name(),
							Runtime: sess.Runtime,
							Title:   sess.Title,
							Body:    body.String(),
							Turns:   len(turn.Split(sess)),
							Events:  scoped,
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
								Turns:   doc.Turns,
							})
						}
					}
				}
			}
			if strings.EqualFold(searchSort, "turns") {
				sort.Slice(hits, func(i, j int) bool { return hits[i].Turns > hits[j].Turns })
			} else {
				sort.Slice(hits, func(i, j int) bool { return hits[i].Score > hits[j].Score })
			}
			if searchLimit > 0 && len(hits) > searchLimit {
				hits = hits[:searchLimit]
			}
			return app.EmitResult("search", hits, func() error {
				if len(hits) == 0 {
					fmt.Fprintln(app.Out, "No matching sessions.")
					return nil
				}
				tbl := ui.NewTable("TARGET", "RUNTIME", "SCORE", "TITLE")
				for _, h := range hits {
					tbl.AddRow(fmt.Sprintf("%s/%s@%s", h.Owner, h.Repo, h.Branch), h.Runtime, fmt.Sprintf("%.2f", h.Score), h.Title)
				}
				fmt.Fprint(app.Out, tbl.Render())
				return nil
			})
		},
	}
	searchCmd.Flags().BoolVar(&searchLocal, "local", false, "search local repositories only")
	searchCmd.Flags().BoolVar(&searchHub, "hub", false, "search remote Hub")
	searchCmd.Flags().StringVar(&searchType, "type", "sessions", "search kind: sessions, agents, prs, people")
	searchCmd.Flags().StringVar(&searchSort, "sort", "best", "sort order: best, recent, turns")
	searchCmd.Flags().IntVar(&searchLimit, "limit", 0, "maximum results to return")
	searchCmd.Flags().IntVar(&searchPage, "page", 1, "page number for Hub search")
	searchCmd.Flags().StringVar(&searchRepo, "repo", "", "filter by repository (owner/repo)")
	searchCmd.Flags().StringVar(&searchOwner, "owner", "", "filter by owner")
	searchCmd.Flags().StringVar(&searchRuntime, "runtime", "", "filter by runtime")
	searchCmd.Flags().StringVar(&searchTool, "tool", "", "filter by tool name")
	searchCmd.Flags().StringVar(&searchPath, "path", "", "filter by touched file path")
	searchCmd.Flags().StringVar(&searchScope, "scope", "", "search scope")
	root.AddCommand(searchCmd)

	// export
	var exportFormat, exportOut, exportPrivacy string
	var exportRedact, exportViewOnly bool
	exportCmd := &cobra.Command{
		Use:   "export [owner/repo@ref]",
		Short: "Export a saved session as Markdown, JSON, IR, JSONL, or native runtime format",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var targetArg string
			if len(args) > 0 {
				targetArg = args[0]
			}
			target, err := app.ResolveTarget(targetArg)
			if err != nil {
				return err
			}
			rp, err := repo.Open(target.Owner, target.Repo)
			if err != nil {
				return err
			}
			sess, err := rp.ShowSession(cmd.Context(), target.Branch)
			if err != nil {
				return err
			}
			if exportPrivacy != "" {
				mode, perr := privacy.ParseMode(exportPrivacy)
				if perr != nil {
					return exitcode.Wrap(exitcode.Usage, perr)
				}
				findings := secrets.Default().ScanSession(sess)
				dec := privacy.Evaluate(findings, mode)
				if dec.Action == privacy.ActionBlock {
					return exitcode.Wrap(exitcode.Policy, fmt.Errorf("export blocked by privacy policy (%s): %s", mode, dec.Reason))
				}
				if dec.Action == privacy.ActionRedact || mode == privacy.ModeStrict {
					exportRedact = true
				}
			}
			if exportViewOnly && len(sess.Events) > 0 {
				filtered := sess.Events[:0]
				for _, ev := range sess.Events {
					if ev.Kind == adapter.EventUserPrompt || ev.Kind == adapter.EventAssistantReply {
						filtered = append(filtered, ev)
					}
				}
				cp := *sess
				cp.Events = filtered
				sess = &cp
			}
			if exportRedact {
				red := redact.Default()
				sess, _ = red.RedactSession(sess)
			}
			var output []byte
			switch strings.ToLower(exportFormat) {
			case "markdown", "md":
				output = []byte(ui.ExportMarkdown(sess))
			case "json", "ir":
				output, err = json.MarshalIndent(sess, "", "  ")
				if err != nil {
					return err
				}
				output = append(output, '\n')
			case "raw", "jsonl":
				output, err = rp.ShowRaw(cmd.Context(), target.Branch)
				if err != nil {
					return err
				}
				if exportRedact {
					red := redact.Default()
					s, _ := red.RedactText(string(output))
					output = []byte(s)
				}
			default:
				ad, aerr := adapter.Get(exportFormat)
				if aerr != nil {
					return exitcode.Wrap(exitcode.Usage, fmt.Errorf("unsupported export format %q (expected markdown, json, ir, jsonl, raw, or runtime name)", exportFormat))
				}
				output, err = ad.Render(sess)
				if err != nil {
					return err
				}
			}

			if exportOut != "" {
				if err := os.WriteFile(exportOut, output, 0o644); err != nil {
					return err
				}
				return app.EmitResult("export", map[string]string{"path": exportOut, "format": exportFormat}, func() error {
					fmt.Fprintf(app.Out, "Exported %s to %s\n", exportFormat, exportOut)
					return nil
				})
			}
			_, err = app.Out.Write(output)
			return err
		},
	}
	exportCmd.Flags().StringVarP(&exportFormat, "format", "f", "markdown", "output format: markdown, json, ir, jsonl, raw, or runtime")
	exportCmd.Flags().StringVarP(&exportOut, "output", "o", "", "write output to file")
	exportCmd.Flags().BoolVar(&exportRedact, "redact", false, "redact secrets, paths, emails, and IPs")
	exportCmd.Flags().BoolVar(&exportViewOnly, "view-only", false, "export only user prompts and assistant replies")
	exportCmd.Flags().StringVar(&exportPrivacy, "privacy", "", "apply privacy policy mode (public, private, strict)")
	root.AddCommand(exportCmd)
}
func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if idx := strings.IndexByte(s, '\n'); idx >= 0 {
		s = s[:idx]
	}
	if len(s) > 72 {
		return s[:69] + "..."
	}
	return s
}

func adapterKindToQueryScope(k adapter.EventKind) query.EventScope {
	switch k {
	case adapter.EventUserPrompt:
		return query.ScopePrompt
	case adapter.EventAssistantReply:
		return query.ScopeReply
	case adapter.EventToolUse:
		return query.ScopeTool
	case adapter.EventToolResult:
		return query.ScopeOutput
	case adapter.EventFileEdit:
		return query.ScopeEdit
	default:
		return ""
	}
}
