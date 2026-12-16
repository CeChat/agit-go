package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/CeChat/agit-go/internal/adapter/omp"
	"github.com/CeChat/agit-go/internal/domain/meta"
	"github.com/CeChat/agit-go/internal/domain/refs"
	"github.com/CeChat/agit-go/internal/domain/repo"
	"github.com/CeChat/agit-go/internal/domain/store"
	"github.com/CeChat/agit-go/internal/domain/workspace"
	"github.com/CeChat/agit-go/internal/exitcode"
	"github.com/CeChat/agit-go/internal/infra"
	"github.com/CeChat/agit-go/internal/ui"
)

const (
	agitGoModulePath     = "github.com/CeChat/agit-go"
	defaultUpgradeAPIURL = "https://api.github.com/repos/CeChat/agit-go/releases/latest"
	upgradeCheckTimeout  = 5 * time.Second
)

func addAnalyticsOpsCommands(root *cobra.Command, app *App) {
	addMonthCommand(root, app)
	addMemoryCommand(root, app)
	addProjectCommand(root, app)
	addRepairCommand(root, app)
	addUpgradeCommand(root, app)
	attachAnalyticsSubcommands(root, app)
}

func addMonthCommand(root *cobra.Command, app *App) {
	monthCmd := &cobra.Command{
		Use:   "month [YYYY-MM]",
		Short: "Aggregate monthly session and commit activity across all local AgentGit repos",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			targetMonth := time.Now().UTC().Format("2006-01")
			if len(args) == 1 {
				targetMonth = strings.TrimSpace(args[0])
				if _, err := time.Parse("2006-01", targetMonth); err != nil {
					return exitcode.Wrap(exitcode.Usage, fmt.Errorf("invalid month %q (expected YYYY-MM)", targetMonth))
				}
			}

			type monthSummary struct {
				Month            string         `json:"month"`
				ReposScanned     int            `json:"repos_scanned"`
				CommitCount      int            `json:"commit_count"`
				SessionCount     int            `json:"session_count"`
				AdoptedLinkCount int            `json:"adopted_link_count"`
				RuntimeBreakdown map[string]int `json:"runtime_breakdown"`
				TotalPrompts     int            `json:"total_prompts"`
				TotalReplies     int            `json:"total_replies"`
				TotalTools       int            `json:"total_tools"`
				TotalEdits       int            `json:"total_edits"`
			}

			summary := monthSummary{
				Month:            targetMonth,
				RuntimeBreakdown: make(map[string]int),
			}

			seenSessions := make(map[string]bool)
			ctx := cmd.Context()

			if reposDir, err := infra.ReposDir(); err == nil {
				owners, _ := os.ReadDir(reposDir)
				for _, o := range owners {
					if !o.IsDir() {
						continue
					}
					names, _ := os.ReadDir(filepath.Join(reposDir, o.Name()))
					for _, n := range names {
						if !n.IsDir() {
							continue
						}
						rp := repo.OpenAt(o.Name(), n.Name(), filepath.Join(reposDir, o.Name(), n.Name()))
						if !rp.Exists() {
							continue
						}
						summary.ReposScanned++

						seenCommits := make(map[string]bool)
						branches, _ := rp.Branches(ctx)
						for _, br := range branches {
							commits, _ := rp.Log(ctx, br, 0)
							branchActive := false
							for _, c := range commits {
								if matchesMonth(c.Timestamp, targetMonth) {
									branchActive = true
									if !seenCommits[c.Hash] {
										seenCommits[c.Hash] = true
										summary.CommitCount++
									}
								}
							}
							if !branchActive {
								if m, merr := rp.ShowMeta(ctx, br); merr == nil && m != nil {
									if matchesMonth(m.UpdatedAt, targetMonth) || matchesMonth(m.CreatedAt, targetMonth) {
										branchActive = true
									}
								}
							}
							if !branchActive {
								continue
							}
							sess, serr := rp.ShowSession(ctx, br)
							if serr != nil || sess == nil {
								continue
							}
							key := sess.ID
							if key == "" {
								key = fmt.Sprintf("%s/%s@%s", o.Name(), n.Name(), br)
							}
							if seenSessions[key] {
								continue
							}
							seenSessions[key] = true
							summary.SessionCount++
							rt := sess.Runtime
							if rt == "" {
								rt = "unknown"
							}
							summary.RuntimeBreakdown[rt]++
							counts := sess.Counts()
							summary.TotalPrompts += counts.Prompts
							summary.TotalReplies += counts.Replies
							summary.TotalTools += counts.Tools
							summary.TotalEdits += counts.Edits
						}
					}
				}
			}

			if links, err := store.List(); err == nil {
				for _, l := range links {
					if !matchesMonth(l.UpdatedAt, targetMonth) && !matchesMonth(l.CreatedAt, targetMonth) {
						continue
					}
					summary.AdoptedLinkCount++
					if !seenSessions[l.SessionID] {
						seenSessions[l.SessionID] = true
						summary.SessionCount++
						rt := l.Runtime
						if rt == "" {
							rt = "unknown"
						}
						summary.RuntimeBreakdown[rt]++
					}
				}
			}

			return app.EmitResult("month", summary, func() error {
				fmt.Fprintf(app.Out, "Monthly Activity (%s)\n", summary.Month)
				fmt.Fprintf(app.Out, "  Repositories scanned: %d\n", summary.ReposScanned)
				fmt.Fprintf(app.Out, "  Commits:              %d\n", summary.CommitCount)
				fmt.Fprintf(app.Out, "  Sessions:             %d (adopted links: %d)\n", summary.SessionCount, summary.AdoptedLinkCount)
				fmt.Fprintf(app.Out, "  Prompts / Replies:    %d / %d\n", summary.TotalPrompts, summary.TotalReplies)
				fmt.Fprintf(app.Out, "  Tools / File edits:   %d / %d\n", summary.TotalTools, summary.TotalEdits)

				if len(summary.RuntimeBreakdown) > 0 {
					fmt.Fprintln(app.Out)
					rts := make([]string, 0, len(summary.RuntimeBreakdown))
					for rt := range summary.RuntimeBreakdown {
						rts = append(rts, rt)
					}
					sort.Strings(rts)
					tbl := ui.NewTable("RUNTIME", "SESSIONS")
					for _, rt := range rts {
						tbl.AddRow(rt, strconv.Itoa(summary.RuntimeBreakdown[rt]))
					}
					fmt.Fprint(app.Out, tbl.Render())
				}
				return nil
			})
		},
	}
	root.AddCommand(monthCmd)
}

