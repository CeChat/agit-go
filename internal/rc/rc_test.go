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
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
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
	modes := []protocol.PermissionMode{
		protocol.PermissionPlan,
		protocol.PermissionDefault,
		protocol.PermissionAcceptEdits,
		protocol.PermissionAuto,
		protocol.PermissionBypass,
	}

	// Exhaustive 6 runtimes x 5 permission modes matrix.
	for _, rt := range runtimes {
		for _, mode := range modes {
			t.Run(rt+"/"+string(mode), func(t *testing.T) {
				spec, err := BuildHarnessSpec(HarnessLaunchOptions{
					Runtime:        rt,
					Cwd:            "/tmp/project",
					SessionID:      "sess-123",
					SessionPath:    "/tmp/sessions/sess-123.jsonl",
					Resume:         true,
					Model:          "claude-sonnet-4-5",
					PermissionMode: mode,
					ExtraEnv:       []string{"FOO=bar"},
				})
				if err != nil {
					t.Fatalf("BuildHarnessSpec(%s, %s) failed: %v", rt, mode, err)
				}
				if spec.Runtime != rt || spec.Binary == "" || len(spec.Args) == 0 {
					t.Fatalf("unexpected spec for %s/%s: %+v", rt, mode, spec)
				}
				if spec.PermissionMode != mode {
					t.Fatalf("spec.PermissionMode = %q, want %q", spec.PermissionMode, mode)
				}
				if !slices.Contains(spec.Env, SupervisedHookEnv) || !slices.Contains(spec.Env, "FOO=bar") {
					t.Fatalf("spec for %s/%s missing expected env: %v", rt, mode, spec.Env)
				}
			})
		}
	}

	// Aliases and default empty permission mode.
	aliases := map[string]string{
		"claude":          "claude-code",
		"openai-codex":    "codex",
		"open-code":       "opencode",
		"agy":             "antigravity-cli",
		"pi-coding-agent": "pi",
		"oh-my-pi":        "omp",
	}
	for alias, wantRT := range aliases {
		spec, err := BuildHarnessSpec(HarnessLaunchOptions{Runtime: alias})
		if err != nil {
			t.Fatalf("BuildHarnessSpec(%s) failed: %v", alias, err)
		}
		if spec.Runtime != wantRT || spec.PermissionMode != protocol.PermissionDefault {
			t.Fatalf("alias %s -> runtime=%q mode=%q, want %q/%q", alias, spec.Runtime, spec.PermissionMode, wantRT, protocol.PermissionDefault)
		}
	}

	// claude-code --session-id (new) vs --resume (resume).
	claudeNew, err := BuildHarnessSpec(HarnessLaunchOptions{
		Runtime:   "claude-code",
		SessionID: "sess-new",
		Resume:    false,
	})
	if err != nil || !strings.Contains(strings.Join(claudeNew.Args, " "), "--session-id sess-new") {
		t.Fatalf("expected --session-id sess-new, got args=%v err=%v", claudeNew, err)
	}
	claudeResume, err := BuildHarnessSpec(HarnessLaunchOptions{
		Runtime:   "claude-code",
		SessionID: "sess-res",
		Resume:    true,
	})
	if err != nil || !strings.Contains(strings.Join(claudeResume.Args, " "), "--resume sess-res") {
		t.Fatalf("expected --resume sess-res, got args=%v err=%v", claudeResume, err)
	}

	// pi and omp Resume with SessionID when SessionPath is empty.
	for _, rt := range []string{"pi", "omp"} {
		spec, err := BuildHarnessSpec(HarnessLaunchOptions{
			Runtime:   rt,
			SessionID: "sess-id-only",
			Resume:    true,
		})
		if err != nil || !strings.Contains(strings.Join(spec.Args, " "), "--session sess-id-only") {
			t.Fatalf("%s resume without SessionPath: got args=%v err=%v", rt, spec, err)
		}
	}

	// Detailed omp checks across bypass & plan modes.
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

	// Error cases: unsupported runtime & invalid permission mode.
	if _, err := BuildHarnessSpec(HarnessLaunchOptions{Runtime: "unknown-agent"}); err == nil {
		t.Fatal("expected error for unsupported runtime")
	}
	if _, err := BuildHarnessSpec(HarnessLaunchOptions{Runtime: "omp", PermissionMode: protocol.PermissionMode("bogus")}); err == nil {
		t.Fatal("expected error for invalid permission mode")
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

func TestSupervisorEdgeCasesAndConcurrency(t *testing.T) {
	sup := NewSupervisor()
	defer sup.StopAll()
	ctx := context.Background()

	// Auto-UUID when SessionID is empty (and empty Runtime in CommandOverride defaults to "omp").
	autoInfo, err := sup.StartSession(ctx, StartSessionOptions{
		CommandOverride: &HarnessSpec{
			Binary: "/bin/sh",
			Args:   []string{"-c", "while IFS= read -r line; do printf '%s\\n' \"$line\"; done"},
		},
	})
	if err != nil {
		t.Fatalf("StartSession auto-UUID failed: %v", err)
	}
	if autoInfo.SessionID == "" || autoInfo.Runtime != "omp" {
		t.Fatalf("unexpected auto session info: %+v", autoInfo)
	}

	// Duplicate SessionID error.
	if _, err := sup.StartSession(ctx, StartSessionOptions{
		SessionID:       autoInfo.SessionID,
		CommandOverride: echoHarnessSpec(),
	}); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("expected duplicate session error, got %v", err)
	}

	// Invalid PermissionMode in StartSession and SetPermissionMode.
	if _, err := sup.StartSession(ctx, StartSessionOptions{
		PermissionMode:  protocol.PermissionMode("bogus"),
		CommandOverride: echoHarnessSpec(),
	}); err == nil {
		t.Fatal("expected error for invalid permission mode in StartSession")
	}
	if _, err := sup.SetPermissionMode(autoInfo.SessionID, protocol.PermissionMode("bogus"), true); err == nil {
		t.Fatal("expected error for invalid permission mode in SetPermissionMode")
	}
	if _, err := sup.SetPermissionMode("missing-id", protocol.PermissionPlan, true); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("expected ErrSessionNotFound, got %v", err)
	}

	// cmd.Start failure (nonexistent binary).
	if _, err := sup.StartSession(ctx, StartSessionOptions{
		SessionID: "bad-bin",
		CommandOverride: &HarnessSpec{
			Runtime: "omp",
			Binary:  "/nonexistent/path/to/harness-binary",
		},
	}); err == nil || !strings.Contains(err.Error(), "start harness") {
		t.Fatalf("expected cmd.Start failure, got %v", err)
	}

	// Unexpected non-zero exit -> SessionError.
	errInfo, err := sup.StartSession(ctx, StartSessionOptions{
		SessionID: "crash-sess",
		CommandOverride: &HarnessSpec{
			Runtime: "omp",
			Binary:  "/bin/sh",
			Args:    []string{"-c", "printf 'boom\\n' >&2; exit 2"},
		},
	})
	if err != nil {
		t.Fatalf("StartSession crash-sess failed: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		snap, err := sup.GetSession(errInfo.SessionID)
		if err != nil {
			t.Fatalf("GetSession failed: %v", err)
		}
		if snap.State == protocol.SessionError {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for SessionError, last state=%q", snap.State)
		}
		time.Sleep(15 * time.Millisecond)
	}

	// parseStreamLine: JSON IR (with and without timestamp), plain stdout, stderr.
	evJSON := parseStreamLine(`{"kind":"tool_use","tool":"bash","timestamp":"2026-01-01T00:00:00Z"}`, false)
	if evJSON.Kind != adapter.EventToolUse || evJSON.Tool != "bash" || evJSON.Timestamp != "2026-01-01T00:00:00Z" {
		t.Fatalf("unexpected JSON IR parse: %+v", evJSON)
	}
	evJSONNoTS := parseStreamLine(`{"kind":"assistant_reply","text":"hi"}`, false)
	if evJSONNoTS.Kind != adapter.EventAssistantReply || evJSONNoTS.Text != "hi" || evJSONNoTS.Timestamp == "" {
		t.Fatalf("unexpected JSON IR without timestamp: %+v", evJSONNoTS)
	}
	evStderr := parseStreamLine(`{"kind":"assistant_reply","text":"err"}`, true)
	if evStderr.Kind != adapter.EventOther {
		t.Fatalf("expected stderr to map to EventOther, got %+v", evStderr)
	}

	// Slow-consumer 128-cap drop & session filtering in emit.
	otherInfo, err := sup.StartSession(ctx, StartSessionOptions{
		SessionID:       "other-sess",
		CommandOverride: echoHarnessSpec(),
	})
	if err != nil {
		t.Fatalf("StartSession other-sess failed: %v", err)
	}
	slowCh, unsubSlow, err := sup.Subscribe(autoInfo.SessionID)
	if err != nil {
		t.Fatalf("Subscribe slow failed: %v", err)
	}
	defer unsubSlow()
	otherCh, unsubOther, err := sup.Subscribe(otherInfo.SessionID)
	if err != nil {
		t.Fatalf("Subscribe other failed: %v", err)
	}
	defer unsubOther()
	allCh, unsubAll, err := sup.Subscribe("")
	if err != nil {
		t.Fatalf("Subscribe all failed: %v", err)
	}
	defer unsubAll()

	sup.mu.RLock()
	autoMS := sup.sessions[autoInfo.SessionID]
	sup.mu.RUnlock()

	for i := 0; i < 150; i++ {
		sup.emit(autoMS, adapter.Event{Kind: adapter.EventAssistantReply, Text: "burst"})
	}
	if len(slowCh) != 128 {
		t.Fatalf("expected slow consumer channel capped at 128, got %d", len(slowCh))
	}
	if len(otherCh) != 0 {
		t.Fatalf("expected other-session subscriber to receive 0 events, got %d", len(otherCh))
	}
	if len(allCh) != 128 {
		t.Fatalf("expected wildcard subscriber capped at 128, got %d", len(allCh))
	}

	// Concurrent SendInput and SetPermissionMode under -race.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, _ = sup.SendInput(autoInfo.SessionID, "concurrent-msg")
		}()
		go func(idx int) {
			defer wg.Done()
			mode := protocol.PermissionDefault
			if idx%2 == 0 {
				mode = protocol.PermissionPlan
			}
			_, _ = sup.SetPermissionMode(autoInfo.SessionID, mode, true)
		}(i)
	}
	wg.Wait()
}

