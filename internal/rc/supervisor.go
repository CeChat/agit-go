package rc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/CeChat/agit-go/internal/adapter"
	"github.com/CeChat/agit-go/internal/protocol"
	"github.com/google/uuid"
)

var (
	// ErrSessionNotFound is returned when a requested RC session does not exist.
	ErrSessionNotFound = errors.New("session not found")
	// ErrSessionStopped is returned when sending input to a stopped session.
	ErrSessionStopped = errors.New("session is not running")
	// ErrOwnerRequired is returned when a non-owner attempts to loosen permission guards.
	ErrOwnerRequired = errors.New("only the session owner may loosen permission guards")
)

// StartSessionOptions configures a supervised RC session.
type StartSessionOptions struct {
	SessionID       string                  `json:"session_id,omitempty"`
	WorkspaceID     string                  `json:"workspace_id,omitempty"`
	Runtime         string                  `json:"runtime"`
	Cwd             string                  `json:"cwd,omitempty"`
	SessionPath     string                  `json:"session_path,omitempty"`
	Resume          bool                    `json:"resume,omitempty"`
	Model           string                  `json:"model,omitempty"`
	Title           string                  `json:"title,omitempty"`
	Repo            string                  `json:"repo,omitempty"`
	Branch          string                  `json:"branch,omitempty"`
	PermissionMode  protocol.PermissionMode `json:"permission_mode,omitempty"`
	ExtraEnv        []string                `json:"extra_env,omitempty"`
	CommandOverride *HarnessSpec            `json:"-"` // Optional override for testing
	Adapter         HarnessAdapter          `json:"-"` // Optional bidirectional protocol adapter
}

type subscriber struct {
	sessionID string // empty means all sessions
	ch        chan protocol.TurnEvent
}

type managedSession struct {
	mu           sync.Mutex
	info         protocol.SessionInfo
	cmd          *exec.Cmd
	stdin        io.WriteCloser
	adapter      HarnessAdapter
	cancel       context.CancelFunc
	done         chan struct{}
	seq          atomic.Uint64
	stopExpected atomic.Bool
}

// Supervisor manages the lifecycle, permission policy, and event streams of
// supervised agent harness sessions.
type Supervisor struct {
	mu        sync.RWMutex
	sessions  map[string]*managedSession
	approvals *ApprovalQueue

	subMu sync.RWMutex
	subs  map[uint64]*subscriber
	subID atomic.Uint64
}

// NewSupervisor creates an empty thread-safe session supervisor.
func NewSupervisor() *Supervisor {
	return &Supervisor{
		sessions: make(map[string]*managedSession),
		subs:     make(map[uint64]*subscriber),
	}
}

// SetApprovalQueue connects an interactive ApprovalQueue to receive harness approval requests.
func (s *Supervisor) SetApprovalQueue(q *ApprovalQueue) {
	s.mu.Lock()
	s.approvals = q
	s.mu.Unlock()
}