func matchesMonth(ts string, yyyyMM string) bool {
	ts = strings.TrimSpace(ts)
	if ts == "" {
		return false
	}
	if t, err := time.Parse(time.RFC3339, ts); err == nil {
		return t.UTC().Format("2006-01") == yyyyMM || t.Format("2006-01") == yyyyMM
	}
	return strings.HasPrefix(ts, yyyyMM)
}

type memoryLocation struct {
	Kind    string `json:"kind"` // "runtime_dir" or "workspace_file"
	Runtime string `json:"runtime,omitempty"`
	Name    string `json:"name"`
	Path    string `json:"path"`
	Exists  bool   `json:"exists"`
	Entries int    `json:"entries,omitempty"`
	Size    int64  `json:"size_bytes,omitempty"`
}

func discoverMemoryLocations() []memoryLocation {
	var out []memoryLocation

	home, homeErr := infra.UserHome()
	if homeErr == nil {
		ompDir, err := omp.AgentDir()
		if err != nil || ompDir == "" {
			ompDir = filepath.Join(home, ".omp", "agent")
		}
		runtimeDirs := []struct {
			runtime string
			name    string
			path    string
		}{
			{runtime: "omp", name: "OMP agent memory", path: ompDir},
			{runtime: "claude-code", name: "Claude Code projects", path: filepath.Join(home, ".claude", "projects")},
			{runtime: "codex", name: "Codex home", path: filepath.Join(home, ".codex")},
			{runtime: "pi", name: "Pi agent memory", path: filepath.Join(home, ".pi", "agent")},
			{runtime: "opencode", name: "OpenCode data", path: filepath.Join(home, ".local", "share", "opencode")},
			{runtime: "gemini-cli", name: "Gemini CLI home", path: filepath.Join(home, ".gemini")},
		}
		for _, rd := range runtimeDirs {
			loc := memoryLocation{
				Kind:    "runtime_dir",
				Runtime: rd.runtime,
				Name:    rd.name,
				Path:    rd.path,
			}
			if info, err := os.Stat(rd.path); err == nil && info.IsDir() {
				loc.Exists = true
				if entries, rerr := os.ReadDir(rd.path); rerr == nil {
					loc.Entries = len(entries)
				}
			}
			out = append(out, loc)
		}
	}

	if cwd, err := os.Getwd(); err == nil {
		candidates := []string{
			"MEMORY.md",
			"AGENTS.md",
			"CLAUDE.md",
			"GEMINI.md",
			filepath.Join(".omp", "MEMORY.md"),
			filepath.Join(".claude", "MEMORY.md"),
		}
		for _, rel := range candidates {
			full := filepath.Join(cwd, rel)
			if info, serr := os.Stat(full); serr == nil && !info.IsDir() {
				out = append(out, memoryLocation{
					Kind:   "workspace_file",
					Name:   filepath.ToSlash(rel),
					Path:   full,
					Exists: true,
					Size:   info.Size(),
				})
			}
		}
	}

	return out
}

