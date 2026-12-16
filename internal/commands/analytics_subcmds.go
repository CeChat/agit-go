package commands

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/CeChat/agit-go/internal/adapter"
	"github.com/CeChat/agit-go/internal/domain/privacy"
	"github.com/CeChat/agit-go/internal/domain/repo"
	"github.com/CeChat/agit-go/internal/domain/storage"
	"github.com/CeChat/agit-go/internal/domain/store"
	"github.com/CeChat/agit-go/internal/domain/workspace"
	"github.com/CeChat/agit-go/internal/exitcode"
	"github.com/CeChat/agit-go/internal/hub"
	"github.com/CeChat/agit-go/internal/infra"
)

func attachAnalyticsSubcommands(root *cobra.Command, app *App) {
	// 1. memory subcommands + top-level distill
	if memCmd := findSubcommand(root, "memory"); memCmd != nil {
		if !hasSubcommand(memCmd, "status") {
			memCmd.AddCommand(&cobra.Command{
				Use:   "status [owner/repo@branch]",
				Short: "Show memory keys stored in the repository",
				Args:  cobra.MaximumNArgs(1),
				RunE: func(cmd *cobra.Command, args []string) error {
					var tArg string
					if len(args) > 0 {
						tArg = args[0]
					}
					target, err := app.ResolveTarget(tArg)
					if err != nil {
						return err
					}
					rp, err := repo.Open(target.Owner, target.Repo)
					if err != nil {
						return err
					}
					keys, err := rp.MemoryList(cmd.Context())
					if err != nil {
						return err
					}
					return app.EmitResult("memory status", map[string]any{
						"owner":  target.Owner,
						"repo":   target.Repo,
						"branch": target.Branch,
						"keys":   keys,
						"count":  len(keys),
					}, func() error {
						if len(keys) == 0 {
							fmt.Fprintln(app.Out, "No memory files recorded.")
							return nil
						}
						for _, k := range keys {
							fmt.Fprintln(app.Out, k)
						}
						return nil
					})
				},
			})
		}

		if !hasSubcommand(memCmd, "diff") {
			memCmd.AddCommand(&cobra.Command{
				Use:   "diff [key] [owner/repo@branch]",
				Short: "Show memory contents and branch differences",
				Args:  cobra.MaximumNArgs(2),
				RunE: func(cmd *cobra.Command, args []string) error {
					var key, tArg string
					if len(args) >= 1 {
						key = args[0]
					}
					if len(args) == 2 {
						tArg = args[1]
					}
					target, err := app.ResolveTarget(tArg)
					if err != nil {
						return err
					}
					rp, err := repo.Open(target.Owner, target.Repo)
					if err != nil {
						return err
					}
					if key != "" {
						content, err := rp.MemoryGet(cmd.Context(), key)
						if err != nil {
							return exitcode.Wrap(exitcode.Ref, err)
						}
						return app.EmitResult("memory diff", map[string]any{
							"key":     key,
							"content": content,
						}, func() error {
							fmt.Fprintln(app.Out, content)
							return nil
						})
					}
					keys, err := rp.MemoryList(cmd.Context())
					if err != nil {
						return err
					}
					return app.EmitResult("memory diff", map[string]any{
						"owner": target.Owner,
						"repo":  target.Repo,
						"keys":  keys,
					}, func() error {
						for _, k := range keys {
							fmt.Fprintf(app.Out, "memory/%s.md\n", k)
						}
						return nil
					})
				},
			})
		}

		if !hasSubcommand(memCmd, "distill") {
			memCmd.AddCommand(newMemoryDistillCmd(app, "distill [owner/repo@branch]", "memory distill"))
		}

		if !hasSubcommand(memCmd, "sync") {
			var syncBase, syncTheirs, syncStrategy, syncMsg, syncRepo string
			syncCmd := &cobra.Command{
				Use:   "sync <key>",
				Short: "Synchronize and three-way merge a memory file",
				Args:  cobra.ExactArgs(1),
				RunE: func(cmd *cobra.Command, args []string) error {
					target, err := app.ResolveTarget(syncRepo)
					if err != nil {
						return err
					}
					rp, err := repo.Open(target.Owner, target.Repo)
					if err != nil {
						return err
					}
					strat := repo.MergeStrategy(syncStrategy)
					if strat == "" {
						strat = repo.MergeThreeWay
					}
					res, err := rp.MemorySync(cmd.Context(), args[0], syncBase, syncTheirs, strat, syncMsg)
					if err != nil {
						return err
					}
					return app.EmitResult("memory sync", res, func() error {
						fmt.Fprintf(app.Out, "Synced memory %q (conflicts=%d)\n", args[0], len(res.Conflicts))
						return nil
					})
				},
			}
			syncCmd.Flags().StringVar(&syncBase, "base", "", "base content for three-way merge")
			syncCmd.Flags().StringVar(&syncTheirs, "theirs", "", "incoming content for three-way merge")
			syncCmd.Flags().StringVar(&syncStrategy, "strategy", "three-way", "merge strategy: three-way, ours, theirs")
			syncCmd.Flags().StringVarP(&syncMsg, "message", "m", "", "commit message")
			syncCmd.Flags().StringVar(&syncRepo, "repo", "", "target repository (owner/repo)")
			memCmd.AddCommand(syncCmd)
		}
	}

	// Top-level distill (alias of memory distill)
	if findSubcommand(root, "distill") == nil {
		root.AddCommand(newMemoryDistillCmd(app, "distill [owner/repo@branch]", "distill"))
	}

	// 2. project subcommands
	if projCmd := findSubcommand(root, "project"); projCmd != nil {
		if !hasSubcommand(projCmd, "diagnose-source") {
			projCmd.AddCommand(&cobra.Command{
				Use:   "diagnose-source [path]",
				Short: "Diagnose workspace binding and session sources for a directory",
				Args:  cobra.MaximumNArgs(1),
				RunE: func(cmd *cobra.Command, args []string) error {
					dir, err := os.Getwd()
					if err != nil {
						return err
					}
					if len(args) > 0 && strings.TrimSpace(args[0]) != "" {
						dir = args[0]
					}
					binding, _ := workspace.Resolve(dir)
					_, gitErr := os.Stat(filepath.Join(dir, ".git"))
					links, _ := store.List()
					var matchingLinks int
					for _, l := range links {
						if l.Cwd == dir {
							matchingLinks++
						}
					}
					payload := map[string]any{
						"dir":           dir,
						"bound":         binding != nil,
						"binding":       binding,
						"has_git":       gitErr == nil,
						"adopted_count": matchingLinks,
					}
					return app.EmitResult("project diagnose-source", payload, func() error {
						fmt.Fprintf(app.Out, "Directory: %s\n", dir)
						fmt.Fprintf(app.Out, "Bound:     %v\n", binding != nil)
						fmt.Fprintf(app.Out, "Git repo:  %v\n", gitErr == nil)
						fmt.Fprintf(app.Out, "Sessions:  %d\n", matchingLinks)
						return nil
					})
				},
			})
		}

		if !hasSubcommand(projCmd, "sync") {
			projCmd.AddCommand(&cobra.Command{
				Use:   "sync [owner/repo]",
				Short: "Sync adopted sessions for the bound project",
				Args:  cobra.MaximumNArgs(1),
				RunE: func(cmd *cobra.Command, args []string) error {
					var tArg string
					if len(args) > 0 {
						tArg = args[0]
					}
					target, err := app.ResolveTarget(tArg)
					if err != nil {
						return err
					}
					rp, err := repo.Open(target.Owner, target.Repo)
					if err != nil {
						return err
					}
					links, _ := store.List()
					synced := 0
					for _, l := range links {
						if l.Owner != target.Owner || l.Repo != target.Repo {
							continue
						}
						ad, aerr := adapter.Get(l.Runtime)
						if aerr != nil {
							continue
						}
						raw, rerr := os.ReadFile(l.NativePath)
						if rerr != nil {
							continue
						}
						sess, perr := ad.Parse(raw)
						if perr != nil {
							continue
						}
						_ = rp.Checkout(cmd.Context(), l.Branch)
						if _, cerr := rp.CommitSession(cmd.Context(), repo.CommitOptions{
							Session: sess,
							Raw:     raw,
							Message: fmt.Sprintf("project sync (%s)", l.SessionID),
							Author:  app.DefaultAuthor(),
						}); cerr == nil {
							synced++
						}
					}
					return app.EmitResult("project sync", map[string]any{
						"owner":  target.Owner,
						"repo":   target.Repo,
						"synced": synced,
					}, func() error {
						fmt.Fprintf(app.Out, "Synced %d session(s) for %s/%s\n", synced, target.Owner, target.Repo)
						return nil
					})
				},
			})
		}

		if !hasSubcommand(projCmd, "recover") {
			projCmd.AddCommand(&cobra.Command{
				Use:   "recover [owner/repo]",
				Short: "Recover pending stop-journal or unlinked project sessions",
				Args:  cobra.MaximumNArgs(1),
				RunE: func(cmd *cobra.Command, args []string) error {
					home, err := infra.AgitHome()
					if err != nil {
						return err
					}
					journal := storage.OpenStopJournal(filepath.Join(home, "stop-journal.json"))
					pending, _ := journal.Pending()
					return app.EmitResult("project recover", map[string]any{
						"pending_count": len(pending),
						"pending":       pending,
					}, func() error {
						fmt.Fprintf(app.Out, "Found %d pending stop-journal request(s)\n", len(pending))
						return nil
					})
				},
			})
		}

		if !hasSubcommand(projCmd, "drop") {
			projCmd.AddCommand(&cobra.Command{
				Use:   "drop [path]",
				Short: "Pause automatic capture for a bound project directory",
				Args:  cobra.MaximumNArgs(1),
				RunE: func(cmd *cobra.Command, args []string) error {
					dir, err := os.Getwd()
					if err != nil {
						return err
					}
					if len(args) > 0 && strings.TrimSpace(args[0]) != "" {
						dir = args[0]
					}
					if err := workspace.SetAutoSave(dir, false); err != nil {
						return exitcode.Wrap(exitcode.Precondition, err)
					}
					return app.EmitResult("project drop", map[string]any{"dir": dir, "auto_save": false}, func() error {
						fmt.Fprintf(app.Out, "Paused automatic capture for %s\n", dir)
						return nil
					})
				},
			})
		}

		if !hasSubcommand(projCmd, "undrop") {
			projCmd.AddCommand(&cobra.Command{
				Use:   "undrop [path]",
				Short: "Resume automatic capture for a bound project directory",
				Args:  cobra.MaximumNArgs(1),
				RunE: func(cmd *cobra.Command, args []string) error {
					dir, err := os.Getwd()
					if err != nil {
						return err
					}
					if len(args) > 0 && strings.TrimSpace(args[0]) != "" {
						dir = args[0]
					}
					if err := workspace.SetAutoSave(dir, true); err != nil {
						return exitcode.Wrap(exitcode.Precondition, err)
					}
					return app.EmitResult("project undrop", map[string]any{"dir": dir, "auto_save": true}, func() error {
						fmt.Fprintf(app.Out, "Resumed automatic capture for %s\n", dir)
						return nil
					})
				},
			})
		}

		if !hasSubcommand(projCmd, "capture") {
			var capturePause, captureResume bool
			captureCmd := &cobra.Command{
				Use:   "capture [path]",
				Short: "Inspect or toggle automatic session capture for a project",
				Args:  cobra.MaximumNArgs(1),
				RunE: func(cmd *cobra.Command, args []string) error {
					if capturePause && captureResume {
						return exitcode.Wrap(exitcode.Usage, fmt.Errorf("--pause and --resume are mutually exclusive"))
					}
					dir, err := os.Getwd()
					if err != nil {
						return err
					}
					if len(args) > 0 && strings.TrimSpace(args[0]) != "" {
						dir = args[0]
					}
					if capturePause {
						if err := workspace.SetAutoSave(dir, false); err != nil {
							return exitcode.Wrap(exitcode.Precondition, err)
						}
					} else if captureResume {
						if err := workspace.SetAutoSave(dir, true); err != nil {
							return exitcode.Wrap(exitcode.Precondition, err)
						}
					}
					b, err := workspace.Resolve(dir)
					if err != nil || b == nil {
						return exitcode.Wrap(exitcode.Precondition, fmt.Errorf("directory %s is not bound", dir))
					}
					return app.EmitResult("project capture", map[string]any{
						"dir":       dir,
						"owner":     b.Owner,
						"repo":      b.Repo,
						"auto_save": b.AutoSave,
					}, func() error {
						fmt.Fprintf(app.Out, "Capture for %s (%s/%s): auto_save=%v\n", dir, b.Owner, b.Repo, b.AutoSave)
						return nil
					})
				},
			}
			captureCmd.Flags().BoolVar(&capturePause, "pause", false, "pause automatic capture")
			captureCmd.Flags().BoolVar(&captureResume, "resume", false, "resume automatic capture")
			projCmd.AddCommand(captureCmd)
		}
	}

	// 3. month subcommands (draft, publish, clean)
	if monthCmd := findSubcommand(root, "month"); monthCmd != nil {
		if !hasSubcommand(monthCmd, "draft") {
			var draftOrg string
			draftCmd := &cobra.Command{
				Use:   "draft [YYYY-MM]",
				Short: "Draft a monthly activity report",
				Args:  cobra.MaximumNArgs(1),
				RunE: func(cmd *cobra.Command, args []string) error {
					monthStr := time.Now().UTC().Format("2006-01")
					if len(args) > 0 {
						monthStr = args[0]
					}
					if draftOrg != "" {
						client, err := hub.NewClient(infra.HubURL())
						if err != nil {
							return exitcode.Wrap(exitcode.Network, err)
						}
						raw, err := client.BuildMonthReport(cmd.Context(), draftOrg, monthStr)
						if err != nil {
							return exitcode.Wrap(exitcode.Network, err)
						}
						var decoded any
						_ = json.Unmarshal(raw, &decoded)
						return app.EmitResult("month draft", map[string]any{
							"month":  monthStr,
							"org":    draftOrg,
							"report": decoded,
						}, func() error {
							fmt.Fprintf(app.Out, "Drafted month report for %s (%s)\n", monthStr, draftOrg)
							return nil
						})
					}
					home, err := infra.AgitHome()
					if err != nil {
						return err
					}
					draftPath := filepath.Join(home, "months", monthStr+".md")
					_ = os.MkdirAll(filepath.Dir(draftPath), 0o755)
					content := fmt.Sprintf("# Monthly Report (%s)\n\nGenerated at %s\n", monthStr, time.Now().UTC().Format(time.RFC3339))
					if err := os.WriteFile(draftPath, []byte(content), 0o644); err != nil {
						return err
					}
					return app.EmitResult("month draft", map[string]any{
						"month": monthStr,
						"path":  draftPath,
					}, func() error {
						fmt.Fprintf(app.Out, "Drafted local month report at %s\n", draftPath)
						return nil
					})
				},
			}
			draftCmd.Flags().StringVar(&draftOrg, "org", "", "organization name on Hub")
			monthCmd.AddCommand(draftCmd)
		}

		if !hasSubcommand(monthCmd, "publish") {
			var pubOrg, pubRepoID, pubVersion, pubFile string
			publishCmd := &cobra.Command{
				Use:   "publish [YYYY-MM]",
				Short: "Publish a monthly report to Hub",
				Args:  cobra.MaximumNArgs(1),
				RunE: func(cmd *cobra.Command, args []string) error {
					monthStr := time.Now().UTC().Format("2006-01")
					if len(args) > 0 {
						monthStr = args[0]
					}
					text := ""
					if pubFile != "" {
						b, err := os.ReadFile(pubFile)
						if err != nil {
							return exitcode.Wrap(exitcode.Ref, err)
						}
						text = string(b)
					} else if home, err := infra.AgitHome(); err == nil {
						if b, rerr := os.ReadFile(filepath.Join(home, "months", monthStr+".md")); rerr == nil {
							text = string(b)
						}
					}
					client, err := hub.NewClient(infra.HubURL())
					if err != nil {
						return exitcode.Wrap(exitcode.Network, err)
					}
					res, err := client.PutMonthAuthored(cmd.Context(), pubOrg, monthStr, pubRepoID, pubVersion, text, nil)
					if err != nil {
						return exitcode.Wrap(exitcode.Network, err)
					}
					var decoded any
					_ = json.Unmarshal(res, &decoded)
					return app.EmitResult("month publish", map[string]any{
						"month":  monthStr,
						"org":    pubOrg,
						"result": decoded,
					}, func() error {
						fmt.Fprintf(app.Out, "Published month report %s (%s)\n", monthStr, pubOrg)
						return nil
					})
				},
			}
			publishCmd.Flags().StringVar(&pubOrg, "org", "", "organization name on Hub")
			publishCmd.Flags().StringVar(&pubRepoID, "repo-id", "", "repository ID")
			publishCmd.Flags().StringVar(&pubVersion, "version", "1", "report version")
			publishCmd.Flags().StringVar(&pubFile, "file", "", "path to markdown report file")
			monthCmd.AddCommand(publishCmd)
		}

		if !hasSubcommand(monthCmd, "clean") {
			monthCmd.AddCommand(&cobra.Command{
				Use:   "clean [YYYY-MM]",
				Short: "Remove cached local monthly report drafts",
				Args:  cobra.MaximumNArgs(1),
				RunE: func(cmd *cobra.Command, args []string) error {
					home, err := infra.AgitHome()
					if err != nil {
						return err
					}
					monthsDir := filepath.Join(home, "months")
					removed := 0
					if len(args) > 0 {
						p := filepath.Join(monthsDir, args[0]+".md")
						if err := os.Remove(p); err == nil {
							removed = 1
						}
					} else if entries, err := os.ReadDir(monthsDir); err == nil {
						for _, e := range entries {
							if !e.IsDir() {
								if os.Remove(filepath.Join(monthsDir, e.Name())) == nil {
									removed++
								}
							}
						}
					}
					return app.EmitResult("month clean", map[string]int{"removed": removed}, func() error {
						fmt.Fprintf(app.Out, "Cleaned %d local month draft(s)\n", removed)
						return nil
					})
				},
			})
		}
	}

	// 4. repair subcommands (placeholders, merges)
	if repairCmd := findSubcommand(root, "repair"); repairCmd != nil {
		if !hasSubcommand(repairCmd, "placeholders") {
			var dryRun bool
			phCmd := &cobra.Command{
				Use:   "placeholders [owner/repo]",
				Short: "Hydrate or audit redaction placeholders using the local dictionary",
				Args:  cobra.MaximumNArgs(1),
				RunE: func(cmd *cobra.Command, args []string) error {
					home, err := infra.AgitHome()
					if err != nil {
						return err
					}
					dict, err := privacy.OpenDictionaryAt(home)
					if err != nil {
						return err
					}
					entries := dict.ListEntries()
					return app.EmitResult("repair placeholders", map[string]any{
						"dictionary_entries": len(entries),
						"dry_run":            dryRun,
					}, func() error {
						fmt.Fprintf(app.Out, "Redaction dictionary has %d recoverable placeholder(s)\n", len(entries))
						return nil
					})
				},
			}
			phCmd.Flags().BoolVar(&dryRun, "dry-run", false, "report recoverable placeholders without modifying files")
			repairCmd.AddCommand(phCmd)
		}

		if !hasSubcommand(repairCmd, "merges") {
			var abortTx bool
			mergesCmd := &cobra.Command{
				Use:   "merges [owner/repo]",
				Short: "Inspect or abort incomplete merge transactions",
				Args:  cobra.MaximumNArgs(1),
				RunE: func(cmd *cobra.Command, args []string) error {
					var tArg string
					if len(args) > 0 {
						tArg = args[0]
					}
					target, err := app.ResolveTarget(tArg)
					if err != nil {
						return err
					}
					rp, err := repo.Open(target.Owner, target.Repo)
					if err != nil {
						return err
					}
					txPath := filepath.Join(rp.Dir, ".git", "AGIT_MERGE_TX")
					_, statErr := os.Stat(txPath)
					hasTx := statErr == nil
					aborted := false
					if hasTx && abortTx {
						if err := repo.AbortMergeTx(rp.Dir); err != nil {
							return err
						}
						aborted = true
					}
					return app.EmitResult("repair merges", map[string]any{
						"owner":      target.Owner,
						"repo":       target.Repo,
						"pending_tx": hasTx,
						"aborted":    aborted,
					}, func() error {
						if !hasTx {
							fmt.Fprintf(app.Out, "No incomplete merge transactions in %s/%s.\n", target.Owner, target.Repo)
							return nil
						}
						if aborted {
							fmt.Fprintf(app.Out, "Aborted incomplete merge transaction in %s/%s.\n", target.Owner, target.Repo)
							return nil
						}
						fmt.Fprintf(app.Out, "Found pending merge transaction in %s/%s (pass --abort to clean up).\n", target.Owner, target.Repo)
						return nil
					})
				},
			}
			mergesCmd.Flags().BoolVar(&abortTx, "abort", false, "abort incomplete merge transaction")
			repairCmd.AddCommand(mergesCmd)
		}
	}
}

