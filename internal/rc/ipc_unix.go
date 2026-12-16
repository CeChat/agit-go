//go:build !windows

package rc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// sunPathMax mirrors upstream Rust src/rc/control.rs SUN_PATH_MAX (100 bytes).
const sunPathMax = 100

// ControlSocketPathFor returns the deterministic Unix domain socket path for rcDir,
// falling back to a short hashed path under XDG_RUNTIME_DIR or os.TempDir() when
// rcDir/control.sock exceeds SUN_PATH_MAX.
func ControlSocketPathFor(rcDir string) string {
	preferred := filepath.Join(rcDir, "control.sock")
	if len(preferred) <= sunPathMax {
		return preferred
	}
	sum := sha256.Sum256([]byte(rcDir))
	key := hex.EncodeToString(sum[:4])
	dir := os.TempDir()
	if xdg := strings.TrimSpace(os.Getenv("XDG_RUNTIME_DIR")); xdg != "" {
		if info, err := os.Stat(xdg); err == nil && info.IsDir() {
			dir = xdg
		}
	}
	return filepath.Join(dir, fmt.Sprintf("agit-%d-%s.sock", os.Getuid(), key))
}

func listenIPC(rcDir string) (net.Listener, string, func(), error) {
	if err := os.MkdirAll(rcDir, 0o700); err != nil {
		return nil, "", nil, fmt.Errorf("create rc dir: %w", err)
	}
	sockPath := ControlSocketPathFor(rcDir)

	// If a stale socket file exists, probe it; remove only if nothing is listening.
	if _, err := os.Lstat(sockPath); err == nil {
		probeConn, dialErr := net.DialTimeout("unix", sockPath, 150*time.Millisecond)
		if dialErr == nil {
			_ = probeConn.Close()
			return nil, "", nil, fmt.Errorf("control socket %s is already active", sockPath)
		}
		_ = os.Remove(sockPath)
	}

	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		return nil, "", nil, fmt.Errorf("listen unix %s: %w", sockPath, err)
	}
	if err := os.Chmod(sockPath, 0o600); err != nil {
		_ = ln.Close()
		_ = os.Remove(sockPath)
		return nil, "", nil, fmt.Errorf("chmod unix socket 0600: %w", err)
	}

	cleanup := func() {
		_ = ln.Close()
		_ = os.Remove(sockPath)
	}
	return ln, sockPath, cleanup, nil
}

func dialIPC(ctx context.Context, ipcAddr string) (net.Conn, error) {
	var d net.Dialer
	if strings.HasPrefix(ipcAddr, "tcp://") {
		return d.DialContext(ctx, "tcp", strings.TrimPrefix(ipcAddr, "tcp://"))
	}
	return d.DialContext(ctx, "unix", ipcAddr)
}
