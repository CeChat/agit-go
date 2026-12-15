package secrets

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/CeChat/agit-go/internal/adapter"
)

func TestScanText_BuiltinRules(t *testing.T) {
	scanner := Default()

	tests := []struct {
		name       string
		input      string
		wantRuleID string
		wantSev    Severity
	}{
		{
			name:       "GitHub classic PAT (ghp" + "_)",
			input:      "token=ghp" + "_1234567890abcdefghijklmnopqrstuvwxyz",
			wantRuleID: "github_pat",
			wantSev:    SeverityCritical,
		},
		{
			name:       "GitHub fine-grained PAT (github_" + "pat_)",
			input:      "GITHUB_TOKEN=github_" + "pat_11AAAAAA0123456789ABCD_abcdefghijklmnopqrstuvwxyz0123456789",
			wantRuleID: "github_pat",
			wantSev:    SeverityCritical,
		},
		{
			name:       "GitHub OAuth token (gho" + "_)",
			input:      "gho" + "_ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789",
			wantRuleID: "github_pat",
			wantSev:    SeverityCritical,
		},
		{
			name:       "GitHub server token (ghs" + "_)",
			input:      "ghs" + "_0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ",
			wantRuleID: "github_pat",
			wantSev:    SeverityCritical,
		},
		{
			name:       "AWS Access Key",
			input:      "AWS_ACCESS_KEY_ID=AKIA" + "IOSFODNN7EXAMPLE",
			wantRuleID: "aws_access_key",
			wantSev:    SeverityCritical,
		},
		{
			name:       "AWS Secret Key",
			input:      `aws_secret_access_key = "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"`,
			wantRuleID: "aws_secret_key",
			wantSev:    SeverityCritical,
		},
		{
			name:       "OpenAI API Key",
			input:      "OPENAI_API_KEY=sk-proj-AbCdEfGhIjKlMnOpQrStUvWxYz0123456789",
			wantRuleID: "openai_api_key",
			wantSev:    SeverityCritical,
		},
		{
			name:       "Anthropic API Key",
			input:      "ANTHROPIC_API_KEY=sk-" + "ant-api03-AbCdEfGhIjKlMnOpQrStUvWxYz0123456789",
			wantRuleID: "anthropic_api_key",
			wantSev:    SeverityCritical,
		},
		{
			name:       "Google API Key",
			input:      "GOOGLE_API_KEY=AI" + "zaSyDaGmWKa4JsXZ-HjGw7ISLn_3namBGewQe",
			wantRuleID: "google_api_key",
			wantSev:    SeverityHigh,
		},
		{
			name:       "Stripe live secret key",
			input:      "STRIPE_KEY=sk_" + "live_51H7xYzAbCdEfGhIjKlMnOpQrStUvWxYz012345",
			wantRuleID: "stripe_key",
			wantSev:    SeverityCritical,
		},
		{
			name:       "Stripe live restricted key",
			input:      "STRIPE_RK=rk_" + "live_51H7xYzAbCdEfGhIjKlMnOpQrStUvWxYz012345",
			wantRuleID: "stripe_key",
			wantSev:    SeverityCritical,
		},
		{
			name:       "Slack bot token",
			input:      "SLACK_TOKEN=xox" + "b-123456789012-1234567890123-AbCdEfGhIjKlMnOpQrStUvWx",
			wantRuleID: "slack_token",
			wantSev:    SeverityCritical,
		},
		{
			name:       "Slack app token",
			input:      "xox" + "a-2-1234567890-abcdef123456",
			wantRuleID: "slack_token",
			wantSev:    SeverityCritical,
		},
		{
			name:       "PEM Private Key header",
			input:      "-----BEGIN RSA PRIVATE KEY-----\nMIIEowIBAAKCAQEA...",
			wantRuleID: "private_key_pem",
			wantSev:    SeverityCritical,
		},
		{
			name:       "OpenSSH Private Key header",
			input:      "-----BEGIN OPENSSH PRIVATE KEY-----\nb3BlbnNzaC1rZXktdjE...",
			wantRuleID: "private_key_pem",
			wantSev:    SeverityCritical,
		},
		{
			name:       "JWT token",
			input:      "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJzdWIiOiIxMjM0NTY3ODkwIiwibmFtZSI6IkFsaWNlIn0.SflKxwRJSMeKKF2QT4fwpMeJf36POk6yJV_adQssw5c",
			wantRuleID: "jwt_token",
			wantSev:    SeverityHigh,
		},
		{
			name:       "Authorization Bearer header",
			input:      "Authorization: Bearer mF_9.B5f-4.1JqM9xYzAbCdEf",
			wantRuleID: "auth_header",
			wantSev:    SeverityHigh,
		},
		{
			name:       "Authorization Basic header",
			input:      "Authorization: Basic dXNlcjpzZWNyZXRwYXNzd29yZA==",
			wantRuleID: "auth_header",
			wantSev:    SeverityHigh,
		},
		{
			name:       "Postgres connection string",
			input:      "DATABASE_URL=postgres://admin:S3cr3tP4ss!@db.internal.example:5432/prod",
			wantRuleID: "database_url",
			wantSev:    SeverityCritical,
		},
		{
			name:       "MySQL connection string",
			input:      "mysql://root:myP@ss123@10.0.0.5:3306/app",
			wantRuleID: "database_url",
			wantSev:    SeverityCritical,
		},
		{
			name:       "MongoDB SRV connection string",
			input:      "mongodb+srv://appuser:sup3rS3cr3t@cluster0.example.net/mydb",
			wantRuleID: "database_url",
			wantSev:    SeverityCritical,
		},
		{
			name:       "Redis connection string",
			input:      "redis://default:r3d1sP4ssw0rd@cache.internal:6379/0",
			wantRuleID: "database_url",
			wantSev:    SeverityCritical,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			findings := scanner.ScanText(tc.input)
			if len(findings) == 0 {
				t.Fatalf("expected finding %q, got none for input %q", tc.wantRuleID, tc.input)
			}
			var matched *Finding
			for i := range findings {
				if findings[i].RuleID == tc.wantRuleID {
					matched = &findings[i]
					break
				}
			}
			if matched == nil {
				t.Fatalf("expected rule %q, got %+v", tc.wantRuleID, findings)
			}
			if matched.Severity != tc.wantSev {
				t.Errorf("severity = %q, want %q", matched.Severity, tc.wantSev)
			}
			if tc.input[matched.Start:matched.End] != matched.Match {
				t.Errorf("span mismatch: input[%d:%d]=%q != Match=%q",
					matched.Start, matched.End, tc.input[matched.Start:matched.End], matched.Match)
			}
			if matched.Line != 1 {
				t.Errorf("line = %d, want 1", matched.Line)
			}
			if matched.Masked == "" || matched.Masked == matched.Match {
				t.Errorf("expected masked preview distinct from raw secret, got %q", matched.Masked)
			}
		})
	}
}

