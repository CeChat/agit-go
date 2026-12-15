package rc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/CeChat/agit-go/internal/infra"
	"github.com/CeChat/agit-go/internal/protocol"
	"github.com/gorilla/websocket"
)

// DaemonState is persisted to $AGIT_HOME/rc/daemon.json while agitd is running.
type DaemonState struct {
	PID       int    `json:"pid"`
	Addr      string `json:"addr"`
	StartedAt string `json:"started_at"`
	Version   string `json:"version,omitempty"`
}

// DaemonStatePath returns $AGIT_HOME/rc/daemon.json.
func DaemonStatePath() (string, error) {
	home, err := infra.AgitHome()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "rc", "daemon.json"), nil
}

// ReadDaemonState reads the persisted daemon state file from $AGIT_HOME/rc/daemon.json.
func ReadDaemonState() (*DaemonState, error) {
	p, err := DaemonStatePath()
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	var st DaemonState
	if err := json.Unmarshal(data, &st); err != nil {
		return nil, fmt.Errorf("invalid daemon.json: %w", err)
	}
	return &st, nil
}

// IsRunning reports whether a daemon recorded in $AGIT_HOME/rc/daemon.json is alive.
func IsRunning() bool {
	st, err := ReadDaemonState()
	if err != nil || st.PID <= 0 || st.Addr == "" {
		return false
	}
	proc, err := os.FindProcess(st.PID)
	if err != nil {
		return false
	}
	err = proc.Signal(syscall.Signal(0))
	return err == nil || errors.Is(err, syscall.EPERM)
}

// Daemon hosts the local HTTP + WebSocket RPC server for agit Remote Control.
type Daemon struct {
	supervisor *Supervisor

	mu        sync.Mutex
	server    *http.Server
	listener  net.Listener
	addr      string
	startedAt time.Time
	statePath string
	running   bool
	baseCtx   context.Context
	cancel    context.CancelFunc

	upgrader websocket.Upgrader
}

// NewDaemon creates a new RC daemon wrapping sup (or a fresh Supervisor if nil).
func NewDaemon(sup *Supervisor) *Daemon {
	if sup == nil {
		sup = NewSupervisor()
	}
	return &Daemon{
		supervisor: sup,
		upgrader: websocket.Upgrader{
			CheckOrigin: func(r *http.Request) bool { return true },
		},
	}
}

// Supervisor returns the daemon's underlying session supervisor.
func (d *Daemon) Supervisor() *Supervisor {
	return d.supervisor
}

// Addr returns the bound TCP address of the running daemon (empty if not started).
func (d *Daemon) Addr() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.addr
}

// Start binds addr, writes $AGIT_HOME/rc/daemon.json, and serves /health, /rpc, and /ws.
func (d *Daemon) Start(ctx context.Context, addr string) error {
	d.mu.Lock()
	if d.running {
		d.mu.Unlock()
		return errors.New("daemon is already running")
	}
	if addr == "" {
		addr = "127.0.0.1:0"
	}

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		d.mu.Unlock()
		return fmt.Errorf("listen %s: %w", addr, err)
	}

	baseCtx, cancel := context.WithCancel(ctx)
	now := time.Now().UTC()

	mux := http.NewServeMux()
	mux.HandleFunc("/health", d.handleHealth)
	mux.HandleFunc("/rpc", d.handleRPC)
	mux.HandleFunc("/ws", d.handleWS)

	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}

	statePath, err := DaemonStatePath()
	if err != nil {
		cancel()
		_ = ln.Close()
		d.mu.Unlock()
		return err
	}
	stateData, err := json.MarshalIndent(&DaemonState{
		PID:       os.Getpid(),
		Addr:      ln.Addr().String(),
		StartedAt: now.Format(time.RFC3339Nano),
		Version:   "agitd-go/1.0",
	}, "", "  ")
	if err != nil {
		cancel()
		_ = ln.Close()
		d.mu.Unlock()
		return err
	}
	stateData = append(stateData, '\n')
	if err := infra.WriteStateFile(statePath, stateData); err != nil {
		cancel()
		_ = ln.Close()
		d.mu.Unlock()
		return fmt.Errorf("write daemon state: %w", err)
	}

	d.listener = ln
	d.server = srv
	d.addr = ln.Addr().String()
	d.startedAt = now
	d.statePath = statePath
	d.baseCtx = baseCtx
	d.cancel = cancel
	d.running = true
	d.mu.Unlock()

	go func() {
		_ = srv.Serve(ln)
	}()

	go func() {
		<-baseCtx.Done()
		_ = d.Stop()
	}()

	return nil
}

// Stop gracefully shuts down the HTTP server, terminates supervised sessions, and
// removes the daemon state file if owned by this process.
func (d *Daemon) Stop() error {
	d.mu.Lock()
	if !d.running {
		d.mu.Unlock()
		return nil
	}
	d.running = false
	srv := d.server
	statePath := d.statePath
	cancel := d.cancel
	d.mu.Unlock()

	if cancel != nil {
		cancel()
	}

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutdownCancel()
	var err error
	if srv != nil {
		err = srv.Shutdown(shutdownCtx)
	}

	d.supervisor.StopAll()

	if statePath != "" {
		if st, rerr := ReadDaemonState(); rerr == nil && st.PID == os.Getpid() {
			_ = os.Remove(statePath)
		}
	}
	return err
}

func (d *Daemon) handleHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	d.mu.Lock()
	addr := d.addr
	started := d.startedAt.Format(time.RFC3339Nano)
	d.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status":     "ok",
		"pid":        os.Getpid(),
		"addr":       addr,
		"started_at": started,
		"sessions":   len(d.supervisor.ListSessions()),
	})
}

