package repo

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/CeChat/agit-go/internal/adapter"
	"github.com/CeChat/agit-go/internal/domain/meta"
	"github.com/CeChat/agit-go/internal/infra"
)

func TestInitBirthFileLine_AndFileLineCRUD(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	r := OpenAt("alice", "demo", dir)

	birthSHA, err := r.InitWithOptions(ctx, InitOptions{
		DefaultBranch: "main",
		BirthFileLine: true,
	})
	if err != nil || birthSHA == "" {
		t.Fatalf("InitWithOptions birth file-line: sha=%q err=%v", birthSHA, err)
	}

	// Verify session/meta.json is v1 file-line.
	metaBytes, err := os.ReadFile(filepath.Join(dir, meta.FilePath))
	if err != nil {
		t.Fatalf("read birth meta.json: %v", err)
	}
	var m meta.SessionMeta
	if err := json.Unmarshal(metaBytes, &m); err != nil {
		t.Fatalf("parse birth meta.json: %v", err)
	}
	if !m.IsFileLine() || m.EffectiveLayout() != meta.LayoutV1 {
		t.Fatalf("expected v1 file line, got %+v", m)
	}

	// FileAdd + FileStatus + FileDiff + FileCommit.
	if err := r.FileAdd(ctx, "docs/guide.md", []byte("# Guide\nv1\n")); err != nil {
		t.Fatalf("FileAdd: %v", err)
	}
	status, err := r.FileStatus(ctx)
	if err != nil || len(status) == 0 {
		t.Fatalf("FileStatus: entries=%+v err=%v", status, err)
	}
	diff, err := r.FileDiff(ctx, "docs/guide.md")
	if err != nil || !strings.Contains(diff, "# Guide") {
		t.Fatalf("FileDiff: err=%v diff=%q", err, diff)
	}
	c1, err := r.FileCommit(ctx, "add guide")
	if err != nil || c1 == birthSHA {
		t.Fatalf("FileCommit: sha=%q err=%v", c1, err)
	}

	// FileList + FileGet.
	files, err := r.FileList(ctx, "HEAD")
	if err != nil || len(files) != 1 || files[0] != "docs/guide.md" {
		t.Fatalf("FileList: files=%v err=%v", files, err)
	}
	got, err := r.FileGet(ctx, "HEAD", "docs/guide.md")
	if err != nil || string(got) != "# Guide\nv1\n" {
		t.Fatalf("FileGet: got=%q err=%v", got, err)
	}

	// Modify locally then FileRestore.
	if err := os.WriteFile(filepath.Join(dir, "docs", "guide.md"), []byte("dirty\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := r.FileRestore(ctx, "HEAD", "docs/guide.md"); err != nil {
		t.Fatalf("FileRestore: %v", err)
	}
	restored, _ := r.FileGet(ctx, "", "docs/guide.md")
	if string(restored) != "# Guide\nv1\n" {
		t.Fatalf("FileRestore did not restore content: %q", restored)
	}

	// FileMv + FileLink + FileRm.
	if err := r.FileMv(ctx, "docs/guide.md", "docs/handbook.md"); err != nil {
		t.Fatalf("FileMv: %v", err)
	}
	if err := r.FileLink(ctx, "docs/ref.link.json", "main", "docs/handbook.md"); err != nil {
		t.Fatalf("FileLink: %v", err)
	}
	if _, err := r.FileCommit(ctx, "mv and link"); err != nil {
		t.Fatalf("FileCommit mv/link: %v", err)
	}
	if err := r.FileRm(ctx, "docs/ref.link.json", false); err != nil {
		t.Fatalf("FileRm: %v", err)
	}
	if _, err := r.FileCommit(ctx, "rm link"); err != nil {
		t.Fatalf("FileCommit rm: %v", err)
	}
	filesAfter, err := r.FileList(ctx, "HEAD")
	if err != nil || len(filesAfter) != 1 || filesAfter[0] != "docs/handbook.md" {
		t.Fatalf("FileList after rm: %v err=%v", filesAfter, err)
	}
}

func TestMemory_CRUD_Sync_AndDistill(t *testing.T) {
	ctx := context.Background()
	r := OpenAt("alice", "mem-demo", t.TempDir())
	if _, err := r.InitWithOptions(ctx, InitOptions{DefaultBranch: "main", BirthFileLine: true}); err != nil {
		t.Fatal(err)
	}

	base := "line1\nline2\nline3\n"
	mine := "line1-mine\nline2\nline3\n"
	theirs := "line1\nline2\nline3-theirs\n"

	// Non-conflicting 3-way merge.
	if _, err := r.MemorySet(ctx, "arch", mine, "set arch"); err != nil {
		t.Fatalf("MemorySet: %v", err)
	}
	res, err := r.MemorySync(ctx, "arch", base, theirs, MergeThreeWay, "sync arch")
	if err != nil || res.Conflicted {
		t.Fatalf("MemorySync clean 3-way: res=%+v err=%v", res, err)
	}
	if !strings.Contains(res.Content, "line1-mine") || !strings.Contains(res.Content, "line3-theirs") {
		t.Fatalf("expected merged content, got %q", res.Content)
	}

	// Conflicting 3-way vs take-mine.
	conflict := MergeMemoryText("a\n", "a-mine\n", "a-theirs\n", MergeThreeWay)
	if !conflict.Conflicted || !strings.Contains(conflict.Content, "<<<<<<< MINE") {
		t.Fatalf("expected conflict markers, got %+v", conflict)
	}
	takeMine := MergeMemoryText("a\n", "a-mine\n", "a-theirs\n", MergeTakeMine)
	if takeMine.Conflicted || takeMine.Content != "a-mine\n" {
		t.Fatalf("expected take-mine clean result, got %+v", takeMine)
	}

	// MemoryDistill from session.
	sess := &adapter.Session{
		ID:      "s1",
		Runtime: "claude-code",
		Title:   "Auth Refactor",
		Events: []adapter.Event{
			{Kind: adapter.EventUserPrompt, Text: "Migrate auth tokens to Ed25519"},
			{Kind: adapter.EventToolUse, Tool: "edit", Paths: []string{"internal/auth/sign.go"}},
			{Kind: adapter.EventAssistantReply, Text: "Completed migration"},
		},
	}
	distilled, err := r.MemoryDistill(ctx, "auth-refactor", sess, "distill auth")
	if err != nil {
		t.Fatalf("MemoryDistill: %v", err)
	}
	if !strings.Contains(distilled, "Auth Refactor") || !strings.Contains(distilled, "internal/auth/sign.go") {
		t.Fatalf("unexpected distilled markdown: %q", distilled)
	}

	keys, err := r.MemoryList(ctx)
	if err != nil || len(keys) != 2 {
		t.Fatalf("MemoryList: keys=%v err=%v", keys, err)
	}
	if _, err := r.MemoryDelete(ctx, "arch", "del arch"); err != nil {
		t.Fatalf("MemoryDelete: %v", err)
	}
}

func TestMergeTx_WorktreeLockFree_AndObjectReaderPool(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	r := OpenAt("alice", "ops-demo", dir)
	birthSHA, err := r.InitWithOptions(ctx, InitOptions{DefaultBranch: "main", BirthFileLine: true})
	if err != nil {
		t.Fatal(err)
	}

	// 1. MergeTx atomic lock.
	tx, err := AcquireMergeTx(dir, MergeTx{
		Mode:   MergeModeSessionAgent,
		Source: "feat/a",
		Target: "main",
	})
	if err != nil {
		t.Fatalf("AcquireMergeTx: %v", err)
	}
	// Second concurrent acquire fails with ErrMergeTxExists.
	if _, err := AcquireMergeTx(dir, MergeTx{Source: "feat/b", Target: "main"}); err != ErrMergeTxExists {
		t.Fatalf("expected ErrMergeTxExists, got %v", err)
	}
	// Only target branch is locked.
	if _, locked, err := IsBranchLockedByMergeTx(dir, "main"); err != nil || !locked {
		t.Fatalf("expected main locked, got locked=%v err=%v", locked, err)
	}
	if _, locked, err := IsBranchLockedByMergeTx(dir, "other"); err != nil || locked {
		t.Fatalf("expected other unlocked, got locked=%v err=%v", locked, err)
	}
	// Wrong generation rejected.
	if err := CommitMergeTx(dir, "wrong-gen"); err != ErrMergeTxGenerationBad {
		t.Fatalf("expected ErrMergeTxGenerationBad, got %v", err)
	}
	if err := CommitMergeTx(dir, tx.Generation); err != nil {
		t.Fatalf("CommitMergeTx: %v", err)
	}

	// 2. Lock-free worktree pointer and HEAD reader (both main and linked worktree).
	hs, err := ReadHeadLockFree(dir)
	if err != nil || hs.Branch != "main" || hs.Commit != birthSHA || hs.Detached {
		t.Fatalf("ReadHeadLockFree main: %+v err=%v", hs, err)
	}

	wtDir := filepath.Join(t.TempDir(), "linked-wt")
	if _, err := infra.RunGit(ctx, dir, nil, "worktree", "add", "-b", "wt-branch", wtDir); err != nil {
		t.Fatalf("git worktree add: %v", err)
	}
	wp, err := ReadWorktreePointer(wtDir)
	if err != nil || !wp.IsLinked || wp.CommonDir != filepath.Join(dir, ".git") {
		t.Fatalf("ReadWorktreePointer linked: %+v err=%v", wp, err)
	}
	wtHead, err := ReadHeadLockFree(wtDir)
	if err != nil || wtHead.Branch != "wt-branch" || wtHead.Commit != birthSHA {
		t.Fatalf("ReadHeadLockFree linked: %+v err=%v", wtHead, err)
	}

	// 3. Pooled git cat-file --batch object reader under concurrency.
	pool, err := NewObjectReaderPool(dir, 2)
	if err != nil {
		t.Fatalf("NewObjectReaderPool: %v", err)
	}
	defer func() { _ = pool.Close() }()

	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			hdr, data, err := pool.ReadObject(ctx, "HEAD:"+meta.FilePath)
			if err != nil {
				errs <- err
				return
			}
			if hdr.Type != "blob" || !strings.Contains(string(data), `"file"`) {
				errs <- os.ErrInvalid
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent ObjectReaderPool error: %v", err)
	}

	if _, _, err := pool.ReadObject(ctx, "HEAD:does/not/exist"); err != ErrObjectNotFound {
		t.Fatalf("expected ErrObjectNotFound, got %v", err)
	}
}
