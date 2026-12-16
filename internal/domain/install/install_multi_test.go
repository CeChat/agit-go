package install

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstallHooksAndMCP_AllNineRuntimes(t *testing.T) {
	home := t.TempDir()

	// Pre-populate Claude settings to verify non-destructive merge.
	claudeDir := filepath.Join(home, ".claude")
	if err := os.MkdirAll(claudeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(claudeDir, "settings.json"), []byte(`{"theme":"dark"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	hookResults, err := InstallHooks(HookInstallOptions{
		HomeDir: home,
		AgitBin: "/usr/local/bin/agit",
	})
	if err != nil {
		t.Fatalf("InstallHooks: %v", err)
	}
	if len(hookResults) != 9 {
		t.Fatalf("expected 9 runtimes (8 upstream + omp), got %d", len(hookResults))
	}
	for _, r := range hookResults {
		if r.Action != "created" && r.Action != "updated" {
			t.Errorf("runtime %s unexpected action %q", r.Runtime, r.Action)
		}
		if _, err := os.Stat(r.HookPath); err != nil {
			t.Errorf("runtime %s hook file missing at %s: %v", r.Runtime, r.HookPath, err)
		}
	}

	// Verify Claude existing setting was preserved.
	claudeData, _ := os.ReadFile(filepath.Join(claudeDir, "settings.json"))
	if !strings.Contains(string(claudeData), `"theme": "dark"`) || !strings.Contains(string(claudeData), "hook stop") {
		t.Fatalf("Claude settings merge failed: %s", string(claudeData))
	}

	// Second install must be idempotent ("unchanged").
	hookResults2, err := InstallHooks(HookInstallOptions{
		HomeDir: home,
		AgitBin: "/usr/local/bin/agit",
	})
	if err != nil {
		t.Fatalf("InstallHooks 2nd run: %v", err)
	}
	for _, r := range hookResults2 {
		if r.Action != "unchanged" {
			t.Errorf("expected unchanged on 2nd run for %s, got %q", r.Runtime, r.Action)
		}
	}

	// Install MCP across all 9 runtimes.
	mcpResults, err := InstallMCP(MCPInstallOptions{
		HomeDir: home,
		AgitBin: "/usr/local/bin/agit",
	})
	if err != nil {
		t.Fatalf("InstallMCP: %v", err)
	}
	if len(mcpResults) != 9 {
		t.Fatalf("expected 9 MCP installs, got %d", len(mcpResults))
	}
	for _, r := range mcpResults {
		data, err := os.ReadFile(r.ConfigPath)
		if err != nil {
			t.Errorf("MCP config missing for %s at %s: %v", r.Runtime, r.ConfigPath, err)
		}
		if !strings.Contains(string(data), "agit") {
			t.Errorf("MCP config for %s missing agit entry: %s", r.Runtime, string(data))
		}
	}
}

func TestGenerators_AgentsMD_Completions_Subskills(t *testing.T) {
	dir := t.TempDir()
	agentsPath := filepath.Join(dir, "AGENTS.md")
	if err := os.WriteFile(agentsPath, []byte("# My Project\n\nCustom user notes.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	act, err := ApplyAgentsMD(agentsPath, AgentsMDOptions{
		ProjectName:    "demo-repo",
		IncludePrivacy: true,
		IncludeMemory:  true,
	})
	if err != nil || act != "updated" {
		t.Fatalf("ApplyAgentsMD: act=%q err=%v", act, err)
	}
	raw, _ := os.ReadFile(agentsPath)
	if !strings.Contains(string(raw), "Custom user notes.") || !strings.Contains(string(raw), "AgentGit (agit) Workflow") {
		t.Fatalf("ApplyAgentsMD content unexpected: %s", string(raw))
	}
	// Idempotent check.
	act2, err := ApplyAgentsMD(agentsPath, AgentsMDOptions{
		ProjectName:    "demo-repo",
		IncludePrivacy: true,
		IncludeMemory:  true,
	})
	if err != nil || act2 != "unchanged" {
		t.Fatalf("ApplyAgentsMD 2nd run: act=%q err=%v", act2, err)
	}

	// Shell completions.
	for _, sh := range []Shell{ShellBash, ShellZsh, ShellFish} {
		out, err := GenerateCompletions(sh, "agit")
		if err != nil || !strings.Contains(out, "agit") || !strings.Contains(out, "memory") {
			t.Fatalf("GenerateCompletions(%s) failed: err=%v out=%q", sh, err, out)
		}
	}
	if _, err := GenerateCompletions("powershell", "agit"); err == nil {
		t.Fatal("expected error for unsupported shell")
	}

	// Subskills.
	skillsDir := filepath.Join(dir, "skills")
	paths, err := InstallSubskills(skillsDir, false)
	if err != nil || len(paths) < 5 {
		t.Fatalf("InstallSubskills: len=%d err=%v", len(paths), err)
	}
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil || !strings.Contains(string(b), "name:") {
			t.Fatalf("subskill %s invalid: err=%v", p, err)
		}
	}
}
