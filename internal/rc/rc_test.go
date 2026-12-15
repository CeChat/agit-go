package rc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/CeChat/agit-go/internal/adapter"
	"github.com/CeChat/agit-go/internal/protocol"
	"github.com/gorilla/websocket"
)

func echoHarnessSpec() *HarnessSpec {
	return &HarnessSpec{
		Runtime: "omp",
		Binary:  "/bin/sh",
		Args:    []string{"-c", "while IFS= read -r line; do printf 'echo:%s\\n' \"$line\"; done"},
	}
}

func TestBuildHarnessSpecAllRuntimesAndOMP(t *testing.T) {
	runtimes := []string{"claude-code", "codex", "opencode", "antigravity-cli", "pi", "omp"}
	for _, rt := range runtimes {
		spec, err := BuildHarnessSpec(HarnessLaunchOptions{
			Runtime:        rt,
			Cwd:            "/tmp/project",
			SessionID:      "sess-123",
			SessionPath:    "/tmp/sessions/sess-123.jsonl",
			Resume:         true,
			Model:          "claude-sonnet-4-5",
			PermissionMode: protocol.PermissionAcceptEdits,
		})
		if err != nil {
			t.Fatalf("BuildHarnessSpec(%s) failed: %v", rt, err)
		}
		if spec.Runtime != rt || spec.Binary == "" || len(spec.Args) == 0 {
			t.Fatalf("unexpected spec for %s: %+v", rt, spec)
		}
		if !slices.Contains(spec.Env, SupervisedHookEnv) {
			t.Fatalf("spec for %s missing %s", rt, SupervisedHookEnv)
		}
	}

	// Detailed omp checks across permission modes and alias.
	ompSpec, err := BuildHarnessSpec(HarnessLaunchOptions{
		Runtime:        "oh-my-pi",
		SessionPath:    "/var/tmp/omp-session.jsonl",
		Model:          "sonnet",
		PermissionMode: protocol.PermissionBypass,
	})
	if err != nil {
		t.Fatalf("BuildHarnessSpec(oh-my-pi) failed: %v", err)
	}
	if ompSpec.Runtime != "omp" || ompSpec.Binary != "omp" {
		t.Fatalf("expected omp runtime/binary, got %+v", ompSpec)
	}
	joined := strings.Join(ompSpec.Args, " ")
	for _, want := range []string{"--mode rpc", "--session /var/tmp/omp-session.jsonl", "--model sonnet", "--permission-mode bypass", "--yolo"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("omp args %q missing %q", joined, want)
		}
	}
	if !slices.Contains(ompSpec.Env, "OMP_PERMISSION_MODE=bypass") {
		t.Fatalf("omp env missing OMP_PERMISSION_MODE=bypass: %v", ompSpec.Env)
	}

	ompPlan, err := BuildHarnessSpec(HarnessLaunchOptions{
		Runtime:        "omp",
		PermissionMode: protocol.PermissionPlan,
	})
	if err != nil {
		t.Fatalf("BuildHarnessSpec(omp plan) failed: %v", err)
	}
	if !strings.Contains(strings.Join(ompPlan.Args, " "), "--tools read,grep,find,ls") {
		t.Fatalf("expected read-only tools for omp plan mode, got %v", ompPlan.Args)
	}

	if _, err := BuildHarnessSpec(HarnessLaunchOptions{Runtime: "unknown-agent"}); err == nil {
		t.Fatal("expected error for unsupported runtime")
	}
}

func TestRuntimeCapabilities(t *testing.T) {
	caps := RuntimeCapabilities()
	if len(caps) != 6 {
		t.Fatalf("expected 6 runtime capabilities, got %d", len(caps))
	}
	foundOMP := false
	for _, c := range caps {
		if c.Runtime == "omp" {
			foundOMP = true
			if !c.SupportsResume || !c.SupportsSteer || !c.SupportsModels {
				t.Fatalf("unexpected omp capabilities: %+v", c)
			}
			if len(c.PermissionModes) != 5 {
				t.Fatalf("expected 5 permission modes for omp, got %d", len(c.PermissionModes))
			}
		}
	}
	if !foundOMP {
		t.Fatal("omp missing from RuntimeCapabilities()")
	}
}

