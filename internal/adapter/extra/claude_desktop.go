package extra

import (
	"fmt"
	"io/fs"
	"strings"

	"github.com/CeChat/agit-go/internal/adapter"
	"github.com/CeChat/agit-go/internal/adapter/claudecode"
)

// ClaudeDesktopAdapter implements Claude Desktop (Claude.app) matching upstream
// Rust src/adapter/claude_desktop.rs: shares the claude-code format family and
// storage, delegates discovery to claude-code to avoid duplicate session reports,
// and provides claude://resume hand-off URIs.
type ClaudeDesktopAdapter struct {
	cc *claudecode.Adapter
}

var _ adapter.Adapter = (*ClaudeDesktopAdapter)(nil)

// NewClaudeDesktop returns a new Claude Desktop adapter.
func NewClaudeDesktop() *ClaudeDesktopAdapter {
	return &ClaudeDesktopAdapter{cc: claudecode.New()}
}

func (a *ClaudeDesktopAdapter) ID() string        { return "claude-desktop" }
func (a *ClaudeDesktopAdapter) Label() string     { return "Claude Desktop" }
func (a *ClaudeDesktopAdapter) Aliases() []string { return []string{"claude-app"} }

func (a *ClaudeDesktopAdapter) Capabilities() adapter.Capability {
	return adapter.Capability{
		CanDiscover: true,
		CanParse:    true,
		CanRender:   true,
		CanLaunch:   false,
		CanSetup:    false,
	}
}

func (a *ClaudeDesktopAdapter) SkillDir() (string, error) { return "", nil }
func (a *ClaudeDesktopAdapter) StartCommand(_ string) string {
	return ""
}
func (a *ClaudeDesktopAdapter) ResumeCommand(_ string, _ string, _ string, _ string) string {
	return ""
}

// ResumeURI returns the Claude Desktop deep-link ingestion URI
// `claude://resume?session=<uuid>` (matching Rust claude_desktop.rs).
func ClaudeDesktopResumeURI(sessionID string) string {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return ""
	}
	return "claude://resume?session=" + sessionID
}

// HandOffCommands returns the Claude Desktop hand-off trigger (`open 'claude://resume?session=<id>'`)
// and the guaranteed CLI fallback (`cd '<cwd>' && claude --resume '<id>'`).
func (a *ClaudeDesktopAdapter) HandOffCommands(sessionID, cwd string) (trigger string, fallback string) {
	uri := ClaudeDesktopResumeURI(sessionID)
	if uri == "" {
		return "", ""
	}
	trigger = "open " + adapter.ShellQuote(uri)
	cliCmd := a.cc.ResumeCommand(sessionID, "", cwd, "")
	if strings.TrimSpace(cwd) != "" {
		fallback = "cd " + adapter.ShellQuote(cwd) + " && " + cliCmd
	} else {
		fallback = cliCmd
	}
	return trigger, fallback
}

// Discover returns empty because Claude Desktop's Code tab writes to
// ~/.claude/projects/ which is already discovered by claude-code (avoids
// duplicate reporting in cross-runtime disambiguation).
func (a *ClaudeDesktopAdapter) Discover() ([]adapter.SessionRef, error) {
	return nil, nil
}

// Locate returns fs.ErrNotExist because the read side belongs to claude-code.
func (a *ClaudeDesktopAdapter) Locate(sessionID string) (string, error) {
	return "", fmt.Errorf("claude-desktop: read side handled by claude-code (%q): %w", sessionID, fs.ErrNotExist)
}

func (a *ClaudeDesktopAdapter) Parse(raw []byte) (*adapter.Session, error) {
	sess, err := a.cc.Parse(raw)
	if err != nil {
		return nil, err
	}
	sess.Runtime = "claude-desktop"
	return sess, nil
}

func (a *ClaudeDesktopAdapter) Render(session *adapter.Session) ([]byte, error) {
	return a.cc.Render(session)
}

func (a *ClaudeDesktopAdapter) Install(session *adapter.Session, raw []byte, sourceRuntime string, cwd string) (*adapter.Installed, error) {
	// Claude Desktop and Claude Code share the same format family.
	if sourceRuntime == "claude-desktop" {
		sourceRuntime = claudecode.RuntimeID
	}
	inst, err := a.cc.Install(session, raw, sourceRuntime, cwd)
	if err != nil {
		return nil, err
	}
	inst.Runtime = "claude-desktop"
	return inst, nil
}

func (a *ClaudeDesktopAdapter) RecordClass(record map[string]any) adapter.RecordClass {
	return a.cc.RecordClass(record)
}
