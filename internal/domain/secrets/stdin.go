package secrets

import (
	"fmt"
	"io"
	"os"
	"strings"
)

// DefaultMaxStdinBytes bounds stdin scanning to 32 MiB to prevent unbounded memory growth.
const DefaultMaxStdinBytes = 32 * 1024 * 1024

// ScanReport summarizes the outcome of scanning a stream or stdin.
type ScanReport struct {
	Findings    []Finding `json:"findings,omitempty"`
	BytesRead   int64     `json:"bytes_read"`
	LineCount   int       `json:"line_count"`
	HasCritical bool      `json:"has_critical"`
	HasHigh     bool      `json:"has_high"`
	Clean       bool      `json:"clean"`
}

// ScanReader reads up to maxBytes (defaulting to DefaultMaxStdinBytes when <= 0) from r
// and scans the content using a Scanner constructed from opts.
func ScanReader(r io.Reader, opts Options, maxBytes int64) (*ScanReport, error) {
	scanner, err := New(opts)
	if err != nil {
		return nil, err
	}
	return scanReaderWithScanner(r, scanner, maxBytes)
}

// ScanReaderWithState scans r using a Scanner built from state (including active blocklist
// and allowlist entries for scope) merged with opts.
func ScanReaderWithState(r io.Reader, state *PolicyStore, scope string, opts Options, maxBytes int64) (*ScanReport, error) {
	var (
		scanner *Scanner
		err     error
	)
	if state != nil {
		scanner, err = state.BuildScanner(scope, opts)
	} else {
		scanner, err = New(opts)
	}
	if err != nil {
		return nil, err
	}
	return scanReaderWithScanner(r, scanner, maxBytes)
}

// ScanStdin reads from os.Stdin (up to DefaultMaxStdinBytes) and scans for secrets.
func ScanStdin(opts Options) (*ScanReport, error) {
	return ScanReader(os.Stdin, opts, DefaultMaxStdinBytes)
}

func scanReaderWithScanner(r io.Reader, scanner *Scanner, maxBytes int64) (*ScanReport, error) {
	if r == nil {
		return nil, fmt.Errorf("secrets: nil reader")
	}
	if maxBytes <= 0 {
		maxBytes = DefaultMaxStdinBytes
	}
	limited := io.LimitReader(r, maxBytes+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		return nil, fmt.Errorf("secrets: read stream: %w", err)
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("secrets: input exceeds maximum scan size of %d bytes", maxBytes)
	}

	text := string(data)
	findings := scanner.ScanText(text)
	lineCount := 0
	if len(text) > 0 {
		lineCount = strings.Count(text, "\n") + 1
		if strings.HasSuffix(text, "\n") {
			lineCount--
		}
	}

	rep := &ScanReport{
		Findings:  findings,
		BytesRead: int64(len(data)),
		LineCount: lineCount,
		Clean:     len(findings) == 0,
	}
	for _, f := range findings {
		if f.Severity == SeverityCritical {
			rep.HasCritical = true
		}
		if f.Severity == SeverityHigh {
			rep.HasHigh = true
		}
	}
	return rep, nil
}
