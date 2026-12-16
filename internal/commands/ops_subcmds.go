package commands

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/CeChat/agit-go/internal/adapter"
	"github.com/CeChat/agit-go/internal/domain/repo"
	"github.com/CeChat/agit-go/internal/domain/storage"
	"github.com/CeChat/agit-go/internal/domain/store"
	"github.com/CeChat/agit-go/internal/exitcode"
	"github.com/CeChat/agit-go/internal/infra"
	"github.com/CeChat/agit-go/internal/protocol"
	"github.com/CeChat/agit-go/internal/rc"
	"github.com/CeChat/agit-go/internal/ui"
)

func attachOpsSubcommands(hooksCmd, rcCmd *cobra.Command, app *App) {
	// 1. hooks subcommands
	if hooksCmd != nil {
		var ingRuntime, ingSession, ingPath string
		ingestCmd := &cobra.Command{
			Use:   "ingest",
			Short: "Ingest a runtime session transcript hook payload",
			RunE: func(cmd *cobra.Command, args []string) error {
				return runHookSettle(cmd, app, ingRuntime, ingSession, ingPath)
			},
		}
		ingestCmd.Flags().StringVar(&ingRuntime, "runtime", "", "source runtime")
		ingestCmd.Flags().StringVar(&ingSession, "session", "", "session ID")
		ingestCmd.Flags().StringVar(&ingPath, "path", "", "transcript path")
		hooksCmd.AddCommand(ingestCmd)

		var setRuntime, setSession, setPath string
		settleCmd := &cobra.Command{
			Use:   "settle",
			Short: "Settle pending session changes from a runtime hook",
			RunE: func(cmd *cobra.Command, args []string) error {
				return runHookSettle(cmd, app, setRuntime, setSession, setPath)
			},
		}
		settleCmd.Flags().StringVar(&setRuntime, "runtime", "", "source runtime")
		settleCmd.Flags().StringVar(&setSession, "session", "", "session ID")
		settleCmd.Flags().StringVar(&setPath, "path", "", "transcript path")
		hooksCmd.AddCommand(settleCmd)

		hooksCmd.AddCommand(&cobra.Command{
			Use:   "recover",
			Short: "Recover pending hook stop-journal entries",
			RunE: func(cmd *cobra.Command, args []string) error {
				home, err := infra.AgitHome()
				if err != nil {
					return err
				}
				journal := storage.OpenStopJournal(filepath.Join(home, "stop-journal.json"))
				pending, _ := journal.Pending()
				return app.EmitResult("hooks recover", map[string]any{
					"pending": pending,
					"count":   len(pending),
				}, func() error {
					fmt.Fprintf(app.Out, "Pending hook stop-journal entries: %d\n", len(pending))
					return nil
				})
			},
		})

		var relaySession, relayPath string
		relayCmd := &cobra.Command{
			Use:   "relay",
			Short: "Relay a runtime hook event to the active RC daemon if running",
			RunE: func(cmd *cobra.Command, args []string) error {
				state, _ := rc.ReadDaemonState()
				if state == nil || !rc.IsRunning() {
					return nil
				}
				_, _ = io.ReadAll(io.LimitReader(app.In, 64*1024))
				_ = relaySession
				_ = relayPath
				return nil
			},
		}
		relayCmd.Flags().StringVar(&relaySession, "session", "", "session ID")
		relayCmd.Flags().StringVar(&relayPath, "path", "", "transcript path")
		hooksCmd.AddCommand(relayCmd)

		nativeRuntimes := []string{
			"claude-code", "codex", "opencode", "omp", "gemini", "pi", "antigravity",
		}
		for _, rt := range nativeRuntimes {
			runtimeName := rt
			var nSession, nPath string
			nativeCmd := &cobra.Command{
				Use:   "native-" + runtimeName,
				Short: fmt.Sprintf("Handle native %s runtime hook payload", runtimeName),
				RunE: func(cmd *cobra.Command, args []string) error {
					return runHookSettle(cmd, app, runtimeName, nSession, nPath)
				},
			}
			nativeCmd.Flags().StringVar(&nSession, "session", "", "session ID")
			nativeCmd.Flags().StringVar(&nPath, "path", "", "transcript path")
			hooksCmd.AddCommand(nativeCmd)
		}
	}

	// 2. rc subcommands
	if rcCmd != nil {
		var srcAdd, srcRuntime, srcHome, srcRm string
		sourcesCmd := &cobra.Command{
			Use:   "sources",
			Short: "List or manage registered RC runtime sources",
			RunE: func(cmd *cobra.Command, args []string) error {
				reg := rc.NewSourceRegistry()
				_ = reg.Load()
				if srcAdd != "" {
					if srcRuntime == "" {
						return exitcode.Wrap(exitcode.Usage, fmt.Errorf("--runtime is required with --add"))
					}
					list, err := reg.Add(srcAdd, srcRuntime, srcHome)
					if err != nil {
						return err
					}
					return app.EmitResult("rc sources", list, func() error {
						fmt.Fprintf(app.Out, "Added RC source %s (%s)\n", srcAdd, srcRuntime)
						return nil
					})
				}
				if srcRm != "" {
					list, err := reg.Remove(srcRm)
					if err != nil {
						return err
					}
					return app.EmitResult("rc sources", list, func() error {
						fmt.Fprintf(app.Out, "Removed RC source %s\n", srcRm)
						return nil
					})
				}
				list := reg.List()
				return app.EmitResult("rc sources", list, func() error {
					if len(list) == 0 {
						fmt.Fprintln(app.Out, "No RC sources registered.")
						return nil
					}
					tbl := ui.NewTable("SOURCE", "RUNTIME", "HOME")
					for _, s := range list {
						tbl.AddRow(s.SourceID, s.Runtime, s.HomePath)
					}
					fmt.Fprint(app.Out, tbl.Render())
					return nil
				})
			},
		}
		sourcesCmd.Flags().StringVar(&srcAdd, "add", "", "add a source ID")
		sourcesCmd.Flags().StringVar(&srcRuntime, "runtime", "", "runtime for --add")
		sourcesCmd.Flags().StringVar(&srcHome, "home", "", "home path for --add")
		sourcesCmd.Flags().StringVar(&srcRm, "rm", "", "remove a source ID")
		rcCmd.AddCommand(sourcesCmd)

		rcCmd.AddCommand(&cobra.Command{
			Use:   "local",
			Short: "Show local RC daemon state and supervised capabilities",
			RunE: func(cmd *cobra.Command, args []string) error {
				state, _ := rc.ReadDaemonState()
				var safeState *rc.DaemonState
				if state != nil {
					cp := *state
					cp.AuthToken = ""
					safeState = &cp
				}
				return app.EmitResult("rc local", map[string]any{
					"running": rc.IsRunning(),
					"state":   safeState,
				}, func() error {
					fmt.Fprintf(app.Out, "Local RC running: %v\n", rc.IsRunning())
					return nil
				})
			},
		})

		var cloudEnroll bool
		var cloudHub, cloudDeviceID, cloudToken string
		cloudCmd := &cobra.Command{
			Use:   "cloud",
			Short: "Inspect or enroll RC cloud relay state",
			RunE: func(cmd *cobra.Command, args []string) error {
				cs := rc.NewCloudStore()
				_ = cs.Load()
				if cloudEnroll {
					hubURL := cloudHub
					if hubURL == "" {
						hubURL = infra.HubURL()
					}
					st, err := cs.Enroll(hubURL, cloudDeviceID, cloudToken)
					if err != nil {
						return err
					}
					return app.EmitResult("rc cloud", st, func() error {
						fmt.Fprintf(app.Out, "Enrolled RC cloud device %s at %s\n", st.DeviceID, st.HubURL)
						return nil
					})
				}
				st := cs.Get()
				return app.EmitResult("rc cloud", st, func() error {
					fmt.Fprintf(app.Out, "Cloud enrolled=%v device=%s hub=%s\n", st.Enrolled, st.DeviceID, st.HubURL)
					return nil
				})
			},
		}
		cloudCmd.Flags().BoolVar(&cloudEnroll, "enroll", false, "enroll this device for RC cloud relay")
		cloudCmd.Flags().StringVar(&cloudHub, "hub", "", "Hub URL")
		cloudCmd.Flags().StringVar(&cloudDeviceID, "device-id", "", "device ID")
		cloudCmd.Flags().StringVar(&cloudToken, "token", "", "device enrollment token")
		rcCmd.AddCommand(cloudCmd)

		rcCmd.AddCommand(&cobra.Command{
			Use:   "revoke [device-id]",
			Short: "Revoke RC cloud relay enrollment",
			Args:  cobra.MaximumNArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				cs := rc.NewCloudStore()
				_ = cs.Load()
				deviceID := ""
				if len(args) > 0 {
					deviceID = args[0]
				}
				st, err := cs.Revoke(deviceID)
				if err != nil {
					return err
				}
				return app.EmitResult("rc revoke", st, func() error {
					fmt.Fprintf(app.Out, "Revoked RC cloud enrollment (enrolled=%v)\n", st.Enrolled)
					return nil
				})
			},
		})

		rcCmd.AddCommand(&cobra.Command{
			Use:   "grant <workspace-id> <command-head>",
			Short: "Grant persistent RC tool/command approval",
			Args:  cobra.ExactArgs(2),
			RunE: func(cmd *cobra.Command, args []string) error {
				gs := rc.NewGrantStore("")
				_ = gs.Load()
				list, err := gs.Grant(args[0], args[1])
				if err != nil {
					return err
				}
				return app.EmitResult("rc grant", map[string]any{
					"workspace_id": args[0],
					"head":         args[1],
					"grants":       list,
				}, func() error {
					fmt.Fprintf(app.Out, "Granted %q in workspace %s\n", args[1], args[0])
					return nil
				})
			},
		})

		rcCmd.AddCommand(&cobra.Command{
			Use:   "ungrant <workspace-id> <command-head>",
			Short: "Revoke persistent RC tool/command approval",
			Args:  cobra.ExactArgs(2),
			RunE: func(cmd *cobra.Command, args []string) error {
				gs := rc.NewGrantStore("")
				_ = gs.Load()
				removed, list, err := gs.Ungrant(args[0], args[1])
				if err != nil {
					return err
				}
				return app.EmitResult("rc ungrant", map[string]any{
					"workspace_id": args[0],
					"head":         args[1],
					"removed":      removed,
					"grants":       list,
				}, func() error {
					fmt.Fprintf(app.Out, "Ungranted %q in workspace %s (removed=%v)\n", args[1], args[0], removed)
					return nil
				})
			},
		})

		rcCmd.AddCommand(&cobra.Command{
			Use:   "grants [workspace-id]",
			Short: "List persistent RC approvals",
			Args:  cobra.MaximumNArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				gs := rc.NewGrantStore("")
				_ = gs.Load()
				wsID := ""
				if len(args) > 0 {
					wsID = args[0]
				}
				grants := gs.List(wsID)
				return app.EmitResult("rc grants", grants, func() error {
					if len(grants) == 0 {
						fmt.Fprintln(app.Out, "No RC grants recorded.")
						return nil
					}
					for ws, heads := range grants {
						fmt.Fprintf(app.Out, "%s: %s\n", ws, strings.Join(heads, ", "))
					}
					return nil
				})
			},
		})

		tunnelCmd := &cobra.Command{
			Use:   "tunnel",
			Short: "Manage RC WebSocket-to-TCP tunnels",
		}
		tunnelCmd.AddCommand(&cobra.Command{
			Use:   "list",
			Short: "List active RC tunnels",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				tm := rc.NewTunnelManager()
				list := tm.List()
				return app.EmitResult("rc tunnel list", list, func() error {
					if len(list) == 0 {
						fmt.Fprintln(app.Out, "No active tunnels.")
						return nil
					}
					for _, t := range list {
						fmt.Fprintf(app.Out, "%s\t%s\n", t.TunnelID, t.TargetTCP)
					}
					return nil
				})
			},
		})
		rcCmd.AddCommand(tunnelCmd)

		var landSession, landRepo, landTarget, landRuntime string
		landCmd := &cobra.Command{
			Use:   "land <workspace-id> <branch>",
			Short: "Land a supervised RC session onto a repository branch",
			Args:  cobra.ExactArgs(2),
			RunE: func(cmd *cobra.Command, args []string) error {
				ls := rc.NewLandingStore()
				_ = ls.Load()
				res, err := ls.Land(protocol.LandParams{
					Slug:    args[0],
					Branch:  args[1],
					Session: landSession,
					AgentID: landRepo,
					Runtime: landRuntime,
					Cwd:     landTarget,
				})
				if err != nil {
					return err
				}
				return app.EmitResult("rc land", res, func() error {
					fmt.Fprintf(app.Out, "Landed workspace %s onto %s\n", args[0], args[1])
					return nil
				})
			},
		}
		landCmd.Flags().StringVar(&landSession, "session", "", "session ID")
		landCmd.Flags().StringVar(&landRepo, "repo", "", "target repository (owner/repo)")
		landCmd.Flags().StringVar(&landTarget, "target-branch", "", "target branch")
		landCmd.Flags().StringVar(&landRuntime, "runtime", "claude-code", "runtime name")
		rcCmd.AddCommand(landCmd)
	}
}

func runHookSettle(cmd *cobra.Command, app *App, runtimeName, hookSession, hookPath string) error {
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
	rt := link.Runtime
	if rt == "" {
		rt = runtimeName
	}
	ad, err := adapter.Get(rt)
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
		Message: fmt.Sprintf("auto-save (%s hook)", rt),
		Author:  app.DefaultAuthor(),
	})
	if err == nil && res != nil {
		link.LastCommit = res.CommitHash
		link.LastTurnHash = res.Meta.HeadTurnHash
		_ = store.Upsert(*link)
	}
	return nil
}
