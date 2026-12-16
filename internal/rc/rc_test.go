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

func TestGrantsValidationAndPersistence(t *testing.T) {
	for _, ok := range []string{"git", "cargo", "npm", "make", "go", "python3", "clang++"} {
		if !IsBareCommandName(ok) {
			t.Errorf("IsBareCommandName(%q) = false, want true", ok)
		}
	}
	for _, bad := range []string{"", " git", "git ", "/usr/bin/curl", "./x", "../x", ".hidden", "sh -c 'curl x'", "git;curl", "git|sh", "git$(x)", "a/b"} {
		if IsBareCommandName(bad) {
			t.Errorf("IsBareCommandName(%q) = true, want false", bad)
		}
	}

	home := t.TempDir()
	t.Setenv("AGIT_HOME", home)

	gs := NewGrantStore("")
	cmds, err := gs.Grant("ws-1", "cargo")
	if err != nil || len(cmds) != 1 || cmds[0] != "cargo" {
		t.Fatalf("Grant failed: cmds=%v err=%v", cmds, err)
	}
	if !gs.IsGranted("ws-1", "cargo") || gs.IsGranted("ws-1", "rm") {
		t.Fatal("unexpected IsGranted state")
	}

	// Reload from disk and verify persistence.
	gs2 := NewGrantStore("")
	if !gs2.IsGranted("ws-1", "cargo") {
		t.Fatal("expected cargo grant to persist across reload")
	}

	existed, rem, err := gs2.Ungrant("ws-1", "cargo")
	if err != nil || !existed || len(rem) != 0 {
		t.Fatalf("Ungrant failed: existed=%v rem=%v err=%v", existed, rem, err)
	}
}

