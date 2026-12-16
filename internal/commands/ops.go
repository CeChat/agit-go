package commands

import (
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/CeChat/agit-go/internal/adapter"
	"github.com/CeChat/agit-go/internal/adapter/omp"
	"github.com/CeChat/agit-go/internal/domain/install"
	"github.com/CeChat/agit-go/internal/domain/meta"
	"github.com/CeChat/agit-go/internal/domain/privacy"
	"github.com/CeChat/agit-go/internal/domain/repo"
	"github.com/CeChat/agit-go/internal/domain/storage"
	"github.com/CeChat/agit-go/internal/domain/store"
	"github.com/CeChat/agit-go/internal/exitcode"
	"github.com/CeChat/agit-go/internal/infra"
	"github.com/CeChat/agit-go/internal/mcp"
	"github.com/CeChat/agit-go/internal/rc"
	"github.com/CeChat/agit-go/internal/ui"
)

const agitSkillDoc = `---
name: agit
description: Version control, search, branch, and share AI coding agent sessions with agit (supports omp, claude-code, codex, opencode, pi, and more).
---
# agit

Use ` + "`agit`" + ` to checkpoint, inspect, fork, and share agent sessions:
- ` + "`agit status`" + ` — view adopted sessions
- ` + "`agit commit -m \"...\"`" + ` — snapshot the current session
- ` + "`agit log`" + ` / ` + "`agit show`" + ` — browse history
- ` + "`agit resume <owner/repo@branch> --as omp`" + ` — continue a session in omp
`

