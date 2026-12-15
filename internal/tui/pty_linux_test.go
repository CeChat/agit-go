//go:build linux

package tui

import (
	"errors"
	"fmt"
	"io"
	"os"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/CeChat/agit-go/internal/adapter"
	"github.com/CeChat/agit-go/internal/exitcode"
)

func openPTY(t *testing.T) (master, slave *os.File) {
	t.Helper()
	ptmx, err := os.OpenFile("/dev/ptmx", os.O_RDWR, 0)
	if err != nil {
		t.Skipf("unable to open /dev/ptmx: %v", err)
	}
	var ptn uint32
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, ptmx.Fd(), syscall.TIOCGPTN, uintptr(unsafe.Pointer(&ptn))); errno != 0 {
		_ = ptmx.Close()
		t.Skipf("TIOCGPTN failed: %v", errno)
	}
	var unlock int32
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, ptmx.Fd(), syscall.TIOCSPTLCK, uintptr(unsafe.Pointer(&unlock))); errno != 0 {
		_ = ptmx.Close()
		t.Skipf("TIOCSPTLCK failed: %v", errno)
	}
	s, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", ptn), os.O_RDWR, 0)
	if err != nil {
		_ = ptmx.Close()
		t.Skipf("open slave pty failed: %v", err)
	}
	t.Cleanup(func() {
		_ = s.Close()
		_ = ptmx.Close()
	})
	return ptmx, s
}

func TestRunInteractivePickerPTY(t *testing.T) {
	sessions := []adapter.SessionRef{
		{ID: "s1", Runtime: "omp", Title: "Alpha session"},
		{ID: "s2", Runtime: "codex", Title: "Beta session"},
		{ID: "s3", Runtime: "pi", Title: "Gamma session"},
	}

	// 1. Navigate, filter, backspace, exit filter, and select with Enter.
	master, slave := openPTY(t)
	go func() {
		_, _ = io.Copy(io.Discard, master)
	}()

	done := make(chan struct{})
	var picked *adapter.SessionRef
	var pickErr error
	go func() {
		picked, pickErr = runInteractivePicker(slave, slave, sessions)
		close(done)
	}()

	keys := [][]byte{
		[]byte("\x1b[B"),  // Down
		[]byte("\x1b[A"),  // Up
		[]byte("\x1b[6~"), // PgDn
		[]byte("\x1b[5~"), // PgUp
		[]byte("\x1b[F"),  // End
		[]byte("\x1b[H"),  // Home
		[]byte("j"),       // down
		[]byte("k"),       // up
		[]byte("G"),       // end
		[]byte("g"),       // home
		[]byte("/"),       // enter filter mode
		[]byte("b"),       // filter "b"
		[]byte("z"),       // filter "bz"
		{0x7f},            // backspace -> "b"
		[]byte("\r"),      // exit filter mode
		[]byte("\r"),      // select Beta session
	}
	for _, k := range keys {
		time.Sleep(10 * time.Millisecond)
		_, _ = master.Write(k)
	}

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for runInteractivePicker to finish")
	}
	if pickErr != nil || picked == nil || picked.ID != "s2" {
		t.Fatalf("expected s2, got picked=%+v err=%v", picked, pickErr)
	}

	// 2. Cancel with 'q'.
	master2, slave2 := openPTY(t)
	go func() {
		_, _ = io.Copy(io.Discard, master2)
	}()
	done2 := make(chan struct{})
	var cancelErr error
	go func() {
		_, cancelErr = runInteractivePicker(slave2, slave2, sessions)
		close(done2)
	}()
	time.Sleep(15 * time.Millisecond)
	_, _ = master2.Write([]byte("q"))
	select {
	case <-done2:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for runInteractivePicker cancel")
	}
	var catErr *exitcode.CategorizedError
	if !errors.As(cancelErr, &catErr) || catErr.Code != exitcode.Interactive {
		t.Fatalf("expected exitcode.Interactive on 'q', got %v", cancelErr)
	}
}

func TestRunInteractiveViewerPTY(t *testing.T) {
	sess := &adapter.Session{
		ID:      "sess-pty-1",
		Runtime: "omp",
		Title:   "PTY Viewer Test",
		Events: []adapter.Event{
			{Kind: adapter.EventUserPrompt, Text: "Line 1\nLine 2\nLine 3\nLine 4\nLine 5\nLine 6"},
			{Kind: adapter.EventAssistantReply, Text: "Reply 1\nReply 2\nReply 3\nReply 4\nReply 5\nReply 6"},
		},
	}

	master, slave := openPTY(t)
	go func() {
		_, _ = io.Copy(io.Discard, master)
	}()

	done := make(chan error, 1)
	go func() {
		done <- runInteractiveViewer(slave, slave, sess)
	}()

	keys := [][]byte{
		[]byte("\x1b[B"),  // Down
		[]byte("\x1b[A"),  // Up
		[]byte("\x1b[6~"), // PgDn
		[]byte("\x1b[5~"), // PgUp
		[]byte("\x1b[F"),  // End
		[]byte("\x1b[H"),  // Home
		[]byte("j"),
		[]byte("k"),
		[]byte("d"),
		[]byte("u"),
		[]byte("G"),
		[]byte("g"),
		[]byte("q"),
	}
	for _, k := range keys {
		time.Sleep(10 * time.Millisecond)
		_, _ = master.Write(k)
	}

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("runInteractiveViewer returned error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for runInteractiveViewer to finish")
	}
}