// StartSession launches a supervised harness subprocess and begins streaming its output.
func (s *Supervisor) StartSession(ctx context.Context, opts StartSessionOptions) (*protocol.SessionInfo, error) {
	sessionID := strings.TrimSpace(opts.SessionID)
	if sessionID == "" {
		sessionID = uuid.NewString()
	}

	mode := opts.PermissionMode
	if mode == "" {
		mode = protocol.PermissionDefault
	}
	if err := validatePermissionMode(mode); err != nil {
		return nil, err
	}

	var spec *HarnessSpec
	var hAdapter HarnessAdapter
	if opts.CommandOverride != nil {
		cp := *opts.CommandOverride
		if cp.Runtime == "" {
			cp.Runtime = opts.Runtime
		}
		if cp.Runtime == "" {
			cp.Runtime = "omp"
		}
		if cp.Cwd == "" {
			cp.Cwd = opts.Cwd
		}
		cp.PermissionMode = mode
		spec = &cp
		hAdapter = opts.Adapter
	} else {
		var err error
		spec, err = BuildHarnessSpec(HarnessLaunchOptions{
			Runtime:        opts.Runtime,
			Cwd:            opts.Cwd,
			SessionID:      sessionID,
			SessionPath:    opts.SessionPath,
			Resume:         opts.Resume,
			Model:          opts.Model,
			PermissionMode: mode,
			ExtraEnv:       opts.ExtraEnv,
		})
		if err != nil {
			return nil, err
		}
		if opts.Adapter != nil {
			hAdapter = opts.Adapter
		} else {
			hAdapter = NewHarnessAdapter(spec.Runtime)
		}
	}

	// Reserve sessionID atomically before launching the subprocess to prevent TOCTOU races.
	s.mu.Lock()
	if _, exists := s.sessions[sessionID]; exists {
		s.mu.Unlock()
		return nil, fmt.Errorf("session %q already exists", sessionID)
	}
	s.sessions[sessionID] = nil
	s.mu.Unlock()

	committed := false
	defer func() {
		if !committed {
			s.mu.Lock()
			delete(s.sessions, sessionID)
			s.mu.Unlock()
		}
	}()

	procCtx, cancel := context.WithCancel(ctx)
	cmd := exec.CommandContext(procCtx, spec.Binary, spec.Args...)
	configureProcessGroup(cmd)
	if spec.Cwd != "" {
		cmd.Dir = spec.Cwd
	}
	cmd.Env = append(os.Environ(), spec.Env...)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, fmt.Errorf("create stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		_ = stdin.Close()
		return nil, fmt.Errorf("create stdout pipe: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		cancel()
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, fmt.Errorf("create stderr pipe: %w", err)
	}

	if err := cmd.Start(); err != nil {
		cancel()
		_ = stdin.Close()
		_ = stdout.Close()
		_ = stderr.Close()
		return nil, fmt.Errorf("start harness %s (%s): %w", spec.Runtime, spec.Binary, err)
	}

	now := time.Now().UTC().Format(time.RFC3339Nano)
	ms := &managedSession{
		info: protocol.SessionInfo{
			SessionID:      sessionID,
			WorkspaceID:    opts.WorkspaceID,
			Runtime:        spec.Runtime,
			Cwd:            spec.Cwd,
			State:          protocol.SessionIdle,
			PermissionMode: mode,
			Dangerous:      mode.IsDangerous(),
			Model:          opts.Model,
			Title:          opts.Title,
			Repo:           opts.Repo,
			Branch:         opts.Branch,
			StartedAt:      now,
			UpdatedAt:      now,
		},
		cmd:     cmd,
		stdin:   stdin,
		adapter: hAdapter,
		cancel:  cancel,
		done:    make(chan struct{}),
	}

	s.mu.Lock()
	s.sessions[sessionID] = ms
	committed = true
	s.mu.Unlock()

	var ioWG sync.WaitGroup
	ioWG.Add(2)
	go func() {
		defer ioWG.Done()
		s.streamPipe(ms, stdout, false)
	}()
	go func() {
		defer ioWG.Done()
		s.streamPipe(ms, stderr, true)
	}()

	go func() {
		ioWG.Wait()
		waitErr := cmd.Wait()
		ms.mu.Lock()
		if waitErr != nil && !ms.stopExpected.Load() && procCtx.Err() == nil {
			ms.info.State = protocol.SessionError
		} else {
			ms.info.State = protocol.SessionStopped
		}
		ms.info.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
		ms.mu.Unlock()

		s.emit(ms, adapter.Event{
			Kind:      adapter.EventTurnEnd,
			Timestamp: time.Now().UTC().Format(time.RFC3339Nano),
		})
		close(ms.done)
	}()

	info := ms.snapshot()
	return &info, nil
}

func (ms *managedSession) snapshot() protocol.SessionInfo {
	ms.mu.Lock()
	defer ms.mu.Unlock()
	cp := ms.info
	cp.LastSeq = ms.seq.Load()
	return cp
}

func (s *Supervisor) streamPipe(ms *managedSession, r io.Reader, isStderr bool) {
	scanner := bufio.NewScanner(r)
	buf := make([]byte, 0, 64*1024)
	scanner.Buffer(buf, 4*1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		if !isStderr && ms.adapter != nil {
			if evs, appr, handled := ms.adapter.DecodeOutput(line); handled {
				ms.mu.Lock()
				ms.info.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
				if appr != nil {
					ms.info.State = protocol.SessionWaiting
					appr.SessionID = ms.info.SessionID
					if appr.WorkspaceID == "" {
						appr.WorkspaceID = ms.info.WorkspaceID
					}
				} else if ms.info.State == protocol.SessionStarting {
					ms.info.State = protocol.SessionRunning
				}
				ms.mu.Unlock()

				if appr != nil {
					s.mu.RLock()
					aq := s.approvals
					s.mu.RUnlock()
					if aq != nil {
						_, _, _ = aq.Enqueue(*appr)
					}
				}
				for _, ev := range evs {
					s.emit(ms, ev)
				}
				continue
			}
		}

		ev := parseStreamLine(line, isStderr)
		ms.mu.Lock()
		ms.info.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
		if ms.info.State == protocol.SessionStarting {
			ms.info.State = protocol.SessionRunning
		}
		ms.mu.Unlock()
		s.emit(ms, ev)
	}
}

func parseStreamLine(line string, isStderr bool) adapter.Event {
	ts := time.Now().UTC().Format(time.RFC3339Nano)
	trimmed := strings.TrimSpace(line)
	if !isStderr && strings.HasPrefix(trimmed, "{") && strings.HasSuffix(trimmed, "}") {
		var parsed adapter.Event
		if json.Unmarshal([]byte(trimmed), &parsed) == nil && parsed.Kind != "" {
			if parsed.Timestamp == "" {
				parsed.Timestamp = ts
			}
			return parsed
		}
	}
	kind := adapter.EventAssistantReply
	if isStderr {
		kind = adapter.EventOther
	}
	return adapter.Event{
		Kind:      kind,
		Text:      line,
		Timestamp: ts,
	}
}

func (s *Supervisor) emit(ms *managedSession, ev adapter.Event) {
	te := protocol.TurnEvent{
		SessionID: ms.info.SessionID,
		Seq:       ms.seq.Add(1),
		Event:     ev,
	}
	s.subMu.RLock()
	defer s.subMu.RUnlock()
	for _, sub := range s.subs {
		if sub.sessionID != "" && sub.sessionID != te.SessionID {
			continue
		}
		select {
		case sub.ch <- te:
		default:
			// Drop overflow rather than blocking harness stdout/stderr.
		}
	}
}

// Subscribe registers a listener for TurnEvents from sessionID (or all sessions if empty).
// Calling the returned cleanup function removes the subscription and closes the channel.
func (s *Supervisor) Subscribe(sessionID string) (<-chan protocol.TurnEvent, func(), error) {
	if sessionID != "" {
		s.mu.RLock()
		ms, ok := s.sessions[sessionID]
		s.mu.RUnlock()
		if !ok || ms == nil {
			return nil, nil, ErrSessionNotFound
		}
	}
	id := s.subID.Add(1)
	ch := make(chan protocol.TurnEvent, 128)
	s.subMu.Lock()
	s.subs[id] = &subscriber{sessionID: sessionID, ch: ch}
	s.subMu.Unlock()

	unsub := func() {
		s.subMu.Lock()
		if sub, ok := s.subs[id]; ok {
			delete(s.subs, id)
			close(sub.ch)
		}
		s.subMu.Unlock()
	}
	return ch, unsub, nil
}

// StopSession terminates a running supervised session and waits for process exit.
func (s *Supervisor) StopSession(sessionID string) error {
	s.mu.RLock()
	ms, ok := s.sessions[sessionID]
	s.mu.RUnlock()
	if !ok || ms == nil {
		return ErrSessionNotFound
	}

	ms.stopExpected.Store(true)
	ms.mu.Lock()
	if ms.stdin != nil {
		_ = ms.stdin.Close()
		ms.stdin = nil
	}
	ms.mu.Unlock()
	terminateProcessGroup(ms.cmd)
	if ms.cancel != nil {
		ms.cancel()
	}

	select {
	case <-ms.done:
	case <-time.After(3 * time.Second):
		killProcessGroup(ms.cmd)
		<-ms.done
	}
	return nil
}

// StopAll terminates all supervised sessions.
func (s *Supervisor) StopAll() {
	s.mu.RLock()
	ids := make([]string, 0, len(s.sessions))
	for id, ms := range s.sessions {
		if ms != nil {
			ids = append(ids, id)
		}
	}
	s.mu.RUnlock()
	for _, id := range ids {
		_ = s.StopSession(id)
	}
}

// ListSessions returns snapshots of all tracked sessions sorted by start time and ID.
func (s *Supervisor) ListSessions() []protocol.SessionInfo {
	s.mu.RLock()
	out := make([]protocol.SessionInfo, 0, len(s.sessions))
	for _, ms := range s.sessions {
		if ms == nil {
			continue
		}
		out = append(out, ms.snapshot())
	}
	s.mu.RUnlock()

	sort.Slice(out, func(i, j int) bool {
		if out[i].StartedAt == out[j].StartedAt {
			return out[i].SessionID < out[j].SessionID
		}
		return out[i].StartedAt < out[j].StartedAt
	})
	return out
}

// GetSession returns the current snapshot for a single session.
func (s *Supervisor) GetSession(sessionID string) (*protocol.SessionInfo, error) {
	s.mu.RLock()
	ms, ok := s.sessions[sessionID]
	s.mu.RUnlock()
	if !ok || ms == nil {
		return nil, ErrSessionNotFound
	}
	info := ms.snapshot()
	return &info, nil
}

// SendInput writes a line of input to a running session's stdin (encoded via its
// HarnessAdapter when present) and emits a user_prompt event.
func (s *Supervisor) SendInput(sessionID string, input string) (protocol.Delivery, error) {
	s.mu.RLock()
	ms, ok := s.sessions[sessionID]
	s.mu.RUnlock()
	if !ok || ms == nil {
		return "", ErrSessionNotFound
	}

	ms.mu.Lock()
	if ms.info.State == protocol.SessionStopped || ms.info.State == protocol.SessionError || ms.stdin == nil {
		ms.mu.Unlock()
		return "", ErrSessionStopped
	}
	payload := input
	if ms.adapter != nil {
		encoded, err := ms.adapter.EncodeInput(input)
		if err != nil {
			ms.mu.Unlock()
			return "", fmt.Errorf("encode harness input: %w", err)
		}
		payload = string(encoded)
	}
	if !strings.HasSuffix(payload, "\n") {
		payload += "\n"
	}
	_, err := io.WriteString(ms.stdin, payload)
	if err != nil {
		ms.mu.Unlock()
		return "", fmt.Errorf("write to session stdin: %w", err)
	}
	ms.info.State = protocol.SessionRunning
	ms.info.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	ms.mu.Unlock()

	s.emit(ms, adapter.Event{
		Kind:      adapter.EventUserPrompt,
		Text:      strings.TrimRight(input, "\r\n"),
		Timestamp: time.Now().UTC().Format(time.RFC3339Nano),
	})
	return protocol.DeliveryImmediate, nil
}

// SendApprovalResponse forwards an approval decision to a session's bidirectional
// harness stdin if the session is running with a HarnessAdapter.
func (s *Supervisor) SendApprovalResponse(sessionID string, resp protocol.ApprovalResponse) error {
	s.mu.RLock()
	ms, ok := s.sessions[sessionID]
	s.mu.RUnlock()
	if !ok || ms == nil {
		return nil
	}
	ms.mu.Lock()
	defer ms.mu.Unlock()
	if ms.adapter == nil || ms.stdin == nil || ms.info.State == protocol.SessionStopped || ms.info.State == protocol.SessionError {
		return nil
	}
	encoded, err := ms.adapter.EncodeApproval(resp)
	if err != nil {
		return err
	}
	if _, err := ms.stdin.Write(append(encoded, '\n')); err != nil {
		return err
	}
	if ms.info.State == protocol.SessionWaiting {
		ms.info.State = protocol.SessionRunning
		ms.info.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	}
	return nil
}

// InterruptSession sends a protocol-level interrupt to a running session's harness.
func (s *Supervisor) InterruptSession(sessionID string) error {
	s.mu.RLock()
	ms, ok := s.sessions[sessionID]
	s.mu.RUnlock()
	if !ok || ms == nil {
		return ErrSessionNotFound
	}
	ms.mu.Lock()
	defer ms.mu.Unlock()
	if ms.info.State == protocol.SessionStopped || ms.info.State == protocol.SessionError || ms.stdin == nil {
		return ErrSessionStopped
	}
	if ms.adapter != nil {
		encoded, err := ms.adapter.EncodeInterrupt()
		if err != nil {
			return err
		}
		_, err = ms.stdin.Write(append(encoded, '\n'))
		return err
	}
	return nil
}

// SetPermissionMode updates a session's permission mode while enforcing:
//  1. Owner-only guard loosening: any transition that loosens the permission guard
//     (strictness increases into a guard-loosening mode) requires isOwner == true.
//  2. Monotonic Dangerous flag: once Dangerous becomes true on a session, it never
//     reverts to false even if the permission mode is tightened later.
func (s *Supervisor) SetPermissionMode(sessionID string, mode protocol.PermissionMode, isOwner bool) (*protocol.SessionInfo, error) {
	if err := validatePermissionMode(mode); err != nil {
		return nil, err
	}
	s.mu.RLock()
	ms, ok := s.sessions[sessionID]
	s.mu.RUnlock()
	if !ok || ms == nil {
		return nil, ErrSessionNotFound
	}

	ms.mu.Lock()
	defer ms.mu.Unlock()

	if mode.Strictness() > ms.info.PermissionMode.Strictness() && mode.LoosensGuard() && !isOwner {
		return nil, ErrOwnerRequired
	}
	ms.info.PermissionMode = mode
	if mode.IsDangerous() {
		ms.info.Dangerous = true
	}
	ms.info.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	info := ms.info
	return &info, nil
}