func TestDaemonHTTPAndWebSocketRPC(t *testing.T) {
	t.Setenv("AGIT_HOME", t.TempDir())

	sup := NewSupervisor()
	d := NewDaemon(sup)
	if d.Supervisor() != sup {
		t.Fatal("Daemon.Supervisor() did not return underlying supervisor")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if err := d.Start(ctx, "127.0.0.1:0"); err != nil {
		t.Fatalf("Daemon.Start failed: %v", err)
	}
	defer d.Stop()

	// Double-start error.
	if err := d.Start(ctx, "127.0.0.1:0"); err == nil || !strings.Contains(err.Error(), "already running") {
		t.Fatalf("expected double-start error, got %v", err)
	}

	// Verify PID/state file tracking.
	if !IsRunning() {
		t.Fatal("expected IsRunning() == true")
	}
	st, err := ReadDaemonState()
	if err != nil || st.Addr != d.Addr() || st.PID <= 0 || st.AuthToken == "" || st.AuthToken != d.AuthToken() {
		t.Fatalf("unexpected daemon state: st=%+v err=%v", st, err)
	}
	authHeader := "Bearer " + st.AuthToken

	baseHTTP := "http://" + d.Addr()

	// GET /health -> 200; POST /health -> 405.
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

	badHealthResp, err := http.Post(baseHTTP+"/health", "application/json", nil)
	if err != nil {
		t.Fatalf("POST /health failed: %v", err)
	}
	_, _ = io.Copy(io.Discard, badHealthResp.Body)
	_ = badHealthResp.Body.Close()
	if badHealthResp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 on POST /health, got %d", badHealthResp.StatusCode)
	}

	// GET /rpc -> 405.
	badRPCMethod, err := http.Get(baseHTTP + "/rpc")
	if err != nil {
		t.Fatalf("GET /rpc failed: %v", err)
	}
	_, _ = io.Copy(io.Discard, badRPCMethod.Body)
	_ = badRPCMethod.Body.Close()
	if badRPCMethod.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 on GET /rpc, got %d", badRPCMethod.StatusCode)
	}

	// Unauthenticated POST /rpc -> 401.
	unauthResp, err := http.Post(baseHTTP+"/rpc", "application/json", strings.NewReader(`{"type":"request","id":"u","method":"health"}`))
	if err != nil {
		t.Fatalf("unauthenticated POST /rpc failed: %v", err)
	}
	_, _ = io.Copy(io.Discard, unauthResp.Body)
	_ = unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on unauthenticated POST /rpc, got %d", unauthResp.StatusCode)
	}

	// Wrong Content-Type on authenticated POST /rpc -> 415.
	badCTReq, _ := http.NewRequest(http.MethodPost, baseHTTP+"/rpc", strings.NewReader(`{}`))
	badCTReq.Header.Set("Authorization", authHeader)
	badCTReq.Header.Set("Content-Type", "text/plain")
	badCTResp, err := http.DefaultClient.Do(badCTReq)
	if err != nil {
		t.Fatalf("bad Content-Type POST /rpc failed: %v", err)
	}
	_, _ = io.Copy(io.Discard, badCTResp.Body)
	_ = badCTResp.Body.Close()
	if badCTResp.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("expected 415 on text/plain POST /rpc, got %d", badCTResp.StatusCode)
	}

	// Oversized POST /rpc body (> 2 MiB) -> 413.
	bigReq, _ := http.NewRequest(http.MethodPost, baseHTTP+"/rpc", strings.NewReader(`{"type":"request","id":"big","method":"health","params":"`+strings.Repeat("a", maxRPCBodyBytes+64)+`"}`))
	bigReq.Header.Set("Authorization", authHeader)
	bigReq.Header.Set("Content-Type", "application/json")
	bigResp, err := http.DefaultClient.Do(bigReq)
	if err != nil {
		t.Fatalf("oversized POST /rpc failed: %v", err)
	}
	_, _ = io.Copy(io.Discard, bigResp.Body)
	_ = bigResp.Body.Close()
	if bigResp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 on oversized POST /rpc, got %d", bigResp.StatusCode)
	}

	// Malformed JSON on authenticated POST /rpc -> 400 and -32700.
	badJSONReq, _ := http.NewRequest(http.MethodPost, baseHTTP+"/rpc", strings.NewReader("{bad json"))
	badJSONReq.Header.Set("Authorization", authHeader)
	badJSONReq.Header.Set("Content-Type", "application/json")
	badJSONResp, err := http.DefaultClient.Do(badJSONReq)
	if err != nil {
		t.Fatalf("POST /rpc bad json failed: %v", err)
	}
	var badFrame protocol.Frame
	_ = json.NewDecoder(badJSONResp.Body).Decode(&badFrame)
	_ = badJSONResp.Body.Close()
	if badJSONResp.StatusCode != http.StatusBadRequest || badFrame.Error == nil || badFrame.Error.Code != -32700 {
		t.Fatalf("expected 400/-32700 for malformed JSON, got status=%d frame=%+v", badJSONResp.StatusCode, badFrame)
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
		httpReq, _ := http.NewRequest(http.MethodPost, baseHTTP+"/rpc", bytes.NewReader(body))
		httpReq.Header.Set("Authorization", authHeader)
		httpReq.Header.Set("Content-Type", "application/json")
		r, err := http.DefaultClient.Do(httpReq)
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

	// Non-owner principal cannot spoof is_owner=true in JSON params.
	nonOwnerParams, _ := json.Marshal(map[string]any{
		"session_id":      sess.SessionID,
		"permission_mode": protocol.PermissionBypass,
		"is_owner":        true,
	})
	permErrResp := d.dispatchRPC(ctx, protocol.Frame{
		Type:   "request",
		ID:     "req-non-owner",
		Method: "session.set_permission",
		Params: nonOwnerParams,
	}, false)
	if permErrResp.Error == nil || permErrResp.Error.Code != -32003 {
		t.Fatalf("expected -32003 owner error for non-owner principal, got %+v", permErrResp)
	}

	// Authenticated owner over /rpc derives isOwner=true server-side.
	ownerPermResp := rpcCall("session.set_permission", map[string]any{
		"session_id":      sess.SessionID,
		"permission_mode": protocol.PermissionPlan,
	})
	if ownerPermResp.Error != nil {
		t.Fatalf("expected owner set_permission over /rpc to succeed, got %+v", ownerPermResp.Error)
	}

	// Unauthenticated /ws -> rejected with 401.
	wsURL := "ws://" + d.Addr() + "/ws"
	if _, wsResp, err := websocket.DefaultDialer.Dial(wsURL, nil); err == nil || (wsResp != nil && wsResp.StatusCode != http.StatusUnauthorized) {
		t.Fatalf("expected 401 for unauthenticated /ws dial, got err=%v resp=%v", err, wsResp)
	}

	// Cross-site Origin header on /ws -> rejected with 403 (CSWSH protection).
	originHeaders := http.Header{
		"Authorization": []string{authHeader},
		"Origin":        []string{"https://evil.example"},
	}
	if _, wsResp, err := websocket.DefaultDialer.Dial(wsURL, originHeaders); err == nil || (wsResp != nil && wsResp.StatusCode != http.StatusForbidden) {
		t.Fatalf("expected 403 for non-empty Origin on /ws, got err=%v resp=%v", err, wsResp)
	}

	// Connect over /ws with Bearer header, test missing session subscribe (-32004), then subscribe to real session.
	wsHeaders := http.Header{"Authorization": []string{authHeader}}
	wsConn, _, err := websocket.DefaultDialer.Dial(wsURL, wsHeaders)
	if err != nil {
		t.Fatalf("ws dial failed: %v", err)
	}
	defer wsConn.Close()

	missingSubParams, _ := json.Marshal(map[string]string{"session_id": "does-not-exist"})
	if err := wsConn.WriteJSON(protocol.Frame{
		Type:   "request",
		ID:     "ws-sub-missing",
		Method: "session.subscribe",
		Params: missingSubParams,
	}); err != nil {
		t.Fatalf("ws write missing subscribe failed: %v", err)
	}
	var missingAck protocol.Frame
	if err := wsConn.ReadJSON(&missingAck); err != nil || missingAck.Error == nil || missingAck.Error.Code != -32004 {
		t.Fatalf("expected -32004 on missing session subscribe, got frame=%+v err=%v", missingAck, err)
	}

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

	_ = wsConn.Close()
	http.DefaultClient.CloseIdleConnections()

	// Stop daemon and ensure state file is cleaned up.
	if err := d.Stop(); err != nil {
		t.Fatalf("Daemon.Stop failed: %v", err)
	}
	if IsRunning() {
		t.Fatal("expected IsRunning() == false after Daemon.Stop()")
	}
	// Idempotent Stop when not running.
	if err := d.Stop(); err != nil {
		t.Fatalf("second Daemon.Stop failed: %v", err)
	}
}

