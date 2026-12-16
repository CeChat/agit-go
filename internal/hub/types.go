// Package hub implements the HTTP and authenticated Git client for the AgentGit Hub.
package hub

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// Protocol header and schema constants matching the upstream Rust Hub client.
const (
	ExpectedAgentIDHeader      = "X-AgentGit-Expected-Agent-Id"
	AcceptSecretFindingsHeader = "X-AgentGit-Accept-Secret-Findings"
	CarriedRecordsProofHeader  = "x-agentgit-carried-records-proof"
	CarriedRecordsProof        = "v1"
	ActivitySchemaHeader       = "x-agentgit-activity-schema"
	ActivitySchemaVersion      = 4
	DefaultActivityLimit       = 50
	MaxActivityLimit           = 200
	PrivacyPreviewIDHeader     = "X-AgentGit-Privacy-Preview-Id"
	PrivacyReceiverScopeHeader = "X-AgentGit-Privacy-Receiver-Scope"
	SecretValueIdentityScheme  = "sha256-v1"
)

// ErrAuthorizationPending is returned by PollDeviceLogin when the user has not
// yet approved the device-code sign-in request in their browser.
var ErrAuthorizationPending = errors.New("authorization pending")

// APIError represents an explicit HTTP error response returned by the Hub.
type APIError struct {
	StatusCode int
	Kind       string
	Message    string
	Hub        string
	Subject    string
}

// Error implements the error interface.
func (e *APIError) Error() string {
	if e.StatusCode == 404 && e.Subject != "" {
		return fmt.Sprintf("repository %s not found on %s (or private without access)", e.Subject, e.Hub)
	}
	msg := strings.TrimSpace(e.Message)
	if msg == "" {
		msg = fmt.Sprintf("hub returned HTTP %d", e.StatusCode)
	}
	if e.Kind != "" {
		return fmt.Sprintf("hub error (%d %s): %s", e.StatusCode, e.Kind, msg)
	}
	return fmt.Sprintf("hub error (%d): %s", e.StatusCode, msg)
}

// IsNotFound reports whether the error is an HTTP 404 response.
func (e *APIError) IsNotFound() bool {
	return e != nil && e.StatusCode == 404
}

// IsUnauthorized reports whether the error is an HTTP 401 response.
func (e *APIError) IsUnauthorized() bool {
	return e != nil && e.StatusCode == 401
}

// IsConflict reports whether the error is an HTTP 409 response.
func (e *APIError) IsConflict() bool {
	return e != nil && e.StatusCode == 409
}

// UserInfo describes the currently authenticated Hub account.
type UserInfo struct {
	ID          string `json:"id,omitempty"`
	AccountID   string `json:"account_id,omitempty"`
	Username    string `json:"username"`
	Email       string `json:"email,omitempty"`
	DisplayName string `json:"display_name,omitempty"`
}

// LoginResponse holds the token pair and account metadata returned by password sign-in.
type LoginResponse struct {
	AccountID        string `json:"account_id,omitempty"`
	Username         string `json:"username"`
	Email            string `json:"email,omitempty"`
	AccessToken      string `json:"access_token"`
	AccessExpiresAt  string `json:"access_expires_at,omitempty"`
	RefreshToken     string `json:"refresh_token"`
	RefreshExpiresAt string `json:"refresh_expires_at,omitempty"`
}

// DeviceLoginStart holds the payload returned when initiating a device-code login flow.
type DeviceLoginStart struct {
	DeviceCode      string `json:"device_code"`
	UserCode        string `json:"user_code"`
	VerificationURI string `json:"verification_uri"`
	Interval        int    `json:"interval"`
	ExpiresIn       int    `json:"expires_in"`
}

// HealthInfo describes the response from GET /api/health.
type HealthInfo struct {
	Status  string `json:"status"`
	Version string `json:"version,omitempty"`
}

// CreateRepoRequest defines parameters for creating a repository on the Hub.
type CreateRepoRequest struct {
	Name        string `json:"name"`
	Owner       string `json:"owner,omitempty"`
	Visibility  string `json:"visibility,omitempty"` // "public" or "private"
	Description string `json:"description,omitempty"`
}

// RepoInfo describes a repository hosted on the Hub.
type RepoInfo struct {
	ID            string `json:"id,omitempty"`
	AgentID       string `json:"agent_id,omitempty"`
	ForkedFrom    string `json:"forked_from,omitempty"`
	Owner         string `json:"owner"`
	Name          string `json:"name"`
	FullName      string `json:"full_name,omitempty"`
	Visibility    string `json:"visibility,omitempty"`
	Description   string `json:"description,omitempty"`
	CloneURL      string `json:"clone_url,omitempty"`
	PushURL       string `json:"push_url,omitempty"`
	WebURL        string `json:"web_url,omitempty"`
	DefaultBranch string `json:"default_branch,omitempty"`
	SessionCount  int    `json:"session_count,omitempty"`
	LastGist      string `json:"last_gist,omitempty"`
	CreatedAt     string `json:"created_at,omitempty"`
	UpdatedAt     string `json:"updated_at,omitempty"`
}

