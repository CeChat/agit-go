package commands

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CeChat/agit-go/internal/domain/repo"
	"github.com/CeChat/agit-go/internal/domain/workspace"
	"github.com/CeChat/agit-go/internal/exitcode"
	"github.com/CeChat/agit-go/internal/infra"
)

func TestSessionMerge_CommitFlows(t *testing.T) {
	home, _, workDir := setupCmdTestEnv(t)

	// 1. No adopted sessions -> Precondition (4)
	_, _, err := runRootCmd(t, "", "commit")
	requireExitCode(t, err, exitcode.Precondition)

	// 2. Import one session and test single-link auto-select commit + --tag
	sess1Path := filepath.Join(home, "sessions", "s1.jsonl")
	writeOMPTestFile(t, sess1Path, "sess-c1", workDir, [][2]string{
		{"Initial prompt", "Initial answer"},
	})
	if _, _, err := runRootCmd(t, "", "import", "--from", "omp", "--path", sess1Path, "--onto", "acme/app@main"); err != nil {
		t.Fatalf("import s1: %v", err)
	}

	// Update native transcript with turn 2
	writeOMPTestFile(t, sess1Path, "sess-c1", workDir, [][2]string{
		{"Initial prompt", "Initial answer"},
		{"Second prompt", "Second answer"},
	})
	out, _, err := runRootCmd(t, "", "commit", "-m", "add turn 2", "--tag", "v1.0.0")
	if err != nil {
		t.Fatalf("single-link commit failed: %v", err)
	}
	if !strings.Contains(out, "acme/app@main") || !strings.Contains(out, "add turn 2") {
		t.Fatalf("unexpected commit output: %q", out)
	}

	// Verify tag was created
	out, _, err = runRootCmd(t, "", "tag", "acme/app")
	if err != nil || !strings.Contains(out, "v1.0.0") {
		t.Fatalf("expected tag v1.0.0, err=%v out=%q", err, out)
	}

	// 3. Commit by positional owner/repo@branch (default message)
	writeOMPTestFile(t, sess1Path, "sess-c1", workDir, [][2]string{
		{"Initial prompt", "Initial answer"},
		{"Second prompt", "Second answer"},
		{"Third prompt", "Third answer"},
	})
	out, _, err = runRootCmd(t, "", "commit", "acme/app@main")
	if err != nil {
		t.Fatalf("positional commit failed: %v", err)
	}
	if !strings.Contains(out, "commit sess-c1") {
		t.Fatalf("expected default commit message, got: %q", out)
	}

	// 4. Import a second session -> bare `commit` becomes ambiguous -> Interactive (8)
	sess2Path := filepath.Join(home, "sessions", "s2.jsonl")
	writeOMPTestFile(t, sess2Path, "sess-c2", workDir, [][2]string{
		{"Other session prompt", "Other answer"},
	})
	if _, _, err := runRootCmd(t, "", "import", "--from", "omp", "--path", sess2Path, "--onto", "acme/other@main"); err != nil {
		t.Fatalf("import s2: %v", err)
	}
	_, _, err = runRootCmd(t, "", "commit")
	requireExitCode(t, err, exitcode.Interactive)

	// 5. Disambiguate with --session <id> (and --json)
	writeOMPTestFile(t, sess2Path, "sess-c2", workDir, [][2]string{
		{"Other session prompt", "Other answer"},
		{"Follow-up prompt", "Follow-up answer"},
	})
	out, _, err = runRootCmd(t, "", "commit", "--session", "sess-c2", "-m", "disambiguated", "--json")
	if err != nil {
		t.Fatalf("commit --session failed: %v", err)
	}
	if !strings.Contains(out, `"command": "commit"`) || !strings.Contains(out, `"ok": true`) {
		t.Fatalf("unexpected commit --json output:\n%s", out)
	}

	// 6. Unknown --session -> Precondition (4)
	_, _, err = runRootCmd(t, "", "commit", "--session", "does-not-exist")
	requireExitCode(t, err, exitcode.Precondition)
}

