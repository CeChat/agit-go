package commands

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/CeChat/agit-go/internal/adapter"
	"github.com/CeChat/agit-go/internal/domain/redact"
	"github.com/CeChat/agit-go/internal/domain/repo"
	"github.com/CeChat/agit-go/internal/domain/turn"
	"github.com/CeChat/agit-go/internal/exitcode"
	"github.com/CeChat/agit-go/internal/tui"
	"github.com/CeChat/agit-go/internal/ui"
)

func addViewContextCommands(root *cobra.Command, app *App) {
	// view
	var viewTurn int
	var viewPlain bool
	viewCmd := &cobra.Command{
		Use:   "view [owner/repo@ref]",
		Short: "View a saved session in the scrollable TUI viewer or plain formatted output",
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
			sess, err := rp.ShowSession(cmd.Context(), target.GitRev())
			if err != nil {
				return err
			}

			turnNum := viewTurn
			if turnNum == 0 && target.Turn > 0 {
				turnNum = target.Turn
			}
			displaySess := sess
			if turnNum > 0 {
				turns := turn.Split(sess)
				if turnNum < 1 || turnNum > len(turns) {
					return exitcode.Wrap(exitcode.Ref, fmt.Errorf("turn #%d out of range (session has %d turns)", turnNum, len(turns)))
				}
				cp := *sess
				cp.Events = turns[turnNum-1].Events
				displaySess = &cp
			}

			if app.Flags.JSON {
				return app.EmitResult("view", map[string]any{
					"owner":   target.Owner,
					"repo":    target.Repo,
					"ref":     target.GitRev(),
					"turn":    turnNum,
					"session": displaySess,
				}, nil)
			}

			if viewPlain || app.Flags.NoTUI || !isTTYWriter(app.Out) {
				return tui.ViewSessionPlain(app.Out, displaySess)
			}
			return tui.ViewSession(displaySess)
		},
	}
	viewCmd.Flags().IntVar(&viewTurn, "turn", 0, "view only a specific 1-based turn number")
	viewCmd.Flags().BoolVar(&viewPlain, "plain", false, "force plain non-interactive transcript output")
	root.AddCommand(viewCmd)

	// context
	var contextMaxTurns int
	var contextRedact bool
	contextCmd := &cobra.Command{
		Use:   "context [owner/repo@ref]",
		Short: "Emit a compact, LLM-ready context handoff block for another agent",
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
			sess, err := rp.ShowSession(cmd.Context(), target.GitRev())
			if err != nil {
				return err
			}
			if contextRedact {
				sess, _ = redact.Default().RedactSession(sess)
			}

			turns := turn.Split(sess)
			totalTurns := len(turns)
			selected := turns
			if contextMaxTurns > 0 && len(turns) > contextMaxTurns {
				selected = turns[len(turns)-contextMaxTurns:]
			}

			fileTouches := collectSessionFiles(turns, "")
			files := make([]string, 0, len(fileTouches))
			for _, f := range fileTouches {
				files = append(files, f.Path)
			}

			type turnSummary struct {
				Index     int      `json:"index"`
				Timestamp string   `json:"timestamp,omitempty"`
				Prompt    string   `json:"prompt,omitempty"`
				Reply     string   `json:"reply,omitempty"`
				Tools     []string `json:"tools,omitempty"`
				Files     []string `json:"files,omitempty"`
			}

			var summaries []turnSummary
			for _, t := range selected {
				summaries = append(summaries, turnSummary{
					Index:     t.Index,
					Timestamp: t.Timestamp,
					Prompt:    extractTurnPrompt(t),
					Reply:     extractTurnReply(t),
					Tools:     extractTurnTools(t),
					Files:     extractTurnFiles(t),
				})
			}

			title := sess.Title
			if title == "" {
				title = sess.Gist(80)
			}

			var md strings.Builder
			fmt.Fprintf(&md, "# AgentGit Context Handoff\n\n")
			fmt.Fprintf(&md, "- **Repository:** `%s/%s@%s`\n", target.Owner, target.Repo, target.GitRev())
			fmt.Fprintf(&md, "- **Session:** `%s` (%s)\n", sess.ID, sess.Runtime)
			if sess.Model != "" {
				fmt.Fprintf(&md, "- **Model:** `%s`\n", sess.Model)
			}
			if sess.Cwd != "" {
				fmt.Fprintf(&md, "- **Working Directory:** `%s`\n", sess.Cwd)
			}
			if title != "" {
				fmt.Fprintf(&md, "- **Title:** %s\n", title)
			}
			fmt.Fprintf(&md, "- **Turns:** %d (showing %d)\n", totalTurns, len(summaries))
			if len(files) > 0 {
				fmt.Fprintf(&md, "\n## Touched Files\n\n")
				for _, p := range files {
					fmt.Fprintf(&md, "- `%s`\n", p)
				}
			}
			if len(summaries) > 0 {
				fmt.Fprintf(&md, "\n## Recent Turns\n")
				for _, ts := range summaries {
					fmt.Fprintf(&md, "\n### Turn #%d\n", ts.Index)
					if ts.Prompt != "" {
						fmt.Fprintf(&md, "**User:** %s\n", strings.TrimSpace(ts.Prompt))
					}
					if len(ts.Tools) > 0 {
						fmt.Fprintf(&md, "**Tools:** %s\n", strings.Join(ts.Tools, ", "))
					}
					if len(ts.Files) > 0 {
						fmt.Fprintf(&md, "**Files:** %s\n", strings.Join(ts.Files, ", "))
					}
					if ts.Reply != "" {
						fmt.Fprintf(&md, "**Assistant:** %s\n", strings.TrimSpace(ts.Reply))
					}
				}
			}

			block := md.String()
			return app.EmitResult("context", map[string]any{
				"owner":          target.Owner,
				"repo":           target.Repo,
				"ref":            target.GitRev(),
				"session_id":     sess.ID,
				"runtime":        sess.Runtime,
				"model":          sess.Model,
				"cwd":            sess.Cwd,
				"title":          title,
				"total_turns":    totalTurns,
				"included_turns": len(summaries),
				"redacted":       contextRedact,
				"files":          files,
				"turns":          summaries,
				"markdown":       block,
			}, func() error {
				_, err := io.WriteString(app.Out, block)
				return err
			})
		},
	}
	contextCmd.Flags().IntVar(&contextMaxTurns, "max-turns", 10, "maximum recent turns to include (0 = all)")
	contextCmd.Flags().BoolVar(&contextRedact, "redact", false, "redact secrets, paths, emails, and IPs")
	root.AddCommand(contextCmd)

	// echo
	var echoTurn int
	echoCmd := &cobra.Command{
		Use:   "echo [owner/repo@ref]",
		Short: "Echo the raw user prompt and assistant reply of a turn for scripting or piping",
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
			sess, err := rp.ShowSession(cmd.Context(), target.GitRev())
			if err != nil {
				return err
			}

			turns := turn.Split(sess)
			if len(turns) == 0 {
				return exitcode.Wrap(exitcode.Ref, errors.New("session has no turns"))
			}

			turnNum := echoTurn
			if turnNum == 0 && target.Turn > 0 {
				turnNum = target.Turn
			}
			if turnNum == 0 {
				turnNum = len(turns)
			}
			if turnNum < 1 || turnNum > len(turns) {
				return exitcode.Wrap(exitcode.Ref, fmt.Errorf("turn #%d out of range (session has %d turns)", turnNum, len(turns)))
			}

			t := turns[turnNum-1]
			prompt := extractTurnPrompt(t)
			reply := extractTurnReply(t)

			return app.EmitResult("echo", map[string]any{
				"owner":       target.Owner,
				"repo":        target.Repo,
				"ref":         target.GitRev(),
				"turn":        t.Index,
				"total_turns": len(turns),
				"hash":        t.Hash,
				"timestamp":   t.Timestamp,
				"prompt":      prompt,
				"reply":       reply,
			}, func() error {
				fmt.Fprintf(app.Out, "[turn #%d]\n", t.Index)
				if prompt != "" {
					fmt.Fprintf(app.Out, "USER:\n%s\n", prompt)
				}
				if reply != "" {
					if prompt != "" {
						fmt.Fprintln(app.Out)
					}
					fmt.Fprintf(app.Out, "ASSISTANT:\n%s\n", reply)
				}
				return nil
			})
		},
	}
	echoCmd.Flags().IntVar(&echoTurn, "turn", 0, "1-based turn number to echo (default: latest turn)")
	root.AddCommand(echoCmd)

	// file
	var filePathFilter string
	fileCmd := &cobra.Command{
		Use:   "file [owner/repo@ref]",
		Short: "List all file paths touched or edited across session turns",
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
			sess, err := rp.ShowSession(cmd.Context(), target.GitRev())
			if err != nil {
				return err
			}

			filter := strings.TrimSpace(filePathFilter)
			if filter == "" {
				filter = strings.TrimSpace(target.Path)
			}

			turns := turn.Split(sess)
			entries := collectSessionFiles(turns, filter)

			return app.EmitResult("file", map[string]any{
				"owner":  target.Owner,
				"repo":   target.Repo,
				"ref":    target.GitRev(),
				"filter": filter,
				"files":  entries,
			}, func() error {
				if len(entries) == 0 {
					fmt.Fprintln(app.Out, "No touched files found.")
					return nil
				}
				tbl := ui.NewTable("PATH", "TOUCHES", "EDITS", "TURNS")
				for _, e := range entries {
					turnLabels := make([]string, 0, len(e.Turns))
					for _, idx := range e.Turns {
						turnLabels = append(turnLabels, "#"+strconv.Itoa(idx))
					}
					tbl.AddRow(e.Path, strconv.Itoa(e.Count), strconv.Itoa(e.EditCount), strings.Join(turnLabels, ", "))
				}
				fmt.Fprint(app.Out, tbl.Render())
				return nil
			})
		},
	}
	fileCmd.Flags().StringVar(&filePathFilter, "path", "", "substring filter for file paths")
	addFileSubcommands(fileCmd, app)
	root.AddCommand(fileCmd)
}

