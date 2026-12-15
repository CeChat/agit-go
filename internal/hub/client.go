package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/CeChat/agit-go/internal/infra"
)

const (
	defaultHTTPTimeout     = 30 * time.Second
	maxErrorBodyBytes      = 64 * 1024
	refreshFileLockTimeout = 10 * time.Second
)

// Client communicates with an AgentGit Hub over HTTP and authenticated Git.
type Client struct {
	httpClient *http.Client
	baseURL    string
	cred       *infra.Credential
	refreshMu  sync.Mutex
}

// NewClient creates a Hub client for hubURL. If hubURL is empty, infra.HubURL() is used.
// Stored credentials (or AGIT_TOKEN) for the hub are loaded automatically when available.
func NewClient(hubURL string) (*Client, error) {
	raw := strings.TrimSpace(hubURL)
	if raw == "" {
		raw = infra.HubURL()
	}
	base, err := normalizeHubURL(raw)
	if err != nil {
		return nil, err
	}
	cred, err := infra.GetCredential(base)
	if err != nil {
		return nil, fmt.Errorf("load credentials for %s: %w", base, err)
	}
	return &Client{
		httpClient: &http.Client{Timeout: defaultHTTPTimeout},
		baseURL:    base,
		cred:       cred,
	}, nil
}

func normalizeHubURL(raw string) (string, error) {
	raw = strings.TrimRight(strings.TrimSpace(raw), "/")
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("invalid hub URL %q: %w", raw, err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("hub URL must use http or https (got %q)", u.Scheme)
	}
	if strings.TrimSpace(u.Host) == "" {
		return "", fmt.Errorf("hub URL %q is missing host", raw)
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("hub URL %q must not contain query or fragment", raw)
	}
	u.Scheme = scheme
	u.Host = strings.ToLower(u.Host)
	return strings.TrimRight(u.String(), "/"), nil
}

// BaseURL returns the normalized base URL for this Hub client.
func (c *Client) BaseURL() string {
	return c.baseURL
}

func cloneCredential(cred *infra.Credential) *infra.Credential {
	if cred == nil {
		return nil
	}
	cp := *cred
	return &cp
}

// Credential returns the active credential attached to this client, if any.
func (c *Client) Credential() *infra.Credential {
	c.refreshMu.Lock()
	defer c.refreshMu.Unlock()
	return cloneCredential(c.cred)
}

// SetCredential attaches or replaces the credential used for Hub requests and Git operations.
func (c *Client) SetCredential(cred *infra.Credential) {
	c.refreshMu.Lock()
	defer c.refreshMu.Unlock()
	c.cred = cloneCredential(cred)
}

// SetHTTPClient replaces the underlying http.Client (primarily for custom transports or tests).
func (c *Client) SetHTTPClient(hc *http.Client) {
	if hc != nil {
		c.httpClient = hc
	}
}

func (c *Client) endpoint(path string) string {
	if strings.HasPrefix(path, "/") {
		return c.baseURL + path
	}
	return c.baseURL + "/" + path
}

const refreshLeeway = 60 * time.Second

// EnsureFreshToken proactively refreshes the access token when it is expired or
// within refreshLeeway of expiring and a refresh token is present.
func (c *Client) EnsureFreshToken(ctx context.Context) error {
	cred := c.Credential()
	if cred == nil || !cred.NeedsRefresh(time.Now().UTC(), refreshLeeway) {
		return nil
	}
	_, err := c.RefreshAccessToken(ctx)
	return err
}

