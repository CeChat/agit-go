// Package repo manages local AgentGit Git repositories under
// $AGIT_HOME/repos/<owner>/<name> using infra.RunGit.
package repo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/CeChat/agit-go/internal/adapter"
	"github.com/CeChat/agit-go/internal/domain/meta"
	"github.com/CeChat/agit-go/internal/domain/storage"
	"github.com/CeChat/agit-go/internal/domain/turn"
	"github.com/CeChat/agit-go/internal/infra"
)

const (
	defaultGitBranch = "main"
	defaultGitUser   = "AgentGit"
	defaultGitEmail  = "agit@agent-git.local"
)

// Repo manages a single AgentGit Git repository on disk.
type Repo struct {
	Owner string
	Name  string
	Dir   string
}

// Open returns a Repo handle for $AGIT_HOME/repos/<owner>/<name>.
func Open(owner, name string) (*Repo, error) {
	dir, err := infra.RepoDir(owner, name)
	if err != nil {
		return nil, err
	}
	return &Repo{
		Owner: owner,
		Name:  name,
		Dir:   dir,
	}, nil
}

// OpenAt returns a Repo handle pointing to an explicit directory path.
func OpenAt(owner, name, dir string) *Repo {
	return &Repo{
		Owner: owner,
		Name:  name,
		Dir:   dir,
	}
}

// Exists reports whether the repository directory contains a Git repository.
func (r *Repo) Exists() bool {
	if r == nil || r.Dir == "" {
		return false
	}
	_, err := os.Stat(filepath.Join(r.Dir, ".git"))
	return err == nil
}

// Init initializes the Git repository at r.Dir with defaultBranch (defaults to "main")
// and configures local commit identity so commits succeed without global git config.
func (r *Repo) Init(ctx context.Context, defaultBranch string) error {
	if r == nil || r.Dir == "" {
		return errors.New("repository directory is empty")
	}
	branch := strings.TrimSpace(defaultBranch)
	if branch == "" {
		branch = defaultGitBranch
	}
	if err := os.MkdirAll(r.Dir, 0o755); err != nil {
		return fmt.Errorf("create repo dir %s: %w", r.Dir, err)
	}
	if !r.Exists() {
		if _, err := infra.RunGit(ctx, r.Dir, nil, "init", "-b", branch); err != nil {
			return fmt.Errorf("git init: %w", err)
		}
	}
	if _, err := infra.RunGit(ctx, r.Dir, nil, "config", "user.name", defaultGitUser); err != nil {
		return fmt.Errorf("configure git user.name: %w", err)
	}
	if _, err := infra.RunGit(ctx, r.Dir, nil, "config", "user.email", defaultGitEmail); err != nil {
		return fmt.Errorf("configure git user.email: %w", err)
	}
	return nil
}

// CommitOptions configures CommitSession.
type CommitOptions struct {
	Session    *adapter.Session
	Raw        []byte
	Meta       *meta.SessionMeta
	Message    string
	Author     string
	Tag        string
	TagMessage string
	AllowEmpty bool
	SkipSign   bool
}

// CommitResult summarizes the outcome of CommitSession.
type CommitResult struct {
	CommitHash string
	Branch     string
	Tag        string
	Meta       *meta.SessionMeta
	Manifest   *storage.Manifest
	NoChange   bool
}

