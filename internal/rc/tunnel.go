package rc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/CeChat/agit-go/internal/protocol"
	"github.com/google/uuid"
	"github.com/gorilla/websocket"
)

// ProxyWStoTCP dials tcpAddr and bidirectionally relays binary/text WebSocket frames
// to and from the TCP stream until either side closes or ctx is canceled.
func ProxyWStoTCP(ctx context.Context, ws *websocket.Conn, tcpAddr string) error {
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "tcp", tcpAddr)
	if err != nil {
		return fmt.Errorf("dial tcp %s: %w", tcpAddr, err)
	}
	return ProxyWStoConn(ctx, ws, conn)
}

// ProxyWStoConn bidirectionally relays a WebSocket connection to an existing net.Conn.
func ProxyWStoConn(ctx context.Context, ws *websocket.Conn, conn net.Conn) error {
	defer conn.Close()

	relayCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	// Closing both sides when context cancels unblocks Read calls promptly.
	go func() {
		<-relayCtx.Done()
		_ = conn.Close()
		_ = ws.Close()
	}()

	var wsWriteMu sync.Mutex
	errCh := make(chan error, 2)

	// WebSocket -> TCP
	go func() {
		for {
			msgType, data, err := ws.ReadMessage()
			if err != nil {
				if isNormalRelayClose(err) {
					errCh <- nil
				} else {
					errCh <- err
				}
				return
			}
			if msgType != websocket.BinaryMessage && msgType != websocket.TextMessage {
				continue
			}
			if len(data) == 0 {
				continue
			}
			if _, err := conn.Write(data); err != nil {
				if isNormalRelayClose(err) {
					errCh <- nil
				} else {
					errCh <- err
				}
				return
			}
		}
	}()

	// TCP -> WebSocket
	go func() {
		buf := make([]byte, 32*1024)
		for {
			n, err := conn.Read(buf)
			if n > 0 {
				wsWriteMu.Lock()
				werr := ws.WriteMessage(websocket.BinaryMessage, buf[:n])
				wsWriteMu.Unlock()
				if werr != nil {
					if isNormalRelayClose(werr) {
						errCh <- nil
					} else {
						errCh <- werr
					}
					return
				}
			}
			if err != nil {
				if errors.Is(err, io.EOF) || isNormalRelayClose(err) {
					errCh <- nil
				} else {
					errCh <- err
				}
				return
			}
		}
	}()

	firstErr := <-errCh
	cancel()
	<-errCh
	return firstErr
}

func isNormalRelayClose(err error) bool {
	if err == nil {
		return true
	}
	if errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) || errors.Is(err, context.Canceled) {
		return true
	}
	if websocket.IsCloseError(err, websocket.CloseNormalClosure, websocket.CloseGoingAway, websocket.CloseNoStatusReceived) {
		return true
	}
	return false
}

// ---------------------------------------------------------------------------
// TunnelManager — supervises active WebSocket-to-TCP tunnels for `tunnel` RPC
// ---------------------------------------------------------------------------

type activeTunnel struct {
	mu     sync.Mutex
	info   protocol.TunnelInfo
	cancel context.CancelFunc
	done   chan struct{}
}

// TunnelManager tracks and supervises active WS-to-TCP relay tunnels.
type TunnelManager struct {
	mu      sync.RWMutex
	tunnels map[string]*activeTunnel
}

// NewTunnelManager creates an empty TunnelManager.
func NewTunnelManager() *TunnelManager {
	return &TunnelManager{
		tunnels: make(map[string]*activeTunnel),
	}
}