// RefreshAccessToken exchanges the stored refresh token at POST /api/auth/refresh
// for a fresh access/refresh token pair and persists it to credentials.json.
func (c *Client) RefreshAccessToken(ctx context.Context) (*infra.Credential, error) {
	c.refreshMu.Lock()
	defer c.refreshMu.Unlock()

	if c.cred == nil || strings.TrimSpace(c.cred.RefreshToken) == "" {
		return nil, errors.New("no refresh token available")
	}

	lockPath, err := infra.CredentialsLockPath()
	if err != nil {
		return nil, fmt.Errorf("resolve credentials lock path: %w", err)
	}
	lock, err := infra.AcquireFileLock(lockPath, refreshFileLockTimeout)
	if err != nil {
		return nil, fmt.Errorf("acquire credentials lock: %w", err)
	}
	defer func() { _ = lock.Release() }()

	oldAccess := strings.TrimSpace(c.cred.AccessToken)
	oldRefresh := strings.TrimSpace(c.cred.RefreshToken)

	// If another process already rotated the single-use refresh token on disk,
	// adopt the persisted credential instead of replaying the spent token.
	if diskCred, err := infra.GetCredential(c.baseURL); err == nil && diskCred != nil {
		diskAccess := strings.TrimSpace(diskCred.AccessToken)
		diskRefresh := strings.TrimSpace(diskCred.RefreshToken)
		if diskAccess != "" && (diskAccess != oldAccess || (diskRefresh != "" && diskRefresh != oldRefresh)) && !diskCred.NeedsRefresh(time.Now().UTC(), refreshLeeway) {
			c.cred = cloneCredential(diskCred)
			return cloneCredential(c.cred), nil
		}
	}

	status, raw, err := c.doJSONOnce(ctx, http.MethodPost, "/api/auth/refresh", map[string]string{
		"refresh_token": oldRefresh,
	}, nil, false)
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return nil, c.parseAPIError(status, raw)
	}

	var payload struct {
		AccessToken      string     `json:"access_token"`
		RefreshToken     string     `json:"refresh_token"`
		Username         string     `json:"username"`
		Email            string     `json:"email"`
		ExpiresIn        int64      `json:"expires_in"`
		ExpiresAt        *time.Time `json:"expires_at"`
		AccessExpiresAt  *time.Time `json:"access_expires_at"`
		RefreshExpiresAt *time.Time `json:"refresh_expires_at"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("decode refresh response: %w", err)
	}
	if strings.TrimSpace(payload.AccessToken) == "" {
		return nil, errors.New("hub refresh response missing access_token")
	}
	now := time.Now().UTC()
	exp := payload.AccessExpiresAt
	if exp == nil {
		exp = payload.ExpiresAt
	}
	if exp == nil && payload.ExpiresIn > 0 {
		t := now.Add(time.Duration(payload.ExpiresIn) * time.Second)
		exp = &t
	}
	nextRefresh := strings.TrimSpace(payload.RefreshToken)
	if nextRefresh == "" {
		nextRefresh = oldRefresh
	}
	refreshExp := payload.RefreshExpiresAt
	if refreshExp == nil {
		refreshExp = c.cred.RefreshExpiresAt
	}
	username := strings.TrimSpace(payload.Username)
	if username == "" {
		username = c.cred.Username
	}
	email := strings.TrimSpace(payload.Email)
	if email == "" {
		email = c.cred.Email
	}
	fresh := &infra.Credential{
		Hub:              infra.CanonicalHub(c.baseURL),
		AccessToken:      strings.TrimSpace(payload.AccessToken),
		RefreshToken:     nextRefresh,
		Username:         username,
		Email:            email,
		ExpiresAt:        exp,
		RefreshExpiresAt: refreshExp,
		UpdatedAt:        now,
	}
	c.cred = fresh
	// Persist rotated token pair to disk so future invocations inherit it.
	if err := infra.SaveCredentialUnlocked(fresh); err != nil {
		return cloneCredential(c.cred), fmt.Errorf("save refreshed credential: %w", err)
	}
	return cloneCredential(c.cred), nil
}

func (c *Client) doJSON(ctx context.Context, method, path string, reqBody any, respOut any, useAuth bool) (int, []byte, error) {
	var failedProactiveToken string
	if useAuth {
		if cred := c.Credential(); cred != nil && cred.NeedsRefresh(time.Now().UTC(), refreshLeeway) {
			if _, rerr := c.RefreshAccessToken(ctx); rerr != nil {
				failedProactiveToken = strings.TrimSpace(cred.AccessToken)
			}
		}
	}
	status, raw, err := c.doJSONOnce(ctx, method, path, reqBody, respOut, useAuth)
	if err != nil && useAuth && status == http.StatusUnauthorized {
		if cred := c.Credential(); cred != nil && strings.TrimSpace(cred.RefreshToken) != "" {
			curTok := strings.TrimSpace(cred.AccessToken)
			if failedProactiveToken == "" || curTok != failedProactiveToken {
				if _, rerr := c.RefreshAccessToken(ctx); rerr == nil {
					return c.doJSONOnce(ctx, method, path, reqBody, respOut, useAuth)
				}
			}
		}
	}
	return status, raw, err
}

func (c *Client) doJSONOnce(ctx context.Context, method, path string, reqBody any, respOut any, useAuth bool) (int, []byte, error) {
	var bodyReader io.Reader
	if reqBody != nil {
		b, err := json.Marshal(reqBody)
		if err != nil {
			return 0, nil, fmt.Errorf("marshal request body: %w", err)
		}
		bodyReader = bytes.NewReader(b)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.endpoint(path), bodyReader)
	if err != nil {
		return 0, nil, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "agit-go/1.0")
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if useAuth {
		if cred := c.Credential(); cred != nil && strings.TrimSpace(cred.AccessToken) != "" {
			req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(cred.AccessToken))
		}
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("hub %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16*1024*1024))
	if err != nil {
		return resp.StatusCode, nil, fmt.Errorf("read hub response: %w", err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.StatusCode, raw, c.parseAPIError(resp.StatusCode, raw)
	}

	if respOut != nil && resp.StatusCode != http.StatusNoContent && len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, respOut); err != nil {
			return resp.StatusCode, raw, fmt.Errorf("decode hub response for %s %s: %w", method, path, err)
		}
	}
	return resp.StatusCode, raw, nil
}

func (c *Client) parseAPIError(status int, body []byte) *APIError {
	if len(body) > maxErrorBodyBytes {
		body = body[:maxErrorBodyBytes]
	}
	apiErr := &APIError{
		StatusCode: status,
		Hub:        c.baseURL,
	}
	var parsed struct {
		Error   string `json:"error"`
		Message string `json:"message"`
		Kind    string `json:"kind"`
	}
	if json.Unmarshal(body, &parsed) == nil && (parsed.Error != "" || parsed.Message != "" || parsed.Kind != "") {
		apiErr.Kind = parsed.Kind
		if parsed.Error != "" {
			apiErr.Message = parsed.Error
		} else {
			apiErr.Message = parsed.Message
		}
		return apiErr
	}
	msg := strings.TrimSpace(string(body))
	if msg == "" {
		msg = http.StatusText(status)
	}
	apiErr.Message = msg
	return apiErr
}

// WhoAmI returns the authenticated user profile from the Hub.
func (c *Client) WhoAmI(ctx context.Context) (*UserInfo, error) {
	var out UserInfo
	if _, _, err := c.doJSON(ctx, http.MethodGet, "/api/auth/me", nil, &out, true); err != nil {
		return nil, err
	}
	return &out, nil
}

// StartDeviceLogin initiates a device-code OAuth login flow on the Hub.
func (c *Client) StartDeviceLogin(ctx context.Context) (*DeviceLoginStart, error) {
	var out DeviceLoginStart
	if _, _, err := c.doJSON(ctx, http.MethodPost, "/api/auth/device/code", map[string]any{}, &out, false); err != nil {
		return nil, err
	}
	return &out, nil
}

// PollDeviceLogin polls the Hub once for completion of a device-code login flow.
// It returns ErrAuthorizationPending while the user has not yet approved the request.
func (c *Client) PollDeviceLogin(ctx context.Context, deviceCode string) (*infra.Credential, error) {
	if strings.TrimSpace(deviceCode) == "" {
		return nil, errors.New("device code is required")
	}
	status, raw, err := c.doJSON(ctx, http.MethodPost, "/api/auth/device/token", map[string]string{
		"device_code": deviceCode,
	}, nil, false)
	if err != nil {
		return nil, err
	}
	if status == http.StatusAccepted {
		return nil, ErrAuthorizationPending
	}
	var payload struct {
		Status           string     `json:"status"`
		AccessToken      string     `json:"access_token"`
		RefreshToken     string     `json:"refresh_token"`
		Username         string     `json:"username"`
		Email            string     `json:"email"`
		ExpiresIn        int64      `json:"expires_in"`
		ExpiresAt        *time.Time `json:"expires_at"`
		AccessExpiresAt  *time.Time `json:"access_expires_at"`
		RefreshExpiresAt *time.Time `json:"refresh_expires_at"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("decode device login response: %w", err)
	}
	if payload.Status == "pending" || payload.Status == "authorization_pending" {
		return nil, ErrAuthorizationPending
	}
	if strings.TrimSpace(payload.AccessToken) == "" {
		return nil, errors.New("hub device login response missing access_token")
	}
	now := time.Now().UTC()
	exp := payload.AccessExpiresAt
	if exp == nil {
		exp = payload.ExpiresAt
	}
	if exp == nil && payload.ExpiresIn > 0 {
		t := now.Add(time.Duration(payload.ExpiresIn) * time.Second)
		exp = &t
	}
	return &infra.Credential{
		Hub:              infra.CanonicalHub(c.baseURL),
		AccessToken:      payload.AccessToken,
		RefreshToken:     payload.RefreshToken,
		Username:         payload.Username,
		Email:            payload.Email,
		ExpiresAt:        exp,
		RefreshExpiresAt: payload.RefreshExpiresAt,
		UpdatedAt:        now,
	}, nil
}

