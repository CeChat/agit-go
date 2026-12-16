package rc

import "io"

// PTYProcess represents a spawned child process attached to a pseudo-terminal
// (or pipe fallback on platforms without POSIX PTYs).
type PTYProcess interface {
	io.ReadWriteCloser
	Resize(cols, rows uint16) error
	Wait() (int, error)
	PID() int
	Shell() string
}

// PTYStartOptions configures a newly spawned PTY shell/process.
type PTYStartOptions struct {
	Shell string
	Args  []string
	Cwd   string
	Env   []string
	Cols  uint16
	Rows  uint16
}
