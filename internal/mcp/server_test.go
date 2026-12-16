package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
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

func TestServerDefaultsAndRegisterToolValidation(t *testing.T) {
	srv := NewServer("", "")
	if srv.name != "agit" || srv.version != "0.1.0" {
		t.Fatalf("NewServer(\"\", \"\") got name=%q version=%q, want agit / 0.1.0", srv.name, srv.version)
	}

	// Empty name or nil handler should be ignored.
	srv.RegisterTool(ToolDef{Name: "", Description: "no name"}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		return TextResult("x"), nil
	})
	srv.RegisterTool(ToolDef{Name: "nil_handler", Description: "nil"}, nil)
	if got := srv.Tools(); len(got) != 0 {
		t.Fatalf("expected 0 registered tools, got %d", len(got))
	}

	// Registering same name twice replaces handler without duplicating in order.
	srv.RegisterTool(ToolDef{Name: "t1", Description: "v1"}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		return TextResult("v1"), nil
	})
	srv.RegisterTool(ToolDef{Name: "t2", Description: "v1"}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		return TextResult("t2"), nil
	})
	srv.RegisterTool(ToolDef{Name: "t1", Description: "v2"}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		return TextResult("v2"), nil
	})
	tools := srv.Tools()
	if len(tools) != 2 || tools[0].Name != "t1" || tools[0].Description != "v2" || tools[1].Name != "t2" {
		t.Fatalf("unexpected tools after replacement: %+v", tools)
	}
}

func TestHandleRequestEdgeCases(t *testing.T) {
	srv := NewServer("agit", "1.0")
	srv.RegisterTool(ToolDef{Name: "nil_content"}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		return ToolResult{Content: nil}, nil
	})

	// Missing method with ID -> -32600 (ErrCodeInvalidRequest).
	raw, ok := srv.HandleRequest(context.Background(), []byte(`{"jsonrpc":"2.0","id":10}`))
	if !ok {
		t.Fatal("expected response for request with ID and missing method")
	}
	var resp Response
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if resp.Error == nil || resp.Error.Code != ErrCodeInvalidRequest {
		t.Fatalf("expected ErrCodeInvalidRequest (-32600), got %+v", resp.Error)
	}

	// Missing method without ID -> notification dropped (nil, false).
	if raw, ok := srv.HandleRequest(context.Background(), []byte(`{"jsonrpc":"2.0"}`)); ok || raw != nil {
		t.Fatalf("expected missing-method notification to be dropped, got (%q, %v)", string(raw), ok)
	}

	// Invalid / empty tools/call params -> -32602.
	invalidCalls := []string{
		`{"jsonrpc":"2.0","id":11,"method":"tools/call"}`,
		`{"jsonrpc":"2.0","id":12,"method":"tools/call","params":"not-an-object"}`,
		`{"jsonrpc":"2.0","id":13,"method":"tools/call","params":{"name":""}}`,
	}
	for _, tc := range invalidCalls {
		raw, ok := srv.HandleRequest(context.Background(), []byte(tc))
		if !ok {
			t.Fatalf("expected response for %s", tc)
		}
		var r Response
		if err := json.Unmarshal(raw, &r); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if r.Error == nil || r.Error.Code != ErrCodeInvalidParams {
			t.Fatalf("for %s: expected ErrCodeInvalidParams (-32602), got %+v", tc, r.Error)
		}
	}

	// nil Content slice normalized to [] in JSON.
	raw, ok = srv.HandleRequest(context.Background(), []byte(`{"jsonrpc":"2.0","id":14,"method":"tools/call","params":{"name":"nil_content"}}`))
	if !ok {
		t.Fatal("expected response for nil_content tool")
	}
	if !strings.Contains(string(raw), `"content":[]`) {
		t.Fatalf("expected nil Content normalized to [], got %s", string(raw))
	}
}

