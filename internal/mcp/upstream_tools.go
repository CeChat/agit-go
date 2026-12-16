package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

// Upstream MCP limits matching src/commands/mcp.rs.
const (
	ActivityMaxLimit = 200
	SearchMaxLimit   = 100
	SearchMaxQueries = 16
	ShowMaxBytes     = 64 * 1024
)

// ActivityArgs matches the upstream Rust `activity` MCP tool schema.
type ActivityArgs struct {
	Repo      string `json:"repo"`
	Author    string `json:"author"`
	Since     string `json:"since"`
	Before    string `json:"before"`
	Session   string `json:"session,omitempty"`
	Cursor    string `json:"cursor,omitempty"`
	Limit     *int   `json:"limit,omitempty"`
	Assistant string `json:"assistant,omitempty"` // "all" (default) | "last"
}

// SearchArgs matches the upstream Rust `search` MCP tool schema.
type SearchArgs struct {
	Local   bool     `json:"local,omitempty"`
	Query   string   `json:"query,omitempty"`
	Queries []string `json:"queries,omitempty"`
	Type    string   `json:"type,omitempty"`
	Sort    string   `json:"sort,omitempty"`
	Limit   *int     `json:"limit,omitempty"`
	Page    *int     `json:"page,omitempty"`
	Scope   string   `json:"scope,omitempty"`
	Here    bool     `json:"here,omitempty"`
	Repo    string   `json:"repo,omitempty"`
	Owner   string   `json:"owner,omitempty"`
	Author  string   `json:"author,omitempty"`
	Since   string   `json:"since,omitempty"`
	Before  string   `json:"before,omitempty"`
	Runtime string   `json:"runtime,omitempty"`
	Scopes  []string `json:"scopes,omitempty"`
	Tool    string   `json:"tool,omitempty"`
	Path    string   `json:"path,omitempty"`
}

// ShowViewArgs matches the upstream Rust `show` and `view` MCP tool schemas.
type ShowViewArgs struct {
	Ref  string `json:"ref,omitempty"`
	Page *int   `json:"page,omitempty"`
}

// CommitArgs matches the upstream Rust `commit` MCP tool schema.
type CommitArgs struct {
	Target    string `json:"target,omitempty"`
	Milestone string `json:"milestone,omitempty"`
}

// UpstreamHandlers provides typed callbacks for all 8 upstream Rust MCP tools.
type UpstreamHandlers struct {
	Activity func(ctx context.Context, args ActivityArgs) (ToolResult, error)
	Search   func(ctx context.Context, args SearchArgs) (ToolResult, error)
	Show     func(ctx context.Context, args ShowViewArgs) (ToolResult, error)
	View     func(ctx context.Context, args ShowViewArgs) (ToolResult, error)
	Status   func(ctx context.Context) (ToolResult, error)
	Commit   func(ctx context.Context, args CommitArgs) (ToolResult, error)
	RCStatus func(ctx context.Context) (ToolResult, error)
	RCLIST   func(ctx context.Context) (ToolResult, error)
}

