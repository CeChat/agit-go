package commands

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/CeChat/agit-go/internal/domain/privacy"
	"github.com/CeChat/agit-go/internal/domain/repo"
	"github.com/CeChat/agit-go/internal/domain/secrets"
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
	attachMergeSubcommands(mergeCmd, app)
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
	var (
		pushRemote       string
		pushAll          bool
		pushVerify       bool
		pushPrivate      bool
		pushPublic       bool
		pushAllowSecrets bool
		pushAudit        bool
		pushDryRun       bool
		pushShowPreview  bool
	)
	pushCmd := &cobra.Command{
		Use:   "push [owner/repo@branch]",
		Short: "Publish a saved session branch to remote Hub",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if pushPublic && pushPrivate {
				return exitcode.Wrap(exitcode.Usage, fmt.Errorf("--public and --private are mutually exclusive"))
			}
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

			branches := []string{target.Branch}
			if pushAll {
				if allBr, berr := rp.Branches(cmd.Context()); berr == nil && len(allBr) > 0 {
					branches = allBr
				}
			}

			mode := privacy.ModePrivate
			if pushPublic {
				mode = privacy.ModePublic
			}
			var totalFindings int
			if pushVerify || pushAudit || pushShowPreview || !pushAllowSecrets {
				var custom []string
				if v, verr := privacy.OpenVault(); verr == nil {
					custom, _ = v.Values()
				}
				scanner, serr := secrets.New(secrets.Options{CustomSecrets: custom})
				if serr == nil {
					for _, br := range branches {
						sess, sserr := rp.ShowSession(cmd.Context(), br)
						if sserr != nil || sess == nil {
							continue
						}
						findings := scanner.ScanSession(sess)
						totalFindings += len(findings)
						if (pushVerify || pushAudit) && !pushAllowSecrets && len(findings) > 0 {
							dec := privacy.Evaluate(findings, mode)
							if dec.Action == privacy.ActionBlock {
								return exitcode.Wrap(exitcode.Policy, fmt.Errorf("push blocked on %s: %d secret finding(s) (%s)", br, len(findings), dec.Reason))
							}
						}
					}
				}
			}

			visibility := ""
			if pushPublic {
				visibility = "public"
			} else if pushPrivate {
				visibility = "private"
			}

			if pushDryRun || pushShowPreview {
				return app.EmitResult("push", map[string]any{
					"owner":         target.Owner,
					"repo":          target.Repo,
					"branch":        target.Branch,
					"branches":      branches,
					"remote":        pushRemote,
					"visibility":    visibility,
					"dry_run":       pushDryRun,
					"show_preview":  pushShowPreview,
					"findings":      totalFindings,
					"allow_secrets": pushAllowSecrets,
				}, func() error {
					fmt.Fprintf(app.Out, "[preview] Would push %s/%s (%s) to %s (findings=%d)\n",
						target.Owner, target.Repo, strings.Join(branches, ", "), pushRemote, totalFindings)
					return nil
				})
			}

			client, err := hub.NewClient(infra.HubURL())
			if err != nil {
				return exitcode.Wrap(exitcode.Network, err)
			}
			if visibility != "" {
				_ = client.SetVisibilityExpected(cmd.Context(), target.Owner, target.Repo, visibility, "")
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
			for _, br := range branches {
				if err := client.Push(cmd.Context(), rp.Dir, pushRemote, br); err != nil {
					return exitcode.Wrap(exitcode.Network, err)
				}
			}
			return app.EmitResult("push", map[string]any{
				"owner":      target.Owner,
				"repo":       target.Repo,
				"branch":     target.Branch,
				"branches":   branches,
				"remote":     pushRemote,
				"visibility": visibility,
				"findings":   totalFindings,
			}, func() error {
				fmt.Fprintf(app.Out, "Pushed %s/%s@%s to %s\n", target.Owner, target.Repo, target.Branch, pushRemote)
				return nil
			})
		},
	}
	pushCmd.Flags().StringVar(&pushRemote, "remote", "origin", "remote name")
	pushCmd.Flags().BoolVar(&pushAll, "all", false, "push all local branches")
	pushCmd.Flags().BoolVar(&pushVerify, "verify", false, "run pre-push secret and integrity verification")
	pushCmd.Flags().BoolVar(&pushPrivate, "private", false, "set repository visibility to private")
	pushCmd.Flags().BoolVar(&pushPublic, "public", false, "set repository visibility to public")
	pushCmd.Flags().BoolVar(&pushAllowSecrets, "allow-secrets", false, "allow pushing even when secrets are detected")
	pushCmd.Flags().BoolVar(&pushAudit, "audit", false, "audit session for privacy policy compliance before pushing")
	pushCmd.Flags().BoolVar(&pushDryRun, "dry-run", false, "preview push without uploading")
	pushCmd.Flags().BoolVar(&pushShowPreview, "show-preview", false, "show publication preview before uploading")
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
