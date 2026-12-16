package rc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/CeChat/agit-go/internal/protocol"
	"github.com/google/uuid"
)

const (
	// MaxTerminals caps concurrent PTY terminals open on one daemon.
	MaxTerminals = 16
	// terminalInputQueueSize bounds queued keystrokes so slow foreground apps never block RPC dispatch.
	terminalInputQueueSize = 64
)

var (
	// ErrTerminalNotFound is returned when referencing an unknown or closed terminal ID.
	ErrTerminalNotFound = errors.New("terminal not found")
	// ErrTerminalQuotaExceeded is returned when MaxTerminals are already open.
	ErrTerminalQuotaExceeded = errors.New("maximum number of open terminals reached")
	// ErrTerminalInputFull is returned when a terminal's bounded input queue is full.
	ErrTerminalInputFull = errors.New("terminal input queue is full")
)

// TerminalEvent carries either terminal.output or terminal.exited notifications.
type TerminalEvent struct {
	Method string
	Output *protocol.TerminalOutput
	Exited *protocol.TerminalExited
}

type terminalSubscriber struct {
	terminalID string // empty = all terminals
	ch         chan TerminalEvent
}

type managedTerminal struct {
	id     string
	cwd    string
	shell  string
	cols   uint16
	rows   uint16
	pty    PTYProcess
	cancel context.CancelFunc
	input  chan string
	done   chan struct{}
	seq    atomic.Uint64

	closeOnce sync.Once
	closed    atomic.Bool
}

// TerminalManager supervises live PTY terminals for terminal.* RPC methods.
type TerminalManager struct {
	mu        sync.RWMutex
	terminals map[string]*managedTerminal

	subMu sync.RWMutex
	subs  map[uint64]*terminalSubscriber
	subID atomic.Uint64
}

// NewTerminalManager creates an empty thread-safe TerminalManager.
func NewTerminalManager() *TerminalManager {
	return &TerminalManager{
		terminals: make(map[string]*managedTerminal),
		subs:      make(map[uint64]*terminalSubscriber),
	}
}

// Open spawns a new PTY terminal and begins streaming its output events.
func (tm *TerminalManager) Open(ctx context.Context, req protocol.TerminalOpen) (*protocol.TerminalOpenResult, error) {
	tm.mu.Lock()
	if len(tm.terminals) >= MaxTerminals {
		tm.mu.Unlock()
		return nil, ErrTerminalQuotaExceeded
	}
	tm.mu.Unlock()

	cwd := strings.TrimSpace(req.Cwd)
	if cwd == "" {
		var err error
		cwd, err = os.Getwd()
		if err != nil {
			cwd = os.TempDir()
		}
	}
	cols := req.Cols
	if cols == 0 {
		cols = 80
	}
	rows := req.Rows
	if rows == 0 {
		rows = 24
	}

	termCtx, cancel := context.WithCancel(ctx)
	proc, err := StartPTY(termCtx, PTYStartOptions{
		Shell: req.Shell,
		Args:  req.Args,
		Cwd:   cwd,
		Cols:  cols,
		Rows:  rows,
	})
	if err != nil {
		cancel()
		return nil, err
	}

	id := "term-" + uuid.NewString()
	mt := &managedTerminal{
		id:     id,
		cwd:    cwd,
		shell:  proc.Shell(),
		cols:   cols,
		rows:   rows,
		pty:    proc,
		cancel: cancel,
		input:  make(chan string, terminalInputQueueSize),
		done:   make(chan struct{}),
	}

	tm.mu.Lock()
	if len(tm.terminals) >= MaxTerminals {
		tm.mu.Unlock()
		cancel()
		_ = proc.Close()
		return nil, ErrTerminalQuotaExceeded
	}
	tm.terminals[id] = mt
	tm.mu.Unlock()

	// Dedicated writer goroutine drains bounded input channel into PTY master.
	go func() {
		for data := range mt.input {
			if _, err := mt.pty.Write([]byte(data)); err != nil {
				return
			}
		}
	}()

	// Dedicated reader goroutine streams PTY master output and emits terminal.exited on EOF.
	go func() {
		defer func() {
			code, _ := mt.pty.Wait()
			exitCode := code
			tm.mu.Lock()
			delete(tm.terminals, mt.id)
			tm.mu.Unlock()
			tm.emit(TerminalEvent{
				Method: protocol.EventTerminalExited,
				Exited: &protocol.TerminalExited{
					TerminalID: mt.id,
					Code:       &exitCode,
				},
			})
			mt.closeOnce.Do(func() {
				mt.closed.Store(true)
				close(mt.input)
				_ = mt.pty.Close()
			})
			close(mt.done)
		}()

		buf := make([]byte, 8192)
		for {
			n, rerr := mt.pty.Read(buf)
			if n > 0 {
				chunk := string(buf[:n])
				tm.emit(TerminalEvent{
					Method: protocol.EventTerminalOutput,
					Output: &protocol.TerminalOutput{
						TerminalID: mt.id,
						Seq:        mt.seq.Add(1),
						Data:       chunk,
					},
				})
			}
			if rerr != nil {
				return
			}
		}
	}()

	return &protocol.TerminalOpenResult{
		TerminalID: id,
		Cwd:        cwd,
		Shell:      mt.shell,
		Cols:       cols,
		Rows:       rows,
	}, nil
}