func addOpsCommands(root *cobra.Command, app *App) {
	// setup
	var setupRuntime, setupCompletions, setupAgentsPath string
	var setupHooks, setupMCP, setupAgentsMD, setupDryRun bool
	setupCmd := &cobra.Command{
		Use:   "setup",
		Short: "Install agit skills and hooks for supported runtimes (including omp / oh-my-pi)",
		RunE: func(cmd *cobra.Command, args []string) error {
			if setupCompletions != "" {
				script, err := install.GenerateCompletions(install.Shell(setupCompletions), "aggo")
				if err != nil {
					return exitcode.Wrap(exitcode.Usage, err)
				}
				if app.Flags.JSON {
					return app.EmitResult("setup", map[string]string{"shell": setupCompletions, "script": script}, nil)
				}
				fmt.Fprint(app.Out, script)
				return nil
			}
			if setupHooks || setupMCP || setupAgentsMD {
				var rtList []install.RuntimeTarget
				if setupRuntime != "" {
					rt, rerr := install.NormalizeRuntime(setupRuntime)
					if rerr != nil {
						return exitcode.Wrap(exitcode.Usage, rerr)
					}
					rtList = []install.RuntimeTarget{rt}
				}
				result := map[string]any{"dry_run": setupDryRun}
				if setupHooks {
					hRes, herr := install.InstallHooks(install.HookInstallOptions{Runtimes: rtList, DryRun: setupDryRun})
					if herr != nil {
						return herr
					}
					result["hooks"] = hRes
				}
				if setupMCP {
					mRes, merr := install.InstallMCP(install.MCPInstallOptions{Runtimes: rtList, DryRun: setupDryRun})
					if merr != nil {
						return merr
					}
					result["mcp"] = mRes
				}
				if setupAgentsMD {
					targetPath := setupAgentsPath
					if targetPath == "" {
						targetPath = "AGENTS.md"
					}
					mdRes, mderr := install.ApplyAgentsMD(targetPath, install.AgentsMDOptions{IncludePrivacy: true, IncludeMemory: true})
					if mderr != nil {
						return mderr
					}
					result["agents_md"] = mdRes
				}
				return app.EmitResult("setup", result, func() error {
					fmt.Fprintln(app.Out, "Configured requested integrations.")
					return nil
				})
			}
			var targets []adapter.Adapter
			if setupRuntime != "" {
				ad, err := adapter.Get(setupRuntime)
				if err != nil {
					return exitcode.Wrap(exitcode.Usage, err)
				}
				targets = []adapter.Adapter{ad}
			} else {
				for _, reg := range adapter.All() {
					ad := reg.Create()
					if ad.Capabilities().CanSetup {
						targets = append(targets, ad)
					}
				}
			}

			type setupItem struct {
				Runtime   string `json:"runtime"`
				SkillPath string `json:"skill_path,omitempty"`
				HookPath  string `json:"hook_path,omitempty"`
			}
			var installed []setupItem
			for _, ad := range targets {
				skillDir, err := ad.SkillDir()
				if err != nil || skillDir == "" {
					continue
				}
				if err := os.MkdirAll(skillDir, 0o755); err != nil {
					return err
				}
				skillFile := filepath.Join(skillDir, "SKILL.md")
				if err := os.WriteFile(skillFile, []byte(agitSkillDoc), 0o644); err != nil {
					return err
				}
				item := setupItem{
					Runtime:   ad.ID(),
					SkillPath: skillFile,
				}
				// First-class OMP extension/hook installation.
				if ad.ID() == omp.RuntimeID {
					if agentDir, err := omp.AgentDir(); err == nil {
						extDir := filepath.Join(agentDir, "extensions")
						if err := os.MkdirAll(extDir, 0o755); err == nil {
							hookFile := filepath.Join(extDir, "agit-hook.mjs")
							if err := os.WriteFile(hookFile, []byte(omp.ExtensionScript()), 0o644); err == nil {
								item.HookPath = hookFile
							}
						}
					}
				}
				installed = append(installed, item)
			}

			return app.EmitResult("setup", installed, func() error {
				tbl := ui.NewTable("RUNTIME", "SKILL", "HOOK / EXTENSION")
				for _, it := range installed {
					tbl.AddRow(it.Runtime, it.SkillPath, it.HookPath)
				}
				fmt.Fprint(app.Out, tbl.Render())
				return nil
			})
		},
	}
	setupCmd.Flags().StringVar(&setupRuntime, "runtime", "", "specific runtime to configure (e.g. omp, claude-code, codex, pi)")
	setupCmd.Flags().BoolVar(&setupHooks, "hooks", false, "install runtime hooks across supported runtimes")
	setupCmd.Flags().BoolVar(&setupMCP, "mcp", false, "register agit MCP server across supported runtimes")
	setupCmd.Flags().BoolVar(&setupAgentsMD, "agents-md", false, "insert or update managed agit section in AGENTS.md")
	setupCmd.Flags().StringVar(&setupAgentsPath, "agents-path", "AGENTS.md", "path to AGENTS.md")
	setupCmd.Flags().StringVar(&setupCompletions, "completions", "", "generate shell completions (bash, zsh, fish, powershell)")
	setupCmd.Flags().BoolVar(&setupDryRun, "dry-run", false, "preview integration changes without writing")

	var subskillsDir string
	var subskillsDryRun bool
	subskillsCmd := &cobra.Command{
		Use:   "subskills",
		Short: "Install built-in agit subskills",
		RunE: func(cmd *cobra.Command, args []string) error {
			dir := subskillsDir
			if dir == "" {
				home, _ := infra.AgitHome()
				dir = filepath.Join(home, "skills")
			}
			paths, err := install.InstallSubskills(dir, subskillsDryRun)
			if err != nil {
				return err
			}
			return app.EmitResult("setup subskills", map[string]any{
				"dir":     dir,
				"dry_run": subskillsDryRun,
				"paths":   paths,
			}, func() error {
				fmt.Fprintf(app.Out, "Installed %d subskill(s) in %s\n", len(paths), dir)
				return nil
			})
		},
	}
	subskillsCmd.Flags().StringVar(&subskillsDir, "dir", "", "destination directory for subskills")
	subskillsCmd.Flags().BoolVar(&subskillsDryRun, "dry-run", false, "preview subskill installation")
	setupCmd.AddCommand(subskillsCmd)
	root.AddCommand(setupCmd)

	// doctor
	var docStorage, docRepairLinks, docRepairStorage, docDeep bool
	doctorCmd := &cobra.Command{
		Use:   "doctor",
		Short: "Check agit local environment, Git runtime, signing keys, and registered adapters",
		RunE: func(cmd *cobra.Command, args []string) error {
			home, homeErr := infra.AgitHome()
			gitBin, gitErr := infra.GitBin()
			_, keyErr := meta.LoadOrGenerateKey()
			links, linksErr := store.List()
			caps := rc.RuntimeCapabilities()
			report := map[string]any{
				"agit_home":         home,
				"agit_home_ok":      homeErr == nil,
				"git_bin":           gitBin,
				"git_ok":            gitErr == nil,
				"signing_key_ok":    keyErr == nil,
				"adopted_links":     len(links),
				"links_ok":          linksErr == nil,
				"registered_count":  len(adapter.All()),
				"runtimes":          runtimeIDs(),
				"rc_capabilities":   caps,
				"rc_daemon_running": rc.IsRunning(),
				"storage_checked":   docStorage || docDeep,
				"deep":              docDeep,
			}
			if docStorage || docDeep {
				_, dictErr := privacy.OpenDictionaryAt(home)
				journal := storage.OpenStopJournal(filepath.Join(home, "stop-journal.json"))
				report["dictionary_ok"] = dictErr == nil
				report["pending_stop_journal"] = func() int { p, _ := journal.Pending(); return len(p) }()
			}
			if docRepairLinks || docRepairStorage {
				repaired := 0
				for _, l := range links {
					if _, serr := os.Stat(l.NativePath); serr == nil {
						repaired++
					}
				}
				report["verified_links"] = repaired
			}
			return app.EmitResult("doctor", report, func() error {
				fmt.Fprintf(app.Out, "agit_home:        %s (ok=%v)\n", home, homeErr == nil)
				fmt.Fprintf(app.Out, "git:              %s (ok=%v)\n", gitBin, gitErr == nil)
				fmt.Fprintf(app.Out, "ed25519 signing:  ok=%v\n", keyErr == nil)
				fmt.Fprintf(app.Out, "adopted sessions: %d\n", len(links))
				fmt.Fprintf(app.Out, "runtimes (%d):    %s\n", len(adapter.All()), strings.Join(runtimeIDs(), ", "))
				fmt.Fprintf(app.Out, "rc daemon:        running=%v\n", rc.IsRunning())
				return nil
			})
		},
	}
	doctorCmd.Flags().BoolVar(&docStorage, "storage", false, "verify storage layout, stop-journal, and redaction dictionary")
	doctorCmd.Flags().BoolVar(&docRepairLinks, "repair-links", false, "verify and repair adopted session links")
	doctorCmd.Flags().BoolVar(&docRepairStorage, "repair-storage", false, "verify and repair local storage metadata")
	doctorCmd.Flags().BoolVar(&docDeep, "deep", false, "run deep storage and integrity checks")
	root.AddCommand(doctorCmd)

	// hooks (hidden runtime hook endpoint)
	hooksCmd := &cobra.Command{
		Use:    "hooks",
		Short:  "Runtime hook receiver (invoked automatically by omp, claude-code, codex, pi, etc.)",
		Hidden: true,
	}
	var hookRuntime, hookSession, hookPath string
	stopHookCmd := &cobra.Command{
		Use:   "stop",
		Short: "Handle a runtime turn-completion stop hook",
		RunE: func(cmd *cobra.Command, args []string) error {
			var link *store.Link
			var err error
			if hookSession != "" {
				link, err = store.Get(hookSession)
			} else if hookPath != "" {
				link, err = store.FindByPath(hookPath)
			}
			if err != nil || link == nil {
				// Unadopted session: no-op exit 0 so hooks never disrupt the agent.
				return nil
			}
			ad, err := adapter.Get(link.Runtime)
			if err != nil {
				return nil
			}
			raw, err := os.ReadFile(link.NativePath)
			if err != nil {
				return nil
			}
			sess, err := ad.Parse(raw)
			if err != nil {
				return nil
			}
			rp, err := repo.Open(link.Owner, link.Repo)
			if err != nil || !rp.Exists() {
				return nil
			}
			_ = rp.Checkout(cmd.Context(), link.Branch)
			res, err := rp.CommitSession(cmd.Context(), repo.CommitOptions{
				Session: sess,
				Raw:     raw,
				Message: fmt.Sprintf("auto-save (%s hook)", link.Runtime),
				Author:  app.DefaultAuthor(),
			})
			if err == nil && res != nil {
				link.LastCommit = res.CommitHash
				link.LastTurnHash = res.Meta.HeadTurnHash
				_ = store.Upsert(*link)
			}
			return nil
		},
	}
	stopHookCmd.Flags().StringVar(&hookRuntime, "runtime", "", "source runtime")
	stopHookCmd.Flags().StringVar(&hookSession, "session", "", "session ID")
	stopHookCmd.Flags().StringVar(&hookPath, "path", "", "transcript path")
	hooksCmd.AddCommand(stopHookCmd)
	root.AddCommand(hooksCmd)

	// mcp (stdio JSON-RPC 2.0 MCP server)
	mcpCmd := &cobra.Command{
		Use:   "mcp",
		Short: "Run the stdio MCP server exposing agit tools to AI agents",
		RunE: func(cmd *cobra.Command, args []string) error {
			srv := buildMCPServer(app)
			return srv.Serve(cmd.Context(), app.In, app.Out)
		},
	}
	root.AddCommand(mcpCmd)

	// rc (Remote Control daemon)
	rcCmd := &cobra.Command{
		Use:   "rc",
		Short: "Manage the Remote Control daemon (agitd) for live remote supervision (including omp)",
	}
	var rcAddr string
	rcStartCmd := &cobra.Command{
		Use:   "start",
		Short: "Start the local RC HTTP/WebSocket daemon",
		RunE: func(cmd *cobra.Command, args []string) error {
			sup := rc.NewSupervisor()
			daemon := rc.NewDaemon(sup)
			ctx, cancel := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer cancel()
			if err := daemon.Start(ctx, rcAddr); err != nil {
				return err
			}
			fmt.Fprintf(app.Out, "agit rc daemon listening on %s\n", daemon.Addr())
			<-ctx.Done()
			return daemon.Stop()
		},
	}
	rcStartCmd.Flags().StringVar(&rcAddr, "addr", "127.0.0.1:0", "listen address (host:port)")
	rcCmd.AddCommand(rcStartCmd)

	rcCmd.AddCommand(&cobra.Command{
		Use:   "status",
		Short: "Show RC daemon status and supervised runtime capabilities",
		RunE: func(cmd *cobra.Command, args []string) error {
			state, _ := rc.ReadDaemonState()
			var safeState *rc.DaemonState
			if state != nil {
				cp := *state
				cp.AuthToken = ""
				safeState = &cp
			}
			running := rc.IsRunning()
			caps := rc.RuntimeCapabilities()
			return app.EmitResult("rc status", map[string]any{
				"running":      running,
				"state":        safeState,
				"capabilities": caps,
			}, func() error {
				fmt.Fprintf(app.Out, "RC Daemon running: %v\n", running)
				if state != nil {
					fmt.Fprintf(app.Out, "PID: %d  Addr: %s\n", state.PID, state.Addr)
				}
				tbl := ui.NewTable("RUNTIME", "AVAILABLE", "RESUME", "STEER")
				for _, c := range caps {
					tbl.AddRow(c.Runtime, fmt.Sprintf("%v", c.Available), fmt.Sprintf("%v", c.SupportsResume), fmt.Sprintf("%v", c.SupportsSteer))
				}
				fmt.Fprint(app.Out, tbl.Render())
				return nil
			})
		},
	})
	root.AddCommand(rcCmd)
	attachOpsSubcommands(hooksCmd, rcCmd, app)
}

func buildMCPServer(app *App) *mcp.Server {
	srv := mcp.NewServer("aggo", Version)
	registerUpstreamMCPTools(srv, app)
	RegisterAllMCPTools(srv, app)
	return srv
}