// ── Remote PRs ───────────────────────────────────────────────────────────────

// PR describes a pull request on the Hub.
type PR struct {
	ID           uint64 `json:"id"`
	Source       string `json:"source"`
	TargetBranch string `json:"target_branch"`
	State        string `json:"state"`
	Title        string `json:"title,omitempty"`
	Summary      string `json:"summary,omitempty"`
}

// CreatePRRequest defines parameters for creating a pull request against a target repository.
type CreatePRRequest struct {
	SourceOwner           string `json:"source_owner"`
	SourceName            string `json:"source_name"`
	ExpectedSourceAgentID string `json:"expected_source_agent_id"`
	SourceBranch          string `json:"source_branch"`
	SourceHead            string `json:"source_head"`
	TargetBranch          string `json:"target_branch"`
	Message               string `json:"message,omitempty"`
}

// PRMergeResponse describes the merge mode chosen by the Hub when landing a PR.
type PRMergeResponse struct {
	Mode string `json:"mode"`
}

// ── Repo & Org Collaboration ─────────────────────────────────────────────────

// Collaborator describes a collaborator entry returned by GET /api/agents/{owner}/{name}/collaborators.
type Collaborator struct {
	Username string `json:"username"`
	Role     string `json:"role"`
}

// RepoInviteRequest defines parameters for minting a repository invitation link.
type RepoInviteRequest struct {
	Role            string `json:"role"`
	ExpectedAgentID string `json:"expected_agent_id"`
	SessionID       string `json:"session_id,omitempty"`
}

// RepositoryInvitation describes a repository invitation link (without the secret token).
type RepositoryInvitation struct {
	ID        string `json:"id"`
	Role      string `json:"role"`
	CreatedBy string `json:"created_by,omitempty"`
	CreatedAt string `json:"created_at,omitempty"`
}

// CreatedInvitation is returned when minting a new repository invitation link.
type CreatedInvitation struct {
	Invitation RepositoryInvitation `json:"invitation"`
	Token      string               `json:"token"`
}

// OrgView describes the caller's membership and permissions in an organization.
type OrgView struct {
	Name                         string `json:"name"`
	Role                         string `json:"role,omitempty"`
	CanCreatePrivateRepositories *bool  `json:"can_create_private_repositories,omitempty"`
	BasePermission               string `json:"base_permission,omitempty"`
}

// OrgInvitation describes a pending organization member invitation.
type OrgInvitation struct {
	Org       string `json:"org"`
	Username  string `json:"username"`
	Role      string `json:"role"`
	ExpiresAt string `json:"expires_at"`
}

// OrgInvitationResult wraps a created or existing organization invitation.
type OrgInvitationResult struct {
	Invitation OrgInvitation `json:"invitation"`
	Created    bool          `json:"created"`
}

// TeamMember describes a member of an organization team.
type TeamMember struct {
	Username string `json:"username"`
}

// TeamView describes a team within an organization.
type TeamView struct {
	Name    string       `json:"name"`
	Members []TeamMember `json:"members,omitempty"`
}

// SessionAuthor counts sessions started by one author in a repository.
type SessionAuthor struct {
	Username string `json:"username"`
	Count    uint64 `json:"count"`
}

// SessionAuthors summarizes session authorship counts for a repository.
type SessionAuthors struct {
	Authors      []SessionAuthor `json:"authors"`
	Unattributed uint64          `json:"unattributed"`
	Truncated    bool            `json:"truncated"`
}

// ── Sharing ──────────────────────────────────────────────────────────────────

// ShareRequest defines parameters for creating a shareable link on the Hub.
type ShareRequest struct {
	Owner         string  `json:"owner,omitempty"`
	Repo          string  `json:"repo,omitempty"`
	SessionID     string  `json:"session_id,omitempty"`
	Title         string  `json:"title,omitempty"`
	ExpiresIn     string  `json:"expires_in,omitempty"`
	Visibility    string  `json:"visibility,omitempty"`
	Redact        bool    `json:"redact,omitempty"`
	FormatVersion uint32  `json:"format_version,omitempty"`
	Payload       string  `json:"payload,omitempty"`
	Encrypted     bool    `json:"encrypted,omitempty"`
	ExpireSeconds int64   `json:"expire_seconds,omitempty"`
	MaxViews      *uint32 `json:"max_views,omitempty"`
	PasswordHash  string  `json:"password_hash,omitempty"`
}

// ShareInfo describes a created share link on the Hub.
type ShareInfo struct {
	ID            string `json:"id,omitempty"`
	FormatVersion uint32 `json:"format_version,omitempty"`
	Slug          string `json:"slug"`
	URL           string `json:"url"`
	Owner         string `json:"owner,omitempty"`
	Repo          string `json:"repo,omitempty"`
	SessionID     string `json:"session_id,omitempty"`
	CreatedAt     string `json:"created_at,omitempty"`
	ExpiresAt     string `json:"expires_at,omitempty"`
}

