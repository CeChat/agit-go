package commands

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/CeChat/agit-go/internal/domain/refs"
	"github.com/CeChat/agit-go/internal/domain/repo"
	"github.com/CeChat/agit-go/internal/exitcode"
	"github.com/CeChat/agit-go/internal/hub"
	"github.com/CeChat/agit-go/internal/infra"
	"github.com/CeChat/agit-go/internal/rc"
	"github.com/CeChat/agit-go/internal/ui"
)

type orgSummary struct {
	Org       string   `json:"org"`
	RepoCount int      `json:"repo_count"`
	Repos     []string `json:"repos"`
	Source    string   `json:"source"`
}

type prBranchEntry struct {
	Branch       string `json:"branch"`
	Base         string `json:"base"`
	CommonPrefix int    `json:"common_prefix"`
	AddedTurns   int    `json:"added_turns"`
	RemovedTurns int    `json:"removed_turns"`
	LatestCommit string `json:"latest_commit,omitempty"`
	Title        string `json:"title,omitempty"`
}

type prSummary struct {
	Owner             string   `json:"owner"`
	Repo              string   `json:"repo"`
	SourceBranch      string   `json:"source_branch"`
	TargetBranch      string   `json:"target_branch"`
	Title             string   `json:"title"`
	Body              string   `json:"body,omitempty"`
	DryRun            bool     `json:"dry_run"`
	Runtime           string   `json:"runtime,omitempty"`
	SessionID         string   `json:"session_id,omitempty"`
	Author            string   `json:"author,omitempty"`
	CommonPrefixTurns int      `json:"common_prefix_turns"`
	AddedTurns        int      `json:"added_turns"`
	RemovedTurns      int      `json:"removed_turns"`
	Identical         bool     `json:"identical"`
	GitStat           string   `json:"git_stat,omitempty"`
	AddedPrompts      []string `json:"added_prompts,omitempty"`
	Markdown          string   `json:"markdown"`
}

