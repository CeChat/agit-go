package redact

import (
	"strings"
	"sync"
	"testing"

	"github.com/CeChat/agit-go/internal/adapter"
	"github.com/CeChat/agit-go/internal/domain/secrets"
)

func TestRedactText_AllCategories(t *testing.T) {
	r := New(Options{
		RedactSecrets: true,
		RedactPaths:   true,
		RedactEmails:  true,
		RedactIPs:     true,
		HomeDir:       "/home/alice",
		CustomSecrets: []string{"my-internal-phrase"},
	})

	input := strings.Join([]string{
		"GitHub: ghp" + "_1234567890abcdefghijklmnopqrstuvwxyz",
		"Custom: my-internal-phrase",
		"Path: /home/alice/projects/agit-go/main.go",
		"OtherUser: /Users/bob/src/app.go",
		"Email: alice.smith@company.example.com",
		"PublicIP: 8.8.8.8 and again 8.8.8.8",
		"PrivateIP: 10.0.0.42 and loopback 127.0.0.1 and lan 192.168.1.1",
	}, "\n")

	got, count := r.RedactText(input)
	if count != 7 {
		t.Fatalf("redaction count = %d, want 7\noutput:\n%s", count, got)
	}

	checks := []string{
		"GitHub: [REDACTED:github_pat]",
		"Custom: [REDACTED:custom_secret]",
		"Path: ~/projects/agit-go/main.go",
		"OtherUser: ~/src/app.go",
		"Email: user@redacted.local",
		"PrivateIP: 10.0.0.42 and loopback 127.0.0.1 and lan 192.168.1.1",
	}
	for _, want := range checks {
		if !strings.Contains(got, want) {
			t.Errorf("expected output to contain %q\nfull output:\n%s", want, got)
		}
	}

	// Verify deterministic public IP redaction into 192.0.2.x.
	expectedIP := deterministicDocIP("8.8.8.8")
	if !strings.HasPrefix(expectedIP, "192.0.2.") {
		t.Fatalf("expected 192.0.2.x placeholder, got %q", expectedIP)
	}
	wantIPLine := "PublicIP: " + expectedIP + " and again " + expectedIP
	if !strings.Contains(got, wantIPLine) {
		t.Errorf("expected deterministic IP line %q\nfull output:\n%s", wantIPLine, got)
	}

	// Verify idempotency: running RedactText a second time changes nothing.
	got2, count2 := r.RedactText(got)
	if count2 != 0 || got2 != got {
		t.Errorf("redaction not idempotent: count2=%d\ngot1:\n%s\ngot2:\n%s", count2, got, got2)
	}
}