// ── Visibility (2-step public promotion) ─────────────────────────────────────

// SecretRuleFinding counts hits for a single secret detection rule.
type SecretRuleFinding struct {
	ID    string `json:"id"`
	Count uint64 `json:"count"`
}

// PublicationFindings summarizes secret-scan findings during public visibility preparation.
type PublicationFindings struct {
	SuspectedSecrets uint64              `json:"suspected_secrets"`
	Truncated        bool                `json:"truncated,omitempty"`
	Rules            []SecretRuleFinding `json:"rules,omitempty"`
	Complete         bool                `json:"complete"`
}

// SecretFindingLocation locates a redacted secret finding in a repository file.
type SecretFindingLocation struct {
	Rule     string `json:"rule"`
	File     string `json:"file"`
	Line     int    `json:"line"`
	Redacted string `json:"redacted"`
}

// PublicationSnapshot binds the refs and ruleset digests inspected during prepare.
type PublicationSnapshot struct {
	RefsDigest    string `json:"refs_digest"`
	RulesetDigest string `json:"ruleset_digest"`
}

// PreparePublicResponse is returned by POST /api/agents/{owner}/{name}/visibility/public/prepare.
type PreparePublicResponse struct {
	IntentID           string                  `json:"intent_id"`
	ExpiresAt          string                  `json:"expires_at"`
	ConfirmationPhrase string                  `json:"confirmation_phrase"`
	Snapshot           PublicationSnapshot     `json:"snapshot"`
	Findings           PublicationFindings     `json:"findings"`
	FindingLocations   []SecretFindingLocation `json:"finding_locations,omitempty"`
	Warning            string                  `json:"warning"`
}

// ConfirmPublicVisibilityRequest confirms a prepared public visibility transition.
type ConfirmPublicVisibilityRequest struct {
	IntentID             string `json:"intent_id"`
	Confirmation         string `json:"confirmation"`
	AcceptSecretFindings bool   `json:"accept_secret_findings"`
	ExpectedAgentID      string `json:"expected_agent_id"`
}

// ── Privacy Vault, Keys, Grants & Publication ────────────────────────────────

// AccountSessionKey describes an account's X25519 session public key registered on the Hub.
type AccountSessionKey struct {
	AccountID          string `json:"account_id"`
	KeyVersion         uint64 `json:"key_version"`
	PublicKeyAlgorithm string `json:"public_key_algorithm"`
	PublicKey          string `json:"public_key"`
}

// SessionKeyReadiness is returned by POST /api/me/session-key/ensure.
type SessionKeyReadiness struct {
	Ready bool              `json:"ready"`
	Key   AccountSessionKey `json:"key"`
}

// SessionOwner identifies the owner of a session privacy configuration.
type SessionOwner struct {
	Kind      string `json:"kind,omitempty"`
	AccountID string `json:"account_id,omitempty"`
	User      string `json:"user,omitempty"`
}

// SessionPrivacy specifies the encryption scheme and ownership metadata for a session.
type SessionPrivacy struct {
	Scheme string        `json:"scheme"`
	Hub    string        `json:"hub,omitempty"`
	Owner  *SessionOwner `json:"owner,omitempty"`
}

// SessionPrivacyConfig describes the Hub-persisted privacy configuration for a session.
type SessionPrivacyConfig struct {
	RepositoryID string         `json:"repository_id"`
	SessionID    string         `json:"session_id"`
	Revision     uint64         `json:"revision,omitempty"`
	Privacy      SessionPrivacy `json:"privacy"`
}

// SessionPrivacyResponse is returned by GET/POST .../sessions/{session}/privacy-config.
type SessionPrivacyResponse struct {
	Config   SessionPrivacyConfig `json:"config"`
	OwnerKey *AccountSessionKey   `json:"owner_key,omitempty"`
}

// OwnerKeyBinding identifies an account key version bound to a snapshot.
type OwnerKeyBinding struct {
	AccountID  string `json:"account_id"`
	KeyVersion uint64 `json:"key_version"`
}

// SessionBinding binds a session snapshot to its repository, commit, and owner key.
type SessionBinding struct {
	RepositoryID       string          `json:"repository_id"`
	SessionID          string          `json:"session_id"`
	PublishedSessionID string          `json:"published_session_id,omitempty"`
	SourceCommit       string          `json:"source_commit,omitempty"`
	OwnerKey           OwnerKeyBinding `json:"owner_key"`
}

// AcceptedSnapshot identifies an accepted encrypted publication snapshot.
type AcceptedSnapshot struct {
	Binding         SessionBinding `json:"binding"`
	PublishedCommit string         `json:"published_commit"`
	EnvelopeDigest  string         `json:"envelope_digest"`
}