// CommitSession writes content-addressed session storage and signed metadata,
// stages all changes, creates a Git commit, and optionally creates a tag.
func (r *Repo) CommitSession(ctx context.Context, opts CommitOptions) (*CommitResult, error) {
	if opts.Session == nil {
		return nil, errors.New("session is required")
	}
	if !r.Exists() {
		if err := r.Init(ctx, defaultGitBranch); err != nil {
			return nil, err
		}
	}

	branch, err := r.CurrentBranch(ctx)
	if err != nil || branch == "" {
		branch = defaultGitBranch
	}

	turns := turn.Split(opts.Session)
	headHash := turn.HeadHash(turns)
	now := time.Now().UTC().Format(time.RFC3339)

	var m meta.SessionMeta
	if opts.Meta != nil {
		m = *opts.Meta
	}
	if m.Version == 0 {
		m.Version = meta.CurrentVersion
	}
	if m.SessionID == "" {
		m.SessionID = opts.Session.ID
	}
	if m.Runtime == "" {
		m.Runtime = opts.Session.Runtime
	}
	if m.Cwd == "" {
		m.Cwd = opts.Session.Cwd
	}
	if m.Title == "" {
		m.Title = opts.Session.Title
		if m.Title == "" {
			m.Title = opts.Session.Gist(80)
		}
	}
	if m.Author == "" {
		m.Author = opts.Author
	}
	if m.Repo == "" && r.Owner != "" && r.Name != "" {
		m.Repo = r.Owner + "/" + r.Name
	}
	if m.Branch == "" {
		m.Branch = branch
	}
	m.TurnCount = len(turns)
	m.EventCount = len(opts.Session.Events)
	m.HeadTurnHash = headHash
	if m.CreatedAt == "" {
		m.CreatedAt = now
	}
	m.UpdatedAt = now

	if !opts.SkipSign {
		if err := meta.Sign(&m); err != nil {
			return nil, fmt.Errorf("sign session metadata: %w", err)
		}
	}

	manifest, err := storage.WriteSession(r.Dir, opts.Session, opts.Raw, &m)
	if err != nil {
		return nil, fmt.Errorf("write session storage: %w", err)
	}

	if _, err := infra.RunGit(ctx, r.Dir, nil, "add", "-A"); err != nil {
		return nil, fmt.Errorf("git add: %w", err)
	}

	st, err := r.Status(ctx)
	if err != nil {
		return nil, err
	}
	if st.Clean && !opts.AllowEmpty {
		head, headErr := r.headCommit(ctx)
		if headErr == nil && head != "" {
			if opts.Tag != "" {
				if err := r.CreateTag(ctx, opts.Tag, head, opts.TagMessage); err != nil {
					return nil, err
				}
			}
			return &CommitResult{
				CommitHash: head,
				Branch:     branch,
				Tag:        opts.Tag,
				Meta:       &m,
				Manifest:   manifest,
				NoChange:   true,
			}, nil
		}
	}

	msg := strings.TrimSpace(opts.Message)
	if msg == "" {
		if m.Title != "" {
			msg = fmt.Sprintf("session(%s): %s", m.Runtime, m.Title)
		} else {
			msg = fmt.Sprintf("session(%s): %d turns", m.Runtime, m.TurnCount)
		}
	}

	commitArgs := []string{"commit", "-m", msg}
	if opts.AllowEmpty {
		commitArgs = append(commitArgs, "--allow-empty")
	}
	if _, err := infra.RunGit(ctx, r.Dir, nil, commitArgs...); err != nil {
		return nil, fmt.Errorf("git commit: %w", err)
	}

	commitHash, err := r.headCommit(ctx)
	if err != nil {
		return nil, err
	}

	if opts.Tag != "" {
		if err := r.CreateTag(ctx, opts.Tag, commitHash, opts.TagMessage); err != nil {
			return nil, err
		}
	}

	return &CommitResult{
		CommitHash: commitHash,
		Branch:     branch,
		Tag:        opts.Tag,
		Meta:       &m,
		Manifest:   manifest,
	}, nil
}

// Branches lists local branch names in the repository.
func (r *Repo) Branches(ctx context.Context) ([]string, error) {
	res, err := infra.RunGit(ctx, r.Dir, nil, "for-each-ref", "--format=%(refname:short)", "refs/heads/")
	if err != nil {
		return nil, err
	}
	return splitLines(res.Stdout), nil
}

// CreateBranch creates a new branch at startPoint (or HEAD if empty) and
// optionally checks it out.
func (r *Repo) CreateBranch(ctx context.Context, name string, startPoint string, checkout bool) error {
	if strings.TrimSpace(name) == "" {
		return errors.New("branch name is required")
	}
	var args []string
	if checkout {
		args = []string{"checkout", "-b", name}
	} else {
		args = []string{"branch", name}
	}
	if strings.TrimSpace(startPoint) != "" {
		args = append(args, startPoint)
	}
	_, err := infra.RunGit(ctx, r.Dir, nil, args...)
	return err
}

