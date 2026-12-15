package ui

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// Confirm prompts the user with a yes/no question using r and w.
// An empty line or EOF returns defaultYes.
func Confirm(r io.Reader, w io.Writer, question string, defaultYes bool) bool {
	hint := "[y/N]"
	if defaultYes {
		hint = "[Y/n]"
	}
	br := bufio.NewReader(r)
	for {
		_, _ = fmt.Fprintf(w, "%s %s: ", question, hint)
		line, err := br.ReadString('\n')
		answer := strings.TrimSpace(strings.ToLower(line))
		if answer == "" {
			if err != nil && !errors.Is(err, io.EOF) {
				return defaultYes
			}
			return defaultYes
		}
		switch answer {
		case "y", "yes":
			return true
		case "n", "no":
			return false
		}
		if errors.Is(err, io.EOF) {
			return defaultYes
		}
		_, _ = fmt.Fprintln(w, "Please enter 'y' or 'n'.")
	}
}

// SelectOption displays a numbered list of options on w and reads the user's
// selection from r, returning the 0-based index of the chosen option.
// If defaultIdx is within [0, len(options)-1], pressing Enter selects defaultIdx.
func SelectOption(r io.Reader, w io.Writer, question string, options []string, defaultIdx int) (int, error) {
	if len(options) == 0 {
		return -1, errors.New("no options provided")
	}
	hasDefault := defaultIdx >= 0 && defaultIdx < len(options)

	if question != "" {
		_, _ = fmt.Fprintln(w, question)
	}
	for i, opt := range options {
		marker := " "
		if hasDefault && i == defaultIdx {
			marker = "*"
		}
		_, _ = fmt.Fprintf(w, " %s %d) %s\n", marker, i+1, opt)
	}

	br := bufio.NewReader(r)
	for {
		if hasDefault {
			_, _ = fmt.Fprintf(w, "Select [1-%d] (default %d): ", len(options), defaultIdx+1)
		} else {
			_, _ = fmt.Fprintf(w, "Select [1-%d]: ", len(options))
		}
		line, err := br.ReadString('\n')
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			if hasDefault {
				return defaultIdx, nil
			}
			if err != nil {
				return -1, fmt.Errorf("no selection provided: %w", err)
			}
			_, _ = fmt.Fprintf(w, "Please enter a number between 1 and %d.\n", len(options))
			continue
		}

		// Try 1-based numeric index first.
		if idx, parseErr := strconv.Atoi(trimmed); parseErr == nil {
			if idx >= 1 && idx <= len(options) {
				return idx - 1, nil
			}
		}

		// Fall back to exact case-insensitive option text match.
		for i, opt := range options {
			if strings.EqualFold(trimmed, opt) {
				return i, nil
			}
		}

		if errors.Is(err, io.EOF) {
			return -1, fmt.Errorf("invalid selection %q", trimmed)
		}
		_, _ = fmt.Fprintf(w, "Invalid selection %q. Please enter 1-%d.\n", trimmed, len(options))
	}
}
