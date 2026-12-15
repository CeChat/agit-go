package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
)

func TestServerLifecycleAndToolRegistry(t *testing.T) {
	srv := NewServer("agit", "1.2.3")

	toolNames := []string{
		"agit_discover",
		"agit_status",
		"agit_log",
		"agit_show",
		"agit_search",
		"agit_scan",
	}
	for _, name := range toolNames {
		toolName := name
		srv.RegisterTool(ToolDef{
			Name:        toolName,
			Description: "Tool " + toolName,
		}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
			if toolName == "agit_scan" {
				return ToolResult{}, errors.New("scan failed: permission denied")
			}
			return JSONResult(map[string]any{
				"tool": toolName,
				"args": json.RawMessage(args),
			}), nil
		})
	}

	// Build a full stdio JSON-RPC session with initialize, notification, ping, tools/list, tools/call, and errors.
	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		``,
		`{"jsonrpc":"2.0","id":2,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"agit_search","arguments":{"query":"payment"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"agit_scan"}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"nonexistent_tool"}}`,
		`{"jsonrpc":"2.0","id":7,"method":"unknown/method"}`,
		`{not valid json`,
	}, "\n") + "\n"

	var out bytes.Buffer
	if err := srv.Serve(context.Background(), strings.NewReader(input), &out); err != nil {
		t.Fatalf("Serve returned error: %v", err)
	}

	lines := strings.Split(strings.TrimRight(out.String(), "\n"), "\n")
	// 10 input lines: 1 notification + 1 blank line = 8 responses
	if len(lines) != 8 {
		t.Fatalf("expected 8 responses, got %d:\n%s", len(lines), out.String())
	}

	// 1: initialize
	var initResp struct {
		ID     int `json:"id"`
		Result struct {
			ProtocolVersion string         `json:"protocolVersion"`
			Capabilities    map[string]any `json:"capabilities"`
			ServerInfo      struct {
				Name    string `json:"name"`
				Version string `json:"version"`
			} `json:"serverInfo"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[0]), &initResp); err != nil {
		t.Fatalf("unmarshal initialize: %v", err)
	}
	if initResp.ID != 1 || initResp.Result.ProtocolVersion != ProtocolVersion || initResp.Result.ServerInfo.Name != "agit" || initResp.Result.ServerInfo.Version != "1.2.3" {
		t.Fatalf("unexpected initialize response: %+v", initResp)
	}

	// 2: ping
	var pingResp Response
	if err := json.Unmarshal([]byte(lines[1]), &pingResp); err != nil || pingResp.Error != nil {
		t.Fatalf("unexpected ping response: %s", lines[1])
	}

	// 3: tools/list preserves exact registration order
	var listResp struct {
		ID     int `json:"id"`
		Result struct {
			Tools []ToolDef `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[2]), &listResp); err != nil {
		t.Fatalf("unmarshal tools/list: %v", err)
	}
	if len(listResp.Result.Tools) != len(toolNames) {
		t.Fatalf("got %d tools, want %d", len(listResp.Result.Tools), len(toolNames))
	}
	for i, want := range toolNames {
		if listResp.Result.Tools[i].Name != want {
			t.Errorf("tool[%d] = %q, want %q", i, listResp.Result.Tools[i].Name, want)
		}
		if listResp.Result.Tools[i].InputSchema == nil {
			t.Errorf("tool[%d] InputSchema must default to non-nil object", i)
		}
	}

	// 4: tools/call success
	var callResp struct {
		ID     int        `json:"id"`
		Result ToolResult `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[3]), &callResp); err != nil {
		t.Fatalf("unmarshal tools/call: %v", err)
	}
	if callResp.Result.IsError || len(callResp.Result.Content) != 1 || !strings.Contains(callResp.Result.Content[0].Text, `"payment"`) {
		t.Fatalf("unexpected tools/call response: %+v", callResp)
	}

	// 5: tools/call handler error -> ToolResult with isError: true
	var toolErrResp struct {
		ID     int        `json:"id"`
		Result ToolResult `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[4]), &toolErrResp); err != nil {
		t.Fatalf("unmarshal tools/call error: %v", err)
	}
	if !toolErrResp.Result.IsError || !strings.Contains(toolErrResp.Result.Content[0].Text, "permission denied") {
		t.Fatalf("expected isError=true tool result: %+v", toolErrResp)
	}

	// 6: unknown tool -> -32602
	var unknownToolResp Response
	_ = json.Unmarshal([]byte(lines[5]), &unknownToolResp)
	if unknownToolResp.Error == nil || unknownToolResp.Error.Code != ErrCodeInvalidParams {
		t.Fatalf("expected ErrCodeInvalidParams for unknown tool, got %s", lines[5])
	}

	// 7: unknown method -> -32601
	var unknownMethodResp Response
	_ = json.Unmarshal([]byte(lines[6]), &unknownMethodResp)
	if unknownMethodResp.Error == nil || unknownMethodResp.Error.Code != ErrCodeMethodNotFound {
		t.Fatalf("expected ErrCodeMethodNotFound, got %s", lines[6])
	}

	// 8: parse error -> -32700
	var parseErrResp Response
	_ = json.Unmarshal([]byte(lines[7]), &parseErrResp)
	if parseErrResp.Error == nil || parseErrResp.Error.Code != ErrCodeParseError {
		t.Fatalf("expected ErrCodeParseError, got %s", lines[7])
	}
}

func TestServerConcurrentAccess(t *testing.T) {
	srv := NewServer("agit", "test")
	srv.RegisterTool(ToolDef{Name: "agit_status", Description: "status"}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		return TextResult("ok"), nil
	})

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req := []byte(`{"jsonrpc":"2.0","id":"req","method":"tools/call","params":{"name":"agit_status"}}`)
			resp, ok := srv.HandleRequest(context.Background(), req)
			if !ok || !strings.Contains(string(resp), `"ok"`) {
				t.Errorf("unexpected concurrent response: %s", string(resp))
			}
		}()
	}
	wg.Wait()
}