// DeleteBranch deletes a local branch. Set force=true for unmerged branches.
func (r *Repo) DeleteBranch(ctx context.Context, name string, force bool) error {
	if strings.TrimSpace(name) == "" {
		return errors.New("branch name is required")
	}
	flag := "-d"
	if force {
		flag = "-D"
	}
	_, err := infra.RunGit(ctx, r.Dir, nil, "branch", flag, name)
	return err
}

// CurrentBranch returns the currently checked-out branch name (or empty if detached).
func (r *Repo) CurrentBranch(ctx context.Context) (string, error) {
	res, err := infra.RunGit(ctx, r.Dir, nil, "symbolic-ref", "--short", "HEAD")
	if err != nil {
		// Detached HEAD returns non-zero on symbolic-ref; check rev-parse.
		if _, revErr := infra.RunGit(ctx, r.Dir, nil, "rev-parse", "--verify", "HEAD"); revErr == nil {
			return "", nil
		}
		return "", err
	}
	return strings.TrimSpace(res.Stdout), nil
}

// Checkout switches the working tree to ref (branch, tag, or commit).
func (r *Repo) Checkout(ctx context.Context, ref string) error {
	if strings.TrimSpace(ref) == "" {
		return errors.New("checkout target is required")
	}
	_, err := infra.RunGit(ctx, r.Dir, nil, "checkout", ref)
	return err
}

// Tags returns all tag names sorted lexicographically.
func (r *Repo) Tags(ctx context.Context) ([]string, error) {
	res, err := infra.RunGit(ctx, r.Dir, nil, "tag", "--list")
	if err != nil {
		return nil, err
	}
	return splitLines(res.Stdout), nil
}

// CreateTag creates a lightweight or annotated tag (when message is non-empty)
// pointing at ref (or HEAD if ref is empty).
func (r *Repo) CreateTag(ctx context.Context, name string, ref string, message string) error {
	if strings.TrimSpace(name) == "" {
		return errors.New("tag name is required")
	}
	var args []string
	if strings.TrimSpace(message) != "" {
		args = []string{"tag", "-a", name, "-m", message}
	} else {
		args = []string{"tag", name}
	}
	if strings.TrimSpace(ref) != "" {
		args = append(args, ref)
	}
	_, err := infra.RunGit(ctx, r.Dir, nil, args...)
	return err
}

// CommitInfo describes a single Git commit in history.
type CommitInfo struct {
	Hash      string `json:"hash"`
	ShortHash string `json:"short_hash"`
	Author    string `json:"author"`
	Email     string `json:"email"`
	Timestamp string `json:"timestamp"`
	Subject   string `json:"subject"`
}

// Log returns commit history for ref (defaults to HEAD) up to limit commits (0 = all).
func (r *Repo) Log(ctx context.Context, ref string, limit int) ([]CommitInfo, error) {
	const sep = "\x1f"
	format := strings.Join([]string{"%H", "%h", "%an", "%ae", "%aI", "%s"}, sep)
	args := []string{"log", "--format=" + format}
	if limit > 0 {
		args = append(args, "-n", strconv.Itoa(limit))
	}
	if strings.TrimSpace(ref) != "" {
		args = append(args, ref)
	}
	res, err := infra.RunGit(ctx, r.Dir, nil, args...)
	if err != nil {
		return nil, err
	}
	lines := splitLines(res.Stdout)
	out := make([]CommitInfo, 0, len(lines))
	for _, line := range lines {
		parts := strings.Split(line, sep)
		if len(parts) < 6 {
			continue
		}
		out = append(out, CommitInfo{
			Hash:      parts[0],
			ShortHash: parts[1],
			Author:    parts[2],
			Email:     parts[3],
			Timestamp: parts[4],
			Subject:   parts[5],
		})
	}
	return out, nil
}

