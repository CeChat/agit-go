// Package hub implements the HTTP and authenticated Git client for the AgentGit Hub.
package hub

import (
	"errors"
	"fmt"
	"strings"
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

// DeviceLoginStart holds the payload returned when initiating a device-code login flow.
type DeviceLoginStart struct {
	DeviceCode      string `json:"device_code"`
	UserCode        string `json:"user_code"`
	VerificationURI string `json:"verification_uri"`
	Interval        int    `json:"interval"`
	ExpiresIn       int    `json:"expires_in"`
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
	Owner         string `json:"owner"`
	Name          string `json:"name"`
	FullName      string `json:"full_name,omitempty"`
	Visibility    string `json:"visibility,omitempty"`
	Description   string `json:"description,omitempty"`
	CloneURL      string `json:"clone_url,omitempty"`
	PushURL       string `json:"push_url,omitempty"`
	WebURL        string `json:"web_url,omitempty"`
	DefaultBranch string `json:"default_branch,omitempty"`
	CreatedAt     string `json:"created_at,omitempty"`
	UpdatedAt     string `json:"updated_at,omitempty"`
}

// SearchHit represents a single search result returned by the Hub.
type SearchHit struct {
	ID        string  `json:"id,omitempty"`
	Owner     string  `json:"owner,omitempty"`
	Repo      string  `json:"repo,omitempty"`
	SessionID string  `json:"session_id,omitempty"`
	Title     string  `json:"title,omitempty"`
	Snippet   string  `json:"snippet,omitempty"`
	Runtime   string  `json:"runtime,omitempty"`
	Score     float64 `json:"score,omitempty"`
	UpdatedAt string  `json:"updated_at,omitempty"`
}

// ShareRequest defines parameters for creating a shareable link on the Hub.
type ShareRequest struct {
	Owner      string `json:"owner"`
	Repo       string `json:"repo"`
	SessionID  string `json:"session_id,omitempty"`
	Title      string `json:"title,omitempty"`
	ExpiresIn  string `json:"expires_in,omitempty"`
	Visibility string `json:"visibility,omitempty"`
	Redact     bool   `json:"redact,omitempty"`
}

// ShareInfo describes a created share link on the Hub.
type ShareInfo struct {
	ID        string `json:"id,omitempty"`
	Slug      string `json:"slug"`
	URL       string `json:"url"`
	Owner     string `json:"owner,omitempty"`
	Repo      string `json:"repo,omitempty"`
	SessionID string `json:"session_id,omitempty"`
	CreatedAt string `json:"created_at,omitempty"`
	ExpiresAt string `json:"expires_at,omitempty"`
}
