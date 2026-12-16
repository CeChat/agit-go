package commands

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/CeChat/agit-go/internal/adapter"
	"github.com/CeChat/agit-go/internal/domain/privacy"
	"github.com/CeChat/agit-go/internal/domain/refs"
	"github.com/CeChat/agit-go/internal/domain/repo"
	"github.com/CeChat/agit-go/internal/domain/secrets"
	"github.com/CeChat/agit-go/internal/domain/storage"
	"github.com/CeChat/agit-go/internal/domain/store"
	"github.com/CeChat/agit-go/internal/domain/workspace"
	"github.com/CeChat/agit-go/internal/exitcode"
	"github.com/CeChat/agit-go/internal/hub"
	"github.com/CeChat/agit-go/internal/infra"
	"github.com/CeChat/agit-go/internal/ui"
)

func addFrontCommands(root *cobra.Command, app *App) {
	// save [session]
	var (
		saveAll     bool
		saveToday   bool
		saveRepo    string
		savePublic  bool
		savePrivate bool
		saveBranch  string
		saveMsg     string
		saveDryRun  bool
	)
	saveCmd := &cobra.Command{
		Use:   "save [session]",
		Short: "Upload now: this conversation, this folder's unsaved sessions, or --today / --all",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if savePublic && savePrivate {
				return exitcode.Wrap(exitcode.Usage, fmt.Errorf("--public and --private are mutually exclusive"))
			}
			var sessionArg string
			if len(args) > 0 {
				sessionArg = strings.TrimSpace(args[0])
			}

			var target refs.Ref
			var err error
			if saveRepo != "" {
				target, err = refs.Parse(saveRepo)
				if err != nil || target.Owner == "" || target.Repo == "" {
					return exitcode.Wrap(exitcode.Ref, fmt.Errorf("invalid --repo %q (expected owner/repo)", saveRepo))
				}
			} else {
				target, err = app.ResolveTarget("")
				if err != nil {
					return err
				}
			}
			if saveBranch != "" {
				target.Branch = saveBranch
			}
			if target.Branch == "" {
				target.Branch = "main"
			}

			visibility := ""
			if savePublic {
				visibility = "public"
			} else if savePrivate {
				visibility = "private"
			}

			rp, err := repo.Open(target.Owner, target.Repo)
			if err != nil {
				return err
			}
			if !rp.Exists() {
				if err := rp.Init(cmd.Context(), target.Branch); err != nil {
					return err
				}
			}

			links, err := store.List()
			if err != nil {
				return err
			}
			cwd, _ := os.Getwd()
			today := time.Now().UTC().Format("2006-01-02")

			var matched []store.Link
			for _, l := range links {
				if sessionArg != "" {
					if l.SessionID == sessionArg || l.NativePath == sessionArg {
						matched = append(matched, l)
					}
					continue
				}
				if saveAll {
					matched = append(matched, l)
					continue
				}
				if saveToday {
					if strings.HasPrefix(l.UpdatedAt, today) {
						matched = append(matched, l)
					}
					continue
				}
				if (l.Owner == target.Owner && l.Repo == target.Repo) || (cwd != "" && l.Cwd == cwd) {
					matched = append(matched, l)
				}
			}

			type savedEntry struct {
				SessionID string `json:"session_id"`
				Runtime   string `json:"runtime"`
				Branch    string `json:"branch"`
				Commit    string `json:"commit,omitempty"`
				Status    string `json:"status"`
			}
			var saved []savedEntry
			for _, l := range matched {
				ad, err := adapter.Get(l.Runtime)
				if err != nil {
					continue
				}
				raw, err := os.ReadFile(l.NativePath)
				if err != nil {
					continue
				}
				sess, err := ad.Parse(raw)
				if err != nil {
					continue
				}
				branch := l.Branch
				if saveBranch != "" {
					branch = saveBranch
				}
				if branch == "" {
					branch = target.Branch
				}
				if saveDryRun {
					saved = append(saved, savedEntry{
						SessionID: l.SessionID,
						Runtime:   l.Runtime,
						Branch:    branch,
						Status:    "dry_run",
					})
					continue
				}
				_ = rp.Checkout(cmd.Context(), branch)
				msg := saveMsg
				if msg == "" {
					msg = fmt.Sprintf("save %s (%s)", l.SessionID, l.Runtime)
				}
				res, err := rp.CommitSession(cmd.Context(), repo.CommitOptions{
					Session: sess,
					Raw:     raw,
					Message: msg,
					Author:  app.DefaultAuthor(),
				})
				if err != nil {
					return err
				}
				l.LastCommit = res.CommitHash
				l.LastTurnHash = res.Meta.HeadTurnHash
				_ = store.Upsert(l)
				saved = append(saved, savedEntry{
					SessionID: l.SessionID,
					Runtime:   l.Runtime,
					Branch:    branch,
					Commit:    res.CommitHash,
					Status:    "committed",
				})
			}

			if sessionArg != "" && len(saved) == 0 {
				return exitcode.Wrap(exitcode.Ref, fmt.Errorf("session %q not found in adopted links", sessionArg))
			}

			return app.EmitResult("save", map[string]any{
				"owner":      target.Owner,
				"repo":       target.Repo,
				"branch":     target.Branch,
				"visibility": visibility,
				"all":        saveAll,
				"today":      saveToday,
				"dry_run":    saveDryRun,
				"saved":      saved,
				"count":      len(saved),
			}, func() error {
				if len(saved) == 0 {
					fmt.Fprintf(app.Out, "No matching sessions to save for %s/%s@%s.\n", target.Owner, target.Repo, target.Branch)
					return nil
				}
				tbl := ui.NewTable("SESSION", "RUNTIME", "BRANCH", "STATUS", "COMMIT")
				for _, s := range saved {
					tbl.AddRow(s.SessionID, s.Runtime, s.Branch, s.Status, shortHash(s.Commit))
				}
				fmt.Fprint(app.Out, tbl.Render())
				return nil
			})
		},
	}
	saveCmd.Flags().BoolVar(&saveAll, "all", false, "save all adopted sessions")
	saveCmd.Flags().BoolVar(&saveToday, "today", false, "save sessions updated today")
	saveCmd.Flags().StringVar(&saveRepo, "repo", "", "target repository (owner/repo)")
	saveCmd.Flags().BoolVar(&savePublic, "public", false, "mark saved publication as public")
	saveCmd.Flags().BoolVar(&savePrivate, "private", false, "mark saved publication as private")
	saveCmd.Flags().StringVar(&saveBranch, "branch", "", "target branch")
	saveCmd.Flags().StringVarP(&saveMsg, "message", "m", "", "commit message")
	saveCmd.Flags().BoolVar(&saveDryRun, "dry-run", false, "preview what would be saved without committing")
	root.AddCommand(saveCmd)

	// overview (hidden)
	overviewCmd := &cobra.Command{
		Use:    "overview",
		Short:  "Show what is saved here and the next step",
		Hidden: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			cwd, err := os.Getwd()
			if err != nil {
				return err
			}
			binding, _ := workspace.Resolve(cwd)
			links, _ := store.List()
			var localLinks []store.Link
			for _, l := range links {
				if l.Cwd == cwd || (binding != nil && l.Owner == binding.Owner && l.Repo == binding.Repo) {
					localLinks = append(localLinks, l)
				}
			}
			nextStep := "aggo init <owner/repo>"
			if binding != nil {
				if !binding.AutoSave {
					nextStep = "aggo on"
				} else if len(localLinks) == 0 {
					nextStep = "aggo import --from omp <session-id>"
				} else {
					nextStep = "aggo save"
				}
			}
			payload := map[string]any{
				"cwd":           cwd,
				"binding":       binding,
				"session_count": len(localLinks),
				"sessions":      localLinks,
				"next_step":     nextStep,
			}
			return app.EmitResult("overview", payload, func() error {
				if binding == nil {
					fmt.Fprintf(app.Out, "Directory %s is not bound.\nNext step: %s\n", cwd, nextStep)
					return nil
				}
				fmt.Fprintf(app.Out, "Workspace: %s/%s@%s (auto_save=%v)\n", binding.Owner, binding.Repo, binding.PinnedBranch, binding.AutoSave)
				fmt.Fprintf(app.Out, "Sessions:  %d\n", len(localLinks))
				fmt.Fprintf(app.Out, "Next step: %s\n", nextStep)
				return nil
			})
		},
	}
	root.AddCommand(overviewCmd)

	// __push-automatic (hidden)
	var autoPushRemote string
	var autoPushDryRun bool
	pushAutomaticCmd := &cobra.Command{
		Use:    "__push-automatic [owner/repo@branch]",
		Short:  "Internal automatic background push",
		Hidden: true,
		Args:   cobra.MaximumNArgs(1),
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
			home, err := infra.AgitHome()
			if err == nil {
				journal := storage.OpenStopJournal(filepath.Join(home, "stop-journal.json"))
				_ = journal
			}
			sess, err := rp.ShowSession(cmd.Context(), target.Branch)
			if err == nil && sess != nil {
				var custom []string
				if v, verr := privacy.OpenVault(); verr == nil {
					custom, _ = v.Values()
				}
				if scanner, serr := secrets.New(secrets.Options{CustomSecrets: custom}); serr == nil {
					findings := scanner.ScanSession(sess)
					if len(findings) > 0 {
						return exitcode.Wrap(exitcode.Policy, fmt.Errorf("automatic push blocked: %d secret finding(s)", len(findings)))
					}
				}
			}
			if autoPushDryRun {
				return app.EmitResult("push", map[string]any{
					"owner":     target.Owner,
					"repo":      target.Repo,
					"branch":    target.Branch,
					"remote":    autoPushRemote,
					"automatic": true,
					"dry_run":   true,
				}, func() error {
					fmt.Fprintf(app.Out, "[dry-run] Would auto-push %s/%s@%s to %s\n", target.Owner, target.Repo, target.Branch, autoPushRemote)
					return nil
				})
			}
			client, err := hub.NewClient(infra.HubURL())
			if err != nil {
				return exitcode.Wrap(exitcode.Network, err)
			}
			if err := client.Push(cmd.Context(), rp.Dir, autoPushRemote, target.Branch); err != nil {
				return exitcode.Wrap(exitcode.Network, err)
			}
			return app.EmitResult("push", map[string]any{
				"owner":     target.Owner,
				"repo":      target.Repo,
				"branch":    target.Branch,
				"remote":    autoPushRemote,
				"automatic": true,
			}, func() error {
				fmt.Fprintf(app.Out, "Auto-pushed %s/%s@%s to %s\n", target.Owner, target.Repo, target.Branch, autoPushRemote)
				return nil
			})
		},
	}
	pushAutomaticCmd.Flags().StringVar(&autoPushRemote, "remote", "origin", "remote name")
	pushAutomaticCmd.Flags().BoolVar(&autoPushDryRun, "dry-run", false, "preview automatic push without network upload")
	root.AddCommand(pushAutomaticCmd)
}
