package commands

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/CeChat/agit-go/internal/exitcode"
	"github.com/CeChat/agit-go/internal/hub"
	"github.com/CeChat/agit-go/internal/infra"
)

type loginResultDTO struct {
	Hub              string     `json:"hub"`
	Username         string     `json:"username,omitempty"`
	Email            string     `json:"email,omitempty"`
	ExpiresAt        *time.Time `json:"expires_at,omitempty"`
	RefreshExpiresAt *time.Time `json:"refresh_expires_at,omitempty"`
	UpdatedAt        time.Time  `json:"updated_at"`
}

func toLoginResultDTO(cred *infra.Credential) loginResultDTO {
	if cred == nil {
		return loginResultDTO{}
	}
	return loginResultDTO{
		Hub:              cred.Hub,
		Username:         cred.Username,
		Email:            cred.Email,
		ExpiresAt:        cred.ExpiresAt,
		RefreshExpiresAt: cred.RefreshExpiresAt,
		UpdatedAt:        cred.UpdatedAt,
	}
}

func addAuthCommands(root *cobra.Command, app *App) {
	// login
	var loginHub, loginToken, loginUser string
	loginCmd := &cobra.Command{
		Use:   "login",
		Short: "Sign in to AgentGit Hub",
		RunE: func(cmd *cobra.Command, args []string) error {
			hubURL := loginHub
			if hubURL == "" {
				hubURL = infra.HubURL()
			}
			if loginToken != "" {
				cred := &infra.Credential{
					Hub:         hubURL,
					AccessToken: loginToken,
					Username:    loginUser,
					UpdatedAt:   time.Now().UTC(),
				}
				if err := infra.SaveCredential(cred); err != nil {
					return err
				}
				return app.EmitResult("login", toLoginResultDTO(cred), func() error {
					fmt.Fprintf(app.Out, "Signed in to %s\n", hubURL)
					return nil
				})
			}
			client, err := hub.NewClient(hubURL)
			if err != nil {
				return exitcode.Wrap(exitcode.Network, err)
			}
			start, err := client.StartDeviceLogin(cmd.Context())
			if err != nil {
				return exitcode.Wrap(exitcode.Network, err)
			}
			if !app.Flags.JSON {
				fmt.Fprintf(app.Out, "Open %s and enter code: %s\n", start.VerificationURI, start.UserCode)
				fmt.Fprintf(app.Out, "Waiting for browser authorization...\n")
			}
			interval := time.Duration(start.Interval) * time.Second
			if interval <= 0 {
				interval = 5 * time.Second
			}
			expires := time.Duration(start.ExpiresIn) * time.Second
			if expires <= 0 {
				expires = 10 * time.Minute
			}
			deadline := time.Now().Add(expires)
			var cred *infra.Credential
			for {
				cred, err = client.PollDeviceLogin(cmd.Context(), start.DeviceCode)
				if err == nil {
					break
				}
				if !errors.Is(err, hub.ErrAuthorizationPending) {
					return exitcode.Wrap(exitcode.Auth, err)
				}
				if time.Now().After(deadline) {
					return exitcode.Wrap(exitcode.Auth, errors.New("device login timed out waiting for authorization"))
				}
				timer := time.NewTimer(interval)
				select {
				case <-cmd.Context().Done():
					timer.Stop()
					return exitcode.Wrap(exitcode.Auth, cmd.Context().Err())
				case <-timer.C:
				}
			}
			if err := infra.SaveCredential(cred); err != nil {
				return err
			}
			return app.EmitResult("login", toLoginResultDTO(cred), func() error {
				fmt.Fprintf(app.Out, "Signed in to %s as %s\n", hubURL, cred.Username)
				return nil
			})
		},
	}
	loginCmd.Flags().StringVar(&loginHub, "hub", "", "Hub URL")
	loginCmd.Flags().StringVar(&loginToken, "token", "", "store an explicit access token")
	loginCmd.Flags().StringVar(&loginUser, "user", "", "username associated with token")
	root.AddCommand(loginCmd)

	// logout
	var logoutHub string
	logoutCmd := &cobra.Command{
		Use:   "logout",
		Short: "Sign out of AgentGit Hub",
		RunE: func(cmd *cobra.Command, args []string) error {
			hubURL := logoutHub
			if hubURL == "" {
				hubURL = infra.HubURL()
			}
			if err := infra.DeleteCredential(hubURL); err != nil {
				return err
			}
			return app.EmitResult("logout", map[string]string{"hub": hubURL}, func() error {
				fmt.Fprintf(app.Out, "Signed out of %s\n", hubURL)
				return nil
			})
		},
	}
	logoutCmd.Flags().StringVar(&logoutHub, "hub", "", "Hub URL")
	root.AddCommand(logoutCmd)

	// whoami
	var whoamiCheck bool
	whoamiCmd := &cobra.Command{
		Use:   "whoami",
		Short: "Show current signed-in identity",
		RunE: func(cmd *cobra.Command, args []string) error {
			hubURL := infra.HubURL()
			cred, err := infra.GetCredential(hubURL)
			if err != nil {
				return err
			}
			if cred == nil {
				return exitcode.Wrap(exitcode.Auth, fmt.Errorf("not logged in to %s; run `aggo login`", hubURL))
			}
			if whoamiCheck {
				client, err := hub.NewClient(hubURL)
				if err != nil {
					return exitcode.Wrap(exitcode.Network, err)
				}
				info, err := client.WhoAmI(cmd.Context())
				if err != nil {
					return exitcode.Wrap(exitcode.Auth, err)
				}
				return app.EmitResult("whoami", info, func() error {
					fmt.Fprintf(app.Out, "%s (%s) @ %s\n", info.Username, info.Email, hubURL)
					return nil
				})
			}
			return app.EmitResult("whoami", map[string]any{
				"hub":      hubURL,
				"username": cred.Username,
				"email":    cred.Email,
			}, func() error {
				user := cred.Username
				if user == "" {
					user = "(token)"
				}
				fmt.Fprintf(app.Out, "%s @ %s\n", user, hubURL)
				return nil
			})
		},
	}
	whoamiCmd.Flags().BoolVar(&whoamiCheck, "check", false, "verify credentials with Hub")
	root.AddCommand(whoamiCmd)

	// config
	configCmd := &cobra.Command{
		Use:   "config [key] [value]",
		Short: "Get or set agit configuration values",
		Args:  cobra.MaximumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := infra.LoadConfig()
			if err != nil {
				return err
			}
			if len(args) == 0 {
				return app.EmitResult("config", cfg, func() error {
					fmt.Fprintf(app.Out, "hub.url = %s\n", infra.HubURL())
					if cfg.DefaultRuntime != "" {
						fmt.Fprintf(app.Out, "default.runtime = %s\n", cfg.DefaultRuntime)
					}
					if cfg.DefaultRepo != "" {
						fmt.Fprintf(app.Out, "default.repo = %s\n", cfg.DefaultRepo)
					}
					fmt.Fprintf(app.Out, "auto_push = %v\n", cfg.AutoPush)
					for k, v := range cfg.Extra {
						fmt.Fprintf(app.Out, "%s = %s\n", k, v)
					}
					return nil
				})
			}
			key := strings.TrimSpace(args[0])
			if len(args) == 1 {
				val := getConfigKey(cfg, key)
				return app.EmitResult("config", map[string]string{"key": key, "value": val}, func() error {
					fmt.Fprintln(app.Out, val)
					return nil
				})
			}
			val := args[1]
			if err := setConfigKey(cfg, key, val); err != nil {
				return exitcode.Wrap(exitcode.Usage, err)
			}
			if err := infra.SaveConfig(cfg); err != nil {
				return err
			}
			return app.EmitResult("config", map[string]string{"key": key, "value": val}, func() error {
				fmt.Fprintf(app.Out, "%s = %s\n", key, val)
				return nil
			})
		},
	}
	root.AddCommand(configCmd)
}

func getConfigKey(cfg *infra.Config, key string) string {
	switch key {
	case "hub.url":
		if cfg.HubURL != "" {
			return cfg.HubURL
		}
		return infra.DefaultHubURL
	case "default.runtime":
		return cfg.DefaultRuntime
	case "default.repo":
		return cfg.DefaultRepo
	case "auto_push":
		return fmt.Sprintf("%v", cfg.AutoPush)
	default:
		if cfg.Extra != nil {
			return cfg.Extra[key]
		}
		return ""
	}
}

func setConfigKey(cfg *infra.Config, key, val string) error {
	switch key {
	case "hub.url":
		cfg.HubURL = val
	case "default.runtime":
		cfg.DefaultRuntime = val
	case "default.repo":
		cfg.DefaultRepo = val
	case "auto_push":
		switch strings.ToLower(val) {
		case "true", "1", "yes", "on":
			cfg.AutoPush = true
		case "false", "0", "no", "off":
			cfg.AutoPush = false
		default:
			return errors.New("auto_push must be true or false")
		}
	default:
		if cfg.Extra == nil {
			cfg.Extra = map[string]string{}
		}
		cfg.Extra[key] = val
	}
	return nil
}
