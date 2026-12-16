package ui

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"

	"github.com/CeChat/agit-go/internal/exitcode"
)

// Result format constants matching the upstream JSON v2 contract.
const (
	ResultFormatJSON      = "json"
	ResultFormatJSONLines = "json_lines"
	ResultFormatText      = "text"
	ResultFormatEmpty     = "empty"
)

// Diagnostic represents a single classified stderr diagnostic line.
type Diagnostic struct {
	Level   string `json:"level"`
	Message string `json:"message"`
}

// Diagnostics holds structured stderr diagnostics for EnvelopeV2.
type Diagnostics struct {
	Stderr []Diagnostic `json:"stderr"`
}

// FixCommand describes a suggested non-secret recovery command.
type FixCommand struct {
	Kind                string            `json:"kind"`
	Argv                []string          `json:"argv"`
	Cwd                 string            `json:"cwd,omitempty"`
	Env                 map[string]string `json:"env,omitempty"`
	RequiresInteraction bool              `json:"requires_interaction"`
}

// ResultValue represents the tagged "result" payload inside EnvelopeV2.
type ResultValue struct {
	Format string   `json:"format"`
	Kind   string   `json:"kind"`
	Value  any      `json:"value,omitempty"`
	Values []any    `json:"values,omitempty"`
	Lines  []string `json:"lines,omitempty"`
}

// MarshalJSON serializes ResultValue according to its Format tag, ensuring
// empty slices for "text" ("lines": []) and "json_lines" ("values": []) are preserved.
func (r ResultValue) MarshalJSON() ([]byte, error) {
	switch r.Format {
	case ResultFormatJSON:
		return json.Marshal(struct {
			Format string `json:"format"`
			Kind   string `json:"kind"`
			Value  any    `json:"value"`
		}{Format: r.Format, Kind: r.Kind, Value: r.Value})
	case ResultFormatJSONLines:
		vals := r.Values
		if vals == nil {
			vals = []any{}
		}
		return json.Marshal(struct {
			Format string `json:"format"`
			Kind   string `json:"kind"`
			Values []any  `json:"values"`
		}{Format: r.Format, Kind: r.Kind, Values: vals})
	case ResultFormatText:
		lines := r.Lines
		if lines == nil {
			lines = []string{}
		}
		return json.Marshal(struct {
			Format string   `json:"format"`
			Kind   string   `json:"kind"`
			Lines  []string `json:"lines"`
		}{Format: r.Format, Kind: r.Kind, Lines: lines})
	default:
		format := r.Format
		if format == "" {
			format = ResultFormatEmpty
		}
		return json.Marshal(struct {
			Format string `json:"format"`
			Kind   string `json:"kind"`
		}{Format: format, Kind: r.Kind})
	}
}

// EnvelopeV2 is the schema_version 2 machine-readable CLI output envelope.
type EnvelopeV2 struct {
	Schema        string       `json:"schema"`
	SchemaVersion int          `json:"schema_version"`
	Command       string       `json:"command"`
	OK            bool         `json:"ok"`
	ExitCode      int          `json:"exit_code"`
	Result        ResultValue  `json:"result"`
	Diagnostics   Diagnostics  `json:"diagnostics"`
	Fix           []FixCommand `json:"fix"`
	Refusal       any          `json:"refusal,omitempty"`
}

// NewEnvelopeV2 constructs a normalized EnvelopeV2 with non-nil slices where required by schema.
func NewEnvelopeV2(cmd string, code exitcode.Code, result ResultValue, stderr []Diagnostic, fix []FixCommand) EnvelopeV2 {
	if result.Format == "" {
		result.Format = ResultFormatEmpty
	}
	if result.Kind == "" {
		result.Kind = cmd
	}
	if result.Format == ResultFormatText && result.Lines == nil {
		result.Lines = []string{}
	}
	if result.Format == ResultFormatJSONLines && result.Values == nil {
		result.Values = []any{}
	}
	if stderr == nil {
		stderr = []Diagnostic{}
	}
	if fix == nil {
		fix = []FixCommand{}
	}
	return EnvelopeV2{
		Schema:        JSONSchemaName,
		SchemaVersion: JSONSchemaVersion,
		Command:       cmd,
		OK:            code == exitcode.Ok,
		ExitCode:      code.Int(),
		Result:        result,
		Diagnostics:   Diagnostics{Stderr: stderr},
		Fix:           fix,
	}
}