func (d *Daemon) handleRPC(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req protocol.Frame
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(protocol.Frame{
			Type:  "response",
			Error: &protocol.RPCError{Code: -32700, Message: "invalid JSON frame: " + err.Error()},
		})
		return
	}
	resp := d.dispatchRPC(d.baseCtx, req)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

func (d *Daemon) handleWS(w http.ResponseWriter, r *http.Request) {
	conn, err := d.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()

	var writeMu sync.Mutex
	sendFrame := func(f protocol.Frame) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		return conn.WriteJSON(f)
	}

	var unsubsMu sync.Mutex
	var unsubs []func()
	defer func() {
		unsubsMu.Lock()
		for _, fn := range unsubs {
			fn()
		}
		unsubsMu.Unlock()
	}()

	for {
		var req protocol.Frame
		if err := conn.ReadJSON(&req); err != nil {
			return
		}
		if req.Method == "session.subscribe" {
			var params struct {
				SessionID string `json:"session_id"`
			}
			if len(req.Params) > 0 {
				_ = json.Unmarshal(req.Params, &params)
			}
			ch, unsub, err := d.supervisor.Subscribe(params.SessionID)
			if err != nil {
				_ = sendFrame(rpcErrorFrame(req.ID, -32004, err.Error()))
				continue
			}
			unsubsMu.Lock()
			unsubs = append(unsubs, unsub)
			unsubsMu.Unlock()

			_ = sendFrame(rpcOKFrame(req.ID, map[string]any{"subscribed": true, "session_id": params.SessionID}))

			go func(events <-chan protocol.TurnEvent) {
				for ev := range events {
					raw, mErr := json.Marshal(ev)
					if mErr != nil {
						continue
					}
					if err := sendFrame(protocol.Frame{
						Type:   "event",
						Method: "session.turn_event",
						Params: raw,
					}); err != nil {
						return
					}
				}
			}(ch)
			continue
		}

		resp := d.dispatchRPC(d.baseCtx, req)
		if err := sendFrame(resp); err != nil {
			return
		}
	}
}

func (d *Daemon) dispatchRPC(ctx context.Context, req protocol.Frame) protocol.Frame {
	switch req.Method {
	case "health":
		return rpcOKFrame(req.ID, map[string]any{
			"status":   "ok",
			"pid":      os.Getpid(),
			"addr":     d.Addr(),
			"sessions": len(d.supervisor.ListSessions()),
		})

	case "runtime.capabilities":
		return rpcOKFrame(req.ID, RuntimeCapabilities())

	case "session.list":
		return rpcOKFrame(req.ID, d.supervisor.ListSessions())

	case "session.get":
		var params struct {
			SessionID string `json:"session_id"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return rpcErrorFrame(req.ID, -32602, "invalid params: "+err.Error())
		}
		info, err := d.supervisor.GetSession(params.SessionID)
		if err != nil {
			return rpcErrorFrame(req.ID, -32004, err.Error())
		}
		return rpcOKFrame(req.ID, info)

	case "session.start":
		var opts StartSessionOptions
		if err := json.Unmarshal(req.Params, &opts); err != nil {
			return rpcErrorFrame(req.ID, -32602, "invalid params: "+err.Error())
		}
		info, err := d.supervisor.StartSession(ctx, opts)
		if err != nil {
			return rpcErrorFrame(req.ID, -32000, err.Error())
		}
		return rpcOKFrame(req.ID, info)

	case "session.stop":
		var params struct {
			SessionID string `json:"session_id"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return rpcErrorFrame(req.ID, -32602, "invalid params: "+err.Error())
		}
		if err := d.supervisor.StopSession(params.SessionID); err != nil {
			return rpcErrorFrame(req.ID, -32004, err.Error())
		}
		return rpcOKFrame(req.ID, map[string]any{"stopped": true, "session_id": params.SessionID})

	case "session.input":
		var params struct {
			SessionID string `json:"session_id"`
			Input     string `json:"input"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return rpcErrorFrame(req.ID, -32602, "invalid params: "+err.Error())
		}
		delivery, err := d.supervisor.SendInput(params.SessionID, params.Input)
		if err != nil {
			return rpcErrorFrame(req.ID, -32000, err.Error())
		}
		return rpcOKFrame(req.ID, map[string]any{"delivery": delivery})

	case "session.set_permission":
		var params struct {
			SessionID      string                  `json:"session_id"`
			PermissionMode protocol.PermissionMode `json:"permission_mode"`
			IsOwner        bool                    `json:"is_owner"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return rpcErrorFrame(req.ID, -32602, "invalid params: "+err.Error())
		}
		info, err := d.supervisor.SetPermissionMode(params.SessionID, params.PermissionMode, params.IsOwner)
		if err != nil {
			code := -32000
			if errors.Is(err, ErrOwnerRequired) {
				code = -32003
			}
			return rpcErrorFrame(req.ID, code, err.Error())
		}
		return rpcOKFrame(req.ID, info)

	default:
		return rpcErrorFrame(req.ID, -32601, fmt.Sprintf("method not found: %s", req.Method))
	}
}

func rpcOKFrame(id string, result any) protocol.Frame {
	raw, err := json.Marshal(result)
	if err != nil {
		return rpcErrorFrame(id, -32603, "marshal result: "+err.Error())
	}
	return protocol.Frame{
		Type:   "response",
		ID:     id,
		Result: raw,
	}
}

func rpcErrorFrame(id string, code int, msg string) protocol.Frame {
	return protocol.Frame{
		Type:  "response",
		ID:    id,
		Error: &protocol.RPCError{Code: code, Message: msg},
	}
}