// addHubCollabCommands registers Hub collaboration commands (org, pr) and extends
// existing repo, worktree, and rc command groups with missing subcommands.
func addHubCollabCommands(root *cobra.Command, app *App) {
	// org command group
	orgCmd := &cobra.Command{
		Use:   "org",
		Short: "Inspect organizations and their AgentGit repositories",
	}

	var orgListRemote bool
	orgListCmd := &cobra.Command{
		Use:   "list",
		Short: "List organizations/owners with local or Hub repositories",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			summaries, err := collectOrgSummaries(cmd.Context(), orgListRemote)
			if err != nil {
				return err
			}
			return app.EmitResult("org list", summaries, func() error {
				if len(summaries) == 0 {
					fmt.Fprintln(app.Out, "No organizations found.")
					return nil
				}
				tbl := ui.NewTable("ORG", "REPOS", "NAMES")
				for _, s := range summaries {
					tbl.AddRow(s.Org, fmt.Sprintf("%d", s.RepoCount), strings.Join(s.Repos, ", "))
				}
				fmt.Fprint(app.Out, tbl.Render())
				return nil
			})
		},
	}
	orgListCmd.Flags().BoolVar(&orgListRemote, "remote", false, "query repositories from Hub instead of local storage")
	orgCmd.AddCommand(orgListCmd)

	var orgReposRemote bool
	orgReposCmd := &cobra.Command{
		Use:   "repos <org>",
		Short: "List repositories belonging to an organization or owner",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			org := strings.TrimSpace(args[0])
			if org == "" {
				return exitcode.Wrap(exitcode.Usage, errors.New("organization name is required"))
			}
			if err := infra.ValidatePathSegment(org); err != nil {
				return exitcode.Wrap(exitcode.Usage, fmt.Errorf("invalid organization name %q: %w", org, err))
			}
			if orgReposRemote {
				client, err := hub.NewClient(infra.HubURL())
				if err != nil {
					return exitcode.Wrap(exitcode.Network, err)
				}
				repos, err := client.ListRepos(cmd.Context(), org)
				if err != nil {
					return exitcode.Wrap(exitcode.Network, err)
				}
				return app.EmitResult("org repos", repos, func() error {
					if len(repos) == 0 {
						fmt.Fprintf(app.Out, "No remote repositories found for %s.\n", org)
						return nil
					}
					tbl := ui.NewTable("REPO", "VISIBILITY", "DEFAULT BRANCH", "DESCRIPTION")
					for _, rp := range repos {
						tbl.AddRow(rp.Owner+"/"+rp.Name, rp.Visibility, rp.DefaultBranch, rp.Description)
					}
					fmt.Fprint(app.Out, tbl.Render())
					return nil
				})
			}

			reposDir, err := infra.ReposDir()
			if err != nil {
				return err
			}
			orgDir := filepath.Join(reposDir, org)
			entries, err := os.ReadDir(orgDir)
			if err != nil {
				if os.IsNotExist(err) {
					return app.EmitResult("org repos", []map[string]any{}, func() error {
						fmt.Fprintf(app.Out, "No local repositories found for %s.\n", org)
						return nil
					})
				}
				return err
			}

			items := make([]map[string]any, 0, len(entries))
			for _, e := range entries {
				if !e.IsDir() {
					continue
				}
				p := filepath.Join(orgDir, e.Name())
				rp := repo.OpenAt(org, e.Name(), p)
				branches, _ := rp.Branches(cmd.Context())
				curBranch, _ := rp.CurrentBranch(cmd.Context())
				items = append(items, map[string]any{
					"owner":          org,
					"repo":           e.Name(),
					"path":           p,
					"current_branch": curBranch,
					"branches":       branches,
				})
			}
			return app.EmitResult("org repos", items, func() error {
				if len(items) == 0 {
					fmt.Fprintf(app.Out, "No local repositories found for %s.\n", org)
					return nil
				}
				tbl := ui.NewTable("REPO", "BRANCH", "PATH")
				for _, it := range items {
					tbl.AddRow(fmt.Sprintf("%s/%s", it["owner"], it["repo"]), fmt.Sprintf("%s", it["current_branch"]), fmt.Sprintf("%s", it["path"]))
				}
				fmt.Fprint(app.Out, tbl.Render())
				return nil
			})
		},
	}
	orgReposCmd.Flags().BoolVar(&orgReposRemote, "remote", false, "query repositories from Hub instead of local storage")
	orgCmd.AddCommand(orgReposCmd)
	root.AddCommand(orgCmd)

	// pr command group
	prCmd := &cobra.Command{
		Use:   "pr",
		Short: "Prepare and inspect session pull requests / merge summaries",
	}

	prListCmd := &cobra.Command{
		Use:   "list [owner/repo]",
		Short: "List session branches ready to merge into the base branch",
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
			if !rp.Exists() {
				return exitcode.Wrap(exitcode.Ref, fmt.Errorf("repository %s/%s not found locally", target.Owner, target.Repo))
			}
			branches, err := rp.Branches(cmd.Context())
			if err != nil {
				return err
			}

			baseBranch := target.Branch
			if baseBranch == "" {
				baseBranch = "main"
			}

			entries := make([]prBranchEntry, 0)
			for _, br := range branches {
				if br == baseBranch {
					continue
				}
				entry := prBranchEntry{
					Branch: br,
					Base:   baseBranch,
				}
				if bd, derr := rp.DiffBranches(cmd.Context(), baseBranch, br); derr == nil && bd != nil {
					entry.CommonPrefix = bd.TurnDiff.CommonPrefix
					entry.AddedTurns = len(bd.TurnDiff.Added)
					entry.RemovedTurns = len(bd.TurnDiff.Removed)
				}
				if commits, lerr := rp.Log(cmd.Context(), br, 1); lerr == nil && len(commits) > 0 {
					entry.LatestCommit = commits[0].ShortHash
					entry.Title = commits[0].Subject
				}
				if m, merr := rp.ShowMeta(cmd.Context(), br); merr == nil && m != nil && m.Title != "" {
					entry.Title = m.Title
				}
				entries = append(entries, entry)
			}

			return app.EmitResult("pr list", entries, func() error {
				if len(entries) == 0 {
					fmt.Fprintf(app.Out, "No open session branches to merge into %s/%s@%s.\n", target.Owner, target.Repo, baseBranch)
					return nil
				}
				tbl := ui.NewTable("BRANCH", "BASE", "TURNS (+/-)", "COMMIT", "TITLE")
				for _, e := range entries {
					tbl.AddRow(e.Branch, e.Base, fmt.Sprintf("+%d/-%d", e.AddedTurns, e.RemovedTurns), e.LatestCommit, e.Title)
				}
				fmt.Fprint(app.Out, tbl.Render())
				return nil
			})
		},
	}
	prCmd.AddCommand(prListCmd)

	var prTitle, prBody string
	var prDryRun bool
	prCreateCmd := &cobra.Command{
		Use:   "create <source-branch> [owner/repo@target]",
		Short: "Prepare a structured session merge/PR summary with turn diff stats",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			sourceBranch := strings.TrimSpace(args[0])
			if sourceBranch == "" {
				return exitcode.Wrap(exitcode.Usage, errors.New("source branch is required"))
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

			bd, err := rp.DiffBranches(cmd.Context(), target.Branch, sourceBranch)
			if err != nil {
				return err
			}

			m, _ := rp.ShowMeta(cmd.Context(), sourceBranch)
			sess, _ := rp.ShowSession(cmd.Context(), sourceBranch)

			title := strings.TrimSpace(prTitle)
			if title == "" {
				if m != nil && strings.TrimSpace(m.Title) != "" {
					title = fmt.Sprintf("%s (%s -> %s)", m.Title, sourceBranch, target.Branch)
				} else {
					title = fmt.Sprintf("Merge %s into %s", sourceBranch, target.Branch)
				}
			}

			summary := prSummary{
				Owner:             target.Owner,
				Repo:              target.Repo,
				SourceBranch:      sourceBranch,
				TargetBranch:      target.Branch,
				Title:             title,
				Body:              strings.TrimSpace(prBody),
				DryRun:            prDryRun,
				Author:            app.DefaultAuthor(),
				CommonPrefixTurns: bd.TurnDiff.CommonPrefix,
				AddedTurns:        len(bd.TurnDiff.Added),
				RemovedTurns:      len(bd.TurnDiff.Removed),
				Identical:         bd.TurnDiff.Identical,
				GitStat:           bd.GitStat,
			}
			if m != nil {
				summary.Runtime = m.Runtime
				summary.SessionID = m.SessionID
				if m.Author != "" {
					summary.Author = m.Author
				}
			} else if sess != nil {
				summary.Runtime = sess.Runtime
				summary.SessionID = sess.ID
			}
			for _, t := range bd.TurnDiff.Added {
				if p := firstLine(t.Prompt); p != "" {
					summary.AddedPrompts = append(summary.AddedPrompts, p)
				}
			}

			summary.Markdown = renderPRSummaryMarkdown(summary)

			return app.EmitResult("pr create", summary, func() error {
				if summary.DryRun {
					fmt.Fprintln(app.Out, "[dry-run] Prepared session PR summary:")
				}
				fmt.Fprint(app.Out, summary.Markdown)
				return nil
			})
		},
	}
	prCreateCmd.Flags().StringVarP(&prTitle, "title", "t", "", "pull request title")
	prCreateCmd.Flags().StringVarP(&prBody, "body", "b", "", "pull request description")
	prCreateCmd.Flags().BoolVar(&prDryRun, "dry-run", false, "preview pull request summary without publishing")
	prCmd.AddCommand(prCreateCmd)
	root.AddCommand(prCmd)

	extendRepoAndWorktreeCommands(root, app)
}

