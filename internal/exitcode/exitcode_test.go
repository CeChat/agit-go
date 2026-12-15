package exitcode

import (
	"errors"
	"fmt"
	"testing"
)

func TestCodeIntAndString(t *testing.T) {
	tests := []struct {
		name     string
		code     Code
		wantInt  int
		wantName string
	}{
		{name: "ok", code: Ok, wantInt: 0, wantName: "ok"},
		{name: "failure", code: Failure, wantInt: 1, wantName: "failure"},
		{name: "usage", code: Usage, wantInt: 2, wantName: "usage"},
		{name: "ref", code: Ref, wantInt: 3, wantName: "ref"},
		{name: "precondition", code: Precondition, wantInt: 4, wantName: "precondition"},
		{name: "auth", code: Auth, wantInt: 5, wantName: "auth"},
		{name: "network", code: Network, wantInt: 6, wantName: "network"},
		{name: "policy", code: Policy, wantInt: 7, wantName: "policy"},
		{name: "interactive", code: Interactive, wantInt: 8, wantName: "interactive"},
		{name: "unknown positive", code: Code(99), wantInt: 99, wantName: "failure"},
		{name: "unknown negative", code: Code(-1), wantInt: -1, wantName: "failure"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.code.Int(); got != tc.wantInt {
				t.Errorf("Code(%d).Int() = %d, want %d", tc.code, got, tc.wantInt)
			}
			if got := tc.code.String(); got != tc.wantName {
				t.Errorf("Code(%d).String() = %q, want %q", tc.code, got, tc.wantName)
			}
		})
	}
}

func TestWrapAndCategorizedError(t *testing.T) {
	if got := Wrap(Failure, nil); got != nil {
		t.Fatalf("Wrap(Failure, nil) = %v, want nil", got)
	}

	// CategorizedError with nil Err falls back to Code.String().
	nilErr := &CategorizedError{Code: Auth, Err: nil}
	if got := nilErr.Error(); got != "auth" {
		t.Fatalf("CategorizedError{Auth, nil}.Error() = %q, want %q", got, "auth")
	}
	if got := nilErr.Unwrap(); got != nil {
		t.Fatalf("CategorizedError{Auth, nil}.Unwrap() = %v, want nil", got)
	}

	// CategorizedError with non-nil Err preserves message and unwrapping.
	sentinel := errors.New("token expired")
	wrapped := Wrap(Auth, fmt.Errorf("request failed: %w", sentinel))
	if wrapped == nil {
		t.Fatal("Wrap returned nil for non-nil error")
	}
	if got := wrapped.Error(); got != "request failed: token expired" {
		t.Fatalf("wrapped.Error() = %q, want %q", got, "request failed: token expired")
	}
	if !errors.Is(wrapped, sentinel) {
		t.Fatal("errors.Is failed to match underlying sentinel error")
	}

	var catErr *CategorizedError
	if !errors.As(wrapped, &catErr) {
		t.Fatal("errors.As failed to extract *CategorizedError")
	}
	if catErr.Code != Auth {
		t.Fatalf("catErr.Code = %v, want Auth", catErr.Code)
	}
}