func TestSessionMerge_BranchTagNewDiffActivity(t *testing.T) {
	home, _, workDir := setupCmdTestEnv(t)

	sessPath := filepath.Join(home, "sessions", "b1.jsonl")
	writeOMPTestFile(t, sessPath, "sess-b1", workDir, [][2]string{
		{"Base question", "Base response"},
	})
	if _, _, err := runRootCmd(t, "", "import", "--from", "omp", "--path", sessPath, "--onto", "acme/proj@main"); err != nil {
		t.Fatalf("import: %v", err)
	}

	// branch: list
	out, _, err := runRootCmd(t, "", "branch", "acme/proj")
	if err != nil || !strings.Contains(out, "* main") {
		t.Fatalf("branch list failed: err=%v out=%q", err, out)
	}

	// branch: create
	out, _, err = runRootCmd(t, "", "branch", "acme/proj", "feat-x")
	if err != nil || !strings.Contains(out, "Created and switched to branch feat-x") {
		t.Fatalf("branch create failed: err=%v out=%q", err, out)
	}

	// branch: list JSON
	out, _, err = runRootCmd(t, "", "branch", "acme/proj", "--json")
	if err != nil || !strings.Contains(out, `"current": "feat-x"`) {
		t.Fatalf("branch list json failed: err=%v out=%q", err, out)
	}

	// Commit an extra turn on feat-x so we can diff main .. feat-x
	rp, err := repo.Open("acme", "proj")
	if err != nil {
		t.Fatal(err)
	}
	if err := rp.Checkout(context.Background(), "feat-x"); err != nil {
		t.Fatal(err)
	}
	writeOMPTestFile(t, sessPath, "sess-b1", workDir, [][2]string{
		{"Base question", "Base response"},
		{"Feature question", "Feature response"},
	})
	// Import onto feat-x to record commit on feat-x
	if _, _, err := runRootCmd(t, "", "import", "--from", "omp", "--path", sessPath, "--onto", "acme/proj@feat-x", "-m", "feat turn"); err != nil {
		t.Fatalf("import onto feat-x: %v", err)
	}

	// diff: plain & JSON
	out, _, err = runRootCmd(t, "", "diff", "acme/proj@main", "feat-x")
	if err != nil {
		t.Fatalf("diff failed: %v", err)
	}
	if !strings.Contains(out, "added turns:         1") || !strings.Contains(out, "Feature question") {
		t.Fatalf("unexpected diff output:\n%s", out)
	}
	out, _, err = runRootCmd(t, "", "diff", "acme/proj@main", "feat-x", "--json")
	if err != nil || !strings.Contains(out, `"command": "diff"`) {
		t.Fatalf("diff --json failed: err=%v out=%q", err, out)
	}

	// activity: plain & JSON
	out, _, err = runRootCmd(t, "", "activity", "acme/proj@feat-x")
	if err != nil {
		t.Fatalf("activity failed: %v", err)
	}
	if !strings.Contains(out, "sess-b1") || !strings.Contains(out, "2 turns") {
		t.Fatalf("unexpected activity output:\n%s", out)
	}
	out, _, err = runRootCmd(t, "", "activity", "acme/proj@feat-x", "--json")
	if err != nil || !strings.Contains(out, `"turns": 2`) {
		t.Fatalf("activity --json failed: err=%v out=%q", err, out)
	}

	// tag: create annotated tag & list
	out, _, err = runRootCmd(t, "", "tag", "acme/proj@feat-x", "v0.2.0", "-m", "feature milestone")
	if err != nil || !strings.Contains(out, "Created tag v0.2.0") {
		t.Fatalf("tag create failed: err=%v out=%q", err, out)
	}
	out, _, err = runRootCmd(t, "", "tag", "acme/proj")
	if err != nil || !strings.Contains(out, "v0.2.0") {
		t.Fatalf("tag list failed: err=%v out=%q", err, out)
	}

	// branch: delete (switch back to main first)
	if err := rp.Checkout(context.Background(), "main"); err != nil {
		t.Fatal(err)
	}
	out, _, err = runRootCmd(t, "", "branch", "acme/proj", "-d", "feat-x")
	if err != nil || !strings.Contains(out, "Deleted branch feat-x") {
		t.Fatalf("branch delete failed: err=%v out=%q", err, out)
	}

	// new: default omp, explicit --as, config default.runtime, invalid runtime -> Usage (2)
	out, _, err = runRootCmd(t, "", "new")
	if err != nil || !strings.Contains(out, "Start command:") {
		t.Fatalf("new default failed: err=%v out=%q", err, out)
	}
	out, _, err = runRootCmd(t, "", "new", "--as", "claude-code", "--json")
	if err != nil || !strings.Contains(out, `"runtime": "claude-code"`) {
		t.Fatalf("new --as claude-code failed: err=%v out=%q", err, out)
	}
	if err := infra.SaveConfig(&infra.Config{DefaultRuntime: "codex"}); err != nil {
		t.Fatal(err)
	}
	out, _, err = runRootCmd(t, "", "new", "--json")
	if err != nil || !strings.Contains(out, `"runtime": "codex"`) {
		t.Fatalf("new with DefaultRuntime failed: err=%v out=%q", err, out)
	}
	_, _, err = runRootCmd(t, "", "new", "--as", "nonexistent-runtime")
	requireExitCode(t, err, exitcode.Usage)
}