func renderPRSummaryMarkdown(s prSummary) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n", s.Title)
	fmt.Fprintf(&b, "- **Repository**: `%s/%s`\n", s.Owner, s.Repo)
	fmt.Fprintf(&b, "- **Branches**: `%s` -> `%s`\n", s.SourceBranch, s.TargetBranch)
	if s.Runtime != "" {
		fmt.Fprintf(&b, "- **Runtime**: `%s`\n", s.Runtime)
	}
	if s.SessionID != "" {
		fmt.Fprintf(&b, "- **Session ID**: `%s`\n", s.SessionID)
	}
	if s.Author != "" {
		fmt.Fprintf(&b, "- **Author**: `%s`\n", s.Author)
	}
	fmt.Fprintf(&b, "\n## Turn Diff Stats\n\n")
	fmt.Fprintf(&b, "- Common prefix turns: %d\n", s.CommonPrefixTurns)
	fmt.Fprintf(&b, "- Added turns: %d\n", s.AddedTurns)
	fmt.Fprintf(&b, "- Removed turns: %d\n", s.RemovedTurns)
	if len(s.AddedPrompts) > 0 {
		fmt.Fprintf(&b, "\n## Added Turns\n\n")
		for i, p := range s.AddedPrompts {
			fmt.Fprintf(&b, "%d. %s\n", i+1, p)
		}
	}
	if s.Body != "" {
		fmt.Fprintf(&b, "\n## Notes\n\n%s\n", s.Body)
	}
	if s.GitStat != "" {
		fmt.Fprintf(&b, "\n## Git Diff Stat\n\n```\n%s\n```\n", s.GitStat)
	}
	return b.String()
}