// Open dials wsURL and tcpAddr and relays frames bidirectionally in the background.
func (tm *TunnelManager) Open(ctx context.Context, p protocol.TunnelParams) (*protocol.TunnelInfo, error) {
	wsURL := strings.TrimSpace(p.WSURL)
	targetTCP := strings.TrimSpace(p.TargetTCP)
	if wsURL == "" || targetTCP == "" {
		return nil, errors.New("ws_url and target_tcp are required")
	}

	hdr := http.Header{}
	for k, v := range p.Headers {
		hdr.Set(k, v)
	}

	dialCtx, dialCancel := context.WithTimeout(ctx, 10*time.Second)
	defer dialCancel()
	wsConn, _, err := websocket.DefaultDialer.DialContext(dialCtx, wsURL, hdr)
	if err != nil {
		return nil, fmt.Errorf("dial tunnel ws %s: %w", wsURL, err)
	}

	var netDialer net.Dialer
	tcpConn, err := netDialer.DialContext(dialCtx, "tcp", targetTCP)
	if err != nil {
		_ = wsConn.Close()
		return nil, fmt.Errorf("dial tunnel tcp %s: %w", targetTCP, err)
	}

	id := strings.TrimSpace(p.TunnelID)
	if id == "" {
		id = "tun-" + uuid.NewString()
	}

	tunCtx, cancel := context.WithCancel(ctx)
	at := &activeTunnel{
		info: protocol.TunnelInfo{
			TunnelID:  id,
			WSURL:     wsURL,
			TargetTCP: targetTCP,
			State:     "connected",
			StartedAt: time.Now().UTC().Format(time.RFC3339Nano),
		},
		cancel: cancel,
		done:   make(chan struct{}),
	}

	tm.mu.Lock()
	tm.tunnels[id] = at
	tm.mu.Unlock()

	go func() {
		defer close(at.done)
		relayErr := ProxyWStoConn(tunCtx, wsConn, tcpConn)
		_ = wsConn.Close()
		at.mu.Lock()
		at.info.State = "closed"
		if relayErr != nil {
			at.info.LastError = relayErr.Error()
		}
		at.mu.Unlock()
	}()

	cp := at.info
	return &cp, nil
}

// List returns snapshots of all tracked tunnels sorted by TunnelID.
func (tm *TunnelManager) List() []protocol.TunnelInfo {
	tm.mu.RLock()
	out := make([]protocol.TunnelInfo, 0, len(tm.tunnels))
	for _, at := range tm.tunnels {
		at.mu.Lock()
		out = append(out, at.info)
		at.mu.Unlock()
	}
	tm.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool {
		return out[i].TunnelID < out[j].TunnelID
	})
	return out
}

// Close stops a tunnel by ID.
func (tm *TunnelManager) Close(tunnelID string) bool {
	tm.mu.Lock()
	at, ok := tm.tunnels[tunnelID]
	if ok {
		delete(tm.tunnels, tunnelID)
	}
	tm.mu.Unlock()
	if !ok {
		return false
	}
	at.cancel()
	select {
	case <-at.done:
	case <-time.After(2 * time.Second):
	}
	return true
}

// CloseAll terminates all active tunnels.
func (tm *TunnelManager) CloseAll() {
	tm.mu.RLock()
	ids := make([]string, 0, len(tm.tunnels))
	for id := range tm.tunnels {
		ids = append(ids, id)
	}
	tm.mu.RUnlock()
	for _, id := range ids {
		tm.Close(id)
	}
}

// ---------------------------------------------------------------------------
// HubRelayClient — outbound Hub WebSocket relay client
// ---------------------------------------------------------------------------

// HubRelayConfig configures an outbound WebSocket relay connection to an AgentGit Hub.
type HubRelayConfig struct {
	HubURL   string
	DeviceID string
	Token    string
	IsOwner  bool
	Dispatch func(ctx context.Context, req protocol.Frame, isOwner bool) protocol.Frame
}

// HubRelayClient maintains an outbound WebSocket connection to the Hub,
// registering machine capabilities and dispatching relayed RPC frames.
type HubRelayClient struct {
	cfg HubRelayConfig

	mu        sync.Mutex
	conn      *websocket.Conn
	writeMu   sync.Mutex
	cancel    context.CancelFunc
	done      chan struct{}
	presence  protocol.CloudPresence
	lastError string
	connected bool
}

