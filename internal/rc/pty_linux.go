//go:build linux

package rc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"unsafe"
)

const (
	ioctlTIOCGPTN   = 0x80045430
	ioctlTIOCSPTLCK = 0x40045431
	ioctlTIOCSWINSZ = 0x5414
)

type linuxWinsize struct {
	Row    uint16
	Col    uint16
	Xpixel uint16
	Ypixel uint16
}

type linuxPTY struct {
	master *os.File
	cmd    *exec.Cmd
	shell  string

	mu     sync.Mutex
	closed bool
}

func defaultShell() string {
	if sh := os.Getenv("SHELL"); sh != "" {
		return sh
	}
	if _, err := os.Stat("/bin/bash"); err == nil {
		return "/bin/bash"
	}
	return "/bin/sh"
}

func openLinuxPTYPair() (master *os.File, slave *os.File, err error) {
	fd, err := syscall.Open("/dev/ptmx", syscall.O_RDWR|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, nil, fmt.Errorf("open /dev/ptmx: %w", err)
	}
	master = os.NewFile(uintptr(fd), "/dev/ptmx")

	var unlock int32 = 0
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, master.Fd(), ioctlTIOCSPTLCK, uintptr(unsafe.Pointer(&unlock))); errno != 0 {
		_ = master.Close()
		return nil, nil, fmt.Errorf("unlockpt ioctl: %w", errno)
	}

	var ptyNum uint32
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, master.Fd(), ioctlTIOCGPTN, uintptr(unsafe.Pointer(&ptyNum))); errno != 0 {
		_ = master.Close()
		return nil, nil, fmt.Errorf("ptsname ioctl: %w", errno)
	}

	slavePath := fmt.Sprintf("/dev/pts/%d", ptyNum)
	sfd, err := syscall.Open(slavePath, syscall.O_RDWR|syscall.O_NOCTTY|syscall.O_CLOEXEC, 0)
	if err != nil {
		_ = master.Close()
		return nil, nil, fmt.Errorf("open slave %s: %w", slavePath, err)
	}
	slave = os.NewFile(uintptr(sfd), slavePath)
	return master, slave, nil
}

// StartPTY spawns a real Linux PTY using pure-Go syscalls (CGO_ENABLED=0).
func StartPTY(ctx context.Context, opts PTYStartOptions) (PTYProcess, error) {
	shell := opts.Shell
	if shell == "" {
		shell = defaultShell()
	}
	cols := opts.Cols
	if cols == 0 {
		cols = 80
	}
	rows := opts.Rows
	if rows == 0 {
		rows = 24
	}

	master, slave, err := openLinuxPTYPair()
	if err != nil {
		return nil, err
	}

	ws := linuxWinsize{Row: rows, Col: cols}
	_, _, _ = syscall.Syscall(syscall.SYS_IOCTL, master.Fd(), ioctlTIOCSWINSZ, uintptr(unsafe.Pointer(&ws)))

	cmd := exec.CommandContext(ctx, shell, opts.Args...)
	if opts.Cwd != "" {
		cmd.Dir = opts.Cwd
	}
	env := append([]string{}, os.Environ()...)
	env = append(env, "TERM=xterm-256color")
	env = append(env, opts.Env...)
	cmd.Env = env

	cmd.Stdin = slave
	cmd.Stdout = slave
	cmd.Stderr = slave
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid:  true,
		Setctty: true,
		Ctty:    0,
	}

	if err := cmd.Start(); err != nil {
		_ = slave.Close()
		_ = master.Close()
		return nil, fmt.Errorf("start pty shell %s: %w", shell, err)
	}
	// Parent closes slave fd so master sees EOF when child exits.
	_ = slave.Close()

	return &linuxPTY{
		master: master,
		cmd:    cmd,
		shell:  shell,
	}, nil
}

func (p *linuxPTY) Read(b []byte) (int, error) {
	return p.master.Read(b)
}

func (p *linuxPTY) Write(b []byte) (int, error) {
	return p.master.Write(b)
}

func (p *linuxPTY) Resize(cols, rows uint16) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return errors.New("pty closed")
	}
	if cols == 0 {
		cols = 80
	}
	if rows == 0 {
		rows = 24
	}
	ws := linuxWinsize{Row: rows, Col: cols}
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, p.master.Fd(), ioctlTIOCSWINSZ, uintptr(unsafe.Pointer(&ws))); errno != 0 {
		return fmt.Errorf("resize pty: %w", errno)
	}
	return nil
}

func (p *linuxPTY) Wait() (int, error) {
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

func (p *linuxPTY) PID() int {
	if p.cmd != nil && p.cmd.Process != nil {
		return p.cmd.Process.Pid
	}
	return 0
}

func (p *linuxPTY) Shell() string {
	return p.shell
}

func (p *linuxPTY) Close() error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	p.mu.Unlock()

	if p.cmd != nil && p.cmd.Process != nil && p.cmd.Process.Pid > 0 {
		_ = syscall.Kill(-p.cmd.Process.Pid, syscall.SIGHUP)
		_ = syscall.Kill(-p.cmd.Process.Pid, syscall.SIGTERM)
	}
	return p.master.Close()
}