func TestSupervisorLifecycleAndPermissionGuards(t *testing.T) {
	sup := NewSupervisor()
	defer sup.StopAll()

	ctx := context.Background()
	info, err := sup.StartSession(ctx, StartSessionOptions{
		SessionID:       "sess-test-1",
		Runtime:         "omp",
		Cwd:             t.TempDir(),
		PermissionMode:  protocol.PermissionDefault,
		Title:           "test session",
		CommandOverride: echoHarnessSpec(),
	})
	if err != nil {
		t.Fatalf("StartSession failed: %v", err)
	}
	if info.SessionID != "sess-test-1" || info.Dangerous {
		t.Fatalf("unexpected session info: %+v", info)
	}

	// List & Get
	if list := sup.ListSessions(); len(list) != 1 || list[0].SessionID != "sess-test-1" {
		t.Fatalf("unexpected ListSessions: %+v", list)
	}
	got, err := sup.GetSession("sess-test-1")
	if err != nil || got.Title != "test session" {
		t.Fatalf("GetSession failed: err=%v got=%+v", err, got)
	}

	// Subscribe and send input
	events, unsub, err := sup.Subscribe("sess-test-1")
	if err != nil {
		t.Fatalf("Subscribe failed: %v", err)
	}
	defer unsub()

	delivery, err := sup.SendInput("sess-test-1", "hello world")
	if err != nil || delivery != protocol.DeliveryImmediate {
		t.Fatalf("SendInput failed: delivery=%q err=%v", delivery, err)
	}

	// Expect both user_prompt and assistant_reply ("echo:hello world").
	gotEcho := false
	deadline := time.After(3 * time.Second)
	for !gotEcho {
		select {
		case ev := <-events:
			if ev.Event.Kind == adapter.EventAssistantReply && ev.Event.Text == "echo:hello world" {
				gotEcho = true
			}
		case <-deadline:
			t.Fatal("timed out waiting for echoed TurnEvent")
		}
	}

	// Permission guard: non-owner cannot loosen from default -> accept_edits or bypass.
	if _, err := sup.SetPermissionMode("sess-test-1", protocol.PermissionAcceptEdits, false); !errors.Is(err, ErrOwnerRequired) {
		t.Fatalf("expected ErrOwnerRequired when non-owner loosens guard, got %v", err)
	}
	if _, err := sup.SetPermissionMode("sess-test-1", protocol.PermissionBypass, false); !errors.Is(err, ErrOwnerRequired) {
		t.Fatalf("expected ErrOwnerRequired when non-owner sets bypass, got %v", err)
	}

	// Non-owner CAN tighten default -> plan.
	tightened, err := sup.SetPermissionMode("sess-test-1", protocol.PermissionPlan, false)
	if err != nil || tightened.PermissionMode != protocol.PermissionPlan || tightened.Dangerous {
		t.Fatalf("expected non-owner tightening to succeed, got info=%+v err=%v", tightened, err)
	}

	// Owner CAN loosen to bypass -> sets Dangerous = true.
	bypassed, err := sup.SetPermissionMode("sess-test-1", protocol.PermissionBypass, true)
	if err != nil || bypassed.PermissionMode != protocol.PermissionBypass || !bypassed.Dangerous {
		t.Fatalf("expected owner bypass to set Dangerous=true, got info=%+v err=%v", bypassed, err)
	}

	// Monotonic Dangerous flag: tightening back to plan MUST keep Dangerous == true.
	afterTighten, err := sup.SetPermissionMode("sess-test-1", protocol.PermissionPlan, true)
	if err != nil || afterTighten.PermissionMode != protocol.PermissionPlan || !afterTighten.Dangerous {
		t.Fatalf("expected Dangerous to remain monotonic true after tightening, got info=%+v err=%v", afterTighten, err)
	}

	// Stop session
	if err := sup.StopSession("sess-test-1"); err != nil {
		t.Fatalf("StopSession failed: %v", err)
	}
	stopped, err := sup.GetSession("sess-test-1")
	if err != nil || stopped.State != protocol.SessionStopped {
		t.Fatalf("expected SessionStopped, got info=%+v err=%v", stopped, err)
	}
	if _, err := sup.SendInput("sess-test-1", "after stop"); !errors.Is(err, ErrSessionStopped) {
		t.Fatalf("expected ErrSessionStopped, got %v", err)
	}
}

