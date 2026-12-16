//go:build windows

package rc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
)

type windowsPipePTY struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.ReadCloser
	shell  string

	mu     sync.Mutex
	closed bool
}

func defaultShell() string {
	if sh := os.Getenv("COMSPEC"); sh != "" {
		return sh
	}
	return "cmd.exe"
}

// StartPTY spawns a shell process on Windows using stdio pipes (pure Go, CGO_ENABLED=0).
func StartPTY(ctx context.Context, opts PTYStartOptions) (PTYProcess, error) {
	shell := opts.Shell
	if shell == "" {
		shell = defaultShell()
	}
	cmd := exec.CommandContext(ctx, shell, opts.Args...)
	if opts.Cwd != "" {
		cmd.Dir = opts.Cwd
	}
	env := append([]string{}, os.Environ()...)
	env = append(env, opts.Env...)
	cmd.Env = env

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("stdin pipe: %w", err)
	}
	pr, pw, err := os.Pipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("output pipe: %w", err)
	}
	cmd.Stdout = pw
	cmd.Stderr = pw

	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = pr.Close()
		_ = pw.Close()
		return nil, fmt.Errorf("start shell %s: %w", shell, err)
	}
	_ = pw.Close()

	return &windowsPipePTY{
		cmd:    cmd,
		stdin:  stdin,
		stdout: pr,
		shell:  shell,
	}, nil
}

func (p *windowsPipePTY) Read(b []byte) (int, error)  { return p.stdout.Read(b) }
func (p *windowsPipePTY) Write(b []byte) (int, error) { return p.stdin.Write(b) }
func (p *windowsPipePTY) Resize(cols, rows uint16) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return errors.New("pty closed")
	}
	return nil
}

func (p *windowsPipePTY) Wait() (int, error) {
	err := p.cmd.Wait()
	if err == nil {
		return 0, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode(), nil
	}
	return -1, err
}

func (p *windowsPipePTY) PID() int {
	if p.cmd != nil && p.cmd.Process != nil {
		return p.cmd.Process.Pid
	}
	return 0
}

func (p *windowsPipePTY) Shell() string { return p.shell }

func (p *windowsPipePTY) Close() error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	p.mu.Unlock()
	_ = p.stdin.Close()
	if p.cmd != nil && p.cmd.Process != nil {
		_ = p.cmd.Process.Kill()
	}
	return p.stdout.Close()
}
