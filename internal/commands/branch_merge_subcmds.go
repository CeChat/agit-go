package commands

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/CeChat/agit-go/internal/domain/privacy"
	"github.com/CeChat/agit-go/internal/domain/repo"
	"github.com/CeChat/agit-go/internal/domain/secrets"
	"github.com/CeChat/agit-go/internal/exitcode"
)

func attachBranchSubcommands(branchCmd *cobra.Command, app *App) {
	// branch rename <old> <new> [owner/repo]
	branchCmd.AddCommand(&cobra.Command{
		Use:   "rename <old-branch> <new-branch> [owner/repo]",
		Short: "Rename a session branch",
		Args:  cobra.RangeArgs(2, 3),
		RunE: func(cmd *cobra.Command, args []string) error {
			var tArg string
			if len(args) == 3 {
				tArg = args[2]
			}
			target, err := app.ResolveTarget(tArg)
			if err != nil {
				return err
			}
			rp, err := repo.Open(target.Owner, target.Repo)
			if err != nil {
				return err
			}
			oldBr, newBr := args[0], args[1]
			cur, _ := rp.CurrentBranch(cmd.Context())
			if err := rp.CreateBranch(cmd.Context(), newBr, oldBr, cur == oldBr); err != nil {
				return err
			}
			if err := rp.DeleteBranch(cmd.Context(), oldBr, true); err != nil {
				return err
			}
			return app.EmitResult("branch rename", map[string]string{
				"owner": target.Owner,
				"repo":  target.Repo,
				"old":   oldBr,
				"new":   newBr,
			}, func() error {
				fmt.Fprintf(app.Out, "Renamed branch %s -> %s in %s/%s\n", oldBr, newBr, target.Owner, target.Repo)
				return nil
			})
		},
	})

	// branch seal [owner/repo@branch]
	branchCmd.AddCommand(&cobra.Command{
		Use:   "seal [owner/repo@branch]",
		Short: "Seal a session branch with an immutable tag",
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
			tagName := "sealed/" + target.Branch
			if err := rp.CreateTag(cmd.Context(), tagName, target.Branch, "sealed session branch"); err != nil {
				return err
			}
			return app.EmitResult("branch seal", map[string]string{
				"owner":  target.Owner,
				"repo":   target.Repo,
				"branch": target.Branch,
				"tag":    tagName,
			}, func() error {
				fmt.Fprintf(app.Out, "Sealed %s/%s@%s (tag %s)\n", target.Owner, target.Repo, target.Branch, tagName)
				return nil
			})
		},
	})

	// branch confirm [owner/repo@branch]
	branchCmd.AddCommand(&cobra.Command{
		Use:   "confirm [owner/repo@branch]",
		Short: "Confirm a session branch is clean and ready for publication",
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
			findings := secrets.Default().ScanSession(sess)
			dec := privacy.Evaluate(findings, privacy.ModePublic)
			return app.EmitResult("branch confirm", map[string]any{
				"owner":     target.Owner,
				"repo":      target.Repo,
				"branch":    target.Branch,
				"confirmed": len(findings) == 0,
				"findings":  len(findings),
				"decision":  dec,
			}, func() error {
				fmt.Fprintf(app.Out, "Branch %s/%s@%s confirmed=%v (%d secret findings)\n",
					target.Owner, target.Repo, target.Branch, len(findings) == 0, len(findings))
				return nil
			})
		},
	})

	// branch unhold [owner/repo@branch]
	branchCmd.AddCommand(&cobra.Command{
		Use:   "unhold [owner/repo@branch]",
		Short: "Release any pending merge hold on a branch",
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
			_ = repo.AbortMergeTx(rp.Dir)
			return app.EmitResult("branch unhold", map[string]any{
				"owner":  target.Owner,
				"repo":   target.Repo,
				"branch": target.Branch,
				"unheld": true,
			}, func() error {
				fmt.Fprintf(app.Out, "Released hold on %s/%s@%s\n", target.Owner, target.Repo, target.Branch)
				return nil
			})
		},
	})
}

func attachMergeSubcommands(mergeCmd *cobra.Command, app *App) {
	// merge pick <commit-ref> [owner/repo@target]
	mergeCmd.AddCommand(&cobra.Command{
		Use:   "pick <commit-ref> [owner/repo@target]",
		Short: "Pick a commit or turn into the target branch",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			var tArg string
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
			if err := rp.Checkout(cmd.Context(), target.Branch); err != nil {
				return err
			}
			hash, err := rp.CherryPick(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			return app.EmitResult("merge pick", map[string]string{
				"commit": hash,
				"target": target.Branch,
			}, func() error {
				fmt.Fprintf(app.Out, "Picked %s -> %s\n", args[0], shortHash(hash))
				return nil
			})
		},
	})

	// merge drop <commit-ref> [owner/repo@target]
	mergeCmd.AddCommand(&cobra.Command{
		Use:   "drop <commit-ref> [owner/repo@target]",
		Short: "Drop (revert) a commit from the target branch",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			var tArg string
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
			if err := rp.Checkout(cmd.Context(), target.Branch); err != nil {
				return err
			}
			hash, err := rp.Revert(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			return app.EmitResult("merge drop", map[string]string{
				"commit": hash,
				"target": target.Branch,
			}, func() error {
				fmt.Fprintf(app.Out, "Dropped %s -> %s\n", args[0], shortHash(hash))
				return nil
			})
		},
	})

	// merge summary <source-branch> [owner/repo@target]
	mergeCmd.AddCommand(&cobra.Command{
		Use:   "summary <source-branch> [owner/repo@target]",
		Short: "Summarize turn and file differences before merging",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			sourceBranch := strings.TrimSpace(args[0])
			if sourceBranch == "" {
				return exitcode.Wrap(exitcode.Usage, fmt.Errorf("source branch is required"))
			}
			var tArg string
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
			bd, err := rp.DiffBranches(cmd.Context(), target.Branch, sourceBranch)
			if err != nil {
				return err
			}
			payload := map[string]any{
				"source":        sourceBranch,
				"target":        target.Branch,
				"common_prefix": bd.TurnDiff.CommonPrefix,
				"added_turns":   len(bd.TurnDiff.Added),
				"removed_turns": len(bd.TurnDiff.Removed),
				"identical":     bd.TurnDiff.Identical,
				"git_stat":      bd.GitStat,
			}
			return app.EmitResult("merge summary", payload, func() error {
				fmt.Fprintf(app.Out, "Merge summary (%s -> %s): +%d/-%d turns (identical=%v)\n",
					sourceBranch, target.Branch, len(bd.TurnDiff.Added), len(bd.TurnDiff.Removed), bd.TurnDiff.Identical)
				if bd.GitStat != "" {
					fmt.Fprintln(app.Out, bd.GitStat)
				}
				return nil
			})
		},
	})
}