// UpstreamToolDefs returns the 8 canonical upstream Rust MCP tool definitions
// in exact upstream order with matching input JSON schemas.
func UpstreamToolDefs() []ToolDef {
	return []ToolDef{
		{
			Name: "activity",
			Description: "Read a person's submitted user and assistant conversation text by Hub username/account ID or legacy Git author and the time each message was sent. " +
				"Results are contributions (one per saved commit, oldest first) holding their new messages, each with sent_at; tools and repeated cumulative history are excluded.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"repo":    map[string]any{"type": "string"},
					"author":  map[string]any{"type": "string"},
					"since":   map[string]any{"type": "string"},
					"before":  map[string]any{"type": "string"},
					"session": map[string]any{"type": "string"},
					"cursor":  map[string]any{"type": "string"},
					"limit":   map[string]any{"type": "integer", "minimum": 1, "maximum": ActivityMaxLimit},
					"assistant": map[string]any{
						"type":        "string",
						"enum":        []string{"all", "last"},
						"description": "all (default) or last: only the final assistant message before each user message",
					},
				},
				"required":             []string{"repo", "author", "since", "before"},
				"additionalProperties": false,
			},
		},
		{
			Name: "search",
			Description: "Search readable AgentGit history. Use query for one search, or queries for an ordered batch (up to 16). " +
				"Shared filters: repo (owner/name), owner, author, since, before, runtime, scopes (prompt/reply/tool/output/edit/summary), tool, path.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"local":   map[string]any{"type": "boolean"},
					"query":   map[string]any{"type": "string"},
					"queries": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "minItems": 1, "maxItems": SearchMaxQueries},
					"type":    map[string]any{"type": "string", "enum": []string{"sessions", "agents", "prs", "people"}},
					"sort":    map[string]any{"type": "string", "enum": []string{"best", "recent", "turns"}},
					"limit":   map[string]any{"type": "integer", "minimum": 1, "maximum": SearchMaxLimit},
					"page":    map[string]any{"type": "integer", "minimum": 1},
					"scope":   map[string]any{"type": "string", "description": "mine, org, public, or owner/repo; sessions and agents only"},
					"here":    map[string]any{"type": "boolean", "description": "Restrict sessions to the current code Git repository exact origin; requires a supporting Hub."},
					"repo":    map[string]any{"type": "string"},
					"owner":   map[string]any{"type": "string"},
					"author":  map[string]any{"type": "string"},
					"since":   map[string]any{"type": "string"},
					"before":  map[string]any{"type": "string"},
					"runtime": map[string]any{"type": "string"},
					"scopes":  map[string]any{"type": "array", "items": map[string]any{"type": "string", "enum": []string{"prompt", "reply", "tool", "output", "edit", "summary"}}},
					"tool":    map[string]any{"type": "string"},
					"path":    map[string]any{"type": "string"},
				},
				"additionalProperties": false,
			},
		},
		{
			Name:        "show",
			Description: "Search first, then read ref#n or ref#n.k. A session ref lists 16 prompt summaries per page.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"ref":  map[string]any{"type": "string"},
					"page": map[string]any{"type": "integer", "minimum": 1},
				},
				"additionalProperties": false,
			},
		},
		{
			Name:        "view",
			Description: "Read 32 ordered VIEW event excerpts per page. Advance page until a short page.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"ref":  map[string]any{"type": "string"},
					"page": map[string]any{"type": "integer", "minimum": 1},
				},
				"additionalProperties": false,
			},
		},
		{
			Name:        "status",
			Description: "who am I + sync status",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{},
			},
		},
		{
			Name:        "commit",
			Description: "Settle a saved session's completed turns. target (owner/repo@branch) selects it; omitted, only this server's AGIT_SESSION selects it.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"target":    map[string]any{"type": "string", "description": "owner/repo@branch"},
					"milestone": map[string]any{"type": "string"},
				},
			},
		},
		{
			Name:        "rc_status",
			Description: "Is this machine connected to a hub, and what sessions is the daemon supervising? Use it to find out whether you are being watched remotely.",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{},
			},
		},
		{
			Name:        "rc_list",
			Description: "The machines paired to this account (including offline ones)",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{},
			},
		},
	}
}

// LegacyAliasMap maps legacy agit_* tool names to their upstream canonical names.
var LegacyAliasMap = map[string]string{
	"agit_activity":  "activity",
	"agit_search":    "search",
	"agit_show":      "show",
	"agit_view":      "view",
	"agit_status":    "status",
	"agit_commit":    "commit",
	"agit_rc_status": "rc_status",
	"agit_rc_list":   "rc_list",
}

func decodeStrict(raw json.RawMessage, dst any) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		trimmed = []byte("{}")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return errors.New("unexpected trailing JSON token")
	}
	return nil
}

func isValidSlug(repo string) bool {
	parts := strings.Split(repo, "/")
	if len(parts) != 2 {
		return false
	}
	return strings.TrimSpace(parts[0]) != "" && strings.TrimSpace(parts[1]) != "" &&
		!strings.HasPrefix(parts[0], "-") && !strings.HasPrefix(parts[1], "-")
}

// ParseActivityArgs validates raw arguments against the upstream `activity` schema.
func ParseActivityArgs(raw json.RawMessage) (ActivityArgs, error) {
	var args ActivityArgs
	if err := decodeStrict(raw, &args); err != nil {
		return args, fmt.Errorf("invalid activity arguments: %w", err)
	}
	if strings.TrimSpace(args.Repo) == "" {
		return args, errors.New("invalid activity arguments: repo is required")
	}
	if !isValidSlug(args.Repo) {
		return args, fmt.Errorf("invalid activity arguments: invalid repo slug %q (expected owner/name)", args.Repo)
	}
	if strings.TrimSpace(args.Author) == "" {
		return args, errors.New("invalid activity arguments: author is required")
	}
	if strings.TrimSpace(args.Since) == "" {
		return args, errors.New("invalid activity arguments: since is required")
	}
	if strings.TrimSpace(args.Before) == "" {
		return args, errors.New("invalid activity arguments: before is required")
	}
	if args.Limit != nil && (*args.Limit < 1 || *args.Limit > ActivityMaxLimit) {
		return args, fmt.Errorf("invalid activity arguments: limit must be between 1 and %d", ActivityMaxLimit)
	}
	if args.Assistant == "" {
		args.Assistant = "all"
	} else if args.Assistant != "all" && args.Assistant != "last" {
		return args, fmt.Errorf("invalid activity arguments: assistant must be all or last, got %q", args.Assistant)
	}
	return args, nil
}

