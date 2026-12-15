package infra

import (
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// FileLock is a cross-platform advisory lock backed by an exclusive lock file.
type FileLock struct {
	path string
	file *os.File
}

// AcquireFileLock acquires an exclusive lock at path, retrying until timeout.
func AcquireFileLock(path string, timeout time.Duration) (*FileLock, error) {
	if err := EnsureStateDir(filepath.Dir(path)); err != nil {
		return nil, err
	}
	deadline := time.Now().Add(timeout)
	for {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			_, _ = fmt.Fprintf(f, "%d\n", os.Getpid())
			return &FileLock{path: path, file: f}, nil
		}
		if !os.IsExist(err) {
			return nil, fmt.Errorf("acquire lock %s: %w", path, err)
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("timed out waiting for lock %s", path)
		}
		time.Sleep(15 * time.Millisecond)
	}
}

// Release releases and removes the lock file.
func (l *FileLock) Release() error {
	if l == nil {
		return nil
	}
	var firstErr error
	if l.file != nil {
		if err := l.file.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
		l.file = nil
	}
	if l.path != "" {
		if err := os.Remove(l.path); err != nil && !os.IsNotExist(err) && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}
