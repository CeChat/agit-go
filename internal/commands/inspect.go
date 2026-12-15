package commands

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/CeChat/agit-go/internal/domain/query"
	"github.com/CeChat/agit-go/internal/domain/redact"
	"github.com/CeChat/agit-go/internal/domain/repo"
	"github.com/CeChat/agit-go/internal/domain/turn"
	"github.com/CeChat/agit-go/internal/exitcode"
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
	searchCmd := &cobra.Command{
		Use:   "search <query...>",
		Short: "Search local AgentGit repositories using structured query syntax",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			rawQuery := strings.Join(args, " ")
			q := query.Parse(rawQuery)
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
	root.AddCommand(searchCmd)

	// export
	var exportFormat, exportOut string
	var exportRedact bool
	exportCmd := &cobra.Command{
		Use:   "export [owner/repo@ref]",
		Short: "Export a saved session as Markdown, JSON, or raw native JSONL",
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
			if exportRedact {
				red := redact.Default()
				sess, _ = red.RedactSession(sess)
			}
			var output []byte
			switch strings.ToLower(exportFormat) {
			case "markdown", "md":
				output = []byte(ui.ExportMarkdown(sess))
			case "json":
				output, err = json.MarshalIndent(sess, "", "  ")
				if err != nil {
					return err
				}
				output = append(output, '\n')
			case "raw":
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
				return exitcode.Wrap(exitcode.Usage, fmt.Errorf("unsupported export format %q (expected markdown, json, raw)", exportFormat))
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
	exportCmd.Flags().StringVarP(&exportFormat, "format", "f", "markdown", "output format: markdown, json, raw")
	exportCmd.Flags().StringVarP(&exportOut, "output", "o", "", "write output to file")
	exportCmd.Flags().BoolVar(&exportRedact, "redact", false, "redact secrets, paths, emails, and IPs")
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