func TestJSONResultAndMarshalResponseFallback(t *testing.T) {
	// Unmarshalable value in JSONResult -> ErrorResult.
	res := JSONResult(make(chan int))
	if !res.IsError || len(res.Content) != 1 || !strings.Contains(res.Content[0].Text, "failed to encode tool result") {
		t.Fatalf("expected ErrorResult for unmarshalable value, got %+v", res)
	}

	// Unmarshalable Response in marshalResponse -> fallback -32603.
	id := json.RawMessage(`42`)
	raw := marshalResponse(Response{
		JSONRPC: "2.0",
		ID:      &id,
		Result:  make(chan int),
	})
	var fallback Response
	if err := json.Unmarshal(raw, &fallback); err != nil {
		t.Fatalf("unmarshal fallback: %v", err)
	}
	if fallback.Error == nil || fallback.Error.Code != ErrCodeInternalError {
		t.Fatalf("expected ErrCodeInternalError (-32603), got %+v", fallback.Error)
	}
}

type errReader struct{ err error }

func (e errReader) Read([]byte) (int, error) { return 0, e.err }

type errWriter struct{ err error }

func (e errWriter) Write([]byte) (int, error) { return 0, e.err }

func TestServeCtxCancelAndIOErrors(t *testing.T) {
	srv := NewServer("agit", "1.0")

	// Pre-canceled context returns ctx.Err().
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var buf bytes.Buffer
	if err := srv.Serve(ctx, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`+"\n"), &buf); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	// Read error (non-EOF) is returned.
	readBoom := errors.New("read boom")
	if err := srv.Serve(context.Background(), errReader{err: readBoom}, &buf); !errors.Is(err, readBoom) {
		t.Fatalf("expected read error, got %v", err)
	}

	// Write error is returned.
	writeBoom := errors.New("write boom")
	if err := srv.Serve(context.Background(), strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`+"\n"), errWriter{err: writeBoom}); !errors.Is(err, writeBoom) {
		t.Fatalf("expected write error, got %v", err)
	}

	// Clean EOF without trailing newline still processes request.
	buf.Reset()
	if err := srv.Serve(context.Background(), io.NopCloser(strings.NewReader(`{"jsonrpc":"2.0","id":9,"method":"ping"}`)), &buf); err != nil {
		t.Fatalf("Serve without trailing newline failed: %v", err)
	}
	if !strings.Contains(buf.String(), `"id":9`) {
		t.Fatalf("expected ping response for id 9, got %q", buf.String())
	}
}

