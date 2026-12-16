package install

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/CeChat/agit-go/internal/infra"
)

const (
	agentsMDBegin = "<!-- agit:agents-md begin -->"
	agentsMDEnd   = "<!-- agit:agents-md end -->"
)

// AgentsMDOptions configures the `--agents-md` section generator.
type AgentsMDOptions struct {
	ProjectName    string
	RepoFullName   string
	IncludePrivacy bool
	IncludeMemory  bool
}

// GenerateAgentsMD renders the managed AgentGit AGENTS.md instructions section.
func GenerateAgentsMD(opts AgentsMDOptions) string {
	var b strings.Builder
	b.WriteString(agentsMDBegin + "\n")
	b.WriteString("## AgentGit (agit) Workflow\n\n")
	if opts.ProjectName != "" || opts.RepoFullName != "" {
		name := opts.ProjectName
		if name == "" {
			name = opts.RepoFullName
		}
		b.WriteString(fmt.Sprintf("Repository: `%s`\n\n", name))
	}
	b.WriteString("- Save session checkpoints with `agit save` and inspect history with `agit log` / `agit show`.\n")
	b.WriteString("- Search prior sessions using structured qualifiers: `agit search \"in:prompt turns:>5 tool:bash <query>\"`.\n")
	b.WriteString("- Fork or merge agent branches cleanly using `agit fork` and `agit merge`.\n")
	if opts.IncludeMemory {
		b.WriteString("- Persist distilled team and project context in AgentGit memory (`agit memory list|get|set|sync|distill`).\n")
	}
	if opts.IncludePrivacy {
		b.WriteString("- Scan and redact secrets before publishing (`agit secrets scan --stdin`, `agit privacy status`).\n")
	}
	b.WriteString(agentsMDEnd + "\n")
	return b.String()
}

// ApplyAgentsMD creates or idempotently updates the managed AgentGit block inside path.
// Returns action: "created", "updated", or "unchanged".
func ApplyAgentsMD(path string, opts AgentsMDOptions) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", errors.New("install: AGENTS.md path is required")
	}
	existingRaw, err := os.ReadFile(path)
	existed := err == nil
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	block := GenerateAgentsMD(opts)
	next := replaceManagedBlock(string(existingRaw), agentsMDBegin, agentsMDEnd, block)
	if existed && string(existingRaw) == next {
		return "unchanged", nil
	}
	if err := infra.WriteStateFile(path, []byte(next)); err != nil {
		return "", err
	}
	if existed {
		return "updated", nil
	}
	return "created", nil
}

// Shell identifies a target shell for completion script generation.
type Shell string

const (
	ShellBash Shell = "bash"
	ShellZsh  Shell = "zsh"
	ShellFish Shell = "fish"
)

var agitSubcommands = []string{
	"init", "save", "log", "show", "diff", "status", "search",
	"fork", "merge", "checkout", "branch", "push", "pull", "clone",
	"file", "memory", "privacy", "secrets", "install", "hook", "mcp", "version",
}

