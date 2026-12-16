//go:build !linux && !windows

package rc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"syscall"
)

type unixPipePTY struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.ReadCloser
	shell  string

	mu     sync.Mutex
	closed bool
}

func defaultShell() string {
	if sh := os.Getenv("SHELL"); sh != "" {
		return sh
	}
	return "/bin/sh"
}

// StartPTY spawns a shell process on non-Linux Unix systems using stdio pipes
// (pure Go, CGO_ENABLED=0).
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
	env = append(env, "TERM=xterm-256color")
	env = append(env, opts.Env...)
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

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

	return &unixPipePTY{
		cmd:    cmd,
		stdin:  stdin,
		stdout: pr,
		shell:  shell,
	}, nil
}

func (p *unixPipePTY) Read(b []byte) (int, error)  { return p.stdout.Read(b) }
func (p *unixPipePTY) Write(b []byte) (int, error) { return p.stdin.Write(b) }
func (p *unixPipePTY) Resize(cols, rows uint16) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return errors.New("pty closed")
	}
	return nil
}

func (p *unixPipePTY) Wait() (int, error) {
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

func (p *unixPipePTY) PID() int {
	if p.cmd != nil && p.cmd.Process != nil {
		return p.cmd.Process.Pid
	}
	return 0
}

func (p *unixPipePTY) Shell() string { return p.shell }

func (p *unixPipePTY) Close() error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	p.mu.Unlock()
	_ = p.stdin.Close()
	terminateProcessGroup(p.cmd)
	return p.stdout.Close()
}
