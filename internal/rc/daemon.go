package rc

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/CeChat/agit-go/internal/infra"
	"github.com/CeChat/agit-go/internal/protocol"
	"github.com/gorilla/websocket"
)

const (
	maxRPCBodyBytes   = 2 << 20 // 2 MiB
	maxWSMessageBytes = 2 << 20 // 2 MiB
)

// DaemonState is persisted to $AGIT_HOME/rc/daemon.json while agitd is running.
type DaemonState struct {
	PID        int    `json:"pid"`
	Addr       string `json:"addr"`
	SocketPath string `json:"socket_path,omitempty"`
	StartedAt  string `json:"started_at"`
	Version    string `json:"version,omitempty"`
	AuthToken  string `json:"auth_token,omitempty"`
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

// Daemon hosts the local HTTP + WebSocket + Unix/IPC RPC server for agit Remote Control.
type Daemon struct {
	supervisor *Supervisor
	terminals  *TerminalManager
	grants     *GrantStore
	approvals  *ApprovalQueue
	sources    *SourceRegistry
	cloud      *CloudStore
	landings   *LandingStore
	tunnels    *TunnelManager

	mu          sync.Mutex
	server      *http.Server
	listener    net.Listener
	ipcListener net.Listener
	ipcCleanup  func()
	addr        string
	socketPath  string
	authToken   string
	startedAt   time.Time
	statePath   string
	running     bool
	baseCtx     context.Context
	cancel      context.CancelFunc
	relay       *HubRelayClient

	upgrader websocket.Upgrader
}

// NewDaemon creates a new RC daemon wrapping sup (or a fresh Supervisor if nil).
func NewDaemon(sup *Supervisor) *Daemon {
	if sup == nil {
		sup = NewSupervisor()
	}
	grants := NewGrantStore("")
	approvals := NewApprovalQueue(grants)
	sup.SetApprovalQueue(approvals)

	return &Daemon{
		supervisor: sup,
		terminals:  NewTerminalManager(),
		grants:     grants,
		approvals:  approvals,
		sources:    NewSourceRegistry(),
		cloud:      NewCloudStore(),
		landings:   NewLandingStore(),
		tunnels:    NewTunnelManager(),
		upgrader: websocket.Upgrader{
			CheckOrigin: func(r *http.Request) bool {
				// Reject browser-initiated cross-site WebSocket handshakes (CSWSH).
				return r.Header.Get("Origin") == ""
			},
		},
	}
}

// Supervisor returns the daemon's underlying session supervisor.
func (d *Daemon) Supervisor() *Supervisor {
	return d.supervisor
}

// Terminals returns the daemon's PTY terminal manager.
func (d *Daemon) Terminals() *TerminalManager {
	return d.terminals
}

// Grants returns the daemon's operator grant store.
func (d *Daemon) Grants() *GrantStore {
	return d.grants
}

// Approvals returns the daemon's interactive approval queue.
func (d *Daemon) Approvals() *ApprovalQueue {
	return d.approvals
}

// Tunnels returns the daemon's WebSocket-to-TCP tunnel manager.
func (d *Daemon) Tunnels() *TunnelManager {
	return d.tunnels
}

// Addr returns the bound TCP address of the running daemon (empty if not started).
func (d *Daemon) Addr() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.addr
}

// SocketPath returns the bound local IPC socket/endpoint path (empty if not started).
func (d *Daemon) SocketPath() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.socketPath
}

// AuthToken returns the active per-start bearer token (empty if not started).
func (d *Daemon) AuthToken() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.authToken
}

func generateAuthToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate daemon auth token: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

func (d *Daemon) isAuthorized(r *http.Request, allowQuery bool) bool {
	expected := d.AuthToken()
	if expected == "" {
		return false
	}
	var presented string
	if authHeader := strings.TrimSpace(r.Header.Get("Authorization")); authHeader != "" {
		if len(authHeader) <= len("Bearer ") || !strings.EqualFold(authHeader[:len("Bearer ")], "Bearer ") {
			return false
		}
		presented = strings.TrimSpace(authHeader[len("Bearer "):])
	} else if allowQuery {
		presented = strings.TrimSpace(r.URL.Query().Get("token"))
	}
	if presented == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(presented), []byte(expected)) == 1
}

