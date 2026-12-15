package text

import (
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTokenizeUnicode(t *testing.T) {
	got := Tokenize("Hello, 世界! Go1.27 café—résumé")
	want := []string{"hello", "世", "界", "go1", "27", "café", "résumé"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Tokenize() = %#v, want %#v", got, want)
	}
}

func TestNormalizeAndTruncate(t *testing.T) {
	if got := Normalize("  Hello\t\n  WORLD  "); got != "hello world" {
		t.Fatalf("Normalize() = %q, want %q", got, "hello world")
	}

	trunc := TruncateRunes("你好世界测试字符串", 5)
	if !utf8.ValidString(trunc) {
		t.Fatalf("TruncateRunes produced invalid UTF-8: %q", trunc)
	}
	if utf8.RuneCountInString(trunc) != 5 || !strings.HasSuffix(trunc, "…") {
		t.Fatalf("TruncateRunes = %q (runes=%d), want 5 runes ending in ellipsis", trunc, utf8.RuneCountInString(trunc))
	}
}

func TestExtractSnippetUnicode(t *testing.T) {
	body := "这是一个非常长的中文段落，用来测试搜索摘要提取器是否能正确定位关键词 AgentGit 并保持有效的 UTF-8 编码，同时不会截断任何多字节字符。"
	snip := ExtractSnippet(body, []string{"agentgit"}, 28)
	if !utf8.ValidString(snip) {
		t.Fatalf("ExtractSnippet produced invalid UTF-8: %q", snip)
	}
	if !strings.Contains(strings.ToLower(snip), "agentgit") {
		t.Fatalf("snippet %q does not contain matched term", snip)
	}
	if utf8.RuneCountInString(snip) > 28 {
		t.Fatalf("snippet rune count = %d, want <= 28 (%q)", utf8.RuneCountInString(snip), snip)
	}

	// Fallback when no term matches.
	fallback := ExtractSnippet(body, []string{"nonexistent"}, 15)
	if utf8.RuneCountInString(fallback) > 15 || !strings.HasSuffix(fallback, "…") {
		t.Fatalf("fallback snippet = %q, want <= 15 runes with trailing ellipsis", fallback)
	}
}

func TestExtractSnippet_UnicodeCaseFoldingNoPanic(t *testing.T) {
	// '\u0130' (İ) expands to 2 runes under strings.ToLower, which previously caused
	// out-of-bounds panics when indexing into []rune(clean).
	body := strings.Repeat("\u0130", 40) + " targetword"
	got := ExtractSnippet(body, []string{"TARGETWORD"}, 15)
	if !strings.Contains(got, "targetword") {
		t.Fatalf("ExtractSnippet(Turkish I) = %q, expected to contain targetword", got)
	}
}