func addMemoryCommand(root *cobra.Command, app *App) {
	memoryCmd := &cobra.Command{
		Use:   "memory",
		Short: "Discover and inspect runtime project memory directories and workspace memory files",
	}

	memoryCmd.AddCommand(&cobra.Command{
		Use:   "list",
		Short: "List discovered runtime memory directories and workspace MEMORY.md / AGENTS.md files",
		RunE: func(cmd *cobra.Command, args []string) error {
			locs := discoverMemoryLocations()
			return app.EmitResult("memory list", locs, func() error {
				tbl := ui.NewTable("KIND", "RUNTIME / FILE", "EXISTS", "PATH")
				for _, l := range locs {
					label := l.Runtime
					if label == "" {
						label = l.Name
					}
					status := "no"
					if l.Exists {
						status = "yes"
					}
					tbl.AddRow(l.Kind, label, status, l.Path)
				}
				fmt.Fprint(app.Out, tbl.Render())
				return nil
			})
		},
	})

	var pathsAll bool
	pathsCmd := &cobra.Command{
		Use:   "paths",
		Short: "Print paths of discovered runtime memory directories and workspace memory files",
		RunE: func(cmd *cobra.Command, args []string) error {
			locs := discoverMemoryLocations()
			var paths []string
			for _, l := range locs {
				if pathsAll || l.Exists {
					paths = append(paths, l.Path)
				}
			}
			return app.EmitResult("memory paths", map[string]any{
				"paths": paths,
				"all":   pathsAll,
			}, func() error {
				if len(paths) == 0 {
					fmt.Fprintln(app.Out, "No existing memory directories or files found (pass --all to show all candidate paths).")
					return nil
				}
				for _, p := range paths {
					fmt.Fprintln(app.Out, p)
				}
				return nil
			})
		},
	}
	pathsCmd.Flags().BoolVar(&pathsAll, "all", false, "include candidate runtime memory paths that do not exist yet")
	memoryCmd.AddCommand(pathsCmd)

	root.AddCommand(memoryCmd)
}

