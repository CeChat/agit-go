package rc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/CeChat/agit-go/internal/protocol"
	"github.com/google/uuid"
)

var (
	// ErrApprovalNotFound is returned when deciding an unknown or already-resolved approval.
	ErrApprovalNotFound = errors.New("approval request not found")
	// ErrApprovalSessionMismatch is returned when approval.decide names a different session.
	ErrApprovalSessionMismatch = errors.New("approval request does not belong to this session")
)

type pendingApproval struct {
	req      protocol.ApprovalRequest
	decision chan protocol.ApprovalResponse
	once     sync.Once
}

func (p *pendingApproval) resolve(resp protocol.ApprovalResponse) {
	p.once.Do(func() {
		p.decision <- resp
		close(p.decision)
	})
}

// ApprovalEvent carries either an incoming approval.request or an approval.resolved notification.
type ApprovalEvent struct {
	Method   string
	Request  *protocol.ApprovalRequest
	Resolved *protocol.ApprovalResolved
}

type approvalSubscriber struct {
	sessionID string
	ch        chan ApprovalEvent
}

// ApprovalQueue coordinates interactive tool/command approval requests between
// supervised harnesses and local/remote operators or owners.
type ApprovalQueue struct {
	grants *GrantStore

	mu          sync.Mutex
	pending     map[string]*pendingApproval
	turnDenials map[string]uint32 // sessionID:turnID -> count
	targetDeny  map[string]uint32 // sessionID:turnID:tool:target -> count

	subMu sync.RWMutex
	subs  map[uint64]*approvalSubscriber
	subID atomic.Uint64
}

// NewApprovalQueue creates an interactive ApprovalQueue backed by grants (may be nil).
func NewApprovalQueue(grants *GrantStore) *ApprovalQueue {
	return &ApprovalQueue{
		grants:      grants,
		pending:     make(map[string]*pendingApproval),
		turnDenials: make(map[string]uint32),
		targetDeny:  make(map[string]uint32),
		subs:        make(map[uint64]*approvalSubscriber),
	}
}

// ClassifyApproval evaluates whether an approval request requires owner privilege
// based on its kind, command/tool, and workspace grant store.
func (q *ApprovalQueue) ClassifyApproval(req *protocol.ApprovalRequest) {
	if req == nil {
		return
	}
	if req.Kind == "" {
		req.Kind = protocol.ApprovalKindExec
	}
	if req.Kind == protocol.ApprovalKindPermissionEscalation {
		req.RequiresOwner = true
		if req.OwnerReason == "" {
			req.OwnerReason = protocol.OwnerReasonEscalates
		}
		return
	}
	if req.Kind == protocol.ApprovalKindFileChange {
		for _, p := range req.Paths {
			if strings.Contains(p, ".git/") || strings.HasPrefix(p, "/") || strings.Contains(p, "..") {
				req.RequiresOwner = true
				req.OwnerReason = protocol.OwnerReasonEscalates
				return
			}
		}
		req.RequiresOwner = false
		req.OwnerReason = ""
		return
	}

	// Exec classification: extract command head and check GrantStore.
	head := extractCommandHead(req.Input, req.Summary)
	if head != "" && q.grants != nil && q.grants.IsGranted(req.WorkspaceID, head) {
		req.RequiresOwner = false
		req.OwnerReason = ""
		return
	}
	req.RequiresOwner = true
	if req.OwnerReason == "" {
		req.OwnerReason = protocol.OwnerReasonUnprovable
	}
}

func extractCommandHead(input json.RawMessage, summary string) string {
	var m map[string]any
	if len(input) > 0 && json.Unmarshal(input, &m) == nil {
		for _, key := range []string{"command", "cmd"} {
			if v, ok := m[key].(string); ok && strings.TrimSpace(v) != "" {
				fields := strings.Fields(v)
				if len(fields) > 0 && IsBareCommandName(fields[0]) {
					return fields[0]
				}
			}
		}
	}
	fields := strings.Fields(summary)
	if len(fields) > 0 && IsBareCommandName(fields[0]) {
		return fields[0]
	}
	return ""
}