func collectOrgSummaries(ctx context.Context, remote bool) ([]orgSummary, error) {
	byOrg := make(map[string][]string)
	source := "local"

	if remote {
		source = "remote"
		client, err := hub.NewClient(infra.HubURL())
		if err != nil {
			return nil, exitcode.Wrap(exitcode.Network, err)
		}
		repos, err := client.ListRepos(ctx, "")
		if err != nil {
			return nil, exitcode.Wrap(exitcode.Network, err)
		}
		for _, rp := range repos {
			if rp.Owner == "" {
				continue
			}
			byOrg[rp.Owner] = append(byOrg[rp.Owner], rp.Name)
		}
	} else {
		reposDir, err := infra.ReposDir()
		if err != nil {
			return nil, err
		}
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
				byOrg[o.Name()] = append(byOrg[o.Name()], n.Name())
			}
		}
	}

	orgs := make([]string, 0, len(byOrg))
	for o := range byOrg {
		orgs = append(orgs, o)
	}
	sort.Strings(orgs)

	out := make([]orgSummary, 0, len(orgs))
	for _, o := range orgs {
		repos := byOrg[o]
		sort.Strings(repos)
		out = append(out, orgSummary{
			Org:       o,
			RepoCount: len(repos),
			Repos:     repos,
			Source:    source,
		})
	}
	return out, nil
}

// extendRepoAndWorktreeCommands finds existing repo, worktree, and rc commands on root
// and attaches the missing subcommands for Hub repo management, Git worktrees, and RC control.
func extendRepoAndWorktreeCommands(root *cobra.Command, app *App) {
	if repoCmd := findSubcommand(root, "repo"); repoCmd != nil {
		attachMissingRepoSubcommands(repoCmd, app)
	}
	if wtCmd := findSubcommand(root, "worktree"); wtCmd != nil {
		attachMissingWorktreeSubcommands(wtCmd, app)
	}
	if rcCmd := findSubcommand(root, "rc"); rcCmd != nil {
		attachMissingRCSubcommands(rcCmd, app)
	}
	attachExtraHubCollabSubcommands(root, app)
}

func findSubcommand(parent *cobra.Command, name string) *cobra.Command {
	if parent == nil {
		return nil
	}
	for _, c := range parent.Commands() {
		if c.Name() == name {
			return c
		}
	}
	return nil
}

func hasSubcommand(parent *cobra.Command, name string) bool {
	return findSubcommand(parent, name) != nil
}

