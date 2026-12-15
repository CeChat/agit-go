package commands

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/CeChat/agit-go/internal/domain/repo"
	"github.com/CeChat/agit-go/internal/exitcode"
	"github.com/CeChat/agit-go/internal/hub"
	"github.com/CeChat/agit-go/internal/infra"
)

func addMergeRemoteCommands(root *cobra.Command, app *App) {
	// merge
	var mergeMsg string
	mergeCmd := &cobra.Command{
		Use:   "merge <source-branch> [owner/repo@target]",
		Short: "Merge a session branch into the target branch",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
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
			if err := rp.Checkout(cmd.Context(), target.Branch); err != nil {
				return err
			}
			hash, err := rp.MergeBranch(cmd.Context(), args[0], mergeMsg)
			if err != nil {
				return err
			}
			return app.EmitResult("merge", map[string]string{
				"source": args[0],
				"target": target.Branch,
				"commit": hash,
			}, func() error {
				fmt.Fprintf(app.Out, "Merged %s into %s/%s@%s [%s]\n", args[0], target.Owner, target.Repo, target.Branch, shortHash(hash))
				return nil
			})
		},
	}
	mergeCmd.Flags().StringVarP(&mergeMsg, "message", "m", "", "merge commit message")
	root.AddCommand(mergeCmd)

	// cherry-pick
	cpCmd := &cobra.Command{
		Use:   "cherry-pick <commit-ref> [owner/repo@target]",
		Short: "Apply a specific commit onto the target branch",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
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
			if err := rp.Checkout(cmd.Context(), target.Branch); err != nil {
				return err
			}
			hash, err := rp.CherryPick(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			return app.EmitResult("cherry-pick", map[string]string{"commit": hash}, func() error {
				fmt.Fprintf(app.Out, "Cherry-picked %s -> %s\n", args[0], shortHash(hash))
				return nil
			})
		},
	}
	root.AddCommand(cpCmd)

	// revert
	revertCmd := &cobra.Command{
		Use:   "revert <commit-ref> [owner/repo@target]",
		Short: "Revert a commit on the target branch",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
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
			if err := rp.Checkout(cmd.Context(), target.Branch); err != nil {
				return err
			}
			hash, err := rp.Revert(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			return app.EmitResult("revert", map[string]string{"commit": hash}, func() error {
				fmt.Fprintf(app.Out, "Reverted %s -> %s\n", args[0], shortHash(hash))
				return nil
			})
		},
	}
	root.AddCommand(revertCmd)

	// push
	var pushRemote string
	pushCmd := &cobra.Command{
		Use:   "push [owner/repo@branch]",
		Short: "Publish a saved session branch to remote Hub",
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
			client, err := hub.NewClient(infra.HubURL())
			if err != nil {
				return exitcode.Wrap(exitcode.Network, err)
			}
			if pushRemote == "origin" {
				if remotes, rerr := rp.Remotes(cmd.Context()); rerr == nil {
					hasOrigin := false
					for _, rm := range remotes {
						if rm.Name == "origin" {
							hasOrigin = true
							break
						}
					}
					if !hasOrigin {
						remoteURL := strings.TrimRight(infra.HubURL(), "/") + "/" + target.Owner + "/" + target.Repo + ".git"
						_ = rp.AddRemote(cmd.Context(), "origin", remoteURL)
					}
				}
			}
			if err := client.Push(cmd.Context(), rp.Dir, pushRemote, target.Branch); err != nil {
				return exitcode.Wrap(exitcode.Network, err)
			}
			return app.EmitResult("push", map[string]string{
				"owner":  target.Owner,
				"repo":   target.Repo,
				"branch": target.Branch,
				"remote": pushRemote,
			}, func() error {
				fmt.Fprintf(app.Out, "Pushed %s/%s@%s to %s\n", target.Owner, target.Repo, target.Branch, pushRemote)
				return nil
			})
		},
	}
	pushCmd.Flags().StringVar(&pushRemote, "remote", "origin", "remote name")
	root.AddCommand(pushCmd)

	// fetch
	var fetchRemote string
	fetchCmd := &cobra.Command{
		Use:   "fetch [owner/repo]",
		Short: "Fetch updates from remote Hub",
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
			client, err := hub.NewClient(infra.HubURL())
			if err != nil {
				return exitcode.Wrap(exitcode.Network, err)
			}
			if err := client.Fetch(cmd.Context(), rp.Dir, fetchRemote); err != nil {
				return exitcode.Wrap(exitcode.Network, err)
			}
			return app.EmitResult("fetch", map[string]string{"owner": target.Owner, "repo": target.Repo, "remote": fetchRemote}, func() error {
				fmt.Fprintf(app.Out, "Fetched %s/%s from %s\n", target.Owner, target.Repo, fetchRemote)
				return nil
			})
		},
	}
	fetchCmd.Flags().StringVar(&fetchRemote, "remote", "origin", "remote name")
	root.AddCommand(fetchCmd)

	// pull
	var pullRemote string
	pullCmd := &cobra.Command{
		Use:   "pull [owner/repo@branch]",
		Short: "Fetch and fast-forward merge updates from remote Hub",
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
			client, err := hub.NewClient(infra.HubURL())
			if err != nil {
				return exitcode.Wrap(exitcode.Network, err)
			}
			if err := client.Fetch(cmd.Context(), rp.Dir, pullRemote); err != nil {
				return exitcode.Wrap(exitcode.Network, err)
			}
			if err := rp.Checkout(cmd.Context(), target.Branch); err != nil {
				return err
			}
			hash, err := rp.MergeBranch(cmd.Context(), fmt.Sprintf("%s/%s", pullRemote, target.Branch), "")
			if err != nil {
				return err
			}
			return app.EmitResult("pull", map[string]string{"commit": hash}, func() error {
				fmt.Fprintf(app.Out, "Pulled %s/%s@%s [%s]\n", target.Owner, target.Repo, target.Branch, shortHash(hash))
				return nil
			})
		},
	}
	pullCmd.Flags().StringVar(&pullRemote, "remote", "origin", "remote name")
	root.AddCommand(pullCmd)
}