func newMemoryDistillCmd(app *App, use, cmdName string) *cobra.Command {
	var distillKey, distillMsg string
	var takeMine bool
	cmd := &cobra.Command{
		Use:   use,
		Short: "Distill session knowledge into repository memory files",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var tArg string
			if len(args) > 0 {
				tArg = args[0]
			}
			target, err := app.ResolveTarget(tArg)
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
			key := strings.TrimSpace(distillKey)
			if key == "" {
				key = target.Branch
			}
			msg := strings.TrimSpace(distillMsg)
			if msg == "" {
				msg = fmt.Sprintf("distill memory %s from %s", key, target.Branch)
			}
			hash, err := rp.MemoryDistill(cmd.Context(), key, sess, msg)
			if err != nil {
				return err
			}
			return app.EmitResult(cmdName, map[string]any{
				"owner":     target.Owner,
				"repo":      target.Repo,
				"branch":    target.Branch,
				"key":       key,
				"take_mine": takeMine,
				"commit":    hash,
			}, func() error {
				fmt.Fprintf(app.Out, "Distilled memory %q from %s/%s@%s [%s]\n", key, target.Owner, target.Repo, target.Branch, shortHash(hash))
				return nil
			})
		},
	}
	cmd.Flags().StringVar(&distillKey, "key", "", "memory key name (default: branch name)")
	cmd.Flags().BoolVar(&takeMine, "take-mine", false, "prefer local session memory on conflicts")
	cmd.Flags().StringVarP(&distillMsg, "message", "m", "", "commit message")
	return cmd
}