// CreateRepo creates a new repository on the Hub.
func (c *Client) CreateRepo(ctx context.Context, req CreateRepoRequest) (*RepoInfo, error) {
	if strings.TrimSpace(req.Name) == "" {
		return nil, errors.New("repository name is required")
	}
	wire := struct {
		Name   string `json:"name"`
		Owner  string `json:"owner,omitempty"`
		Public bool   `json:"public"`
	}{
		Name:   req.Name,
		Owner:  req.Owner,
		Public: strings.EqualFold(strings.TrimSpace(req.Visibility), "public"),
	}
	var out RepoInfo
	if _, _, err := c.doJSON(ctx, http.MethodPost, "/api/agents", wire, &out, true); err != nil {
		return nil, err
	}
	if out.ID == "" && out.AgentID != "" {
		out.ID = out.AgentID
	}
	if out.Visibility == "" {
		if wire.Public {
			out.Visibility = "public"
		} else {
			out.Visibility = "private"
		}
	}
	return &out, nil
}

// ListRepos lists repositories visible to the caller, optionally filtered by owner.
func (c *Client) ListRepos(ctx context.Context, owner string) ([]RepoInfo, error) {
	path := "/api/agents"
	if o := strings.TrimSpace(owner); o != "" {
		path += "?owner=" + url.QueryEscape(o)
	}
	var out []RepoInfo
	if _, _, err := c.doJSON(ctx, http.MethodGet, path, nil, &out, true); err != nil {
		return nil, err
	}
	return out, nil
}

