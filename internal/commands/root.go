// Package commands implements the Cobra CLI subcommands for aggo.
package commands

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/CeChat/agit-go/internal/adapter"
	"github.com/CeChat/agit-go/internal/domain/refs"
	"github.com/CeChat/agit-go/internal/domain/store"
	"github.com/CeChat/agit-go/internal/domain/workspace"
	"github.com/CeChat/agit-go/internal/exitcode"
	"github.com/CeChat/agit-go/internal/infra"
	"github.com/CeChat/agit-go/internal/tui"
	"github.com/CeChat/agit-go/internal/ui"
)

// Version is the build version of aggo.
var Version = "0.3.5"

// GlobalFlags holds CLI-wide output and interaction flags.
type GlobalFlags struct {
	JSON    bool
	NoColor bool
	Yes     bool
	Quiet   bool
	TUI     bool
	NoTUI   bool
}

// App carries shared CLI state and I/O streams.
type App struct {
	Flags       GlobalFlags
	Out         io.Writer
	ErrOut      io.Writer
	In          io.Reader
	jsonEmitted bool
}

// NewApp returns an App connected to standard streams.
func NewApp() *App {
	return &App{
		Out:    os.Stdout,
		ErrOut: os.Stderr,
		In:     os.Stdin,
	}
}

// Theme returns the active UI theme honoring flags and environment.
func (a *App) Theme() *ui.Theme {
	if a.Flags.NoColor || a.Flags.JSON {
		return ui.PlainTheme()
	}
	if f, ok := a.Out.(*os.File); ok {
		return ui.NewTheme(f)
	}
	return ui.PlainTheme()
}

// EmitResult writes either a structured JSON envelope (when --json is set) or runs plainFn.
func (a *App) EmitResult(cmdName string, data any, plainFn func() error) error {
	if a.Flags.JSON {
		a.jsonEmitted = true
		return ui.EmitJSON(a.Out, cmdName, exitcode.Ok, data, "")
	}
	if plainFn != nil {
		return plainFn()
	}
	return nil
}

// EmitJSONError writes a single structured JSON error envelope (with optional data)
// and marks JSON output as already emitted so Execute() will not emit a duplicate envelope.
func (a *App) EmitJSONError(cmdName string, code exitcode.Code, data any, errMsg string) error {
	a.jsonEmitted = true
	return ui.EmitJSON(a.Out, cmdName, code, data, errMsg)
}

// ResolveTarget resolves an explicit ref string or falls back to the current workspace binding.
func (a *App) ResolveTarget(target string) (refs.Ref, error) {
	if strings.TrimSpace(target) != "" {
		r, err := refs.Parse(target)
		if err != nil {
			return refs.Ref{}, exitcode.Wrap(exitcode.Ref, err)
		}
		if r.Owner != "" && r.Repo != "" {
			if r.Branch == "" {
				r.Branch = "main"
			}
			return r, nil
		}
		// Partial ref like @branch: resolve owner/repo from workspace.
		cwd, _ := os.Getwd()
		if b, err := workspace.Resolve(cwd); err == nil && b != nil {
			r.Owner = b.Owner
			r.Repo = b.Repo
			if r.Branch == "" {
				r.Branch = b.PinnedBranch
			}
			if r.Branch == "" {
				r.Branch = "main"
			}
			return r, nil
		}
		return refs.Ref{}, exitcode.Wrap(exitcode.Ref, fmt.Errorf("cannot resolve repository for %q; specify owner/repo@branch", target))
	}

	cwd, err := os.Getwd()
	if err != nil {
		return refs.Ref{}, err
	}
	b, err := workspace.Resolve(cwd)
	if err != nil {
		return refs.Ref{}, err
	}
	if b != nil {
		branch := b.PinnedBranch
		if branch == "" {
			branch = "main"
		}
		return refs.Ref{Owner: b.Owner, Repo: b.Repo, Branch: branch}, nil
	}
	if cfg, err := infra.LoadConfig(); err == nil && cfg.DefaultRepo != "" {
		r, err := refs.Parse(cfg.DefaultRepo)
		if err == nil && r.Owner != "" && r.Repo != "" {
			if r.Branch == "" {
				r.Branch = "main"
			}
			return r, nil
		}
	}
	return refs.Ref{}, exitcode.Wrap(exitcode.Precondition, errors.New("no target repository specified and current directory is not bound; pass owner/repo@branch or run `aggo init`"))
}

// DefaultAuthor resolves the commit author from saved credentials or environment.
func (a *App) DefaultAuthor() string {
	if cred, err := infra.GetCredential(infra.HubURL()); err == nil && cred != nil && cred.Username != "" {
		return cred.Username
	}
	if u := strings.TrimSpace(os.Getenv("AGIT_USER")); u != "" {
		return u
	}
	if u := strings.TrimSpace(os.Getenv("USER")); u != "" {
		return u
	}
	return "local"
}