func attachMissingRepoSubcommands(repoCmd *cobra.Command, app *App) {
	// repo create <owner/repo>
	if !hasSubcommand(repoCmd, "create") {
		var createPrivate bool
		var createDesc string
		createCmd := &cobra.Command{
			Use:   "create <owner/repo>",
			Short: "Create a new repository on the Hub",
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				r, err := refs.Parse(args[0])
				if err != nil || r.Owner == "" || r.Repo == "" {
					return exitcode.Wrap(exitcode.Usage, fmt.Errorf("expected owner/repo, got %q", args[0]))
				}
				vis := "public"
				if createPrivate {
					vis = "private"
				}
				client, err := hub.NewClient(infra.HubURL())
				if err != nil {
					return exitcode.Wrap(exitcode.Network, err)
				}
				info, err := client.CreateRepo(cmd.Context(), hub.CreateRepoRequest{
					Owner:       r.Owner,
					Name:        r.Repo,
					Visibility:  vis,
					Description: createDesc,
				})
				if err != nil {
					return exitcode.Wrap(exitcode.Network, err)
				}
				return app.EmitResult("repo create", info, func() error {
					fmt.Fprintf(app.Out, "Created %s/%s (%s)\n", info.Owner, info.Name, info.Visibility)
					return nil
				})
			},
		}
		createCmd.Flags().BoolVar(&createPrivate, "private", false, "create repository as private")
		createCmd.Flags().StringVarP(&createDesc, "description", "d", "", "repository description")
		repoCmd.AddCommand(createCmd)
	}

	// repo info <owner/repo>
	if !hasSubcommand(repoCmd, "info") {
		infoCmd := &cobra.Command{
			Use:   "info [owner/repo]",
			Short: "Display local and Hub metadata for a repository",
			Args:  cobra.MaximumNArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				var targetArg string
				if len(args) > 0 {
					targetArg = args[0]
				}
				r, err := app.ResolveTarget(targetArg)
				if err != nil {
					return err
				}
				rp, err := repo.Open(r.Owner, r.Repo)
				if err != nil {
					return err
				}

				localExists := rp.Exists()
				result := map[string]any{
					"owner":        r.Owner,
					"repo":         r.Repo,
					"path":         rp.Dir,
					"local_exists": localExists,
				}
				var curBranch string
				var branches []string
				var tags []string
				var remotes []repo.Remote
				if localExists {
					curBranch, _ = rp.CurrentBranch(cmd.Context())
					branches, _ = rp.Branches(cmd.Context())
					tags, _ = rp.Tags(cmd.Context())
					remotes, _ = rp.Remotes(cmd.Context())
					wts, _ := rp.WorktreeList(cmd.Context())
					result["current_branch"] = curBranch
					result["branches"] = branches
					result["tags"] = tags
					result["remotes"] = remotes
					result["worktrees"] = wts
					if commits, lerr := rp.Log(cmd.Context(), "", 1); lerr == nil && len(commits) > 0 {
						result["latest_commit"] = commits[0]
					}
					if m, merr := rp.ShowMeta(cmd.Context(), ""); merr == nil && m != nil {
						result["session_meta"] = m
					}
				}

				var hubInfo *hub.RepoInfo
				if client, cerr := hub.NewClient(infra.HubURL()); cerr == nil {
					if hi, gerr := client.GetRepo(cmd.Context(), r.Owner, r.Repo); gerr == nil {
						hubInfo = hi
						result["hub"] = hi
					} else {
						result["hub_error"] = gerr.Error()
					}
				}

				if !localExists && hubInfo == nil {
					return exitcode.Wrap(exitcode.Ref, fmt.Errorf("repository %s/%s not found locally or on Hub", r.Owner, r.Repo))
				}

				return app.EmitResult("repo info", result, func() error {
					fmt.Fprintf(app.Out, "Repository:     %s/%s\n", r.Owner, r.Repo)
					fmt.Fprintf(app.Out, "Local path:     %s (exists=%v)\n", rp.Dir, localExists)
					if localExists {
						fmt.Fprintf(app.Out, "Current branch: %s\n", curBranch)
						fmt.Fprintf(app.Out, "Branches (%d):   %s\n", len(branches), strings.Join(branches, ", "))
						if len(tags) > 0 {
							fmt.Fprintf(app.Out, "Tags (%d):       %s\n", len(tags), strings.Join(tags, ", "))
						}
						fmt.Fprintf(app.Out, "Remotes:        %d\n", len(remotes))
					}
					if hubInfo != nil {
						fmt.Fprintf(app.Out, "Hub visibility: %s\n", hubInfo.Visibility)
						if hubInfo.Description != "" {
							fmt.Fprintf(app.Out, "Description:    %s\n", hubInfo.Description)
						}
						if hubInfo.CloneURL != "" {
							fmt.Fprintf(app.Out, "Clone URL:      %s\n", hubInfo.CloneURL)
						}
					}
					return nil
				})
			},
		}
		repoCmd.AddCommand(infoCmd)
	}

	// repo visibility <owner/repo> <public|private>
	if !hasSubcommand(repoCmd, "visibility") {
		visCmd := &cobra.Command{
			Use:   "visibility <owner/repo> <public|private>",
			Short: "Update repository visibility on the Hub",
			Args:  cobra.ExactArgs(2),
			RunE: func(cmd *cobra.Command, args []string) error {
				r, err := refs.Parse(args[0])
				if err != nil || r.Owner == "" || r.Repo == "" {
					return exitcode.Wrap(exitcode.Usage, fmt.Errorf("expected owner/repo, got %q", args[0]))
				}
				vis := strings.ToLower(strings.TrimSpace(args[1]))
				if vis != "public" && vis != "private" {
					return exitcode.Wrap(exitcode.Usage, fmt.Errorf("visibility must be public or private, got %q", args[1]))
				}
				client, err := hub.NewClient(infra.HubURL())
				if err != nil {
					return exitcode.Wrap(exitcode.Network, err)
				}
				if err := client.SetVisibility(cmd.Context(), r.Owner, r.Repo, vis); err != nil {
					return exitcode.Wrap(exitcode.Network, err)
				}
				return app.EmitResult("repo visibility", map[string]string{
					"owner":      r.Owner,
					"repo":       r.Repo,
					"visibility": vis,
				}, func() error {
					fmt.Fprintf(app.Out, "Updated visibility of %s/%s to %s\n", r.Owner, r.Repo, vis)
					return nil
				})
			},
		}
		repoCmd.AddCommand(visCmd)
	}

	// repo rename <owner/repo> <new-name>
	if !hasSubcommand(repoCmd, "rename") {
		renameCmd := &cobra.Command{
			Use:   "rename <owner/repo> <new-name>",
			Short: "Rename a repository on the Hub",
			Args:  cobra.ExactArgs(2),
			RunE: func(cmd *cobra.Command, args []string) error {
				r, err := refs.Parse(args[0])
				if err != nil || r.Owner == "" || r.Repo == "" {
					return exitcode.Wrap(exitcode.Usage, fmt.Errorf("expected owner/repo, got %q", args[0]))
				}
				newName := strings.TrimSpace(args[1])
				if newName == "" || strings.ContainsAny(newName, "/\\") {
					return exitcode.Wrap(exitcode.Usage, fmt.Errorf("invalid new repository name %q", args[1]))
				}
				client, err := hub.NewClient(infra.HubURL())
				if err != nil {
					return exitcode.Wrap(exitcode.Network, err)
				}
				info, err := client.RenameRepo(cmd.Context(), r.Owner, r.Repo, newName)
				if err != nil {
					return exitcode.Wrap(exitcode.Network, err)
				}
				return app.EmitResult("repo rename", info, func() error {
					fmt.Fprintf(app.Out, "Renamed %s/%s to %s/%s\n", r.Owner, r.Repo, info.Owner, info.Name)
					return nil
				})
			},
		}
		repoCmd.AddCommand(renameCmd)
	}

	// repo delete <owner/repo>
	if !hasSubcommand(repoCmd, "delete") {
		deleteCmd := &cobra.Command{
			Use:   "delete <owner/repo>",
			Short: "Delete a repository from the Hub",
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				r, err := refs.Parse(args[0])
				if err != nil || r.Owner == "" || r.Repo == "" {
					return exitcode.Wrap(exitcode.Usage, fmt.Errorf("expected owner/repo, got %q", args[0]))
				}
				confirmed := app.Flags.Yes || os.Getenv("AGIT_YES") == "1"
				if !confirmed {
					confirmed = ui.Confirm(app.In, app.Out, fmt.Sprintf("Delete %s/%s from Hub?", r.Owner, r.Repo), false)
				}
				if !confirmed {
					return app.EmitResult("repo delete", map[string]any{
						"owner":   r.Owner,
						"repo":    r.Repo,
						"deleted": false,
					}, func() error {
						fmt.Fprintln(app.Out, "Cancelled.")
						return nil
					})
				}
				client, err := hub.NewClient(infra.HubURL())
				if err != nil {
					return exitcode.Wrap(exitcode.Network, err)
				}
				if err := client.DeleteRepo(cmd.Context(), r.Owner, r.Repo); err != nil {
					return exitcode.Wrap(exitcode.Network, err)
				}
				return app.EmitResult("repo delete", map[string]any{
					"owner":   r.Owner,
					"repo":    r.Repo,
					"deleted": true,
				}, func() error {
					fmt.Fprintf(app.Out, "Deleted %s/%s\n", r.Owner, r.Repo)
					return nil
				})
			},
		}
		repoCmd.AddCommand(deleteCmd)
	}
}

