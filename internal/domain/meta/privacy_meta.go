package meta

import (
	"errors"
	"fmt"
	"strings"
)

// SessionScheme classifies the cloud publication scheme for a session.
type SessionScheme string

const (
	SchemePlain          SessionScheme = "plain"
	SchemeSessionOwnerV2 SessionScheme = "session_owner_v2"
	SchemeLocalOnly      SessionScheme = "local_only"
)

// AccountIdentity records the active committer account at settlement time,
// independent of the Git pusher or projected Git headers.
type AccountIdentity struct {
	Hub       string `json:"hub,omitempty"`
	AccountID string `json:"account_id"`
	Handle    string `json:"handle,omitempty"`
	Email     string `json:"email,omitempty"`
}

// Validate checks that AccountIdentity carries a non-empty account_id.
func (a *AccountIdentity) Validate() error {
	if a == nil {
		return nil
	}
	if strings.TrimSpace(a.AccountID) == "" {
		return errors.New("committer_account.account_id is required")
	}
	return nil
}

// SessionPrivacy records the registered privacy mode and ownership metadata
// attached to a session line in session/meta.json.
type SessionPrivacy struct {
	Scheme         SessionScheme `json:"scheme"`
	OwnerID        string        `json:"owner_id,omitempty"`
	RepositoryID   string        `json:"repository_id,omitempty"`
	ConfigRevision uint64        `json:"config_revision,omitempty"`
	ViewingKeyID   string        `json:"viewing_key_id,omitempty"`
	PolicyDigest   string        `json:"policy_digest,omitempty"`
}

// Validate enforces session_privacy invariants matching upstream Rust session_privacy.rs.
func (p *SessionPrivacy) Validate() error {
	if p == nil {
		return nil
	}
	switch p.Scheme {
	case SchemePlain, SchemeSessionOwnerV2, SchemeLocalOnly:
	default:
		return fmt.Errorf("invalid session_privacy.scheme %q", p.Scheme)
	}
	if p.Scheme == SchemeSessionOwnerV2 && strings.TrimSpace(p.OwnerID) == "" {
		return errors.New("session_privacy.owner_id is required for session_owner_v2")
	}
	return nil
}

// ForkOrigin records the exact source context copied when creating an independent fork.
type ForkOrigin struct {
	Repository    string `json:"repository,omitempty"`
	SourceRef     string `json:"source_ref,omitempty"`
	SourceCommit  string `json:"source_commit"`
	SourceSession string `json:"source_session,omitempty"`
	Turn          int    `json:"turn,omitempty"`
}

// Validate enforces fork_origin invariants.
func (f *ForkOrigin) Validate() error {
	if f == nil {
		return nil
	}
	if strings.TrimSpace(f.SourceCommit) == "" {
		return errors.New("fork_origin.source_commit is required")
	}
	return nil
}