func TestDaemonUnixIPCAndAllRCRPCs(t *testing.T) {
	home := t.TempDir()
	t.Setenv("AGIT_HOME", home)

	d := NewDaemon(nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := d.Start(ctx, "127.0.0.1:0"); err != nil {
		t.Fatalf("Daemon.Start: %v", err)
	}
	defer func() { _ = d.Stop() }()

	sockPath := d.SocketPath()
	if sockPath == "" {
		t.Fatal("expected non-empty SocketPath")
	}
	// On Unix, verify 0600 permissions on the control socket.
	if info, err := os.Stat(sockPath); err == nil {
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("control socket permissions = %o, want 0600", perm)
		}
	}

	// Verify SUN_PATH_MAX fallback produces a short deterministic path.
	deepDir := filepath.Join(home, strings.Repeat("nested-dir-", 12))
	fallback := ControlSocketPathFor(deepDir)
	if len(fallback) > 100 {
		t.Fatalf("expected fallback socket path <= 100 bytes, got %d (%q)", len(fallback), fallback)
	}

	// 1. Upstream ControlProtocol over Unix IPC.
	ctrlReply, err := IPCControl(ctx, sockPath, protocol.ControlRequest{Op: "status"})
	if err != nil || ctrlReply.Reply != "status" || ctrlReply.Status == nil || ctrlReply.Status.PID != os.Getpid() {
		t.Fatalf("unexpected IPCControl status reply: reply=%+v err=%v", ctrlReply, err)
	}

	// Helper to call RPC over Unix IPC.
	callIPC := func(method string, params any) protocol.Frame {
		t.Helper()
		var rawParams json.RawMessage
		if params != nil {
			b, err := json.Marshal(params)
			if err != nil {
				t.Fatalf("marshal params: %v", err)
			}
			rawParams = b
		}
		resp, err := IPCRequest(ctx, sockPath, protocol.Frame{
			Type:   "request",
			ID:     "ipc-" + method,
			Method: method,
			Params: rawParams,
		})
		if err != nil {
			t.Fatalf("IPCRequest(%s): %v", method, err)
		}
		return *resp
	}

	// 2. local RPC
	localResp := callIPC(protocol.MethodLocal, nil)
	if localResp.Error != nil || !strings.Contains(string(localResp.Result), `"running":true`) {
		t.Fatalf("unexpected local RPC response: %+v", localResp)
	}

	// 3. sources RPC (add -> list -> remove)
	srcAdd := callIPC(protocol.MethodSources, protocol.SourcesParams{
		Action:   "add",
		SourceID: "src-codex",
		Runtime:  "codex",
		HomePath: "/tmp/codex-home",
	})
	if srcAdd.Error != nil || !strings.Contains(string(srcAdd.Result), `"src-codex"`) {
		t.Fatalf("sources add failed: %+v", srcAdd)
	}
	srcRm := callIPC(protocol.MethodSources, protocol.SourcesParams{Action: "remove", SourceID: "src-codex"})
	if srcRm.Error != nil || strings.Contains(string(srcRm.Result), `"src-codex"`) {
		t.Fatalf("sources remove failed: %+v", srcRm)
	}

	// 4. grant / grants / ungrant RPCs
	gResp := callIPC(protocol.MethodGrant, protocol.GrantParams{WorkspaceID: "ws-alpha", Command: "git"})
	if gResp.Error != nil || !strings.Contains(string(gResp.Result), `"git"`) {
		t.Fatalf("grant RPC failed: %+v", gResp)
	}
	gsResp := callIPC(protocol.MethodGrants, protocol.GrantsParams{WorkspaceID: "ws-alpha"})
	if gsResp.Error != nil || !strings.Contains(string(gsResp.Result), `"git"`) {
		t.Fatalf("grants RPC failed: %+v", gsResp)
	}

	// 5. approval.request + approval.decide (operator allowed for granted command, denied for ungranted).
	apGranted := callIPC(protocol.MethodApprovalRequest, protocol.ApprovalRequest{
		ApprovalID:  "appr-git",
		SessionID:   "sess-1",
		TurnID:      "turn-1",
		WorkspaceID: "ws-alpha",
		Kind:        protocol.ApprovalKindExec,
		Tool:        "Bash",
		Summary:     "git status",
	})
	if apGranted.Error != nil || !strings.Contains(string(apGranted.Result), `"requires_owner":false`) {
		t.Fatalf("expected granted git command to not require owner: %+v", apGranted)
	}
	decOp := d.dispatchRPC(ctx, protocol.Frame{
		Type:   "request",
		ID:     "dec-1",
		Method: protocol.MethodApprovalDecide,
		Params: json.RawMessage(`{"approval_id":"appr-git","session_id":"sess-1","decision":"allow","scope":"once"}`),
	}, false)
	if decOp.Error != nil {
		t.Fatalf("expected operator to allow granted command, got error: %+v", decOp.Error)
	}

	apUngranted := callIPC(protocol.MethodApprovalRequest, protocol.ApprovalRequest{
		ApprovalID:  "appr-rm",
		SessionID:   "sess-1",
		TurnID:      "turn-1",
		WorkspaceID: "ws-alpha",
		Kind:        protocol.ApprovalKindExec,
		Tool:        "Bash",
		Summary:     "rm -rf /tmp/foo",
	})
	if apUngranted.Error != nil || !strings.Contains(string(apUngranted.Result), `"requires_owner":true`) {
		t.Fatalf("expected ungranted rm command to require owner: %+v", apUngranted)
	}
	decOpBlocked := d.dispatchRPC(ctx, protocol.Frame{
		Type:   "request",
		ID:     "dec-2",
		Method: protocol.MethodApprovalDecide,
		Params: json.RawMessage(`{"approval_id":"appr-rm","session_id":"sess-1","decision":"allow"}`),
	}, false)
	if decOpBlocked.Error == nil || decOpBlocked.Error.Code != -32003 {
		t.Fatalf("expected -32003 ErrOwnerRequired for non-owner allow, got %+v", decOpBlocked)
	}
	decOwner := callIPC(protocol.MethodApprovalDecide, protocol.ApprovalResponse{
		ApprovalID: "appr-rm",
		SessionID:  "sess-1",
		Decision:   protocol.ApprovalDeny,
	})
	if decOwner.Error != nil {
		t.Fatalf("owner deny failed: %+v", decOwner)
	}

	// 6. land RPC
	landResp := callIPC(protocol.MethodLand, protocol.LandParams{
		Slug:    "alice/demo",
		AgentID: "agent-uuid-1",
		Branch:  "agit-1",
		Runtime: "claude-code",
		Session: "sess-land-1",
		Cwd:     home,
	})
	if landResp.Error != nil || !strings.Contains(string(landResp.Result), `"landed":true`) {
		t.Fatalf("land RPC failed: %+v", landResp)
	}

	// 7. cloud + revoke RPCs
	cloudResp := callIPC(protocol.MethodCloud, protocol.CloudParams{
		Action:   "enroll",
		HubURL:   "wss://hub.example.test/rc",
		DeviceID: "dev-test-1",
		Token:    "tok-123",
	})
	if cloudResp.Error != nil || !strings.Contains(string(cloudResp.Result), `"enrolled":true`) {
		t.Fatalf("cloud enroll failed: %+v", cloudResp)
	}
	revResp := callIPC(protocol.MethodRevoke, protocol.RevokeParams{DeviceID: "dev-test-1"})
	if revResp.Error != nil || !strings.Contains(string(revResp.Result), `"revoked":true`) {
		t.Fatalf("revoke RPC failed: %+v", revResp)
	}

	// 8. ungrant RPC
	ugResp := callIPC(protocol.MethodUngrant, protocol.GrantParams{WorkspaceID: "ws-alpha", Command: "git"})
	if ugResp.Error != nil || !strings.Contains(string(ugResp.Result), `"existed":true`) {
		t.Fatalf("ungrant RPC failed: %+v", ugResp)
	}
}