// Start binds addr (HTTP/WS) and the local IPC socket, writes $AGIT_HOME/rc/daemon.json,
// and serves /health, /rpc, and /ws alongside the local IPC listener.
func (d *Daemon) Start(ctx context.Context, addr string) error {
	d.mu.Lock()
	if d.running {
		d.mu.Unlock()
		return errors.New("daemon is already running")
	}
	if addr == "" {
		addr = "127.0.0.1:0"
	}

	token, err := generateAuthToken()
	if err != nil {
		d.mu.Unlock()
		return err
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

	// Reload disk-backed stores for the active AGIT_HOME before accepting traffic.
	_ = d.grants.Load()
	_ = d.sources.Load()
	_ = d.cloud.Load()
	_ = d.landings.Load()

	// Write initial state file first so rcDir validation errors surface cleanly.
	state := &DaemonState{
		PID:       os.Getpid(),
		Addr:      ln.Addr().String(),
		StartedAt: now.Format(time.RFC3339Nano),
		Version:   "agitd-go/1.0",
		AuthToken: token,
	}
	stateData, err := json.MarshalIndent(state, "", "  ")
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

	// Bind local 0600 Unix domain socket (or Windows loopback fallback).
	ipcLn, ipcPath, ipcCleanup, ipcErr := listenIPC(filepath.Dir(statePath))
	if ipcErr != nil {
		cancel()
		_ = ln.Close()
		_ = os.Remove(statePath)
		d.mu.Unlock()
		return fmt.Errorf("start local IPC listener: %w", ipcErr)
	}

	state.SocketPath = ipcPath
	if updated, merr := json.MarshalIndent(state, "", "  "); merr == nil {
		_ = infra.WriteStateFile(statePath, append(updated, '\n'))
	}

	d.listener = ln
	d.ipcListener = ipcLn
	d.ipcCleanup = ipcCleanup
	d.server = srv
	d.addr = ln.Addr().String()
	d.socketPath = ipcPath
	d.authToken = token
	d.startedAt = now
	d.statePath = statePath
	d.baseCtx = baseCtx
	d.cancel = cancel
	d.running = true
	d.mu.Unlock()

	go func() {
		_ = srv.Serve(ln)
	}()

	go d.serveIPC(ipcLn)

	go func() {
		<-baseCtx.Done()
		_ = d.Stop()
	}()

	return nil
}

// Stop gracefully shuts down the HTTP server, IPC listener, Hub relay, tunnels,
// terminals, and supervised sessions, removing the daemon state file if owned by this process.
func (d *Daemon) Stop() error {
	d.mu.Lock()
	if !d.running {
		d.mu.Unlock()
		return nil
	}
	d.running = false
	d.authToken = ""
	d.socketPath = ""
	srv := d.server
	statePath := d.statePath
	cancel := d.cancel
	ipcCleanup := d.ipcCleanup
	d.ipcCleanup = nil
	relay := d.relay
	d.relay = nil
	d.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if ipcCleanup != nil {
		ipcCleanup()
	}
	if relay != nil {
		_ = relay.Close()
	}

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutdownCancel()
	var err error
	if srv != nil {
		err = srv.Shutdown(shutdownCtx)
	}

	d.tunnels.CloseAll()
	d.terminals.CloseAll()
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
	sockPath := d.socketPath
	started := d.startedAt.Format(time.RFC3339Nano)
	d.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status":      "ok",
		"pid":         os.Getpid(),
		"addr":        addr,
		"socket_path": sockPath,
		"started_at":  started,
		"sessions":    len(d.supervisor.ListSessions()),
		"terminals":   d.terminals.Count(),
	})
}

