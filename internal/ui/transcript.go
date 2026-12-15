package ui

import (
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/CeChat/agit-go/internal/adapter"
)

// TranscriptOptions configures how RenderTranscript formats a session.
type TranscriptOptions struct {
	Theme             *Theme
	MaxChars          int  // max runes per message body; 0 means unlimited
	ShowHeader        bool // print session metadata header before turns
	ShowTimestamps    bool // include event timestamps next to turn headers
	IncludeToolOutput bool // show full tool results instead of 1-line summaries
}

// DefaultTranscriptOptions returns sensible defaults for terminal/pipe rendering.
func DefaultTranscriptOptions() TranscriptOptions {
	return TranscriptOptions{
		Theme:      DefaultTheme(),
		MaxChars:   4000,
		ShowHeader: true,
	}
}

// ActivitySummary returns a concise dot-separated summary of non-zero session counts.
func ActivitySummary(s *adapter.Session) string {
	if s == nil {
		return ""
	}
	c := s.Counts()
	var parts []string
	if c.Prompts > 0 {
		parts = append(parts, fmt.Sprintf("%d prompts", c.Prompts))
	}
	if c.Replies > 0 {
		parts = append(parts, fmt.Sprintf("%d replies", c.Replies))
	}
	if c.Tools > 0 {
		parts = append(parts, fmt.Sprintf("%d tool calls", c.Tools))
	}
	if c.Edits > 0 {
		parts = append(parts, fmt.Sprintf("%d edits", c.Edits))
	}
	if c.Compactions > 0 {
		parts = append(parts, fmt.Sprintf("%d compactions", c.Compactions))
	}
	return strings.Join(parts, " · ")
}

// TimelineEntry represents one session row in a timeline view (agit log).
type TimelineEntry struct {
	ID        string
	Runtime   string
	When      string
	Repo      string
	Gist      string
	Activity  string
	Latest    bool
	Revisions int
}

// RenderTimeline writes a vertical timeline of sessions to w.
func RenderTimeline(w io.Writer, entries []TimelineEntry, theme *Theme) error {
	if theme == nil {
		theme = DefaultTheme()
	}
	sym := theme.Symbols()
	var b strings.Builder

	for i, e := range entries {
		node := theme.Dim(sym.Node)
		if e.Latest {
			node = theme.Accent(sym.Node)
		}
		shortID := e.ID
		if utf8.RuneCountInString(shortID) > 8 {
			shortID = string([]rune(shortID)[:8])
		}
		fmt.Fprintf(&b, "%s %s  %s  %s\n",
			node,
			theme.Bold(shortID),
			theme.Accent(e.Runtime),
			theme.Dim(e.When),
		)

		bar := " "
		if i+1 < len(entries) {
			bar = theme.Dim(sym.VLine)
		}

		if e.Gist != "" {
			fmt.Fprintf(&b, "%s   \"%s\"\n", bar, TruncateWidth(e.Gist, 66))
		}
		if e.Repo != "" {
			fmt.Fprintf(&b, "%s   %s\n", bar, theme.Dim(e.Repo))
		}
		if e.Activity != "" {
			fmt.Fprintf(&b, "%s   %s\n", bar, theme.Dim(e.Activity))
		}
		if e.Revisions > 0 {
			fmt.Fprintf(&b, "%s   %s\n", bar, theme.Warn(
				fmt.Sprintf("%d kept older revisions (non-append write detected)", e.Revisions),
			))
		}
		if i+1 < len(entries) {
			fmt.Fprintf(&b, "%s\n", bar)
		}
	}

	_, err := io.WriteString(w, b.String())
	return err
}

// RenderTranscript writes a formatted session transcript to w.
func RenderTranscript(w io.Writer, session *adapter.Session, opts TranscriptOptions) error {
	if session == nil {
		return fmt.Errorf("session is nil")
	}
	theme := opts.Theme
	if theme == nil {
		theme = DefaultTheme()
	}
	sym := theme.Symbols()

	var b strings.Builder

	if opts.ShowHeader {
		title := session.Title
		if title == "" {
			title = session.ID
		}
		fmt.Fprintf(&b, "%s  %s\n", theme.Bold(title), theme.Accent(session.Runtime))
		var meta [][2]string
		if session.ID != "" {
			meta = append(meta, [2]string{"id", session.ID})
		}
		if session.Cwd != "" {
			meta = append(meta, [2]string{"cwd", session.Cwd})
		}
		if session.Model != "" {
			meta = append(meta, [2]string{"model", session.Model})
		}
		if act := ActivitySummary(session); act != "" {
			meta = append(meta, [2]string{"activity", act})
		}
		if len(meta) > 0 {
			b.WriteString(KeyValues(theme, meta))
		}
	}

	for _, ev := range session.Events {
		switch ev.Kind {
		case adapter.EventUserPrompt, adapter.EventUserInterjection, adapter.EventAssistantReply:
			body := ev.Text
			if strings.TrimSpace(body) == "" {
				continue
			}
			var label string
			switch ev.Kind {
			case adapter.EventUserPrompt:
				label = theme.Accent("you")
			case adapter.EventUserInterjection:
				label = theme.Accent("you (mid-turn)")
			case adapter.EventAssistantReply:
				label = theme.Bold("agent")
			}
			if opts.ShowTimestamps && ev.Timestamp != "" {
				fmt.Fprintf(&b, "\n%s %s\n", label, theme.Dim(ev.Timestamp))
			} else {
				fmt.Fprintf(&b, "\n%s\n", label)
			}
			clipped := clipRunes(body, opts.MaxChars)
			for _, line := range strings.Split(clipped, "\n") {
				fmt.Fprintf(&b, "  %s\n", line)
			}

		case adapter.EventToolUse:
			toolName := ev.Tool
			if toolName == "" {
				toolName = "tool"
			}
			fmt.Fprintf(&b, "  %s %s\n", theme.Dim(sym.Arrow), theme.Tool("call: "+toolName))

		case adapter.EventFileEdit:
			files := strings.Join(ev.Paths, ", ")
			if files == "" {
				files = ev.Text
			}
			fmt.Fprintf(&b, "  %s %s\n", theme.Dim(sym.Arrow), theme.Dim("edit "+TruncateWidth(files, 68)))

		case adapter.EventToolResult:
			body := ev.Text
			if opts.IncludeToolOutput && strings.TrimSpace(body) != "" {
				fmt.Fprintf(&b, "  %s %s\n", theme.Dim(sym.Arrow), theme.Dim("output:"))
				clipped := clipRunes(body, opts.MaxChars)
				for _, line := range strings.Split(clipped, "\n") {
					fmt.Fprintf(&b, "    %s\n", line)
				}
			} else {
				first := firstNonEmptyLine(body)
				nChars := utf8.RuneCountInString(body)
				summary := fmt.Sprintf("output (%d chars)", nChars)
				if first != "" {
					summary += " " + TruncateWidth(first, 56)
				}
				fmt.Fprintf(&b, "  %s %s\n", theme.Dim(sym.Arrow), theme.Dim(summary))
			}

		case adapter.EventCompactFiltered:
			fmt.Fprintf(&b, "\n  %s %s\n",
				theme.Dim(sym.Rule),
				theme.Dim("context compaction (user input preserved verbatim)"),
			)

		case adapter.EventCompactSummary:
			fmt.Fprintf(&b, "\n  %s %s\n",
				theme.Dim(sym.Rule),
				theme.Dim("context compaction (earlier content summarized; see full transcript)"),
			)

		case adapter.EventTurnEnd, adapter.EventOther:
			continue
		}
	}

	_, err := io.WriteString(w, b.String())
	return err
}

