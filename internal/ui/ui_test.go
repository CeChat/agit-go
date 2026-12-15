package ui

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/CeChat/agit-go/internal/adapter"
	"github.com/CeChat/agit-go/internal/exitcode"
)

func TestThemeEnvAndStyling(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	if ColorEnabled(nil) {
		t.Fatal("ColorEnabled(nil) should be false")
	}
	theme := NewTheme(nil)
	if theme.Color {
		t.Fatal("theme.Color should be false when NO_COLOR is set")
	}
	if DefaultTheme() == nil {
		t.Fatal("DefaultTheme() returned nil")
	}

	t.Setenv("AGIT_QUIET", "1")
	if !QuietEnabled() {
		t.Fatal("QuietEnabled should be true when AGIT_QUIET=1")
	}
	t.Setenv("AGIT_QUIET", "0")
	if QuietEnabled() {
		t.Fatal("QuietEnabled should be false when AGIT_QUIET=0")
	}
	t.Setenv("AGIT_QUIET", "false")
	if QuietEnabled() {
		t.Fatal("QuietEnabled should be false when AGIT_QUIET=false")
	}

	t.Setenv("LC_ALL", "en_US.UTF-8")
	if !UnicodeOK() {
		t.Fatal("UnicodeOK should be true for en_US.UTF-8")
	}
	t.Setenv("LC_ALL", "C")
	t.Setenv("LC_CTYPE", "C")
	t.Setenv("LANG", "C")
	if UnicodeOK() {
		t.Fatal("UnicodeOK should be false for C locale")
	}

	// Verify all colored vs plain styling helpers (OK, Transient, Selected, Tool, Dim, Bold, Warn, Err, Accent).
	ct := ColorTheme()
	pt := PlainTheme()
	for _, pair := range []struct {
		name string
		got  string
	}{
		{"Accent", ct.Accent("hi")},
		{"Dim", ct.Dim("hi")},
		{"Bold", ct.Bold("hi")},
		{"OK", ct.OK("hi")},
		{"Warn", ct.Warn("hi")},
		{"Err", ct.Err("hi")},
		{"Tool", ct.Tool("hi")},
		{"Transient", ct.Transient("hi")},
		{"Selected", ct.Selected("hi")},
	} {
		if !strings.Contains(pair.got, "\x1b[") {
			t.Errorf("ColorTheme.%s should emit ANSI sequence, got %q", pair.name, pair.got)
		}
		if StripANSI(pair.got) != "hi" {
			t.Errorf("StripANSI(%s) = %q, want hi", pair.name, StripANSI(pair.got))
		}
	}
	if pt.Accent("hi") != "hi" || pt.OK("hi") != "hi" || pt.Transient("hi") != "hi" || pt.Selected("hi") != "hi" {
		t.Fatal("PlainTheme helpers should not emit ANSI")
	}

	// Non-quiet Info / Warning / Hint output (both Unicode and ASCII).
	var nonQuiet bytes.Buffer
	pt.Info(&nonQuiet, "routine info")
	pt.Warning(&nonQuiet, "careful")
	pt.Hint(&nonQuiet, "next step")
	out := nonQuiet.String()
	if !strings.Contains(out, "routine info") || !strings.Contains(out, "note careful") || !strings.Contains(out, "→ next step") {
		t.Fatalf("unexpected non-quiet output: %q", out)
	}

	asciiTheme := &Theme{Unicode: false}
	var asciiBuf bytes.Buffer
	asciiTheme.Hint(&asciiBuf, "ascii step")
	if !strings.Contains(asciiBuf.String(), "-> ascii step") {
		t.Fatalf("expected ASCII arrow in Hint, got %q", asciiBuf.String())
	}

	// Verify Quiet suppresses Info/Warning/Hint but not Error
	qt := PlainTheme()
	qt.Quiet = true
	var buf bytes.Buffer
	qt.Info(&buf, "routine")
	qt.Warning(&buf, "heads up")
	qt.Hint(&buf, "try this")
	if buf.Len() != 0 {
		t.Fatalf("expected no output when Quiet=true, got %q", buf.String())
	}
	qt.Error(&buf, "boom")
	if !strings.Contains(buf.String(), "error boom") {
		t.Fatalf("expected error output even when Quiet=true, got %q", buf.String())
	}

	// Symbols non-empty for both sets
	for _, sym := range []Symbols{UnicodeSymbols(), ASCIISymbols()} {
		for _, s := range []string{sym.Active, sym.Idle, sym.Check, sym.Cross, sym.Node, sym.VLine, sym.Arrow, sym.Warn, sym.Rule} {
			if s == "" {
				t.Fatal("symbol must not be empty")
			}
		}
	}
}