// NewHubRelayClient creates a new outbound Hub relay client.
func NewHubRelayClient(cfg HubRelayConfig) *HubRelayClient {
	return &HubRelayClient{
		cfg:      cfg,
		presence: protocol.CloudPresenceConnecting,
	}
}

// Connect establishes the outbound WebSocket connection, sends rc.register, and
// starts the background frame dispatch loop.
func (h *HubRelayClient) Connect(ctx context.Context) error {
	wsURL := strings.TrimSpace(h.cfg.HubURL)
	if wsURL == "" {
		return errors.New("hub_url is required")
	}
	hdr := http.Header{}
	if h.cfg.Token != "" {
		hdr.Set("Authorization", "Bearer "+h.cfg.Token)
	}
	if h.cfg.DeviceID != "" {
		hdr.Set("X-Agit-Device-ID", h.cfg.DeviceID)
	}

	dialCtx, dialCancel := context.WithTimeout(ctx, 10*time.Second)
	defer dialCancel()
	conn, _, err := websocket.DefaultDialer.DialContext(dialCtx, wsURL, hdr)
	if err != nil {
		h.mu.Lock()
		h.presence = protocol.CloudPresenceFailed
		h.lastError = err.Error()
		h.connected = false
		h.mu.Unlock()
		return fmt.Errorf("connect hub relay %s: %w", wsURL, err)
	}
	conn.SetReadLimit(maxWSMessageBytes)

	relayCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})

	h.mu.Lock()
	h.conn = conn
	h.cancel = cancel
	h.done = done
	h.presence = protocol.CloudPresenceConnected
	h.lastError = ""
	h.connected = true
	h.mu.Unlock()

	// Send initial registration announcement to the Hub.
	regPayload, _ := json.Marshal(map[string]any{
		"device_id":    h.cfg.DeviceID,
		"capabilities": RuntimeCapabilities(),
	})
	_ = h.SendFrame(protocol.Frame{
		Type:   "event",
		Method: "rc.register",
		Params: regPayload,
	})

	go h.readLoop(relayCtx, conn, done)
	return nil
}

func (h *HubRelayClient) readLoop(ctx context.Context, conn *websocket.Conn, done chan struct{}) {
	defer func() {
		_ = conn.Close()
		h.mu.Lock()
		h.connected = false
		if h.presence == protocol.CloudPresenceConnected {
			h.presence = protocol.CloudPresenceFailed
		}
		h.mu.Unlock()
		close(done)
	}()

	go func() {
		<-ctx.Done()
		_ = conn.Close()
	}()

	for {
		var frame protocol.Frame
		if err := conn.ReadJSON(&frame); err != nil {
			if !isNormalRelayClose(err) {
				h.mu.Lock()
				h.lastError = err.Error()
				h.mu.Unlock()
			}
			return
		}
		if frame.Method == "" || h.cfg.Dispatch == nil {
			continue
		}
		resp := h.cfg.Dispatch(ctx, frame, h.cfg.IsOwner)
		if err := h.SendFrame(resp); err != nil {
			return
		}
	}
}

// SendFrame writes a protocol.Frame to the Hub WebSocket safely.
func (h *HubRelayClient) SendFrame(f protocol.Frame) error {
	h.mu.Lock()
	conn := h.conn
	h.mu.Unlock()
	if conn == nil {
		return errors.New("hub relay is not connected")
	}
	h.writeMu.Lock()
	defer h.writeMu.Unlock()
	return conn.WriteJSON(f)
}

// Status returns the current presence, connectivity, and last error.
func (h *HubRelayClient) Status() (protocol.CloudPresence, bool, string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.presence, h.connected, h.lastError
}

// Close disconnects the outbound Hub relay gracefully.
func (h *HubRelayClient) Close() error {
	h.mu.Lock()
	cancel := h.cancel
	conn := h.conn
	done := h.done
	h.connected = false
	h.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	var err error
	if conn != nil {
		err = conn.Close()
	}
	if done != nil {
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
	}
	return err
}
