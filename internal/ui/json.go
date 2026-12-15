package ui

import (
	"encoding/json"
	"io"

	"github.com/CeChat/agit-go/internal/exitcode"
)

const (
	// JSONSchemaName is the stable schema identifier for `agit --json` output.
	JSONSchemaName = "cli-output"
	// JSONSchemaVersion is the current schema version for `agit --json` output.
	JSONSchemaVersion = 2
)

// JSONEnvelope is the structured machine-readable envelope emitted by `agit --json`.
type JSONEnvelope struct {
	Schema        string `json:"schema"`
	SchemaVersion int    `json:"schema_version"`
	Command       string `json:"command"`
	OK            bool   `json:"ok"`
	ExitCode      int    `json:"exit_code"`
	Category      string `json:"category"`
	Data          any    `json:"data,omitempty"`
	Error         string `json:"error,omitempty"`
}

// NewJSONEnvelope constructs a JSONEnvelope from command execution results.
func NewJSONEnvelope(cmd string, code exitcode.Code, data any, errMsg string) JSONEnvelope {
	return JSONEnvelope{
		Schema:        JSONSchemaName,
		SchemaVersion: JSONSchemaVersion,
		Command:       cmd,
		OK:            code == exitcode.Ok,
		ExitCode:      code.Int(),
		Category:      code.String(),
		Data:          data,
		Error:         errMsg,
	}
}

// EmitJSON writes a structured JSONEnvelope as a single formatted JSON document to w.
func EmitJSON(w io.Writer, cmd string, code exitcode.Code, data any, errMsg string) error {
	env := NewJSONEnvelope(cmd, code, data, errMsg)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(env)
}
