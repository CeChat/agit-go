package storage

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

const (
	// LFSPointerVersion is the canonical Git LFS v1 pointer spec URL.
	LFSPointerVersion = "https://git-lfs.github.com/spec/v1"

	// LFSPointerLimit is the maximum byte size of a valid Git LFS pointer file.
	LFSPointerLimit = 1024

	// LFSMaxBatchObjects is the maximum objects per Hub LFS batch request.
	LFSMaxBatchObjects = 100

	// LFSMaxHistoryObjects is the maximum distinct LFS objects per history walk.
	LFSMaxHistoryObjects = 10_000
)

var (
	ErrInvalidLFSPointer = errors.New("storage: invalid Git LFS pointer")
)

// LFSPointer represents a Git LFS v1 pointer (sha256 OID + byte size).
type LFSPointer struct {
	OID  string `json:"oid"`
	Size uint64 `json:"size"`
}

// Validate checks that p.OID is 64 lowercase hex characters.
func (p LFSPointer) Validate() error {
	if len(p.OID) != 64 {
		return fmt.Errorf("%w: oid must be 64 lowercase hex chars, got %d", ErrInvalidLFSPointer, len(p.OID))
	}
	for i := 0; i < len(p.OID); i++ {
		c := p.OID[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return fmt.Errorf("%w: non-hex character in oid", ErrInvalidLFSPointer)
		}
	}
	return nil
}

// Encode serializes the LFSPointer into canonical Git LFS v1 pointer text (LF-terminated).
func (p LFSPointer) Encode() (string, error) {
	if err := p.Validate(); err != nil {
		return "", err
	}
	return fmt.Sprintf("version %s\noid sha256:%s\nsize %d\n", LFSPointerVersion, p.OID, p.Size), nil
}

// NewLFSPointerFromBytes computes an LFSPointer for raw payload bytes.
func NewLFSPointerFromBytes(data []byte) LFSPointer {
	sum := sha256.Sum256(data)
	return LFSPointer{
		OID:  hex.EncodeToString(sum[:]),
		Size: uint64(len(data)),
	}
}

// NewLFSPointerFromReader streams r to compute an LFSPointer without buffering the whole payload.
func NewLFSPointerFromReader(r io.Reader) (LFSPointer, error) {
	if r == nil {
		return LFSPointer{}, errors.New("storage: nil reader")
	}
	h := sha256.New()
	n, err := io.Copy(h, r)
	if err != nil {
		return LFSPointer{}, fmt.Errorf("storage: hash LFS payload: %w", err)
	}
	return LFSPointer{
		OID:  hex.EncodeToString(h.Sum(nil)),
		Size: uint64(n),
	}, nil
}

// IsLFSPointer reports whether data looks like a valid Git LFS v1 pointer.
func IsLFSPointer(data []byte) bool {
	if len(data) == 0 || len(data) > LFSPointerLimit {
		return false
	}
	_, err := ParseLFSPointer(string(data))
	return err == nil
}

// ParseLFSPointer strictly parses a Git LFS v1 pointer string.
func ParseLFSPointer(text string) (LFSPointer, error) {
	if len(text) == 0 || len(text) > LFSPointerLimit {
		return LFSPointer{}, fmt.Errorf("%w: pointer size %d out of range", ErrInvalidLFSPointer, len(text))
	}
	var (
		seenVersion bool
		oid         string
		size        uint64
		seenSize    bool
	)
	for _, rawLine := range strings.Split(strings.TrimRight(text, "\r\n"), "\n") {
		line := strings.TrimRight(rawLine, "\r")
		if line == "" {
			continue
		}
		key, val, ok := strings.Cut(line, " ")
		if !ok {
			return LFSPointer{}, fmt.Errorf("%w: malformed line %q", ErrInvalidLFSPointer, line)
		}
		switch key {
		case "version":
			if val != LFSPointerVersion {
				return LFSPointer{}, fmt.Errorf("%w: unsupported version %q", ErrInvalidLFSPointer, val)
			}
			seenVersion = true
		case "oid":
			rest, ok := strings.CutPrefix(val, "sha256:")
			if !ok {
				return LFSPointer{}, fmt.Errorf("%w: unsupported oid scheme %q", ErrInvalidLFSPointer, val)
			}
			oid = rest
		case "size":
			n, err := strconv.ParseUint(val, 10, 64)
			if err != nil {
				return LFSPointer{}, fmt.Errorf("%w: invalid size %q", ErrInvalidLFSPointer, val)
			}
			size = n
			seenSize = true
		default:
			// Ignore extension keys per Git LFS pointer spec (e.g. ext-0-...).
			if !strings.HasPrefix(key, "ext-") {
				return LFSPointer{}, fmt.Errorf("%w: unknown key %q", ErrInvalidLFSPointer, key)
			}
		}
	}
	if !seenVersion || oid == "" || !seenSize {
		return LFSPointer{}, fmt.Errorf("%w: missing required fields (version, oid, size)", ErrInvalidLFSPointer)
	}
	p := LFSPointer{OID: oid, Size: size}
	if err := p.Validate(); err != nil {
		return LFSPointer{}, err
	}
	return p, nil
}