func (d *Daemon) handleRPC(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !d.isAuthorized(r, false) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="agitd"`)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		http.Error(w, "unsupported media type: expected application/json", http.StatusUnsupportedMediaType)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxRPCBodyBytes)
	var req protocol.Frame
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		w.Header().Set("Content-Type", "application/json")
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			_ = json.NewEncoder(w).Encode(protocol.Frame{
				Type:  "response",
				Error: &protocol.RPCError{Code: -32600, Message: "request body too large"},
			})
			return
		}
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(protocol.Frame{
			Type:  "response",
			Error: &protocol.RPCError{Code: -32700, Message: "invalid JSON frame: " + err.Error()},
		})
		return
	}
	// Ownership is derived server-side from the verified owner bearer token.
	resp := d.dispatchRPC(d.baseCtx, req, true)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

func (d *Daemon) handleWS(w http.ResponseWriter, r *http.Request) {
	if !d.isAuthorized(r, true) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="agitd"`)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	conn, err := d.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	conn.SetReadLimit(maxWSMessageBytes)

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
		switch req.Method {
		case protocol.MethodSessionSubscribe:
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
						Method: protocol.EventSessionTurn,
						Params: raw,
					}); err != nil {
						return
					}
				}
			}(ch)
			continue

		case "terminal.subscribe":
			var params struct {
				TerminalID string `json:"terminal_id"`
			}
			if len(req.Params) > 0 {
				_ = json.Unmarshal(req.Params, &params)
			}
			ch, unsub := d.terminals.Subscribe(params.TerminalID)
			unsubsMu.Lock()
			unsubs = append(unsubs, unsub)
			unsubsMu.Unlock()
			_ = sendFrame(rpcOKFrame(req.ID, map[string]any{"subscribed": true, "terminal_id": params.TerminalID}))

			go func(events <-chan TerminalEvent) {
				for ev := range events {
					var payload any
					if ev.Output != nil {
						payload = ev.Output
					} else if ev.Exited != nil {
						payload = ev.Exited
					}
					raw, mErr := json.Marshal(payload)
					if mErr != nil {
						continue
					}
					if err := sendFrame(protocol.Frame{
						Type:   "event",
						Method: ev.Method,
						Params: raw,
					}); err != nil {
						return
					}
				}
			}(ch)
			continue

		case "approval.subscribe":
			var params struct {
				SessionID string `json:"session_id"`
			}
			if len(req.Params) > 0 {
				_ = json.Unmarshal(req.Params, &params)
			}
			ch, unsub := d.approvals.Subscribe(params.SessionID)
			unsubsMu.Lock()
			unsubs = append(unsubs, unsub)
			unsubsMu.Unlock()
			_ = sendFrame(rpcOKFrame(req.ID, map[string]any{"subscribed": true, "session_id": params.SessionID}))

			go func(events <-chan ApprovalEvent) {
				for ev := range events {
					var payload any
					if ev.Request != nil {
						payload = ev.Request
					} else if ev.Resolved != nil {
						payload = ev.Resolved
					}
					raw, mErr := json.Marshal(payload)
					if mErr != nil {
						continue
					}
					if err := sendFrame(protocol.Frame{
						Type:   "event",
						Method: ev.Method,
						Params: raw,
					}); err != nil {
						return
					}
				}
			}(ch)
			continue
		}

		// Ownership is derived server-side from the verified owner bearer token.
		resp := d.dispatchRPC(d.baseCtx, req, true)
		if err := sendFrame(resp); err != nil {
			return
		}
	}
}

func (d *Daemon) cloudStatus() protocol.CloudResult {
	st := d.cloud.Get()
	res := protocol.CloudResult{
		Enrolled: st.Enrolled,
		Revoked:  st.Revoked,
		HubURL:   st.HubURL,
		DeviceID: st.DeviceID,
		Presence: protocol.CloudPresenceFailed,
	}
	d.mu.Lock()
	relay := d.relay
	d.mu.Unlock()
	if relay != nil {
		presence, connected, lastErr := relay.Status()
		res.Presence = presence
		res.Connected = connected
		res.Error = lastErr
	} else if !st.Enrolled {
		res.Presence = protocol.CloudPresenceFailed
	}
	return res
}