func TestDisplayWidthAndCJK(t *testing.T) {
	tests := []struct {
		in   string
		want int
	}{
		{"hello", 5},
		{"路径", 4},
		{"日本語テスト", 12},
		{"한글", 4},
		{"a中b文", 6},
		{"\x1b[33mnever pushed\x1b[0m", 12},
		{"\x1b[1m路径\x1b[0m", 4},
		{"e\u0301", 1}, // e + combining acute accent
		{"\x00\x07\x7f", 0},
		{"", 0},
	}
	for _, tc := range tests {
		if got := DisplayWidth(tc.in); got != tc.want {
			t.Errorf("DisplayWidth(%q) = %d, want %d", tc.in, got, tc.want)
		}
	}

	// Wide rune ranges across isWideRune branches.
	wideRunes := []rune{
		0x1100,  // Hangul Jamo
		0x2329,  // Left-Pointing Angle Bracket
		0x2e80,  // CJK Radicals
		0x3042,  // Hiragana
		0x3400,  // CJK Ext A
		0x4e2d,  // CJK Unified
		0xa960,  // Hangul Jamo Ext-A
		0xac00,  // Hangul Syllable
		0xf900,  // CJK Compat Ideograph
		0xfe10,  // Vertical Forms
		0xfe30,  // CJK Compat Forms
		0xff01,  // Fullwidth
		0xffe0,  // Fullwidth Symbol
		0x1f600, // Emoji
		0x1f680, // Transport Emoji
		0x1f916, // Supplemental Pictograph
		0x20000, // CJK Ext B
	}
	for _, r := range wideRunes {
		if got := RuneWidth(r); got != 2 {
			t.Errorf("RuneWidth(%U) = %d, want 2", r, got)
		}
	}

	// TruncateWidth edge cases: 0, 1 (ASCII and wide rune), fitting string, and ellipsis.
	if got := TruncateWidth("hello", 0); got != "" {
		t.Fatalf("TruncateWidth(hello, 0) = %q, want empty", got)
	}
	if got := TruncateWidth("hello", 1); got != "h" {
		t.Fatalf("TruncateWidth(hello, 1) = %q, want h", got)
	}
	if got := TruncateWidth("中文", 1); got != "." {
		t.Fatalf("TruncateWidth(中文, 1) = %q, want .", got)
	}
	if got := TruncateWidth("hi", 10); got != "hi" {
		t.Fatalf("TruncateWidth(hi, 10) = %q, want hi", got)
	}

	trunc := TruncateWidth("这是一个很长的中文标题", 9)
	if DisplayWidth(trunc) > 9 {
		t.Fatalf("TruncateWidth exceeded maxWidth 9: got %q (width %d)", trunc, DisplayWidth(trunc))
	}
	if !strings.HasSuffix(trunc, "…") {
		t.Fatalf("expected ellipsis suffix, got %q", trunc)
	}
}