func TestTerminalPTYOpenInputResizeClose(t *testing.T) {
	tm := NewTerminalManager()
	defer tm.CloseAll()

	evCh, unsub := tm.Subscribe("")
	defer unsub()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	res, err := tm.Open(ctx, protocol.TerminalOpen{
		Shell: "/bin/sh",
		Cwd:   t.TempDir(),
		Cols:  80,
		Rows:  24,
	})
	if err != nil {
		t.Fatalf("TerminalManager.Open: %v", err)
	}
	if res.TerminalID == "" || tm.Count() != 1 {
		t.Fatalf("unexpected terminal open result: %+v (count=%d)", res, tm.Count())
	}

	if err := tm.Resize(protocol.TerminalResize{TerminalID: res.TerminalID, Cols: 100, Rows: 30}); err != nil {
		t.Fatalf("TerminalManager.Resize: %v", err)
	}

	if err := tm.Input(protocol.TerminalInput{TerminalID: res.TerminalID, Data: "echo PTY_OK_TOKEN\nexit 0\n"}); err != nil {
		t.Fatalf("TerminalManager.Input: %v", err)
	}

	var gotOutput, gotExit bool
	var outBuf strings.Builder
	deadline := time.After(4 * time.Second)
	for !(gotOutput && gotExit) {
		select {
		case ev := <-evCh:
			if ev.Output != nil && ev.Output.TerminalID == res.TerminalID {
				outBuf.WriteString(ev.Output.Data)
				if strings.Contains(outBuf.String(), "PTY_OK_TOKEN") {
					gotOutput = true
				}
			}
			if ev.Exited != nil && ev.Exited.TerminalID == res.TerminalID {
				gotExit = true
			}
		case <-deadline:
			t.Fatalf("timed out waiting for PTY output/exit (gotOutput=%v gotExit=%v buf=%q)", gotOutput, gotExit, outBuf.String())
		}
	}
}