func addProjectCommand(root *cobra.Command, app *App) {
	projectCmd := &cobra.Command{
		Use:   "project",
		Short: "Manage AgentGit workspace bindings for local project directories",
	}

	// project list
	projectCmd.AddCommand(&cobra.Command{
		Use:   "list",
		Short: "List all bound project workspaces",
		RunE: func(cmd *cobra.Command, args []string) error {
			bindings, err := workspace.List()
			if err != nil {
				return err
			}
			return app.EmitResult("project list", bindings, func() error {
				if len(bindings) == 0 {
					fmt.Fprintln(app.Out, "No project workspaces bound.")
					return nil
				}
				tbl := ui.NewTable("DIR", "REPO", "BRANCH", "AUTO-SAVE")
				for _, b := range bindings {
					branch := b.PinnedBranch
					if branch == "" {
						branch = "main"
					}
					tbl.AddRow(b.Dir, b.RepoFullName(), branch, strconv.FormatBool(b.AutoSave))
				}
				fmt.Fprint(app.Out, tbl.Render())
				return nil
			})
		},
	})

	// project status
	projectCmd.AddCommand(&cobra.Command{
		Use:   "status",
		Short: "Show the AgentGit workspace binding for the current directory",
		RunE: func(cmd *cobra.Command, args []string) error {
			cwd, err := os.Getwd()
			if err != nil {
				return err
			}
			b, err := workspace.Resolve(cwd)
			if err != nil {
				return err
			}
			return app.EmitResult("project status", map[string]any{
				"cwd":     cwd,
				"bound":   b != nil,
				"binding": b,
			}, func() error {
				if b == nil {
					fmt.Fprintf(app.Out, "Directory %s is not bound to an AgentGit repository.\n", cwd)
					return nil
				}
				branch := b.PinnedBranch
				if branch == "" {
					branch = "main"
				}
				fmt.Fprintf(app.Out, "Workspace: %s\n", b.Dir)
				fmt.Fprintf(app.Out, "Repo:      %s\n", b.RepoFullName())
				fmt.Fprintf(app.Out, "Branch:    %s\n", branch)
				fmt.Fprintf(app.Out, "Auto-save: %v\n", b.AutoSave)
				return nil
			})
		},
	})

	// project bind <owner/repo>
	var bindBranch string
	var bindAutoSave bool
	bindCmd := &cobra.Command{
		Use:   "bind <owner/repo>",
		Short: "Bind the current directory to an AgentGit repository",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			r, err := refs.Parse(args[0])
			if err != nil || r.Owner == "" || r.Repo == "" {
				return exitcode.Wrap(exitcode.Ref, fmt.Errorf("expected owner/repo, got %q", args[0]))
			}
			cwd, err := os.Getwd()
			if err != nil {
				return err
			}
			branch := strings.TrimSpace(bindBranch)
			if branch == "" {
				branch = r.Branch
			}
			if branch == "" {
				branch = "main"
			}
			binding := workspace.Binding{
				Dir:          cwd,
				Owner:        r.Owner,
				Repo:         r.Repo,
				PinnedBranch: branch,
				AutoSave:     bindAutoSave,
			}
			if err := workspace.Bind(binding); err != nil {
				return err
			}
			return app.EmitResult("project bind", binding, func() error {
				fmt.Fprintf(app.Out, "Bound %s -> %s/%s@%s\n", cwd, binding.Owner, binding.Repo, binding.PinnedBranch)
				return nil
			})
		},
	}
	bindCmd.Flags().StringVar(&bindBranch, "branch", "", "pinned branch name (default: main)")
	bindCmd.Flags().BoolVar(&bindAutoSave, "auto-save", true, "enable automatic session saving")
	projectCmd.AddCommand(bindCmd)

	// project unbind
	projectCmd.AddCommand(&cobra.Command{
		Use:   "unbind",
		Short: "Remove the AgentGit workspace binding for the current directory",
		RunE: func(cmd *cobra.Command, args []string) error {
			cwd, err := os.Getwd()
			if err != nil {
				return err
			}
			removed, err := workspace.Unbind(cwd)
			if err != nil {
				return err
			}
			unboundDir := cwd
			if !removed {
				if b, rerr := workspace.Resolve(cwd); rerr == nil && b != nil {
					removed, err = workspace.Unbind(b.Dir)
					if err != nil {
						return err
					}
					unboundDir = b.Dir
				}
			}
			return app.EmitResult("project unbind", map[string]any{
				"dir":     unboundDir,
				"removed": removed,
			}, func() error {
				if removed {
					fmt.Fprintf(app.Out, "Unbound %s\n", unboundDir)
				} else {
					fmt.Fprintf(app.Out, "Directory %s was not bound.\n", cwd)
				}
				return nil
			})
		},
	})

	root.AddCommand(projectCmd)
}

