package omp

import (
	"math"
	"strings"
	"testing"
)

func FuzzOMPParse(f *testing.F) {
	// 1. Modern session with 256-byte title slot + session header + user/assistant turns.
	titleSlot := FormatTitleSlot("Refactor parser pipeline")
	modernSession := titleSlot + "\n" +
		`{"type":"session","id":"sess-modern-01","cwd":"/work/demo","timestamp":"2026-12-14T10:00:00Z"}` + "\n" +
		`{"type":"message","id":"m1","parentId":null,"timestamp":"2026-12-14T10:00:01Z","message":{"role":"user","content":"Hello OMP"}}` + "\n" +
		`{"type":"message","id":"m2","parentId":"m1","timestamp":"2026-12-14T10:00:02Z","message":{"role":"assistant","model":"claude-sonnet-4","content":[{"type":"thinking","thinking":"analyzing"},{"type":"text","text":"Hi there!"}]}}` + "\n"
	f.Add([]byte(modernSession))

	// 2. CJK title slot and multilingual content.
	cjkSlot := FormatTitleSlot("日本語と中文のセッションタイトル 🚀")
	cjkSession := cjkSlot + "\n" +
		`{"type":"session","id":"sess-cjk-02","cwd":"/work/日本語"}` + "\n" +
		`{"type":"message","id":"c1","message":{"role":"user","content":[{"type":"text","text":"こんにちは世界"},{"type":"text","text":"你好，世界"}]}}` + "\n"
	f.Add([]byte(cjkSession))

	// 3. Tree branching with explicit leaf pointer and sibling branches.
	branchingSession := strings.Join([]string{
		`{"type":"session","id":"sess-tree-03","cwd":"/work/tree"}`,
		`{"type":"message","id":"n1","parentId":"","message":{"role":"user","content":"root prompt"}}`,
		`{"type":"message","id":"n2a","parentId":"n1","message":{"role":"assistant","content":"branch A"}}`,
		`{"type":"message","id":"n2b","parentId":"n1","message":{"role":"assistant","content":"branch B"}}`,
		`{"type":"message","id":"n3b","parentId":"n2b","message":{"role":"user","interjection":true,"content":"follow-up B"}}`,
		`{"type":"leaf","leafId":"n2a"}`,
	}, "\n") + "\n"
	f.Add([]byte(branchingSession))

	// 4. Compaction, branch_summary, model_change, labels, and session_info.
	compactionSession := strings.Join([]string{
		`{"type":"session","id":"sess-compact-04"}`,
		`{"type":"session_init","cwd":"/work/compact","model":"gpt-5"}`,
		`{"type":"compaction","id":"k1","summary":"Compacted earlier 20 turns"}`,
		`{"type":"branch_summary","id":"k2","parentId":"k1","summary":"Merged side exploration"}`,
		`{"type":"model_change","id":"k3","parentId":"k2","modelId":"claude-opus-4"}`,
		`{"type":"thinking_level_change","id":"k4","parentId":"k3","thinkingLevel":"high"}`,
		`{"type":"service_tier_change","id":"k5","parentId":"k4","serviceTier":"priority"}`,
		`{"type":"custom_message","id":"k6","parentId":"k5","customType":"note","text":"custom note"}`,
		`{"type":"label","id":"k7","parentId":"k6","label":"checkpoint-1"}`,
		`{"type":"session_info","name":"Renamed Session"}`,
	}, "\n") + "\n"
	f.Add([]byte(compactionSession))

	// 5. Tool calls (edit + read) and tool results (normal + error).
	toolSession := strings.Join([]string{
		`{"type":"session","id":"sess-tools-05","cwd":"/work/tools"}`,
		`{"type":"message","id":"t1","message":{"role":"assistant","content":[{"type":"toolCall","id":"call-1","name":"edit_file","arguments":{"path":"main.go","old":"a","new":"b"}},{"type":"tool_use","id":"call-2","name":"bash","input":"go test ./..."}]}}`,
		`{"type":"message","id":"t2","parentId":"t1","message":{"role":"toolResult","toolCallId":"call-1","content":"ok"}}`,
		`{"type":"message","id":"t3","parentId":"t2","message":{"role":"tool_result","tool_call_id":"call-2","isError":true,"output":"exit status 1"}}`,
	}, "\n") + "\n"
	f.Add([]byte(toolSession))

	// 6. Malformed JSONL, non-object JSON values, NUL padding, cycles.
	malformedSession := strings.Join([]string{
		"",
		"   \x00\x00   ",
		"{not valid json",
		"[]",
		"123",
		`"just a string"`,
		"null",
		`{"type":"message","message":"not-a-map"}`,
		`{"type":"message","id":"cyc1","parentId":"cyc2","message":{"role":"user","content":"cycle A"}}`,
		`{"type":"message","id":"cyc2","parentId":"cyc1","message":{"role":"user","content":"cycle B"}}`,
	}, "\n")
	f.Add([]byte(malformedSession))

	// 7. Huge / truncated lines.
	hugeLine := `{"type":"message","id":"h1","message":{"role":"user","content":"` + strings.Repeat("A", 128*1024) + `"}}` + "\n" +
		`{"type":"message","id":"h2","message":{"role":"assistant","content":"truncated`
	f.Add([]byte(hugeLine))

	// 8. Empty input.
	f.Add([]byte{})

	a := New()
	f.Fuzz(func(t *testing.T, raw []byte) {
		sess, err := a.Parse(raw)
		if err != nil {
			if sess != nil {
				t.Fatalf("Parse returned non-nil session with error: %v", err)
			}
			return
		}
		if sess == nil {
			t.Fatal("Parse returned nil session with nil error")
		}
		if sess.Runtime != RuntimeID {
			t.Fatalf("unexpected runtime: got %q, want %q", sess.Runtime, RuntimeID)
		}
		if sess.Events == nil {
			t.Fatal("Parse returned nil Events slice")
		}
	})
}

