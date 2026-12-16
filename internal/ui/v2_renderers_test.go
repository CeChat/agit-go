package ui

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/CeChat/agit-go/internal/exitcode"
)

func TestEnvelopeV2AndFormatJSONV2(t *testing.T) {
	diags := ClassifyStderr("error failed to connect\nnote retrying\n→ run `agit login`\nplain line\n")
	if len(diags) != 4 {
		t.Fatalf("expected 4 diagnostics, got %d: %+v", len(diags), diags)
	}
	if diags[0].Level != "error" || diags[1].Level != "note" || diags[2].Level != "hint" || diags[3].Level != "info" {
		t.Fatalf("unexpected diagnostic levels: %+v", diags)
	}

	res := NewTextResultV2("status", "line one\n\n  indented line\n")
	if res.Format != ResultFormatText || len(res.Lines) != 2 || res.Lines[1] != "  indented line" {
		t.Fatalf("unexpected text result: %+v", res)
	}

	env := NewEnvelopeV2("status", exitcode.Ok, res, diags, nil)
	out, err := FormatJSONV2(env)
	if err != nil {
		t.Fatalf("FormatJSONV2 failed: %v", err)
	}

	var decoded map[string]any
	if err := json.Unmarshal([]byte(out), &decoded); err != nil {
		t.Fatalf("invalid JSON output: %v\n%s", err, out)
	}
	if decoded["schema"] != JSONSchemaName {
		t.Fatalf("expected schema %q, got %v", JSONSchemaName, decoded["schema"])
	}
	if decoded["schema_version"] != float64(2) {
		t.Fatalf("expected schema_version 2, got %v", decoded["schema_version"])
	}
	if decoded["ok"] != true {
		t.Fatalf("expected ok=true, got %v", decoded["ok"])
	}
	if _, ok := decoded["fix"].([]any); !ok {
		t.Fatalf("expected fix to be JSON array [], got %T", decoded["fix"])
	}

	// JSON & JSONLines formats
	jsonEnv := NewEnvelopeV2("log", exitcode.Ok, NewJSONResultV2("log", map[string]any{"count": 3}), nil, []FixCommand{
		{Kind: "login", Argv: []string{"agit", "login"}, RequiresInteraction: true},
	})
	jsonOut, err := FormatJSONV2(jsonEnv)
	if err != nil {
		t.Fatalf("FormatJSONV2 json result failed: %v", err)
	}
	if !strings.Contains(jsonOut, `"format": "json"`) || !strings.Contains(jsonOut, `"requires_interaction": true`) {
		t.Fatalf("unexpected json result output:\n%s", jsonOut)
	}

	jlEnv := NewEnvelopeV2("events", exitcode.Ok, NewJSONLinesResultV2("events", nil), nil, nil)
	var buf bytes.Buffer
	if err := EmitJSONV2(&buf, jlEnv); err != nil {
		t.Fatalf("EmitJSONV2 failed: %v", err)
	}
	if !strings.Contains(buf.String(), `"format": "json_lines"`) || !strings.Contains(buf.String(), `"values": []`) {
		t.Fatalf("unexpected json_lines output:\n%s", buf.String())
	}
}