func TestSessionMerge_MergeCherryPickRevert(t *testing.T) {
	home, _, workDir := setupCmdTestEnv(t)

	sessPath := filepath.Join(home, "sessions", "m1.jsonl")
	writeOMPTestFile(t, sessPath, "sess-m1", workDir, [][2]string{
		{"Turn 1", "Reply 1"},
	})
	if _, _, err := runRootCmd(t, "", "import", "--from", "omp", "--path", sessPath, "--onto", "acme/mrepo@main", "-m", "initial"); err != nil {
		t.Fatalf("import: %v", err)
	}

	// Fork feat branch and add a turn
	if _, _, err := runRootCmd(t, "", "fork", "acme/mrepo@main", "feat"); err != nil {
		t.Fatalf("fork feat: %v", err)
	}
	writeOMPTestFile(t, sessPath, "sess-m1", workDir, [][2]string{
		{"Turn 1", "Reply 1"},
		{"Feat turn", "Feat reply"},
	})
	if _, _, err := runRootCmd(t, "", "import", "--from", "omp", "--path", sessPath, "--onto", "acme/mrepo@feat", "-m", "feat commit"); err != nil {
		t.Fatalf("import feat: %v", err)
	}

	// 1. Merge happy path (with -m for explicit merge commit)
	out, _, err := runRootCmd(t, "", "merge", "feat", "acme/mrepo@main", "-m", "merge feat into main")
	if err != nil {
		t.Fatalf("merge happy path failed: %v", err)
	}
	if !strings.Contains(out, "Merged feat into acme/mrepo@main") {
		t.Fatalf("unexpected merge output: %q", out)
	}

	// 2. Merge error path: nonexistent source branch
	if _, _, err := runRootCmd(t, "", "merge", "no-such-branch", "acme/mrepo@main"); err == nil {
		t.Fatal("expected error merging nonexistent branch")
	}

	// 3. Merge conflict path: create two diverging branches modifying the same files
	if _, _, err := runRootCmd(t, "", "fork", "acme/mrepo@main", "diverge-a"); err != nil {
		t.Fatalf("fork diverge-a: %v", err)
	}
	writeOMPTestFile(t, sessPath, "sess-m1", workDir, [][2]string{
		{"Turn 1", "Reply 1"},
		{"Diverge A prompt", "Diverge A reply"},
	})
	if _, _, err := runRootCmd(t, "", "import", "--from", "omp", "--path", sessPath, "--onto", "acme/mrepo@diverge-a", "-m", "diverge a"); err != nil {
		t.Fatalf("import diverge-a: %v", err)
	}

	if _, _, err := runRootCmd(t, "", "fork", "acme/mrepo@main", "diverge-b"); err != nil {
		t.Fatalf("fork diverge-b: %v", err)
	}
	writeOMPTestFile(t, sessPath, "sess-m1", workDir, [][2]string{
		{"Turn 1", "Reply 1"},
		{"Diverge B prompt", "Diverge B reply"},
	})
	if _, _, err := runRootCmd(t, "", "import", "--from", "omp", "--path", sessPath, "--onto", "acme/mrepo@diverge-b", "-m", "diverge b"); err != nil {
		t.Fatalf("import diverge-b: %v", err)
	}

	if _, _, err := runRootCmd(t, "", "merge", "diverge-a", "acme/mrepo@diverge-b"); err == nil {
		t.Fatal("expected merge conflict error when merging diverging branches")
	}
	// Clean up conflicted merge state so subsequent git commands on this repo work cleanly
	rp, err := repo.Open("acme", "mrepo")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = infra.RunGit(context.Background(), rp.Dir, nil, "merge", "--abort")

	// 4. Cherry-pick happy path: create a clean standalone commit on a branch and cherry-pick it onto main
	if err := rp.Checkout(context.Background(), "main"); err != nil {
		t.Fatal(err)
	}
	if err := rp.CreateBranch(context.Background(), "cp-src", "main", true); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rp.Dir, "note.txt"), []byte("cherry-picked note\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := infra.RunGit(context.Background(), rp.Dir, nil, "add", "note.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := infra.RunGit(context.Background(), rp.Dir, nil, "commit", "-m", "add note"); err != nil {
		t.Fatal(err)
	}
	cpHashRes, err := infra.RunGit(context.Background(), rp.Dir, nil, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	cpHash := strings.TrimSpace(cpHashRes.Stdout)

	out, _, err = runRootCmd(t, "", "cherry-pick", cpHash, "acme/mrepo@main")
	if err != nil {
		t.Fatalf("cherry-pick happy path failed: %v", err)
	}
	if !strings.Contains(out, "Cherry-picked "+cpHash) {
		t.Fatalf("unexpected cherry-pick output: %q", out)
	}

	// Cherry-pick error path: invalid ref
	if _, _, err := runRootCmd(t, "", "cherry-pick", "deadbeef00000000", "acme/mrepo@main"); err == nil {
		t.Fatal("expected error for invalid cherry-pick ref")
	}

	// 5. Revert happy path: revert the cherry-picked HEAD commit on main
	out, _, err = runRootCmd(t, "", "revert", "HEAD", "acme/mrepo@main")
	if err != nil {
		t.Fatalf("revert happy path failed: %v", err)
	}
	if !strings.Contains(out, "Reverted HEAD") {
		t.Fatalf("unexpected revert output: %q", out)
	}
	// Verify note.txt was removed by the revert
	if _, err := os.Stat(filepath.Join(rp.Dir, "note.txt")); !os.IsNotExist(err) {
		t.Fatalf("expected note.txt to be removed after revert, err=%v", err)
	}

	// Revert error path: invalid ref
	if _, _, err := runRootCmd(t, "", "revert", "nonexistent-ref", "acme/mrepo@main"); err == nil {
		t.Fatal("expected error for invalid revert ref")
	}
}

func TestSessionMerge_PushFetchPull(t *testing.T) {
	home, _, workDir := setupCmdTestEnv(t)
	ctx := context.Background()

	// Create a local bare Git repo as remote
	bareDir := filepath.Join(home, "remote.git")
	if _, err := infra.RunGit(ctx, "", nil, "init", "--bare", "-b", "main", bareDir); err != nil {
		t.Fatalf("git init --bare: %v", err)
	}

	// Import a session into acme/sync@main
	sessPath := filepath.Join(home, "sessions", "sync.jsonl")
	writeOMPTestFile(t, sessPath, "sess-sync", workDir, [][2]string{
		{"Sync turn 1", "Sync reply 1"},
	})
	if _, _, err := runRootCmd(t, "", "import", "--from", "omp", "--path", sessPath, "--onto", "acme/sync@main"); err != nil {
		t.Fatalf("import: %v", err)
	}

	// Add local bare repo as origin remote
	out, _, err := runRootCmd(t, "", "remote", "add", "origin", bareDir, "acme/sync")
	if err != nil || !strings.Contains(out, "Added remote origin") {
		t.Fatalf("remote add failed: err=%v out=%q", err, out)
	}

	// Push to local bare remote
	out, _, err = runRootCmd(t, "", "push", "acme/sync@main")
	if err != nil {
		t.Fatalf("push failed: %v", err)
	}
	if !strings.Contains(out, "Pushed acme/sync@main to origin") {
		t.Fatalf("unexpected push output: %q", out)
	}

	// Push a new commit from a second temporary clone into the bare repo so fetch & pull advance main
	peerDir := filepath.Join(home, "peer-clone")
	if _, err := infra.RunGit(ctx, "", nil, "clone", bareDir, peerDir); err != nil {
		t.Fatalf("clone bare repo: %v", err)
	}
	if err := os.WriteFile(filepath.Join(peerDir, "peer.txt"), []byte("from peer\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := infra.RunGit(ctx, peerDir, nil, "add", "peer.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := infra.RunGit(ctx, peerDir, nil, "commit", "-m", "peer update"); err != nil {
		t.Fatal(err)
	}
	if _, err := infra.RunGit(ctx, peerDir, nil, "push", "origin", "main"); err != nil {
		t.Fatal(err)
	}

	// Fetch
	out, _, err = runRootCmd(t, "", "fetch", "acme/sync")
	if err != nil || !strings.Contains(out, "Fetched acme/sync from origin") {
		t.Fatalf("fetch failed: err=%v out=%q", err, out)
	}

	// Pull
	out, _, err = runRootCmd(t, "", "pull", "acme/sync@main")
	if err != nil || !strings.Contains(out, "Pulled acme/sync@main") {
		t.Fatalf("pull failed: err=%v out=%q", err, out)
	}
	rp, err := repo.Open("acme", "sync")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(rp.Dir, "peer.txt")); err != nil {
		t.Fatalf("expected peer.txt after pull: %v", err)
	}

	// Network error paths (missing remote -> exitcode.Network)
	_, _, err = runRootCmd(t, "", "push", "acme/sync@main", "--remote", "nonexistent")
	requireExitCode(t, err, exitcode.Network)
	_, _, err = runRootCmd(t, "", "fetch", "acme/sync", "--remote", "nonexistent")
	requireExitCode(t, err, exitcode.Network)
	_, _, err = runRootCmd(t, "", "pull", "acme/sync@main", "--remote", "nonexistent")
	requireExitCode(t, err, exitcode.Network)
}

func TestSessionMerge_ReposOnOffCloneRemoteWorktree(t *testing.T) {
	home, _, workDir := setupCmdTestEnv(t)
	ctx := context.Background()

	// 1. on / off in unbound workspace -> Precondition (4)
	_, _, err := runRootCmd(t, "", "on")
	requireExitCode(t, err, exitcode.Precondition)
	_, _, err = runRootCmd(t, "", "off")
	requireExitCode(t, err, exitcode.Precondition)

	// 2. repo list when empty
	out, _, err := runRootCmd(t, "", "repo", "list")
	if err != nil || !strings.Contains(out, "No local repositories.") {
		t.Fatalf("empty repo list failed: err=%v out=%q", err, out)
	}

	// 3. init binds workspace -> on & off succeed
	if _, _, err := runRootCmd(t, "", "init", "acme/ws"); err != nil {
		t.Fatalf("init acme/ws failed: %v", err)
	}
	out, _, err = runRootCmd(t, "", "on")
	if err != nil || !strings.Contains(out, "Automatic saving enabled") {
		t.Fatalf("on failed: err=%v out=%q", err, out)
	}
	b, err := workspace.Resolve(workDir)
	if err != nil || b == nil || !b.AutoSave {
		t.Fatalf("expected AutoSave=true, got b=%+v err=%v", b, err)
	}
	out, _, err = runRootCmd(t, "", "off", "--json")
	if err != nil || !strings.Contains(out, `"auto_save": false`) {
		t.Fatalf("off --json failed: err=%v out=%q", err, out)
	}
	b, err = workspace.Resolve(workDir)
	if err != nil || b == nil || b.AutoSave {
		t.Fatalf("expected AutoSave=false, got b=%+v err=%v", b, err)
	}

	// 4. repo list & repo path
	out, _, err = runRootCmd(t, "", "repo", "list")
	if err != nil || !strings.Contains(out, "acme/ws") {
		t.Fatalf("repo list failed: err=%v out=%q", err, out)
	}
	out, _, err = runRootCmd(t, "", "repo", "path", "acme/ws")
	if err != nil || !strings.Contains(out, filepath.Join("acme", "ws")) {
		t.Fatalf("repo path failed: err=%v out=%q", err, out)
	}
	_, _, err = runRootCmd(t, "", "repo", "path", "invalid-ref")
	requireExitCode(t, err, exitcode.Usage)

	// 5. remote add & remote list
	out, _, err = runRootCmd(t, "", "remote", "add", "upstream", "https://example.test/acme/ws.git", "acme/ws")
	if err != nil || !strings.Contains(out, "Added remote upstream") {
		t.Fatalf("remote add failed: err=%v out=%q", err, out)
	}
	out, _, err = runRootCmd(t, "", "remote", "list", "acme/ws")
	if err != nil || !strings.Contains(out, "upstream") || !strings.Contains(out, "https://example.test/acme/ws.git") {
		t.Fatalf("remote list failed: err=%v out=%q", err, out)
	}

	// 6. worktree list (plain & JSON)
	out, _, err = runRootCmd(t, "", "worktree", "list", "acme/ws")
	if err != nil || !strings.Contains(out, filepath.Join("acme", "ws")) {
		t.Fatalf("worktree list failed: err=%v out=%q", err, out)
	}
	out, _, err = runRootCmd(t, "", "worktree", "list", "acme/ws", "--json")
	if err != nil {
		t.Fatalf("worktree list --json failed: %v", err)
	}
	var wtEnv struct {
		OK   bool `json:"ok"`
		Data []struct {
			Path string `json:"path"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &wtEnv); err != nil || !wtEnv.OK || len(wtEnv.Data) == 0 {
		t.Fatalf("unexpected worktree list JSON: err=%v out=%s", err, out)
	}

	// 7. clone: invalid ref -> Usage (2), happy path over dumb HTTP, and missing repo -> Network (6)
	_, _, err = runRootCmd(t, "", "clone", "not-a-repo")
	requireExitCode(t, err, exitcode.Usage)

	// Prepare a bare repo served via dumb HTTP
	httpRoot := filepath.Join(home, "hub-http")
	bareGit := filepath.Join(httpRoot, "acme", "cloned.git")
	if err := os.MkdirAll(filepath.Dir(bareGit), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := infra.RunGit(ctx, "", nil, "init", "--bare", "-b", "main", bareGit); err != nil {
		t.Fatalf("init bare for http: %v", err)
	}
	// Seed bare repo with one commit
	seedDir := filepath.Join(home, "seed")
	if _, err := infra.RunGit(ctx, "", nil, "init", "-b", "main", seedDir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(seedDir, "README.md"), []byte("# seeded\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := infra.RunGit(ctx, seedDir, nil, "add", "README.md"); err != nil {
		t.Fatal(err)
	}
	if _, err := infra.RunGit(ctx, seedDir, nil, "commit", "-m", "seed"); err != nil {
		t.Fatal(err)
	}
	if _, err := infra.RunGit(ctx, seedDir, nil, "push", bareGit, "main"); err != nil {
		t.Fatal(err)
	}
	if _, err := infra.RunGit(ctx, bareGit, nil, "update-server-info"); err != nil {
		t.Fatalf("git update-server-info: %v", err)
	}

	srv := httptest.NewServer(http.FileServer(http.Dir(httpRoot)))
	defer srv.Close()
	t.Setenv("AGIT_HUB_URL", srv.URL)

	out, _, err = runRootCmd(t, "", "clone", "acme/cloned")
	if err != nil {
		t.Fatalf("clone happy path failed: %v", err)
	}
	if !strings.Contains(out, "Cloned acme/cloned into") {
		t.Fatalf("unexpected clone output: %q", out)
	}
	clonedDir, err := infra.RepoDir("acme", "cloned")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(clonedDir, "README.md")); err != nil {
		t.Fatalf("expected cloned README.md: %v", err)
	}

	// Missing repo on server -> Network (6)
	_, _, err = runRootCmd(t, "", "clone", "acme/missing-repo")
	requireExitCode(t, err, exitcode.Network)
}