func attachMissingWorktreeSubcommands(wtCmd *cobra.Command, app *App) {
	// worktree add <path> <branch> [owner/repo]
	if !hasSubcommand(wtCmd, "add") {
		var createBranch bool
		addCmd := &cobra.Command{
			Use:   "add <path> <branch> [owner/repo]",
			Short: "Add a linked Git worktree for a branch",
			Args:  cobra.RangeArgs(2, 3),
			RunE: func(cmd *cobra.Command, args []string) error {
				wtPath := args[0]
				branch := args[1]
				var targetArg string
				if len(args) == 3 {
					targetArg = args[2]
				}
				target, err := app.ResolveTarget(targetArg)
				if err != nil {
					return err
				}
				rp, err := repo.Open(target.Owner, target.Repo)
				if err != nil {
					return err
				}
				if err := rp.WorktreeAdd(cmd.Context(), wtPath, branch, createBranch); err != nil {
					return err
				}
				return app.EmitResult("worktree add", map[string]any{
					"owner":         target.Owner,
					"repo":          target.Repo,
					"path":          wtPath,
					"branch":        branch,
					"create_branch": createBranch,
				}, func() error {
					fmt.Fprintf(app.Out, "Added worktree %s on branch %s (%s/%s)\n", wtPath, branch, target.Owner, target.Repo)
					return nil
				})
			},
		}
		addCmd.Flags().BoolVarP(&createBranch, "branch", "b", false, "create a new branch for the worktree")
		wtCmd.AddCommand(addCmd)
	}

	// worktree remove <path> [owner/repo]
	if !hasSubcommand(wtCmd, "remove") {
		var forceRemove bool
		removeCmd := &cobra.Command{
			Use:   "remove <path> [owner/repo]",
			Short: "Remove a linked Git worktree",
			Args:  cobra.RangeArgs(1, 2),
			RunE: func(cmd *cobra.Command, args []string) error {
				wtPath := args[0]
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
				if err := rp.WorktreeRemove(cmd.Context(), wtPath, forceRemove); err != nil {
					return err
				}
				return app.EmitResult("worktree remove", map[string]any{
					"owner": target.Owner,
					"repo":  target.Repo,
					"path":  wtPath,
					"force": forceRemove,
				}, func() error {
					fmt.Fprintf(app.Out, "Removed worktree %s (%s/%s)\n", wtPath, target.Owner, target.Repo)
					return nil
				})
			},
		}
		removeCmd.Flags().BoolVarP(&forceRemove, "force", "f", false, "force removal even if the worktree is dirty")
		wtCmd.AddCommand(removeCmd)
	}
}