// Enqueue registers a pending approval request, emits an approval.request event,
// and returns the normalized request along with a channel that receives the decision.
func (q *ApprovalQueue) Enqueue(req protocol.ApprovalRequest) (protocol.ApprovalRequest, <-chan protocol.ApprovalResponse, error) {
	if strings.TrimSpace(req.SessionID) == "" {
		return req, nil, errors.New("session_id is required")
	}
	if strings.TrimSpace(req.ApprovalID) == "" {
		req.ApprovalID = "appr-" + uuid.NewString()
	}
	if req.RequestedAt == "" {
		req.RequestedAt = time.Now().UTC().Format(time.RFC3339Nano)
	}
	if req.TimeoutSecs == 0 {
		req.TimeoutSecs = 300
	}
	q.ClassifyApproval(&req)

	turnKey := req.SessionID + ":" + req.TurnID
	targetKey := turnKey + ":" + req.Tool + ":" + strings.Join(req.Paths, ",")

	q.mu.Lock()
	if _, exists := q.pending[req.ApprovalID]; exists {
		q.mu.Unlock()
		return req, nil, fmt.Errorf("approval_id %q already pending", req.ApprovalID)
	}
	req.DeniedThisTurn = q.turnDenials[turnKey]
	req.DeniedSameTarget = q.targetDeny[targetKey]
	pa := &pendingApproval{
		req:      req,
		decision: make(chan protocol.ApprovalResponse, 1),
	}
	q.pending[req.ApprovalID] = pa
	q.mu.Unlock()

	cp := req
	q.emit(ApprovalEvent{
		Method:  protocol.EventApprovalRequest,
		Request: &cp,
	})
	return req, pa.decision, nil
}

// RequestAndWait enqueues an approval request and blocks until decided, timed out, or ctx canceled.
func (q *ApprovalQueue) RequestAndWait(ctx context.Context, req protocol.ApprovalRequest) (protocol.ApprovalResponse, error) {
	enqueued, ch, err := q.Enqueue(req)
	if err != nil {
		return protocol.ApprovalResponse{}, err
	}
	timeout := time.Duration(enqueued.TimeoutSecs) * time.Second
	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case resp := <-ch:
		return resp, nil
	case <-ctx.Done():
		q.cancelPending(enqueued.ApprovalID, protocol.ApprovalDeny)
		return protocol.ApprovalResponse{
			ApprovalID: enqueued.ApprovalID,
			SessionID:  enqueued.SessionID,
			Decision:   protocol.ApprovalDeny,
			Scope:      protocol.ApprovalScopeOnce,
			Message:    "approval canceled",
		}, ctx.Err()
	case <-timer.C:
		q.cancelPending(enqueued.ApprovalID, protocol.ApprovalDeny)
		return protocol.ApprovalResponse{
			ApprovalID: enqueued.ApprovalID,
			SessionID:  enqueued.SessionID,
			Decision:   protocol.ApprovalDeny,
			Scope:      protocol.ApprovalScopeOnce,
			Message:    "approval timed out",
		}, context.DeadlineExceeded
	}
}

func (q *ApprovalQueue) cancelPending(approvalID string, decision protocol.ApprovalDecision) {
	q.mu.Lock()
	pa, ok := q.pending[approvalID]
	if ok {
		delete(q.pending, approvalID)
	}
	q.mu.Unlock()
	if !ok {
		return
	}
	pa.resolve(protocol.ApprovalResponse{
		ApprovalID: pa.req.ApprovalID,
		SessionID:  pa.req.SessionID,
		Decision:   decision,
		Scope:      protocol.ApprovalScopeOnce,
	})
	q.emit(ApprovalEvent{
		Method: protocol.EventApprovalResolve,
		Resolved: &protocol.ApprovalResolved{
			SessionID:  pa.req.SessionID,
			ApprovalID: pa.req.ApprovalID,
			Decision:   decision,
		},
	})
}

