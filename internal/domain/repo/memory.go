package repo

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/CeChat/agit-go/internal/adapter"
	"github.com/CeChat/agit-go/internal/domain/turn"
)

const memoryDirName = "memory"

// MergeStrategy controls conflict resolution during MemorySync.
type MergeStrategy string

const (
	MergeThreeWay   MergeStrategy = "three-way"
	MergeTakeMine   MergeStrategy = "take-mine"
	MergeTakeTheirs MergeStrategy = "take-theirs"
)

// MergeResult summarizes the output of a 3-way or take-mine memory merge.
type MergeResult struct {
	Content    string   `json:"content"`
	Conflicted bool     `json:"conflicted"`
	Conflicts  []string `json:"conflicts,omitempty"`
}

func memoryRelPath(key string) (string, error) {
	k := strings.TrimSpace(key)
	k = strings.TrimPrefix(k, memoryDirName+"/")
	k = strings.TrimSuffix(k, ".md")
	if k == "" || strings.Contains(k, "..") || strings.HasPrefix(k, "/") {
		return "", fmt.Errorf("repo: invalid memory key %q", key)
	}
	return memoryDirName + "/" + filepath.ToSlash(k) + ".md", nil
}

// MemorySet creates or updates a memory entry under memory/<key>.md and commits it
// when commitMsg is non-empty (or stages it if commitMsg == "").
func (r *Repo) MemorySet(ctx context.Context, key, content, commitMsg string) (string, error) {
	rel, err := memoryRelPath(key)
	if err != nil {
		return "", err
	}
	if !strings.HasSuffix(content, "\n") && content != "" {
		content += "\n"
	}
	if err := r.FileAdd(ctx, rel, []byte(content)); err != nil {
		return "", err
	}
	if strings.TrimSpace(commitMsg) != "" {
		return r.FileCommit(ctx, commitMsg)
	}
	return "", nil
}

