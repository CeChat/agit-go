package install

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/CeChat/agit-go/internal/infra"
)

// RuntimeTarget identifies a supported AI coding runtime for hook/plugin and MCP installation.
type RuntimeTarget string

const (
	RuntimeClaudeCode  RuntimeTarget = "claude-code"
	RuntimeCodex       RuntimeTarget = "codex"
	RuntimeOpenCode    RuntimeTarget = "opencode"
	RuntimePi          RuntimeTarget = "pi"
	RuntimeOpenClaw    RuntimeTarget = "openclaw"
	RuntimeHermes      RuntimeTarget = "hermes"
	RuntimeWorkBuddy   RuntimeTarget = "workbuddy"
	RuntimeAntigravity RuntimeTarget = "antigravity"
	RuntimeOMP         RuntimeTarget = "omp"
)

// AllRuntimes returns all 9 supported runtimes (8 upstream runtimes + existing omp).
func AllRuntimes() []RuntimeTarget {
	return []RuntimeTarget{
		RuntimeClaudeCode,
		RuntimeCodex,
		RuntimeOpenCode,
		RuntimePi,
		RuntimeOpenClaw,
		RuntimeHermes,
		RuntimeWorkBuddy,
		RuntimeAntigravity,
		RuntimeOMP,
	}
}

// NormalizeRuntime normalizes aliases for supported runtimes.
func NormalizeRuntime(name string) (RuntimeTarget, error) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "claude", "claude-code", "claude_code", "claudecode":
		return RuntimeClaudeCode, nil
	case "codex", "openai-codex":
		return RuntimeCodex, nil
	case "opencode", "open-code":
		return RuntimeOpenCode, nil
	case "pi", "pi-agent":
		return RuntimePi, nil
	case "openclaw", "open-claw":
		return RuntimeOpenClaw, nil
	case "hermes", "hermes-agent":
		return RuntimeHermes, nil
	case "workbuddy", "work-buddy":
		return RuntimeWorkBuddy, nil
	case "antigravity", "antigravity-cli", "antigravity-ide":
		return RuntimeAntigravity, nil
	case "omp", "oh-my-pi":
		return RuntimeOMP, nil
	default:
		return "", fmt.Errorf("install: unsupported runtime %q", name)
	}
}

// HookInstallOptions configures multi-runtime hook/plugin installation.
type HookInstallOptions struct {
	HomeDir  string
	AgitBin  string
	Runtimes []RuntimeTarget
	DryRun   bool
}

// HookInstallResult reports the outcome of installing or uninstalling a runtime hook.
type HookInstallResult struct {
	Runtime  RuntimeTarget `json:"runtime"`
	HookPath string        `json:"hook_path"`
	Action   string        `json:"action"` // created, updated, unchanged, removed, dry-run
}

// InstallHooks installs AgentGit lifecycle hooks/plugins for the selected runtimes
// (defaults to AllRuntimes() when opts.Runtimes is empty).
func InstallHooks(opts HookInstallOptions) ([]HookInstallResult, error) {
	home, err := resolveHomeDir(opts.HomeDir)
	if err != nil {
		return nil, err
	}
	bin := strings.TrimSpace(opts.AgitBin)
	if bin == "" {
		bin = "agit"
	}
	targets := opts.Runtimes
	if len(targets) == 0 {
		targets = AllRuntimes()
	}

	results := make([]HookInstallResult, 0, len(targets))
	for _, rt := range targets {
		norm, err := NormalizeRuntime(string(rt))
		if err != nil {
			return nil, err
		}
		res, err := installHookForRuntime(home, bin, norm, opts.DryRun)
		if err != nil {
			return nil, fmt.Errorf("install hook for %s: %w", norm, err)
		}
		results = append(results, res)
	}
	return results, nil
}