func TestRedactText_OptionsToggles(t *testing.T) {
	r := New(Options{
		RedactSecrets: true,
		RedactPaths:   false,
		RedactEmails:  false,
		RedactIPs:     false,
		HomeDir:       "/home/alice",
	})

	input := "AKIA" + "IOSFODNN7EXAMPLE /home/alice/file.txt alice@example.com 1.1.1.1"
	got, count := r.RedactText(input)
	if count != 1 {
		t.Fatalf("count = %d, want 1 (output: %q)", count, got)
	}
	want := "[REDACTED:aws_access_key] /home/alice/file.txt alice@example.com 1.1.1.1"
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestRedactText_PathBoundaryAndVersionNumbers(t *testing.T) {
	r := New(Options{
		RedactPaths: true,
		RedactIPs:   true,
		HomeDir:     "/opt/workspace",
	})

	input := "dir=/opt/workspace/app sibling=/opt/workspace2/app version=1.2.3.4.5"
	got, count := r.RedactText(input)
	if count != 1 {
		t.Fatalf("count = %d, want 1 (output: %q)", count, got)
	}
	want := "dir=~/app sibling=/opt/workspace2/app version=1.2.3.4.5"
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestRedactSession_DeepCopyAndCounts(t *testing.T) {
	lineNum := 42
	orig := &adapter.Session{
		ID:      "sess-42",
		Runtime: "omp",
		Title:   "Fix login for alice@example.com",
		Cwd:     "/home/alice/work/agit-go",
		Events: []adapter.Event{
			{
				Kind:  adapter.EventUserPrompt,
				Text:  "My key is sk-" + "ant-api03-AbCdEfGhIjKlMnOpQrStUvWxYz0123456789 on 8.8.4.4",
				Paths: []string{"/home/alice/work/agit-go/config.go"},
				Line:  &lineNum,
			},
		},
	}

	r := New(Options{
		RedactSecrets: true,
		RedactPaths:   true,
		RedactEmails:  true,
		RedactIPs:     true,
		HomeDir:       "/home/alice",
	})

	redacted, count := r.RedactSession(orig)
	if count != 5 {
		t.Fatalf("count = %d, want 5", count)
	}

	// Ensure original session was NOT mutated.
	if orig.Title != "Fix login for alice@example.com" {
		t.Errorf("original Title mutated: %q", orig.Title)
	}
	if orig.Cwd != "/home/alice/work/agit-go" {
		t.Errorf("original Cwd mutated: %q", orig.Cwd)
	}
	if !strings.Contains(orig.Events[0].Text, "sk-"+"ant-api03-") {
		t.Errorf("original Event.Text mutated: %q", orig.Events[0].Text)
	}
	if orig.Events[0].Paths[0] != "/home/alice/work/agit-go/config.go" {
		t.Errorf("original Event.Paths mutated: %v", orig.Events[0].Paths)
	}

	// Verify redacted session contents.
	if redacted.Title != "Fix login for user@redacted.local" {
		t.Errorf("redacted Title = %q", redacted.Title)
	}
	if redacted.Cwd != "~/work/agit-go" {
		t.Errorf("redacted Cwd = %q", redacted.Cwd)
	}
	if !strings.Contains(redacted.Events[0].Text, "[REDACTED:anthropic_api_key]") {
		t.Errorf("redacted Event.Text missing secret placeholder: %q", redacted.Events[0].Text)
	}
	if strings.Contains(redacted.Events[0].Text, "8.8.4.4") {
		t.Errorf("redacted Event.Text still contains public IP: %q", redacted.Events[0].Text)
	}
	if redacted.Events[0].Paths[0] != "~/work/agit-go/config.go" {
		t.Errorf("redacted Path = %q", redacted.Events[0].Paths[0])
	}
	if redacted.Events[0].Line == nil || *redacted.Events[0].Line != 42 || redacted.Events[0].Line == orig.Events[0].Line {
		t.Errorf("expected deep-copied Line pointer with value 42")
	}

	if s, n := r.RedactSession(nil); s != nil || n != 0 {
		t.Errorf("expected (nil, 0) for nil session, got (%v, %d)", s, n)
	}
}

func TestRedactorConcurrentSafety(t *testing.T) {
	r := New(Options{
		RedactSecrets: true,
		RedactPaths:   true,
		RedactEmails:  true,
		RedactIPs:     true,
		HomeDir:       "/home/alice",
	})
	input := "ghp" + "_1234567890abcdefghijklmnopqrstuvwxyz /home/alice/a.go a@b.com 9.9.9.9"
	want, wantN := r.RedactText(input)

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				got, n := r.RedactText(input)
				if got != want || n != wantN {
					t.Errorf("concurrent mismatch: got (%q, %d), want (%q, %d)", got, n, want, wantN)
				}
			}
		}()
	}
	wg.Wait()
}

func TestRedactText_FullAndTruncatedPEM(t *testing.T) {
	r := New(Options{RedactSecrets: true})
	sc := secrets.Default()

	fullPEM := strings.Join([]string{
		"Header line",
		"-----BEGIN RSA PRIVATE KEY-----",
		"MIIEowIBAAKCAQEAn9k3x8AbCdEfGhIjKlMnOpQrStUvWxYz",
		"0123456789+/ABCDEFGHIJKLMNOPQRST==",
		"-----END RSA PRIVATE KEY-----",
		"Footer line",
	}, "\n")

	got, count := r.RedactText(fullPEM)
	if count != 1 {
		t.Fatalf("full PEM redaction count = %d, want 1\noutput:\n%s", count, got)
	}
	wantFull := "Header line\n[REDACTED:private_key_pem]\nFooter line"
	if got != wantFull {
		t.Fatalf("full PEM redacted = %q, want %q", got, wantFull)
	}
	if rescan := sc.ScanText(got); len(rescan) != 0 {
		t.Fatalf("redacted full PEM still has findings: %+v", rescan)
	}

	truncPEM := strings.Join([]string{
		"Before",
		"-----BEGIN OPENSSH PRIVATE KEY-----",
		"b3BlbnNzaC1rZXktdjEAAAAABG5vbmUAAAAEbm9uZQAAAAAAAAAB",
		"AAAAMwAAAAtzc2gtZWQyNTUxOQAAACB1234567890abcdef==",
		"After prose line",
	}, "\n")

	gotTrunc, countTrunc := r.RedactText(truncPEM)
	if countTrunc != 1 {
		t.Fatalf("truncated PEM redaction count = %d, want 1\noutput:\n%s", countTrunc, gotTrunc)
	}
	wantTrunc := "Before\n[REDACTED:private_key_pem]\nAfter prose line"
	if gotTrunc != wantTrunc {
		t.Fatalf("truncated PEM redacted = %q, want %q", gotTrunc, wantTrunc)
	}
	if rescan := sc.ScanText(gotTrunc); len(rescan) != 0 {
		t.Fatalf("redacted truncated PEM still has findings: %+v", rescan)
	}
}
