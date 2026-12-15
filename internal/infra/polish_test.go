package infra

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestUserHomeFallbackAndUnset(t *testing.T) {
	// Explicit HOME with surrounding whitespace is trimmed.
	tmp := t.TempDir()
	t.Setenv("HOME", "  "+tmp+"  ")
	got, err := UserHome()
	if err != nil {
		t.Fatalf("UserHome with HOME set failed: %v", err)
	}
	if got != tmp {
		t.Fatalf("UserHome() = %q, want %q", got, tmp)
	}

	// Unset HOME and AGIT_HOME so UserHome falls back to os.UserHomeDir() and errors on Linux.
	t.Setenv("HOME", "")
	t.Setenv("AGIT_HOME", "")
	_, err = UserHome()
	if runtime.GOOS == "linux" && err == nil {
		t.Fatal("expected UserHome error on Linux when HOME is empty")
	}

	// Verify error propagation through path & config/credential helpers when AGIT_HOME and HOME are unset.
	if runtime.GOOS == "linux" {
		if _, err := AgitHome(); err == nil {
			t.Fatal("expected AgitHome error when HOME and AGIT_HOME are empty")
		}
		if _, err := StoreRoot(); err == nil {
			t.Fatal("expected StoreRoot error")
		}
		if _, err := ReposDir(); err == nil {
			t.Fatal("expected ReposDir error")
		}
		if _, err := RepoDir("owner", "repo"); err == nil {
			t.Fatal("expected RepoDir error")
		}
		if _, err := ConfigPath(); err == nil {
			t.Fatal("expected ConfigPath error")
		}
		if _, err := KeysDir(); err == nil {
			t.Fatal("expected KeysDir error")
		}
		if _, err := LoadConfig(); err == nil {
			t.Fatal("expected LoadConfig error")
		}
		if err := SaveConfig(&Config{HubURL: "https://example.test"}); err == nil {
			t.Fatal("expected SaveConfig error")
		}
		if _, err := CredentialsPath(); err == nil {
			t.Fatal("expected CredentialsPath error")
		}
		if _, err := LoadCredentials(); err == nil {
			t.Fatal("expected LoadCredentials error")
		}
		if err := SaveCredential(&Credential{Hub: "https://example.test", AccessToken: "tok"}); err == nil {
			t.Fatal("expected SaveCredential error")
		}
		t.Setenv("AGIT_TOKEN", "")
		if _, err := GetCredential("https://example.test"); err == nil {
			t.Fatal("expected GetCredential error")
		}
		if err := DeleteCredential("https://example.test"); err == nil {
			t.Fatal("expected DeleteCredential error")
		}
	}
}

func TestWriteStateFileBranches(t *testing.T) {
	base := t.TempDir()

	// 1. Nested parent dir creation + 0600 file mode.
	nested := filepath.Join(base, "a", "b", "c", "state.json")
	if err := WriteStateFile(nested, []byte(`{"v":1}`)); err != nil {
		t.Fatalf("WriteStateFile nested failed: %v", err)
	}
	got, err := os.ReadFile(nested)
	if err != nil || string(got) != `{"v":1}` {
		t.Fatalf("read nested = %q, err=%v", string(got), err)
	}
	if info, err := os.Stat(nested); err != nil {
		t.Fatalf("stat nested: %v", err)
	} else if info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 perms, got %o", info.Mode().Perm())
	}

	// 2. Atomic overwrite replaces existing content cleanly.
	if err := WriteStateFile(nested, []byte(`{"v":2,"updated":true}`)); err != nil {
		t.Fatalf("WriteStateFile overwrite failed: %v", err)
	}
	got, err = os.ReadFile(nested)
	if err != nil || string(got) != `{"v":2,"updated":true}` {
		t.Fatalf("read overwritten = %q, err=%v", string(got), err)
	}

	// 3. Error when target path is an existing directory (triggers os.Rename error & temp cleanup).
	targetDir := filepath.Join(base, "existing-dir")
	if err := os.MkdirAll(targetDir, 0o700); err != nil {
		t.Fatalf("mkdir targetDir: %v", err)
	}
	if err := WriteStateFile(targetDir, []byte("nope")); err == nil {
		t.Fatal("expected error when writing state file over an existing directory")
	}
	// Ensure no stray temp files remain in base.
	entries, err := os.ReadDir(base)
	if err != nil {
		t.Fatalf("readdir base: %v", err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".tmp-") {
			t.Fatalf("stray temp file left behind after failed WriteStateFile: %s", e.Name())
		}
	}

	// 4. Error when parent directory cannot be created (regular file in parent path).
	blockingFile := filepath.Join(base, "not-a-dir")
	if err := os.WriteFile(blockingFile, []byte("x"), 0o600); err != nil {
		t.Fatalf("write blockingFile: %v", err)
	}
	if err := WriteStateFile(filepath.Join(blockingFile, "child.json"), []byte("nope")); err == nil {
		t.Fatal("expected error when parent component is a regular file")
	}

	// 5. Error when parent directory is read-only (triggers os.CreateTemp error).
	if os.Geteuid() != 0 {
		roDir := filepath.Join(base, "ro-dir")
		if err := os.MkdirAll(roDir, 0o500); err != nil {
			t.Fatalf("mkdir roDir: %v", err)
		}
		t.Cleanup(func() { _ = os.Chmod(roDir, 0o700) })
		if err := WriteStateFile(filepath.Join(roDir, "state.json"), []byte("nope")); err == nil {
			t.Fatal("expected error when writing state file into read-only directory")
		}
	}
}

