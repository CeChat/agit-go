package tui

import (
	"errors"
	"io"
	"os"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/CeChat/agit-go/internal/adapter"
	"github.com/CeChat/agit-go/internal/exitcode"
)

func TestPickerAndViewerStateEdgeBranches(t *testing.T) {
	// PickerState.Clamp with negative Offset.
	st := PickerState{
		Sessions: []adapter.SessionRef{{ID: "s1"}, {ID: "s2"}},
		Selected: 0,
		Offset:   -5,
		Height:   10,
	}
	st.Clamp()
	if st.Offset != 0 {
		t.Fatalf("expected Offset clamped to 0, got %d", st.Offset)
	}

	// TranscriptViewState.visibleRows with tiny Height (< 4) clamps to 1.
	vst := TranscriptViewState{Height: 2}
	if got := vst.visibleRows(); got != 1 {
		t.Fatalf("visibleRows(Height=2) = %d, want 1", got)
	}

	// RenderTranscriptFrame with nil Theme falls back to PlainTheme.
	frame := RenderTranscriptFrame(TranscriptViewState{
		Session: &adapter.Session{
			ID:      "sess-plain",
			Runtime: "omp",
			Events:  []adapter.Event{{Kind: adapter.EventUserPrompt, Text: "hi"}},
		},
		Width:  60,
		Height: 10,
		Theme:  nil,
	})
	if !strings.Contains(frame, "sess-plain") {
		t.Fatalf("expected session ID in frame, got %q", frame)
	}

	// isInteractiveTUI with non-nil pipe files (AGIT_TUI unset) returns false.
	t.Setenv("AGIT_TUI", "")
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	defer r.Close()
	defer w.Close()
	if isInteractiveTUI(r, w) {
		t.Fatal("expected isInteractiveTUI(pipe, pipe) to be false")
	}
}

func TestPickSessionNonTTYFallbackAndEmpty(t *testing.T) {
	// Empty list returns exitcode.Ref.
	if _, err := PickSession(nil); err == nil {
		t.Fatal("expected error for empty session list")
	} else {
		var ce *exitcode.CategorizedError
		if !errors.As(err, &ce) || ce.Code != exitcode.Ref {
			t.Fatalf("expected exitcode.Ref, got %v", err)
		}
	}

	sessions := []adapter.SessionRef{
		{ID: "s1", Runtime: "omp", Title: "First"},
		{ID: "s2", Runtime: "codex", Title: "Second"},
	}

	withStdPipes := func(input string, fn func()) string {
		origIn, origOut := os.Stdin, os.Stdout
		inR, inW, err := os.Pipe()
		if err != nil {
			t.Fatalf("in pipe: %v", err)
		}
		outR, outW, err := os.Pipe()
		if err != nil {
			t.Fatalf("out pipe: %v", err)
		}
		os.Stdin = inR
		os.Stdout = outW
		defer func() {
			os.Stdin = origIn
			os.Stdout = origOut
			_ = inR.Close()
			_ = outR.Close()
		}()

		_, _ = io.WriteString(inW, input)
		_ = inW.Close()

		fn()

		_ = outW.Close()
		outBytes, _ := io.ReadAll(outR)
		return string(outBytes)
	}

	t.Setenv("AGIT_TUI", "")

	// 1. Valid selection via non-TTY fallback.
	var picked *adapter.SessionRef
	var pickErr error
	out := withStdPipes("2\n", func() {
		picked, pickErr = PickSession(sessions)
	})
	if pickErr != nil || picked == nil || picked.ID != "s2" {
		t.Fatalf("expected s2, got picked=%+v err=%v", picked, pickErr)
	}
	if !strings.Contains(out, "Select session [1-2]") {
		t.Fatalf("expected fallback prompt in stdout, got %q", out)
	}

	// 2. Cancellation with 'q' via PickSession.
	withStdPipes("q\n", func() {
		_, pickErr = PickSession(sessions)
	})
	if !errors.Is(pickErr, ErrCancelled) {
		t.Fatalf("expected ErrCancelled on 'q', got %v", pickErr)
	}

	// 3. EOF cancellation via PickSession.
	withStdPipes("", func() {
		_, pickErr = PickSession(sessions)
	})
	var ce *exitcode.CategorizedError
	if !errors.As(pickErr, &ce) || ce.Code != exitcode.Interactive {
		t.Fatalf("expected exitcode.Interactive on EOF, got %v", pickErr)
	}
}

func TestViewSessionNonTTYFallbackAndNil(t *testing.T) {
	if err := ViewSession(nil); err == nil {
		t.Fatal("expected error for nil session")
	} else {
		var ce *exitcode.CategorizedError
		if !errors.As(err, &ce) || ce.Code != exitcode.Ref {
			t.Fatalf("expected exitcode.Ref, got %v", err)
		}
	}

	origIn, origOut := os.Stdin, os.Stdout
	inR, inW, err := os.Pipe()
	if err != nil {
		t.Fatalf("in pipe: %v", err)
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatalf("out pipe: %v", err)
	}
	os.Stdin = inR
	os.Stdout = outW
	defer func() {
		os.Stdin = origIn
		os.Stdout = origOut
		_ = inR.Close()
		_ = inW.Close()
		_ = outR.Close()
	}()

	t.Setenv("AGIT_TUI", "")
	sess := &adapter.Session{
		ID:      "view-fallback-1",
		Runtime: "omp",
		Title:   "Fallback View",
		Events: []adapter.Event{
			{Kind: adapter.EventUserPrompt, Text: "Hello from fallback"},
		},
	}
	if err := ViewSession(sess); err != nil {
		t.Fatalf("ViewSession fallback failed: %v", err)
	}
	_ = outW.Close()
	data, _ := io.ReadAll(outR)
	if !strings.Contains(string(data), "Hello from fallback") {
		t.Fatalf("expected transcript in stdout, got %q", string(data))
	}
}