func TestScanText_ShannonEntropy(t *testing.T) {
	scanner := Default()

	input := strings.Join([]string{
		`api_key = "k9X#mP2qL8vR4nT7wZ1bC5fJ3hD6yG0s"`,
		`secret: "9aF3kL8mQ2wX7zP4nB6vC1dR5tY0uH8j"`,
		`token=Z7xQ4mN9pL2kV8bC3fR6wT1yH5jD0sA2`,
	}, "\n")

	findings := scanner.ScanText(input)
	if len(findings) != 3 {
		t.Fatalf("expected 3 entropy findings, got %d: %+v", len(findings), findings)
	}
	for i, f := range findings {
		if f.RuleID != "high_entropy_secret" {
			t.Errorf("finding[%d].RuleID = %q, want high_entropy_secret", i, f.RuleID)
		}
		if f.Line != i+1 {
			t.Errorf("finding[%d].Line = %d, want %d", i, f.Line, i+1)
		}
		if f.Entropy < DefaultEntropyThreshold {
			t.Errorf("finding[%d].Entropy = %.2f, want >= %.2f", i, f.Entropy, DefaultEntropyThreshold)
		}
	}
}

func TestScanText_FalsePositives(t *testing.T) {
	scanner := Default()

	cleanInputs := []string{
		"Just regular prose about Go programming and git commits.",
		`api_key = "your_api_key_placeholder_here"`,
		`secret = "example_dummy_value_12345678"`,
		`token = "550e8400-e29b-41d4-a716-446655440000"`, // UUID
		`api_key = "aaaaaaaaaaaaaaaaaaaaaaaa"`,           // low entropy
		`token = "https://example.com/oauth/callback/path"`,
		`secret = "/usr/local/share/certs/bundle.pem"`,
		"postgres://localhost:5432/mydb", // no password
		"Authorization: Bearer short",    // too short
	}

	for _, text := range cleanInputs {
		if findings := scanner.ScanText(text); len(findings) > 0 {
			t.Errorf("unexpected false positive for %q: %+v", text, findings)
		}
	}
}