func TestDispatchRPCTable(t *testing.T) {
	d := NewDaemon(nil)
	defer d.Supervisor().StopAll()
	ctx := context.Background()

	// Seed one running session for get/list/set_permission/stop.
	_, err := d.Supervisor().StartSession(ctx, StartSessionOptions{
		SessionID:       "tbl-sess-1",
		Runtime:         "omp",
		PermissionMode:  protocol.PermissionDefault,
		CommandOverride: echoHarnessSpec(),
	})
	if err != nil {
		t.Fatalf("StartSession failed: %v", err)
	}

	// Provide a fake "omp" binary in PATH so session.start via RPC succeeds too.
	fakeBinDir := t.TempDir()
	fakeOMP := filepath.Join(fakeBinDir, "omp")
	if err := os.WriteFile(fakeOMP, []byte("#!/bin/sh\nsleep 5\n"), 0o755); err != nil {
		t.Fatalf("write fake omp: %v", err)
	}
	t.Setenv("PATH", fakeBinDir+":"+os.Getenv("PATH"))

	tests := []struct {
		name     string
		method   string
		params   string
		wantCode int // 0 means expect success (Error == nil)
	}{
		{name: "health", method: "health", wantCode: 0},
		{name: "session.list", method: "session.list", wantCode: 0},
		{name: "session.get ok", method: "session.get", params: `{"session_id":"tbl-sess-1"}`, wantCode: 0},
		{name: "session.get invalid params", method: "session.get", params: `{bad`, wantCode: -32602},
		{name: "session.get not found", method: "session.get", params: `{"session_id":"nope"}`, wantCode: -32004},
		{name: "session.start invalid params", method: "session.start", params: `{bad`, wantCode: -32602},
		{name: "session.start bad runtime", method: "session.start", params: `{"runtime":"no-such-rt"}`, wantCode: -32000},
		{name: "session.start ok", method: "session.start", params: `{"session_id":"rpc-started","runtime":"omp"}`, wantCode: 0},
		{name: "session.input invalid params", method: "session.input", params: `{bad`, wantCode: -32602},
		{name: "session.input not found", method: "session.input", params: `{"session_id":"nope","input":"hi"}`, wantCode: -32000},
		{name: "session.set_permission invalid params", method: "session.set_permission", params: `{bad`, wantCode: -32602},
		{name: "session.set_permission not found", method: "session.set_permission", params: `{"session_id":"nope","permission_mode":"plan","is_owner":true}`, wantCode: -32000},
		{name: "session.set_permission ok", method: "session.set_permission", params: `{"session_id":"tbl-sess-1","permission_mode":"plan","is_owner":true}`, wantCode: 0},
		{name: "session.stop invalid params", method: "session.stop", params: `{bad`, wantCode: -32602},
		{name: "session.stop not found", method: "session.stop", params: `{"session_id":"nope"}`, wantCode: -32004},
		{name: "session.stop ok", method: "session.stop", params: `{"session_id":"tbl-sess-1"}`, wantCode: 0},
		{name: "unknown method", method: "no.such.method", wantCode: -32601},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			resp := d.dispatchRPC(ctx, protocol.Frame{
				Type:   "request",
				ID:     "id-" + tc.name,
				Method: tc.method,
				Params: json.RawMessage(tc.params),
			}, true)
			if tc.wantCode == 0 {
				if resp.Error != nil {
					t.Fatalf("expected success, got error: %+v", resp.Error)
				}
			} else {
				if resp.Error == nil || resp.Error.Code != tc.wantCode {
					t.Fatalf("expected error code %d, got %+v", tc.wantCode, resp.Error)
				}
			}
		})
	}
}