// ShowMeta reads and parses session/meta.json at the specified Git ref (defaults to HEAD).
func (r *Repo) ShowMeta(ctx context.Context, ref string) (*meta.SessionMeta, error) {
	if strings.TrimSpace(ref) == "" {
		ref = "HEAD"
	}
	spec := fmt.Sprintf("%s:%s/%s", ref, storage.SessionDirName, storage.MetaFileName)
	res, err := infra.RunGit(ctx, r.Dir, nil, "show", spec)
	if err != nil {
		return nil, err
	}
	var m meta.SessionMeta
	if err := json.Unmarshal([]byte(res.Stdout), &m); err != nil {
		return nil, fmt.Errorf("parse %s: %w", spec, err)
	}
	return &m, nil
}

// ShowRaw returns the raw bytes of session/raw.jsonl at the specified Git ref (defaults to HEAD).
func (r *Repo) ShowRaw(ctx context.Context, ref string) ([]byte, error) {
	if strings.TrimSpace(ref) == "" {
		ref = "HEAD"
	}
	spec := fmt.Sprintf("%s:%s/%s", ref, storage.SessionDirName, storage.RawFileName)
	res, err := infra.RunGit(ctx, r.Dir, nil, "show", spec)
	if err != nil {
		return nil, err
	}
	return []byte(res.Stdout), nil
}

// ShowSession reconstructs the full adapter.Session stored at ref using git show.
func (r *Repo) ShowSession(ctx context.Context, ref string) (*adapter.Session, error) {
	if strings.TrimSpace(ref) == "" {
		ref = "HEAD"
	}
	manifestSpec := fmt.Sprintf("%s:%s/%s", ref, storage.SessionDirName, storage.ManifestFileName)
	res, err := infra.RunGit(ctx, r.Dir, nil, "show", manifestSpec)
	if err != nil {
		return nil, err
	}
	var manifest storage.Manifest
	if err := json.Unmarshal([]byte(res.Stdout), &manifest); err != nil {
		return nil, fmt.Errorf("parse %s: %w", manifestSpec, err)
	}

	cache := make(map[string]adapter.Event, len(manifest.EventHashes))
	events := make([]adapter.Event, 0, len(manifest.EventHashes))
	for _, h := range manifest.EventHashes {
		if ev, ok := cache[h]; ok {
			events = append(events, ev)
			continue
		}
		evSpec := fmt.Sprintf("%s:%s/%s/%s.json", ref, storage.SessionDirName, storage.EventsDirName, h)
		evRes, err := infra.RunGit(ctx, r.Dir, nil, "show", evSpec)
		if err != nil {
			return nil, fmt.Errorf("show event %s: %w", h, err)
		}
		var ev adapter.Event
		if err := json.Unmarshal([]byte(evRes.Stdout), &ev); err != nil {
			return nil, fmt.Errorf("parse event %s: %w", h, err)
		}
		cache[h] = ev
		events = append(events, ev)
	}

	return &adapter.Session{
		ID:      manifest.SessionID,
		Runtime: manifest.Runtime,
		Cwd:     manifest.Cwd,
		Title:   manifest.Title,
		Model:   manifest.Model,
		Events:  events,
	}, nil
}

// BranchDiff combines a turn-level diff and Git diff stat between two refs.
type BranchDiff struct {
	BaseRef   string          `json:"base_ref"`
	TargetRef string          `json:"target_ref"`
	TurnDiff  turn.DiffResult `json:"turn_diff"`
	GitStat   string          `json:"git_stat,omitempty"`
}

// DiffBranches compares baseRef and targetRef at both the turn-chain level and Git stat level.
func (r *Repo) DiffBranches(ctx context.Context, baseRef, targetRef string) (*BranchDiff, error) {
	if strings.TrimSpace(baseRef) == "" || strings.TrimSpace(targetRef) == "" {
		return nil, errors.New("baseRef and targetRef are required")
	}

	baseSess, err := r.ShowSession(ctx, baseRef)
	if err != nil {
		return nil, fmt.Errorf("load base session %s: %w", baseRef, err)
	}
	targetSess, err := r.ShowSession(ctx, targetRef)
	if err != nil {
		return nil, fmt.Errorf("load target session %s: %w", targetRef, err)
	}

	statRes, err := infra.RunGit(ctx, r.Dir, nil, "diff", "--stat", baseRef+".."+targetRef)
	if err != nil {
		return nil, err
	}

	return &BranchDiff{
		BaseRef:   baseRef,
		TargetRef: targetRef,
		TurnDiff:  turn.Diff(turn.Split(baseSess), turn.Split(targetSess)),
		GitStat:   strings.TrimSpace(statRes.Stdout),
	}, nil
}