// NewTextResultV2 builds a text ResultValue, omitting blank/whitespace-only lines.
func NewTextResultV2(kind string, raw string) ResultValue {
	lines := make([]string, 0)
	for _, line := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		lines = append(lines, StripANSI(line))
	}
	if len(lines) == 0 {
		return ResultValue{Format: ResultFormatEmpty, Kind: kind}
	}
	return ResultValue{Format: ResultFormatText, Kind: kind, Lines: lines}
}

// NewJSONResultV2 builds a JSON ResultValue wrapping a structured value.
func NewJSONResultV2(kind string, value any) ResultValue {
	return ResultValue{Format: ResultFormatJSON, Kind: kind, Value: value}
}

// NewJSONLinesResultV2 builds a JSONLines ResultValue wrapping decoded line values.
func NewJSONLinesResultV2(kind string, values []any) ResultValue {
	if values == nil {
		values = []any{}
	}
	return ResultValue{Format: ResultFormatJSONLines, Kind: kind, Values: values}
}

// ClassifyStderr parses captured stderr text into structured Diagnostic entries
// using the standard UI prefixes ("error ", "note ", "→ " / "-> ").
func ClassifyStderr(stderr string) []Diagnostic {
	diags := make([]Diagnostic, 0)
	for _, raw := range strings.Split(strings.ReplaceAll(stderr, "\r\n", "\n"), "\n") {
		clean := StripANSI(raw)
		trimmed := strings.TrimSpace(clean)
		if trimmed == "" {
			continue
		}
		switch {
		case strings.HasPrefix(trimmed, "error "):
			diags = append(diags, Diagnostic{Level: "error", Message: strings.TrimSpace(strings.TrimPrefix(trimmed, "error "))})
		case strings.HasPrefix(trimmed, "note "):
			diags = append(diags, Diagnostic{Level: "note", Message: strings.TrimSpace(strings.TrimPrefix(trimmed, "note "))})
		case strings.HasPrefix(trimmed, "→ "):
			diags = append(diags, Diagnostic{Level: "hint", Message: strings.TrimSpace(strings.TrimPrefix(trimmed, "→ "))})
		case strings.HasPrefix(trimmed, "-> "):
			diags = append(diags, Diagnostic{Level: "hint", Message: strings.TrimSpace(strings.TrimPrefix(trimmed, "-> "))})
		default:
			diags = append(diags, Diagnostic{Level: "info", Message: trimmed})
		}
	}
	return diags
}

// FormatJSONV2 formats an EnvelopeV2 as an indented JSON string without HTML escaping.
func FormatJSONV2(env EnvelopeV2) (string, error) {
	var buf bytes.Buffer
	if err := EmitJSONV2(&buf, env); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// EmitJSONV2 writes an EnvelopeV2 as a formatted JSON document to w.
func EmitJSONV2(w io.Writer, env EnvelopeV2) error {
	if env.Schema == "" {
		env.Schema = JSONSchemaName
	}
	if env.SchemaVersion == 0 {
		env.SchemaVersion = JSONSchemaVersion
	}
	if env.Diagnostics.Stderr == nil {
		env.Diagnostics.Stderr = []Diagnostic{}
	}
	if env.Fix == nil {
		env.Fix = []FixCommand{}
	}
	if env.Result.Format == "" {
		env.Result.Format = ResultFormatEmpty
	}
	if env.Result.Format == ResultFormatText && env.Result.Lines == nil {
		env.Result.Lines = []string{}
	}
	if env.Result.Format == ResultFormatJSONLines && env.Result.Values == nil {
		env.Result.Values = []any{}
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(env)
}