// NewRootCmd constructs the complete aggo Cobra command tree.
func NewRootCmd(app *App) *cobra.Command {
	root := &cobra.Command{
		Use:           "aggo",
		Short:         "Lossless version control for every AI agent session (Go rewrite with OMP support)",
		Long:          "aggo puts Git-backed snapshots, branches, diffs, secret scanning, and cross-runtime resume on top of AI coding agent sessions (including omp / oh-my-pi, Claude Code, Codex, OpenCode, Pi, Gemini CLI, and Antigravity CLI).",
		Version:       Version,
		SilenceUsage:  true,
		SilenceErrors: true,
		PersistentPreRun: func(cmd *cobra.Command, args []string) {
			if app.Flags.NoColor {
				_ = os.Setenv("NO_COLOR", "1")
			}
			if app.Flags.Yes {
				_ = os.Setenv("AGIT_YES", "1")
			}
			if app.Flags.Quiet {
				_ = os.Setenv("AGIT_QUIET", "1")
			}
			if app.Flags.TUI {
				_ = os.Setenv("AGIT_TUI", "1")
			}
			if app.Flags.NoTUI || app.Flags.JSON {
				_ = os.Setenv("AGIT_TUI", "0")
			}
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			return runInteractiveHome(cmd.Context(), app)
		},
	}

	pf := root.PersistentFlags()
	pf.BoolVar(&app.Flags.JSON, "json", false, "emit structured JSON output")
	pf.BoolVar(&app.Flags.NoColor, "no-color", false, "disable ANSI colors")
	pf.BoolVarP(&app.Flags.Yes, "yes", "y", false, "assume yes for prompts")
	pf.BoolVarP(&app.Flags.Quiet, "quiet", "q", false, "suppress non-essential output")
	pf.BoolVar(&app.Flags.TUI, "tui", false, "enable interactive TUI")
	pf.BoolVar(&app.Flags.NoTUI, "no-tui", false, "disable interactive TUI")

	root.SetOut(app.Out)
	root.SetErr(app.ErrOut)
	root.SetIn(app.In)

	// Register command groups
	addAuthCommands(root, app)
	addRepoCommands(root, app)
	addSessionCommands(root, app)
	addInspectCommands(root, app)
	addMergeRemoteCommands(root, app)
	addSecurityCommands(root, app)
	addOpsCommands(root, app)
	addRunSwitchCommands(root, app)
	addViewContextCommands(root, app)
	addAnalyticsOpsCommands(root, app)
	addHubCollabCommands(root, app)

	return root
}

func runInteractiveHome(ctx context.Context, app *App) error {
	links, err := store.List()
	if err != nil {
		return err
	}
	if app.Flags.JSON {
		return app.EmitResult("aggo", map[string]any{
			"links":    links,
			"runtimes": runtimeIDs(),
		}, nil)
	}
	if len(links) == 0 {
		fmt.Fprintln(app.Out, "No adopted sessions yet.")
		fmt.Fprintln(app.Out, "  aggo import --from omp <session-id>   adopt an OMP session")
		fmt.Fprintln(app.Out, "  aggo setup --runtime omp              install OMP skill & hook")
		fmt.Fprintln(app.Out, "  aggo --help                           see all commands")
		return nil
	}
	var refsList []adapter.SessionRef
	for _, l := range links {
		refsList = append(refsList, adapter.SessionRef{
			ID:        l.SessionID,
			Runtime:   l.Runtime,
			Path:      l.NativePath,
			Cwd:       l.Cwd,
			Title:     fmt.Sprintf("%s/%s@%s", l.Owner, l.Repo, l.Branch),
			UpdatedAt: l.UpdatedAt,
		})
	}
	if app.Flags.NoTUI || !ui.IsTTY(os.Stdout) {
		tbl := ui.NewTable("SESSION", "RUNTIME", "TARGET", "CWD")
		for _, l := range links {
			tbl.AddRow(l.SessionID, l.Runtime, fmt.Sprintf("%s/%s@%s", l.Owner, l.Repo, l.Branch), l.Cwd)
		}
		fmt.Fprint(app.Out, tbl.Render())
		return nil
	}
	chosen, err := tui.PickSession(refsList)
	if err != nil {
		if errors.Is(err, tui.ErrCancelled) {
			return nil
		}
		return err
	}
	fmt.Fprintf(app.Out, "Selected %s (%s)\n", chosen.ID, chosen.Title)
	return nil
}

func runtimeIDs() []string {
	all := adapter.All()
	out := make([]string, 0, len(all))
	for _, r := range all {
		out = append(out, r.ID)
	}
	return out
}

// Execute runs the CLI and returns the semantic exit code.
func Execute() int {
	app := NewApp()
	root := NewRootCmd(app)
	err := root.Execute()
	if err == nil {
		return exitcode.Ok.Int()
	}
	code := exitcode.Failure
	var catErr *exitcode.CategorizedError
	if errors.As(err, &catErr) {
		code = catErr.Code
	}
	if app.Flags.JSON {
		if !app.jsonEmitted {
			_ = ui.EmitJSON(app.Out, "aggo", code, nil, err.Error())
		}
	} else {
		fmt.Fprintf(app.ErrOut, "error: %v\n", err)
	}
	return code.Int()
}
