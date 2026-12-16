package privacy

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

// AccessRole identifies the caller's relationship to a session or repository.
type AccessRole string

const (
	RoleOwner        AccessRole = "owner"
	RoleCollaborator AccessRole = "collaborator"
	RoleReader       AccessRole = "reader"
	RoleAnonymous    AccessRole = "anonymous"
)

// SessionVisibility declares the publication visibility of a session snapshot.
type SessionVisibility string

const (
	VisibilityPublic    SessionVisibility = "public"
	VisibilityPrivate   SessionVisibility = "private"
	VisibilityEncrypted SessionVisibility = "encrypted"
	VisibilityLocalOnly SessionVisibility = "local_only"
)

// AccessRequest describes an access evaluation query for a session snapshot.
type AccessRequest struct {
	Role           AccessRole        `json:"role"`
	Visibility     SessionVisibility `json:"visibility"`
	PolicyMode     Mode              `json:"policy_mode"`
	SessionOwnerID string            `json:"session_owner_id,omitempty"`
	RequesterID    string            `json:"requester_id,omitempty"`
	HasViewingKey  bool              `json:"has_viewing_key"`
	HasGrant       bool              `json:"has_grant"`
}

// AccessDecision is the fail-closed result of evaluating an AccessRequest.
type AccessDecision struct {
	Allowed                 bool   `json:"allowed"`
	CanReadPublicProjection bool   `json:"can_read_public_projection"`
	CanDecryptPrivate       bool   `json:"can_decrypt_private"`
	RequiresRedaction       bool   `json:"requires_redaction"`
	Reason                  string `json:"reason"`
}

// EvaluateAccess performs a fail-closed access check matching upstream session_privacy semantics.
func EvaluateAccess(req AccessRequest) AccessDecision {
	if req.PolicyMode != "" && !req.PolicyMode.Valid() {
		return AccessDecision{
			Allowed: false,
			Reason:  fmt.Sprintf("fail-closed: invalid policy mode %q", req.PolicyMode),
		}
	}

	isOwner := req.Role == RoleOwner || (req.SessionOwnerID != "" && req.SessionOwnerID == req.RequesterID)

	switch req.Visibility {
	case VisibilityLocalOnly:
		if isOwner {
			return AccessDecision{
				Allowed:                 true,
				CanReadPublicProjection: true,
				CanDecryptPrivate:       true,
				Reason:                  "owner accessing local-only session",
			}
		}
		return AccessDecision{
			Allowed: false,
			Reason:  "local_only session cannot be accessed by non-owner",
		}

	case VisibilityEncrypted:
		if isOwner || (req.HasGrant && req.HasViewingKey) {
			return AccessDecision{
				Allowed:                 true,
				CanReadPublicProjection: true,
				CanDecryptPrivate:       req.HasViewingKey || isOwner,
				Reason:                  "authorized viewing key holder for encrypted session",
			}
		}
		if req.HasGrant || req.Role == RoleCollaborator {
			return AccessDecision{
				Allowed:                 true,
				CanReadPublicProjection: true,
				CanDecryptPrivate:       false,
				RequiresRedaction:       true,
				Reason:                  "public projection only without viewing key",
			}
		}
		return AccessDecision{
			Allowed: false,
			Reason:  "encrypted session requires ownership or explicit grant",
		}

	case VisibilityPrivate:
		if isOwner || req.Role == RoleCollaborator || req.HasGrant {
			return AccessDecision{
				Allowed:                 true,
				CanReadPublicProjection: true,
				CanDecryptPrivate:       isOwner || req.HasViewingKey,
				RequiresRedaction:       !isOwner && !req.HasViewingKey,
				Reason:                  "authorized access to private session",
			}
		}
		return AccessDecision{
			Allowed: false,
			Reason:  "private session denies unauthorized reader",
		}

	case VisibilityPublic:
		if req.PolicyMode == ModeStrict && !isOwner {
			return AccessDecision{
				Allowed:                 true,
				CanReadPublicProjection: true,
				CanDecryptPrivate:       false,
				RequiresRedaction:       true,
				Reason:                  "strict policy permits redacted public projection only",
			}
		}
		return AccessDecision{
			Allowed:                 true,
			CanReadPublicProjection: true,
			CanDecryptPrivate:       isOwner || req.HasViewingKey,
			RequiresRedaction:       !isOwner,
			Reason:                  "public session readable",
		}

	default:
		return AccessDecision{
			Allowed: false,
			Reason:  fmt.Sprintf("fail-closed: unrecognized visibility %q", req.Visibility),
		}
	}
}

// LocalReadBudget bounds offline history reading work units, bytes, and wall-clock deadline
// before allocating values or expanding native events (mirrors Rust storage::local_read).
type LocalReadBudget struct {
	remaining int
	readBytes int
	deadline  time.Time
}

var (
	ErrBudgetExhausted = errors.New("privacy: local history exceeds the shared work budget")
	ErrBudgetDeadline  = errors.New("privacy: local history deadline expired")
)