func installHookForRuntime(home, bin string, rt RuntimeTarget, dryRun bool) (HookInstallResult, error) {
	switch rt {
	case RuntimeClaudeCode:
		path := filepath.Join(home, ".claude", "settings.json")
		return mergeJSONHookSettings(rt, path, bin, "claude-code", dryRun)
	case RuntimeCodex:
		path := filepath.Join(home, ".codex", "hooks.json")
		return writeJSONHookFile(rt, path, map[string]any{
			"managed_by": "agit",
			"runtime":    "codex",
			"hooks": map[string]any{
				"Stop":         []string{bin, "hook", "stop", "--runtime", "codex"},
				"SessionStart": []string{bin, "hook", "start", "--runtime", "codex"},
			},
		}, dryRun)
	case RuntimeOpenCode:
		path := filepath.Join(home, ".config", "opencode", "plugins", "agit.ts")
		return writeTextHookFile(rt, path, renderTSPlugin("opencode", bin), dryRun)
	case RuntimePi:
		path := filepath.Join(home, ".pi", "agent", "extensions", "agit.ts")
		return writeTextHookFile(rt, path, renderTSPlugin("pi", bin), dryRun)
	case RuntimeOMP:
		path := filepath.Join(home, ".omp", "agent", "hooks", "agit.ts")
		return writeTextHookFile(rt, path, renderTSPlugin("omp", bin), dryRun)
	case RuntimeOpenClaw:
		path := filepath.Join(home, ".openclaw", "hooks", "agit.json")
		return writeJSONHookFile(rt, path, genericJSONHookConfig("openclaw", bin), dryRun)
	case RuntimeHermes:
		path := filepath.Join(home, ".hermes", "hooks", "agit.json")
		return writeJSONHookFile(rt, path, genericJSONHookConfig("hermes", bin), dryRun)
	case RuntimeWorkBuddy:
		path := filepath.Join(home, ".workbuddy", "hooks", "agit.json")
		return writeJSONHookFile(rt, path, genericJSONHookConfig("workbuddy", bin), dryRun)
	case RuntimeAntigravity:
		path := filepath.Join(home, ".gemini", "antigravity", "hooks", "agit.json")
		return writeJSONHookFile(rt, path, genericJSONHookConfig("antigravity", bin), dryRun)
	default:
		return HookInstallResult{}, fmt.Errorf("unsupported runtime %q", rt)
	}
}

func genericJSONHookConfig(runtimeName, bin string) map[string]any {
	return map[string]any{
		"managed_by": "agit",
		"runtime":    runtimeName,
		"events": map[string]any{
			"session_start": map[string]any{
				"command": bin,
				"args":    []string{"hook", "start", "--runtime", runtimeName},
			},
			"turn_stop": map[string]any{
				"command": bin,
				"args":    []string{"hook", "stop", "--runtime", runtimeName},
			},
		},
	}
}

func renderTSPlugin(runtimeName, bin string) string {
	return fmt.Sprintf(`// Managed by agit (%s hook/plugin)
import { spawnSync } from "node:child_process";

const AGIT_BIN = %q;
const RUNTIME = %q;

export function onTurnStop(ctx: { sessionId?: string; cwd?: string } = {}) {
  const args = ["hook", "stop", "--runtime", RUNTIME];
  if (ctx.sessionId) args.push("--session", ctx.sessionId);
  if (ctx.cwd) args.push("--cwd", ctx.cwd);
  spawnSync(AGIT_BIN, args, { stdio: "ignore" });
}

export default {
  name: "agit",
  runtime: RUNTIME,
  onTurnStop,
};
`, runtimeName, bin, runtimeName)
}

func mergeJSONHookSettings(rt RuntimeTarget, path, bin, runtimeName string, dryRun bool) (HookInstallResult, error) {
	root := make(map[string]any)
	existed := false
	existingRaw, err := os.ReadFile(path)
	if err == nil {
		existed = true
		if len(strings.TrimSpace(string(existingRaw))) > 0 {
			if err := json.Unmarshal(existingRaw, &root); err != nil {
				return HookInstallResult{}, fmt.Errorf("parse %s: %w", path, err)
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return HookInstallResult{}, err
	}

	hooksMap, _ := root["hooks"].(map[string]any)
	if hooksMap == nil {
		hooksMap = make(map[string]any)
	}
	stopCmd := fmt.Sprintf("%s hook stop --runtime %s", bin, runtimeName)
	hooksMap["Stop"] = []any{
		map[string]any{
			"matcher": "",
			"hooks": []any{
				map[string]any{
					"type":    "command",
					"command": stopCmd,
				},
			},
		},
	}
	root["hooks"] = hooksMap

	nextRaw, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return HookInstallResult{}, err
	}
	nextRaw = append(nextRaw, '\n')
	return commitFileWrite(rt, path, existingRaw, existed, nextRaw, dryRun)
}

func writeJSONHookFile(rt RuntimeTarget, path string, payload map[string]any, dryRun bool) (HookInstallResult, error) {
	nextRaw, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return HookInstallResult{}, err
	}
	nextRaw = append(nextRaw, '\n')
	existingRaw, err := os.ReadFile(path)
	existed := err == nil
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return HookInstallResult{}, err
	}
	return commitFileWrite(rt, path, existingRaw, existed, nextRaw, dryRun)
}

