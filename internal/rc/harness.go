// Package rc implements the agit Remote Control (agit rc / agitd) subsystem:
// runtime harness drivers, thread-safe session supervision, local HTTP/WebSocket
// RPC daemon, and WebSocket-to-TCP tunneling.
package rc

import (
	"fmt"
	"os/exec"
	"strings"

	"github.com/CeChat/agit-go/internal/protocol"
)

// SupervisedHookEnv marks a runtime subprocess as supervised by agitd.
const SupervisedHookEnv = "AGIT_RC_SUPERVISED_HOOK=1"

// HarnessSpec describes the exact command invocation for a supervised agent runtime.
type HarnessSpec struct {
	Runtime        string                  `json:"runtime"`
	Binary         string                  `json:"binary"`
	Args           []string                `json:"args"`
	Env            []string                `json:"env,omitempty"`
	Cwd            string                  `json:"cwd,omitempty"`
	PermissionMode protocol.PermissionMode `json:"permission_mode"`
	SessionPath    string                  `json:"session_path,omitempty"`
	Model          string                  `json:"model,omitempty"`
}

// HarnessLaunchOptions configures how a runtime harness command is constructed.
type HarnessLaunchOptions struct {
	Runtime        string                  `json:"runtime"`
	Cwd            string                  `json:"cwd,omitempty"`
	SessionID      string                  `json:"session_id,omitempty"`
	SessionPath    string                  `json:"session_path,omitempty"`
	Resume         bool                    `json:"resume,omitempty"`
	Model          string                  `json:"model,omitempty"`
	PermissionMode protocol.PermissionMode `json:"permission_mode,omitempty"`
	ExtraEnv       []string                `json:"extra_env,omitempty"`
}

// CanonicalRuntime resolves common aliases to their canonical RC runtime identifier.
func CanonicalRuntime(runtime string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(runtime)) {
	case "claude-code", "claude":
		return "claude-code", nil
	case "codex", "openai-codex":
		return "codex", nil
	case "opencode", "open-code":
		return "opencode", nil
	case "antigravity-cli", "antigravity", "agy":
		return "antigravity-cli", nil
	case "pi", "pi-coding-agent":
		return "pi", nil
	case "omp", "oh-my-pi":
		return "omp", nil
	default:
		return "", fmt.Errorf("unsupported RC runtime %q", runtime)
	}
}

// BuildHarnessSpec constructs the HarnessSpec for a supported supervised runtime.
func BuildHarnessSpec(opts HarnessLaunchOptions) (*HarnessSpec, error) {
	rt, err := CanonicalRuntime(opts.Runtime)
	if err != nil {
		return nil, err
	}
	mode := opts.PermissionMode
	if mode == "" {
		mode = protocol.PermissionDefault
	}
	if err := validatePermissionMode(mode); err != nil {
		return nil, err
	}

	env := make([]string, 0, len(opts.ExtraEnv)+2)
	env = append(env, SupervisedHookEnv)
	env = append(env, opts.ExtraEnv...)

	spec := &HarnessSpec{
		Runtime:        rt,
		Cwd:            opts.Cwd,
		PermissionMode: mode,
		SessionPath:    opts.SessionPath,
		Model:          opts.Model,
		Env:            env,
	}

	switch rt {
	case "claude-code":
		spec.Binary = "claude"
		args := []string{
			"-p",
			"--input-format", "stream-json",
			"--output-format", "stream-json",
			"--verbose",
			"--include-partial-messages",
		}
		if opts.Resume && opts.SessionID != "" {
			args = append(args, "--resume", opts.SessionID)
		} else if opts.SessionID != "" {
			args = append(args, "--session-id", opts.SessionID)
		}
		if opts.Model != "" {
			args = append(args, "--model", opts.Model)
		}
		switch mode {
		case protocol.PermissionDefault:
			args = append(args, "--permission-mode", "default")
		case protocol.PermissionAcceptEdits:
			args = append(args, "--permission-mode", "acceptEdits")
		case protocol.PermissionPlan:
			args = append(args, "--permission-mode", "plan")
		case protocol.PermissionAuto:
			args = append(args, "--permission-mode", "auto")
		case protocol.PermissionBypass:
			args = append(args, "--dangerously-skip-permissions")
		}
		spec.Args = args

	case "codex":
		spec.Binary = "codex"
		args := []string{"app-server"}
		if opts.Model != "" {
			args = append(args, "-c", "model="+opts.Model)
		}
		switch mode {
		case protocol.PermissionPlan:
			args = append(args, "--ask-for-approval", "on-request", "--sandbox", "read-only")
		case protocol.PermissionDefault:
			args = append(args, "--ask-for-approval", "on-request", "--sandbox", "workspace-write")
		case protocol.PermissionAcceptEdits:
			args = append(args, "--ask-for-approval", "on-failure", "--sandbox", "workspace-write")
		case protocol.PermissionAuto:
			args = append(args, "--ask-for-approval", "never", "--sandbox", "workspace-write")
		case protocol.PermissionBypass:
			args = append(args, "--dangerously-bypass-approvals-and-sandbox")
		}
		spec.Args = args

	case "opencode":
		spec.Binary = "opencode"
		args := []string{"run", "--format", "json"}
		if opts.SessionID != "" {
			args = append(args, "--session", opts.SessionID)
		}
		if opts.Model != "" {
			args = append(args, "--model", opts.Model)
		}
		switch mode {
		case protocol.PermissionPlan:
			spec.Env = append(spec.Env, "OPENCODE_PERMISSION=plan")
		case protocol.PermissionDefault:
			spec.Env = append(spec.Env, "OPENCODE_PERMISSION=default")
		case protocol.PermissionAcceptEdits:
			spec.Env = append(spec.Env, "OPENCODE_PERMISSION=accept_edits")
		case protocol.PermissionAuto:
			spec.Env = append(spec.Env, "OPENCODE_PERMISSION=auto")
		case protocol.PermissionBypass:
			spec.Env = append(spec.Env, "OPENCODE_PERMISSION=bypass")
		}
		spec.Args = args

	case "antigravity-cli":
		spec.Binary = "agy"
		args := []string{"chat", "--json"}
		if opts.SessionID != "" {
			args = append(args, "--session", opts.SessionID)
		}
		if opts.Model != "" {
			args = append(args, "--model", opts.Model)
		}
		switch mode {
		case protocol.PermissionBypass:
			args = append(args, "--yolo")
		default:
			args = append(args, "--permission-mode", string(mode))
		}
		spec.Args = args

	case "pi":
		spec.Binary = "pi"
		args := []string{"--mode", "rpc"}
		if opts.SessionPath != "" {
			args = append(args, "--session", opts.SessionPath)
		} else if opts.SessionID != "" && opts.Resume {
			args = append(args, "--session", opts.SessionID)
		}
		if opts.Model != "" {
			args = append(args, "--model", opts.Model)
		}
		switch mode {
		case protocol.PermissionPlan:
			args = append(args, "--no-tools")
		case protocol.PermissionAuto, protocol.PermissionBypass:
			args = append(args, "--auto-approve")
		}
		spec.Env = append(spec.Env, "PI_PERMISSION_MODE="+string(mode))
		spec.Args = args

	case "omp":
		spec.Binary = "omp"
		args := []string{"--mode", "rpc"}
		if opts.SessionPath != "" {
			args = append(args, "--session", opts.SessionPath)
		} else if opts.SessionID != "" && opts.Resume {
			args = append(args, "--session", opts.SessionID)
		}
		if opts.Model != "" {
			args = append(args, "--model", opts.Model)
		}
		switch mode {
		case protocol.PermissionPlan:
			args = append(args, "--permission-mode", "plan", "--tools", "read,grep,find,ls")
		case protocol.PermissionDefault:
			args = append(args, "--permission-mode", "default")
		case protocol.PermissionAcceptEdits:
			args = append(args, "--permission-mode", "accept_edits")
		case protocol.PermissionAuto:
			args = append(args, "--permission-mode", "auto")
		case protocol.PermissionBypass:
			args = append(args, "--permission-mode", "bypass", "--yolo")
		}
		spec.Env = append(spec.Env, "OMP_PERMISSION_MODE="+string(mode))
		spec.Args = args
	}

	return spec, nil
}