// ParseSearchArgs validates raw arguments against the upstream `search` schema.
func ParseSearchArgs(raw json.RawMessage) (SearchArgs, error) {
	var probe map[string]json.RawMessage
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
		if err := json.Unmarshal(trimmed, &probe); err == nil {
			if rawScope, ok := probe["scope"]; ok && !bytes.Equal(bytes.TrimSpace(rawScope), []byte("null")) {
				var s string
				if err := json.Unmarshal(rawScope, &s); err != nil {
					return SearchArgs{}, errors.New("invalid search scope: expected mine, org, public, or an owner/repo string")
				}
			}
		}
	}

	var args SearchArgs
	if err := decodeStrict(raw, &args); err != nil {
		return args, fmt.Errorf("invalid search arguments: %w", err)
	}
	if len(args.Queries) > SearchMaxQueries {
		return args, fmt.Errorf("invalid search arguments: queries exceeds maximum of %d", SearchMaxQueries)
	}
	if args.Type != "" {
		switch args.Type {
		case "sessions", "agents", "prs", "people":
		default:
			return args, fmt.Errorf("invalid search arguments: unsupported type %q", args.Type)
		}
	}
	if args.Sort != "" {
		switch args.Sort {
		case "best", "recent", "turns":
		default:
			return args, fmt.Errorf("invalid search arguments: unsupported sort %q", args.Sort)
		}
	}
	if args.Limit != nil && (*args.Limit < 1 || *args.Limit > SearchMaxLimit) {
		return args, fmt.Errorf("invalid search arguments: limit must be between 1 and %d", SearchMaxLimit)
	}
	if args.Page != nil && *args.Page < 1 {
		return args, errors.New("invalid search arguments: page must be >= 1")
	}
	for _, sc := range args.Scopes {
		switch sc {
		case "prompt", "reply", "tool", "output", "edit", "summary":
		default:
			return args, fmt.Errorf("invalid search arguments: unsupported scope %q", sc)
		}
	}
	return args, nil
}

// ParseShowViewArgs validates raw arguments against the upstream `show`/`view` schema.
func ParseShowViewArgs(toolName string, raw json.RawMessage) (ShowViewArgs, error) {
	var args ShowViewArgs
	if err := decodeStrict(raw, &args); err != nil {
		return args, fmt.Errorf("invalid %s arguments: %w", toolName, err)
	}
	if args.Page != nil && *args.Page < 1 {
		return args, fmt.Errorf("invalid %s arguments: page must be >= 1", toolName)
	}
	return args, nil
}

// ParseCommitArgs validates raw arguments against the upstream `commit` schema,
// enforcing upstream target rules (leading '-' rejected; empty/null falls back to AGIT_SESSION).
func ParseCommitArgs(raw json.RawMessage) (CommitArgs, error) {
	var probe map[string]json.RawMessage
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
		if err := json.Unmarshal(trimmed, &probe); err != nil {
			return CommitArgs{}, fmt.Errorf("invalid commit arguments: %w", err)
		}
		if rawTarget, ok := probe["target"]; ok && !bytes.Equal(bytes.TrimSpace(rawTarget), []byte("null")) {
			var s string
			if err := json.Unmarshal(rawTarget, &s); err != nil {
				return CommitArgs{}, errors.New("invalid commit target: expected owner/repo@branch")
			}
			if strings.HasPrefix(s, "-") {
				return CommitArgs{}, errors.New("invalid commit target: expected owner/repo@branch")
			}
		}
	}
	var args CommitArgs
	if len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
		if err := json.Unmarshal(trimmed, &args); err != nil {
			return args, fmt.Errorf("invalid commit arguments: %w", err)
		}
	}
	if args.Target == "" && os.Getenv("AGIT_SESSION") == "" {
		return args, errors.New("no session target: pass `target` as owner/repo@branch; this server's environment carries no AGIT_SESSION")
	}
	return args, nil
}

