package commands

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/CeChat/agit-go/internal/adapter"
	"github.com/CeChat/agit-go/internal/adapter/omp"
	"github.com/CeChat/agit-go/internal/domain/meta"
	"github.com/CeChat/agit-go/internal/domain/repo"
	"github.com/CeChat/agit-go/internal/domain/secrets"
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
	var setupRuntime string
	setupCmd := &cobra.Command{
		Use:   "setup",
		Short: "Install agit skills and hooks for supported runtimes (including omp / oh-my-pi)",
		RunE: func(cmd *cobra.Command, args []string) error {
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
	root.AddCommand(setupCmd)

	// doctor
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
			running := rc.IsRunning()
			caps := rc.RuntimeCapabilities()
			return app.EmitResult("rc status", map[string]any{
				"running":      running,
				"state":        state,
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
}

func buildMCPServer(app *App) *mcp.Server {
	srv := mcp.NewServer("agit-go", Version)

	srv.RegisterTool(mcp.ToolDef{
		Name:        "agit_status",
		Description: "List all adopted agent sessions in the local agit store",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
	}, func(ctx context.Context, args json.RawMessage) (mcp.ToolResult, error) {
		links, err := store.List()
		if err != nil {
			return mcp.ErrorResult(err.Error()), nil
		}
		return mcp.JSONResult(links), nil
	})

	srv.RegisterTool(mcp.ToolDef{
		Name:        "agit_discover",
		Description: "Discover native sessions on disk for a runtime (e.g. omp, claude-code, codex, pi) or all runtimes",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{"runtime": map[string]any{"type": "string"}}},
	}, func(ctx context.Context, args json.RawMessage) (mcp.ToolResult, error) {
		var p struct {
			Runtime string `json:"runtime"`
		}
		_ = json.Unmarshal(args, &p)
		var out []adapter.SessionRef
		if p.Runtime != "" {
			ad, err := adapter.Get(p.Runtime)
			if err != nil {
				return mcp.ErrorResult(err.Error()), nil
			}
			out, _ = ad.Discover()
		} else {
			for _, reg := range adapter.All() {
				items, _ := reg.Create().Discover()
				out = append(out, items...)
			}
		}
		return mcp.JSONResult(out), nil
	})

	srv.RegisterTool(mcp.ToolDef{
		Name:        "agit_scan",
		Description: "Scan a saved session ref (owner/repo@branch) for secrets",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{"ref": map[string]any{"type": "string"}}, "required": []string{"ref"}},
	}, func(ctx context.Context, args json.RawMessage) (mcp.ToolResult, error) {
		var p struct {
			Ref string `json:"ref"`
		}
		if err := json.Unmarshal(args, &p); err != nil || p.Ref == "" {
			return mcp.ErrorResult("ref is required"), nil
		}
		target, err := app.ResolveTarget(p.Ref)
		if err != nil {
			return mcp.ErrorResult(err.Error()), nil
		}
		rp, err := repo.Open(target.Owner, target.Repo)
		if err != nil {
			return mcp.ErrorResult(err.Error()), nil
		}
		sess, err := rp.ShowSession(ctx, target.Branch)
		if err != nil {
			return mcp.ErrorResult(err.Error()), nil
		}
		findings := secrets.Default().ScanSession(sess)
		return mcp.JSONResult(map[string]any{"count": len(findings), "findings": findings}), nil
	})

	return srv
}