func addRepairCommand(root *cobra.Command, app *App) {
	var repairDryRun bool
	repairCmd := &cobra.Command{
		Use:   "repair [owner/repo]",
		Short: "Verify and repair stale local store links and signing key health",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var filterOwner, filterRepo string
			if len(args) == 1 {
				r, err := refs.Parse(args[0])
				if err != nil || r.Owner == "" || r.Repo == "" {
					return exitcode.Wrap(exitcode.Ref, fmt.Errorf("expected owner/repo, got %q", args[0]))
				}
				filterOwner, filterRepo = r.Owner, r.Repo
			}

			type repairIssue struct {
				Kind     string `json:"kind"`
				Target   string `json:"target"`
				Reason   string `json:"reason"`
				Action   string `json:"action"`
				Repaired bool   `json:"repaired"`
			}

			var issues []repairIssue
			signingKeyHealthy := true

			// 1. Check signing key health.
			keyPath, keyPathErr := meta.SigningKeyPath()
			if keyPathErr != nil {
				signingKeyHealthy = false
				issues = append(issues, repairIssue{
					Kind:   "signing_key",
					Target: "signing.key",
					Reason: keyPathErr.Error(),
					Action: "manual check required",
				})
			} else if _, statErr := os.Stat(keyPath); errors.Is(statErr, os.ErrNotExist) {
				signingKeyHealthy = false
				repaired := false
				if !repairDryRun {
					if _, genErr := meta.LoadOrGenerateKey(); genErr == nil {
						repaired = true
						signingKeyHealthy = true
					}
				}
				issues = append(issues, repairIssue{
					Kind:     "signing_key",
					Target:   keyPath,
					Reason:   "signing key missing",
					Action:   "generate Ed25519 signing key",
					Repaired: repaired,
				})
			} else if _, loadErr := meta.LoadOrGenerateKeyAt(keyPath); loadErr != nil {
				signingKeyHealthy = false
				repaired := false
				if !repairDryRun {
					_ = os.Remove(keyPath)
					if _, genErr := meta.LoadOrGenerateKey(); genErr == nil {
						repaired = true
						signingKeyHealthy = true
					}
				}
				issues = append(issues, repairIssue{
					Kind:     "signing_key",
					Target:   keyPath,
					Reason:   fmt.Sprintf("corrupt signing key: %v", loadErr),
					Action:   "regenerate Ed25519 signing key",
					Repaired: repaired,
				})
			}

			// 2. Check adopted links for missing native files or missing repos.
			links, err := store.List()
			if err != nil {
				return err
			}
			linksChecked := 0
			for _, l := range links {
				if filterOwner != "" && (l.Owner != filterOwner || l.Repo != filterRepo) {
					continue
				}
				linksChecked++

				var reasons []string
				if l.NativePath != "" {
					if _, serr := os.Stat(l.NativePath); errors.Is(serr, os.ErrNotExist) {
						reasons = append(reasons, fmt.Sprintf("missing native file %s", l.NativePath))
					}
				}
				rp, rerr := repo.Open(l.Owner, l.Repo)
				if rerr != nil || !rp.Exists() {
					reasons = append(reasons, fmt.Sprintf("missing repository %s/%s", l.Owner, l.Repo))
				}

				if len(reasons) > 0 {
					repaired := false
					if !repairDryRun {
						if deleted, derr := store.Delete(l.SessionID); derr == nil && deleted {
							repaired = true
						}
					}
					issues = append(issues, repairIssue{
						Kind:     "stale_link",
						Target:   fmt.Sprintf("%s (%s/%s@%s)", l.SessionID, l.Owner, l.Repo, l.Branch),
						Reason:   strings.Join(reasons, "; "),
						Action:   "remove stale link from local store",
						Repaired: repaired,
					})
				}
			}

			repairedCount := 0
			for _, iss := range issues {
				if iss.Repaired {
					repairedCount++
				}
			}

			return app.EmitResult("repair", map[string]any{
				"dry_run":             repairDryRun,
				"signing_key_healthy": signingKeyHealthy,
				"links_checked":       linksChecked,
				"issues_found":        len(issues),
				"repaired_count":      repairedCount,
				"issues":              issues,
			}, func() error {
				mode := "repair"
				if repairDryRun {
					mode = "dry-run"
				}
				fmt.Fprintf(app.Out, "Repair (%s): checked %d link(s), signing_key_ok=%v, issues=%d, repaired=%d\n",
					mode, linksChecked, signingKeyHealthy, len(issues), repairedCount)
				if len(issues) == 0 {
					fmt.Fprintln(app.Out, "Everything looks healthy.")
					return nil
				}
				tbl := ui.NewTable("KIND", "TARGET", "REASON", "STATUS")
				for _, iss := range issues {
					status := "would repair"
					if !repairDryRun {
						if iss.Repaired {
							status = "repaired"
						} else {
							status = "failed"
						}
					}
					tbl.AddRow(iss.Kind, iss.Target, iss.Reason, status)
				}
				fmt.Fprint(app.Out, tbl.Render())
				return nil
			})
		},
	}
	repairCmd.Flags().BoolVar(&repairDryRun, "dry-run", false, "report issues without modifying local state")
	root.AddCommand(repairCmd)
}

type githubReleaseAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

type githubLatestRelease struct {
	TagName string               `json:"tag_name"`
	HTMLURL string               `json:"html_url"`
	Assets  []githubReleaseAsset `json:"assets"`
}

func fetchLatestRelease(ctx context.Context, apiURL string) (*githubLatestRelease, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	reqCtx, cancel := context.WithTimeout(ctx, upgradeCheckTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, apiURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "aggo/"+Version)

	client := &http.Client{Timeout: upgradeCheckTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub Releases API returned HTTP %d", resp.StatusCode)
	}

	var rel githubLatestRelease
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&rel); err != nil {
		return nil, fmt.Errorf("decode release response: %w", err)
	}
	return &rel, nil
}

func normalizeReleaseVersion(v string) string {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(v, "aggo-v")
	v = strings.TrimPrefix(v, "agit-v")
	v = strings.TrimPrefix(v, "v")
	return strings.TrimSpace(v)
}

func parseSemverTriplet(v string) ([3]int, bool) {
	v = normalizeReleaseVersion(v)
	if v == "" {
		return [3]int{}, false
	}
	if idx := strings.IndexAny(v, "-+"); idx >= 0 {
		v = v[:idx]
	}
	parts := strings.Split(v, ".")
	if len(parts) < 2 || len(parts) > 3 {
		return [3]int{}, false
	}
	var nums [3]int
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return [3]int{}, false
		}
		nums[i] = n
	}
	return nums, true
}

func isNewerVersion(current, latest string) bool {
	curNorm := normalizeReleaseVersion(current)
	latNorm := normalizeReleaseVersion(latest)
	if latNorm == "" || curNorm == latNorm {
		return false
	}
	curTriplet, curOK := parseSemverTriplet(curNorm)
	latTriplet, latOK := parseSemverTriplet(latNorm)
	if curOK && latOK {
		for i := 0; i < 3; i++ {
			if latTriplet[i] != curTriplet[i] {
				return latTriplet[i] > curTriplet[i]
			}
		}
		return false
	}
	return latNorm != curNorm
}

func platformTarget(goos, goarch string) string {
	switch goos + "/" + goarch {
	case "linux/amd64":
		return "x86_64-unknown-linux-musl"
	case "linux/arm64":
		return "aarch64-unknown-linux-musl"
	case "darwin/amd64":
		return "x86_64-apple-darwin"
	case "darwin/arm64":
		return "aarch64-apple-darwin"
	case "windows/amd64":
		return "x86_64-pc-windows-msvc"
	default:
		return ""
	}
}

func findMatchingAssetURL(assets []githubReleaseAsset, latestVersion, goos, goarch string) string {
	target := platformTarget(goos, goarch)
	if target == "" {
		return ""
	}
	expected := ""
	if latestVersion != "" {
		expected = fmt.Sprintf("aggo-%s-%s.tar.gz", latestVersion, target)
	}
	suffix := "-" + target + ".tar.gz"
	fallback := ""
	for _, a := range assets {
		if a.BrowserDownloadURL == "" {
			continue
		}
		if expected != "" && a.Name == expected {
			return a.BrowserDownloadURL
		}
		if fallback == "" && (strings.HasPrefix(a.Name, "aggo-") || strings.HasPrefix(a.Name, "agit-")) && strings.HasSuffix(a.Name, suffix) {
			fallback = a.BrowserDownloadURL
		}
	}
	return fallback
}