// ExportMarkdown renders a Session IR into a clean standalone Markdown document.
func ExportMarkdown(session *adapter.Session) string {
	if session == nil {
		return ""
	}
	var b strings.Builder

	title := session.Title
	if title == "" {
		title = session.ID
	}
	if title == "" {
		title = "Session Transcript"
	}
	fmt.Fprintf(&b, "# %s\n\n", title)

	if session.ID != "" {
		fmt.Fprintf(&b, "- **Session ID**: `%s`\n", session.ID)
	}
	if session.Runtime != "" {
		fmt.Fprintf(&b, "- **Runtime**: `%s`\n", session.Runtime)
	}
	if session.Cwd != "" {
		fmt.Fprintf(&b, "- **Working Directory**: `%s`\n", session.Cwd)
	}
	if session.Model != "" {
		fmt.Fprintf(&b, "- **Model**: `%s`\n", session.Model)
	}
	if act := ActivitySummary(session); act != "" {
		fmt.Fprintf(&b, "- **Activity**: %s\n", act)
	}

	for _, ev := range session.Events {
		switch ev.Kind {
		case adapter.EventUserPrompt:
			if strings.TrimSpace(ev.Text) == "" {
				continue
			}
			b.WriteString("\n## User")
			if ev.Timestamp != "" {
				fmt.Fprintf(&b, " (%s)", ev.Timestamp)
			}
			b.WriteString("\n\n")
			b.WriteString(strings.TrimRight(ev.Text, "\n"))
			b.WriteByte('\n')

		case adapter.EventUserInterjection:
			if strings.TrimSpace(ev.Text) == "" {
				continue
			}
			b.WriteString("\n## User (mid-turn)")
			if ev.Timestamp != "" {
				fmt.Fprintf(&b, " (%s)", ev.Timestamp)
			}
			b.WriteString("\n\n")
			b.WriteString(strings.TrimRight(ev.Text, "\n"))
			b.WriteByte('\n')

		case adapter.EventAssistantReply:
			if strings.TrimSpace(ev.Text) == "" {
				continue
			}
			b.WriteString("\n## Assistant")
			if ev.Timestamp != "" {
				fmt.Fprintf(&b, " (%s)", ev.Timestamp)
			}
			b.WriteString("\n\n")
			b.WriteString(strings.TrimRight(ev.Text, "\n"))
			b.WriteByte('\n')

		case adapter.EventToolUse:
			toolName := ev.Tool
			if toolName == "" {
				toolName = "tool"
			}
			fmt.Fprintf(&b, "\n> **Tool call**: `%s`\n", toolName)

		case adapter.EventFileEdit:
			files := strings.Join(ev.Paths, ", ")
			if files == "" {
				files = ev.Text
			}
			fmt.Fprintf(&b, "\n> **File edit**: `%s`\n", files)

		case adapter.EventToolResult:
			first := firstNonEmptyLine(ev.Text)
			nChars := utf8.RuneCountInString(ev.Text)
			if first != "" {
				fmt.Fprintf(&b, "\n> **Tool output** (%d chars): %s\n", nChars, TruncateWidth(first, 80))
			} else {
				fmt.Fprintf(&b, "\n> **Tool output** (%d chars)\n", nChars)
			}

		case adapter.EventCompactFiltered:
			b.WriteString("\n---\n\n*Context compaction (user input preserved verbatim)*\n")

		case adapter.EventCompactSummary:
			b.WriteString("\n---\n\n*Context compaction (earlier content summarized; see full transcript)*\n")

		case adapter.EventTurnEnd, adapter.EventOther:
			continue
		}
	}

	return b.String()
}

func firstNonEmptyLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func clipRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	if maxRunes == 1 {
		return string(runes[:1])
	}
	return string(runes[:maxRunes-1]) + "…"
}