// UnwrapCLIEnvelope unwraps the upstream CLI JSON envelope for `view` and `activity`
// (`{"ok":true,"result":{"format":"json","value":...}}`) returning the inner value JSON.
func UnwrapCLIEnvelope(name, stdout string) string {
	if name != "view" && name != "activity" {
		return stdout
	}
	var env struct {
		OK     bool `json:"ok"`
		Result struct {
			Format string          `json:"format"`
			Value  json.RawMessage `json:"value"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(stdout), &env); err != nil {
		return stdout
	}
	if env.OK && env.Result.Format == "json" && len(env.Result.Value) > 0 {
		return string(env.Result.Value)
	}
	return stdout
}

// EnforceShowSizeLimit applies the upstream 64 KiB cap on `show` output.
func EnforceShowSizeLimit(res ToolResult) ToolResult {
	if res.IsError {
		return res
	}
	total := 0
	for _, b := range res.Content {
		total += len(b.Text)
	}
	if total > ShowMaxBytes {
		return ErrorResult("Selected output exceeds 65536 bytes. Use search or select one event with ref#n.k.")
	}
	return res
}

// RegisterUpstreamTools registers all 8 upstream Rust MCP tools on s with
// schema validation, CLI envelope unwrapping, and show size-cap enforcement.
// If registerLegacyAliases is true, legacy agit_* aliases are also wired.
func (s *Server) RegisterUpstreamTools(h UpstreamHandlers, registerLegacyAliases bool) {
	defs := UpstreamToolDefs()
	defByName := make(map[string]ToolDef, len(defs))
	for _, d := range defs {
		defByName[d.Name] = d
	}

	s.RegisterTool(defByName["activity"], func(ctx context.Context, raw json.RawMessage) (ToolResult, error) {
		args, err := ParseActivityArgs(raw)
		if err != nil {
			return ErrorResult(err.Error()), nil
		}
		if h.Activity == nil {
			return ErrorResult("activity handler not configured"), nil
		}
		res, err := h.Activity(ctx, args)
		if err != nil {
			return ErrorResult(err.Error()), nil
		}
		if !res.IsError && len(res.Content) == 1 {
			res.Content[0].Text = UnwrapCLIEnvelope("activity", res.Content[0].Text)
		}
		return res, nil
	})

	s.RegisterTool(defByName["search"], func(ctx context.Context, raw json.RawMessage) (ToolResult, error) {
		args, err := ParseSearchArgs(raw)
		if err != nil {
			return ErrorResult(err.Error()), nil
		}
		if h.Search == nil {
			return ErrorResult("search handler not configured"), nil
		}
		return h.Search(ctx, args)
	})

	s.RegisterTool(defByName["show"], func(ctx context.Context, raw json.RawMessage) (ToolResult, error) {
		args, err := ParseShowViewArgs("show", raw)
		if err != nil {
			return ErrorResult(err.Error()), nil
		}
		if h.Show == nil {
			return ErrorResult("show handler not configured"), nil
		}
		res, err := h.Show(ctx, args)
		if err != nil {
			return ErrorResult(err.Error()), nil
		}
		return EnforceShowSizeLimit(res), nil
	})

	s.RegisterTool(defByName["view"], func(ctx context.Context, raw json.RawMessage) (ToolResult, error) {
		args, err := ParseShowViewArgs("view", raw)
		if err != nil {
			return ErrorResult(err.Error()), nil
		}
		if h.View == nil {
			return ErrorResult("view handler not configured"), nil
		}
		res, err := h.View(ctx, args)
		if err != nil {
			return ErrorResult(err.Error()), nil
		}
		if !res.IsError && len(res.Content) == 1 {
			res.Content[0].Text = UnwrapCLIEnvelope("view", res.Content[0].Text)
		}
		return res, nil
	})

	s.RegisterTool(defByName["status"], func(ctx context.Context, raw json.RawMessage) (ToolResult, error) {
		if h.Status == nil {
			return ErrorResult("status handler not configured"), nil
		}
		return h.Status(ctx)
	})

	s.RegisterTool(defByName["commit"], func(ctx context.Context, raw json.RawMessage) (ToolResult, error) {
		args, err := ParseCommitArgs(raw)
		if err != nil {
			return ErrorResult(err.Error()), nil
		}
		if h.Commit == nil {
			return ErrorResult("commit handler not configured"), nil
		}
		return h.Commit(ctx, args)
	})

	s.RegisterTool(defByName["rc_status"], func(ctx context.Context, raw json.RawMessage) (ToolResult, error) {
		if h.RCStatus == nil {
			return ErrorResult("rc_status handler not configured"), nil
		}
		return h.RCStatus(ctx)
	})

	s.RegisterTool(defByName["rc_list"], func(ctx context.Context, raw json.RawMessage) (ToolResult, error) {
		if h.RCLIST == nil {
			return ErrorResult("rc_list handler not configured"), nil
		}
		return h.RCLIST(ctx)
	})

	if registerLegacyAliases {
		for alias, target := range LegacyAliasMap {
			s.RegisterAlias(alias, target)
		}
	}
}