type fileTouchEntry struct {
	Path      string `json:"path"`
	Count     int    `json:"count"`
	EditCount int    `json:"edit_count"`
	Turns     []int  `json:"turns"`
}

func collectSessionFiles(turns []turn.Turn, filter string) []fileTouchEntry {
	lowerFilter := strings.ToLower(strings.TrimSpace(filter))
	type acc struct {
		count     int
		editCount int
		turnSet   map[int]bool
	}
	byPath := make(map[string]*acc)

	for _, t := range turns {
		for _, ev := range t.Events {
			for _, rawPath := range ev.Paths {
				p := strings.TrimSpace(rawPath)
				if p == "" {
					continue
				}
				p = filepath.ToSlash(filepath.Clean(p))
				if lowerFilter != "" && !strings.Contains(strings.ToLower(p), lowerFilter) {
					continue
				}
				a, ok := byPath[p]
				if !ok {
					a = &acc{turnSet: make(map[int]bool)}
					byPath[p] = a
				}
				a.count++
				if ev.Kind == adapter.EventFileEdit {
					a.editCount++
				}
				a.turnSet[t.Index] = true
			}
		}
	}

	out := make([]fileTouchEntry, 0, len(byPath))
	for p, a := range byPath {
		turnIDs := make([]int, 0, len(a.turnSet))
		for idx := range a.turnSet {
			turnIDs = append(turnIDs, idx)
		}
		sort.Ints(turnIDs)
		out = append(out, fileTouchEntry{
			Path:      p,
			Count:     a.count,
			EditCount: a.editCount,
			Turns:     turnIDs,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Path < out[j].Path
	})
	return out
}

func extractTurnPrompt(t turn.Turn) string {
	if strings.TrimSpace(t.Prompt) != "" {
		return t.Prompt
	}
	for _, ev := range t.Events {
		if ev.Kind == adapter.EventUserPrompt && strings.TrimSpace(ev.Text) != "" {
			return ev.Text
		}
	}
	return ""
}

func extractTurnReply(t turn.Turn) string {
	var parts []string
	for _, ev := range t.Events {
		if ev.Kind == adapter.EventAssistantReply && strings.TrimSpace(ev.Text) != "" {
			parts = append(parts, strings.TrimSpace(ev.Text))
		}
	}
	return strings.Join(parts, "\n\n")
}

func extractTurnTools(t turn.Turn) []string {
	seen := make(map[string]bool)
	var out []string
	for _, ev := range t.Events {
		if ev.Kind == adapter.EventToolUse && strings.TrimSpace(ev.Tool) != "" {
			if !seen[ev.Tool] {
				seen[ev.Tool] = true
				out = append(out, ev.Tool)
			}
		}
	}
	return out
}

func extractTurnFiles(t turn.Turn) []string {
	seen := make(map[string]bool)
	var out []string
	for _, ev := range t.Events {
		for _, p := range ev.Paths {
			p = strings.TrimSpace(p)
			if p == "" {
				continue
			}
			p = filepath.ToSlash(filepath.Clean(p))
			if !seen[p] {
				seen[p] = true
				out = append(out, p)
			}
		}
	}
	sort.Strings(out)
	return out
}

func isTTYWriter(w io.Writer) bool {
	if f, ok := w.(*os.File); ok {
		return ui.IsTTY(f)
	}
	return false
}
