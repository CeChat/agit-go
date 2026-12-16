package commands

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/CeChat/agit-go/internal/domain/repo"
	"github.com/CeChat/agit-go/internal/domain/storage"
	"github.com/CeChat/agit-go/internal/exitcode"
	"github.com/CeChat/agit-go/internal/ui"
)

func addFileSubcommands(fileCmd *cobra.Command, app *App) {
	// file cwd
	fileCmd.AddCommand(&cobra.Command{
		Use:   "cwd",
		Short: "Print the active working directory and bound repository path",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cwd, err := os.Getwd()
			if err != nil {
				return err
			}
			target, _ := app.ResolveTarget("")
			repoDir := ""
			if target.Owner != "" && target.Repo != "" {
				if rp, rerr := repo.Open(target.Owner, target.Repo); rerr == nil {
					repoDir = rp.Dir
				}
			}
			return app.EmitResult("file cwd", map[string]string{
				"cwd":      cwd,
				"owner":    target.Owner,
				"repo":     target.Repo,
				"branch":   target.Branch,
				"repo_dir": repoDir,
			}, func() error {
				fmt.Fprintln(app.Out, cwd)
				return nil
			})
		},
	})

	// file add <src> [--to <relPath>] [--lfs] [--repo <owner/repo@branch>]
	var addTo, addRepo string
	var addLFS bool
	addCmd := &cobra.Command{
		Use:   "add <src>",
		Short: "Stage a file into the repository working tree",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			target, err := app.ResolveTarget(addRepo)
			if err != nil {
				return err
			}
			rp, err := repo.Open(target.Owner, target.Repo)
			if err != nil {
				return err
			}
			data, err := os.ReadFile(args[0])
			if err != nil {
				return exitcode.Wrap(exitcode.Ref, err)
			}
			relPath := strings.TrimSpace(addTo)
			if relPath == "" {
				relPath = filepath.Base(args[0])
			}
			var lfsOID string
			if addLFS {
				ptr := storage.NewLFSPointerFromBytes(data)
				encoded, err := ptr.Encode()
				if err != nil {
					return err
				}
				lfsOID = ptr.OID
				data = []byte(encoded)
			}
			if err := rp.FileAdd(cmd.Context(), relPath, data); err != nil {
				return err
			}
			return app.EmitResult("file add", map[string]any{
				"owner":   target.Owner,
				"repo":    target.Repo,
				"path":    relPath,
				"lfs":     addLFS,
				"lfs_oid": lfsOID,
				"bytes":   len(data),
			}, func() error {
				fmt.Fprintf(app.Out, "Added %s to %s/%s\n", relPath, target.Owner, target.Repo)
				return nil
			})
		},
	}
	addCmd.Flags().StringVar(&addTo, "to", "", "destination relative path inside repository")
	addCmd.Flags().BoolVar(&addLFS, "lfs", false, "store as a Git LFS pointer")
	addCmd.Flags().StringVar(&addRepo, "repo", "", "target repository (owner/repo@branch)")
	fileCmd.AddCommand(addCmd)

	// file status
	var statusRepo string
	statusCmd := &cobra.Command{
		Use:   "status [owner/repo]",
		Short: "Show staged and working-tree file status",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			tArg := statusRepo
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
			entries, err := rp.FileStatus(cmd.Context())
			if err != nil {
				return err
			}
			return app.EmitResult("file status", map[string]any{
				"owner":   target.Owner,
				"repo":    target.Repo,
				"entries": entries,
			}, func() error {
				if len(entries) == 0 {
					fmt.Fprintln(app.Out, "Working tree clean.")
					return nil
				}
				tbl := ui.NewTable("STATUS", "PATH")
				for _, e := range entries {
					tbl.AddRow(e.Index+e.Worktree, e.Path)
				}
				fmt.Fprint(app.Out, tbl.Render())
				return nil
			})
		},
	}
	statusCmd.Flags().StringVar(&statusRepo, "repo", "", "target repository (owner/repo)")
	fileCmd.AddCommand(statusCmd)

	// file diff
	var diffRepo string
	diffCmd := &cobra.Command{
		Use:   "diff [paths...]",
		Short: "Show file diff in the repository working tree",
		RunE: func(cmd *cobra.Command, args []string) error {
			target, err := app.ResolveTarget(diffRepo)
			if err != nil {
				return err
			}
			rp, err := repo.Open(target.Owner, target.Repo)
			if err != nil {
				return err
			}
			diffText, err := rp.FileDiff(cmd.Context(), args...)
			if err != nil {
				return err
			}
			return app.EmitResult("file diff", map[string]string{
				"owner": target.Owner,
				"repo":  target.Repo,
				"diff":  diffText,
			}, func() error {
				fmt.Fprint(app.Out, diffText)
				return nil
			})
		},
	}
	diffCmd.Flags().StringVar(&diffRepo, "repo", "", "target repository (owner/repo)")
	fileCmd.AddCommand(diffCmd)

	// file commit
	var commitMsg, commitRepo string
	commitCmd := &cobra.Command{
		Use:   "commit [owner/repo@branch]",
		Short: "Commit staged repository files",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			tArg := commitRepo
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
			hash, err := rp.FileCommit(cmd.Context(), commitMsg)
			if err != nil {
				return err
			}
			return app.EmitResult("file commit", map[string]string{
				"owner":  target.Owner,
				"repo":   target.Repo,
				"commit": hash,
			}, func() error {
				fmt.Fprintf(app.Out, "Committed files [%s]\n", shortHash(hash))
				return nil
			})
		},
	}
	commitCmd.Flags().StringVarP(&commitMsg, "message", "m", "", "commit message")
	commitCmd.Flags().StringVar(&commitRepo, "repo", "", "target repository (owner/repo@branch)")
	fileCmd.AddCommand(commitCmd)

	// file list
	listCmd := &cobra.Command{
		Use:   "list [owner/repo@ref]",
		Short: "List files tracked at a repository ref",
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
			files, err := rp.FileList(cmd.Context(), target.GitRev())
			if err != nil {
				return err
			}
			return app.EmitResult("file list", map[string]any{
				"owner": target.Owner,
				"repo":  target.Repo,
				"ref":   target.GitRev(),
				"files": files,
			}, func() error {
				for _, f := range files {
					fmt.Fprintln(app.Out, f)
				}
				return nil
			})
		},
	}
	fileCmd.AddCommand(listCmd)

	// file get <path> [owner/repo@ref]
	var getOut string
	getCmd := &cobra.Command{
		Use:   "get <path> [owner/repo@ref]",
		Short: "Read a tracked file at a repository ref",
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
			data, err := rp.FileGet(cmd.Context(), target.GitRev(), args[0])
			if err != nil {
				return exitcode.Wrap(exitcode.Ref, err)
			}
			if getOut != "" {
				if err := os.WriteFile(getOut, data, 0o644); err != nil {
					return err
				}
				return app.EmitResult("file get", map[string]any{
					"path":   args[0],
					"output": getOut,
					"bytes":  len(data),
				}, func() error {
					fmt.Fprintf(app.Out, "Wrote %s (%d bytes)\n", getOut, len(data))
					return nil
				})
			}
			if app.Flags.JSON {
				return app.EmitResult("file get", map[string]any{
					"path":    args[0],
					"content": string(data),
					"bytes":   len(data),
				}, nil)
			}
			_, err = app.Out.Write(data)
			return err
		},
	}
	getCmd.Flags().StringVarP(&getOut, "output", "o", "", "write file contents to local path")
	fileCmd.AddCommand(getCmd)

	// file rm <path>
	var rmCached bool
	var rmRepo string
	rmCmd := &cobra.Command{
		Use:   "rm <path>",
		Short: "Remove a file from the repository",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			target, err := app.ResolveTarget(rmRepo)
			if err != nil {
				return err
			}
			rp, err := repo.Open(target.Owner, target.Repo)
			if err != nil {
				return err
			}
			if err := rp.FileRm(cmd.Context(), args[0], rmCached); err != nil {
				return err
			}
			return app.EmitResult("file rm", map[string]any{
				"path":   args[0],
				"cached": rmCached,
			}, func() error {
				fmt.Fprintf(app.Out, "Removed %s\n", args[0])
				return nil
			})
		},
	}
	rmCmd.Flags().BoolVar(&rmCached, "cached", false, "only remove from index")
	rmCmd.Flags().StringVar(&rmRepo, "repo", "", "target repository (owner/repo)")
	fileCmd.AddCommand(rmCmd)

	// file mv <src> <dst>
	var mvRepo string
	mvCmd := &cobra.Command{
		Use:   "mv <src> <dst>",
		Short: "Move or rename a file in the repository",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			target, err := app.ResolveTarget(mvRepo)
			if err != nil {
				return err
			}
			rp, err := repo.Open(target.Owner, target.Repo)
			if err != nil {
				return err
			}
			if err := rp.FileMv(cmd.Context(), args[0], args[1]); err != nil {
				return err
			}
			return app.EmitResult("file mv", map[string]string{
				"src": args[0],
				"dst": args[1],
			}, func() error {
				fmt.Fprintf(app.Out, "Moved %s -> %s\n", args[0], args[1])
				return nil
			})
		},
	}
	mvCmd.Flags().StringVar(&mvRepo, "repo", "", "target repository (owner/repo)")
	fileCmd.AddCommand(mvCmd)

	// file restore <path> [owner/repo@ref]
	restoreCmd := &cobra.Command{
		Use:   "restore <path> [owner/repo@ref]",
		Short: "Restore a file from a repository ref",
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
			if err := rp.FileRestore(cmd.Context(), target.GitRev(), args[0]); err != nil {
				return err
			}
			return app.EmitResult("file restore", map[string]string{
				"path": args[0],
				"ref":  target.GitRev(),
			}, func() error {
				fmt.Fprintf(app.Out, "Restored %s from %s\n", args[0], target.GitRev())
				return nil
			})
		},
	}
	fileCmd.AddCommand(restoreCmd)

	// file link <path> <target-ref> [target-path]
	var linkRepo string
	linkCmd := &cobra.Command{
		Use:   "link <path> <target-ref> [target-path]",
		Short: "Record a symbolic file link to another session ref",
		Args:  cobra.RangeArgs(2, 3),
		RunE: func(cmd *cobra.Command, args []string) error {
			target, err := app.ResolveTarget(linkRepo)
			if err != nil {
				return err
			}
			rp, err := repo.Open(target.Owner, target.Repo)
			if err != nil {
				return err
			}
			targetPath := args[0]
			if len(args) == 3 {
				targetPath = args[2]
			}
			if err := rp.FileLink(cmd.Context(), args[0], args[1], targetPath); err != nil {
				return err
			}
			return app.EmitResult("file link", map[string]string{
				"path":        args[0],
				"target_ref":  args[1],
				"target_path": targetPath,
			}, func() error {
				fmt.Fprintf(app.Out, "Linked %s -> %s:%s\n", args[0], args[1], targetPath)
				return nil
			})
		},
	}
	linkCmd.Flags().StringVar(&linkRepo, "repo", "", "target repository (owner/repo)")
	fileCmd.AddCommand(linkCmd)
}