// ContentKeyResponse is returned by POST .../sessions/{session}/original-key.
type ContentKeyResponse struct {
	Snapshot     AcceptedSnapshot `json:"snapshot"`
	ContentKey   string           `json:"content_key,omitempty"`
	WrappedKey   string           `json:"wrapped_key,omitempty"`
	RecipientID  string           `json:"recipient_id,omitempty"`
	KeyAlgorithm string           `json:"key_algorithm,omitempty"`
	EphemeralKey string           `json:"ephemeral_public_key,omitempty"`
	Nonce        string           `json:"nonce,omitempty"`
	Ciphertext   string           `json:"ciphertext,omitempty"`
}

// GrantTarget scopes an original-access grant operation to a session or a specific commit.
type GrantTarget struct {
	Scope             string `json:"scope"` // "session" or "commit"
	AgentID           string `json:"agent_id"`
	SessionID         string `json:"session_id"`
	PublishedCommitID string `json:"published_commit_id,omitempty"`
	EnvelopeDigest    string `json:"envelope_digest,omitempty"`
}

// GrantMember describes an eligible account in a grant preview.
type GrantMember struct {
	AccountID string `json:"account_id"`
	Username  string `json:"username"`
}

// GrantPreview is returned by POST .../original-grants/preview.
type GrantPreview struct {
	ID             string        `json:"id"`
	Target         GrantTarget   `json:"target"`
	PolicyRevision int64         `json:"policy_revision"`
	GrantRevision  int64         `json:"grant_revision"`
	Members        []GrantMember `json:"members"`
	ExpiresAt      string        `json:"expires_at"`
}

// ReaderAccess describes detailed reader eligibility flags for an original snapshot.
type ReaderAccess struct {
	CurrentMember                bool `json:"current_member"`
	OwnerDefault                 bool `json:"owner_default"`
	CommitterDefault             bool `json:"committer_default"`
	ExplicitGrant                bool `json:"explicit_grant"`
	SessionExplicitGrant         bool `json:"session_explicit_grant"`
	Revoked                      bool `json:"revoked"`
	SessionRevoked               bool `json:"session_revoked"`
	DefaultSuppressed            bool `json:"default_suppressed"`
	MembershipInvalidated        bool `json:"membership_invalidated"`
	SessionMembershipInvalidated bool `json:"session_membership_invalidated"`
}

// OriginalReader describes one reader's access state for an original snapshot.
type OriginalReader struct {
	AccountID                    string `json:"account_id"`
	Username                     string `json:"username,omitempty"`
	CurrentMember                bool   `json:"current_member"`
	OwnerDefault                 bool   `json:"owner_default"`
	CommitterDefault             bool   `json:"committer_default"`
	ExplicitGrant                bool   `json:"explicit_grant"`
	SessionExplicitGrant         bool   `json:"session_explicit_grant"`
	SessionRevoked               bool   `json:"session_revoked"`
	DefaultSuppressed            bool   `json:"default_suppressed"`
	SessionMembershipInvalidated bool   `json:"session_membership_invalidated"`
	Revoked                      bool   `json:"revoked"`
	MembershipInvalidated        bool   `json:"membership_invalidated"`
	CanRead                      bool   `json:"can_read"`
}

// GrantState is returned by GET .../original-grants.
type GrantState struct {
	Target         GrantTarget      `json:"target"`
	PolicyRevision int64            `json:"policy_revision"`
	GrantRevision  int64            `json:"grant_revision"`
	Readers        []OriginalReader `json:"readers"`
}

// GrantOperation describes the action in a GrantMutation ("grant", "revoke", or "stop_explicit").
type GrantOperation struct {
	Operation string `json:"operation"` // "grant", "revoke", "stop_explicit"
	PreviewID string `json:"preview_id,omitempty"`
	AccountID string `json:"account_id,omitempty"`
}

// GrantMutation is sent to POST .../original-grants to grant or revoke original access.
type GrantMutation struct {
	Target                 GrantTarget    `json:"target"`
	ExpectedPolicyRevision int64          `json:"expected_policy_revision"`
	ExpectedGrantRevision  int64          `json:"expected_grant_revision"`
	IdempotencyKey         string         `json:"idempotency_key"`
	Action                 GrantOperation `json:"action"`
}

// GrantResult is returned by POST .../original-grants.
type GrantResult struct {
	Target         GrantTarget `json:"target"`
	PolicyRevision int64       `json:"policy_revision"`
	GrantRevision  int64       `json:"grant_revision"`
}

// SessionGrantPolicy describes the grant scope policy for a session.
type SessionGrantPolicy struct {
	AgentID        string `json:"agent_id"`
	SessionID      string `json:"session_id"`
	GrantScope     string `json:"grant_scope"` // "session" or "commit"
	PolicyRevision int64  `json:"policy_revision"`
	GrantRevision  int64  `json:"grant_revision"`
}

// GrantPolicyMutation updates a session's grant scope policy.
type GrantPolicyMutation struct {
	Target                 GrantTarget `json:"target"`
	GrantScope             string      `json:"grant_scope"`
	ExpectedPolicyRevision int64       `json:"expected_policy_revision"`
	ExpectedGrantRevision  int64       `json:"expected_grant_revision"`
	IdempotencyKey         string      `json:"idempotency_key"`
}