// ForkBranch creates and checks out newBranch starting from fromRef (defaults to HEAD).
func (r *Repo) ForkBranch(ctx context.Context, fromRef, newBranch string) error {
	if strings.TrimSpace(newBranch) == "" {
		return errors.New("new branch name is required")
	}
	return r.CreateBranch(ctx, newBranch, fromRef, true)
}

// MergeBranch merges sourceBranch into the current branch and returns the resulting HEAD hash.
func (r *Repo) MergeBranch(ctx context.Context, sourceBranch string, message string) (string, error) {
	if strings.TrimSpace(sourceBranch) == "" {
		return "", errors.New("source branch is required")
	}
	args := []string{"merge"}
	if strings.TrimSpace(message) != "" {
		args = append(args, "--no-ff", "-m", message)
	} else {
		args = append(args, "--no-edit")
	}
	args = append(args, sourceBranch)
	if _, err := infra.RunGit(ctx, r.Dir, nil, args...); err != nil {
		return "", err
	}
	return r.headCommit(ctx)
}

// CherryPick applies commitRef onto the current branch and returns the new HEAD hash.
func (r *Repo) CherryPick(ctx context.Context, commitRef string) (string, error) {
	if strings.TrimSpace(commitRef) == "" {
		return "", errors.New("commit ref is required")
	}
	if _, err := infra.RunGit(ctx, r.Dir, nil, "cherry-pick", commitRef); err != nil {
		return "", err
	}
	return r.headCommit(ctx)
}

// Revert creates a new commit reverting commitRef and returns the new HEAD hash.
func (r *Repo) Revert(ctx context.Context, commitRef string) (string, error) {
	if strings.TrimSpace(commitRef) == "" {
		return "", errors.New("commit ref is required")
	}
	if _, err := infra.RunGit(ctx, r.Dir, nil, "revert", "--no-edit", commitRef); err != nil {
		return "", err
	}
	return r.headCommit(ctx)
}

// Worktree describes an entry returned by git worktree list.
type Worktree struct {
	Path     string `json:"path"`
	HEAD     string `json:"head,omitempty"`
	Branch   string `json:"branch,omitempty"`
	Bare     bool   `json:"bare,omitempty"`
	Detached bool   `json:"detached,omitempty"`
}

// WorktreeList lists all worktrees attached to the repository.
func (r *Repo) WorktreeList(ctx context.Context) ([]Worktree, error) {
	res, err := infra.RunGit(ctx, r.Dir, nil, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	var out []Worktree
	var cur *Worktree
	flush := func() {
		if cur != nil && cur.Path != "" {
			out = append(out, *cur)
			cur = nil
		}
	}
	for _, rawLine := range strings.Split(res.Stdout, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			flush()
			continue
		}
		if strings.HasPrefix(line, "worktree ") {
			flush()
			cur = &Worktree{Path: strings.TrimPrefix(line, "worktree ")}
			continue
		}
		if cur == nil {
			continue
		}
		switch {
		case strings.HasPrefix(line, "HEAD "):
			cur.HEAD = strings.TrimPrefix(line, "HEAD ")
		case strings.HasPrefix(line, "branch "):
			b := strings.TrimPrefix(line, "branch ")
			cur.Branch = strings.TrimPrefix(b, "refs/heads/")
		case line == "bare":
			cur.Bare = true
		case line == "detached":
			cur.Detached = true
		}
	}
	flush()
	return out, nil
}

// WorktreeAdd creates a linked worktree at path for branch.
// When createBranch is true, a new branch is created (-b).
func (r *Repo) WorktreeAdd(ctx context.Context, path, branch string, createBranch bool) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("worktree path is required")
	}
	args := []string{"worktree", "add"}
	if createBranch {
		if strings.TrimSpace(branch) == "" {
			return errors.New("branch name is required when createBranch is true")
		}
		args = append(args, "-b", branch, path)
	} else {
		args = append(args, path)
		if strings.TrimSpace(branch) != "" {
			args = append(args, branch)
		}
	}
	_, err := infra.RunGit(ctx, r.Dir, nil, args...)
	return err
}