func TestTableBorderedAndPlain(t *testing.T) {
	ct := ColorTheme()
	tbl := NewTable("AGENT", "状态", "NOTE").
		SetTheme(ct).
		AddRow("alice/agent", ct.Warn("未推送"), "ok").
		AddRow("bob/api", "synced", "正常运行").
		AddRow("short") // ragged row

	out := tbl.Render()
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) < 5 {
		t.Fatalf("expected bordered table lines, got:\n%s", out)
	}
	firstW := DisplayWidth(lines[0])
	for i, line := range lines {
		if w := DisplayWidth(line); w != firstW {
			t.Errorf("line %d visible width %d != %d:\n%s", i, w, firstW, out)
		}
	}

	// SetBordered(true) on ASCII theme + RenderTo.
	asciiTheme := &Theme{Unicode: false, IsTTY: false}
	var asciiOut bytes.Buffer
	if err := NewTable("K", "V").
		SetTheme(asciiTheme).
		SetBordered(true).
		AddRow("a", "b").
		RenderTo(&asciiOut); err != nil {
		t.Fatalf("RenderTo failed: %v", err)
	}
	if !strings.Contains(asciiOut.String(), "+---+") || !strings.Contains(asciiOut.String(), "| a | b |") {
		t.Fatalf("expected ASCII box chars, got:\n%s", asciiOut.String())
	}

	// SetBordered(false) on ColorTheme forces plain TSV.
	tsv := NewTable("A", "B").SetTheme(ct).SetBordered(false).AddRow("1", "2").Render()
	if tsv != "A\tB\n1\t2\n" {
		t.Fatalf("expected forced plain TSV, got %q", tsv)
	}

	// Empty headers bordered table returns empty string; nil Theme falls back to PlainTheme.
	if got := NewTable().SetBordered(true).Render(); got != "" {
		t.Fatalf("expected empty string for empty bordered table, got %q", got)
	}
	if got := (&Table{Headers: []string{"X"}, Rows: [][]string{{"1"}}}).Render(); got != "X\n1\n" {
		t.Fatalf("expected nil-theme table to render plain, got %q", got)
	}

	// Plain TSV mode
	plainTbl := NewTable("AGENT", "SESSIONS").
		SetTheme(PlainTheme()).
		AddRow("frontend", "3").
		AddRow("api\textra", "1\n2").
		AddRow("onlyone")
	plainOut := plainTbl.Render()
	plainLines := strings.Split(strings.TrimRight(plainOut, "\n"), "\n")
	if plainLines[0] != "AGENT\tSESSIONS" {
		t.Fatalf("unexpected header: %q", plainLines[0])
	}
	for i, l := range plainLines {
		if cols := strings.Split(l, "\t"); len(cols) != 2 {
			t.Errorf("plain line %d has %d columns, want 2: %q", i, len(cols), l)
		}
	}

	// KeyValues aligns wide CJK keys (also test nil theme fallback).
	kv := KeyValues(nil, [][2]string{
		{"路径", "one"},
		{"id", "two"},
	})
	kvLines := strings.Split(strings.TrimRight(kv, "\n"), "\n")
	if len(kvLines) != 2 {
		t.Fatalf("expected 2 lines, got %d", len(kvLines))
	}
	idx0 := strings.Index(kvLines[0], "one")
	idx1 := strings.Index(kvLines[1], "two")
	if DisplayWidth(kvLines[0][:idx0]) != DisplayWidth(kvLines[1][:idx1]) {
		t.Fatalf("KeyValues columns misaligned:\n%s", kv)
	}
}