// GrantPolicyResult is returned by POST .../original-grant-policy.
type GrantPolicyResult struct {
	Policy              SessionGrantPolicy `json:"policy"`
	ConvertedRecipients uint64             `json:"converted_recipients"`
	ConvertedSnapshots  uint64             `json:"converted_snapshots"`
}

// PublicationCapabilities describes viewer capabilities for a published session commit.
type PublicationCapabilities struct {
	CanReadOriginal         bool          `json:"can_read_original"`
	CanManageOriginalGrants bool          `json:"can_manage_original_grants"`
	Reader                  *ReaderAccess `json:"reader,omitempty"`
}

// PublicationStatus is returned by GET .../sessions/{session}/privacy?ref={commit}.
type PublicationStatus struct {
	AgentID        string                   `json:"agent_id"`
	SessionID      string                   `json:"session_id"`
	Commit         string                   `json:"commit"`
	Scheme         string                   `json:"scheme"`
	Snapshot       *AcceptedSnapshot        `json:"snapshot,omitempty"`
	EnvelopeBytes  string                   `json:"envelope_bytes,omitempty"`
	Capabilities   *PublicationCapabilities `json:"capabilities,omitempty"`
	GrantPolicy    *SessionGrantPolicy      `json:"grant_policy,omitempty"`
	OriginalStatus string                   `json:"original_status,omitempty"`
	DisplayStatus  string                   `json:"display_status,omitempty"`
}

// MandatoryPolicy describes the repository or org mandatory privacy policy returned by the Hub.
type MandatoryPolicy struct {
	Version                  uint32   `json:"version"`
	Source                   string   `json:"source"`
	RequireEnvelope          bool     `json:"require_envelope"`
	RequireSessionConfig     bool     `json:"require_session_config,omitempty"`
	PublicationFormatVersion uint32   `json:"publication_format_version"`
	ProtectedPaths           []string `json:"protected_paths"`
	ContentPolicyDigest      string   `json:"content_policy_digest,omitempty"`
}

// PrivacyStrategyRequest registers a repository's privacy publication strategy.
type PrivacyStrategyRequest struct {
	ExpectedRepositoryID     string         `json:"expected_repository_id"`
	PolicyVersion            uint32         `json:"policy_version"`
	PolicyDigest             string         `json:"policy_digest"`
	PublicationFormatVersion uint32         `json:"publication_format_version"`
	Summary                  map[string]any `json:"summary,omitempty"`
}

// PrivacyStrategyResponse is returned by PUT /api/agents/{owner}/{name}/privacy/strategy.
type PrivacyStrategyResponse struct {
	AgentID                  string          `json:"agent_id"`
	PolicyVersion            uint32          `json:"policy_version"`
	PolicyDigest             string          `json:"policy_digest"`
	PublicationFormatVersion uint32          `json:"publication_format_version"`
	MandatoryPolicyDigest    string          `json:"mandatory_policy_digest"`
	MandatoryPolicy          MandatoryPolicy `json:"mandatory_policy"`
}

// PublicationPreviewRequest requests a publication receipt preview for a Git push transition.
type PublicationPreviewRequest struct {
	SnapshotDigest        string          `json:"snapshot_digest"`
	PolicyDigest          string          `json:"policy_digest"`
	ReceiverScope         string          `json:"receiver_scope"`
	EnvelopeFormatVersion uint32          `json:"envelope_format_version"`
	ExpectedRefsDigest    string          `json:"expected_refs_digest"`
	TargetRefsDigest      string          `json:"target_refs_digest"`
	Manifest              json.RawMessage `json:"manifest,omitempty"`
	PlannedRefs           []string        `json:"planned_refs,omitempty"`
}

// PublicationPreviewResponse is returned by POST /api/agents/{owner}/{name}/privacy/publication/preview.
type PublicationPreviewResponse struct {
	PreviewID             string `json:"preview_id"`
	SnapshotDigest        string `json:"snapshot_digest"`
	PolicyDigest          string `json:"policy_digest"`
	ReceiverScope         string `json:"receiver_scope"`
	EnvelopeFormatVersion uint32 `json:"envelope_format_version"`
	ExpectedRefsDigest    string `json:"expected_refs_digest"`
	TargetRefsDigest      string `json:"target_refs_digest"`
	MandatoryPolicyDigest string `json:"mandatory_policy_digest"`
	ExpiresAt             string `json:"expires_at"`
}

// PublicationConfirmRequest confirms a previewed publication receipt.
type PublicationConfirmRequest struct {
	PreviewID             string          `json:"preview_id"`
	SnapshotDigest        string          `json:"snapshot_digest"`
	PolicyDigest          string          `json:"policy_digest"`
	ReceiverScope         string          `json:"receiver_scope"`
	EnvelopeFormatVersion uint32          `json:"envelope_format_version"`
	ExpectedRefsDigest    string          `json:"expected_refs_digest"`
	TargetRefsDigest      string          `json:"target_refs_digest"`
	Manifest              json.RawMessage `json:"manifest,omitempty"`
}

