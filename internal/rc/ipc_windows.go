//go:build windows

package rc

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
)

// ControlSocketPathFor returns the logical control endpoint path on Windows.
func ControlSocketPathFor(rcDir string) string {
	return filepath.Join(rcDir, "control.pipe")
}

func listenIPC(rcDir string) (net.Listener, string, func(), error) {
	if err := os.MkdirAll(rcDir, 0o700); err != nil {
		return nil, "", nil, fmt.Errorf("create rc dir: %w", err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, "", nil, fmt.Errorf("listen windows ipc loopback: %w", err)
	}
	addr := "tcp://" + ln.Addr().String()
	cleanup := func() {
		_ = ln.Close()
	}
	return ln, addr, cleanup, nil
}

func dialIPC(ctx context.Context, ipcAddr string) (net.Conn, error) {
	var d net.Dialer
	addr := strings.TrimPrefix(ipcAddr, "tcp://")
	return d.DialContext(ctx, "tcp", addr)
}