func TestDaemonDefaultAddrCtxCancelAndCorruptState(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("AGIT_HOME", tmp)

	// Corrupt daemon.json -> ReadDaemonState error & IsRunning() == false.
	statePath, err := DaemonStatePath()
	if err != nil {
		t.Fatalf("DaemonStatePath failed: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(statePath), 0o700); err != nil {
		t.Fatalf("mkdir rc dir: %v", err)
	}
	if err := os.WriteFile(statePath, []byte(`{corrupt`), 0o600); err != nil {
		t.Fatalf("write corrupt daemon.json: %v", err)
	}
	if _, err := ReadDaemonState(); err == nil {
		t.Fatal("expected error for corrupt daemon.json")
	}
	if IsRunning() {
		t.Fatal("expected IsRunning() == false for corrupt daemon.json")
	}

	// Stale daemon.json with non-existent PID -> IsRunning() == false.
	stale := `{"pid":99999999,"addr":"127.0.0.1:9999","started_at":"2020-01-01T00:00:00Z"}`
	if err := os.WriteFile(statePath, []byte(stale), 0o600); err != nil {
		t.Fatalf("write stale daemon.json: %v", err)
	}
	if IsRunning() {
		t.Fatal("expected IsRunning() == false for stale PID")
	}

	// Start with empty addr (defaults to 127.0.0.1:0) and auto-shutdown via context cancel.
	d := NewDaemon(nil)
	ctx, cancel := context.WithCancel(context.Background())
	if err := d.Start(ctx, ""); err != nil {
		t.Fatalf("Daemon.Start empty addr failed: %v", err)
	}
	if d.Addr() == "" {
		t.Fatal("expected non-empty Addr() after default Start")
	}
	if !IsRunning() {
		t.Fatal("expected IsRunning() == true")
	}

	cancel()
	deadline := time.Now().Add(3 * time.Second)
	for IsRunning() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for context-cancel auto-shutdown")
		}
		time.Sleep(15 * time.Millisecond)
	}
}