func (d *Daemon) dispatchRPC(ctx context.Context, req protocol.Frame, isOwner bool) protocol.Frame {
	if ctx == nil {
		ctx = context.Background()
	}
	switch req.Method {
	case protocol.MethodHealth:
		return rpcOKFrame(req.ID, map[string]any{
			"status":      "ok",
			"pid":         os.Getpid(),
			"addr":        d.Addr(),
			"socket_path": d.SocketPath(),
			"sessions":    len(d.supervisor.ListSessions()),
			"terminals":   d.terminals.Count(),
		})

	case protocol.MethodRuntimeCapabilities:
		return rpcOKFrame(req.ID, RuntimeCapabilities())

	case protocol.MethodSessionList:
		return rpcOKFrame(req.ID, d.supervisor.ListSessions())

	case protocol.MethodSessionGet:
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

	case protocol.MethodSessionStart:
		var opts StartSessionOptions
		if err := json.Unmarshal(req.Params, &opts); err != nil {
			return rpcErrorFrame(req.ID, -32602, "invalid params: "+err.Error())
		}
		info, err := d.supervisor.StartSession(ctx, opts)
		if err != nil {
			return rpcErrorFrame(req.ID, -32000, err.Error())
		}
		return rpcOKFrame(req.ID, info)

	case protocol.MethodSessionStop:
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

	case protocol.MethodSessionInput:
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

	case protocol.MethodSessionSetPermission:
		var params struct {
			SessionID      string                  `json:"session_id"`
			PermissionMode protocol.PermissionMode `json:"permission_mode"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return rpcErrorFrame(req.ID, -32602, "invalid params: "+err.Error())
		}
		info, err := d.supervisor.SetPermissionMode(params.SessionID, params.PermissionMode, isOwner)
		if err != nil {
			code := -32000
			if errors.Is(err, ErrOwnerRequired) {
				code = -32003
			}
			return rpcErrorFrame(req.ID, code, err.Error())
		}
		return rpcOKFrame(req.ID, info)

	case protocol.MethodSources:
		var params protocol.SourcesParams
		if len(req.Params) > 0 {
			if err := json.Unmarshal(req.Params, &params); err != nil {
				return rpcErrorFrame(req.ID, -32602, "invalid params: "+err.Error())
			}
		}
		switch strings.ToLower(strings.TrimSpace(params.Action)) {
		case "", "list":
			return rpcOKFrame(req.ID, protocol.SourcesResult{Sources: d.sources.List()})
		case "add":
			if !isOwner {
				return rpcErrorFrame(req.ID, -32003, ErrOwnerRequired.Error())
			}
			list, err := d.sources.Add(params.SourceID, params.Runtime, params.HomePath)
			if err != nil {
				return rpcErrorFrame(req.ID, -32602, err.Error())
			}
			return rpcOKFrame(req.ID, protocol.SourcesResult{Sources: list})
		case "remove":
			if !isOwner {
				return rpcErrorFrame(req.ID, -32003, ErrOwnerRequired.Error())
			}
			list, err := d.sources.Remove(params.SourceID)
			if err != nil {
				return rpcErrorFrame(req.ID, -32602, err.Error())
			}
			return rpcOKFrame(req.ID, protocol.SourcesResult{Sources: list})
		default:
			return rpcErrorFrame(req.ID, -32602, fmt.Sprintf("unsupported sources action: %s", params.Action))
		}

	case protocol.MethodLocal:
		d.mu.Lock()
		running := d.running
		addr := d.addr
		sock := d.socketPath
		started := ""
		if !d.startedAt.IsZero() {
			started = d.startedAt.Format(time.RFC3339Nano)
		}
		d.mu.Unlock()
		return rpcOKFrame(req.ID, protocol.LocalResult{
			Running:    running,
			PID:        os.Getpid(),
			Addr:       addr,
			SocketPath: sock,
			StartedAt:  started,
			Sessions:   len(d.supervisor.ListSessions()),
			Terminals:  d.terminals.Count(),
		})

	case protocol.MethodCloud:
		var params protocol.CloudParams
		if len(req.Params) > 0 {
			if err := json.Unmarshal(req.Params, &params); err != nil {
				return rpcErrorFrame(req.ID, -32602, "invalid params: "+err.Error())
			}
		}
		switch strings.ToLower(strings.TrimSpace(params.Action)) {
		case "", "status":
			return rpcOKFrame(req.ID, d.cloudStatus())
		case "enroll":
			if !isOwner {
				return rpcErrorFrame(req.ID, -32003, ErrOwnerRequired.Error())
			}
			if _, err := d.cloud.Enroll(params.HubURL, params.DeviceID, params.Token); err != nil {
				return rpcErrorFrame(req.ID, -32602, err.Error())
			}
			return rpcOKFrame(req.ID, d.cloudStatus())
		case "connect":
			if !isOwner {
				return rpcErrorFrame(req.ID, -32003, ErrOwnerRequired.Error())
			}
			hubURL := strings.TrimSpace(params.HubURL)
			deviceID := strings.TrimSpace(params.DeviceID)
			token := strings.TrimSpace(params.Token)
			if hubURL != "" {
				st, err := d.cloud.Enroll(hubURL, deviceID, token)
				if err != nil {
					return rpcErrorFrame(req.ID, -32602, err.Error())
				}
				hubURL, deviceID, token = st.HubURL, st.DeviceID, st.Token
			} else {
				st := d.cloud.Get()
				if !st.Enrolled || st.Revoked {
					return rpcErrorFrame(req.ID, -32000, "device is not enrolled in cloud")
				}
				hubURL, deviceID, token = st.HubURL, st.DeviceID, st.Token
			}
			relay := NewHubRelayClient(HubRelayConfig{
				HubURL:   hubURL,
				DeviceID: deviceID,
				Token:    token,
				IsOwner:  false, // Relayed remote callers default to operator privilege unless elevated
				Dispatch: d.dispatchRPC,
			})
			if err := relay.Connect(ctx); err != nil {
				return rpcErrorFrame(req.ID, -32000, err.Error())
			}
			d.mu.Lock()
			old := d.relay
			d.relay = relay
			d.mu.Unlock()
			if old != nil {
				_ = old.Close()
			}
			return rpcOKFrame(req.ID, d.cloudStatus())
		case "disconnect":
			if !isOwner {
				return rpcErrorFrame(req.ID, -32003, ErrOwnerRequired.Error())
			}
			d.mu.Lock()
			old := d.relay
			d.relay = nil
			d.mu.Unlock()
			if old != nil {
				_ = old.Close()
			}
			return rpcOKFrame(req.ID, d.cloudStatus())
		default:
			return rpcErrorFrame(req.ID, -32602, fmt.Sprintf("unsupported cloud action: %s", params.Action))
		}

	case protocol.MethodRevoke:
		if !isOwner {
			return rpcErrorFrame(req.ID, -32003, ErrOwnerRequired.Error())
		}
		var params protocol.RevokeParams
		if len(req.Params) > 0 {
			if err := json.Unmarshal(req.Params, &params); err != nil {
				return rpcErrorFrame(req.ID, -32602, "invalid params: "+err.Error())
			}
		}
		st, err := d.cloud.Revoke(params.DeviceID)
		if err != nil {
			return rpcErrorFrame(req.ID, -32602, err.Error())
		}
		d.mu.Lock()
		old := d.relay
		d.relay = nil
		d.mu.Unlock()
		if old != nil {
			_ = old.Close()
		}
		return rpcOKFrame(req.ID, protocol.RevokeResult{
			Revoked:   st.Revoked,
			DeviceID:  st.DeviceID,
			RevokedAt: st.RevokedAt,
		})

	case protocol.MethodGrant:
		if !isOwner {
			return rpcErrorFrame(req.ID, -32003, ErrOwnerRequired.Error())
		}
		var params protocol.GrantParams
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return rpcErrorFrame(req.ID, -32602, "invalid params: "+err.Error())
		}
		cmds, err := d.grants.Grant(params.WorkspaceID, params.Command)
		if err != nil {
			return rpcErrorFrame(req.ID, -32602, err.Error())
		}
		return rpcOKFrame(req.ID, protocol.GrantResult{
			WorkspaceID: params.WorkspaceID,
			Command:     params.Command,
			Granted:     true,
			Commands:    cmds,
		})

	case protocol.MethodUngrant:
		if !isOwner {
			return rpcErrorFrame(req.ID, -32003, ErrOwnerRequired.Error())
		}
		var params protocol.GrantParams
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return rpcErrorFrame(req.ID, -32602, "invalid params: "+err.Error())
		}
		existed, cmds, err := d.grants.Ungrant(params.WorkspaceID, params.Command)
		if err != nil {
			return rpcErrorFrame(req.ID, -32602, err.Error())
		}
		return rpcOKFrame(req.ID, protocol.GrantResult{
			WorkspaceID: params.WorkspaceID,
			Command:     params.Command,
			Granted:     false,
			Existed:     existed,
			Commands:    cmds,
		})

	case protocol.MethodGrants:
		var params protocol.GrantsParams
		if len(req.Params) > 0 {
			if err := json.Unmarshal(req.Params, &params); err != nil {
				return rpcErrorFrame(req.ID, -32602, "invalid params: "+err.Error())
			}
		}
		return rpcOKFrame(req.ID, protocol.GrantsResult{
			Grants: d.grants.List(params.WorkspaceID),
		})

	case protocol.MethodTunnel:
		var params protocol.TunnelParams
		if len(req.Params) > 0 {
			if err := json.Unmarshal(req.Params, &params); err != nil {
				return rpcErrorFrame(req.ID, -32602, "invalid params: "+err.Error())
			}
		}
		switch strings.ToLower(strings.TrimSpace(params.Action)) {
		case "", "list":
			return rpcOKFrame(req.ID, protocol.TunnelResult{Tunnels: d.tunnels.List()})
		case "open":
			if !isOwner {
				return rpcErrorFrame(req.ID, -32003, ErrOwnerRequired.Error())
			}
			info, err := d.tunnels.Open(ctx, params)
			if err != nil {
				return rpcErrorFrame(req.ID, -32000, err.Error())
			}
			return rpcOKFrame(req.ID, protocol.TunnelResult{Tunnel: info})
		case "close":
			if !isOwner {
				return rpcErrorFrame(req.ID, -32003, ErrOwnerRequired.Error())
			}
			closed := d.tunnels.Close(params.TunnelID)
			if !closed {
				return rpcErrorFrame(req.ID, -32004, "tunnel not found")
			}
			return rpcOKFrame(req.ID, protocol.TunnelResult{Closed: true})
		default:
			return rpcErrorFrame(req.ID, -32602, fmt.Sprintf("unsupported tunnel action: %s", params.Action))
		}

	case protocol.MethodLand:
		var params protocol.LandParams
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return rpcErrorFrame(req.ID, -32602, "invalid params: "+err.Error())
		}
		res, err := d.landings.Land(params)
		if err != nil {
			return rpcErrorFrame(req.ID, -32602, err.Error())
		}
		return rpcOKFrame(req.ID, res)

	case protocol.MethodTerminalOpen:
		var params protocol.TerminalOpen
		if len(req.Params) > 0 {
			if err := json.Unmarshal(req.Params, &params); err != nil {
				return rpcErrorFrame(req.ID, -32602, "invalid params: "+err.Error())
			}
		}
		res, err := d.terminals.Open(ctx, params)
		if err != nil {
			return rpcErrorFrame(req.ID, -32000, err.Error())
		}
		return rpcOKFrame(req.ID, res)

	case protocol.MethodTerminalInput:
		var params protocol.TerminalInput
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return rpcErrorFrame(req.ID, -32602, "invalid params: "+err.Error())
		}
		if err := d.terminals.Input(params); err != nil {
			code := -32000
			if errors.Is(err, ErrTerminalNotFound) {
				code = -32004
			}
			return rpcErrorFrame(req.ID, code, err.Error())
		}
		return rpcOKFrame(req.ID, map[string]any{"ok": true, "terminal_id": params.TerminalID})

	case protocol.MethodTerminalResize:
		var params protocol.TerminalResize
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return rpcErrorFrame(req.ID, -32602, "invalid params: "+err.Error())
		}
		if err := d.terminals.Resize(params); err != nil {
			code := -32000
			if errors.Is(err, ErrTerminalNotFound) {
				code = -32004
			}
			return rpcErrorFrame(req.ID, code, err.Error())
		}
		return rpcOKFrame(req.ID, map[string]any{"resized": true, "terminal_id": params.TerminalID, "cols": params.Cols, "rows": params.Rows})

	case protocol.MethodTerminalClose:
		var params protocol.TerminalClose
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return rpcErrorFrame(req.ID, -32602, "invalid params: "+err.Error())
		}
		if err := d.terminals.Close(params.TerminalID); err != nil {
			code := -32000
			if errors.Is(err, ErrTerminalNotFound) {
				code = -32004
			}
			return rpcErrorFrame(req.ID, code, err.Error())
		}
		return rpcOKFrame(req.ID, map[string]any{"closed": true, "terminal_id": params.TerminalID})

	case protocol.MethodApprovalRequest:
		var params protocol.ApprovalRequest
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return rpcErrorFrame(req.ID, -32602, "invalid params: "+err.Error())
		}
		enqueued, _, err := d.approvals.Enqueue(params)
		if err != nil {
			return rpcErrorFrame(req.ID, -32602, err.Error())
		}
		return rpcOKFrame(req.ID, enqueued)

	case protocol.MethodApprovalDecide:
		var params protocol.ApprovalResponse
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return rpcErrorFrame(req.ID, -32602, "invalid params: "+err.Error())
		}
		resolved, err := d.approvals.Decide(params, isOwner)
		if err != nil {
			code := -32000
			switch {
			case errors.Is(err, ErrOwnerRequired):
				code = -32003
			case errors.Is(err, ErrApprovalNotFound):
				code = -32004
			case errors.Is(err, ErrApprovalSessionMismatch):
				code = -32602
			}
			return rpcErrorFrame(req.ID, code, err.Error())
		}
		_ = d.supervisor.SendApprovalResponse(params.SessionID, params)
		return rpcOKFrame(req.ID, resolved)

	case protocol.MethodApprovalList:
		var params struct {
			SessionID string `json:"session_id"`
		}
		if len(req.Params) > 0 {
			_ = json.Unmarshal(req.Params, &params)
		}
		return rpcOKFrame(req.ID, d.approvals.Pending(params.SessionID))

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