func TestHubRelayClientAndTunnelManager(t *testing.T) {
	home := t.TempDir()
	t.Setenv("AGIT_HOME", home)

	d := NewDaemon(nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := d.Start(ctx, "127.0.0.1:0"); err != nil {
		t.Fatalf("Daemon.Start: %v", err)
	}
	defer func() { _ = d.Stop() }()

	// Mock Hub WebSocket server that verifies rc.register and sends a relayed health RPC.
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	relayVerified := make(chan error, 1)
	hubSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			relayVerified <- err
			return
		}
		defer conn.Close()

		var reg protocol.Frame
		if err := conn.ReadJSON(&reg); err != nil {
			relayVerified <- err
			return
		}
		if reg.Method != "rc.register" {
			relayVerified <- errors.New("expected rc.register frame, got " + reg.Method)
			return
		}
		if err := conn.WriteJSON(protocol.Frame{Type: "request", ID: "hub-1", Method: protocol.MethodHealth}); err != nil {
			relayVerified <- err
			return
		}
		var resp protocol.Frame
		if err := conn.ReadJSON(&resp); err != nil {
			relayVerified <- err
			return
		}
		if resp.ID != "hub-1" || resp.Error != nil || !strings.Contains(string(resp.Result), `"status":"ok"`) {
			relayVerified <- errors.New("unexpected relayed health response")
			return
		}
		relayVerified <- nil
		<-ctx.Done()
	}))
	defer hubSrv.Close()

	hubWS := "ws" + strings.TrimPrefix(hubSrv.URL, "http")
	connResp := d.dispatchRPC(ctx, protocol.Frame{
		Type:   "request",
		ID:     "cloud-conn",
		Method: protocol.MethodCloud,
		Params: json.RawMessage(`{"action":"connect","hub_url":"` + hubWS + `","device_id":"dev-relay","token":"secret"}`),
	}, true)
	if connResp.Error != nil || !strings.Contains(string(connResp.Result), `"connected":true`) {
		t.Fatalf("cloud connect failed: %+v", connResp)
	}

	select {
	case err := <-relayVerified:
		if err != nil {
			t.Fatalf("Hub relay verification failed: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for Hub relay handshake")
	}

	// Test TunnelManager via tunnel RPC (open -> list -> close).
	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen tcp: %v", err)
	}
	defer echoLn.Close()
	go func() {
		for {
			c, err := echoLn.Accept()
			if err != nil {
				return
			}
			go func(nc net.Conn) {
				defer nc.Close()
				_, _ = io.Copy(nc, nc)
			}(c)
		}
	}()

	tunWS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		for {
			if _, _, err := c.ReadMessage(); err != nil {
				return
			}
		}
	}))
	defer tunWS.Close()

	openTun := d.dispatchRPC(ctx, protocol.Frame{
		Type:   "request",
		ID:     "tun-open",
		Method: protocol.MethodTunnel,
		Params: json.RawMessage(`{"action":"open","tunnel_id":"tun-1","ws_url":"ws` + strings.TrimPrefix(tunWS.URL, "http") + `","target_tcp":"` + echoLn.Addr().String() + `"}`),
	}, true)
	if openTun.Error != nil || !strings.Contains(string(openTun.Result), `"tun-1"`) {
		t.Fatalf("tunnel open failed: %+v", openTun)
	}
	listTun := d.dispatchRPC(ctx, protocol.Frame{Type: "request", ID: "tun-list", Method: protocol.MethodTunnel}, true)
	if listTun.Error != nil || !strings.Contains(string(listTun.Result), `"tun-1"`) {
		t.Fatalf("tunnel list failed: %+v", listTun)
	}
	closeTun := d.dispatchRPC(ctx, protocol.Frame{
		Type:   "request",
		ID:     "tun-close",
		Method: protocol.MethodTunnel,
		Params: json.RawMessage(`{"action":"close","tunnel_id":"tun-1"}`),
	}, true)
	if closeTun.Error != nil || !strings.Contains(string(closeTun.Result), `"closed":true`) {
		t.Fatalf("tunnel close failed: %+v", closeTun)
	}
}