func writeTextHookFile(rt RuntimeTarget, path, content string, dryRun bool) (HookInstallResult, error) {
	existingRaw, err := os.ReadFile(path)
	existed := err == nil
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return HookInstallResult{}, err
	}
	return commitFileWrite(rt, path, existingRaw, existed, []byte(content), dryRun)
}

func commitFileWrite(rt RuntimeTarget, path string, existing []byte, existed bool, next []byte, dryRun bool) (HookInstallResult, error) {
	if existed && string(existing) == string(next) {
		return HookInstallResult{Runtime: rt, HookPath: path, Action: "unchanged"}, nil
	}
	if dryRun {
		return HookInstallResult{Runtime: rt, HookPath: path, Action: "dry-run"}, nil
	}
	if err := infra.WriteStateFile(path, next); err != nil {
		return HookInstallResult{}, err
	}
	action := "created"
	if existed {
		action = "updated"
	}
	return HookInstallResult{Runtime: rt, HookPath: path, Action: action}, nil
}

// MCPInstallOptions configures MCP server auto-registration across runtimes.
type MCPInstallOptions struct {
	HomeDir    string
	AgitBin    string
	ServerName string
	Runtimes   []RuntimeTarget
	DryRun     bool
}

// MCPInstallResult reports the outcome of registering the AgentGit MCP server for a runtime.
type MCPInstallResult struct {
	Runtime    RuntimeTarget `json:"runtime"`
	ConfigPath string        `json:"config_path"`
	Action     string        `json:"action"`
}

// InstallMCP registers the `agit mcp` stdio server across the requested runtimes
// (defaults to AllRuntimes() when opts.Runtimes is empty).
func InstallMCP(opts MCPInstallOptions) ([]MCPInstallResult, error) {
	home, err := resolveHomeDir(opts.HomeDir)
	if err != nil {
		return nil, err
	}
	bin := strings.TrimSpace(opts.AgitBin)
	if bin == "" {
		bin = "agit"
	}
	serverName := strings.TrimSpace(opts.ServerName)
	if serverName == "" {
		serverName = "agit"
	}
	targets := opts.Runtimes
	if len(targets) == 0 {
		targets = AllRuntimes()
	}

	results := make([]MCPInstallResult, 0, len(targets))
	for _, rt := range targets {
		norm, err := NormalizeRuntime(string(rt))
		if err != nil {
			return nil, err
		}
		res, err := installMCPForRuntime(home, bin, serverName, norm, opts.DryRun)
		if err != nil {
			return nil, fmt.Errorf("install MCP for %s: %w", norm, err)
		}
		results = append(results, res)
	}
	return results, nil
}

