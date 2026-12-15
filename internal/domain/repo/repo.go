// Package repo manages local AgentGit Git repositories under
// $AGIT_HOME/repos/<owner>/<name> using infra.RunGit.
package repo

import (
	"bytes"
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
	"github.com/CeChat/agit-go/internal/domain/transcript"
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
	if err := validateRepoSegment("owner", owner); err != nil {
		return nil, err
	}
	if err := validateRepoSegment("name", name); err != nil {
		return nil, err
	}
	reposRoot, err := infra.ReposDir()
	if err != nil {
		return nil, err
	}
	dir, err := infra.RepoDir(owner, name)
	if err != nil {
		return nil, err
	}
	absRoot, err := filepath.Abs(reposRoot)
	if err != nil {
		return nil, fmt.Errorf("resolve repos root: %w", err)
	}
	absTarget, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("resolve repo dir: %w", err)
	}
	rel, err := filepath.Rel(absRoot, absTarget)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
		return nil, fmt.Errorf("repository path %q escapes repos root", dir)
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
	if err := validateGitArg("branch", branch); err != nil {
		return err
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

// CommitSession writes AgentGit storage layout v1 session files and metadata,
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
	m.Layout = meta.CurrentLayout
	if m.Line == "" {
		m.Line = meta.LineSession
	}
	if m.Kind == "" {
		m.Kind = meta.KindTurn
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
	if m.Runtime != "" {
		if norm, normErr := adapter.Normalize(m.Runtime); normErr == nil {
			m.Runtime = norm
		}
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
	if m.Turn == 0 && len(turns) > 0 {
		m.Turn = len(turns)
	}
	m.TurnCount = len(turns)
	m.EventCount = len(opts.Session.Events)
	m.HeadTurnHash = headHash
	if m.CreatedAt == "" {
		m.CreatedAt = now
	}
	m.UpdatedAt = now

	// Establish or inherit the branch's canonical v1 session identity (`agit-` + 40 hex)
	// before signing so that meta.Sign covers the exact finalized metadata written to disk.
	if m.IsSessionLine() && !meta.IsBareID(m.Session) {
		if prevMeta, prevErr := r.ShowMeta(ctx, "HEAD"); prevErr == nil && prevMeta != nil && meta.IsBareID(prevMeta.Session) {
			m.Session = prevMeta.Session
		} else if meta.IsBareID(opts.Session.ID) {
			m.Session = opts.Session.ID
		} else {
			rawForHash, _ := storage.PrepareRawLines(opts.Session, opts.Raw, m.Runtime)
			m.Session = meta.SessionHash(m.Cwd, rawForHash)
		}
	}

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

func sessionHashInput(session *adapter.Session, raw []byte) []byte {
	if len(raw) > 0 {
		return raw
	}
	if session == nil || len(session.Events) == 0 {
		return nil
	}
	var buf bytes.Buffer
	for _, ev := range session.Events {
		cleanEv := adapter.Event{
			Kind:      ev.Kind,
			Text:      ev.Text,
			Timestamp: ev.Timestamp,
			Paths:     ev.Paths,
			Tool:      ev.Tool,
		}
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		_ = enc.Encode(cleanEv)
	}
	return buf.Bytes()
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
	if err := validateGitArg("branch", name); err != nil {
		return err
	}
	if strings.TrimSpace(startPoint) != "" {
		if err := validateGitArg("startPoint", startPoint); err != nil {
			return err
		}
	}
	var args []string
	if checkout {
		args = []string{"checkout", "-b", name}
		if strings.TrimSpace(startPoint) != "" {
			args = append(args, startPoint)
		}
		args = append(args, "--")
	} else {
		args = []string{"branch", "--", name}
		if strings.TrimSpace(startPoint) != "" {
			args = append(args, startPoint)
		}
	}
	_, err := infra.RunGit(ctx, r.Dir, nil, args...)
	return err
}

// DeleteBranch deletes a local branch. Set force=true for unmerged branches.
func (r *Repo) DeleteBranch(ctx context.Context, name string, force bool) error {
	if strings.TrimSpace(name) == "" {
		return errors.New("branch name is required")
	}
	if err := validateGitArg("branch", name); err != nil {
		return err
	}
	flag := "-d"
	if force {
		flag = "-D"
	}
	_, err := infra.RunGit(ctx, r.Dir, nil, "branch", flag, "--", name)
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
	if err := validateGitArg("ref", ref); err != nil {
		return err
	}
	_, err := infra.RunGit(ctx, r.Dir, nil, "checkout", ref, "--")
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
	if err := validateGitArg("tag", name); err != nil {
		return err
	}
	if strings.TrimSpace(ref) != "" {
		if err := validateGitArg("ref", ref); err != nil {
			return err
		}
	}
	var args []string
	if strings.TrimSpace(message) != "" {
		args = []string{"tag", "-a", "-m", message, "--", name}
	} else {
		args = []string{"tag", "--", name}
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
		if err := validateGitArg("ref", ref); err != nil {
			return nil, err
		}
		args = append(args, ref, "--")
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
	if err := validateGitArg("ref", ref); err != nil {
		return nil, err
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

// ShowRaw returns the unwrapped raw JSONL bytes of the session at the specified Git ref
// (defaults to HEAD), supporting layout v1 (LOG + events/), legacy Go (session/raw.jsonl),
// and Rust v0 (session/log.jsonl).
func (r *Repo) ShowRaw(ctx context.Context, ref string) ([]byte, error) {
	if strings.TrimSpace(ref) == "" {
		ref = "HEAD"
	}
	if err := validateGitArg("ref", ref); err != nil {
		return nil, err
	}
	if m, err := r.ShowMeta(ctx, ref); err == nil && m.EffectiveLayout() == meta.LayoutV1 {
		if m.IsFileLine() {
			return nil, nil
		}
		return r.materializeV1Raw(ctx, ref)
	}
	// Legacy Go format: session/raw.jsonl
	legacySpec := fmt.Sprintf("%s:%s/%s", ref, storage.SessionDirName, storage.RawFileName)
	if res, err := infra.RunGit(ctx, r.Dir, nil, "show", legacySpec); err == nil {
		return []byte(res.Stdout), nil
	}
	// Rust v0 format: session/log.jsonl
	v0Spec := fmt.Sprintf("%s:%s", ref, meta.LegacyLogFile)
	if res, err := infra.RunGit(ctx, r.Dir, nil, "show", v0Spec); err == nil {
		return storage.UnwrapLegacyEnvelopes(res.Stdout)
	}
	// Fallback: try layout v1 LOG even if meta was absent or unmarked.
	return r.materializeV1Raw(ctx, ref)
}

func (r *Repo) materializeV1Raw(ctx context.Context, ref string) ([]byte, error) {
	logRes, err := infra.RunGit(ctx, r.Dir, nil, "show", fmt.Sprintf("%s:%s", ref, meta.LogFile))
	if err != nil {
		return nil, err
	}
	logIDs, err := storage.ParseSequence(logRes.Stdout)
	if err != nil {
		return nil, fmt.Errorf("parse %s:%s: %w", ref, meta.LogFile, err)
	}

	// Validate VIEW reachability when VIEW is present.
	if viewRes, err := infra.RunGit(ctx, r.Dir, nil, "show", fmt.Sprintf("%s:%s", ref, meta.ViewFile)); err == nil {
		viewIDs, err := storage.ParseSequence(viewRes.Stdout)
		if err != nil {
			return nil, fmt.Errorf("parse %s:%s: %w", ref, meta.ViewFile, err)
		}
		reachable := make(map[string]struct{}, len(logIDs))
		for _, id := range logIDs {
			reachable[id] = struct{}{}
		}
		for _, id := range viewIDs {
			if _, ok := reachable[id]; !ok {
				return nil, fmt.Errorf("VIEW references event %s not reachable from LOG", id)
			}
		}
	}

	cache := make(map[string]*transcript.WireEnvelope, len(logIDs))
	var rawBuf bytes.Buffer
	for i, id := range logIDs {
		env, ok := cache[id]
		if !ok {
			relPath, err := meta.EventPath(id)
			if err != nil {
				return nil, err
			}
			evRes, err := infra.RunGit(ctx, r.Dir, nil, "show", fmt.Sprintf("%s:%s", ref, relPath))
			if err != nil {
				return nil, fmt.Errorf("show event %s: %w", id, err)
			}
			parsed, err := transcript.ParseWireEnvelopeLine(evRes.Stdout)
			if err != nil {
				return nil, fmt.Errorf("parse event %d (%s): %w", i, id, err)
			}
			actualID := transcript.CanonicalEventID(evRes.Stdout)
			if actualID != id {
				return nil, fmt.Errorf("event %d hash mismatch: expected %s, got %s", i, id, actualID)
			}
			cache[id] = parsed
			env = parsed
		}
		rawBuf.Write(env.Content)
		rawBuf.WriteByte('\n')
	}
	return rawBuf.Bytes(), nil
}

// ShowSession reconstructs the full adapter.Session stored at ref using git show,
// supporting layout v1, legacy Go manifest format, and Rust v0 format.
func (r *Repo) ShowSession(ctx context.Context, ref string) (*adapter.Session, error) {
	if strings.TrimSpace(ref) == "" {
		ref = "HEAD"
	}
	if err := validateGitArg("ref", ref); err != nil {
		return nil, err
	}

	m, metaErr := r.ShowMeta(ctx, ref)
	if metaErr == nil && m != nil && m.EffectiveLayout() == meta.LayoutV1 {
		if m.IsFileLine() {
			return &adapter.Session{
				ID:      m.SessionID,
				Runtime: m.Runtime,
				Cwd:     m.Cwd,
				Title:   m.Title,
			}, nil
		}
		raw, err := r.materializeV1Raw(ctx, ref)
		if err != nil {
			return nil, err
		}
		return storage.ReconstructSessionFromRaw(raw, m), nil
	}

	// Legacy Go layout: session/manifest.json + session/events/<64hex>.json
	manifestSpec := fmt.Sprintf("%s:%s/%s", ref, storage.SessionDirName, storage.ManifestFileName)
	if res, err := infra.RunGit(ctx, r.Dir, nil, "show", manifestSpec); err == nil {
		var manifest storage.Manifest
		if err := json.Unmarshal([]byte(res.Stdout), &manifest); err != nil {
			return nil, fmt.Errorf("parse %s: %w", manifestSpec, err)
		}

		cache := make(map[string]adapter.Event, len(manifest.EventHashes))
		events := make([]adapter.Event, 0, len(manifest.EventHashes))
		for i, h := range manifest.EventHashes {
			if !isValidSHA256Hex(h) {
				return nil, fmt.Errorf("invalid event %d hash %q: must be 64-char lowercase hex", i, h)
			}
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
			if actualHash := transcript.HashEvent(ev); actualHash != h {
				return nil, fmt.Errorf("event %d hash mismatch: expected %s, got %s", i, h, actualHash)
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

	// Rust v0 layout: session/log.jsonl
	v0Spec := fmt.Sprintf("%s:%s", ref, meta.LegacyLogFile)
	if res, err := infra.RunGit(ctx, r.Dir, nil, "show", v0Spec); err == nil {
		raw, err := storage.UnwrapLegacyEnvelopes(res.Stdout)
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", v0Spec, err)
		}
		return storage.ReconstructSessionFromRaw(raw, m), nil
	}

	// Fallback: layout v1 LOG even if meta.json was missing/unreadable.
	raw, err := r.materializeV1Raw(ctx, ref)
	if err != nil {
		return nil, err
	}
	return storage.ReconstructSessionFromRaw(raw, m), nil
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
	if err := validateGitArg("baseRef", baseRef); err != nil {
		return nil, err
	}
	if err := validateGitArg("targetRef", targetRef); err != nil {
		return nil, err
	}

	baseSess, err := r.ShowSession(ctx, baseRef)
	if err != nil {
		return nil, fmt.Errorf("load base session %s: %w", baseRef, err)
	}
	targetSess, err := r.ShowSession(ctx, targetRef)
	if err != nil {
		return nil, fmt.Errorf("load target session %s: %w", targetRef, err)
	}

	statRes, err := infra.RunGit(ctx, r.Dir, nil, "diff", "--stat", baseRef+".."+targetRef, "--")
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
	if err := validateGitArg("sourceBranch", sourceBranch); err != nil {
		return "", err
	}
	args := []string{"merge"}
	if strings.TrimSpace(message) != "" {
		args = append(args, "--no-ff", "-m", message)
	} else {
		args = append(args, "--no-edit")
	}
	args = append(args, "--", sourceBranch)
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
	if err := validateGitArg("commitRef", commitRef); err != nil {
		return "", err
	}
	if _, err := infra.RunGit(ctx, r.Dir, nil, "cherry-pick", "--", commitRef); err != nil {
		return "", err
	}
	return r.headCommit(ctx)
}

// Revert creates a new commit reverting commitRef and returns the new HEAD hash.
func (r *Repo) Revert(ctx context.Context, commitRef string) (string, error) {
	if strings.TrimSpace(commitRef) == "" {
		return "", errors.New("commit ref is required")
	}
	if err := validateGitArg("commitRef", commitRef); err != nil {
		return "", err
	}
	if _, err := infra.RunGit(ctx, r.Dir, nil, "revert", "--no-edit", "--", commitRef); err != nil {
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
		if err := validateGitArg("branch", branch); err != nil {
			return err
		}
		args = append(args, "-b", branch, "--", path)
	} else {
		if strings.TrimSpace(branch) != "" {
			if err := validateGitArg("branch", branch); err != nil {
				return err
			}
		}
		args = append(args, "--", path)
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
	args = append(args, "--", path)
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
	if err := validateGitArg("remote name", name); err != nil {
		return err
	}
	if err := validateGitArg("remote url", url); err != nil {
		return err
	}
	_, err := infra.RunGit(ctx, r.Dir, nil, "remote", "add", "--", name, url)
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

func validateRepoSegment(label, s string) error {
	if s == "" {
		return fmt.Errorf("invalid repository %s: must not be empty", label)
	}
	if s == "." || s == ".." {
		return fmt.Errorf("invalid repository %s %q", label, s)
	}
	if strings.HasPrefix(s, "-") {
		return fmt.Errorf("invalid repository %s %q: must not start with '-'", label, s)
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f || r == '/' || r == '\\' {
			return fmt.Errorf("invalid repository %s %q: contains forbidden character", label, s)
		}
	}
	return nil
}

func validateGitArg(label, s string) error {
	if strings.HasPrefix(s, "-") {
		return fmt.Errorf("invalid %s %q: must not start with '-'", label, s)
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("invalid %s %q: contains control character", label, s)
		}
	}
	return nil
}

func isValidSHA256Hex(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}
