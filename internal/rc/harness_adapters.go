package rc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/CeChat/agit-go/internal/adapter"
	"github.com/CeChat/agit-go/internal/protocol"
	"github.com/google/uuid"
)

// HarnessAdapter translates bidirectional control-plane messages between agitd
// and a specific agent runtime's native wire protocol.
type HarnessAdapter interface {
	Runtime() string
	EncodeInput(input string) ([]byte, error)
	EncodeInterrupt() ([]byte, error)
	EncodeApproval(resp protocol.ApprovalResponse) ([]byte, error)
	DecodeOutput(line string) (events []adapter.Event, approval *protocol.ApprovalRequest, handled bool)
}

// NewHarnessAdapter returns the bidirectional protocol adapter for runtime,
// or nil if the runtime uses plain line-oriented I/O.
func NewHarnessAdapter(runtime string) HarnessAdapter {
	switch strings.ToLower(strings.TrimSpace(runtime)) {
	case "claude-code", "claude":
		return NewClaudeStreamAdapter()
	case "codex", "openai-codex":
		return NewCodexAppServerAdapter()
	case "opencode", "open-code":
		return NewOpenCodeAdapter()
	case "antigravity-cli", "antigravity", "agy":
		return NewAgyAdapter()
	default:
		return nil
	}
}

// ---------------------------------------------------------------------------
// 1. Claude Code stream-json bidirectional adapter
// ---------------------------------------------------------------------------

// ClaudeStreamAdapter implements Claude Code's `-p --input-format stream-json
// --output-format stream-json` bidirectional wire protocol.
type ClaudeStreamAdapter struct {
	reqSeq atomic.Uint64
}

func NewClaudeStreamAdapter() *ClaudeStreamAdapter {
	return &ClaudeStreamAdapter{}
}

func (a *ClaudeStreamAdapter) Runtime() string { return "claude-code" }

func (a *ClaudeStreamAdapter) EncodeInput(input string) ([]byte, error) {
	msg := map[string]any{
		"type": "user",
		"message": map[string]any{
			"role":    "user",
			"content": strings.TrimRight(input, "\r\n"),
		},
	}
	return json.Marshal(msg)
}

func (a *ClaudeStreamAdapter) EncodeInterrupt() ([]byte, error) {
	reqID := fmt.Sprintf("agit-int-%d", a.reqSeq.Add(1))
	msg := map[string]any{
		"type":       "control_request",
		"request_id": reqID,
		"request": map[string]any{
			"subtype": "interrupt",
		},
	}
	return json.Marshal(msg)
}

func (a *ClaudeStreamAdapter) EncodeApproval(resp protocol.ApprovalResponse) ([]byte, error) {
	behavior := "deny"
	if resp.Decision == protocol.ApprovalAllow {
		behavior = "allow"
	}
	inner := map[string]any{
		"behavior": behavior,
	}
	if resp.Message != "" {
		inner["message"] = resp.Message
	}
	if resp.Decision == protocol.ApprovalAllow && resp.Scope == protocol.ApprovalScopeSession {
		inner["updatedPermissions"] = []map[string]any{
			{"type": "setMode", "mode": "acceptEdits"},
		}
	}
	msg := map[string]any{
		"type": "control_response",
		"response": map[string]any{
			"subtype":    "success",
			"request_id": resp.ApprovalID,
			"response":   inner,
		},
	}
	return json.Marshal(msg)
}