func TestOMPFormatArgsAndSanitize(t *testing.T) {
	t.Run("formatArgs", func(t *testing.T) {
		if got := formatArgs(nil); got != "" {
			t.Fatalf("formatArgs(nil) = %q, want empty", got)
		}
		if got := formatArgs("raw string arg"); got != "raw string arg" {
			t.Fatalf("formatArgs(string) = %q, want %q", got, "raw string arg")
		}
		if got := formatArgs(map[string]any{"path": "main.go", "n": 2}); got != `{"n":2,"path":"main.go"}` {
			t.Fatalf("formatArgs(map) = %q, want compact JSON", got)
		}
		if got := formatArgs([]string{"a", "b"}); got != `["a","b"]` {
			t.Fatalf("formatArgs(slice) = %q, want JSON array", got)
		}
		// Unmarshalable values hit the json.Marshal error branch.
		if got := formatArgs(make(chan int)); got != "" {
			t.Fatalf("formatArgs(chan) = %q, want empty", got)
		}
		if got := formatArgs(math.NaN()); got != "" {
			t.Fatalf("formatArgs(NaN) = %q, want empty", got)
		}
		if got := formatArgs(func() {}); got != "" {
			t.Fatalf("formatArgs(func) = %q, want empty", got)
		}
	})

	t.Run("sanitizeFilenameID", func(t *testing.T) {
		cases := []struct {
			in   string
			want string
		}{
			{in: "", want: "session"},
			{in: "abc-XYZ.019", want: "abc-XYZ.019"},
			{in: "a/b:c d_e@f?g#h", want: "a-b-c-d-e-f-g-h"},
			{in: "会话/test", want: "---test"},
			{in: "../../etc/passwd", want: "..-..-etc-passwd"},
			{in: "___", want: "---"},
		}
		for _, tc := range cases {
			if got := sanitizeFilenameID(tc.in); got != tc.want {
				t.Errorf("sanitizeFilenameID(%q) = %q, want %q", tc.in, got, tc.want)
			}
		}
	})
}