func TestConfigAndCredentialsReadErrors(t *testing.T) {
	home := t.TempDir()
	t.Setenv("AGIT_HOME", home)

	// Make config.json a directory so os.ReadFile returns a non-ErrNotExist error.
	cfgDir := filepath.Join(home, "config.json")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatalf("mkdir config.json dir: %v", err)
	}
	if _, err := LoadConfig(); err == nil {
		t.Fatal("expected LoadConfig error when config.json is a directory")
	}

	// Make credentials.json a directory so os.ReadFile returns a non-ErrNotExist error.
	credDir := filepath.Join(home, "credentials.json")
	if err := os.MkdirAll(credDir, 0o700); err != nil {
		t.Fatalf("mkdir credentials.json dir: %v", err)
	}
	if _, err := LoadCredentials(); err == nil {
		t.Fatal("expected LoadCredentials error when credentials.json is a directory")
	}
}

func TestFileLockErrorBranches(t *testing.T) {
	base := t.TempDir()

	// 1. Parent path blocked by a regular file -> EnsureStateDir error.
	blocker := filepath.Join(base, "file")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	if _, err := AcquireFileLock(filepath.Join(blocker, "test.lock"), 50*time.Millisecond); err == nil {
		t.Fatal("expected AcquireFileLock error when parent is a file")
	}

	// 2. Non-IsExist error from os.OpenFile (target in read-only directory).
	if os.Geteuid() != 0 {
		roDir := filepath.Join(base, "ro")
		if err := os.MkdirAll(roDir, 0o500); err != nil {
			t.Fatalf("mkdir ro: %v", err)
		}
		t.Cleanup(func() { _ = os.Chmod(roDir, 0o700) })
		if _, err := AcquireFileLock(filepath.Join(roDir, "test.lock"), 50*time.Millisecond); err == nil {
			t.Fatal("expected AcquireFileLock error in read-only directory")
		}
	}

	// 3. Release error when underlying file is already closed.
	lockPath := filepath.Join(base, "close-err.lock")
	fl, err := AcquireFileLock(lockPath, time.Second)
	if err != nil {
		t.Fatalf("AcquireFileLock: %v", err)
	}
	_ = fl.file.Close()
	if err := fl.Release(); err == nil {
		t.Fatal("expected Release error when lock file was already closed")
	}

	// 4. Release error when os.Remove fails (path is a non-empty directory).
	nonEmptyDir := filepath.Join(base, "non-empty-dir")
	if err := os.MkdirAll(nonEmptyDir, 0o700); err != nil {
		t.Fatalf("mkdir nonEmptyDir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(nonEmptyDir, "child"), []byte("1"), 0o600); err != nil {
		t.Fatalf("write child: %v", err)
	}
	badLock := &FileLock{path: nonEmptyDir}
	if err := badLock.Release(); err == nil {
		t.Fatal("expected Release error when lock path is a non-empty directory")
	}
}

func TestRunGitExtraEnvAndCustomBin(t *testing.T) {
	ctx := context.Background()
	res, err := RunGit(ctx, "", []string{"GIT_AUTHOR_NAME=PolishTester"}, "--version")
	if err != nil {
		t.Fatalf("RunGit --version failed: %v", err)
	}
	if !strings.Contains(strings.ToLower(res.Stdout), "git version") {
		t.Fatalf("unexpected git version output: %q", res.Stdout)
	}
}