// PublicationConfirmResponse is returned by POST /api/agents/{owner}/{name}/privacy/publication/confirm.
type PublicationConfirmResponse struct {
	PreviewID             string `json:"preview_id"`
	SnapshotDigest        string `json:"snapshot_digest"`
	PolicyDigest          string `json:"policy_digest"`
	ReceiverScope         string `json:"receiver_scope"`
	EnvelopeFormatVersion uint32 `json:"envelope_format_version"`
	ExpectedRefsDigest    string `json:"expected_refs_digest"`
	TargetRefsDigest      string `json:"target_refs_digest"`
	MandatoryPolicyDigest string `json:"mandatory_policy_digest"`
}

// ── Search (Legacy + Scoped & Paginated) ─────────────────────────────────────

// SearchHit represents a single search result returned by the Hub.
type SearchHit struct {
	ID            string   `json:"id,omitempty"`
	Agent         string   `json:"agent,omitempty"`
	Owner         string   `json:"owner,omitempty"`
	Repo          string   `json:"repo,omitempty"`
	SessionID     string   `json:"session_id,omitempty"`
	Title         string   `json:"title,omitempty"`
	Snippet       string   `json:"snippet,omitempty"`
	Excerpt       string   `json:"excerpt,omitempty"`
	URL           string   `json:"url,omitempty"`
	Outcome       string   `json:"outcome,omitempty"`
	Confidence    string   `json:"confidence,omitempty"`
	OutcomeReason string   `json:"outcome_reason,omitempty"`
	Scope         string   `json:"scope,omitempty"`
	Secondhand    bool     `json:"secondhand,omitempty"`
	Runtime       string   `json:"runtime,omitempty"`
	Tool          string   `json:"tool,omitempty"`
	Paths         []string `json:"paths,omitempty"`
	Turns         int      `json:"turns,omitempty"`
	OtherHits     int      `json:"other_hits,omitempty"`
	Timestamp     string   `json:"timestamp,omitempty"`
	Line          int      `json:"line,omitempty"`
	GroupSize     int      `json:"group_size,omitempty"`
	Grouped       []string `json:"grouped,omitempty"`
	Score         float64  `json:"score,omitempty"`
	UpdatedAt     string   `json:"updated_at,omitempty"`
}

// SearchFilters restricts scoped Hub searches by code origin, author, or time range.
type SearchFilters struct {
	CodeOrigin string `json:"code_origin,omitempty"`
	Author     string `json:"author,omitempty"`
	Since      string `json:"since,omitempty"`
	Before     string `json:"before,omitempty"`
}

// SearchHubRequest defines parameters for scoped and paginated Hub search (GET /api/search/{kind}).
type SearchHubRequest struct {
	Kind    string // "sessions", "agents", "prs", or "people"
	Query   string
	Scope   string
	Sort    string
	Page    int
	Per     int
	Filters SearchFilters
}

// SearchPage is the paginated search envelope returned by GET /api/search/{kind}.
type SearchPage[T any] struct {
	AppliedScope   string        `json:"applied_scope,omitempty"`
	Kind           string        `json:"type,omitempty"`
	AppliedFilters SearchFilters `json:"applied_filters,omitempty"`
	Total          int           `json:"total"`
	Page           int           `json:"page,omitempty"`
	Per            int           `json:"per,omitempty"`
	Items          []T           `json:"items,omitempty"`
	Incomplete     bool          `json:"incomplete,omitempty"`
	Unknown        []string      `json:"unknown,omitempty"`
	Terms          []string      `json:"terms,omitempty"`
}

// AgentHit represents a repository hit in GET /api/search/agents.
type AgentHit struct {
	Owner      string `json:"owner"`
	Name       string `json:"name"`
	Slug       string `json:"slug"`
	Visibility string `json:"visibility"`
	Category   string `json:"category,omitempty"`
	Fork       bool   `json:"fork,omitempty"`
	SizeBytes  int64  `json:"size_bytes,omitempty"`
	UpdatedAt  string `json:"updated_at,omitempty"`
	URL        string `json:"url,omitempty"`
}

// PRHit represents a pull request hit in GET /api/search/prs.
type PRHit struct {
	Number       int64    `json:"number"`
	Agent        string   `json:"agent"`
	Title        string   `json:"title,omitempty"`
	State        string   `json:"state"`
	Source       string   `json:"source,omitempty"`
	TargetBranch string   `json:"target_branch,omitempty"`
	CreatedBy    string   `json:"created_by,omitempty"`
	UpdatedAt    string   `json:"updated_at,omitempty"`
	MatchedIn    []string `json:"matched_in,omitempty"`
	URL          string   `json:"url,omitempty"`
}