type ptyWinSize struct {
	Row    uint16
	Col    uint16
	Xpixel uint16
	Ypixel uint16
}

func setPTYSize(f *os.File, cols, rows uint16) {
	ws := ptyWinSize{Row: rows, Col: cols}
	_, _, _ = syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), syscall.TIOCSWINSZ, uintptr(unsafe.Pointer(&ws)))
}

func TestInteractivePTYAdditionalBranches(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("PTY tests require Linux")
	}
	t.Setenv("AGIT_TUI", "")

	sessions := []adapter.SessionRef{
		{ID: "p1", Runtime: "omp", Title: "Alpha"},
		{ID: "p2", Runtime: "codex", Title: "Beta"},
	}

	// 1. PickSession directly over PTY (covers PickSession -> runInteractivePicker) + TIOCSWINSZ size refresh.
	master, slave := openPTY(t)
	setPTYSize(slave, 90, 25)
	go func() { _, _ = io.Copy(io.Discard, master) }()

	origIn, origOut := os.Stdin, os.Stdout
	os.Stdin, os.Stdout = slave, slave
	done := make(chan struct{})
	var picked *adapter.SessionRef
	var pickErr error
	go func() {
		picked, pickErr = PickSession(sessions)
		close(done)
	}()
	time.Sleep(15 * time.Millisecond)
	_, _ = master.Write([]byte("\r"))
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		os.Stdin, os.Stdout = origIn, origOut
		t.Fatal("timed out waiting for PickSession PTY")
	}
	os.Stdin, os.Stdout = origIn, origOut
	if pickErr != nil || picked == nil || picked.ID != "p1" {
		t.Fatalf("expected p1, got picked=%+v err=%v", picked, pickErr)
	}

	// 2. runInteractivePicker: Ctrl+C in FilterMode.
	m2, s2 := openPTY(t)
	setPTYSize(s2, 80, 24)
	go func() { _, _ = io.Copy(io.Discard, m2) }()
	done2 := make(chan error, 1)
	go func() {
		_, err := runInteractivePicker(s2, s2, sessions)
		done2 <- err
	}()
	time.Sleep(15 * time.Millisecond)
	_, _ = m2.Write([]byte("/"))
	time.Sleep(15 * time.Millisecond)
	_, _ = m2.Write([]byte{0x03}) // Ctrl+C in filter mode
	select {
	case err := <-done2:
		if !errors.Is(err, ErrCancelled) {
			t.Fatalf("expected ErrCancelled on Ctrl+C in filter mode, got %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for Ctrl+C in filter mode")
	}

	// 3. runInteractivePicker: Ctrl+C in normal mode.
	m3, s3 := openPTY(t)
	go func() { _, _ = io.Copy(io.Discard, m3) }()
	done3 := make(chan error, 1)
	go func() {
		_, err := runInteractivePicker(s3, s3, sessions)
		done3 <- err
	}()
	time.Sleep(15 * time.Millisecond)
	_, _ = m3.Write([]byte{0x03}) // Ctrl+C in normal mode
	select {
	case err := <-done3:
		if !errors.Is(err, ErrCancelled) {
			t.Fatalf("expected ErrCancelled on Ctrl+C in normal mode, got %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for Ctrl+C in normal mode")
	}

	// 4. runInteractivePicker: read EOF/error when master closes.
	m4, s4 := openPTY(t)
	done4 := make(chan error, 1)
	go func() {
		_, err := runInteractivePicker(s4, s4, sessions)
		done4 <- err
	}()
	time.Sleep(15 * time.Millisecond)
	_ = m4.Close()
	select {
	case err := <-done4:
		if !errors.Is(err, ErrCancelled) {
			t.Fatalf("expected ErrCancelled on master close, got %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for picker EOF")
	}

	// 5. ViewSession over PTY + terminal width resize + Ctrl+C exit.
	sess := &adapter.Session{
		ID:      "v-pty-1",
		Runtime: "omp",
		Title:   "Resize Viewer",
		Events: []adapter.Event{
			{Kind: adapter.EventUserPrompt, Text: strings.Repeat("word ", 30)},
		},
	}
	m5, s5 := openPTY(t)
	setPTYSize(s5, 80, 24)
	go func() { _, _ = io.Copy(io.Discard, m5) }()
	os.Stdin, os.Stdout = s5, s5
	done5 := make(chan error, 1)
	go func() {
		done5 <- ViewSession(sess)
	}()
	time.Sleep(15 * time.Millisecond)
	// Change PTY width so runInteractiveViewer rebuilds wrapped lines.
	setPTYSize(s5, 50, 20)
	_, _ = m5.Write([]byte("j"))
	time.Sleep(15 * time.Millisecond)
	_, _ = m5.Write([]byte{0x03}) // Ctrl+C
	select {
	case err := <-done5:
		os.Stdin, os.Stdout = origIn, origOut
		if err != nil {
			t.Fatalf("ViewSession PTY returned error: %v", err)
		}
	case <-time.After(3 * time.Second):
		os.Stdin, os.Stdout = origIn, origOut
		t.Fatal("timed out waiting for ViewSession PTY")
	}

	// 6. runInteractiveViewer: read EOF/error when master closes.
	m6, s6 := openPTY(t)
	done6 := make(chan error, 1)
	go func() {
		done6 <- runInteractiveViewer(s6, s6, sess)
	}()
	time.Sleep(15 * time.Millisecond)
	_ = m6.Close()
	select {
	case err := <-done6:
		if err != nil {
			t.Fatalf("expected nil on viewer EOF, got %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for viewer EOF")
	}
}