// NewLocalReadBudget creates a LocalReadBudget with remaining work units and optional timeout.
// If timeout <= 0, no wall-clock deadline is enforced.
func NewLocalReadBudget(remaining int, timeout time.Duration) *LocalReadBudget {
	var dl time.Time
	if timeout > 0 {
		dl = time.Now().Add(timeout)
	}
	return &LocalReadBudget{
		remaining: remaining,
		deadline:  dl,
	}
}

// Remaining returns the unspent work units.
func (b *LocalReadBudget) Remaining() int { return b.remaining }

// ReadBytes returns the total bytes recorded against this budget.
func (b *LocalReadBudget) ReadBytes() int { return b.readBytes }

// Expired reports whether the budget's wall-clock deadline has passed.
func (b *LocalReadBudget) Expired() bool {
	return !b.deadline.IsZero() && time.Now().After(b.deadline)
}

// RecordRead accounts for bytes read from disk or Git objects.
func (b *LocalReadBudget) RecordRead(n int) error {
	if n < 0 {
		return errors.New("privacy: negative read byte count")
	}
	b.readBytes += n
	return nil
}

// Spend deducts amount work units, failing if the deadline expired or remaining units are insufficient.
func (b *LocalReadBudget) Spend(amount int) error {
	if b.Expired() {
		return ErrBudgetDeadline
	}
	if amount < 0 {
		return errors.New("privacy: negative budget spend")
	}
	if amount > b.remaining {
		b.remaining = 0
		return ErrBudgetExhausted
	}
	b.remaining -= amount
	return nil
}

// AdmitJSON streams JSON tokens without allocating full object trees, charging 1 unit per token
// plus string length proportional units against the budget.
func (b *LocalReadBudget) AdmitJSON(data []byte) error {
	if err := b.RecordRead(len(data)); err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("privacy: invalid JSON during budget admission: %w", err)
		}
		cost := 1
		if s, ok := tok.(string); ok {
			cost += len(s) / 64
		}
		if err := b.Spend(cost); err != nil {
			return err
		}
	}
}

// AdmitJSONL admits every non-empty JSON line in data against the budget.
func (b *LocalReadBudget) AdmitJSONL(data []byte) error {
	for _, line := range bytes.Split(data, []byte("\n")) {
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) == 0 {
			continue
		}
		if err := b.AdmitJSON(trimmed); err != nil {
			return err
		}
	}
	return nil
}

// ViewComposeOptions configures VIEW event-id subset composition from LOG.
type ViewComposeOptions struct {
	IncludeKinds []string
	ExcludeKinds []string
	MaxEvents    int
	DropEmpty    bool
}

// ComposeView constructs a resume VIEW sequence as an ordered subset of logIDs
// based on event envelope/content metadata in eventsByID.
func ComposeView(logIDs []string, eventsByID map[string][]byte, opts ViewComposeOptions) ([]string, error) {
	inc := make(map[string]bool, len(opts.IncludeKinds))
	for _, k := range opts.IncludeKinds {
		inc[strings.ToLower(strings.TrimSpace(k))] = true
	}
	exc := make(map[string]bool, len(opts.ExcludeKinds))
	for _, k := range opts.ExcludeKinds {
		exc[strings.ToLower(strings.TrimSpace(k))] = true
	}

	view := make([]string, 0, len(logIDs))
	for _, id := range logIDs {
		raw, ok := eventsByID[id]
		if !ok {
			return nil, fmt.Errorf("privacy: missing event payload for %s", id)
		}
		if opts.DropEmpty && len(bytes.TrimSpace(raw)) == 0 {
			continue
		}
		if len(inc) > 0 || len(exc) > 0 {
			kind := extractEventKind(raw)
			if len(inc) > 0 && !inc[kind] {
				continue
			}
			if exc[kind] {
				continue
			}
		}
		view = append(view, id)
	}

	if opts.MaxEvents > 0 && len(view) > opts.MaxEvents {
		// Keep the most recent tail events for resume context.
		view = view[len(view)-opts.MaxEvents:]
	}
	return view, nil
}

// ValidateViewSubset verifies that every event ID in viewIDs is reachable from logIDs.
func ValidateViewSubset(logIDs, viewIDs []string) error {
	reachable := make(map[string]struct{}, len(logIDs))
	for _, id := range logIDs {
		reachable[id] = struct{}{}
	}
	for _, id := range viewIDs {
		if _, ok := reachable[id]; !ok {
			return fmt.Errorf("privacy: VIEW references event %s not reachable from LOG", id)
		}
	}
	return nil
}

func extractEventKind(raw []byte) string {
	var probe struct {
		Kind    string          `json:"kind"`
		Type    string          `json:"type"`
		Content json.RawMessage `json:"content"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil {
		return ""
	}
	if probe.Kind != "" {
		return strings.ToLower(strings.TrimSpace(probe.Kind))
	}
	if probe.Type != "" {
		return strings.ToLower(strings.TrimSpace(probe.Type))
	}
	if len(probe.Content) > 0 {
		var inner struct {
			Kind string `json:"kind"`
			Type string `json:"type"`
		}
		if err := json.Unmarshal(probe.Content, &inner); err == nil {
			if inner.Kind != "" {
				return strings.ToLower(strings.TrimSpace(inner.Kind))
			}
			if inner.Type != "" {
				return strings.ToLower(strings.TrimSpace(inner.Type))
			}
		}
	}
	return ""
}
