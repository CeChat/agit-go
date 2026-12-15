// Package refs parses and formats AgentGit session references.
//
// Supported forms include:
//   - owner/repo
//   - owner/repo@branch
//   - owner/repo@ref~n
//   - owner/repo@ref#n
//   - owner/repo@ref#n.k
//   - owner/repo@ref:path
//   - @branch
//   - @
//
// Modifiers can be combined in canonical order: [owner/repo][@[branch][~n][#n[.k]][:path]].
package refs

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Ref represents a parsed AgentGit reference.
type Ref struct {
	Owner    string
	Repo     string
	Branch   string
	Ancestor int    // ~n (0 when unset)
	Turn     int    // #n (0 when unset)
	SubTurn  int    // .k (0 when unset; requires Turn > 0)
	Path     string // :path
	HasAt    bool   // true when '@' was present in the parsed reference
}

// Parse parses an AgentGit reference string into a Ref.
func Parse(input string) (Ref, error) {
	raw := strings.TrimSpace(input)
	if raw == "" {
		return Ref{}, errors.New("empty reference")
	}

	var r Ref
	var left, right string

	if atIdx := strings.IndexByte(raw, '@'); atIdx >= 0 {
		r.HasAt = true
		left = raw[:atIdx]
		right = raw[atIdx+1:]
	} else {
		left = raw
	}

	// Parse owner/repo if present on the left of '@'.
	if left != "" {
		owner, repo, err := parseOwnerRepo(left)
		if err != nil {
			return Ref{}, err
		}
		r.Owner = owner
		r.Repo = repo
	} else if !r.HasAt {
		return Ref{}, fmt.Errorf("invalid reference %q", input)
	}

	// Parse right side of '@': [branch][~n][#n[.k]][:path]
	if r.HasAt && right != "" {
		// 1. Extract :path suffix (first ':').
		if colonIdx := strings.IndexByte(right, ':'); colonIdx >= 0 {
			pathPart := right[colonIdx+1:]
			if err := validatePath(pathPart); err != nil {
				return Ref{}, fmt.Errorf("invalid path in reference %q: %w", input, err)
			}
			r.Path = pathPart
			right = right[:colonIdx]
		}

		// 2. Extract #n[.k] suffix.
		if hashIdx := strings.IndexByte(right, '#'); hashIdx >= 0 {
			turnPart := right[hashIdx+1:]
			if turnPart == "" {
				return Ref{}, fmt.Errorf("empty turn specifier after '#' in reference %q", input)
			}
			turnNum, subTurnNum, err := parseTurnSpec(turnPart)
			if err != nil {
				return Ref{}, fmt.Errorf("invalid turn specifier in %q: %w", input, err)
			}
			r.Turn = turnNum
			r.SubTurn = subTurnNum
			right = right[:hashIdx]
		}

		// 3. Extract ~n suffix.
		if tildeIdx := strings.IndexByte(right, '~'); tildeIdx >= 0 {
			ancPart := right[tildeIdx+1:]
			if ancPart == "" {
				return Ref{}, fmt.Errorf("empty ancestor count after '~' in reference %q", input)
			}
			n, err := parsePositiveInt(ancPart)
			if err != nil {
				return Ref{}, fmt.Errorf("invalid ancestor specifier in %q: %w", input, err)
			}
			r.Ancestor = n
			right = right[:tildeIdx]
		}

		// 4. Remaining part is branch/ref name.
		if right != "" {
			if err := validateBranch(right); err != nil {
				return Ref{}, fmt.Errorf("invalid branch in %q: %w", input, err)
			}
			r.Branch = right
		}
	}

	return r, nil
}

// Format returns the canonical string representation of the Ref.
func (r Ref) Format() string {
	var b strings.Builder
	if r.Owner != "" && r.Repo != "" {
		b.WriteString(r.Owner)
		b.WriteByte('/')
		b.WriteString(r.Repo)
	}

	hasRight := r.Branch != "" || r.Ancestor > 0 || r.Turn > 0 || r.Path != ""
	if r.HasAt || hasRight || (r.Owner == "" && r.Repo == "") {
		b.WriteByte('@')
	}
	if r.Branch != "" {
		b.WriteString(r.Branch)
	}
	if r.Ancestor > 0 {
		b.WriteByte('~')
		b.WriteString(strconv.Itoa(r.Ancestor))
	}
	if r.Turn > 0 {
		b.WriteByte('#')
		b.WriteString(strconv.Itoa(r.Turn))
		if r.SubTurn > 0 {
			b.WriteByte('.')
			b.WriteString(strconv.Itoa(r.SubTurn))
		}
	}
	if r.Path != "" {
		b.WriteByte(':')
		b.WriteString(r.Path)
	}
	return b.String()
}

// String implements fmt.Stringer.
func (r Ref) String() string {
	return r.Format()
}