func (a *ClaudeStreamAdapter) DecodeOutput(line string) ([]adapter.Event, *protocol.ApprovalRequest, bool) {
	trimmed := strings.TrimSpace(line)
	if !strings.HasPrefix(trimmed, "{") {
		return nil, nil, false
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(trimmed), &raw); err != nil {
		return nil, nil, false
	}
	var msgType string
	if err := json.Unmarshal(raw["type"], &msgType); err != nil || msgType == "" {
		return nil, nil, false
	}
	ts := time.Now().UTC().Format(time.RFC3339Nano)

	switch msgType {
	case "control_request":
		var cr struct {
			RequestID string `json:"request_id"`
			Request   struct {
				Subtype  string          `json:"subtype"`
				ToolName string          `json:"tool_name"`
				Input    json.RawMessage `json:"input"`
			} `json:"request"`
		}
		if err := json.Unmarshal([]byte(trimmed), &cr); err == nil && cr.Request.Subtype == "can_use_tool" {
			kind := protocol.ApprovalKindExec
			if cr.Request.ToolName == "Edit" || cr.Request.ToolName == "Write" {
				kind = protocol.ApprovalKindFileChange
			}
			reqID := cr.RequestID
			if reqID == "" {
				reqID = "claude-" + uuid.NewString()
			}
			return nil, &protocol.ApprovalRequest{
				ApprovalID:         reqID,
				Kind:               kind,
				Tool:               cr.Request.ToolName,
				Input:              cr.Request.Input,
				Summary:            fmt.Sprintf("%s %s", cr.Request.ToolName, string(cr.Request.Input)),
				RequiresOwner:      true,
				CanAllowForSession: true,
				RequestedAt:        ts,
			}, true
		}
		return nil, nil, true

	case "stream_event":
		var se struct {
			Event struct {
				Delta struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"delta"`
			} `json:"event"`
		}
		if err := json.Unmarshal([]byte(trimmed), &se); err == nil && se.Event.Delta.Text != "" {
			return []adapter.Event{{
				Kind:      adapter.EventAssistantReply,
				Text:      se.Event.Delta.Text,
				Timestamp: ts,
			}}, nil, true
		}
		return nil, nil, true

	case "assistant":
		var am struct {
			Message struct {
				Content []struct {
					Type  string          `json:"type"`
					Text  string          `json:"text"`
					Name  string          `json:"name"`
					Input json.RawMessage `json:"input"`
				} `json:"content"`
			} `json:"message"`
		}
		if err := json.Unmarshal([]byte(trimmed), &am); err == nil {
			var out []adapter.Event
			for _, block := range am.Message.Content {
				switch block.Type {
				case "text":
					if block.Text != "" {
						out = append(out, adapter.Event{Kind: adapter.EventAssistantReply, Text: block.Text, Timestamp: ts})
					}
				case "tool_use":
					out = append(out, adapter.Event{Kind: adapter.EventToolUse, Tool: block.Name, Text: string(block.Input), Timestamp: ts})
				case "thinking":
					if block.Text != "" {
						out = append(out, adapter.Event{Kind: adapter.EventOther, Text: block.Text, Timestamp: ts})
					}
				}
			}
			return out, nil, true
		}
		return nil, nil, true

	case "result":
		var res struct {
			Result string `json:"result"`
		}
		_ = json.Unmarshal([]byte(trimmed), &res)
		return []adapter.Event{{
			Kind:      adapter.EventTurnEnd,
			Text:      res.Result,
			Timestamp: ts,
		}}, nil, true

	default:
		return nil, nil, false
	}
}

// ---------------------------------------------------------------------------
// 2. Codex app-server JSON-RPC bidirectional adapter
// ---------------------------------------------------------------------------

// CodexAppServerAdapter implements Codex's `codex app-server` JSON-RPC 2.0 protocol.
type CodexAppServerAdapter struct {
	reqSeq   atomic.Uint64
	mu       sync.Mutex
	threadID string
	turnID   string
}

func NewCodexAppServerAdapter() *CodexAppServerAdapter {
	return &CodexAppServerAdapter{}
}

func (a *CodexAppServerAdapter) Runtime() string { return "codex" }

func (a *CodexAppServerAdapter) SetThread(threadID, turnID string) {
	a.mu.Lock()
	a.threadID = threadID
	a.turnID = turnID
	a.mu.Unlock()
}

func (a *CodexAppServerAdapter) EncodeInput(input string) ([]byte, error) {
	id := a.reqSeq.Add(1)
	a.mu.Lock()
	tid := a.threadID
	turnID := a.turnID
	a.mu.Unlock()

	method := "turn/start"
	params := map[string]any{
		"input": []map[string]any{
			{"type": "text", "text": strings.TrimRight(input, "\r\n")},
		},
	}
	if tid != "" {
		params["threadId"] = tid
	}
	if turnID != "" {
		method = "turn/steer"
		params["turnId"] = turnID
	}
	msg := map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
		"params":  params,
	}
	return json.Marshal(msg)
}

func (a *CodexAppServerAdapter) EncodeInterrupt() ([]byte, error) {
	id := a.reqSeq.Add(1)
	a.mu.Lock()
	tid := a.threadID
	turnID := a.turnID
	a.mu.Unlock()

	params := map[string]any{}
	if tid != "" {
		params["threadId"] = tid
	}
	if turnID != "" {
		params["turnId"] = turnID
	}
	msg := map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  "turn/interrupt",
		"params":  params,
	}
	return json.Marshal(msg)
}

func (a *CodexAppServerAdapter) EncodeApproval(resp protocol.ApprovalResponse) ([]byte, error) {
	decision := "decline"
	if resp.Decision == protocol.ApprovalAllow {
		if resp.Scope == protocol.ApprovalScopeSession {
			decision = "acceptForSession"
		} else {
			decision = "accept"
		}
	}
	msg := map[string]any{
		"jsonrpc": "2.0",
		"id":      resp.ApprovalID,
		"result": map[string]any{
			"decision": decision,
		},
	}
	return json.Marshal(msg)
}

func (a *CodexAppServerAdapter) DecodeOutput(line string) ([]adapter.Event, *protocol.ApprovalRequest, bool) {
	trimmed := strings.TrimSpace(line)
	if !strings.HasPrefix(trimmed, "{") {
		return nil, nil, false
	}
	var rpc struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	if err := json.Unmarshal([]byte(trimmed), &rpc); err != nil || rpc.Method == "" {
		return nil, nil, false
	}
	ts := time.Now().UTC().Format(time.RFC3339Nano)

	switch rpc.Method {
	case "item/agentMessage/delta":
		var p struct {
			Delta string `json:"delta"`
		}
		if err := json.Unmarshal(rpc.Params, &p); err == nil && p.Delta != "" {
			return []adapter.Event{{Kind: adapter.EventAssistantReply, Text: p.Delta, Timestamp: ts}}, nil, true
		}
		return nil, nil, true

	case "item/commandExecution/requestApproval", "item/fileChange/requestApproval":
		var p struct {
			Command string   `json:"command"`
			Paths   []string `json:"paths"`
			TurnID  string   `json:"turnId"`
		}
		_ = json.Unmarshal(rpc.Params, &p)
		kind := protocol.ApprovalKindExec
		tool := "shell"
		if rpc.Method == "item/fileChange/requestApproval" {
			kind = protocol.ApprovalKindFileChange
			tool = "file_change"
		}
		idStr := strings.Trim(string(rpc.ID), `"`)
		if idStr == "" {
			idStr = "codex-" + uuid.NewString()
		}
		return nil, &protocol.ApprovalRequest{
			ApprovalID:         idStr,
			TurnID:             p.TurnID,
			Kind:               kind,
			Tool:               tool,
			Input:              rpc.Params,
			Summary:            p.Command,
			Paths:              p.Paths,
			RequiresOwner:      true,
			CanAllowForSession: true,
			RequestedAt:        ts,
		}, true

	case "turn/started":
		var p struct {
			ThreadID string `json:"threadId"`
			TurnID   string `json:"turnId"`
		}
		if err := json.Unmarshal(rpc.Params, &p); err == nil {
			a.SetThread(p.ThreadID, p.TurnID)
		}
		return nil, nil, true

	case "turn/completed":
		a.mu.Lock()
		a.turnID = ""
		a.mu.Unlock()
		return []adapter.Event{{Kind: adapter.EventTurnEnd, Timestamp: ts}}, nil, true

	default:
		return nil, nil, false
	}
}

// ---------------------------------------------------------------------------
// 3. OpenCode JSON stream adapter
// ---------------------------------------------------------------------------

// OpenCodeAdapter implements bidirectional JSON streaming for `opencode run --format json`.
type OpenCodeAdapter struct{}

func NewOpenCodeAdapter() *OpenCodeAdapter { return &OpenCodeAdapter{} }

func (a *OpenCodeAdapter) Runtime() string { return "opencode" }

func (a *OpenCodeAdapter) EncodeInput(input string) ([]byte, error) {
	return json.Marshal(map[string]any{
		"type": "prompt",
		"text": strings.TrimRight(input, "\r\n"),
	})
}

func (a *OpenCodeAdapter) EncodeInterrupt() ([]byte, error) {
	return json.Marshal(map[string]any{"type": "abort"})
}

func (a *OpenCodeAdapter) EncodeApproval(resp protocol.ApprovalResponse) ([]byte, error) {
	return json.Marshal(map[string]any{
		"type":        "permission_response",
		"approval_id": resp.ApprovalID,
		"decision":    resp.Decision,
		"scope":       resp.Scope,
	})
}

func (a *OpenCodeAdapter) DecodeOutput(line string) ([]adapter.Event, *protocol.ApprovalRequest, bool) {
	trimmed := strings.TrimSpace(line)
	if !strings.HasPrefix(trimmed, "{") {
		return nil, nil, false
	}
	var msg struct {
		Type string `json:"type"`
		Part struct {
			Text  string          `json:"text"`
			Tool  string          `json:"tool"`
			State json.RawMessage `json:"state"`
		} `json:"part"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal([]byte(trimmed), &msg); err != nil || msg.Type == "" {
		return nil, nil, false
	}
	ts := time.Now().UTC().Format(time.RFC3339Nano)
	switch msg.Type {
	case "text":
		text := msg.Part.Text
		if text == "" {
			text = msg.Text
		}
		return []adapter.Event{{Kind: adapter.EventAssistantReply, Text: text, Timestamp: ts}}, nil, true
	case "tool_use":
		return []adapter.Event{{Kind: adapter.EventToolUse, Tool: msg.Part.Tool, Text: string(msg.Part.State), Timestamp: ts}}, nil, true
	case "step_finish":
		return []adapter.Event{{Kind: adapter.EventTurnEnd, Timestamp: ts}}, nil, true
	default:
		return nil, nil, false
	}
}

// ---------------------------------------------------------------------------
// 4. Antigravity CLI (agy) JSON chat adapter
// ---------------------------------------------------------------------------

// AgyAdapter implements bidirectional JSON streaming for `agy chat --json`.
type AgyAdapter struct{}

func NewAgyAdapter() *AgyAdapter { return &AgyAdapter{} }

func (a *AgyAdapter) Runtime() string { return "antigravity-cli" }

func (a *AgyAdapter) EncodeInput(input string) ([]byte, error) {
	return json.Marshal(map[string]any{
		"type":    "user_message",
		"content": strings.TrimRight(input, "\r\n"),
	})
}

func (a *AgyAdapter) EncodeInterrupt() ([]byte, error) {
	return json.Marshal(map[string]any{"type": "cancel"})
}

func (a *AgyAdapter) EncodeApproval(resp protocol.ApprovalResponse) ([]byte, error) {
	return json.Marshal(map[string]any{
		"type":        "approval_decision",
		"approval_id": resp.ApprovalID,
		"allow":       resp.Decision == protocol.ApprovalAllow,
		"scope":       resp.Scope,
	})
}

func (a *AgyAdapter) DecodeOutput(line string) ([]adapter.Event, *protocol.ApprovalRequest, bool) {
	trimmed := strings.TrimSpace(line)
	if !strings.HasPrefix(trimmed, "{") {
		return nil, nil, false
	}
	var msg struct {
		Type    string          `json:"type"`
		Content string          `json:"content"`
		Tool    string          `json:"tool"`
		Input   json.RawMessage `json:"input"`
	}
	if err := json.Unmarshal([]byte(trimmed), &msg); err != nil || msg.Type == "" {
		return nil, nil, false
	}
	ts := time.Now().UTC().Format(time.RFC3339Nano)
	switch msg.Type {
	case "assistant":
		return []adapter.Event{{Kind: adapter.EventAssistantReply, Text: msg.Content, Timestamp: ts}}, nil, true
	case "tool_call":
		return []adapter.Event{{Kind: adapter.EventToolUse, Tool: msg.Tool, Text: string(msg.Input), Timestamp: ts}}, nil, true
	case "done":
		return []adapter.Event{{Kind: adapter.EventTurnEnd, Timestamp: ts}}, nil, true
	default:
		return nil, nil, false
	}
}

// ---------------------------------------------------------------------------
// 5. Native Terminal Takeover adapter (PTY-backed)
// ---------------------------------------------------------------------------

// NativeTerminalAdapter wraps a real PTYProcess for interactive terminal takeover
// (e.g. attaching to or launching a TUI agent session under agitd supervision).
type NativeTerminalAdapter struct {
	mu     sync.Mutex
	proc   PTYProcess
	closed bool
}

// NewNativeTerminalAdapter spawns a PTY-backed process for native terminal takeover.
func NewNativeTerminalAdapter(ctx context.Context, opts PTYStartOptions) (*NativeTerminalAdapter, error) {
	proc, err := StartPTY(ctx, opts)
	if err != nil {
		return nil, err
	}
	return &NativeTerminalAdapter{proc: proc}, nil
}

func (a *NativeTerminalAdapter) Runtime() string { return "native-terminal" }

func (a *NativeTerminalAdapter) WriteInput(data []byte) (int, error) {
	a.mu.Lock()
	proc := a.proc
	closed := a.closed
	a.mu.Unlock()
	if closed || proc == nil {
		return 0, errors.New("native terminal adapter closed")
	}
	return proc.Write(data)
}

func (a *NativeTerminalAdapter) ReadOutput(buf []byte) (int, error) {
	a.mu.Lock()
	proc := a.proc
	a.mu.Unlock()
	if proc == nil {
		return 0, errors.New("native terminal adapter not started")
	}
	return proc.Read(buf)
}

func (a *NativeTerminalAdapter) Resize(cols, rows uint16) error {
	a.mu.Lock()
	proc := a.proc
	closed := a.closed
	a.mu.Unlock()
	if closed || proc == nil {
		return errors.New("native terminal adapter closed")
	}
	return proc.Resize(cols, rows)
}

func (a *NativeTerminalAdapter) Wait() (int, error) {
	a.mu.Lock()
	proc := a.proc
	a.mu.Unlock()
	if proc == nil {
		return -1, errors.New("native terminal adapter not started")
	}
	return proc.Wait()
}

func (a *NativeTerminalAdapter) Close() error {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return nil
	}
	a.closed = true
	proc := a.proc
	a.mu.Unlock()
	if proc != nil {
		return proc.Close()
	}
	return nil
}