// PersonHit represents a user or org hit in GET /api/search/people.
type PersonHit struct {
	Name   string `json:"name"`
	Kind   string `json:"kind"` // "user" or "org"
	Agents int64  `json:"agents,omitempty"`
	URL    string `json:"url,omitempty"`
}

// SearchCounts describes per-category hit counts returned by GET /api/search/counts.
type SearchCounts struct {
	Sessions           int   `json:"sessions"`
	Agents             int64 `json:"agents"`
	PRs                int64 `json:"prs"`
	People             int64 `json:"people"`
	SessionsIncomplete bool  `json:"sessions_incomplete,omitempty"`
}

// ── Activity & Reports ───────────────────────────────────────────────────────

// ActivityQuery defines filter and pagination parameters for GET /api/agents/{owner}/{name}/activity.
type ActivityQuery struct {
	Author    string `json:"author"`
	Since     string `json:"since"`
	Before    string `json:"before"`
	Session   string `json:"session,omitempty"`
	Cursor    string `json:"cursor,omitempty"`
	Limit     int    `json:"limit,omitempty"`
	Assistant string `json:"assistant,omitempty"` // "" / "all" or "last"
}

// ActivitySelection is the normalized filter selection echoed by the Hub.
type ActivitySelection struct {
	Author    string `json:"author"`
	Since     string `json:"since"`
	Before    string `json:"before"`
	Session   string `json:"session,omitempty"`
	Assistant string `json:"assistant,omitempty"`
	SelectBy  string `json:"select_by,omitempty"`
}

// ActivityReason explains skipped or incomplete items in an activity page.
type ActivityReason struct {
	Count    uint64   `json:"count"`
	Examples []string `json:"examples,omitempty"`
}

// ActivityMessage represents one message chunk in an activity contribution.
type ActivityMessage struct {
	Role         string `json:"role"`
	Line         int    `json:"line"`
	SentAt       string `json:"sent_at"`
	SentBasis    string `json:"sent_basis"`
	Text         string `json:"text"`
	TextOffset   int    `json:"text_offset,omitempty"`
	TextComplete *bool  `json:"text_complete,omitempty"`
}

// ActivityContribution represents one commit's newly saved messages.
type ActivityContribution struct {
	Session         string            `json:"session"`
	Commit          string            `json:"commit"`
	Turn            *uint32           `json:"turn,omitempty"`
	SavedAt         string            `json:"saved_at"`
	TimeBasis       string            `json:"time_basis"`
	AuthorAccountID string            `json:"author_account_id,omitempty"`
	AuthorName      string            `json:"author_name,omitempty"`
	AuthorEmail     string            `json:"author_email,omitempty"`
	Messages        []ActivityMessage `json:"messages"`
}

// ActivityPage is returned by GET /api/agents/{owner}/{name}/activity.
type ActivityPage struct {
	SchemaVersion  uint32                    `json:"schema_version"`
	Repo           string                    `json:"repo"`
	AppliedFilters ActivitySelection         `json:"applied_filters"`
	Contributions  []ActivityContribution    `json:"contributions"`
	HasMore        bool                      `json:"has_more"`
	NextCursor     string                    `json:"next_cursor,omitempty"`
	Incomplete     bool                      `json:"incomplete"`
	Reasons        map[string]ActivityReason `json:"reasons,omitempty"`
	Warnings       []string                  `json:"warnings,omitempty"`
}

// ── Secret Allowances ────────────────────────────────────────────────────────

// SecretPolicyDecision describes one secret-allowance policy decision on a repository.
type SecretPolicyDecision struct {
	ID            string `json:"id"`
	ValueIdentity string `json:"value_identity"`
	State         string `json:"state"` // "active" or "revoked"
	Revision      uint64 `json:"revision"`
	Reason        string `json:"reason,omitempty"`
}

// SecretPolicySnapshot is returned by GET /api/agents/{owner}/{name}/secret-allowances.
type SecretPolicySnapshot struct {
	Version             uint32                 `json:"version"`
	AgentID             string                 `json:"agent_id"`
	Revision            uint64                 `json:"revision"`
	ValueIdentityScheme string                 `json:"value_identity_scheme"`
	Decisions           []SecretPolicyDecision `json:"decisions"`
}

// SecretPolicyChange is sent to POST /api/agents/{owner}/{name}/secret-allowances.
type SecretPolicyChange struct {
	Version          uint32 `json:"version"`
	ExpectedAgentID  string `json:"expected_agent_id"`
	ExpectedRevision uint64 `json:"expected_revision"`
	Action           string `json:"action"` // "allow" or "revoke"
	ValueIdentity    string `json:"value_identity,omitempty"`
	Reason           string `json:"reason,omitempty"`
	PolicyID         string `json:"policy_id,omitempty"`
}

// SecretPolicyChangeResponse is returned by POST /api/agents/{owner}/{name}/secret-allowances.
type SecretPolicyChangeResponse struct {
	Version  uint32               `json:"version"`
	AgentID  string               `json:"agent_id"`
	Revision uint64               `json:"revision"`
	Decision SecretPolicyDecision `json:"decision"`
}

