package commands

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/CeChat/agit-go/internal/domain/install"
	"github.com/CeChat/agit-go/internal/domain/refs"
	"github.com/CeChat/agit-go/internal/domain/repo"
	"github.com/CeChat/agit-go/internal/domain/workspace"
	"github.com/CeChat/agit-go/internal/exitcode"
	"github.com/CeChat/agit-go/internal/hub"
	"github.com/CeChat/agit-go/internal/infra"
	"github.com/CeChat/agit-go/internal/ui"
)

func addRepoCommands(root *cobra.Command, app *App) {
	// init
	var initBranch string
	var initAutoSave bool
	initCmd := &cobra.Command{
		Use:   "init <owner/repo>",
		Short: "Initialize a local AgentGit repository and bind the current directory",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			r, err := refs.Parse(args[0])
			if err != nil || r.Owner == "" || r.Repo == "" {
				return exitcode.Wrap(exitcode.Usage, fmt.Errorf("expected owner/repo, got %q", args[0]))
			}
			branch := initBranch
			if branch == "" {
				branch = r.Branch
			}
			if branch == "" {
				branch = "main"
			}
			rp, err := repo.Open(r.Owner, r.Repo)
			if err != nil {
				return err
			}
			if err := rp.Init(cmd.Context(), branch); err != nil {
				return err
			}
			cwd, err := os.Getwd()
			if err == nil {
				_ = workspace.Bind(workspace.Binding{
					Dir:          cwd,
					Owner:        r.Owner,
					Repo:         r.Repo,
					PinnedBranch: branch,
					AutoSave:     initAutoSave,
				})
			}
			return app.EmitResult("init", map[string]any{
				"owner":     r.Owner,
				"repo":      r.Repo,
				"branch":    branch,
				"path":      rp.Dir,
				"auto_save": initAutoSave,
			}, func() error {
				fmt.Fprintf(app.Out, "Initialized %s/%s@%s at %s\n", r.Owner, r.Repo, branch, rp.Dir)
				return nil
			})
		},
	}
	initCmd.Flags().StringVarP(&initBranch, "branch", "b", "main", "initial branch name")
	initCmd.Flags().BoolVar(&initAutoSave, "auto-save", false, "enable automatic saving for this workspace")
	root.AddCommand(initCmd)

	// on / off (workspace auto-save toggle)
	var (
		onRepo    string
		onBranch  string
		onPublic  bool
		onPrivate bool
		onNoHooks bool
	)
	onCmd := &cobra.Command{
		Use:   "on",
		Short: "Enable automatic session saving in the current directory",
		RunE: func(cmd *cobra.Command, args []string) error {
			if onPublic && onPrivate {
				return exitcode.Wrap(exitcode.Usage, fmt.Errorf("--public and --private are mutually exclusive"))
			}
			cwd, err := os.Getwd()
			if err != nil {
				return err
			}
			if onRepo != "" {
				r, perr := refs.Parse(onRepo)
				if perr != nil || r.Owner == "" || r.Repo == "" {
					return exitcode.Wrap(exitcode.Ref, fmt.Errorf("invalid --repo %q (expected owner/repo)", onRepo))
				}
				branch := onBranch
				if branch == "" {
					branch = r.Branch
				}
				if branch == "" {
					branch = "main"
				}
				rp, rerr := repo.Open(r.Owner, r.Repo)
				if rerr != nil {
					return rerr
				}
				if !rp.Exists() {
					if ierr := rp.Init(cmd.Context(), branch); ierr != nil {
						return ierr
					}
				}
				if berr := workspace.Bind(workspace.Binding{
					Dir:          cwd,
					Owner:        r.Owner,
					Repo:         r.Repo,
					PinnedBranch: branch,
					AutoSave:     true,
				}); berr != nil {
					return berr
				}
			} else {
				if err := workspace.SetAutoSave(cwd, true); err != nil {
					return exitcode.Wrap(exitcode.Precondition, err)
				}
				if onBranch != "" {
					if b, _ := workspace.Resolve(cwd); b != nil {
						b.PinnedBranch = onBranch
						b.AutoSave = true
						_ = workspace.Bind(*b)
					}
				}
			}
			hooksInstalled := false
			if !onNoHooks {
				if res, herr := install.InstallHooks(install.HookInstallOptions{}); herr == nil && len(res) > 0 {
					hooksInstalled = true
				}
			}
			vis := ""
			if onPublic {
				vis = "public"
			} else if onPrivate {
				vis = "private"
			}
			return app.EmitResult("on", map[string]any{
				"dir":             cwd,
				"auto_save":       true,
				"visibility":      vis,
				"hooks_installed": hooksInstalled,
			}, func() error {
				fmt.Fprintf(app.Out, "Automatic saving enabled for %s\n", cwd)
				return nil
			})
		},
	}
	onCmd.Flags().StringVar(&onRepo, "repo", "", "bind and enable auto-save for owner/repo")
	onCmd.Flags().StringVar(&onBranch, "branch", "", "pinned branch for auto-save")
	onCmd.Flags().BoolVar(&onPublic, "public", false, "default publication visibility to public")
	onCmd.Flags().BoolVar(&onPrivate, "private", false, "default publication visibility to private")
	onCmd.Flags().BoolVar(&onNoHooks, "no-hooks", false, "skip installing runtime hooks")

	var offKeepHooks bool
	offCmd := &cobra.Command{
		Use:   "off",
		Short: "Disable automatic session saving in the current directory",
		RunE: func(cmd *cobra.Command, args []string) error {
			cwd, err := os.Getwd()
			if err != nil {
				return err
			}
			if err := workspace.SetAutoSave(cwd, false); err != nil {
				return exitcode.Wrap(exitcode.Precondition, err)
			}
			return app.EmitResult("off", map[string]any{
				"dir":        cwd,
				"auto_save":  false,
				"keep_hooks": offKeepHooks,
			}, func() error {
				fmt.Fprintf(app.Out, "Automatic saving disabled for %s\n", cwd)
				return nil
			})
		},
	}
	offCmd.Flags().BoolVar(&offKeepHooks, "keep-hooks", false, "keep runtime hooks installed")
	root.AddCommand(onCmd, offCmd)

	// clone
	cloneCmd := &cobra.Command{
		Use:   "clone <owner/repo>",
		Short: "Clone an AgentGit repository from Hub into local storage",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			r, err := refs.Parse(args[0])
			if err != nil || r.Owner == "" || r.Repo == "" {
				return exitcode.Wrap(exitcode.Usage, fmt.Errorf("expected owner/repo, got %q", args[0]))
			}
			dest, err := infra.RepoDir(r.Owner, r.Repo)
			if err != nil {
				return err
			}
			client, err := hub.NewClient(infra.HubURL())
			if err != nil {
				return exitcode.Wrap(exitcode.Network, err)
			}
			if err := client.Clone(cmd.Context(), r.Owner, r.Repo, dest); err != nil {
				return exitcode.Wrap(exitcode.Network, err)
			}
			return app.EmitResult("clone", map[string]string{
				"owner": r.Owner,
				"repo":  r.Repo,
				"path":  dest,
			}, func() error {
				fmt.Fprintf(app.Out, "Cloned %s/%s into %s\n", r.Owner, r.Repo, dest)
				return nil
			})
		},
	}
	root.AddCommand(cloneCmd)

	// repo subcommand group
	repoCmd := &cobra.Command{
		Use:   "repo",
		Short: "Manage local and remote AgentGit repositories",
	}
	repoCmd.AddCommand(&cobra.Command{
		Use:   "list",
		Short: "List local AgentGit repositories",
		RunE: func(cmd *cobra.Command, args []string) error {
			reposDir, err := infra.ReposDir()
			if err != nil {
				return err
			}
			var items []map[string]string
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
					items = append(items, map[string]string{
						"owner": o.Name(),
						"repo":  n.Name(),
						"path":  filepath.Join(reposDir, o.Name(), n.Name()),
					})
				}
			}
			return app.EmitResult("repo list", items, func() error {
				if len(items) == 0 {
					fmt.Fprintln(app.Out, "No local repositories.")
					return nil
				}
				tbl := ui.NewTable("REPO", "PATH")
				for _, it := range items {
					tbl.AddRow(it["owner"]+"/"+it["repo"], it["path"])
				}
				fmt.Fprint(app.Out, tbl.Render())
				return nil
			})
		},
	})
	repoCmd.AddCommand(&cobra.Command{
		Use:   "path <owner/repo>",
		Short: "Print the local filesystem path for a repository",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			r, err := refs.Parse(args[0])
			if err != nil || r.Owner == "" || r.Repo == "" {
				return exitcode.Wrap(exitcode.Usage, fmt.Errorf("expected owner/repo, got %q", args[0]))
			}
			p, err := infra.RepoDir(r.Owner, r.Repo)
			if err != nil {
				return err
			}
			return app.EmitResult("repo path", map[string]string{"path": p}, func() error {
				fmt.Fprintln(app.Out, p)
				return nil
			})
		},
	})
	root.AddCommand(repoCmd)

	// remote
	remoteCmd := &cobra.Command{
		Use:   "remote",
		Short: "Manage Git remotes for an AgentGit repository",
	}
	remoteCmd.AddCommand(&cobra.Command{
		Use:   "list [owner/repo]",
		Short: "List remotes",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var target string
			if len(args) > 0 {
				target = args[0]
			}
			r, err := app.ResolveTarget(target)
			if err != nil {
				return err
			}
			rp, err := repo.Open(r.Owner, r.Repo)
			if err != nil {
				return err
			}
			remotes, err := rp.Remotes(cmd.Context())
			if err != nil {
				return err
			}
			return app.EmitResult("remote list", remotes, func() error {
				for _, rm := range remotes {
					fmt.Fprintf(app.Out, "%s\t%s\n", rm.Name, rm.FetchURL)
				}
				return nil
			})
		},
	})
	remoteCmd.AddCommand(&cobra.Command{
		Use:   "add <name> <url> [owner/repo]",
		Short: "Add a remote",
		Args:  cobra.RangeArgs(2, 3),
		RunE: func(cmd *cobra.Command, args []string) error {
			var target string
			if len(args) == 3 {
				target = args[2]
			}
			r, err := app.ResolveTarget(target)
			if err != nil {
				return err
			}
			rp, err := repo.Open(r.Owner, r.Repo)
			if err != nil {
				return err
			}
			if err := rp.AddRemote(cmd.Context(), args[0], args[1]); err != nil {
				return err
			}
			return app.EmitResult("remote add", map[string]string{"name": args[0], "url": args[1]}, func() error {
				fmt.Fprintf(app.Out, "Added remote %s -> %s\n", args[0], args[1])
				return nil
			})
		},
	})
	root.AddCommand(remoteCmd)

	// worktree
	wtCmd := &cobra.Command{
		Use:   "worktree",
		Short: "Manage Git worktrees for an AgentGit repository",
	}
	wtCmd.AddCommand(&cobra.Command{
		Use:   "list [owner/repo]",
		Short: "List worktrees",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var target string
			if len(args) > 0 {
				target = args[0]
			}
			r, err := app.ResolveTarget(target)
			if err != nil {
				return err
			}
			rp, err := repo.Open(r.Owner, r.Repo)
			if err != nil {
				return err
			}
			wts, err := rp.WorktreeList(cmd.Context())
			if err != nil {
				return err
			}
			return app.EmitResult("worktree list", wts, func() error {
				for _, wt := range wts {
					fmt.Fprintf(app.Out, "%s\t%s\t%s\n", wt.Path, wt.Branch, wt.HEAD)
				}
				return nil
			})
		},
	})
	root.AddCommand(wtCmd)
}
