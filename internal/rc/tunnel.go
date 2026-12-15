package rc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"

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
