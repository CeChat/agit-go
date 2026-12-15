// Package exitcode defines the stable process exit categories for agit,
// matching the original Rust CLI contract.
package exitcode

// Code represents a semantic process exit code.
type Code int

const (
	Ok           Code = 0
	Failure      Code = 1
	Usage        Code = 2
	Ref          Code = 3
	Precondition Code = 4
	Auth         Code = 5
	Network      Code = 6
	Policy       Code = 7
	Interactive  Code = 8
)

// Int returns the integer exit status.
func (c Code) Int() int {
	return int(c)
}

// String returns the canonical category name for JSON envelopes and diagnostics.
func (c Code) String() string {
	switch c {
	case Ok:
		return "ok"
	case Failure:
		return "failure"
	case Usage:
		return "usage"
	case Ref:
		return "ref"
	case Precondition:
		return "precondition"
	case Auth:
		return "auth"
	case Network:
		return "network"
	case Policy:
		return "policy"
	case Interactive:
		return "interactive"
	default:
		return "failure"
	}
}

// CategorizedError wraps an error with a specific exit code.
type CategorizedError struct {
	Code Code
	Err  error
}

func (e *CategorizedError) Error() string {
	if e.Err == nil {
		return e.Code.String()
	}
	return e.Err.Error()
}

func (e *CategorizedError) Unwrap() error {
	return e.Err
}

// Wrap attaches a semantic exit code to an error.
func Wrap(code Code, err error) error {
	if err == nil {
		return nil
	}
	return &CategorizedError{Code: code, Err: err}
}