func TestScanText_CustomLiteralsAndAllowlist(t *testing.T) {
	scanner, err := New(Options{
		CustomSecrets:  []string{"project-apollo-42", "my-dog-name"},
		Allowlist:      []string{"AKIA" + "IOSFODNN7EXAMPLE"},
		IgnorePatterns: []string{`^ghp_0000`},
	})
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}

	text := strings.Join([]string{
		"codename is project-apollo-42 and pet is my-dog-name",
		"allowed aws: AKIA" + "IOSFODNN7EXAMPLE",
		"ignored pat: ghp" + "_000000000000000000000000000000000000",
		"pragma line: eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.SflKxwRJSMeKKF2QT4fwpMeJf36POk6yJV_adQssw5c // agit:allow-secret",
		"real pat: ghp" + "_9876543210zyxwvutsrqponmlkjihgfedcba",
	}, "\n")

	findings := scanner.ScanText(text)
	if len(findings) != 3 {
		t.Fatalf("expected 3 findings (2 custom + 1 real pat), got %d: %+v", len(findings), findings)
	}
	if findings[0].RuleID != "custom_secret" || findings[0].Match != "project-apollo-42" {
		t.Errorf("finding[0] = %+v", findings[0])
	}
	if findings[1].RuleID != "custom_secret" || findings[1].Match != "my-dog-name" {
		t.Errorf("finding[1] = %+v", findings[1])
	}
	if findings[2].RuleID != "github_pat" || findings[2].Line != 5 {
		t.Errorf("finding[2] = %+v", findings[2])
	}
}

func TestFindingJSONOmitsRawMatch(t *testing.T) {
	rawSecret := "ghp" + "_1234567890abcdefghijklmnopqrstuvwxyz"
	findings := Default().ScanText(rawSecret)
	if len(findings) != 1 {
		t.Fatalf("expected 1 finding, got %d", len(findings))
	}
	data, err := json.Marshal(findings[0])
	if err != nil {
		t.Fatalf("json.Marshal error: %v", err)
	}
	if strings.Contains(string(data), rawSecret) {
		t.Fatalf("JSON output leaked raw secret: %s", string(data))
	}
}

func TestScanSession(t *testing.T) {
	sess := &adapter.Session{
		ID:      "sess-1",
		Runtime: "omp",
		Title:   "Debug AKIA" + "IOSFODNN7EXAMPLE",
		Cwd:     "/home/alice/repo",
		Events: []adapter.Event{
			{
				Kind: adapter.EventUserPrompt,
				Text: "Connect using postgres://admin:Sup3rS3cr3t@db.local:5432/app",
			},
			{
				Kind:  adapter.EventToolResult,
				Text:  "Token: xox" + "b-123456789012-1234567890123-AbCdEfGhIjKlMnOpQrStUvWx",
				Paths: []string{"/home/alice/.env"},
			},
		},
	}

	findings := Default().ScanSession(sess)
	if len(findings) != 3 {
		t.Fatalf("expected 3 session findings, got %d: %+v", len(findings), findings)
	}

	if got := Default().ScanSession(nil); got != nil {
		t.Errorf("expected nil for nil session, got %+v", got)
	}
}

func TestScannerConcurrentSafety(t *testing.T) {
	scanner, err := New(Options{CustomSecrets: []string{"secret-needle-123"}})
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}
	input := "token=ghp" + "_1234567890abcdefghijklmnopqrstuvwxyz secret-needle-123"
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				got := scanner.ScanText(input)
				if len(got) != 2 {
					t.Errorf("expected 2 findings, got %d", len(got))
				}
			}
		}()
	}
	wg.Wait()
}