// WorktreeRemove removes a linked worktree at path.
func (r *Repo) WorktreeRemove(ctx context.Context, path string, force bool) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("worktree path is required")
	}
	args := []string{"worktree", "remove"}
	if force {
		args = append(args, "--force")
	}
	args = append(args, path)
	_, err := infra.RunGit(ctx, r.Dir, nil, args...)
	return err
}

// Remote represents a configured Git remote.
type Remote struct {
	Name     string `json:"name"`
	FetchURL string `json:"fetch_url,omitempty"`
	PushURL  string `json:"push_url,omitempty"`
}

// Remotes lists configured Git remotes with their fetch and push URLs.
func (r *Repo) Remotes(ctx context.Context) ([]Remote, error) {
	res, err := infra.RunGit(ctx, r.Dir, nil, "remote", "-v")
	if err != nil {
		return nil, err
	}
	byName := make(map[string]*Remote)
	var order []string
	for _, line := range splitLines(res.Stdout) {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		name, url, kind := fields[0], fields[1], fields[2]
		rem, ok := byName[name]
		if !ok {
			rem = &Remote{Name: name}
			byName[name] = rem
			order = append(order, name)
		}
		switch kind {
		case "(fetch)":
			rem.FetchURL = url
		case "(push)":
			rem.PushURL = url
		}
	}
	out := make([]Remote, 0, len(order))
	for _, name := range order {
		out = append(out, *byName[name])
	}
	return out, nil
}

// AddRemote adds a new Git remote with the given name and URL.
func (r *Repo) AddRemote(ctx context.Context, name, url string) error {
	if strings.TrimSpace(name) == "" || strings.TrimSpace(url) == "" {
		return errors.New("remote name and url are required")
	}
	_, err := infra.RunGit(ctx, r.Dir, nil, "remote", "add", name, url)
	return err
}

// RepoStatus summarizes the working tree status of the repository.
type RepoStatus struct {
	Branch    string   `json:"branch"`
	Clean     bool     `json:"clean"`
	Staged    []string `json:"staged,omitempty"`
	Modified  []string `json:"modified,omitempty"`
	Untracked []string `json:"untracked,omitempty"`
	Raw       string   `json:"raw,omitempty"`
}

// Status returns the current branch and working tree status.
func (r *Repo) Status(ctx context.Context) (*RepoStatus, error) {
	res, err := infra.RunGit(ctx, r.Dir, nil, "status", "--porcelain=v1", "-b")
	if err != nil {
		return nil, err
	}
	st := &RepoStatus{Raw: res.Stdout}
	for _, line := range strings.Split(strings.TrimRight(res.Stdout, "\n"), "\n") {
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "## ") {
			header := strings.TrimPrefix(line, "## ")
			if strings.HasPrefix(header, "No commits yet on ") {
				st.Branch = strings.TrimPrefix(header, "No commits yet on ")
			} else if idx := strings.Index(header, "..."); idx >= 0 {
				st.Branch = header[:idx]
			} else {
				st.Branch = header
			}
			continue
		}
		if len(line) < 4 {
			continue
		}
		x, y := line[0], line[1]
		path := strings.TrimSpace(line[3:])
		if x == '?' && y == '?' {
			st.Untracked = append(st.Untracked, path)
			continue
		}
		if x != ' ' && x != '?' {
			st.Staged = append(st.Staged, path)
		}
		if y != ' ' && y != '?' {
			st.Modified = append(st.Modified, path)
		}
	}
	st.Clean = len(st.Staged) == 0 && len(st.Modified) == 0 && len(st.Untracked) == 0
	return st, nil
}

func (r *Repo) headCommit(ctx context.Context) (string, error) {
	res, err := infra.RunGit(ctx, r.Dir, nil, "rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(res.Stdout), nil
}

func splitLines(s string) []string {
	var out []string
	for _, line := range strings.Split(s, "\n") {
		t := strings.TrimSpace(line)
		if t != "" {
			out = append(out, t)
		}
	}
	return out
}