func TestDaemonHTTPAndWebSocketRPC(t *testing.T) {
	t.Setenv("AGIT_HOME", t.TempDir())

	sup := NewSupervisor()
	d := NewDaemon(sup)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if err := d.Start(ctx, "127.0.0.1:0"); err != nil {
		t.Fatalf("Daemon.Start failed: %v", err)
	}
	defer d.Stop()

	// Verify PID/state file tracking.
	if !IsRunning() {
		t.Fatal("expected IsRunning() == true")
	}
	st, err := ReadDaemonState()
	if err != nil || st.Addr != d.Addr() || st.PID <= 0 {
		t.Fatalf("unexpected daemon state: st=%+v err=%v", st, err)
	}

	baseHTTP := "http://" + d.Addr()

	// GET /health
	resp, err := http.Get(baseHTTP + "/health")
	if err != nil {
		t.Fatalf("GET /health failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on /health, got %d", resp.StatusCode)
	}
	var health map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&health); err != nil || health["status"] != "ok" {
		t.Fatalf("unexpected /health payload: %+v err=%v", health, err)
	}

	// Start a supervised session directly (with echo command override) so we can exercise /rpc and /ws.
	sess, err := sup.StartSession(ctx, StartSessionOptions{
		SessionID:       "rpc-sess-1",
		Runtime:         "omp",
		Cwd:             t.TempDir(),
		PermissionMode:  protocol.PermissionDefault,
		CommandOverride: echoHarnessSpec(),
	})
	if err != nil {
		t.Fatalf("StartSession failed: %v", err)
	}

	// POST /rpc -> runtime.capabilities & session.list
	rpcCall := func(method string, params any) protocol.Frame {
		t.Helper()
		var rawParams json.RawMessage
		if params != nil {
			b, _ := json.Marshal(params)
			rawParams = b
		}
		frame := protocol.Frame{
			Type:   "request",
			ID:     "req-1",
			Method: method,
			Params: rawParams,
		}
		body, _ := json.Marshal(frame)
		r, err := http.Post(baseHTTP+"/rpc", "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatalf("POST /rpc %s failed: %v", method, err)
		}
		defer r.Body.Close()
		var out protocol.Frame
		if err := json.NewDecoder(r.Body).Decode(&out); err != nil {
			t.Fatalf("decode /rpc response: %v", err)
		}
		return out
	}

	capsResp := rpcCall("runtime.capabilities", nil)
	if capsResp.Error != nil {
		t.Fatalf("runtime.capabilities error: %+v", capsResp.Error)
	}
	var caps []protocol.RuntimeCapability
	if err := json.Unmarshal(capsResp.Result, &caps); err != nil || len(caps) != 6 {
		t.Fatalf("unexpected capabilities result: %v len=%d", err, len(caps))
	}

	// Non-owner guard refusal over /rpc
	permErrResp := rpcCall("session.set_permission", map[string]any{
		"session_id":      sess.SessionID,
		"permission_mode": protocol.PermissionBypass,
		"is_owner":        false,
	})
	if permErrResp.Error == nil || permErrResp.Error.Code != -32003 {
		t.Fatalf("expected -32003 owner error over /rpc, got %+v", permErrResp)
	}

	// Connect over /ws, subscribe, send input, and receive streamed TurnEvent frame.
	wsURL := "ws://" + d.Addr() + "/ws"
	wsConn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("ws dial failed: %v", err)
	}
	defer wsConn.Close()

	subParams, _ := json.Marshal(map[string]string{"session_id": sess.SessionID})
	if err := wsConn.WriteJSON(protocol.Frame{
		Type:   "request",
		ID:     "ws-sub",
		Method: "session.subscribe",
		Params: subParams,
	}); err != nil {
		t.Fatalf("ws write subscribe failed: %v", err)
	}

	var subAck protocol.Frame
	if err := wsConn.ReadJSON(&subAck); err != nil || subAck.Error != nil || subAck.ID != "ws-sub" {
		t.Fatalf("unexpected subscribe ack: %+v err=%v", subAck, err)
	}

	inParams, _ := json.Marshal(map[string]string{"session_id": sess.SessionID, "input": "ping-ws"})
	if err := wsConn.WriteJSON(protocol.Frame{
		Type:   "request",
		ID:     "ws-in",
		Method: "session.input",
		Params: inParams,
	}); err != nil {
		t.Fatalf("ws write input failed: %v", err)
	}

	_ = wsConn.SetReadDeadline(time.Now().Add(3 * time.Second))
	sawEvent := false
	for !sawEvent {
		var f protocol.Frame
		if err := wsConn.ReadJSON(&f); err != nil {
			t.Fatalf("ws read failed waiting for event: %v", err)
		}
		if f.Type == "event" && f.Method == "session.turn_event" {
			var te protocol.TurnEvent
			if err := json.Unmarshal(f.Params, &te); err == nil &&
				te.SessionID == sess.SessionID &&
				te.Event.Kind == adapter.EventAssistantReply &&
				te.Event.Text == "echo:ping-ws" {
				sawEvent = true
			}
		}
	}

	// Stop daemon and ensure state file is cleaned up.
	if err := d.Stop(); err != nil {
		t.Fatalf("Daemon.Stop failed: %v", err)
	}
	if IsRunning() {
		t.Fatal("expected IsRunning() == false after Daemon.Stop()")
	}
}

func TestProxyWStoTCP(t *testing.T) {
	// Start a simple TCP echo server.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen tcp: %v", err)
	}
	defer ln.Close()

	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}(c)
		}
	}()

	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer ws.Close()
		_ = ProxyWStoTCP(r.Context(), ws, ln.Addr().String())
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	client, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial tunnel ws: %v", err)
	}
	defer client.Close()

	payload := []byte("hello through ws-to-tcp tunnel")
	if err := client.WriteMessage(websocket.BinaryMessage, payload); err != nil {
		t.Fatalf("write ws message: %v", err)
	}
	_ = client.SetReadDeadline(time.Now().Add(2 * time.Second))
	msgType, got, err := client.ReadMessage()
	if err != nil {
		t.Fatalf("read ws message: %v", err)
	}
	if msgType != websocket.BinaryMessage || !bytes.Equal(got, payload) {
		t.Fatalf("expected echoed %q, got type=%d data=%q", payload, msgType, got)
	}
}