func validatePermissionMode(mode protocol.PermissionMode) error {
	switch mode {
	case protocol.PermissionDefault,
		protocol.PermissionAcceptEdits,
		protocol.PermissionAuto,
		protocol.PermissionPlan,
		protocol.PermissionBypass:
		return nil
	default:
		return fmt.Errorf("invalid permission mode %q", mode)
	}
}

var allPermissionModes = []protocol.PermissionMode{
	protocol.PermissionPlan,
	protocol.PermissionDefault,
	protocol.PermissionAcceptEdits,
	protocol.PermissionAuto,
	protocol.PermissionBypass,
}

// RuntimeCapabilities returns the list of supported RC runtimes along with live
// binary availability checked via exec.LookPath.
func RuntimeCapabilities() []protocol.RuntimeCapability {
	type runtimeDef struct {
		id             string
		label          string
		binary         string
		supportsResume bool
		supportsSteer  bool
		supportsModels bool
	}

	defs := []runtimeDef{
		{
			id:             "claude-code",
			label:          "Claude Code",
			binary:         "claude",
			supportsResume: true,
			supportsSteer:  true,
			supportsModels: true,
		},
		{
			id:             "codex",
			label:          "Codex",
			binary:         "codex",
			supportsResume: true,
			supportsSteer:  true,
			supportsModels: true,
		},
		{
			id:             "opencode",
			label:          "OpenCode",
			binary:         "opencode",
			supportsResume: true,
			supportsSteer:  false,
			supportsModels: true,
		},
		{
			id:             "antigravity-cli",
			label:          "Antigravity CLI",
			binary:         "agy",
			supportsResume: true,
			supportsSteer:  false,
			supportsModels: true,
		},
		{
			id:             "pi",
			label:          "Pi",
			binary:         "pi",
			supportsResume: true,
			supportsSteer:  true,
			supportsModels: true,
		},
		{
			id:             "omp",
			label:          "OMP (oh-my-pi)",
			binary:         "omp",
			supportsResume: true,
			supportsSteer:  true,
			supportsModels: true,
		},
	}

	caps := make([]protocol.RuntimeCapability, 0, len(defs))
	for _, d := range defs {
		_, err := exec.LookPath(d.binary)
		modes := make([]protocol.PermissionMode, len(allPermissionModes))
		copy(modes, allPermissionModes)
		caps = append(caps, protocol.RuntimeCapability{
			Runtime:         d.id,
			Label:           d.label,
			Available:       err == nil,
			PermissionModes: modes,
			SupportsResume:  d.supportsResume,
			SupportsSteer:   d.supportsSteer,
			SupportsModels:  d.supportsModels,
		})
	}
	return caps
}
