package repo

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"sync"
)

// ObjectHeader describes the metadata line returned by `git cat-file --batch`.
type ObjectHeader struct {
	OID  string
	Type string
	Size int64
}

var (
	ErrObjectNotFound = errors.New("repo: git object not found")
	ErrPoolClosed     = errors.New("repo: object reader pool closed")
)

// BatchObjectReader wraps a single persistent `git cat-file --batch` subprocess.
type BatchObjectReader struct {
	mu     sync.Mutex
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout *bufio.Reader
	closed bool
}

// NewBatchObjectReader spawns a persistent `git cat-file --batch` worker in repoDir.
func NewBatchObjectReader(repoDir string) (*BatchObjectReader, error) {
	cmd := exec.Command("git", "cat-file", "--batch")
	cmd.Dir = repoDir
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("git cat-file stdin pipe: %w", err)
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("git cat-file stdout pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("start git cat-file --batch: %w", err)
	}
	return &BatchObjectReader{
		cmd:    cmd,
		stdin:  stdin,
		stdout: bufio.NewReaderSize(stdoutPipe, 64*1024),
	}, nil
}

// ReadObject fetches a Git object by spec (OID, ref, or ref:path) over the batch pipe.
func (r *BatchObjectReader) ReadObject(spec string) (ObjectHeader, []byte, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" || strings.ContainsAny(spec, "\r\n") {
		return ObjectHeader{}, nil, errors.New("repo: invalid object spec")
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if r.closed {
		return ObjectHeader{}, nil, ErrPoolClosed
	}

	if _, err := io.WriteString(r.stdin, spec+"\n"); err != nil {
		return ObjectHeader{}, nil, fmt.Errorf("write batch spec: %w", err)
	}
	headerLine, err := r.stdout.ReadString('\n')
	if err != nil {
		return ObjectHeader{}, nil, fmt.Errorf("read batch header: %w", err)
	}
	headerLine = strings.TrimRight(headerLine, "\r\n")
	if strings.HasSuffix(headerLine, " missing") {
		return ObjectHeader{}, nil, ErrObjectNotFound
	}
	parts := strings.Split(headerLine, " ")
	if len(parts) < 3 {
		return ObjectHeader{}, nil, fmt.Errorf("unexpected git cat-file header %q", headerLine)
	}
	size, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil || size < 0 {
		return ObjectHeader{}, nil, fmt.Errorf("invalid object size in %q", headerLine)
	}

	buf := make([]byte, size)
	if _, err := io.ReadFull(r.stdout, buf); err != nil {
		return ObjectHeader{}, nil, fmt.Errorf("read object payload: %w", err)
	}
	// Consume trailing LF emitted by `git cat-file --batch`.
	if _, err := r.stdout.ReadByte(); err != nil {
		return ObjectHeader{}, nil, fmt.Errorf("read trailing LF: %w", err)
	}

	return ObjectHeader{
		OID:  parts[0],
		Type: parts[1],
		Size: size,
	}, buf, nil
}

// Close terminates the underlying `git cat-file --batch` worker.
func (r *BatchObjectReader) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil
	}
	r.closed = true
	_ = r.stdin.Close()
	return r.cmd.Wait()
}

// ObjectReaderPool manages a bounded pool of persistent `git cat-file --batch` workers
// for concurrent high-throughput object reads.
type ObjectReaderPool struct {
	repoDir string
	sem     chan *BatchObjectReader
	mu      sync.Mutex
	closed  bool
	workers []*BatchObjectReader
}

// NewObjectReaderPool creates a pool of size workers (defaults to 2 when size <= 0).
func NewObjectReaderPool(repoDir string, size int) (*ObjectReaderPool, error) {
	if size <= 0 {
		size = 2
	}
	p := &ObjectReaderPool{
		repoDir: repoDir,
		sem:     make(chan *BatchObjectReader, size),
		workers: make([]*BatchObjectReader, 0, size),
	}
	for i := 0; i < size; i++ {
		w, err := NewBatchObjectReader(repoDir)
		if err != nil {
			_ = p.Close()
			return nil, err
		}
		p.workers = append(p.workers, w)
		p.sem <- w
	}
	return p, nil
}

// ReadObject checks out a pooled worker, reads the Git object for spec, and returns the worker.
func (p *ObjectReaderPool) ReadObject(ctx context.Context, spec string) (ObjectHeader, []byte, error) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return ObjectHeader{}, nil, ErrPoolClosed
	}
	p.mu.Unlock()

	select {
	case <-ctx.Done():
		return ObjectHeader{}, nil, ctx.Err()
	case w := <-p.sem:
		defer func() { p.sem <- w }()
		return w.ReadObject(spec)
	}
}

// Close shuts down all pooled `git cat-file --batch` workers.
func (p *ObjectReaderPool) Close() error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	workers := p.workers
	p.workers = nil
	p.mu.Unlock()

	var firstErr error
	for _, w := range workers {
		if err := w.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}
