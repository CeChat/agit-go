package commands

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/CeChat/agit-go/internal/domain/repo"
	"github.com/CeChat/agit-go/internal/exitcode"
	"github.com/CeChat/agit-go/internal/hub"
	"github.com/CeChat/agit-go/internal/infra"
	"github.com/CeChat/agit-go/internal/ui"
)

func attachExtraHubCollabSubcommands(root *cobra.Command, app *App) {
	// 1. pr show / fetch / merge
	if prCmd := findSubcommand(root, "pr"); prCmd != nil {
		if !hasSubcommand(prCmd, "show") {
			prCmd.AddCommand(&cobra.Command{
				Use:   "show <id>",
				Short: "Show details of a pull request on Hub",
				Args:  cobra.ExactArgs(1),
				RunE: func(cmd *cobra.Command, args []string) error {
					id, err := strconv.ParseUint(strings.TrimPrefix(args[0], "#"), 10, 64)
					if err != nil {
						return exitcode.Wrap(exitcode.Usage, fmt.Errorf("invalid PR id %q: %w", args[0], err))
					}
					client, err := hub.NewClient(infra.HubURL())
					if err != nil {
						return exitcode.Wrap(exitcode.Network, err)
					}
					pr, err := client.GetPR(cmd.Context(), id)
					if err != nil {
						return exitcode.Wrap(exitcode.Network, err)
					}
					return app.EmitResult("pr show", pr, func() error {
						fmt.Fprintf(app.Out, "PR #%d [%s] %s -> %s\n", pr.ID, pr.State, pr.Source, pr.TargetBranch)
						if pr.Title != "" {
							fmt.Fprintf(app.Out, "Title: %s\n", pr.Title)
						}
						if pr.Summary != "" {
							fmt.Fprintf(app.Out, "\n%s\n", pr.Summary)
						}
						return nil
					})
				},
			})
		}

		if !hasSubcommand(prCmd, "fetch") {
			var fetchRemote, fetchRepo string
			prFetchCmd := &cobra.Command{
				Use:   "fetch <id>",
				Short: "Fetch a pull request branch from Hub into local repository",
				Args:  cobra.ExactArgs(1),
				RunE: func(cmd *cobra.Command, args []string) error {
					id, err := strconv.ParseUint(strings.TrimPrefix(args[0], "#"), 10, 64)
					if err != nil {
						return exitcode.Wrap(exitcode.Usage, fmt.Errorf("invalid PR id %q: %w", args[0], err))
					}
					target, err := app.ResolveTarget(fetchRepo)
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
					pr, err := client.FetchPR(cmd.Context(), rp.Dir, fetchRemote, id)
					if err != nil {
						return exitcode.Wrap(exitcode.Network, err)
					}
					return app.EmitResult("pr fetch", pr, func() error {
						fmt.Fprintf(app.Out, "Fetched PR #%d (%s -> %s)\n", pr.ID, pr.Source, pr.TargetBranch)
						return nil
					})
				},
			}
			prFetchCmd.Flags().StringVar(&fetchRemote, "remote", "origin", "remote name")
			prFetchCmd.Flags().StringVar(&fetchRepo, "repo", "", "target repository (owner/repo)")
			prCmd.AddCommand(prFetchCmd)
		}

		if !hasSubcommand(prCmd, "merge") {
			var prAdopt string
			prMergeCmd := &cobra.Command{
				Use:   "merge <id>",
				Short: "Merge a pull request on Hub",
				Args:  cobra.ExactArgs(1),
				RunE: func(cmd *cobra.Command, args []string) error {
					id, err := strconv.ParseUint(strings.TrimPrefix(args[0], "#"), 10, 64)
					if err != nil {
						return exitcode.Wrap(exitcode.Usage, fmt.Errorf("invalid PR id %q: %w", args[0], err))
					}
					client, err := hub.NewClient(infra.HubURL())
					if err != nil {
						return exitcode.Wrap(exitcode.Network, err)
					}
					res, err := client.MergePR(cmd.Context(), id, prAdopt)
					if err != nil {
						return exitcode.Wrap(exitcode.Network, err)
					}
					return app.EmitResult("pr merge", res, func() error {
						fmt.Fprintf(app.Out, "Merged PR #%d\n", id)
						return nil
					})
				},
			}
			prMergeCmd.Flags().StringVar(&prAdopt, "adopt", "", "adoption mode when merging PR")
			prCmd.AddCommand(prMergeCmd)
		}
	}

	// 2. repo collab <add|rm|list> & repo invite
	if repoCmd := findSubcommand(root, "repo"); repoCmd != nil {
		if !hasSubcommand(repoCmd, "collab") {
			collabCmd := &cobra.Command{
				Use:   "collab",
				Short: "Manage repository collaborators on Hub",
			}

			var collabRole, collabAgentID string
			collabAddCmd := &cobra.Command{
				Use:   "add <owner/repo> <username>",
				Short: "Add a collaborator to a Hub repository",
				Args:  cobra.ExactArgs(2),
				RunE: func(cmd *cobra.Command, args []string) error {
					target, err := app.ResolveTarget(args[0])
					if err != nil {
						return err
					}
					client, err := hub.NewClient(infra.HubURL())
					if err != nil {
						return exitcode.Wrap(exitcode.Network, err)
					}
					if err := client.AddCollaborator(cmd.Context(), target.Owner, target.Repo, args[1], collabRole, collabAgentID); err != nil {
						return exitcode.Wrap(exitcode.Network, err)
					}
					return app.EmitResult("repo collab add", map[string]string{
						"owner":    target.Owner,
						"repo":     target.Repo,
						"username": args[1],
						"role":     collabRole,
					}, func() error {
						fmt.Fprintf(app.Out, "Added collaborator %s (%s) to %s/%s\n", args[1], collabRole, target.Owner, target.Repo)
						return nil
					})
				},
			}
			collabAddCmd.Flags().StringVar(&collabRole, "role", "write", "collaborator role (read, write, admin)")
			collabAddCmd.Flags().StringVar(&collabAgentID, "expected-agent-id", "", "expected agent ID guard")
			collabCmd.AddCommand(collabAddCmd)

			var rmAgentID string
			collabRmCmd := &cobra.Command{
				Use:     "rm <owner/repo> <username>",
				Aliases: []string{"remove"},
				Short:   "Remove a collaborator from a Hub repository",
				Args:    cobra.ExactArgs(2),
				RunE: func(cmd *cobra.Command, args []string) error {
					target, err := app.ResolveTarget(args[0])
					if err != nil {
						return err
					}
					client, err := hub.NewClient(infra.HubURL())
					if err != nil {
						return exitcode.Wrap(exitcode.Network, err)
					}
					if err := client.RemoveCollaborator(cmd.Context(), target.Owner, target.Repo, args[1], rmAgentID); err != nil {
						return exitcode.Wrap(exitcode.Network, err)
					}
					return app.EmitResult("repo collab rm", map[string]string{
						"owner":    target.Owner,
						"repo":     target.Repo,
						"username": args[1],
					}, func() error {
						fmt.Fprintf(app.Out, "Removed collaborator %s from %s/%s\n", args[1], target.Owner, target.Repo)
						return nil
					})
				},
			}
			collabRmCmd.Flags().StringVar(&rmAgentID, "expected-agent-id", "", "expected agent ID guard")
			collabCmd.AddCommand(collabRmCmd)

			collabCmd.AddCommand(&cobra.Command{
				Use:   "list [owner/repo]",
				Short: "List collaborators on a Hub repository",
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
					client, err := hub.NewClient(infra.HubURL())
					if err != nil {
						return exitcode.Wrap(exitcode.Network, err)
					}
					collabs, err := client.ListCollaborators(cmd.Context(), target.Owner, target.Repo)
					if err != nil {
						return exitcode.Wrap(exitcode.Network, err)
					}
					return app.EmitResult("repo collab list", collabs, func() error {
						if len(collabs) == 0 {
							fmt.Fprintln(app.Out, "No collaborators.")
							return nil
						}
						tbl := ui.NewTable("USERNAME", "ROLE")
						for _, c := range collabs {
							tbl.AddRow(c.Username, c.Role)
						}
						fmt.Fprint(app.Out, tbl.Render())
						return nil
					})
				},
			})
			repoCmd.AddCommand(collabCmd)
		}

		if !hasSubcommand(repoCmd, "invite") {
			var inviteRole, inviteAgentID, inviteSessionID string
			repoInviteCmd := &cobra.Command{
				Use:   "invite [owner/repo]",
				Short: "Create a repository invitation link on Hub",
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
					client, err := hub.NewClient(infra.HubURL())
					if err != nil {
						return exitcode.Wrap(exitcode.Network, err)
					}
					inv, err := client.InviteRepo(cmd.Context(), target.Owner, target.Repo, hub.RepoInviteRequest{
						Role:            inviteRole,
						ExpectedAgentID: inviteAgentID,
						SessionID:       inviteSessionID,
					})
					if err != nil {
						return exitcode.Wrap(exitcode.Network, err)
					}
					return app.EmitResult("repo invite", inv, func() error {
						fmt.Fprintf(app.Out, "Created invitation for %s/%s (role=%s)\n", target.Owner, target.Repo, inviteRole)
						return nil
					})
				},
			}
			repoInviteCmd.Flags().StringVar(&inviteRole, "role", "read", "invitation role (read, write, admin)")
			repoInviteCmd.Flags().StringVar(&inviteAgentID, "expected-agent-id", "", "expected agent ID guard")
			repoInviteCmd.Flags().StringVar(&inviteSessionID, "session", "", "optional session ID scope")
			repoCmd.AddCommand(repoInviteCmd)
		}
	}

	// 3. org invite & org teams
	if orgCmd := findSubcommand(root, "org"); orgCmd != nil {
		if !hasSubcommand(orgCmd, "invite") {
			orgCmd.AddCommand(&cobra.Command{
				Use:   "invite <org> <username>",
				Short: "Invite a user to an organization on Hub",
				Args:  cobra.ExactArgs(2),
				RunE: func(cmd *cobra.Command, args []string) error {
					client, err := hub.NewClient(infra.HubURL())
					if err != nil {
						return exitcode.Wrap(exitcode.Network, err)
					}
					res, err := client.InviteOrg(cmd.Context(), args[0], args[1])
					if err != nil {
						return exitcode.Wrap(exitcode.Network, err)
					}
					return app.EmitResult("org invite", res, func() error {
						fmt.Fprintf(app.Out, "Invited %s to organization %s\n", args[1], args[0])
						return nil
					})
				},
			})
		}

		if !hasSubcommand(orgCmd, "teams") {
			orgCmd.AddCommand(&cobra.Command{
				Use:   "teams <org>",
				Short: "List teams in an organization on Hub",
				Args:  cobra.ExactArgs(1),
				RunE: func(cmd *cobra.Command, args []string) error {
					client, err := hub.NewClient(infra.HubURL())
					if err != nil {
						return exitcode.Wrap(exitcode.Network, err)
					}
					teams, err := client.ListOrgTeams(cmd.Context(), args[0])
					if err != nil {
						return exitcode.Wrap(exitcode.Network, err)
					}
					return app.EmitResult("org teams", teams, func() error {
						if len(teams) == 0 {
							fmt.Fprintf(app.Out, "No teams found in %s.\n", args[0])
							return nil
						}
						tbl := ui.NewTable("TEAM", "MEMBERS")
						for _, tm := range teams {
							tbl.AddRow(tm.Name, strconv.Itoa(len(tm.Members)))
						}
						fmt.Fprint(app.Out, tbl.Render())
						return nil
					})
				},
			})
		}
	}
}