// Input enqueues raw keystroke bytes into a live terminal without blocking RPC dispatch.
func (tm *TerminalManager) Input(req protocol.TerminalInput) error {
	tm.mu.RLock()
	mt, ok := tm.terminals[req.TerminalID]
	tm.mu.RUnlock()
	if !ok || mt.closed.Load() {
		return ErrTerminalNotFound
	}
	var sendErr error
	func() {
		defer func() {
			if recover() != nil {
				sendErr = ErrTerminalNotFound
			}
		}()
		select {
		case mt.input <- req.Data:
		default:
			sendErr = ErrTerminalInputFull
		}
	}()
	return sendErr
}

// Resize updates the PTY window dimensions (TIOCSWINSZ on Linux).
func (tm *TerminalManager) Resize(req protocol.TerminalResize) error {
	if req.Cols == 0 || req.Rows == 0 {
		return fmt.Errorf("cols and rows must be > 0 (got %dx%d)", req.Cols, req.Rows)
	}
	tm.mu.RLock()
	mt, ok := tm.terminals[req.TerminalID]
	tm.mu.RUnlock()
	if !ok || mt.closed.Load() {
		return ErrTerminalNotFound
	}
	return mt.pty.Resize(req.Cols, req.Rows)
}

// Close terminates a live terminal and waits briefly for cleanup.
func (tm *TerminalManager) Close(terminalID string) error {
	tm.mu.Lock()
	mt, ok := tm.terminals[terminalID]
	if ok {
		delete(tm.terminals, terminalID)
	}
	tm.mu.Unlock()
	if !ok {
		return ErrTerminalNotFound
	}
	mt.closeOnce.Do(func() {
		mt.closed.Store(true)
		close(mt.input)
		mt.cancel()
		_ = mt.pty.Close()
	})
	select {
	case <-mt.done:
	case <-time.After(2 * time.Second):
	}
	return nil
}

// CloseAll terminates all open terminals.
func (tm *TerminalManager) CloseAll() {
	tm.mu.RLock()
	ids := make([]string, 0, len(tm.terminals))
	for id := range tm.terminals {
		ids = append(ids, id)
	}
	tm.mu.RUnlock()
	for _, id := range ids {
		_ = tm.Close(id)
	}
}

// Count returns the number of currently open terminals.
func (tm *TerminalManager) Count() int {
	tm.mu.RLock()
	defer tm.mu.RUnlock()
	return len(tm.terminals)
}

// Subscribe registers a listener for terminal output and exit events.
func (tm *TerminalManager) Subscribe(terminalID string) (<-chan TerminalEvent, func()) {
	id := tm.subID.Add(1)
	ch := make(chan TerminalEvent, 128)
	tm.subMu.Lock()
	tm.subs[id] = &terminalSubscriber{terminalID: terminalID, ch: ch}
	tm.subMu.Unlock()

	unsub := func() {
		tm.subMu.Lock()
		if sub, ok := tm.subs[id]; ok {
			delete(tm.subs, id)
			close(sub.ch)
		}
		tm.subMu.Unlock()
	}
	return ch, unsub
}

func (tm *TerminalManager) emit(ev TerminalEvent) {
	tid := ""
	if ev.Output != nil {
		tid = ev.Output.TerminalID
	} else if ev.Exited != nil {
		tid = ev.Exited.TerminalID
	}
	tm.subMu.RLock()
	defer tm.subMu.RUnlock()
	for _, sub := range tm.subs {
		if sub.terminalID != "" && sub.terminalID != tid {
			continue
		}
		select {
		case sub.ch <- ev:
		default:
		}
	}
}