func installMCPForRuntime(home, bin, serverName string, rt RuntimeTarget, dryRun bool) (MCPInstallResult, error) {
	switch rt {
	case RuntimeClaudeCode:
		return mergeJSONMCPConfig(rt, filepath.Join(home, ".claude", "mcp.json"), "mcpServers", serverName, map[string]any{
			"command": bin,
			"args":    []string{"mcp"},
		}, dryRun)
	case RuntimeCodex:
		return mergeCodexTOMLMCP(rt, filepath.Join(home, ".codex", "config.toml"), serverName, bin, dryRun)
	case RuntimeOpenCode:
		return mergeJSONMCPConfig(rt, filepath.Join(home, ".config", "opencode", "opencode.json"), "mcp", serverName, map[string]any{
			"type":    "local",
			"command": []string{bin, "mcp"},
			"enabled": true,
		}, dryRun)
	case RuntimePi:
		return mergeJSONMCPConfig(rt, filepath.Join(home, ".pi", "agent", "mcp.json"), "mcpServers", serverName, map[string]any{
			"command": bin,
			"args":    []string{"mcp"},
		}, dryRun)
	case RuntimeOMP:
		return mergeJSONMCPConfig(rt, filepath.Join(home, ".omp", "agent", "mcp.json"), "mcpServers", serverName, map[string]any{
			"command": bin,
			"args":    []string{"mcp"},
		}, dryRun)
	case RuntimeOpenClaw:
		return mergeJSONMCPConfig(rt, filepath.Join(home, ".openclaw", "mcp.json"), "mcpServers", serverName, map[string]any{
			"command": bin,
			"args":    []string{"mcp"},
		}, dryRun)
	case RuntimeHermes:
		return mergeJSONMCPConfig(rt, filepath.Join(home, ".hermes", "mcp.json"), "mcpServers", serverName, map[string]any{
			"command": bin,
			"args":    []string{"mcp"},
		}, dryRun)
	case RuntimeWorkBuddy:
		return mergeJSONMCPConfig(rt, filepath.Join(home, ".workbuddy", "mcp.json"), "mcpServers", serverName, map[string]any{
			"command": bin,
			"args":    []string{"mcp"},
		}, dryRun)
	case RuntimeAntigravity:
		return mergeJSONMCPConfig(rt, filepath.Join(home, ".gemini", "antigravity", "mcp_config.json"), "mcpServers", serverName, map[string]any{
			"command": bin,
			"args":    []string{"mcp"},
		}, dryRun)
	default:
		return MCPInstallResult{}, fmt.Errorf("unsupported runtime %q", rt)
	}
}

func mergeJSONMCPConfig(rt RuntimeTarget, path, topKey, serverName string, entry map[string]any, dryRun bool) (MCPInstallResult, error) {
	root := make(map[string]any)
	existed := false
	existingRaw, err := os.ReadFile(path)
	if err == nil {
		existed = true
		if len(strings.TrimSpace(string(existingRaw))) > 0 {
			if err := json.Unmarshal(existingRaw, &root); err != nil {
				return MCPInstallResult{}, fmt.Errorf("parse %s: %w", path, err)
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return MCPInstallResult{}, err
	}

	servers, _ := root[topKey].(map[string]any)
	if servers == nil {
		servers = make(map[string]any)
	}
	servers[serverName] = entry
	root[topKey] = servers

	nextRaw, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return MCPInstallResult{}, err
	}
	nextRaw = append(nextRaw, '\n')

	hr, err := commitFileWrite(rt, path, existingRaw, existed, nextRaw, dryRun)
	if err != nil {
		return MCPInstallResult{}, err
	}
	return MCPInstallResult{Runtime: rt, ConfigPath: path, Action: hr.Action}, nil
}

const (
	codexMCPBegin = "# agit:mcp begin"
	codexMCPEnd   = "# agit:mcp end"
)

func mergeCodexTOMLMCP(rt RuntimeTarget, path, serverName, bin string, dryRun bool) (MCPInstallResult, error) {
	existingRaw, err := os.ReadFile(path)
	existed := err == nil
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return MCPInstallResult{}, err
	}
	block := fmt.Sprintf("%s\n[mcp_servers.%s]\ncommand = %q\nargs = [\"mcp\"]\n%s\n", codexMCPBegin, serverName, bin, codexMCPEnd)
	nextText := replaceManagedBlock(string(existingRaw), codexMCPBegin, codexMCPEnd, block)
	hr, err := commitFileWrite(rt, path, existingRaw, existed, []byte(nextText), dryRun)
	if err != nil {
		return MCPInstallResult{}, err
	}
	return MCPInstallResult{Runtime: rt, ConfigPath: path, Action: hr.Action}, nil
}

func replaceManagedBlock(existing, begin, end, replacement string) string {
	start := strings.Index(existing, begin)
	if start >= 0 {
		if relEnd := strings.Index(existing[start:], end); relEnd >= 0 {
			endPos := start + relEnd + len(end)
			if endPos < len(existing) && existing[endPos] == '\n' {
				endPos++
			}
			return existing[:start] + replacement + existing[endPos:]
		}
	}
	trimmed := strings.TrimRight(existing, "\r\n")
	if trimmed == "" {
		return replacement
	}
	return trimmed + "\n\n" + replacement
}

func resolveHomeDir(home string) (string, error) {
	if strings.TrimSpace(home) != "" {
		return home, nil
	}
	h, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return h, nil
}