// MemoryGet reads memory/<key>.md from the working tree.
func (r *Repo) MemoryGet(ctx context.Context, key string) (string, error) {
	rel, err := memoryRelPath(key)
	if err != nil {
		return "", err
	}
	b, err := r.FileGet(ctx, "", rel)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// MemoryList lists all memory keys stored under memory/ in the working tree.
func (r *Repo) MemoryList(_ context.Context) ([]string, error) {
	root := filepath.Join(r.Dir, memoryDirName)
	var keys []string
	err := filepath.Walk(root, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			if errors.Is(walkErr, os.ErrNotExist) {
				return nil
			}
			return walkErr
		}
		if info.IsDir() || !strings.HasSuffix(info.Name(), ".md") {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		keys = append(keys, strings.TrimSuffix(filepath.ToSlash(rel), ".md"))
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(keys)
	return keys, nil
}

// MemoryDelete deletes memory/<key>.md and optionally commits the removal.
func (r *Repo) MemoryDelete(ctx context.Context, key, commitMsg string) (string, error) {
	rel, err := memoryRelPath(key)
	if err != nil {
		return "", err
	}
	if err := r.FileRm(ctx, rel, false); err != nil {
		return "", err
	}
	if strings.TrimSpace(commitMsg) != "" {
		return r.FileCommit(ctx, commitMsg)
	}
	return "", nil
}

// MergeMemoryText merges base, mine, and theirs memory documents using a deterministic
// line-level 3-way merge or take-mine / take-theirs strategy.
func MergeMemoryText(base, mine, theirs string, strategy MergeStrategy) MergeResult {
	if mine == theirs {
		return MergeResult{Content: mine}
	}
	if mine == base {
		return MergeResult{Content: theirs}
	}
	if theirs == base {
		return MergeResult{Content: mine}
	}

	if strategy == MergeTakeMine {
		return MergeResult{Content: mine}
	}
	if strategy == MergeTakeTheirs {
		return MergeResult{Content: theirs}
	}

	// Line-by-line 3-way merge.
	baseLines := splitLinesKeep(base)
	mineLines := splitLinesKeep(mine)
	theirLines := splitLinesKeep(theirs)

	maxLen := len(baseLines)
	if len(mineLines) > maxLen {
		maxLen = len(mineLines)
	}
	if len(theirLines) > maxLen {
		maxLen = len(theirLines)
	}

	var out []string
	var conflicts []string
	for i := 0; i < maxLen; i++ {
		b := lineAt(baseLines, i)
		m := lineAt(mineLines, i)
		th := lineAt(theirLines, i)

		switch {
		case m == th:
			if m != "" || i < len(mineLines) {
				out = append(out, m)
			}
		case m == b:
			if th != "" || i < len(theirLines) {
				out = append(out, th)
			}
		case th == b:
			if m != "" || i < len(mineLines) {
				out = append(out, m)
			}
		default:
			conflicts = append(conflicts, fmt.Sprintf("line %d: mine=%q theirs=%q", i+1, m, th))
			out = append(out,
				"<<<<<<< MINE",
				m,
				"=======",
				th,
				">>>>>>> THEIRS",
			)
		}
	}

	res := strings.Join(out, "\n")
	if res != "" && !strings.HasSuffix(res, "\n") {
		res += "\n"
	}
	return MergeResult{
		Content:    res,
		Conflicted: len(conflicts) > 0,
		Conflicts:  conflicts,
	}
}

// MemorySync merges local memory/<key>.md with base and theirs according to strategy,
// writing the merged result and optionally committing it.
func (r *Repo) MemorySync(ctx context.Context, key, base, theirs string, strategy MergeStrategy, commitMsg string) (MergeResult, error) {
	mine, err := r.MemoryGet(ctx, key)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return MergeResult{}, err
	}
	res := MergeMemoryText(base, mine, theirs, strategy)
	if _, err := r.MemorySet(ctx, key, res.Content, commitMsg); err != nil {
		return res, err
	}
	return res, nil
}

// MemoryDistill extracts structured highlights (title, turns, prompts, edited files,
// and tools used) from session and writes them to memory/<key>.md.
func (r *Repo) MemoryDistill(ctx context.Context, key string, session *adapter.Session, commitMsg string) (string, error) {
	if session == nil {
		return "", errors.New("repo: session is required for MemoryDistill")
	}
	turns := turn.Split(session)
	var b strings.Builder
	title := strings.TrimSpace(session.Title)
	if title == "" {
		title = key
	}
	b.WriteString(fmt.Sprintf("# %s\n\n", title))
	if session.Runtime != "" {
		b.WriteString(fmt.Sprintf("- Runtime: `%s`\n", session.Runtime))
	}
	b.WriteString(fmt.Sprintf("- Turns: %d\n\n", len(turns)))

	toolsSeen := make(map[string]struct{})
	pathsSeen := make(map[string]struct{})
	b.WriteString("## Prompts & Decisions\n\n")
	for i, t := range turns {
		for _, ev := range t.Events {
			if ev.Kind == adapter.EventUserPrompt && strings.TrimSpace(ev.Text) != "" {
				summary := strings.TrimSpace(ev.Text)
				if len(summary) > 160 {
					summary = summary[:160] + "..."
				}
				b.WriteString(fmt.Sprintf("%d. %s\n", i+1, strings.ReplaceAll(summary, "\n", " ")))
			}
			if ev.Tool != "" {
				toolsSeen[ev.Tool] = struct{}{}
			}
			for _, p := range ev.Paths {
				if p != "" {
					pathsSeen[p] = struct{}{}
				}
			}
		}
	}

	if len(pathsSeen) > 0 {
		paths := make([]string, 0, len(pathsSeen))
		for p := range pathsSeen {
			paths = append(paths, p)
		}
		sort.Strings(paths)
		b.WriteString("\n## Touched Files\n\n")
		for _, p := range paths {
			b.WriteString(fmt.Sprintf("- `%s`\n", p))
		}
	}
	if len(toolsSeen) > 0 {
		tools := make([]string, 0, len(toolsSeen))
		for tname := range toolsSeen {
			tools = append(tools, tname)
		}
		sort.Strings(tools)
		b.WriteString("\n## Tools Used\n\n")
		b.WriteString("- " + strings.Join(tools, ", ") + "\n")
	}

	doc := b.String()
	if _, err := r.MemorySet(ctx, key, doc, commitMsg); err != nil {
		return "", err
	}
	return doc, nil
}

func splitLinesKeep(s string) []string {
	s = strings.TrimSuffix(s, "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

func lineAt(lines []string, idx int) string {
	if idx < 0 || idx >= len(lines) {
		return ""
	}
	return lines[idx]
}
