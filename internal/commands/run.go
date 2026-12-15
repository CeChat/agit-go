package commands

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/CeChat/agit-go/internal/adapter"
	"github.com/CeChat/agit-go/internal/domain/install"
	"github.com/CeChat/agit-go/internal/domain/repo"
	"github.com/CeChat/agit-go/internal/domain/workspace"
	"github.com/CeChat/agit-go/internal/exitcode"
	"github.com/CeChat/agit-go/internal/infra"
)

func addRunSwitchCommands(root *cobra.Command, app *App) {
	// run
	var runAs, runBranch, runCwd, runPrompt string
	runCmd := &cobra.Command{
		Use:   "run <owner/repo@ref>",
		Short: "Open a saved session, auto-forking a writable branch if needed, and output the launch command",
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
			if !rp.Exists() {
				return exitcode.Wrap(exitcode.Ref, fmt.Errorf("repository %s/%s not found locally", target.Owner, target.Repo))
			}

			ctx := cmd.Context()
			sourceRev := target.GitRev()

			branches, _ := rp.Branches(ctx)
			branchSet := make(map[string]bool, len(branches))
			for _, b := range branches {
				branchSet[b] = true
			}

			tags, _ := rp.Tags(ctx)
			tagSet := make(map[string]bool, len(tags))
			for _, t := range tags {
				tagSet[t] = true
			}

			isHistoricalOrTag := target.Ancestor > 0 || tagSet[target.Branch] || !branchSet[target.Branch]
			activeBranch := target.Branch
			forked := false

			if runBranch != "" || isHistoricalOrTag {
				forkName := strings.TrimSpace(runBranch)
				if forkName == "" {
					forkName = makeAutoForkBranch(sourceRev, branchSet)
				}
				if err := rp.ForkBranch(ctx, sourceRev, forkName); err != nil {
					return fmt.Errorf("fork branch %q from %q: %w", forkName, sourceRev, err)
				}
				activeBranch = forkName
				forked = true
			}

			m, err := rp.ShowMeta(ctx, activeBranch)
			if err != nil {
				return err
			}
			sess, err := rp.ShowSession(ctx, activeBranch)
			if err != nil {
				return err
			}
			raw, _ := rp.ShowRaw(ctx, activeBranch)

			runtimeTarget := strings.TrimSpace(runAs)
			if runtimeTarget == "" {
				runtimeTarget = strings.TrimSpace(m.Runtime)
			}
			if runtimeTarget == "" {
				runtimeTarget = strings.TrimSpace(sess.Runtime)
			}
			if runtimeTarget == "" {
				if cfg, cerr := infra.LoadConfig(); cerr == nil && strings.TrimSpace(cfg.DefaultRuntime) != "" {
					runtimeTarget = strings.TrimSpace(cfg.DefaultRuntime)
				} else {
					runtimeTarget = "omp"
				}
			}

			cwd := strings.TrimSpace(runCwd)
			if cwd == "" {
				cwd = strings.TrimSpace(sess.Cwd)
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
			launchCmd := ad.ResumeCommand(installed.SessionID, installed.Path, cwd, runPrompt)

			return app.EmitResult("run", map[string]any{
				"owner":      target.Owner,
				"repo":       target.Repo,
				"source_ref": sourceRev,
				"branch":     activeBranch,
				"forked":     forked,
				"installed":  installed,
				"command":    launchCmd,
			}, func() error {
				if forked {
					fmt.Fprintf(app.Out, "Forked %s/%s@%s -> %s\n", target.Owner, target.Repo, sourceRev, activeBranch)
				}
				fmt.Fprintf(app.Out, "Installed into %s: %s\n", installed.Runtime, installed.Path)
				if launchCmd != "" {
					fmt.Fprintf(app.Out, "Launch with:\n  %s\n", launchCmd)
				}
				return nil
			})
		},
	}
	runCmd.Flags().StringVar(&runAs, "as", "", "target runtime (default: saved runtime or omp)")
	runCmd.Flags().StringVar(&runBranch, "branch", "", "fork a new writable branch with this name")
	runCmd.Flags().StringVar(&runCwd, "cwd", "", "working directory override")
	runCmd.Flags().StringVar(&runPrompt, "prompt", "", "optional opening prompt")
	root.AddCommand(runCmd)

	// switch
	var switchCreate bool
	switchCmd := &cobra.Command{
		Use:   "switch <branch> [owner/repo]",
		Short: "Check out a branch in an AgentGit repository and update the workspace pinned branch",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			branch := strings.TrimSpace(args[0])
			if branch == "" {
				return exitcode.Wrap(exitcode.Usage, errors.New("branch name is required"))
			}

			var targetArg string
			if len(args) == 2 {
				targetArg = args[1]
			}
			target, err := app.ResolveTarget(targetArg)
			if err != nil {
				return err
			}

			rp, err := repo.Open(target.Owner, target.Repo)
			if err != nil {
				return err
			}
			if !rp.Exists() {
				return exitcode.Wrap(exitcode.Ref, fmt.Errorf("repository %s/%s not found locally", target.Owner, target.Repo))
			}

			ctx := cmd.Context()
			if switchCreate {
				if err := rp.CreateBranch(ctx, branch, "", true); err != nil {
					return err
				}
			} else {
				if err := rp.Checkout(ctx, branch); err != nil {
					return exitcode.Wrap(exitcode.Ref, err)
				}
			}

			workspaceUpdated := false
			if cwd, cerr := os.Getwd(); cerr == nil {
				if b, berr := workspace.Resolve(cwd); berr == nil && b != nil && b.Owner == target.Owner && b.Repo == target.Repo {
					b.PinnedBranch = branch
					if uerr := workspace.Bind(*b); uerr == nil {
						workspaceUpdated = true
					}
				}
			}

			return app.EmitResult("switch", map[string]any{
				"owner":             target.Owner,
				"repo":              target.Repo,
				"branch":            branch,
				"workspace_updated": workspaceUpdated,
			}, func() error {
				fmt.Fprintf(app.Out, "Switched %s/%s to branch %s\n", target.Owner, target.Repo, branch)
				if workspaceUpdated {
					fmt.Fprintf(app.Out, "Updated workspace pinned branch to %s\n", branch)
				}
				return nil
			})
		},
	}
	switchCmd.Flags().BoolVarP(&switchCreate, "create", "c", false, "create the branch if it does not exist")
	root.AddCommand(switchCmd)
}

func makeAutoForkBranch(sourceRev string, existing map[string]bool) string {
	var b strings.Builder
	for _, r := range sourceRev {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	sanitized := strings.Trim(b.String(), "-")
	if sanitized == "" {
		sanitized = "ref"
	}
	base := "run-" + sanitized
	if !existing[base] {
		return base
	}
	candidate := fmt.Sprintf("%s-%s", base, time.Now().UTC().Format("20060102-150405"))
	for i := 2; existing[candidate]; i++ {
		candidate = fmt.Sprintf("%s-%d", base, i)
	}
	return candidate
}