func TestRenderTranscriptAndExportMarkdown(t *testing.T) {
	// DefaultTranscriptOptions & nil session guards.
	defOpts := DefaultTranscriptOptions()
	if defOpts.Theme == nil || defOpts.MaxChars != 4000 || !defOpts.ShowHeader {
		t.Fatalf("unexpected DefaultTranscriptOptions: %+v", defOpts)
	}
	if got := ActivitySummary(nil); got != "" {
		t.Fatalf("ActivitySummary(nil) = %q, want empty", got)
	}
	var nilBuf bytes.Buffer
	if err := RenderTranscript(&nilBuf, nil, defOpts); err == nil {
		t.Fatal("expected error for RenderTranscript(nil)")
	}
	if got := ExportMarkdown(nil); got != "" {
		t.Fatalf("ExportMarkdown(nil) = %q, want empty", got)
	}

	// clipRunes edge cases.
	if got := clipRunes("abcdef", 0); got != "abcdef" {
		t.Fatalf("clipRunes(0) = %q", got)
	}
	if got := clipRunes("abc", 5); got != "abc" {
		t.Fatalf("clipRunes(5) = %q", got)
	}
	if got := clipRunes("中文测试", 1); got != "中" {
		t.Fatalf("clipRunes(1) = %q, want 中", got)
	}
	if got := clipRunes("中文测试", 3); got != "中文…" {
		t.Fatalf("clipRunes(3) = %q, want 中文…", got)
	}

	sess := &adapter.Session{
		ID:      "sess-12345678",
		Runtime: "omp",
		Cwd:     "/repo/agit-go",
		Title:   "Implement UI layer",
		Model:   "claude-sonnet",
		Events: []adapter.Event{
			{Kind: adapter.EventUserPrompt, Text: "Please build internal/ui", Timestamp: "2026-12-14T10:00:00Z"},
			{Kind: adapter.EventUserPrompt, Text: "   "}, // skipped empty prompt
			{Kind: adapter.EventToolUse, Tool: "bash"},
			{Kind: adapter.EventToolUse, Tool: ""}, // defaults to "tool"
			{Kind: adapter.EventToolResult, Text: "ok\nline2\nline3"},
			{Kind: adapter.EventToolResult, Text: "   "}, // empty tool output
			{Kind: adapter.EventFileEdit, Paths: []string{"internal/ui/theme.go"}},
			{Kind: adapter.EventFileEdit, Text: "fallback.go"},
			{Kind: adapter.EventUserInterjection, Text: "Make sure CJK works", Timestamp: "2026-12-14T10:01:00Z"},
			{Kind: adapter.EventAssistantReply, Text: "Done implementing UI.", Timestamp: "2026-12-14T10:02:00Z"},
			{Kind: adapter.EventCompactFiltered},
			{Kind: adapter.EventCompactSummary},
			{Kind: adapter.EventOther, Text: "internal hidden note"},
			{Kind: adapter.EventTurnEnd},
		},
	}

	// Plain pipe mode
	var plainBuf bytes.Buffer
	err := RenderTranscript(&plainBuf, sess, TranscriptOptions{
		Theme:          PlainTheme(),
		ShowHeader:     true,
		ShowTimestamps: true,
	})
	if err != nil {
		t.Fatalf("RenderTranscript plain failed: %v", err)
	}
	plain := plainBuf.String()
	if strings.Contains(plain, "\x1b[") {
		t.Fatalf("plain transcript must not contain ANSI escapes:\n%s", plain)
	}
	for _, want := range []string{
		"Implement UI layer",
		"you 2026-12-14T10:00:00Z",
		"Please build internal/ui",
		"call: bash",
		"call: tool",
		"output (14 chars) ok",
		"edit internal/ui/theme.go",
		"edit fallback.go",
		"you (mid-turn)",
		"Make sure CJK works",
		"agent",
		"Done implementing UI.",
		"context compaction (user input preserved verbatim)",
		"context compaction (earlier content summarized; see full transcript)",
	} {
		if !strings.Contains(plain, want) {
			t.Errorf("plain transcript missing %q:\n%s", want, plain)
		}
	}
	if strings.Contains(plain, "internal hidden note") {
		t.Errorf("EventOther must not be rendered:\n%s", plain)
	}

	// IncludeToolOutput: true renders full multiline tool output.
	var fullOutBuf bytes.Buffer
	if err := RenderTranscript(&fullOutBuf, sess, TranscriptOptions{
		Theme:             PlainTheme(),
		MaxChars:          100,
		IncludeToolOutput: true,
	}); err != nil {
		t.Fatalf("RenderTranscript IncludeToolOutput failed: %v", err)
	}
	if !strings.Contains(fullOutBuf.String(), "output:\n    ok\n    line2\n    line3") {
		t.Fatalf("expected full tool output lines, got:\n%s", fullOutBuf.String())
	}

	// Colored TTY mode
	var colorBuf bytes.Buffer
	err = RenderTranscript(&colorBuf, sess, TranscriptOptions{
		Theme:      ColorTheme(),
		ShowHeader: true,
	})
	if err != nil {
		t.Fatalf("RenderTranscript color failed: %v", err)
	}
	if !strings.Contains(colorBuf.String(), "\x1b[") {
		t.Fatal("colored transcript should contain ANSI escapes")
	}

	// Markdown export
	md := ExportMarkdown(sess)
	for _, want := range []string{
		"# Implement UI layer",
		"- **Session ID**: `sess-12345678`",
		"- **Runtime**: `omp`",
		"## User (2026-12-14T10:00:00Z)",
		"> **Tool call**: `bash`",
		"> **Tool call**: `tool`",
		"> **File edit**: `internal/ui/theme.go`",
		"> **File edit**: `fallback.go`",
		"## User (mid-turn) (2026-12-14T10:01:00Z)",
		"## Assistant (2026-12-14T10:02:00Z)",
		"*Context compaction (user input preserved verbatim)*",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("markdown export missing %q:\n%s", want, md)
		}
	}
	if strings.Contains(md, "internal hidden note") {
		t.Errorf("markdown export should skip EventOther:\n%s", md)
	}

	// ExportMarkdown with empty Title and ID uses default heading.
	if got := ExportMarkdown(&adapter.Session{}); !strings.HasPrefix(got, "# Session Transcript\n") {
		t.Fatalf("expected default markdown heading, got %q", got)
	}

	// Timeline rendering (including nil theme fallback).
	var tlBuf bytes.Buffer
	err = RenderTimeline(&tlBuf, []TimelineEntry{
		{ID: "abcdef123456", Runtime: "omp", When: "2m ago", Gist: "Fix CJK alignment", Activity: ActivitySummary(sess), Latest: true, Revisions: 2},
		{ID: "987654321000", Runtime: "codex", When: "1h ago", Repo: "/repo/agit-go"},
	}, nil)
	if err != nil {
		t.Fatalf("RenderTimeline failed: %v", err)
	}
	if !strings.Contains(tlBuf.String(), "2 kept older revisions") {
		t.Fatalf("timeline missing revisions warning:\n%s", tlBuf.String())
	}
}

