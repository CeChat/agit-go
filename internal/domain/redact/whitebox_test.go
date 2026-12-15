package redact

import (
	"strings"
	"testing"

	"github.com/CeChat/agit-go/internal/adapter"
)

func TestDefaultOptionsAndDefaultRedactor(t *testing.T) {
	t.Setenv("HOME", "/home/testuser")
	opts := DefaultOptions()
	if !opts.RedactSecrets || !opts.RedactPaths || !opts.RedactEmails || !opts.RedactIPs || opts.HomeDir != "/home/testuser" {
		t.Fatalf("unexpected DefaultOptions: %+v", opts)
	}

	// Empty HOME falls back to os.UserHomeDir.
	t.Setenv("HOME", "")
	_ = DefaultOptions()

	r := Default()
	if r == nil {
		t.Fatal("Default() returned nil")
	}

	// Empty text returns "", 0.
	if out, n := r.RedactText(""); out != "" || n != 0 {
		t.Fatalf("RedactText('') = (%q, %d)", out, n)
	}

	// Windows C:\Users\... path redaction.
	winText := `Error reading C:\Users\Alice.Dev\Projects\app\main.go and D:\Users\bob\file.txt`
	got, n := r.RedactText(winText)
	if n < 2 || strings.Contains(got, "Alice.Dev") || strings.Contains(got, "bob") {
		t.Fatalf("Windows path redaction failed: n=%d out=%q", n, got)
	}
	if !strings.Contains(got, `~\Projects\app\main.go`) {
		t.Fatalf("expected ~ replacement for Windows home, got %q", got)
	}

	// Nil session returns nil, 0; session with Line pointer deep-copies Line.
	if s, n := r.RedactSession(nil); s != nil || n != 0 {
		t.Fatalf("RedactSession(nil) = (%v, %d)", s, n)
	}
	lineNo := 42
	sess := &adapter.Session{
		ID:    "s1",
		Title: "Email alice@example.com",
		Events: []adapter.Event{
			{Kind: adapter.EventUserPrompt, Text: `C:\Users\alice\repo`, Line: &lineNo},
		},
	}
	redSess, count := r.RedactSession(sess)
	if count < 2 || redSess.Events[0].Line == nil || *redSess.Events[0].Line != 42 || redSess.Events[0].Line == sess.Events[0].Line {
		t.Fatalf("unexpected RedactSession result: count=%d sess=%+v", count, redSess)
	}
}
