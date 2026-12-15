package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
)

type registeredTool struct {
	def     ToolDef
	handler ToolHandler
}

// Server is a stdio JSON-RPC 2.0 MCP server with a pluggable tool registry.
type Server struct {
	name    string
	version string

	mu    sync.RWMutex
	order []string
	tools map[string]registeredTool
}

// NewServer constructs a new MCP server advertising the given serverInfo name and version.
func NewServer(name, version string) *Server {
	if name == "" {
		name = "agit"
	}
	if version == "" {
		version = "0.1.0"
	}
	return &Server{
		name:    name,
		version: version,
		tools:   make(map[string]registeredTool),
	}
}

// RegisterTool registers or replaces a tool definition and its handler.
// Tool order in tools/list preserves first registration order.
func (s *Server) RegisterTool(def ToolDef, handler ToolHandler) {
	if def.Name == "" || handler == nil {
		return
	}
	if def.InputSchema == nil {
		def.InputSchema = map[string]any{
			"type":       "object",
			"properties": map[string]any{},
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.tools[def.Name]; !exists {
		s.order = append(s.order, def.Name)
	}
	s.tools[def.Name] = registeredTool{
		def:     def,
		handler: handler,
	}
}

// Tools returns a copy of all registered tool definitions in registration order.
func (s *Server) Tools() []ToolDef {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]ToolDef, 0, len(s.order))
	for _, name := range s.order {
		out = append(out, s.tools[name].def)
	}
	return out
}

// Serve reads newline-delimited JSON-RPC 2.0 requests from r and writes responses to w
// until EOF, a write error, or ctx cancellation.
func (s *Server) Serve(ctx context.Context, r io.Reader, w io.Writer) error {
	br := bufio.NewReader(r)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		line, readErr := br.ReadBytes('\n')
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) > 0 {
			if resp, ok := s.HandleRequest(ctx, trimmed); ok {
				if _, err := w.Write(append(resp, '\n')); err != nil {
					return err
				}
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return nil
			}
			return readErr
		}
	}
}

// HandleRequest processes a single raw JSON-RPC 2.0 message.
// It returns (responseBytes, true) for requests and (nil, false) for notifications.
func (s *Server) HandleRequest(ctx context.Context, raw []byte) ([]byte, bool) {
	var req Request
	if err := json.Unmarshal(raw, &req); err != nil {
		return marshalResponse(errorResponse(nullID(), ErrCodeParseError, fmt.Sprintf("parse error: %v", err))), true
	}
	if req.Method == "" {
		if req.ID == nil {
			return nil, false
		}
		return marshalResponse(errorResponse(req.ID, ErrCodeInvalidRequest, "missing method")), true
	}

	// Notifications carry no ID and expect no response.
	if req.Method == "notifications/initialized" || req.ID == nil {
		return nil, false
	}

	switch req.Method {
	case "initialize":
		return marshalResponse(resultResponse(req.ID, map[string]any{
			"protocolVersion": ProtocolVersion,
			"capabilities": map[string]any{
				"tools": map[string]any{},
			},
			"serverInfo": map[string]any{
				"name":    s.name,
				"version": s.version,
			},
		})), true

	case "ping":
		return marshalResponse(resultResponse(req.ID, map[string]any{})), true

	case "tools/list":
		return marshalResponse(resultResponse(req.ID, map[string]any{
			"tools": s.Tools(),
		})), true

	case "tools/call":
		return marshalResponse(s.handleToolCall(ctx, req.ID, req.Params)), true

	default:
		return marshalResponse(errorResponse(req.ID, ErrCodeMethodNotFound, fmt.Sprintf("method not found: %s", req.Method))), true
	}
}

type toolCallParams struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
}

func (s *Server) handleToolCall(ctx context.Context, id *json.RawMessage, params json.RawMessage) Response {
	var p toolCallParams
	if len(params) == 0 || json.Unmarshal(params, &p) != nil || p.Name == "" {
		return errorResponse(id, ErrCodeInvalidParams, "invalid tools/call params: missing tool name")
	}

	s.mu.RLock()
	tool, ok := s.tools[p.Name]
	s.mu.RUnlock()
	if !ok {
		return errorResponse(id, ErrCodeInvalidParams, fmt.Sprintf("unknown tool: %s", p.Name))
	}

	args := p.Arguments
	if len(bytes.TrimSpace(args)) == 0 {
		args = json.RawMessage(`{}`)
	}

	res, err := tool.handler(ctx, args)
	if err != nil {
		return resultResponse(id, ErrorResult(err.Error()))
	}
	if res.Content == nil {
		res.Content = []ContentBlock{}
	}
	return resultResponse(id, res)
}

func nullID() *json.RawMessage {
	raw := json.RawMessage("null")
	return &raw
}

func resultResponse(id *json.RawMessage, result any) Response {
	return Response{
		JSONRPC: "2.0",
		ID:      id,
		Result:  result,
	}
}

func errorResponse(id *json.RawMessage, code int, msg string) Response {
	return Response{
		JSONRPC: "2.0",
		ID:      id,
		Error: &RPCError{
			Code:    code,
			Message: msg,
		},
	}
}

func marshalResponse(resp Response) []byte {
	b, err := json.Marshal(resp)
	if err != nil {
		fallback := Response{
			JSONRPC: "2.0",
			ID:      resp.ID,
			Error: &RPCError{
				Code:    ErrCodeInternalError,
				Message: fmt.Sprintf("failed to marshal response: %v", err),
			},
		}
		b, _ = json.Marshal(fallback)
	}
	return b
}
