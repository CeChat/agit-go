package commands

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/CeChat/agit-go/internal/domain/privacy"
	"github.com/CeChat/agit-go/internal/domain/repo"
	"github.com/CeChat/agit-go/internal/domain/secrets"
	"github.com/CeChat/agit-go/internal/exitcode"
	"github.com/CeChat/agit-go/internal/hub"
	"github.com/CeChat/agit-go/internal/infra"
	"github.com/CeChat/agit-go/internal/ui"
)

func attachSecuritySubcommands(root *cobra.Command, app *App) {
	// 1. share list / rm
	if shareCmd := findSubcommand(root, "share"); shareCmd != nil {
		if !hasSubcommand(shareCmd, "list") {
			shareCmd.AddCommand(&cobra.Command{
				Use:   "list",
				Short: "List active share links on Hub",
				Args:  cobra.NoArgs,
				RunE: func(cmd *cobra.Command, args []string) error {
					client, err := hub.NewClient(infra.HubURL())
					if err != nil {
						return exitcode.Wrap(exitcode.Network, err)
					}
					shares, err := client.ListShares(cmd.Context())
					if err != nil {
						return exitcode.Wrap(exitcode.Network, err)
					}
					return app.EmitResult("share list", shares, func() error {
						if len(shares) == 0 {
							fmt.Fprintln(app.Out, "No active shares.")
							return nil
						}
						tbl := ui.NewTable("SLUG", "URL", "EXPIRES")
						for _, s := range shares {
							tbl.AddRow(s.Slug, s.URL, s.ExpiresAt)
						}
						fmt.Fprint(app.Out, tbl.Render())
						return nil
					})
				},
			})
		}

		if !hasSubcommand(shareCmd, "rm") {
			shareCmd.AddCommand(&cobra.Command{
				Use:     "rm <slug>",
				Aliases: []string{"revoke", "remove"},
				Short:   "Revoke a share link on Hub",
				Args:    cobra.ExactArgs(1),
				RunE: func(cmd *cobra.Command, args []string) error {
					client, err := hub.NewClient(infra.HubURL())
					if err != nil {
						return exitcode.Wrap(exitcode.Network, err)
					}
					if err := client.RevokeShare(cmd.Context(), args[0]); err != nil {
						return exitcode.Wrap(exitcode.Network, err)
					}
					return app.EmitResult("share rm", map[string]any{
						"slug":    args[0],
						"revoked": true,
					}, func() error {
						fmt.Fprintf(app.Out, "Revoked share %s\n", args[0])
						return nil
					})
				},
			})
		}
	}

	// 2. secrets status / review / allow / unallow / block
	if secretsCmd := findSubcommand(root, "secrets"); secretsCmd != nil {
		if !hasSubcommand(secretsCmd, "status") {
			secretsCmd.AddCommand(&cobra.Command{
				Use:   "status",
				Short: "Show secret policy status, allowlist, blocklist, and review counts",
				Args:  cobra.NoArgs,
				RunE: func(cmd *cobra.Command, args []string) error {
					ps, err := secrets.OpenDefaultState()
					if err != nil {
						return err
					}
					st, err := ps.Status()
					if err != nil {
						return err
					}
					return app.EmitResult("secrets status", st, func() error {
						fmt.Fprintf(app.Out, "Allowlist entries: %d\n", st.AllowlistCount)
						fmt.Fprintf(app.Out, "Blocklist entries: %d\n", st.BlocklistCount)
						fmt.Fprintf(app.Out, "Pending reviews:   %d\n", st.PendingReviews)
						return nil
					})
				},
			})
		}

		if !hasSubcommand(secretsCmd, "review") {
			var reviewResolve, reviewNote, reviewStatus string
			reviewCmd := &cobra.Command{
				Use:   "review",
				Short: "List or resolve pending secret review items",
				Args:  cobra.NoArgs,
				RunE: func(cmd *cobra.Command, args []string) error {
					ps, err := secrets.OpenDefaultState()
					if err != nil {
						return err
					}
					if reviewResolve != "" {
						st := secrets.ReviewApproved
						if strings.EqualFold(reviewStatus, "rejected") || strings.EqualFold(reviewStatus, "reject") {
							st = secrets.ReviewBlocked
						}
						item, err := ps.ResolveReview(reviewResolve, st, reviewNote)
						if err != nil {
							return exitcode.Wrap(exitcode.Ref, err)
						}
						return app.EmitResult("secrets review", item, func() error {
							fmt.Fprintf(app.Out, "Resolved review %s -> %s\n", item.ID, item.Status)
							return nil
						})
					}
					items, err := ps.ListReviews(secrets.ReviewPending)
					if err != nil {
						return err
					}
					return app.EmitResult("secrets review", items, func() error {
						if len(items) == 0 {
							fmt.Fprintln(app.Out, "No pending secret reviews.")
							return nil
						}
						tbl := ui.NewTable("ID", "RULE", "SCOPE", "STATUS")
						for _, it := range items {
							tbl.AddRow(it.ID, it.RuleID, it.Scope, string(it.Status))
						}
						fmt.Fprint(app.Out, tbl.Render())
						return nil
					})
				},
			}
			reviewCmd.Flags().StringVar(&reviewResolve, "resolve", "", "review ID to resolve")
			reviewCmd.Flags().StringVar(&reviewStatus, "status", "approved", "resolution status: approved or rejected")
			reviewCmd.Flags().StringVar(&reviewNote, "note", "", "resolution note")
			secretsCmd.AddCommand(reviewCmd)
		}

		if !hasSubcommand(secretsCmd, "allow") {
			var allowScope, allowReason string
			allowCmd := &cobra.Command{
				Use:   "allow <value-or-hash>",
				Short: "Add a secret literal or hash to the local allowlist",
				Args:  cobra.ExactArgs(1),
				RunE: func(cmd *cobra.Command, args []string) error {
					ps, err := secrets.OpenDefaultState()
					if err != nil {
						return err
					}
					entry, err := ps.Allow(allowScope, args[0], allowReason)
					if err != nil {
						return err
					}
					return app.EmitResult("secrets allow", entry, func() error {
						fmt.Fprintf(app.Out, "Allowed secret entry %s (scope=%s)\n", entry.ID, entry.Scope)
						return nil
					})
				},
			}
			allowCmd.Flags().StringVar(&allowScope, "scope", secrets.ScopeGlobal, "policy scope (global or owner/repo)")
			allowCmd.Flags().StringVar(&allowReason, "reason", "", "reason for allowing")
			secretsCmd.AddCommand(allowCmd)
		}

		if !hasSubcommand(secretsCmd, "unallow") {
			secretsCmd.AddCommand(&cobra.Command{
				Use:   "unallow <id-or-value>",
				Short: "Remove an entry from the local secret allowlist",
				Args:  cobra.ExactArgs(1),
				RunE: func(cmd *cobra.Command, args []string) error {
					ps, err := secrets.OpenDefaultState()
					if err != nil {
						return err
					}
					removed, err := ps.Unallow(args[0])
					if err != nil {
						return err
					}
					return app.EmitResult("secrets unallow", map[string]any{
						"target":  args[0],
						"removed": removed,
					}, func() error {
						fmt.Fprintf(app.Out, "Removed=%v for %s\n", removed, args[0])
						return nil
					})
				},
			})
		}

		if !hasSubcommand(secretsCmd, "block") {
			blockCmd := &cobra.Command{
				Use:   "block",
				Short: "Manage custom blocked secret literals",
			}
			var blockScope, blockName string
			blockAdd := &cobra.Command{
				Use:   "add <value>",
				Short: "Add a literal secret to the blocklist",
				Args:  cobra.ExactArgs(1),
				RunE: func(cmd *cobra.Command, args []string) error {
					ps, err := secrets.OpenDefaultState()
					if err != nil {
						return err
					}
					entry, err := ps.Block(blockScope, blockName, args[0])
					if err != nil {
						return err
					}
					return app.EmitResult("secrets block add", entry, func() error {
						fmt.Fprintf(app.Out, "Blocked secret %s (scope=%s)\n", entry.ID, entry.Scope)
						return nil
					})
				},
			}
			blockAdd.Flags().StringVar(&blockScope, "scope", secrets.ScopeGlobal, "policy scope")
			blockAdd.Flags().StringVar(&blockName, "name", "custom-block", "rule name")
			blockCmd.AddCommand(blockAdd)

			var unblockScope string
			blockRm := &cobra.Command{
				Use:     "remove <id-or-value>",
				Aliases: []string{"rm"},
				Short:   "Remove a literal secret from the blocklist",
				Args:    cobra.ExactArgs(1),
				RunE: func(cmd *cobra.Command, args []string) error {
					ps, err := secrets.OpenDefaultState()
					if err != nil {
						return err
					}
					removed, err := ps.Unblock(unblockScope, args[0])
					if err != nil {
						return err
					}
					return app.EmitResult("secrets block remove", map[string]any{
						"target":  args[0],
						"removed": removed,
					}, func() error {
						fmt.Fprintf(app.Out, "Removed=%v for %s\n", removed, args[0])
						return nil
					})
				},
			}
			blockRm.Flags().StringVar(&unblockScope, "scope", secrets.ScopeGlobal, "policy scope")
			blockCmd.AddCommand(blockRm)

			secretsCmd.AddCommand(blockCmd)
		}
	}

	// 3. privacy mode / status / unlock / preview / access / policy
	if privCmd := findSubcommand(root, "privacy"); privCmd != nil {
		if !hasSubcommand(privCmd, "mode") {
			var remoteVis bool
			modeCmd := &cobra.Command{
				Use:   "mode <public|private|strict> [owner/repo@ref]",
				Short: "Evaluate or set publication privacy mode",
				Args:  cobra.RangeArgs(1, 2),
				RunE: func(cmd *cobra.Command, args []string) error {
					mode, err := privacy.ParseMode(args[0])
					if err != nil {
						return exitcode.Wrap(exitcode.Usage, err)
					}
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
					sess, err := rp.ShowSession(cmd.Context(), target.Branch)
					if err != nil {
						return err
					}
					findings := secrets.Default().ScanSession(sess)
					dec := privacy.Evaluate(findings, mode)
					if remoteVis {
						client, cerr := hub.NewClient(infra.HubURL())
						if cerr != nil {
							return exitcode.Wrap(exitcode.Network, cerr)
						}
						if verr := client.SetVisibilityExpected(cmd.Context(), target.Owner, target.Repo, string(mode), ""); verr != nil {
							return exitcode.Wrap(exitcode.Network, verr)
						}
					}
					return app.EmitResult("privacy mode", dec, func() error {
						fmt.Fprintf(app.Out, "Mode %s: %s (%s)\n", mode, dec.Action, dec.Reason)
						return nil
					})
				},
			}
			modeCmd.Flags().BoolVar(&remoteVis, "remote", false, "also update repository visibility on Hub")
			privCmd.AddCommand(modeCmd)
		}

		if !hasSubcommand(privCmd, "status") {
			var remoteVault bool
			var sessionID string
			statusCmd := &cobra.Command{
				Use:   "status [owner/repo@ref]",
				Short: "Show privacy policy and vault status for a session",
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
					sess, err := rp.ShowSession(cmd.Context(), target.Branch)
					if err != nil {
						return err
					}
					findings := secrets.Default().ScanSession(sess)
					dec := privacy.Evaluate(findings, privacy.ModePublic)
					var vaultResp *hub.SessionPrivacyResponse
					if remoteVault {
						client, cerr := hub.NewClient(infra.HubURL())
						if cerr != nil {
							return exitcode.Wrap(exitcode.Network, cerr)
						}
						sid := sessionID
						if sid == "" {
							sid = sess.ID
						}
						vaultResp, err = client.GetPrivacyVault(cmd.Context(), target.Owner, target.Repo, sid, "")
						if err != nil {
							return exitcode.Wrap(exitcode.Network, err)
						}
					}
					return app.EmitResult("privacy status", map[string]any{
						"owner":    target.Owner,
						"repo":     target.Repo,
						"branch":   target.Branch,
						"decision": dec,
						"findings": len(findings),
						"vault":    vaultResp,
					}, func() error {
						fmt.Fprintf(app.Out, "Privacy status (%s/%s@%s): %s (%d findings)\n",
							target.Owner, target.Repo, target.Branch, dec.Action, len(findings))
						return nil
					})
				},
			}
			statusCmd.Flags().BoolVar(&remoteVault, "remote", false, "query Hub privacy vault status")
			statusCmd.Flags().StringVar(&sessionID, "session", "", "session ID for Hub vault query")
			privCmd.AddCommand(statusCmd)
		}

		if !hasSubcommand(privCmd, "unlock") {
			var expectedAcct string
			unlockCmd := &cobra.Command{
				Use:   "unlock",
				Short: "Exchange viewing keys with Hub to unlock encrypted sessions",
				Args:  cobra.NoArgs,
				RunE: func(cmd *cobra.Command, args []string) error {
					client, err := hub.NewClient(infra.HubURL())
					if err != nil {
						return exitcode.Wrap(exitcode.Network, err)
					}
					res, err := client.ExchangeKeys(cmd.Context(), expectedAcct)
					if err != nil {
						return exitcode.Wrap(exitcode.Network, err)
					}
					return app.EmitResult("privacy unlock", res, func() error {
						fmt.Fprintln(app.Out, "Exchanged viewing keys with Hub.")
						return nil
					})
				},
			}
			unlockCmd.Flags().StringVar(&expectedAcct, "account-id", "", "expected Hub account ID")
			privCmd.AddCommand(unlockCmd)
		}

		if !hasSubcommand(privCmd, "preview") {
			var previewMode string
			previewCmd := &cobra.Command{
				Use:   "preview [owner/repo@ref]",
				Short: "Preview privacy redaction and publication findings",
				Args:  cobra.MaximumNArgs(1),
				RunE: func(cmd *cobra.Command, args []string) error {
					mode, err := privacy.ParseMode(previewMode)
					if err != nil {
						return exitcode.Wrap(exitcode.Usage, err)
					}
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
					sess, err := rp.ShowSession(cmd.Context(), target.Branch)
					if err != nil {
						return err
					}
					findings := secrets.Default().ScanSession(sess)
					dec := privacy.Evaluate(findings, mode)
					return app.EmitResult("privacy preview", map[string]any{
						"mode":     mode,
						"decision": dec,
						"findings": findings,
					}, func() error {
						fmt.Fprintf(app.Out, "Preview (%s): %s — %d finding(s)\n", mode, dec.Action, len(findings))
						return nil
					})
				},
			}
			previewCmd.Flags().StringVar(&previewMode, "mode", "public", "privacy mode: public, private, strict")
			privCmd.AddCommand(previewCmd)
		}

		if !hasSubcommand(privCmd, "access") {
			var accessSession, accessAgent string
			accessCmd := &cobra.Command{
				Use:   "access <grant|revoke> <owner/repo> <account-id>",
				Short: "Grant or revoke original-content access on Hub",
				Args:  cobra.ExactArgs(3),
				RunE: func(cmd *cobra.Command, args []string) error {
					op := strings.ToLower(strings.TrimSpace(args[0]))
					if op != "grant" && op != "revoke" {
						return exitcode.Wrap(exitcode.Usage, fmt.Errorf("expected grant or revoke, got %q", args[0]))
					}
					target, err := app.ResolveTarget(args[1])
					if err != nil {
						return err
					}
					client, err := hub.NewClient(infra.HubURL())
					if err != nil {
						return exitcode.Wrap(exitcode.Network, err)
					}
					gt := hub.GrantTarget{
						Scope:     "session",
						AgentID:   accessAgent,
						SessionID: accessSession,
					}
					goOp := hub.GrantOperation{
						Operation: op,
						AccountID: args[2],
					}
					var res *hub.GrantResult
					if op == "grant" {
						res, err = client.GrantAccess(cmd.Context(), target.Owner, target.Repo, accessAgent, hub.GrantMutation{Target: gt, Action: goOp})
					} else {
						res, err = client.RevokeAccess(cmd.Context(), target.Owner, target.Repo, accessAgent, gt, 0, 0, args[2], "")
					}
					if err != nil {
						return exitcode.Wrap(exitcode.Network, err)
					}
					return app.EmitResult("privacy access", res, func() error {
						fmt.Fprintf(app.Out, "%s access for %s on %s/%s\n", strings.Title(op), args[2], target.Owner, target.Repo)
						return nil
					})
				},
			}
			accessCmd.Flags().StringVar(&accessSession, "session", "", "session ID")
			accessCmd.Flags().StringVar(&accessAgent, "agent-id", "", "expected agent ID")
			privCmd.AddCommand(accessCmd)
		}

		if !hasSubcommand(privCmd, "policy") {
			var polRole, polVis, polMode string
			var polKey, polGrant bool
			policyCmd := &cobra.Command{
				Use:   "policy",
				Short: "Evaluate local access-control policy decision",
				Args:  cobra.NoArgs,
				RunE: func(cmd *cobra.Command, args []string) error {
					mode, err := privacy.ParseMode(polMode)
					if err != nil {
						return exitcode.Wrap(exitcode.Usage, err)
					}
					dec := privacy.EvaluateAccess(privacy.AccessRequest{
						Role:          privacy.AccessRole(polRole),
						Visibility:    privacy.SessionVisibility(polVis),
						PolicyMode:    mode,
						HasViewingKey: polKey,
						HasGrant:      polGrant,
					})
					return app.EmitResult("privacy policy", dec, func() error {
						fmt.Fprintf(app.Out, "Access allowed=%v (%s)\n", dec.Allowed, dec.Reason)
						return nil
					})
				},
			}
			policyCmd.Flags().StringVar(&polRole, "role", "viewer", "requester role: owner, collaborator, viewer")
			policyCmd.Flags().StringVar(&polVis, "visibility", "private", "session visibility: public, private")
			policyCmd.Flags().StringVar(&polMode, "mode", "private", "privacy mode: public, private, strict")
			policyCmd.Flags().BoolVar(&polKey, "has-key", false, "requester holds viewing key")
			policyCmd.Flags().BoolVar(&polGrant, "has-grant", false, "requester holds explicit grant")
			privCmd.AddCommand(policyCmd)
		}
	}
}

func readSecretFromStdin(r io.Reader) (string, error) {
	b, err := io.ReadAll(io.LimitReader(r, 1024*1024))
	if err != nil {
		return "", err
	}
	return strings.TrimRight(string(b), "\r\n"), nil
}
