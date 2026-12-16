package rc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"time"

	"github.com/CeChat/agit-go/internal/protocol"
)

const maxIPCLineBytes = 2 << 20 // 2 MiB

func (d *Daemon) serveIPC(ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			return
		}
		go d.handleIPCConn(conn)
	}
}

func (d *Daemon) handleIPCConn(conn net.Conn) {
	defer conn.Close()
	scanner := bufio.NewScanner(conn)
	buf := make([]byte, 0, 16*1024)
	scanner.Buffer(buf, maxIPCLineBytes)

	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		respBytes := d.handleIPCLine(line)
		if len(respBytes) == 0 {
			continue
		}
		_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
		if _, err := conn.Write(append(respBytes, '\n')); err != nil {
			return
		}
	}
}

func (d *Daemon) handleIPCLine(line []byte) []byte {
	// Peek to distinguish upstream control_protocol.Request ("op") vs protocol.Frame ("method").
	var peek struct {
		Op     string `json:"op"`
		Method string `json:"method"`
	}
	if err := json.Unmarshal(line, &peek); err != nil {
		b, _ := json.Marshal(rpcErrorFrame("", -32700, "invalid JSON: "+err.Error()))
		return b
	}

	if peek.Op != "" && peek.Method == "" {
		var creq protocol.ControlRequest
		if err := json.Unmarshal(line, &creq); err != nil {
			b, _ := json.Marshal(protocol.ControlReply{Reply: "error", Message: err.Error()})
			return b
		}
		reply := d.dispatchControl(creq)
		b, _ := json.Marshal(reply)
		return b
	}

	var frame protocol.Frame
	if err := json.Unmarshal(line, &frame); err != nil {
		b, _ := json.Marshal(rpcErrorFrame("", -32700, "invalid RPC frame: "+err.Error()))
		return b
	}
	// Local IPC socket is 0600 owner-only on Unix (or loopback-only on Windows), so caller is owner.
	resp := d.dispatchRPC(d.baseCtx, frame, true)
	b, _ := json.Marshal(resp)
	return b
}

func (d *Daemon) dispatchControl(req protocol.ControlRequest) protocol.ControlReply {
	switch strings.ToLower(strings.TrimSpace(req.Op)) {
	case "status":
		d.mu.Lock()
		started := d.startedAt
		d.mu.Unlock()
		uptime := uint64(0)
		if !started.IsZero() {
			uptime = uint64(time.Since(started).Seconds())
		}
		sessions := d.supervisor.ListSessions()
		lines := make([]protocol.SessionLine, 0, len(sessions))
		for _, s := range sessions {
			lines = append(lines, protocol.SessionLine{
				SessionID: s.SessionID,
				Runtime:   s.Runtime,
				Status:    string(s.State),
				LastSeq:   s.LastSeq,
			})
		}
		cloudSt := d.cloudStatus()
		var cloudLines []protocol.CloudLine
		if cloudSt.HubURL != "" {
			cloudLines = append(cloudLines, protocol.CloudLine{
				Hub:      cloudSt.HubURL,
				Enrolled: cloudSt.Enrolled,
				Presence: cloudSt.Presence,
				Error:    cloudSt.Error,
			})
		}
		return protocol.ControlReply{
			Reply: "status",
			Status: &protocol.DaemonStatus{
				PID:         os.Getpid(),
				Hub:         cloudSt.HubURL,
				Online:      cloudSt.Connected,
				UptimeSecs:  uptime,
				AgitVersion: "agitd-go/1.0",
				Sessions:    lines,
				Cloud:       cloudLines,
			},
		}
	case "stop":
		go func() {
			time.Sleep(25 * time.Millisecond)
			_ = d.Stop()
		}()
		return protocol.ControlReply{Reply: "stopping"}
	case "reload_secrets", "terminal_opened", "writer_leaf", "checkout_lock_cleared":
		return protocol.ControlReply{Reply: "recorded"}
	default:
		return protocol.ControlReply{
			Reply:   "error",
			Message: fmt.Sprintf("unknown control op: %s", req.Op),
		}
	}
}

// IPCRequest sends a single protocol.Frame over the local IPC endpoint and returns the response Frame.
func IPCRequest(ctx context.Context, ipcAddr string, req protocol.Frame) (*protocol.Frame, error) {
	conn, err := dialIPC(ctx, ipcAddr)
	if err != nil {
		return nil, err
	}
	defer conn.Close()

	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	} else {
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	}

	raw, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	if _, err := conn.Write(append(raw, '\n')); err != nil {
		return nil, fmt.Errorf("ipc write: %w", err)
	}

	br := bufio.NewReader(conn)
	line, err := br.ReadBytes('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("ipc read: %w", err)
	}
	var resp protocol.Frame
	if err := json.Unmarshal(bytes.TrimSpace(line), &resp); err != nil {
		return nil, fmt.Errorf("ipc decode response: %w", err)
	}
	return &resp, nil
}

// IPCControl sends a single upstream ControlRequest over local IPC and returns the ControlReply.
func IPCControl(ctx context.Context, ipcAddr string, req protocol.ControlRequest) (*protocol.ControlReply, error) {
	conn, err := dialIPC(ctx, ipcAddr)
	if err != nil {
		return nil, err
	}
	defer conn.Close()

	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	} else {
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	}

	raw, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	if _, err := conn.Write(append(raw, '\n')); err != nil {
		return nil, fmt.Errorf("ipc control write: %w", err)
	}

	br := bufio.NewReader(conn)
	line, err := br.ReadBytes('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("ipc control read: %w", err)
	}
	var reply protocol.ControlReply
	if err := json.Unmarshal(bytes.TrimSpace(line), &reply); err != nil {
		return nil, fmt.Errorf("ipc control decode: %w", err)
	}
	return &reply, nil
}
