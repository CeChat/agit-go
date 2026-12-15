package secrets

import "testing"

func FuzzScanText(f *testing.F) {
	// Seeds covering URLs, base64, JSON, UTF-8/CJK, and concatenated dummy tokens
	// (no contiguous secret literals).
	seeds := []string{
		"",
		"plain benign log output with no secrets",
		"https://example.com/api/v1/items?page=2&limit=50",
		"postgres://admin:" + "Sup3rS3cr3tP4ssw0rd!" + "@db.internal:5432/prod",
		"payload=YWJjZGVmZ2hpamtsbW5vcHFyc3R1dnd4eXoxMjM0NTY3ODkw",
		`{"service":"agit","api_key":"` + "x9K2mP7qR4tV8wZ1aB3cD5eF7gH9" + `","nested":{"enabled":true}}`,
		"日本語テスト 密码 = \"" + "kL9mN2pQ5rS8tU1vW4xY7zA0bC3d" + "\" 🔐",
		"token=" + "ghp" + "_1234567890abcdefghijklmnopqrstuvwxyz",
		"AWS_ACCESS_KEY_ID=" + "AKIA" + "IOSFODNN7EXAMPLE",
		"OPENAI_API_KEY=" + "sk-" + "proj-AbCdEfGhIjKlMnOpQrStUvWxYz0123456789",
		"-----BEGIN " + "RSA PRIVATE KEY-----\nMIIEowIBAAKCAQEA\n-----END " + "RSA PRIVATE KEY-----",
		"token=" + "ghp" + "_1234567890abcdefghijklmnopqrstuvwxyz // " + InlineAllowPragma,
		"line1\r\nline2\nsecret_token=" + "a1B2c3D4e5F6g7H8i9J0k1L2m3N4" + "\nline4",
	}
	for _, s := range seeds {
		f.Add(s)
	}

	scanner := Default()

	f.Fuzz(func(t *testing.T, text string) {
		findings := scanner.ScanText(text)
		for i, finding := range findings {
			if finding.Start < 0 || finding.Start > finding.End || finding.End > len(text) {
				t.Fatalf("finding[%d] span out of bounds: start=%d end=%d len=%d (rule=%s)",
					i, finding.Start, finding.End, len(text), finding.RuleID)
			}
			if got := text[finding.Start:finding.End]; finding.Match != got {
				t.Fatalf("finding[%d] match mismatch: Match=%q text[Start:End]=%q", i, finding.Match, got)
			}
			if finding.Line < 1 {
				t.Fatalf("finding[%d] invalid line number: %d", i, finding.Line)
			}
			if i > 0 && findings[i-1].End > finding.Start {
				t.Fatalf("overlapping or unsorted findings: prev=%+v curr=%+v", findings[i-1], finding)
			}
		}
	})
}