// RepoFullName returns "owner/repo", or empty string if unset.
func (r Ref) RepoFullName() string {
	if r.Owner == "" || r.Repo == "" {
		return ""
	}
	return r.Owner + "/" + r.Repo
}

// IsBareRepo reports whether the ref specifies only owner/repo with no '@' qualifiers.
func (r Ref) IsBareRepo() bool {
	return r.Owner != "" && r.Repo != "" && !r.HasAt && r.Branch == "" && r.Ancestor == 0 && r.Turn == 0 && r.Path == ""
}

// IsLocal reports whether the ref omits owner/repo (e.g. "@" or "@branch").
func (r Ref) IsLocal() bool {
	return r.Owner == "" && r.Repo == ""
}

// GitRev returns the Git revision expression corresponding to Branch and Ancestor
// (e.g. "main~2", "HEAD~1", "main", or "HEAD").
func (r Ref) GitRev() string {
	base := r.Branch
	if base == "" {
		base = "HEAD"
	}
	if r.Ancestor > 0 {
		return fmt.Sprintf("%s~%d", base, r.Ancestor)
	}
	return base
}

func parseOwnerRepo(s string) (string, string, error) {
	parts := strings.Split(s, "/")
	if len(parts) != 2 {
		return "", "", fmt.Errorf("expected owner/repo, got %q", s)
	}
	owner, repo := parts[0], parts[1]
	if err := validateSegment("owner", owner); err != nil {
		return "", "", err
	}
	if err := validateSegment("repo", repo); err != nil {
		return "", "", err
	}
	return owner, repo, nil
}

func validateSegment(label, s string) error {
	if s == "" {
		return fmt.Errorf("empty %s", label)
	}
	if strings.HasPrefix(s, "-") {
		return fmt.Errorf("invalid %s %q: must not start with '-'", label, s)
	}
	if s == "." || s == ".." || strings.Contains(s, "..") {
		return fmt.Errorf("invalid %s %q", label, s)
	}
	for _, r := range s {
		if r <= 0x20 || r == 0x7f || r == '\\' || r == '@' || r == ':' || r == '#' || r == '~' {
			return fmt.Errorf("invalid character %q in %s %q", r, label, s)
		}
	}
	return nil
}

func validateBranch(s string) error {
	if s == "" {
		return errors.New("empty branch name")
	}
	if strings.HasPrefix(s, "-") {
		return fmt.Errorf("invalid branch name %q: must not start with '-'", s)
	}
	if strings.HasPrefix(s, "/") || strings.HasSuffix(s, "/") || strings.Contains(s, "//") || strings.Contains(s, "..") {
		return fmt.Errorf("invalid branch name %q", s)
	}
	for _, r := range s {
		if r <= 0x20 || r == 0x7f || r == '\\' || r == '@' || r == ':' || r == '#' || r == '~' || r == '^' || r == '?' || r == '*' || r == '[' {
			return fmt.Errorf("invalid character %q in branch %q", r, s)
		}
	}
	return nil
}

func validatePath(s string) error {
	if s == "" {
		return errors.New("empty path after ':'")
	}
	if strings.HasPrefix(s, "/") || strings.HasPrefix(s, "\\") {
		return fmt.Errorf("absolute path %q is not allowed", s)
	}
	if len(s) >= 2 && ((s[0] >= 'a' && s[0] <= 'z') || (s[0] >= 'A' && s[0] <= 'Z')) && s[1] == ':' {
		return fmt.Errorf("absolute path %q is not allowed", s)
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("invalid character %q in path %q", r, s)
		}
	}
	for _, seg := range strings.FieldsFunc(s, func(r rune) bool { return r == '/' || r == '\\' }) {
		if seg == ".." {
			return fmt.Errorf("path traversal segment '..' not allowed in %q", s)
		}
	}
	return nil
}

func parseTurnSpec(s string) (int, int, error) {
	if dotIdx := strings.IndexByte(s, '.'); dotIdx >= 0 {
		left := s[:dotIdx]
		right := s[dotIdx+1:]
		if left == "" || right == "" {
			return 0, 0, fmt.Errorf("malformed sub-turn specifier %q", s)
		}
		turn, err := parsePositiveInt(left)
		if err != nil {
			return 0, 0, err
		}
		sub, err := parsePositiveInt(right)
		if err != nil {
			return 0, 0, err
		}
		return turn, sub, nil
	}
	turn, err := parsePositiveInt(s)
	if err != nil {
		return 0, 0, err
	}
	return turn, 0, nil
}

func parsePositiveInt(s string) (int, error) {
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0, fmt.Errorf("expected positive integer, got %q", s)
		}
	}
	n, err := strconv.Atoi(s)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("expected positive integer, got %q", s)
	}
	return n, nil
}