func TestServerHardening_LineLimitVersionAndPanicRecovery(t *testing.T) {
	srv := NewServer("agit", "1.0")
	srv.RegisterTool(ToolDef{Name: "panic_tool", Description: "panics"}, func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
		panic("boom inside tool")
	})

	// 1. Invalid jsonrpc version -> ErrCodeInvalidRequest (-32600).
	for _, rawReq := range []string{
		`{"id":1,"method":"ping"}`,
		`{"jsonrpc":"1.0","id":2,"method":"ping"}`,
	} {
		raw, ok := srv.HandleRequest(context.Background(), []byte(rawReq))
		if !ok {
			t.Fatalf("expected error response for %s", rawReq)
		}
		var resp Response
		if err := json.Unmarshal(raw, &resp); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if resp.Error == nil || resp.Error.Code != ErrCodeInvalidRequest {
			t.Fatalf("expected ErrCodeInvalidRequest (-32600) for %s, got %+v", rawReq, resp.Error)
		}
	}

	// 2. Panicking tool handler -> recovered as ErrCodeInternalError (-32603).
	raw, ok := srv.HandleRequest(context.Background(), []byte(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"panic_tool"}}`))
	if !ok {
		t.Fatal("expected response for panicking tool")
	}
	var panicResp Response
	if err := json.Unmarshal(raw, &panicResp); err != nil {
		t.Fatalf("unmarshal panicResp: %v", err)
	}
	if panicResp.Error == nil || panicResp.Error.Code != ErrCodeInternalError || !strings.Contains(panicResp.Error.Message, "boom inside tool") {
		t.Fatalf("expected ErrCodeInternalError (-32603), got %+v", panicResp.Error)
	}

	// 3. Oversized line (> 4 MiB) -> ErrCodeInvalidRequest, followed by normal ping.
	oversized := `{"jsonrpc":"2.0","id":4,"method":"ping","params":"` + strings.Repeat("x", maxLineBytes+128) + `"}` + "\n"
	validPing := `{"jsonrpc":"2.0","id":5,"method":"ping"}` + "\n"
	var out bytes.Buffer
	if err := srv.Serve(context.Background(), strings.NewReader(oversized+validPing), &out); err != nil {
		t.Fatalf("Serve failed: %v", err)
	}
	lines := strings.Split(strings.TrimRight(out.String(), "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 responses, got %d: %q", len(lines), out.String())
	}
	var overResp, pingResp Response
	_ = json.Unmarshal([]byte(lines[0]), &overResp)
	_ = json.Unmarshal([]byte(lines[1]), &pingResp)
	if overResp.Error == nil || overResp.Error.Code != ErrCodeInvalidRequest {
		t.Fatalf("expected ErrCodeInvalidRequest for oversized line, got %+v", overResp.Error)
	}
	if pingResp.Error != nil {
		t.Fatalf("expected subsequent ping to succeed, got %+v", pingResp.Error)
	}
}

func TestUpstreamMCPToolsSchemasValidationAndAliases(t *testing.T) {
	srv := NewServer("agit", "2.0.0")
	srv.RegisterUpstreamTools(UpstreamHandlers{
		Activity: func(ctx context.Context, args ActivityArgs) (ToolResult, error) {
			return TextResult(`{"schema":"cli-output","ok":true,"result":{"format":"json","value":{"repo":"` + args.Repo + `","assistant":"` + args.Assistant + `"}}}`), nil
		},
		Search: func(ctx context.Context, args SearchArgs) (ToolResult, error) {
			return JSONResult(map[string]any{"query": args.Query, "local": args.Local, "type": args.Type}), nil
		},
		Show: func(ctx context.Context, args ShowViewArgs) (ToolResult, error) {
			if args.Ref == "oversized" {
				return TextResult(strings.Repeat("a", ShowMaxBytes+10)), nil
			}
			return TextResult("show:" + args.Ref), nil
		},
		View: func(ctx context.Context, args ShowViewArgs) (ToolResult, error) {
			return TextResult(`{"schema":"cli-output","ok":true,"result":{"format":"json","value":[{"index":1,"ref":"` + args.Ref + `"}]}}`), nil
		},
		Status: func(ctx context.Context) (ToolResult, error) {
			return TextResult(`{"user":"alice","synced":true}`), nil
		},
		Commit: func(ctx context.Context, args CommitArgs) (ToolResult, error) {
			return JSONResult(map[string]any{"target": args.Target, "milestone": args.Milestone}), nil
		},
		RCStatus: func(ctx context.Context) (ToolResult, error) {
			return JSONResult(map[string]any{"online": true, "sessions": 0}), nil
		},
		RCLIST: func(ctx context.Context) (ToolResult, error) {
			return JSONResult(map[string]any{"machines": []string{"dev-1"}}), nil
		},
	}, true)

	// 1. tools/list exposes all 8 upstream tools in exact upstream order without alias duplicates.
	wantOrder := []string{"activity", "search", "show", "view", "status", "commit", "rc_status", "rc_list"}
	tools := srv.Tools()
	if len(tools) != len(wantOrder) {
		t.Fatalf("got %d tools, want %d", len(tools), len(wantOrder))
	}
	for i, want := range wantOrder {
		if tools[i].Name != want {
			t.Errorf("tools[%d].Name = %q, want %q", i, tools[i].Name, want)
		}
	}

	call := func(name string, argsJSON string) ToolResult {
		t.Helper()
		req := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + name + `","arguments":` + argsJSON + `}}`
		raw, ok := srv.HandleRequest(context.Background(), []byte(req))
		if !ok {
			t.Fatalf("expected response for %s", name)
		}
		var env struct {
			Result ToolResult `json:"result"`
			Error  *RPCError  `json:"error"`
		}
		if err := json.Unmarshal(raw, &env); err != nil {
			t.Fatalf("unmarshal %s: %v", name, err)
		}
		if env.Error != nil {
			t.Fatalf("unexpected JSON-RPC error for %s: %+v", name, env.Error)
		}
		return env.Result
	}

	// 2. activity: valid call unwraps CLI JSON envelope & defaults assistant="all"; unknown field rejected.
	actRes := call("activity", `{"repo":"alice/work","author":"alice","since":"2026-10-01","before":"2026-10-02"}`)
	if actRes.IsError || !strings.Contains(actRes.Content[0].Text, `"assistant":"all"`) || strings.Contains(actRes.Content[0].Text, `"cli-output"`) {
		t.Fatalf("unexpected activity result: %+v", actRes)
	}
	if badAct := call("activity", `{"repo":"badslug","author":"a","since":"1","before":"2"}`); !badAct.IsError {
		t.Fatalf("expected error for invalid repo slug, got %+v", badAct)
	}
	if badAct := call("activity", `{"repo":"a/b","author":"a","since":"1","before":"2","unknown":1}`); !badAct.IsError {
		t.Fatalf("expected error for unknown field in activity, got %+v", badAct)
	}

	// 3. search: valid call + non-string scope rejection.
	srchRes := call("search", `{"query":"auth","local":true,"type":"sessions"}`)
	if srchRes.IsError || !strings.Contains(srchRes.Content[0].Text, `"auth"`) {
		t.Fatalf("unexpected search result: %+v", srchRes)
	}
	if badSrch := call("search", `{"scope":123}`); !badSrch.IsError || !strings.Contains(badSrch.Content[0].Text, "invalid search scope") {
		t.Fatalf("expected invalid search scope error, got %+v", badSrch)
	}

	// 4. show: normal + 64 KiB cap enforcement.
	showRes := call("show", `{"ref":"a/b@main#1","page":1}`)
	if showRes.IsError || showRes.Content[0].Text != "show:a/b@main#1" {
		t.Fatalf("unexpected show result: %+v", showRes)
	}
	if bigShow := call("show", `{"ref":"oversized"}`); !bigShow.IsError || !strings.Contains(bigShow.Content[0].Text, "65536") {
		t.Fatalf("expected 65536 byte cap error, got %+v", bigShow)
	}

	// 5. view: unwraps CLI JSON envelope.
	viewRes := call("view", `{"ref":"a/b@main"}`)
	if viewRes.IsError || !strings.HasPrefix(viewRes.Content[0].Text, `[{"index":1`) {
		t.Fatalf("expected unwrapped view array, got %+v", viewRes)
	}

	// 6. commit: rejects missing target when AGIT_SESSION unset, rejects leading '-', accepts explicit target.
	t.Setenv("AGIT_SESSION", "")
	if noTarget := call("commit", `{}`); !noTarget.IsError || !strings.Contains(noTarget.Content[0].Text, "no session target") {
		t.Fatalf("expected missing commit target error, got %+v", noTarget)
	}
	if flagTarget := call("commit", `{"target":"--all"}`); !flagTarget.IsError || !strings.Contains(flagTarget.Content[0].Text, "invalid commit target") {
		t.Fatalf("expected leading-dash commit target error, got %+v", flagTarget)
	}
	okCommit := call("commit", `{"target":"alice/repo@main","milestone":"m1"}`)
	if okCommit.IsError || !strings.Contains(okCommit.Content[0].Text, `"alice/repo@main"`) {
		t.Fatalf("unexpected commit result: %+v", okCommit)
	}

	// 7. status, rc_status, rc_list, and backward-compatible agit_* aliases.
	if st := call("status", `{}`); st.IsError || !strings.Contains(st.Content[0].Text, `"alice"`) {
		t.Fatalf("unexpected status result: %+v", st)
	}
	if rcs := call("rc_status", `{}`); rcs.IsError || !strings.Contains(rcs.Content[0].Text, `"online": true`) {
		t.Fatalf("unexpected rc_status result: %+v", rcs)
	}
	if rcl := call("rc_list", `{}`); rcl.IsError || !strings.Contains(rcl.Content[0].Text, `"dev-1"`) {
		t.Fatalf("unexpected rc_list result: %+v", rcl)
	}
	if aliasSt := call("agit_status", `{}`); aliasSt.IsError || !strings.Contains(aliasSt.Content[0].Text, `"alice"`) {
		t.Fatalf("expected agit_status alias to route to status, got %+v", aliasSt)
	}
	if aliasRC := call("agit_rc_status", `{}`); aliasRC.IsError || !strings.Contains(aliasRC.Content[0].Text, `"online": true`) {
		t.Fatalf("expected agit_rc_status alias to route to rc_status, got %+v", aliasRC)
	}
}