func attachMissingRCSubcommands(rcCmd *cobra.Command, app *App) {
	// rc capabilities
	if !hasSubcommand(rcCmd, "capabilities") {
		capsCmd := &cobra.Command{
			Use:   "capabilities",
			Short: "List supported Remote Control runtimes and their capabilities (including omp)",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				caps := rc.RuntimeCapabilities()
				return app.EmitResult("rc capabilities", caps, func() error {
					tbl := ui.NewTable("RUNTIME", "LABEL", "AVAILABLE", "RESUME", "STEER", "MODELS")
					for _, c := range caps {
						tbl.AddRow(
							c.Runtime,
							c.Label,
							fmt.Sprintf("%v", c.Available),
							fmt.Sprintf("%v", c.SupportsResume),
							fmt.Sprintf("%v", c.SupportsSteer),
							fmt.Sprintf("%v", c.SupportsModels),
						)
					}
					fmt.Fprint(app.Out, tbl.Render())
					return nil
				})
			},
		}
		rcCmd.AddCommand(capsCmd)
	}

	// rc stop
	if !hasSubcommand(rcCmd, "stop") {
		stopCmd := &cobra.Command{
			Use:   "stop",
			Short: "Stop the running Remote Control daemon or clean up a stale PID file",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				statePath, err := rc.DaemonStatePath()
				if err != nil {
					return err
				}
				state, err := rc.ReadDaemonState()
				if err != nil {
					if os.IsNotExist(err) {
						return app.EmitResult("rc stop", map[string]any{
							"stopped":       false,
							"running":       false,
							"stale_cleaned": false,
						}, func() error {
							fmt.Fprintln(app.Out, "RC daemon is not running.")
							return nil
						})
					}
					// Corrupt state file: clean it up.
					_ = os.Remove(statePath)
					return app.EmitResult("rc stop", map[string]any{
						"stopped":       false,
						"running":       false,
						"stale_cleaned": true,
					}, func() error {
						fmt.Fprintln(app.Out, "Removed invalid RC daemon state file.")
						return nil
					})
				}

				alive := false
				if state.PID > 0 {
					if proc, ferr := os.FindProcess(state.PID); ferr == nil {
						sigErr := proc.Signal(syscall.Signal(0))
						alive = sigErr == nil || errors.Is(sigErr, syscall.EPERM)
					}
				}

				if !alive {
					_ = os.Remove(statePath)
					return app.EmitResult("rc stop", map[string]any{
						"stopped":       false,
						"running":       false,
						"stale_cleaned": true,
						"pid":           state.PID,
					}, func() error {
						fmt.Fprintf(app.Out, "Removed stale RC daemon state file (PID %d not running).\n", state.PID)
						return nil
					})
				}

				proc, err := os.FindProcess(state.PID)
				if err != nil {
					return err
				}
				if err := proc.Signal(syscall.SIGTERM); err != nil {
					if errors.Is(err, syscall.ESRCH) || errors.Is(err, os.ErrProcessDone) {
						_ = os.Remove(statePath)
						return app.EmitResult("rc stop", map[string]any{
							"stopped":       false,
							"running":       false,
							"stale_cleaned": true,
							"pid":           state.PID,
						}, func() error {
							fmt.Fprintf(app.Out, "Removed stale RC daemon state file (PID %d).\n", state.PID)
							return nil
						})
					}
					return fmt.Errorf("signal RC daemon PID %d: %w", state.PID, err)
				}

				return app.EmitResult("rc stop", map[string]any{
					"stopped": true,
					"pid":     state.PID,
					"addr":    state.Addr,
				}, func() error {
					fmt.Fprintf(app.Out, "Sent SIGTERM to RC daemon (PID %d, addr %s).\n", state.PID, state.Addr)
					return nil
				})
			},
		}
		rcCmd.AddCommand(stopCmd)
	}
}