func TestPrivacyPreviewRenderer(t *testing.T) {
	r := NewPrivacyPreviewRenderer(PlainTheme())
	leftOut := LeftOut{
		Bookkeeping: []BookkeepingCount{
			{Kind: "kind-a", Count: 9},
			{Kind: "kind-b", Count: 8},
			{Kind: "kind-c", Count: 7},
			{Kind: "kind-d", Count: 6},
			{Kind: "kind-e", Count: 5},
			{Kind: "kind-f", Count: 4},
			{Kind: "kind-g", Count: 3},
			{Kind: "kind-h", Count: 2},
		},
		Runtimes:     []string{"claude-code"},
		Conversation: map[int]string{},
	}
	report := ProjectionReport{
		Records:       40,
		Replacements:  2,
		SecretMatches: 1,
		Omissions: []ProjectionNotice{
			{Record: 0, Reason: NativeRecordOmissionReason},
			{Record: 31, Reason: "file content is excluded by policy"},
		},
		Details: &ProjectionDetails{
			PolicyVersion: "v1",
			PolicyDigest:  "sha256:abc",
			Decisions: []ProjectionDecision{
				{Action: ProjectionActionExcludeSource, Rule: "exclude_env", Matches: 1},
				{Action: ProjectionActionMaskSecret, Rule: "mask_token", Matches: 1},
			},
		},
	}

	out := r.RenderReport(report, leftOut)
	if !strings.Contains(out, "Privacy preview: 40 records checked, 2 omissions, 2 replacements, 1 secret matches") {
		t.Fatalf("missing header in:\n%s", out)
	}
	if !strings.Contains(out, "44 Claude Code bookkeeping records left out, not part of the conversation: 9 kind-a, 8 kind-b, 7 kind-c, 6 kind-d, 5 kind-e, 4 kind-f, 5 of 2 other kinds") {
		t.Fatalf("missing bookkeeping summary in:\n%s", out)
	}
	if !strings.Contains(out, "no record of the conversation itself is left out") {
		t.Fatalf("missing conversation none line in:\n%s", out)
	}
	if strings.Contains(out, "Source LOG record 1:") {
		t.Fatalf("native bookkeeping record 1 should not appear individually:\n%s", out)
	}
	if !strings.Contains(out, "Source LOG record 32: omitted from public content\n    | file content is excluded by policy") {
		t.Fatalf("missing record 32 omission in:\n%s", out)
	}
	if !strings.Contains(out, "Policy version v1: sha256:abc (2 processing decisions)") {
		t.Fatalf("missing policy details in:\n%s", out)
	}
	if !strings.Contains(out, "Rule mask_token: 1 matches") {
		t.Fatalf("missing rule summary in:\n%s", out)
	}

	// Control character escaping in WriteValue & RenderSession
	sessOut := r.RenderSession([]any{
		map[string]any{
			"msg": "hello\x1b[31mworld\nline2",
			"arr": []any{true, nil},
		},
	})
	if !strings.Contains(sessOut, "Record 1:") || !strings.Contains(sessOut, `\x1b[31mworld`) {
		t.Fatalf("expected escaped control sequence in session output:\n%s", sessOut)
	}
}

func TestPublicationReportRenderer(t *testing.T) {
	r := NewPublicationReportRenderer(PlainTheme())
	if got := r.FormatPhaseStart("Uploading bundle"); got != "Uploading bundle…" {
		t.Fatalf("unexpected FormatPhaseStart: %q", got)
	}
	if got := r.FormatHeartbeat("Checking", "server", 1500*time.Millisecond); got != "Checking: server — elapsed 1.5s" {
		t.Fatalf("unexpected FormatHeartbeat: %q", got)
	}
	if got := r.FormatRefReadNotice(512, 0); !strings.Contains(got, "512 HTTP bytes received") {
		t.Fatalf("unexpected FormatRefReadNotice(http): %q", got)
	}
	if got := r.FormatRefReadNotice(0, 128); !strings.Contains(got, "128 bytes of Git output") {
		t.Fatalf("unexpected FormatRefReadNotice(git): %q", got)
	}
	if got := r.FormatRefReadNotice(0, 0); !strings.Contains(got, "waiting for the first response byte") {
		t.Fatalf("unexpected FormatRefReadNotice(wait): %q", got)
	}

	report := PublicationReport{
		Notices: []string{"Reading destination refs: 256 HTTP bytes received"},
		Phases: []PublicationPhaseReport{
			{Label: "Packing", Detail: "12 objects", Complete: true, Elapsed: 500 * time.Millisecond},
			{Label: "Pushing", Complete: false, Elapsed: 1000 * time.Millisecond},
		},
	}
	out := r.RenderReport(report)
	if !strings.Contains(out, "Packing: 12 objects — done (0.5s)") {
		t.Fatalf("missing done phase in:\n%s", out)
	}
	if !strings.Contains(out, "Pushing — stopped (1.0s)") {
		t.Fatalf("missing stopped phase in:\n%s", out)
	}
	if !strings.Contains(out, "Publication processing time: 1.5s") {
		t.Fatalf("missing total time in:\n%s", out)
	}

	quietTheme := PlainTheme()
	quietTheme.Quiet = true
	qr := NewPublicationReportRenderer(quietTheme)
	if got := qr.RenderReport(report); got != "" {
		t.Fatalf("expected empty output in quiet mode, got %q", got)
	}
}
