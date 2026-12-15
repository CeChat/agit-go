package rc

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/CeChat/agit-go/internal/protocol"
	"github.com/gorilla/websocket"
)

func TestDaemonStartBranchesAndShutdown(t *testing.T) {
	// 1. Default addr ("") + double-start + clean shutdown + idempotent second Stop.
	home := t.TempDir()
	t.Setenv("AGIT_HOME", home)

	d := NewDaemon(nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if err := d.Start(ctx, ""); err != nil {
		t.Fatalf("Start with default addr failed: %v", err)
	}
	if d.Addr() == "" {
		t.Fatal("expected non-empty bound address for default addr")
	}
	if err := d.Start(ctx, ""); err == nil || !strings.Contains(err.Error(), "already running") {
		t.Fatalf("expected already running error on double-start, got %v", err)
	}
	if !IsRunning() {
		t.Fatal("expected IsRunning() to be true while daemon is running")
	}

	// Non-WebSocket request to /ws hits upgrader.Upgrade error branch.
	resp, err := http.Get("http://" + d.Addr() + "/ws")
	if err != nil {
		t.Fatalf("GET /ws failed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode == http.StatusSwitchingProtocols {
		t.Fatal("expected non-101 status for plain HTTP request to /ws")
	}

	if err := d.Stop(); err != nil {
		t.Fatalf("clean Stop failed: %v", err)
	}
	// Second Stop should be a clean no-op.
	if err := d.Stop(); err != nil {
		t.Fatalf("second Stop failed: %v", err)
	}
	if IsRunning() {
		t.Fatal("expected IsRunning() to be false after Stop")
	}

	// 2. Listen conflict: bind a port first, then try to Start on the same addr.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	dConflict := NewDaemon(nil)
	if err := dConflict.Start(ctx, ln.Addr().String()); err == nil || !strings.Contains(err.Error(), "listen") {
		t.Fatalf("expected listen conflict error, got %v", err)
	}

	// 3. WriteStateFile failure during Start (make $AGIT_HOME/rc a regular file).
	badHome := t.TempDir()
	t.Setenv("AGIT_HOME", badHome)
	if err := os.WriteFile(filepath.Join(badHome, "rc"), []byte("blocker"), 0o600); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	dStateErr := NewDaemon(nil)
	if err := dStateErr.Start(ctx, "127.0.0.1:0"); err == nil || !strings.Contains(err.Error(), "write daemon state") {
		t.Fatalf("expected write daemon state error, got %v", err)
	}

	// 4. DaemonStatePath failure during Start/ReadDaemonState when AGIT_HOME and HOME are unset.
	if runtime.GOOS == "linux" {
		t.Setenv("AGIT_HOME", "")
		t.Setenv("HOME", "")
		if _, err := DaemonStatePath(); err == nil {
			t.Fatal("expected DaemonStatePath error when HOME and AGIT_HOME are empty")
		}
		if _, err := ReadDaemonState(); err == nil {
			t.Fatal("expected ReadDaemonState error when HOME and AGIT_HOME are empty")
		}
		dNoHome := NewDaemon(nil)
		if err := dNoHome.Start(ctx, "127.0.0.1:0"); err == nil {
			t.Fatal("expected Start error when DaemonStatePath fails")
		}
	}

	// 5. rpcOKFrame marshal error branch.
	errFrame := rpcOKFrame("req-bad", make(chan int))
	if errFrame.Error == nil || errFrame.Error.Code != -32603 {
		t.Fatalf("expected -32603 marshal error frame, got %+v", errFrame)
	}
}

func TestSupervisorListSessionsSortingAndBranches(t *testing.T) {
	sup := NewSupervisor()
	defer sup.StopAll()

	ctx := context.Background()

	// Start two real sessions sequentially so their StartedAt timestamps differ.
	s1, err := sup.StartSession(ctx, StartSessionOptions{
		SessionID: "sess-z-first",
		Runtime:   "omp",
		CommandOverride: &HarnessSpec{
			Binary: "sh",
			Args:   []string{"-c", "sleep 5"},
		},
	})
	if err != nil {
		t.Fatalf("StartSession s1: %v", err)
	}
	time.Sleep(5 * time.Millisecond)
	s2, err := sup.StartSession(ctx, StartSessionOptions{
		SessionID: "sess-a-second",
		Runtime:   "codex",
		CommandOverride: &HarnessSpec{
			Binary: "sh",
			Args:   []string{"-c", "sleep 5"},
		},
	})
	if err != nil {
		t.Fatalf("StartSession s2: %v", err)
	}

	// Inject two synthetic sessions with identical StartedAt to cover tie-breaking by SessionID.
	sameTS := "2026-01-01T00:00:00Z"
	sup.mu.Lock()
	sup.sessions["tie-b"] = &managedSession{
		info: protocol.SessionInfo{
			SessionID: "tie-b",
			Runtime:   "pi",
			State:     protocol.SessionStopped,
			StartedAt: sameTS,
		},
		done: make(chan struct{}),
	}
	close(sup.sessions["tie-b"].done)
	sup.sessions["tie-a"] = &managedSession{
		info: protocol.SessionInfo{
			SessionID: "tie-a",
			Runtime:   "pi",
			State:     protocol.SessionStopped,
			StartedAt: sameTS,
		},
		done: make(chan struct{}),
	}
	close(sup.sessions["tie-a"].done)
	sup.mu.Unlock()

	list := sup.ListSessions()
	if len(list) != 4 {
		t.Fatalf("expected 4 sessions, got %d", len(list))
	}
	wantOrder := []string{"tie-a", "tie-b", s1.SessionID, s2.SessionID}
	for i, want := range wantOrder {
		if list[i].SessionID != want {
			t.Fatalf("list[%d].SessionID = %q, want %q (full list: %+v)", i, list[i].SessionID, want, list)
		}
	}

	// Cover streamPipe transition from SessionStarting -> SessionRunning.
	startingMS := &managedSession{
		info: protocol.SessionInfo{
			SessionID: "starting-1",
			State:     protocol.SessionStarting,
		},
	}
	sup.streamPipe(startingMS, strings.NewReader("boot line\n"), false)
	if startingMS.snapshot().State != protocol.SessionRunning {
		t.Fatalf("expected SessionRunning after streamPipe output, got %s", startingMS.snapshot().State)
	}

	// Cover SendInput write failure branch.
	pr, pw := io.Pipe()
	_ = pr.Close()
	_ = pw.Close()
	sup.mu.Lock()
	sup.sessions["write-fail"] = &managedSession{
		info: protocol.SessionInfo{
			SessionID: "write-fail",
			State:     protocol.SessionIdle,
		},
		stdin: pw,
		done:  make(chan struct{}),
	}
	close(sup.sessions["write-fail"].done)
	sup.mu.Unlock()
	if _, err := sup.SendInput("write-fail", "hello"); err == nil || !strings.Contains(err.Error(), "write to session stdin") {
		t.Fatalf("expected stdin write error, got %v", err)
	}
	sup.mu.Lock()
	delete(sup.sessions, "write-fail")
	delete(sup.sessions, "tie-a")
	delete(sup.sessions, "tie-b")
	sup.mu.Unlock()
}

type failingConn struct {
	net.Conn
	readErr  error
	writeErr error
	readOnce bool
	readData []byte
}

func (f *failingConn) Read(b []byte) (int, error) {
	if !f.readOnce && len(f.readData) > 0 {
		f.readOnce = true
		n := copy(b, f.readData)
		return n, nil
	}
	if f.readErr != nil {
		return 0, f.readErr
	}
	return 0, io.EOF
}

func (f *failingConn) Write(b []byte) (int, error) {
	if f.writeErr != nil {
		return 0, f.writeErr
	}
	return len(b), nil
}

func (f *failingConn) Close() error                     { return nil }
func (f *failingConn) LocalAddr() net.Addr              { return &net.TCPAddr{} }
func (f *failingConn) RemoteAddr() net.Addr             { return &net.TCPAddr{} }
func (f *failingConn) SetDeadline(time.Time) error      { return nil }
func (f *failingConn) SetReadDeadline(time.Time) error  { return nil }
func (f *failingConn) SetWriteDeadline(time.Time) error { return nil }

func TestProxyWStoConnEdgeBranches(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}

	// 1. Empty WS message + normal WS close.
	t.Run("empty_message_and_normal_close", func(t *testing.T) {
		proxyDone := make(chan error, 1)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ws, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			defer ws.Close()
			c1, c2 := net.Pipe()
			defer c2.Close()
			go func() { _, _ = io.Copy(io.Discard, c2) }()
			proxyDone <- ProxyWStoConn(r.Context(), ws, c1)
		}))
		defer srv.Close()

		wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
		client, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
		if err != nil {
			t.Fatalf("dial ws: %v", err)
		}
		_ = client.WriteMessage(websocket.BinaryMessage, nil)
		_ = client.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, "bye"))
		_ = client.Close()

		select {
		case err := <-proxyDone:
			if err != nil {
				t.Fatalf("expected nil on normal close, got %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for ProxyWStoConn")
		}
	})

	// 2. TCP Write error propagates.
	t.Run("conn_write_error", func(t *testing.T) {
		proxyDone := make(chan error, 1)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ws, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			defer ws.Close()
			proxyDone <- ProxyWStoConn(r.Context(), ws, &blockingReadFailingWriteConn{
				writeErr: errors.New("tcp write boom"),
				closed:   make(chan struct{}),
			})
		}))
		defer srv.Close()

		wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
		client, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
		if err != nil {
			t.Fatalf("dial ws: %v", err)
		}
		defer client.Close()
		_ = client.WriteMessage(websocket.BinaryMessage, []byte("payload"))

		select {
		case err := <-proxyDone:
			if err == nil || !strings.Contains(err.Error(), "tcp write boom") {
				t.Fatalf("expected tcp write boom, got %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for conn_write_error")
		}
	})

	// 3. TCP Read error propagates.
	t.Run("conn_read_error", func(t *testing.T) {
		proxyDone := make(chan error, 1)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ws, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			defer ws.Close()
			fc := &failingConn{readErr: errors.New("tcp read boom")}
			proxyDone <- ProxyWStoConn(r.Context(), ws, fc)
		}))
		defer srv.Close()

		wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
		client, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
		if err != nil {
			t.Fatalf("dial ws: %v", err)
		}
		defer client.Close()

		select {
		case err := <-proxyDone:
			if err == nil || !strings.Contains(err.Error(), "tcp read boom") {
				t.Fatalf("expected tcp read boom, got %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for conn_read_error")
		}
	})

	// 4. WS write error when WS is closed before TCP data is written.
	t.Run("ws_write_error", func(t *testing.T) {
		proxyDone := make(chan error, 1)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ws, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			_ = ws.Close()
			fc := &failingConn{readData: []byte("hello"), readErr: io.EOF}
			proxyDone <- ProxyWStoConn(r.Context(), ws, fc)
		}))
		defer srv.Close()

		wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
		client, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
		if err != nil {
			t.Fatalf("dial ws: %v", err)
		}
		defer client.Close()

		select {
		case <-proxyDone:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for ws_write_error")
		}
	})
}

type blockingReadFailingWriteConn struct {
	failingConn
	writeErr error
	closed   chan struct{}
}

func (b *blockingReadFailingWriteConn) Read([]byte) (int, error) {
	<-b.closed
	return 0, net.ErrClosed
}

func (b *blockingReadFailingWriteConn) Write([]byte) (int, error) {
	return 0, b.writeErr
}

func (b *blockingReadFailingWriteConn) Close() error {
	select {
	case <-b.closed:
	default:
		close(b.closed)
	}
	return nil
}