func TestEmitJSON(t *testing.T) {
	var buf bytes.Buffer
	err := EmitJSON(&buf, "status", exitcode.Ok, map[string]any{"sessions": 3}, "")
	if err != nil {
		t.Fatalf("EmitJSON failed: %v", err)
	}
	var env JSONEnvelope
	if err := json.Unmarshal(buf.Bytes(), &env); err != nil {
		t.Fatalf("invalid JSON emitted: %v\n%s", err, buf.String())
	}
	if env.Schema != JSONSchemaName || env.SchemaVersion != JSONSchemaVersion {
		t.Fatalf("unexpected schema: %+v", env)
	}
	if !env.OK || env.ExitCode != 0 || env.Category != "ok" || env.Command != "status" {
		t.Fatalf("unexpected envelope fields: %+v", env)
	}

	buf.Reset()
	err = EmitJSON(&buf, "show", exitcode.Ref, nil, "session not found")
	if err != nil {
		t.Fatalf("EmitJSON error case failed: %v", err)
	}
	var errEnv JSONEnvelope
	if err := json.Unmarshal(buf.Bytes(), &errEnv); err != nil {
		t.Fatalf("invalid error JSON: %v", err)
	}
	if errEnv.OK || errEnv.ExitCode != exitcode.Ref.Int() || errEnv.Category != "ref" || errEnv.Error != "session not found" {
		t.Fatalf("unexpected error envelope: %+v", errEnv)
	}
}

func TestPromptHelpers(t *testing.T) {
	var out bytes.Buffer
	if !Confirm(strings.NewReader("y\n"), &out, "Continue?", false) {
		t.Fatal("expected true for 'y'")
	}
	if Confirm(strings.NewReader("n\n"), &out, "Continue?", true) {
		t.Fatal("expected false for 'n'")
	}
	if !Confirm(strings.NewReader("\n"), &out, "Continue?", true) {
		t.Fatal("expected defaultYes=true on empty line")
	}
	if Confirm(strings.NewReader(""), &out, "Continue?", false) {
		t.Fatal("expected defaultYes=false on EOF")
	}
	if !Confirm(strings.NewReader("maybe\nyes\n"), &out, "Continue?", false) {
		t.Fatal("expected retry then true for 'yes'")
	}
	// Invalid input followed immediately by EOF returns defaultYes.
	if !Confirm(strings.NewReader("invalid-no-newline"), &out, "Continue?", true) {
		t.Fatal("expected defaultYes=true on invalid input + EOF")
	}

	opts := []string{"omp", "claude-code", "codex"}
	idx, err := SelectOption(strings.NewReader("2\n"), &out, "Pick runtime:", opts, 0)
	if err != nil || idx != 1 {
		t.Fatalf("SelectOption(2) = (%d, %v), want (1, nil)", idx, err)
	}
	idx, err = SelectOption(strings.NewReader("\n"), &out, "Pick runtime:", opts, 2)
	if err != nil || idx != 2 {
		t.Fatalf("SelectOption(default) = (%d, %v), want (2, nil)", idx, err)
	}
	idx, err = SelectOption(strings.NewReader("codex\n"), &out, "Pick runtime:", opts, -1)
	if err != nil || idx != 2 {
		t.Fatalf("SelectOption(name) = (%d, %v), want (2, nil)", idx, err)
	}
	// Retry on empty line (no default) and invalid input, then succeed.
	idx, err = SelectOption(strings.NewReader("\n99\n1\n"), &out, "Pick runtime:", opts, -1)
	if err != nil || idx != 0 {
		t.Fatalf("SelectOption(retry) = (%d, %v), want (0, nil)", idx, err)
	}
	// EOF with no default returns error.
	if _, err := SelectOption(strings.NewReader(""), &out, "Pick runtime:", opts, -1); err == nil {
		t.Fatal("expected error on EOF with no default")
	}
	// Invalid input with immediate EOF returns error.
	if _, err := SelectOption(strings.NewReader("bogus"), &out, "Pick runtime:", opts, -1); err == nil {
		t.Fatal("expected error on invalid selection + EOF")
	}
	if _, err := SelectOption(strings.NewReader("1\n"), &out, "Empty:", nil, 0); err == nil {
		t.Fatal("expected error for empty options")
	}
}