// GenerateCompletions renders shell completion scripts for bash, zsh, or fish.
func GenerateCompletions(shell Shell, binName string) (string, error) {
	bin := strings.TrimSpace(binName)
	if bin == "" {
		bin = "agit"
	}
	cmds := strings.Join(agitSubcommands, " ")

	switch Shell(strings.ToLower(strings.TrimSpace(string(shell)))) {
	case ShellBash:
		return fmt.Sprintf(`# bash completion for %s
_%s_completions() {
  local cur="${COMP_WORDS[COMP_CWORD]}"
  local cmds="%s"
  if [[ ${COMP_CWORD} -eq 1 ]]; then
    COMPREPLY=( $(compgen -W "${cmds}" -- "${cur}") )
    return 0
  fi
}
complete -F _%s_completions %s
`, bin, bin, cmds, bin, bin), nil

	case ShellZsh:
		var lines strings.Builder
		lines.WriteString(fmt.Sprintf("#compdef %s\n\n", bin))
		lines.WriteString(fmt.Sprintf("_%s() {\n  local -a commands\n  commands=(\n", bin))
		for _, c := range agitSubcommands {
			lines.WriteString(fmt.Sprintf("    '%s:Run %s %s'\n", c, bin, c))
		}
		lines.WriteString("  )\n  _describe 'command' commands\n}\n")
		lines.WriteString(fmt.Sprintf("compdef _%s %s\n", bin, bin))
		return lines.String(), nil

	case ShellFish:
		var lines strings.Builder
		lines.WriteString(fmt.Sprintf("# fish completion for %s\n", bin))
		for _, c := range agitSubcommands {
			lines.WriteString(fmt.Sprintf("complete -c %s -n '__fish_use_subcommand' -a '%s' -d 'Run %s %s'\n", bin, c, bin, c))
		}
		return lines.String(), nil

	default:
		return "", fmt.Errorf("install: unsupported shell %q (expected bash, zsh, or fish)", shell)
	}
}

// SubskillSpec describes a generated AgentGit command subskill (SKILL.md).
type SubskillSpec struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Content     string `json:"content"`
}

// DefaultSubskills returns the standard AgentGit command subskills for agent runtimes.
func DefaultSubskills() []SubskillSpec {
	specs := []struct {
		name string
		desc string
		body string
	}{
		{
			name: "agit-save",
			desc: "Save the current agent session checkpoint into AgentGit with secret scanning.",
			body: "Run `agit save` to snapshot the current turn, update LOG/VIEW, and verify no secrets leak.",
		},
		{
			name: "agit-search",
			desc: "Search AgentGit sessions using structured qualifiers (in:, turns:, tool:, path:, is:public).",
			body: "Run `agit search \"<query>\"` supporting `in:prompt|reply|tool|output|edit|summary`, `turns:>N`, `tool:`, `path:`, and CJK terms.",
		},
		{
			name: "agit-fork",
			desc: "Fork an existing AgentGit session branch for parallel exploration.",
			body: "Run `agit fork <source-branch> <new-branch>` to branch session history cleanly.",
		},
		{
			name: "agit-merge",
			desc: "Merge two AgentGit session or memory branches with durable transaction locking.",
			body: "Run `agit merge <branch>` using `.git/AGIT_MERGE_TX` for crash-safe reconciliation.",
		},
		{
			name: "agit-memory",
			desc: "Manage, sync, and distill shared AgentGit memory documents.",
			body: "Use `agit memory list|get|set|sync|distill` with 3-way merge and take-mine conflict resolution.",
		},
		{
			name: "agit-privacy",
			desc: "Inspect privacy envelopes, redaction dictionary, and secret allowlist/blocklist state.",
			body: "Use `agit privacy status`, `agit secrets scan --stdin`, and `agit secrets review`.",
		},
	}

	out := make([]SubskillSpec, 0, len(specs))
	for _, s := range specs {
		content := fmt.Sprintf("---\nname: %s\ndescription: %s\n---\n\n# %s\n\n%s\n", s.name, s.desc, s.name, s.body)
		out = append(out, SubskillSpec{
			Name:        s.name,
			Description: s.desc,
			Content:     content,
		})
	}
	return out
}

// InstallSubskills writes all DefaultSubskills() to <baseDir>/<skill-name>/SKILL.md.
func InstallSubskills(baseDir string, dryRun bool) ([]string, error) {
	if strings.TrimSpace(baseDir) == "" {
		return nil, errors.New("install: subskills baseDir is required")
	}
	skills := DefaultSubskills()
	paths := make([]string, 0, len(skills))
	for _, s := range skills {
		p := filepath.Join(baseDir, s.Name, "SKILL.md")
		paths = append(paths, p)
		if dryRun {
			continue
		}
		if err := infra.WriteStateFile(p, []byte(s.Content)); err != nil {
			return nil, fmt.Errorf("write subskill %s: %w", s.Name, err)
		}
	}
	return paths, nil
}