func TestScanText_InlineAllowPragmaHardening(t *testing.T) {
	scanner, err := New(Options{
		CustomSecrets: []string{"vault-secret-token-42"},
	})
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}

	// Custom secret and SeverityCritical findings must NOT be suppressed by agit:allow-secret.
	unsuppressible := []struct {
		name       string
		line       string
		wantRuleID string
	}{
		{
			name:       "custom_secret",
			line:       "token = vault-secret-token-42 // agit:allow-secret",
			wantRuleID: "custom_secret",
		},
		{
			name:       "github_pat critical",
			line:       "tok = ghp" + "_1234567890abcdefghijklmnopqrstuvwxyz // agit:allow-secret",
			wantRuleID: "github_pat",
		},
		{
			name:       "aws_access_key critical",
			line:       "key = AKIA" + "IOSFODNN7EXAMPLE // agit:allow-secret",
			wantRuleID: "aws_access_key",
		},
		{
			name:       "private_key_pem critical",
			line:       "-----BEGIN PRIVATE KEY----- // agit:allow-secret",
			wantRuleID: "private_key_pem",
		},
	}
	for _, tc := range unsuppressible {
		t.Run(tc.name, func(t *testing.T) {
			findings := scanner.ScanText(tc.line)
			if len(findings) == 0 || findings[0].RuleID != tc.wantRuleID {
				t.Fatalf("expected finding %q despite pragma, got %+v", tc.wantRuleID, findings)
			}
		})
	}

	// Non-critical, non-custom findings can still be suppressed by inline pragma.
	allowed := []string{
		"jwt = eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.SflKxwRJSMeKKF2QT4fwpMeJf36POk6yJV_adQssw5c // agit:allow-secret",
		`api_key = "k9X#mP2qL8vR4nT7wZ1bC5fJ3hD6yG0s" // agit:allow-secret`,
	}
	for _, line := range allowed {
		if findings := scanner.ScanText(line); len(findings) != 0 {
			t.Errorf("expected pragma to suppress non-critical finding on %q, got %+v", line, findings)
		}
	}
}

func TestScanText_PEMPrivateKeyFullAndTruncated(t *testing.T) {
	scanner := Default()

	fullPEM := "before\n-----BEGIN RSA PRIVATE KEY-----\nMIIEowIBAAKCAQEAn9k3x8AbCdEfGhIjKlMnOpQrStUvWxYz\n0123456789+/ABCDEFGHIJKLMNOPQRST==\n-----END RSA PRIVATE KEY-----\nafter"
	findings := scanner.ScanText(fullPEM)
	if len(findings) != 1 {
		t.Fatalf("expected 1 finding for full PEM, got %d: %+v", len(findings), findings)
	}
	if !strings.HasPrefix(findings[0].Match, "-----BEGIN RSA PRIVATE KEY-----") ||
		!strings.HasSuffix(findings[0].Match, "-----END RSA PRIVATE KEY-----") {
		t.Fatalf("full PEM match did not span entire block: %q", findings[0].Match)
	}

	truncPEM := "before\n-----BEGIN EC PRIVATE KEY-----\nMHcCAQEEIP0123456789abcdefghijklmnopqrstuvwxyzAB\nCDEFGHIJKLMNOPQRSTUVWXYZ0123456789==\nNormal trailing prose here."
	truncFindings := scanner.ScanText(truncPEM)
	if len(truncFindings) != 1 {
		t.Fatalf("expected 1 finding for truncated PEM, got %d: %+v", len(truncFindings), truncFindings)
	}
	if !strings.Contains(truncFindings[0].Match, "MHcCAQEEIP0123456789") ||
		!strings.Contains(truncFindings[0].Match, "CDEFGHIJKLMNOPQRSTUVWXYZ0123456789==") {
		t.Fatalf("truncated PEM match missed base64 body lines: %q", truncFindings[0].Match)
	}
	if strings.Contains(truncFindings[0].Match, "Normal trailing prose") {
		t.Fatalf("truncated PEM match consumed trailing prose: %q", truncFindings[0].Match)
	}
}