func addUpgradeCommand(root *cobra.Command, app *App) {
	var upgradeCheck, upgradeDryRun, upgradeApply bool
	upgradeCmd := &cobra.Command{
		Use:   "upgrade",
		Short: "Show current aggo version and upgrade instructions",
		RunE: func(cmd *cobra.Command, args []string) error {
			installCmd := fmt.Sprintf("go install %s/cmd/aggo@latest", agitGoModulePath)
			repoURL := "https://" + agitGoModulePath

			payload := map[string]any{
				"current_version": Version,
				"module":          agitGoModulePath,
				"repository":      repoURL,
				"check":           upgradeCheck,
				"dry_run":         upgradeDryRun,
				"apply":           upgradeApply,
				"status":          "instructions",
				"install_command": installCmd,
			}

			var (
				latestVersion   string
				releaseURL      string
				assetURL        string
				updateAvailable bool
				checkErr        error
			)

			if upgradeCheck || upgradeDryRun || upgradeApply {
				apiURL := strings.TrimSpace(os.Getenv("AGIT_UPGRADE_API_URL"))
				if apiURL == "" {
					apiURL = defaultUpgradeAPIURL
				}
				rel, err := fetchLatestRelease(cmd.Context(), apiURL)
				if err != nil {
					checkErr = err
					payload["status"] = "check_failed"
					payload["update_available"] = false
					payload["check_error"] = err.Error()
				} else {
					latestVersion = normalizeReleaseVersion(rel.TagName)
					releaseURL = strings.TrimSpace(rel.HTMLURL)
					updateAvailable = isNewerVersion(Version, latestVersion)
					assetURL = findMatchingAssetURL(rel.Assets, latestVersion, runtime.GOOS, runtime.GOARCH)

					payload["tag_name"] = rel.TagName
					payload["latest_version"] = latestVersion
					payload["update_available"] = updateAvailable
					if releaseURL != "" {
						payload["release_url"] = releaseURL
					}
					if assetURL != "" {
						payload["asset_url"] = assetURL
					}
					if updateAvailable {
						payload["status"] = "update_available"
					} else {
						payload["status"] = "up_to_date"
					}
				}
			}

			return app.EmitResult("upgrade", payload, func() error {
				fmt.Fprintf(app.Out, "aggo version: %s\n", Version)
				if upgradeCheck {
					fmt.Fprintf(app.Out, "Source repository: %s\n", repoURL)
					if checkErr != nil {
						fmt.Fprintf(app.Out, "Check status: unable to check latest release (%v)\n", checkErr)
					} else {
						if releaseURL != "" {
							fmt.Fprintf(app.Out, "Latest release: %s (%s)\n", latestVersion, releaseURL)
						} else {
							fmt.Fprintf(app.Out, "Latest release: %s\n", latestVersion)
						}
						if updateAvailable {
							fmt.Fprintf(app.Out, "Check status: update available (%s -> %s)\n", Version, latestVersion)
						} else {
							fmt.Fprintf(app.Out, "Check status: already up to date (%s)\n", Version)
						}
						if assetURL != "" {
							fmt.Fprintf(app.Out, "Platform archive: %s\n", assetURL)
						}
					}
				}
				fmt.Fprintf(app.Out, "Upgrade with:\n  %s\n", installCmd)
				return nil
			})
		},
	}
	upgradeCmd.Flags().BoolVar(&upgradeCheck, "check", false, "check GitHub Releases for a newer aggo version")
	upgradeCmd.Flags().BoolVar(&upgradeDryRun, "dry-run", false, "preview upgrade without modifying binary")
	upgradeCmd.Flags().BoolVar(&upgradeApply, "apply", false, "download and apply the latest GitHub release")
	root.AddCommand(upgradeCmd)
}