// GetRepo fetches metadata for a specific repository.
func (c *Client) GetRepo(ctx context.Context, owner, name string) (*RepoInfo, error) {
	if err := validateRepoCoords(owner, name); err != nil {
		return nil, err
	}
	path := fmt.Sprintf("/api/agents/%s/%s", url.PathEscape(owner), url.PathEscape(name))
	var out RepoInfo
	if _, _, err := c.doJSON(ctx, http.MethodGet, path, nil, &out, true); err != nil {
		var apiErr *APIError
		if errors.As(err, &apiErr) {
			apiErr.Subject = owner + "/" + name
		}
		return nil, err
	}
	return &out, nil
}

// DeleteRepo deletes a repository from the Hub.
func (c *Client) DeleteRepo(ctx context.Context, owner, name string) error {
	if err := validateRepoCoords(owner, name); err != nil {
		return err
	}
	path := fmt.Sprintf("/api/agents/%s/%s", url.PathEscape(owner), url.PathEscape(name))
	_, _, err := c.doJSON(ctx, http.MethodDelete, path, nil, nil, true)
	return err
}

// RenameRepo renames a repository on the Hub and returns the updated RepoInfo.
func (c *Client) RenameRepo(ctx context.Context, owner, name, newName string) (*RepoInfo, error) {
	if err := validateRepoCoords(owner, name); err != nil {
		return nil, err
	}
	if strings.TrimSpace(newName) == "" {
		return nil, errors.New("new repository name is required")
	}
	path := fmt.Sprintf("/api/agents/%s/%s", url.PathEscape(owner), url.PathEscape(name))
	var out RepoInfo
	if _, _, err := c.doJSON(ctx, http.MethodPatch, path, map[string]string{
		"name": newName,
	}, &out, true); err != nil {
		return nil, err
	}
	return &out, nil
}

// SetVisibility updates a repository's visibility ("public" or "private") on the Hub.
func (c *Client) SetVisibility(ctx context.Context, owner, name, visibility string) error {
	if err := validateRepoCoords(owner, name); err != nil {
		return err
	}
	v := strings.ToLower(strings.TrimSpace(visibility))
	if v != "public" && v != "private" {
		return fmt.Errorf("invalid visibility %q: must be \"public\" or \"private\"", visibility)
	}
	path := fmt.Sprintf("/api/agents/%s/%s", url.PathEscape(owner), url.PathEscape(name))
	_, _, err := c.doJSON(ctx, http.MethodPatch, path, map[string]string{
		"visibility": v,
	}, nil, true)
	return err
}

// Search queries the Hub search index and returns matching hits.
func (c *Client) Search(ctx context.Context, query string, limit int) ([]SearchHit, error) {
	if limit <= 0 {
		limit = 20
	}
	params := url.Values{}
	params.Set("q", query)
	params.Set("limit", strconv.Itoa(limit))
	path := "/api/search?" + params.Encode()
	var out []SearchHit
	if _, _, err := c.doJSON(ctx, http.MethodGet, path, nil, &out, true); err != nil {
		return nil, err
	}
	return out, nil
}

// CreateShare creates a shareable link for a repository or session on the Hub.
func (c *Client) CreateShare(ctx context.Context, req ShareRequest) (*ShareInfo, error) {
	if err := validateRepoCoords(req.Owner, req.Repo); err != nil {
		return nil, err
	}
	var out ShareInfo
	if _, _, err := c.doJSON(ctx, http.MethodPost, "/api/shares/privacy", req, &out, true); err != nil {
		return nil, err
	}
	return &out, nil
}

func validateRepoCoords(owner, name string) error {
	if strings.TrimSpace(owner) == "" || strings.TrimSpace(name) == "" {
		return fmt.Errorf("invalid repository coordinates %q/%q", owner, name)
	}
	if strings.ContainsAny(owner, "/\\") || strings.ContainsAny(name, "/\\") {
		return fmt.Errorf("invalid repository coordinates %q/%q", owner, name)
	}
	return nil
}
