package infra

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// GitResult captures the output of a git subprocess invocation.
type GitResult struct {
	Stdout   string
	Stderr   string
	ExitCode int
}

// GitBin returns the path to the git executable.
func GitBin() (string, error) {
	if bin := strings.TrimSpace(os.Getenv("AGIT_GIT_BIN")); bin != "" {
		return bin, nil
	}
	return exec.LookPath("git")
}

// RunGit executes a git command in dir with optional extra environment variables.
func RunGit(ctx context.Context, dir string, env []string, args ...string) (*GitResult, error) {
	bin, err := GitBin()
	if err != nil {
		return nil, fmt.Errorf("git not found in PATH: %w", err)
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	if len(env) > 0 {
		cmd.Env = append(cmd.Env, env...)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err = cmd.Run()
	res := &GitResult{
		Stdout: stdout.String(),
		Stderr: stderr.String(),
	}
	if err != nil {
		safeArgs := sanitizeGitArgs(args)
		if exitErr, ok := err.(*exec.ExitError); ok {
			res.ExitCode = exitErr.ExitCode()
			return res, fmt.Errorf("git %s failed (exit %d): %s", strings.Join(safeArgs, " "), res.ExitCode, strings.TrimSpace(res.Stderr))
		}
		return res, fmt.Errorf("git %s failed: %w", strings.Join(safeArgs, " "), err)
	}
	return res, nil
}

func sanitizeGitArgs(args []string) []string {
	out := make([]string, len(args))
	for i, a := range args {
		lower := strings.ToLower(a)
		if strings.Contains(lower, "authorization:") || strings.Contains(lower, "bearer ") {
			out[i] = "http.extraHeader=Authorization: [REDACTED]"
		} else {
			out[i] = a
		}
	}
	return out
}