func TestBidirectionalHarnessAdapters(t *testing.T) {
	// 1. Claude stream-json adapter
	ca := NewClaudeStreamAdapter()
	in, err := ca.EncodeInput("fix the bug")
	if err != nil || !strings.Contains(string(in), `"type":"user"`) {
		t.Fatalf("claude EncodeInput: %s err=%v", string(in), err)
	}
	intr, _ := ca.EncodeInterrupt()
	if !strings.Contains(string(intr), `"subtype":"interrupt"`) {
		t.Fatalf("claude EncodeInterrupt: %s", string(intr))
	}
	apResp, _ := ca.EncodeApproval(protocol.ApprovalResponse{
		ApprovalID: "req-1",
		Decision:   protocol.ApprovalAllow,
		Scope:      protocol.ApprovalScopeSession,
	})
	if !strings.Contains(string(apResp), `"behavior":"allow"`) || !strings.Contains(string(apResp), `"acceptEdits"`) {
		t.Fatalf("claude EncodeApproval: %s", string(apResp))
	}
	_, appr, handled := ca.DecodeOutput(`{"type":"control_request","request_id":"req-9","request":{"subtype":"can_use_tool","tool_name":"Bash","input":{"command":"go test"}}}`)
	if !handled || appr == nil || appr.ApprovalID != "req-9" || appr.Tool != "Bash" {
		t.Fatalf("claude DecodeOutput approval: handled=%v appr=%+v", handled, appr)
	}
	evs, _, handled := ca.DecodeOutput(`{"type":"assistant","message":{"content":[{"type":"text","text":"done"},{"type":"tool_use","name":"Read","input":{"path":"a.go"}}]}}`)
	if !handled || len(evs) != 2 || evs[0].Kind != adapter.EventAssistantReply || evs[1].Kind != adapter.EventToolUse {
		t.Fatalf("claude DecodeOutput assistant: handled=%v evs=%+v", handled, evs)
	}

	// 2. Codex app-server adapter
	cx := NewCodexAppServerAdapter()
	cxIn1, _ := cx.EncodeInput("hello codex")
	if !strings.Contains(string(cxIn1), `"method":"turn/start"`) {
		t.Fatalf("codex start input: %s", string(cxIn1))
	}
	cx.DecodeOutput(`{"jsonrpc":"2.0","method":"turn/started","params":{"threadId":"th-1","turnId":"tu-1"}}`)
	cxIn2, _ := cx.EncodeInput("steer mid-turn")
	if !strings.Contains(string(cxIn2), `"method":"turn/steer"`) {
		t.Fatalf("codex steer input: %s", string(cxIn2))
	}
	cxApprOut, _ := cx.EncodeApproval(protocol.ApprovalResponse{ApprovalID: "7", Decision: protocol.ApprovalAllow, Scope: protocol.ApprovalScopeSession})
	if !strings.Contains(string(cxApprOut), `"acceptForSession"`) {
		t.Fatalf("codex EncodeApproval: %s", string(cxApprOut))
	}
	_, cxAppr, cxHandled := cx.DecodeOutput(`{"jsonrpc":"2.0","id":"7","method":"item/commandExecution/requestApproval","params":{"command":"cargo test","turnId":"tu-1"}}`)
	if !cxHandled || cxAppr == nil || cxAppr.ApprovalID != "7" || cxAppr.Kind != protocol.ApprovalKindExec {
		t.Fatalf("codex DecodeOutput approval: handled=%v appr=%+v", cxHandled, cxAppr)
	}

	// 3. OpenCode & Agy adapters
	oc := NewOpenCodeAdapter()
	if b, err := oc.EncodeInput("hi"); err != nil || !strings.Contains(string(b), `"type":"prompt"`) {
		t.Fatalf("opencode EncodeInput: %s err=%v", string(b), err)
	}
	if evs, _, ok := oc.DecodeOutput(`{"type":"text","part":{"text":"reply"}}`); !ok || len(evs) != 1 || evs[0].Text != "reply" {
		t.Fatalf("opencode DecodeOutput: ok=%v evs=%+v", ok, evs)
	}

	ag := NewAgyAdapter()
	if b, err := ag.EncodeInput("hi"); err != nil || !strings.Contains(string(b), `"type":"user_message"`) {
		t.Fatalf("agy EncodeInput: %s err=%v", string(b), err)
	}
	if evs, _, ok := ag.DecodeOutput(`{"type":"assistant","content":"agy-reply"}`); !ok || len(evs) != 1 || evs[0].Text != "agy-reply" {
		t.Fatalf("agy DecodeOutput: ok=%v evs=%+v", ok, evs)
	}

	// 4. Native Terminal Takeover adapter (real PTY)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	nt, err := NewNativeTerminalAdapter(ctx, PTYStartOptions{
		Shell: "/bin/sh",
		Args:  []string{"-c", "echo TAKEOVER_SUCCESS"},
		Cwd:   t.TempDir(),
	})
	if err != nil {
		t.Fatalf("NewNativeTerminalAdapter: %v", err)
	}
	defer nt.Close()
	buf := make([]byte, 4096)
	var out strings.Builder
	for {
		n, rerr := nt.ReadOutput(buf)
		if n > 0 {
			out.Write(buf[:n])
		}
		if rerr != nil {
			break
		}
	}
	code, _ := nt.Wait()
	if code != 0 || !strings.Contains(out.String(), "TAKEOVER_SUCCESS") {
		t.Fatalf("native terminal takeover failed: code=%d out=%q", code, out.String())
	}
}