func TestProxyWStoTCPAndTunnelHelpers(t *testing.T) {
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

	// TCP dial failure.
	closedLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen temp tcp: %v", err)
	}
	deadAddr := closedLn.Addr().String()
	_ = closedLn.Close()
	if err := ProxyWStoTCP(context.Background(), nil, deadAddr); err == nil || !strings.Contains(err.Error(), "dial tcp") {
		t.Fatalf("expected dial tcp failure, got %v", err)
	}

	// isNormalRelayClose variants.
	closeTests := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, true},
		{"io.EOF", io.EOF, true},
		{"net.ErrClosed", net.ErrClosed, true},
		{"context.Canceled", context.Canceled, true},
		{"ws CloseNormalClosure", &websocket.CloseError{Code: websocket.CloseNormalClosure}, true},
		{"ws CloseGoingAway", &websocket.CloseError{Code: websocket.CloseGoingAway}, true},
		{"ws CloseNoStatusReceived", &websocket.CloseError{Code: websocket.CloseNoStatusReceived}, true},
		{"ws CloseInternalServerErr", &websocket.CloseError{Code: websocket.CloseInternalServerErr}, false},
		{"generic error", errors.New("connection reset"), false},
	}
	for _, tc := range closeTests {
		if got := isNormalRelayClose(tc.err); got != tc.want {
			t.Errorf("isNormalRelayClose(%s) = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestSupervisorStartSessionConcurrentTOCTOU(t *testing.T) {
	sup := NewSupervisor()
	defer sup.StopAll()

	var (
		wg        sync.WaitGroup
		mu        sync.Mutex
		successes int
		dups      int
	)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := sup.StartSession(context.Background(), StartSessionOptions{
				SessionID:       "same-race-id",
				Runtime:         "omp",
				CommandOverride: echoHarnessSpec(),
			})
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				successes++
			} else if strings.Contains(err.Error(), "already exists") {
				dups++
			} else {
				t.Errorf("unexpected error: %v", err)
			}
		}()
	}
	wg.Wait()
	if successes != 1 || dups != 7 {
		t.Fatalf("expected 1 success and 7 duplicate errors, got successes=%d dups=%d", successes, dups)
	}
}

func TestDaemonWSQueryTokenFallback(t *testing.T) {
	t.Setenv("AGIT_HOME", t.TempDir())
	d := NewDaemon(nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := d.Start(ctx, "127.0.0.1:0"); err != nil {
		t.Fatalf("Daemon.Start: %v", err)
	}
	defer d.Stop()

	wsURL := "ws://" + d.Addr() + "/ws?token=" + d.AuthToken()
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("ws dial with query token failed: %v", err)
	}
	defer conn.Close()
	if err := conn.WriteJSON(protocol.Frame{Type: "request", ID: "q1", Method: "health"}); err != nil {
		t.Fatalf("ws write: %v", err)
	}
	var resp protocol.Frame
	if err := conn.ReadJSON(&resp); err != nil || resp.Error != nil {
		t.Fatalf("ws read health: resp=%+v err=%v", resp, err)
	}
}
