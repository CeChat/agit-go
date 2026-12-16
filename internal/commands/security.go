package commands

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/CeChat/agit-go/internal/domain/privacy"
	"github.com/CeChat/agit-go/internal/domain/redact"
	"github.com/CeChat/agit-go/internal/domain/repo"
	"github.com/CeChat/agit-go/internal/domain/secrets"
	"github.com/CeChat/agit-go/internal/exitcode"
	"github.com/CeChat/agit-go/internal/ui"
)

func addSecurityCommands(root *cobra.Command, app *App) {
	// scan
	var scanFailOnFind bool
	scanCmd := &cobra.Command{
		Use:   "scan [owner/repo@ref]",
		Short: "Scan a saved session for secrets and high-entropy credentials",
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
			sess, err := rp.ShowSession(cmd.Context(), target.Branch)
			if err != nil {
				return err
			}
			var custom []string
			if v, verr := privacy.OpenVault(); verr == nil {
				custom, _ = v.Values()
			}
			scanner, err := secrets.New(secrets.Options{CustomSecrets: custom})
			if err != nil {
				return err
			}
			findings := scanner.ScanSession(sess)
			payload := map[string]any{
				"count":    len(findings),
				"findings": findings,
			}
			renderPlain := func() error {
				if len(findings) == 0 {
					fmt.Fprintln(app.Out, "No secrets detected.")
					return nil
				}
				tbl := ui.NewTable("RULE", "SEVERITY", "LINE", "MASKED")
				for _, f := range findings {
					tbl.AddRow(f.RuleID, string(f.Severity), fmt.Sprintf("%d", f.Line), f.Masked)
				}
				fmt.Fprint(app.Out, tbl.Render())
				return nil
			}
			if scanFailOnFind && len(findings) > 0 {
				policyErr := fmt.Errorf("detected %d secret finding(s)", len(findings))
				if app.Flags.JSON {
					if err := app.EmitJSONError("scan", exitcode.Policy, payload, policyErr.Error()); err != nil {
						return err
					}
				} else if err := renderPlain(); err != nil {
					return err
				}
				return exitcode.Wrap(exitcode.Policy, policyErr)
			}
			return app.EmitResult("scan", payload, renderPlain)
		},
	}
	scanCmd.Flags().BoolVar(&scanFailOnFind, "fail", false, "exit with policy code (7) when secrets are found")
	root.AddCommand(scanCmd)

	// share (creates a WebCrypto-compatible AES-256-GCM encrypted privacy envelope)
	var shareOut string
	var shareRedact bool
	shareCmd := &cobra.Command{
		Use:   "share [owner/repo@ref]",
		Short: "Encrypt a session into a WebCrypto-compatible AES-256-GCM privacy envelope",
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
			sess, err := rp.ShowSession(cmd.Context(), target.Branch)
			if err != nil {
				return err
			}
			if shareRedact {
				sess, _ = redact.Default().RedactSession(sess)
			}
			plaintext, err := json.Marshal(sess)
			if err != nil {
				return err
			}
			key, err := privacy.GenerateKey()
			if err != nil {
				return err
			}
			aad := []byte(fmt.Sprintf("%s/%s@%s", target.Owner, target.Repo, target.Branch))
			env, err := privacy.EncryptEnvelope(plaintext, key, aad)
			if err != nil {
				return err
			}
			frag, err := privacy.EncodeKeyFragment(key)
			if err != nil {
				return err
			}
			if shareOut != "" {
				b, _ := json.MarshalIndent(env, "", "  ")
				if err := os.WriteFile(shareOut, append(b, '\n'), 0o600); err != nil {
					return err
				}
			}
			return app.EmitResult("share", map[string]any{
				"envelope":     env,
				"key_fragment": frag,
				"output_file":  shareOut,
			}, func() error {
				fmt.Fprintf(app.Out, "Encrypted %s/%s@%s (AES-256-GCM, key_id=%s)\n",
					target.Owner, target.Repo, target.Branch, env.KeyID)
				if shareOut != "" {
					fmt.Fprintf(app.Out, "Envelope saved to: %s\n", shareOut)
				}
				fmt.Fprintf(app.Out, "Key fragment: #%s\n", frag)
				return nil
			})
		},
	}
	shareCmd.Flags().StringVarP(&shareOut, "output", "o", "", "write encrypted envelope JSON to file")
	shareCmd.Flags().BoolVar(&shareRedact, "redact", true, "redact secrets and paths before encrypting")
	root.AddCommand(shareCmd)

	// secrets vault
	secretsCmd := &cobra.Command{
		Use:   "secrets",
		Short: "Manage user-registered low-entropy secrets in the encrypted local vault",
	}
	var secretStdin bool
	secretsAddCmd := &cobra.Command{
		Use:   "add <label> [value]",
		Short: "Add a secret to the encrypted local vault",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			var val string
			if secretStdin {
				var rerr error
				val, rerr = readSecretFromStdin(app.In)
				if rerr != nil {
					return rerr
				}
			} else if len(args) == 2 {
				val = args[1]
			} else {
				return exitcode.Wrap(exitcode.Usage, fmt.Errorf("secret value or --stdin is required"))
			}
			v, err := privacy.OpenVault()
			if err != nil {
				return err
			}
			if _, err := v.Add(args[0], val); err != nil {
				return err
			}
			return app.EmitResult("secrets add", map[string]string{"label": args[0]}, func() error {
				fmt.Fprintf(app.Out, "Added secret %q to local vault\n", args[0])
				return nil
			})
		},
	}
	secretsAddCmd.Flags().BoolVar(&secretStdin, "stdin", false, "read secret value from standard input")
	secretsCmd.AddCommand(secretsAddCmd)
	secretsCmd.AddCommand(&cobra.Command{
		Use:   "list",
		Short: "List registered secret labels (values stay hidden)",
		RunE: func(cmd *cobra.Command, args []string) error {
			v, err := privacy.OpenVault()
			if err != nil {
				return err
			}
			entries, err := v.List()
			if err != nil {
				return err
			}
			return app.EmitResult("secrets list", entries, func() error {
				if len(entries) == 0 {
					fmt.Fprintln(app.Out, "Vault is empty.")
					return nil
				}
				tbl := ui.NewTable("LABEL", "ADDED")
				for _, e := range entries {
					tbl.AddRow(e.Label, e.CreatedAt.Format("2006-01-02T15:04:05Z"))
				}
				fmt.Fprint(app.Out, tbl.Render())
				return nil
			})
		},
	})
	secretsCmd.AddCommand(&cobra.Command{
		Use:   "remove <label>",
		Short: "Remove a secret from the local vault",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			v, err := privacy.OpenVault()
			if err != nil {
				return err
			}
			removed, err := v.Remove(args[0])
			if err != nil {
				return err
			}
			return app.EmitResult("secrets remove", map[string]any{"label": args[0], "removed": removed}, func() error {
				if removed {
					fmt.Fprintf(app.Out, "Removed secret %q\n", args[0])
				} else {
					fmt.Fprintf(app.Out, "Secret %q not found\n", args[0])
				}
				return nil
			})
		},
	})
	root.AddCommand(secretsCmd)

	// privacy
	var privacyMode string
	privacyCmd := &cobra.Command{
		Use:   "privacy [owner/repo@ref]",
		Short: "Evaluate fail-closed privacy policy for a session",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			mode, err := privacy.ParseMode(privacyMode)
			if err != nil {
				return exitcode.Wrap(exitcode.Usage, err)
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
			sess, err := rp.ShowSession(cmd.Context(), target.Branch)
			if err != nil {
				return err
			}
			findings := secrets.Default().ScanSession(sess)
			dec := privacy.Evaluate(findings, mode)
			return app.EmitResult("privacy", dec, func() error {
				fmt.Fprintf(app.Out, "Policy (%s): %s — %s (%d findings)\n", mode, dec.Action, dec.Reason, len(findings))
				return nil
			})
		},
	}
	privacyCmd.Flags().StringVar(&privacyMode, "mode", "public", "privacy mode: public, private, strict")
	root.AddCommand(privacyCmd)
	attachSecuritySubcommands(root, app)
}