// ── Hub Config & CLI Version ─────────────────────────────────────────────────

// PushLimits defines the per-request Git push bounds enforced by a Hub.
type PushLimits struct {
	MaxNewCommits   uint64 `json:"max_new_commits"`
	MaxRequestBytes uint64 `json:"max_request_bytes"`
}

// DefaultUnpublishedPushLimits matches upstream Rust PushLimits::UNPUBLISHED.
var DefaultUnpublishedPushLimits = PushLimits{
	MaxNewCommits:   512,
	MaxRequestBytes: 128 * 1024 * 1024,
}

// PublishedLimits wraps limit sections advertised by GET /api/hub/config.
type PublishedLimits struct {
	Push *PushLimits `json:"push,omitempty"`
}

// PublishedCapabilities describes protocol features advertised by GET /api/hub/config.
type PublishedCapabilities struct {
	GitFetchScope          []uint32 `json:"git_fetch_scope,omitempty"`
	GitFetchVersion        []uint32 `json:"git_fetch_version,omitempty"`
	PublicationPlannedRefs bool     `json:"publication_planned_refs,omitempty"`
	CarriedRecordsProof    []string `json:"carried_records_proof,omitempty"`
}

// HubConfig is returned by GET /api/hub/config.
type HubConfig struct {
	Limits       *PublishedLimits       `json:"limits,omitempty"`
	Capabilities *PublishedCapabilities `json:"capabilities,omitempty"`
}

// EffectivePushLimits returns the published push limits or DefaultUnpublishedPushLimits.
func (cfg *HubConfig) EffectivePushLimits() PushLimits {
	if cfg == nil || cfg.Limits == nil || cfg.Limits.Push == nil {
		return DefaultUnpublishedPushLimits
	}
	return *cfg.Limits.Push
}

// CLIVersion is returned by GET /api/cli/version.
type CLIVersion struct {
	Version    string `json:"version"`
	Tag        string `json:"tag"`
	Commit     string `json:"commit,omitempty"`
	Repo       string `json:"repo,omitempty"`
	URL        string `json:"url,omitempty"`
	NpmPackage string `json:"npm_package,omitempty"`
	Stale      bool   `json:"stale,omitempty"`
}

// ── Peer / Device Control Plane ──────────────────────────────────────────────

// PeerPrincipal identifies the owner of an enrolled peer device.
type PeerPrincipal struct {
	Issuer  string `json:"issuer"`
	Subject string `json:"subject"`
}

// PeerCertificate holds the public key certificate presented during device enrollment.
type PeerCertificate struct {
	Algorithm   string `json:"algorithm,omitempty"`
	PublicKey   string `json:"public_key,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
}

// PeerDeviceEnrollment is sent to POST /api/peer/devices or POST /api/peer/controllers.
type PeerDeviceEnrollment struct {
	MachineID   string          `json:"machine_id"`
	DisplayName string          `json:"display_name"`
	Certificate PeerCertificate `json:"certificate"`
}

// PeerDevice describes an enrolled peer device or controller.
type PeerDevice struct {
	ID              string          `json:"id"`
	Owner           PeerPrincipal   `json:"owner"`
	MachineID       string          `json:"machine_id"`
	DisplayName     string          `json:"display_name"`
	Certificate     PeerCertificate `json:"certificate"`
	CredentialEpoch uint64          `json:"credential_epoch"`
}

// PeerDeviceCredential is returned when registering a peer device or controller.
type PeerDeviceCredential struct {
	Device PeerDevice `json:"device"`
	Token  string     `json:"token"`
}

// PeerDevicePresence pairs a registered device with its online status.
type PeerDevicePresence struct {
	Device PeerDevice `json:"device"`
	Online bool       `json:"online"`
}

// PeerDevicePage is returned by GET /api/peer/devices.
type PeerDevicePage struct {
	Devices    []PeerDevicePresence `json:"devices"`
	NextCursor string               `json:"next_cursor,omitempty"`
}

// ReportedSession describes one live session reported in a device activity heartbeat.
type ReportedSession struct {
	SessionID      string `json:"session_id"`
	ProjectID      string `json:"project_id,omitempty"`
	AgentID        string `json:"agent_id,omitempty"`
	Runtime        string `json:"runtime"`
	Status         string `json:"status"`
	LastActivityAt string `json:"last_activity_at"`
}

// DeviceActivityReportAnswer is returned by PUT /api/peer/devices/{device}/activity.
type DeviceActivityReportAnswer struct {
	NextReportSeconds uint64 `json:"next_report_seconds"`
	Sharing           bool   `json:"sharing,omitempty"`
	AcceptsAgentID    bool   `json:"accepts_agent_id,omitempty"`
}

// DeviceWorkspace is returned by PUT /api/peer/devices/{device}/workspace.
type DeviceWorkspace struct {
	ID string `json:"id"`
}