// Decide resolves a pending approval request, enforcing session routing and owner-only guards.
func (q *ApprovalQueue) Decide(resp protocol.ApprovalResponse, isOwner bool) (*protocol.ApprovalResolved, error) {
	if strings.TrimSpace(resp.ApprovalID) == "" || strings.TrimSpace(resp.SessionID) == "" {
		return nil, errors.New("approval_id and session_id are required")
	}
	if resp.Decision != protocol.ApprovalAllow && resp.Decision != protocol.ApprovalDeny {
		return nil, fmt.Errorf("invalid approval decision %q (expected allow or deny)", resp.Decision)
	}
	if resp.Scope == "" {
		resp.Scope = protocol.ApprovalScopeOnce
	}

	q.mu.Lock()
	pa, ok := q.pending[resp.ApprovalID]
	if !ok {
		q.mu.Unlock()
		return nil, ErrApprovalNotFound
	}
	if pa.req.SessionID != resp.SessionID {
		q.mu.Unlock()
		return nil, ErrApprovalSessionMismatch
	}
	// Owner-only enforcement: non-owners may deny, but may not allow owner-required requests.
	if resp.Decision == protocol.ApprovalAllow && pa.req.RequiresOwner && !isOwner {
		q.mu.Unlock()
		return nil, ErrOwnerRequired
	}
	delete(q.pending, resp.ApprovalID)
	if resp.Decision == protocol.ApprovalDeny {
		turnKey := pa.req.SessionID + ":" + pa.req.TurnID
		targetKey := turnKey + ":" + pa.req.Tool + ":" + strings.Join(pa.req.Paths, ",")
		q.turnDenials[turnKey]++
		q.targetDeny[targetKey]++
	}
	q.mu.Unlock()

	pa.resolve(resp)
	resolved := &protocol.ApprovalResolved{
		SessionID:  pa.req.SessionID,
		ApprovalID: pa.req.ApprovalID,
		Decision:   resp.Decision,
	}
	q.emit(ApprovalEvent{
		Method:   protocol.EventApprovalResolve,
		Resolved: resolved,
	})
	return resolved, nil
}

// Pending returns all currently pending approval requests (filtered by sessionID if non-empty).
func (q *ApprovalQueue) Pending(sessionID string) []protocol.ApprovalRequest {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := make([]protocol.ApprovalRequest, 0, len(q.pending))
	for _, pa := range q.pending {
		if sessionID != "" && pa.req.SessionID != sessionID {
			continue
		}
		out = append(out, pa.req)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].RequestedAt == out[j].RequestedAt {
			return out[i].ApprovalID < out[j].ApprovalID
		}
		return out[i].RequestedAt < out[j].RequestedAt
	})
	return out
}

// Subscribe registers a listener for approval.request and approval.resolved events.
func (q *ApprovalQueue) Subscribe(sessionID string) (<-chan ApprovalEvent, func()) {
	id := q.subID.Add(1)
	ch := make(chan ApprovalEvent, 64)
	q.subMu.Lock()
	q.subs[id] = &approvalSubscriber{sessionID: sessionID, ch: ch}
	q.subMu.Unlock()

	unsub := func() {
		q.subMu.Lock()
		if sub, ok := q.subs[id]; ok {
			delete(q.subs, id)
			close(sub.ch)
		}
		q.subMu.Unlock()
	}
	return ch, unsub
}

func (q *ApprovalQueue) emit(ev ApprovalEvent) {
	sid := ""
	if ev.Request != nil {
		sid = ev.Request.SessionID
	} else if ev.Resolved != nil {
		sid = ev.Resolved.SessionID
	}
	q.subMu.RLock()
	defer q.subMu.RUnlock()
	for _, sub := range q.subs {
		if sub.sessionID != "" && sub.sessionID != sid {
			continue
		}
		select {
		case sub.ch <- ev:
		default:
		}
	}
}
