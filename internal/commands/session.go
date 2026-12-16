package commands

import (
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/CeChat/agit-go/internal/adapter"
	"github.com/CeChat/agit-go/internal/domain/install"
	"github.com/CeChat/agit-go/internal/domain/repo"
	"github.com/CeChat/agit-go/internal/domain/store"
	"github.com/CeChat/agit-go/internal/exitcode"
	"github.com/CeChat/agit-go/internal/infra"
	"github.com/CeChat/agit-go/internal/ui"
)

func addSessionCommands(root *cobra.Command, app *App) {
	// import
	var importFrom, importTarget, importPath, importMsg string
	var importLinkOnly bool
	importCmd := &cobra.Command{
		Use:   "import [session-id]",
		Short: "Adopt a native runtime session (omp, claude-code, codex, opencode, pi, etc.) and record its first version",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var ad adapter.Adapter
			var err error
			if importFrom != "" {
				ad, err = adapter.Get(importFrom)
				if err != nil {
					return exitcode.Wrap(exitcode.Usage, err)
				}
			}

			var sessionID, nativePath string
			if importPath != "" {
				nativePath = importPath
				if ad == nil {
					return exitcode.Wrap(exitcode.Usage, errors.New("--from <runtime> is required when using --path"))
				}
			} else if len(args) == 1 {
				sessionID = args[0]
				if ad != nil {
					nativePath, err = ad.Locate(sessionID)
					if err != nil {
						return exitcode.Wrap(exitcode.Ref, err)
					}
				} else {
					// Search all registered adapters for sessionID.
					for _, reg := range adapter.All() {
						cand := reg.Create()
						if p, lerr := cand.Locate(sessionID); lerr == nil && p != "" {
							ad = cand
							nativePath = p
							break
						}
					}
					if ad == nil {
						return exitcode.Wrap(exitcode.Ref, fmt.Errorf("session %q not found in any runtime", sessionID))
					}
				}
			} else {
				// Discover sessions across requested runtime or all runtimes.
				var discovered []adapter.SessionRef
				if ad != nil {
					discovered, _ = ad.Discover()
				} else {
					for _, reg := range adapter.All() {
						refsFound, _ := reg.Create().Discover()
						discovered = append(discovered, refsFound...)
					}
				}
				return app.EmitResult("import", map[string]any{"candidates": discovered}, func() error {
					if len(discovered) == 0 {
						fmt.Fprintln(app.Out, "No native sessions discovered.")
						return nil
					}
					tbl := ui.NewTable("RUNTIME", "SESSION ID", "TITLE / PREVIEW", "CWD")
					for _, s := range discovered {
						label := s.Title
						if label == "" {
							label = s.Preview
						}
						tbl.AddRow(s.Runtime, s.ID, label, s.Cwd)
					}
					fmt.Fprint(app.Out, tbl.Render())
					return nil
				})
			}

			raw, err := os.ReadFile(nativePath)
			if err != nil {
				return err
			}
			session, err := ad.Parse(raw)
			if err != nil {
				return fmt.Errorf("parse %s session: %w", ad.ID(), err)
			}
			if sessionID != "" && session.ID == "" {
				session.ID = sessionID
			}

			target, err := app.ResolveTarget(importTarget)
			if err != nil {
				return err
			}
			rp, err := repo.Open(target.Owner, target.Repo)
			if err != nil {
				return err
			}
			if !rp.Exists() {
				if err := rp.Init(cmd.Context(), target.Branch); err != nil {
					return err
				}
			} else {
				branches, _ := rp.Branches(cmd.Context())
				found := false
				for _, b := range branches {
					if b == target.Branch {
						found = true
						break
					}
				}
				if found {
					_ = rp.Checkout(cmd.Context(), target.Branch)
				} else {
					_ = rp.CreateBranch(cmd.Context(), target.Branch, "", true)
				}
			}

			now := time.Now().UTC().Format(time.RFC3339)
			link := store.Link{
				SessionID:  session.ID,
				Runtime:    ad.ID(),
				NativePath: nativePath,
				Cwd:        session.Cwd,
				Owner:      target.Owner,
				Repo:       target.Repo,
				Branch:     target.Branch,
				CreatedAt:  now,
				UpdatedAt:  now,
			}

			var commitRes *repo.CommitResult
			if !importLinkOnly {
				msg := importMsg
				if msg == "" {
					msg = fmt.Sprintf("import %s session %s", ad.ID(), session.ID)
				}
				commitRes, err = rp.CommitSession(cmd.Context(), repo.CommitOptions{
					Session: session,
					Raw:     raw,
					Message: msg,
					Author:  app.DefaultAuthor(),
				})
				if err != nil {
					return err
				}
				link.LastCommit = commitRes.CommitHash
				link.LastTurnHash = commitRes.Meta.HeadTurnHash
			}

			if err := store.Upsert(link); err != nil {
				return err
			}

			return app.EmitResult("import", map[string]any{
				"link":   link,
				"commit": commitRes,
			}, func() error {
				if commitRes != nil {
					fmt.Fprintf(app.Out, "Imported %s (%s) -> %s/%s@%s [%s] (%d turns)\n",
						session.ID, ad.ID(), target.Owner, target.Repo, target.Branch,
						shortHash(commitRes.CommitHash), commitRes.Meta.TurnCount)
				} else {
					fmt.Fprintf(app.Out, "Linked %s (%s) -> %s/%s@%s (link-only)\n",
						session.ID, ad.ID(), target.Owner, target.Repo, target.Branch)
				}
				return nil
			})
		},
	}
	importCmd.Flags().StringVar(&importFrom, "from", "", "source runtime (e.g. omp, claude-code, codex, opencode, pi)")
	importCmd.Flags().StringVar(&importTarget, "onto", "", "target repository/branch (owner/repo@branch)")
	importCmd.Flags().StringVar(&importPath, "path", "", "explicit path to native transcript file")
	importCmd.Flags().StringVarP(&importMsg, "message", "m", "", "commit message")
	importCmd.Flags().BoolVar(&importLinkOnly, "link-only", false, "record link without creating initial commit")
	root.AddCommand(importCmd)

	// commit
	var commitMsg, commitTag, commitSessionID string
	commitCmd := &cobra.Command{
		Use:   "commit [owner/repo@branch]",
		Short: "Save completed turns of an adopted session as a new version",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var link *store.Link
			var err error
			if commitSessionID != "" {
				link, err = store.Get(commitSessionID)
			} else if len(args) == 1 {
				r, rerr := app.ResolveTarget(args[0])
				if rerr != nil {
					return rerr
				}
				links, lerr := store.FindByRepoBranch(r.Owner, r.Repo, r.Branch)
				if lerr != nil {
					return lerr
				}
				if len(links) > 0 {
					link = &links[0]
				}
			} else {
				links, lerr := store.List()
				if lerr != nil {
					return lerr
				}
				if len(links) == 1 {
					link = &links[0]
				} else if len(links) > 1 {
					return exitcode.Wrap(exitcode.Interactive, errors.New("multiple adopted sessions found; pass --session <id> or owner/repo@branch"))
				}
			}
			if err != nil {
				return err
			}
			if link == nil {
				return exitcode.Wrap(exitcode.Precondition, errors.New("no adopted session found to commit; run `agit import` first"))
			}

			ad, err := adapter.Get(link.Runtime)
			if err != nil {
				return err
			}
			raw, err := os.ReadFile(link.NativePath)
			if err != nil {
				return err
			}
			session, err := ad.Parse(raw)
			if err != nil {
				return err
			}
			rp, err := repo.Open(link.Owner, link.Repo)
			if err != nil {
				return err
			}
			if err := rp.Checkout(cmd.Context(), link.Branch); err != nil {
				return err
			}
			msg := commitMsg
			if msg == "" {
				msg = fmt.Sprintf("commit %s (%d turns)", link.SessionID, session.Counts().Prompts)
			}
			res, err := rp.CommitSession(cmd.Context(), repo.CommitOptions{
				Session: session,
				Raw:     raw,
				Message: msg,
				Author:  app.DefaultAuthor(),
				Tag:     commitTag,
			})
			if err != nil {
				return err
			}
			link.LastCommit = res.CommitHash
			link.LastTurnHash = res.Meta.HeadTurnHash
			link.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
			_ = store.Upsert(*link)

			return app.EmitResult("commit", res, func() error {
				fmt.Fprintf(app.Out, "[%s/%s@%s %s] %s (%d turns)\n",
					link.Owner, link.Repo, link.Branch, shortHash(res.CommitHash), msg, res.Meta.TurnCount)
				return nil
			})
		},
	}
	commitCmd.Flags().StringVarP(&commitMsg, "message", "m", "", "commit message")
	commitCmd.Flags().StringVar(&commitTag, "tag", "", "optional tag name to attach")
	commitCmd.Flags().StringVar(&commitSessionID, "session", "", "adopted session ID")
	root.AddCommand(commitCmd)

	// status
	statusCmd := &cobra.Command{
		Use:   "status [owner/repo]",
		Short: "Show adopted sessions and repository status",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			links, err := store.List()
			if err != nil {
				return err
			}
			var targetArg string
			if len(args) > 0 {
				targetArg = args[0]
			}
			var repoStatus *repo.RepoStatus
			if target, terr := app.ResolveTarget(targetArg); terr == nil {
				if rp, rerr := repo.Open(target.Owner, target.Repo); rerr == nil && rp.Exists() {
					repoStatus, _ = rp.Status(cmd.Context())
				}
			}
			return app.EmitResult("status", map[string]any{
				"links":       links,
				"repo_status": repoStatus,
			}, func() error {
				if repoStatus != nil {
					fmt.Fprintf(app.Out, "Repository: branch %s (clean=%v)\n",
						repoStatus.Branch, repoStatus.Clean)
				}
				if len(links) == 0 {
					fmt.Fprintln(app.Out, "No adopted sessions.")
					return nil
				}
				tbl := ui.NewTable("SESSION", "RUNTIME", "TARGET", "LAST COMMIT")
				for _, l := range links {
					tbl.AddRow(l.SessionID, l.Runtime, fmt.Sprintf("%s/%s@%s", l.Owner, l.Repo, l.Branch), shortHash(l.LastCommit))
				}
				fmt.Fprint(app.Out, tbl.Render())
				return nil
			})
		},
	}
	root.AddCommand(statusCmd)

	// branch
	var branchDelete string
	branchCmd := &cobra.Command{
		Use:   "branch [owner/repo] [new-branch]",
		Short: "List, create, or delete branches in an AgentGit repository",
		Args:  cobra.MaximumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			var targetArg, newBranch string
			if len(args) == 1 {
				targetArg = args[0]
			} else if len(args) == 2 {
				targetArg = args[0]
				newBranch = args[1]
			}
			target, err := app.ResolveTarget(targetArg)
			if err != nil {
				return err
			}
			rp, err := repo.Open(target.Owner, target.Repo)
			if err != nil {
				return err
			}
			if branchDelete != "" {
				if err := rp.DeleteBranch(cmd.Context(), branchDelete, true); err != nil {
					return err
				}
				return app.EmitResult("branch", map[string]string{"deleted": branchDelete}, func() error {
					fmt.Fprintf(app.Out, "Deleted branch %s\n", branchDelete)
					return nil
				})
			}
			if newBranch != "" {
				if err := rp.CreateBranch(cmd.Context(), newBranch, target.Branch, true); err != nil {
					return err
				}
				return app.EmitResult("branch", map[string]string{"created": newBranch}, func() error {
					fmt.Fprintf(app.Out, "Created and switched to branch %s\n", newBranch)
					return nil
				})
			}
			branches, err := rp.Branches(cmd.Context())
			if err != nil {
				return err
			}
			cur, _ := rp.CurrentBranch(cmd.Context())
			return app.EmitResult("branch", map[string]any{"current": cur, "branches": branches}, func() error {
				for _, b := range branches {
					prefix := "  "
					if b == cur {
						prefix = "* "
					}
					fmt.Fprintf(app.Out, "%s%s\n", prefix, b)
				}
				return nil
			})
		},
	}
	branchCmd.Flags().StringVarP(&branchDelete, "delete", "d", "", "delete a branch")
	attachBranchSubcommands(branchCmd, app)
	root.AddCommand(branchCmd)

	// tag
	var tagMsg string
	tagCmd := &cobra.Command{
		Use:   "tag [owner/repo@ref] [tag-name]",
		Short: "List or create version tags",
		Args:  cobra.MaximumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			var targetArg, tagName string
			if len(args) >= 1 {
				targetArg = args[0]
			}
			if len(args) == 2 {
				tagName = args[1]
			}
			target, err := app.ResolveTarget(targetArg)
			if err != nil {
				return err
			}
			rp, err := repo.Open(target.Owner, target.Repo)
			if err != nil {
				return err
			}
			if tagName == "" {
				tags, err := rp.Tags(cmd.Context())
				if err != nil {
					return err
				}
				return app.EmitResult("tag", tags, func() error {
					for _, t := range tags {
						fmt.Fprintln(app.Out, t)
					}
					return nil
				})
			}
			if err := rp.CreateTag(cmd.Context(), tagName, target.Branch, tagMsg); err != nil {
				return err
			}
			return app.EmitResult("tag", map[string]string{"tag": tagName, "ref": target.Branch}, func() error {
				fmt.Fprintf(app.Out, "Created tag %s at %s\n", tagName, target.Branch)
				return nil
			})
		},
	}
	tagCmd.Flags().StringVarP(&tagMsg, "message", "m", "", "annotated tag message")
	root.AddCommand(tagCmd)

	// fork
	forkCmd := &cobra.Command{
		Use:   "fork <owner/repo@ref> <new-branch>",
		Short: "Fork a session branch from an existing ref",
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
			if err := rp.ForkBranch(cmd.Context(), target.Branch, args[1]); err != nil {
				return err
			}
			return app.EmitResult("fork", map[string]string{
				"from": target.Branch,
				"to":   args[1],
			}, func() error {
				fmt.Fprintf(app.Out, "Forked %s/%s@%s -> %s\n", target.Owner, target.Repo, target.Branch, args[1])
				return nil
			})
		},
	}
	root.AddCommand(forkCmd)

	// resume & run
	var resumeAs, resumeCwd, resumePrompt string
	resumeCmd := &cobra.Command{
		Use:   "resume <owner/repo@ref>",
		Short: "Install a saved session into a runtime (native or cross-runtime, including omp) and print its launch command",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			target, err := app.ResolveTarget(args[0])
			if err != nil {
				return err
			}
			rp, err := repo.Open(target.Owner, target.Repo)
			if err != nil {
				return err
			}
			m, err := rp.ShowMeta(cmd.Context(), target.Branch)
			if err != nil {
				return err
			}
			sess, err := rp.ShowSession(cmd.Context(), target.Branch)
			if err != nil {
				return err
			}
			raw, _ := rp.ShowRaw(cmd.Context(), target.Branch)

			runtimeTarget := resumeAs
			if runtimeTarget == "" {
				runtimeTarget = m.Runtime
			}
			cwd := resumeCwd
			if cwd == "" {
				cwd = sess.Cwd
			}
			if cwd == "" {
				cwd, _ = os.Getwd()
			}

			installed, err := install.InstallSession(runtimeTarget, sess, raw, m.Runtime, cwd)
			if err != nil {
				return err
			}
			ad, err := adapter.Get(installed.Runtime)
			if err != nil {
				return err
			}
			launchCmd := ad.ResumeCommand(installed.SessionID, installed.Path, cwd, resumePrompt)
			return app.EmitResult("resume", map[string]any{
				"installed": installed,
				"command":   launchCmd,
			}, func() error {
				fmt.Fprintf(app.Out, "Installed into %s: %s\n", installed.Runtime, installed.Path)
				if launchCmd != "" {
					fmt.Fprintf(app.Out, "Resume with:\n  %s\n", launchCmd)
				}
				return nil
			})
		},
	}
	resumeCmd.Flags().StringVar(&resumeAs, "as", "", "target runtime to resume into (e.g. omp, claude-code, codex, pi)")
	resumeCmd.Flags().StringVar(&resumeCwd, "cwd", "", "working directory override")
	resumeCmd.Flags().StringVar(&resumePrompt, "prompt", "", "optional opening prompt")
	root.AddCommand(resumeCmd)

	// new
	var newRuntime string
	newCmd := &cobra.Command{
		Use:   "new [owner/repo@branch]",
		Short: "Prepare a fresh agent session command for a repository",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			rt := newRuntime
			if rt == "" {
				if cfg, err := infra.LoadConfig(); err == nil && cfg.DefaultRuntime != "" {
					rt = cfg.DefaultRuntime
				} else {
					rt = "omp"
				}
			}
			ad, err := adapter.Get(rt)
			if err != nil {
				return exitcode.Wrap(exitcode.Usage, err)
			}
			cwd, _ := os.Getwd()
			startCmd := ad.StartCommand(cwd)
			return app.EmitResult("new", map[string]string{
				"runtime": ad.ID(),
				"cwd":     cwd,
				"command": startCmd,
			}, func() error {
				fmt.Fprintf(app.Out, "Runtime: %s\nStart command: %s\n", ad.Label(), startCmd)
				return nil
			})
		},
	}
	newCmd.Flags().StringVar(&newRuntime, "as", "", "runtime to launch (default: config or omp)")
	root.AddCommand(newCmd)
}

func shortHash(h string) string {
	if len(h) > 8 {
		return h[:8]
	}
	return h
}
