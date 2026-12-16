package ui

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"time"
)

// PublicationPhaseReport describes one completed or stopped phase of a publication operation.
type PublicationPhaseReport struct {
	Label    string        `json:"label"`
	Detail   string        `json:"detail,omitempty"`
	Complete bool          `json:"complete"`
	Elapsed  time.Duration `json:"elapsed"`
}

// PublicationReport holds the phases, notices, and timing summary for a publication operation.
type PublicationReport struct {
	SummaryLabel string                   `json:"summary_label,omitempty"`
	Phases       []PublicationPhaseReport `json:"phases,omitempty"`
	Notices      []string                 `json:"notices,omitempty"`
	TotalElapsed time.Duration            `json:"total_elapsed"`
}

// PublicationReportRenderer renders publication progress phases, notices, and timing summaries.
type PublicationReportRenderer struct {
	Theme *Theme
}

// NewPublicationReportRenderer creates a PublicationReportRenderer with the given theme
// (defaulting to PlainTheme when nil).
func NewPublicationReportRenderer(theme *Theme) *PublicationReportRenderer {
	if theme == nil {
		theme = PlainTheme()
	}
	return &PublicationReportRenderer{Theme: theme}
}

// FormatPhaseStart formats the initial announcement of a publication phase.
func (r *PublicationReportRenderer) FormatPhaseStart(label string) string {
	return fmt.Sprintf("%s…", label)
}

// FormatPhaseEnd formats the completion or stop line for a publication phase.
func (r *PublicationReportRenderer) FormatPhaseEnd(phase PublicationPhaseReport) string {
	msg := phase.Label
	if phase.Detail != "" {
		msg = fmt.Sprintf("%s: %s", phase.Label, phase.Detail)
	}
	status := "stopped"
	if phase.Complete {
		status = "done"
	}
	return fmt.Sprintf("%s — %s (%.1fs)", msg, status, phase.Elapsed.Seconds())
}

// FormatHeartbeat formats an in-progress elapsed heartbeat line.
func (r *PublicationReportRenderer) FormatHeartbeat(label, detail string, elapsed time.Duration) string {
	msg := label
	if detail != "" {
		msg = fmt.Sprintf("%s: %s", label, detail)
	}
	return fmt.Sprintf("%s — elapsed %.1fs", msg, elapsed.Seconds())
}

// FormatRefReadNotice formats a destination ref reading progress notice.
func (r *PublicationReportRenderer) FormatRefReadNotice(incomingBytes, gitOutputBytes uint64) string {
	switch {
	case incomingBytes > 0:
		return fmt.Sprintf("Reading destination refs: %d HTTP bytes received", incomingBytes)
	case gitOutputBytes > 0:
		return fmt.Sprintf("Reading destination refs: %d bytes of Git output", gitOutputBytes)
	default:
		return "Reading destination refs: waiting for the first response byte"
	}
}

// RenderReport formats a complete PublicationReport into a multi-line string.
func (r *PublicationReportRenderer) RenderReport(report PublicationReport) string {
	var buf bytes.Buffer
	_ = r.WriteReport(&buf, report)
	return buf.String()
}

// WriteReport writes a formatted PublicationReport to w unless Theme.Quiet is enabled.
func (r *PublicationReportRenderer) WriteReport(w io.Writer, report PublicationReport) error {
	if r.Theme != nil && r.Theme.Quiet {
		return nil
	}
	for _, notice := range report.Notices {
		if strings.TrimSpace(notice) == "" {
			continue
		}
		if _, err := fmt.Fprintln(w, notice); err != nil {
			return err
		}
	}
	total := report.TotalElapsed
	var summed time.Duration
	for _, phase := range report.Phases {
		summed += phase.Elapsed
		line := r.FormatPhaseEnd(phase)
		if r.Theme != nil && r.Theme.Color {
			if phase.Complete {
				line = r.Theme.OK(line)
			} else {
				line = r.Theme.Warn(line)
			}
		}
		if _, err := fmt.Fprintln(w, line); err != nil {
			return err
		}
	}
	if total == 0 {
		total = summed
	}
	summary := report.SummaryLabel
	if summary == "" {
		summary = "Publication processing time"
	}
	summaryLine := fmt.Sprintf("%s: %.1fs", summary, total.Seconds())
	if r.Theme != nil && r.Theme.Color {
		summaryLine = r.Theme.Dim(summaryLine)
	}
	_, err := fmt.Fprintln(w, summaryLine)
	return err
}
