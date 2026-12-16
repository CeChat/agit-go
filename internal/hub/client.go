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
	}, nil, false, nil, "", false)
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
	return c.doJSONWithOptions(ctx, method, path, reqBody, respOut, useAuth, nil, "", false)
}

func (c *Client) doJSONWithOptions(ctx context.Context, method, path string, reqBody any, respOut any, useAuth bool, headers map[string]string, overrideToken string, noRedirect bool) (int, []byte, error) {
	var failedProactiveToken string
	useAccountAuth := useAuth && strings.TrimSpace(overrideToken) == ""
	if useAccountAuth {
		if cred := c.Credential(); cred != nil && cred.NeedsRefresh(time.Now().UTC(), refreshLeeway) {
			if _, rerr := c.RefreshAccessToken(ctx); rerr != nil {
				failedProactiveToken = strings.TrimSpace(cred.AccessToken)
			}
		}
	}
	status, raw, err := c.doJSONOnce(ctx, method, path, reqBody, respOut, useAuth, headers, overrideToken, noRedirect)
	if err != nil && useAccountAuth && status == http.StatusUnauthorized {
		if cred := c.Credential(); cred != nil && strings.TrimSpace(cred.RefreshToken) != "" {
			curTok := strings.TrimSpace(cred.AccessToken)
			if failedProactiveToken == "" || curTok != failedProactiveToken {
				if _, rerr := c.RefreshAccessToken(ctx); rerr == nil {
					return c.doJSONOnce(ctx, method, path, reqBody, respOut, useAuth, headers, overrideToken, noRedirect)
				}
			}
		}
	}
	return status, raw, err
}

func (c *Client) doJSONOnce(ctx context.Context, method, path string, reqBody any, respOut any, useAuth bool, headers map[string]string, overrideToken string, noRedirect bool) (int, []byte, error) {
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
	for k, v := range headers {
		if strings.TrimSpace(k) != "" && v != "" {
			req.Header.Set(k, v)
		}
	}
	if tok := strings.TrimSpace(overrideToken); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	} else if useAuth {
		if cred := c.Credential(); cred != nil && strings.TrimSpace(cred.AccessToken) != "" {
			req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(cred.AccessToken))
		}
	}

	hc := c.httpClient
	if noRedirect {
		cp := *c.httpClient
		cp.CheckRedirect = func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}
		hc = &cp
	}

	resp, err := hc.Do(req)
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

// ── Auth, Health & Discovery ─────────────────────────────────────────────────

// Health queries GET /api/health on the Hub.
func (c *Client) Health(ctx context.Context) (*HealthInfo, error) {
	var out HealthInfo
	if _, _, err := c.doJSON(ctx, http.MethodGet, "/api/health", nil, &out, false); err != nil {
		return nil, err
	}
	return &out, nil
}

// WhoAmI returns the authenticated user profile from the Hub.
func (c *Client) WhoAmI(ctx context.Context) (*UserInfo, error) {
	var out UserInfo
	if _, _, err := c.doJSON(ctx, http.MethodGet, "/api/auth/me", nil, &out, true); err != nil {
		return nil, err
	}
	return &out, nil
}

// Login authenticates with username and password at POST /api/auth/login.
func (c *Client) Login(ctx context.Context, username, password string) (*LoginResponse, error) {
	if strings.TrimSpace(username) == "" || password == "" {
		return nil, errors.New("username and password are required")
	}
	var out LoginResponse
	if _, _, err := c.doJSON(ctx, http.MethodPost, "/api/auth/login", map[string]string{
		"username": username,
		"password": password,
	}, &out, false); err != nil {
		return nil, err
	}
	return &out, nil
}

// Logout revokes the active session on the Hub at POST /api/auth/logout.
func (c *Client) Logout(ctx context.Context) error {
	_, _, err := c.doJSON(ctx, http.MethodPost, "/api/auth/logout", map[string]any{}, nil, true)
	return err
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

// GetHubConfig fetches Hub limits and advertised protocol capabilities from GET /api/hub/config.
func (c *Client) GetHubConfig(ctx context.Context) (*HubConfig, error) {
	var out HubConfig
	if _, _, err := c.doJSON(ctx, http.MethodGet, "/api/hub/config", nil, &out, true); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetCLIVersion fetches the latest CLI release metadata from GET /api/cli/version.
func (c *Client) GetCLIVersion(ctx context.Context) (*CLIVersion, error) {
	var out CLIVersion
	if _, _, err := c.doJSON(ctx, http.MethodGet, "/api/cli/version", nil, &out, true); err != nil {
		return nil, err
	}
	return &out, nil
}

// ── Repositories ─────────────────────────────────────────────────────────────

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

// GetAgentsForRepo queries GET /api/agents/for-repo?origin=... to find Hub repositories
// associated with a code repository origin.
func (c *Client) GetAgentsForRepo(ctx context.Context, repoOrigin string) ([]RepoInfo, error) {
	origin := strings.TrimSpace(repoOrigin)
	if origin == "" {
		return nil, errors.New("repository origin is required")
	}
	path := "/api/agents/for-repo?origin=" + url.QueryEscape(origin)
	var out []RepoInfo
	if _, _, err := c.doJSON(ctx, http.MethodGet, path, nil, &out, true); err != nil {
		return nil, err
	}
	return out, nil
}

// CloneRepoOnHub copies an existing Hub repository into the caller's namespace via POST /api/agents/{owner}/{name}/clone.
func (c *Client) CloneRepoOnHub(ctx context.Context, owner, name, asName, expectedSourceAgentID string) (*RepoInfo, error) {
	if err := validateRepoCoords(owner, name); err != nil {
		return nil, err
	}
	body := map[string]any{
		"expected_source_agent_id": expectedSourceAgentID,
	}
	if strings.TrimSpace(asName) != "" {
		body["name"] = strings.TrimSpace(asName)
	} else {
		body["name"] = nil
	}
	path := fmt.Sprintf("/api/agents/%s/%s/clone", url.PathEscape(owner), url.PathEscape(name))
	var out RepoInfo
	if _, _, err := c.doJSON(ctx, http.MethodPost, path, body, &out, true); err != nil {
		return nil, err
	}
	if out.ID == "" && out.AgentID != "" {
		out.ID = out.AgentID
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

// SetVisibilityExpected updates a repository's visibility with an expected_agent_id identity fence.
func (c *Client) SetVisibilityExpected(ctx context.Context, owner, name, visibility, expectedAgentID string) error {
	if err := validateRepoCoords(owner, name); err != nil {
		return err
	}
	v := strings.ToLower(strings.TrimSpace(visibility))
	if v != "public" && v != "private" {
		return fmt.Errorf("invalid visibility %q: must be \"public\" or \"private\"", visibility)
	}
	if strings.TrimSpace(expectedAgentID) == "" {
		return errors.New("expected_agent_id is required")
	}
	path := fmt.Sprintf("/api/agents/%s/%s", url.PathEscape(owner), url.PathEscape(name))
	_, _, err := c.doJSON(ctx, http.MethodPatch, path, map[string]string{
		"visibility":        v,
		"expected_agent_id": expectedAgentID,
	}, nil, true)
	return err
}

// PreparePublicVisibility initiates step 1 of the 2-step public visibility promotion flow
// at POST /api/agents/{owner}/{name}/visibility/public/prepare.
func (c *Client) PreparePublicVisibility(ctx context.Context, owner, name, expectedAgentID string) (*PreparePublicResponse, error) {
	if err := validateRepoCoords(owner, name); err != nil {
		return nil, err
	}
	if strings.TrimSpace(expectedAgentID) == "" {
		return nil, errors.New("expected_agent_id is required")
	}
	path := fmt.Sprintf("/api/agents/%s/%s/visibility/public/prepare", url.PathEscape(owner), url.PathEscape(name))
	var out PreparePublicResponse
	if _, _, err := c.doJSON(ctx, http.MethodPost, path, map[string]string{
		"expected_agent_id": expectedAgentID,
	}, &out, true); err != nil {
		return nil, err
	}
	return &out, nil
}

// ConfirmPublicVisibility completes step 2 of the 2-step public visibility promotion flow
// at POST /api/agents/{owner}/{name}/visibility/public/confirm.
func (c *Client) ConfirmPublicVisibility(ctx context.Context, owner, name string, req ConfirmPublicVisibilityRequest) (*RepoInfo, error) {
	if err := validateRepoCoords(owner, name); err != nil {
		return nil, err
	}
	if strings.TrimSpace(req.IntentID) == "" {
		return nil, errors.New("intent_id is required")
	}
	if strings.TrimSpace(req.ExpectedAgentID) == "" {
		return nil, errors.New("expected_agent_id is required")
	}
	path := fmt.Sprintf("/api/agents/%s/%s/visibility/public/confirm", url.PathEscape(owner), url.PathEscape(name))
	var out RepoInfo
	if _, _, err := c.doJSON(ctx, http.MethodPost, path, req, &out, true); err != nil {
		return nil, err
	}
	if out.ID == "" && out.AgentID != "" {
		out.ID = out.AgentID
	}
	return &out, nil
}

// ── Remote PRs ───────────────────────────────────────────────────────────────

// CreatePR creates a pull request targeting owner/name at POST /api/agents/{owner}/{name}/prs.
func (c *Client) CreatePR(ctx context.Context, owner, name string, req CreatePRRequest) (*PR, error) {
	if err := validateRepoCoords(owner, name); err != nil {
		return nil, err
	}
	if err := validateRepoCoords(req.SourceOwner, req.SourceName); err != nil {
		return nil, fmt.Errorf("invalid source repository: %w", err)
	}
	if strings.TrimSpace(req.SourceBranch) == "" || strings.TrimSpace(req.TargetBranch) == "" {
		return nil, errors.New("source_branch and target_branch are required")
	}
	body := map[string]any{
		"source_owner":             req.SourceOwner,
		"source_name":              req.SourceName,
		"expected_source_agent_id": req.ExpectedSourceAgentID,
		"source_branch":            req.SourceBranch,
		"source_head":              req.SourceHead,
		"target_branch":            req.TargetBranch,
	}
	if strings.TrimSpace(req.Message) != "" {
		body["message"] = req.Message
	} else {
		body["message"] = nil
	}
	path := fmt.Sprintf("/api/agents/%s/%s/prs", url.PathEscape(owner), url.PathEscape(name))
	var out PR
	if _, _, err := c.doJSON(ctx, http.MethodPost, path, body, &out, true); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListPRs lists pull requests for owner/name at GET /api/agents/{owner}/{name}/prs.
func (c *Client) ListPRs(ctx context.Context, owner, name string) ([]PR, error) {
	if err := validateRepoCoords(owner, name); err != nil {
		return nil, err
	}
	path := fmt.Sprintf("/api/agents/%s/%s/prs", url.PathEscape(owner), url.PathEscape(name))
	var out []PR
	if _, _, err := c.doJSON(ctx, http.MethodGet, path, nil, &out, true); err != nil {
		return nil, err
	}
	return out, nil
}

// GetPR fetches a single pull request by ID at GET /api/prs/{id}.
func (c *Client) GetPR(ctx context.Context, id uint64) (*PR, error) {
	if id == 0 {
		return nil, errors.New("PR id must be > 0")
	}
	path := fmt.Sprintf("/api/prs/%d", id)
	var out PR
	if _, _, err := c.doJSON(ctx, http.MethodGet, path, nil, &out, true); err != nil {
		return nil, err
	}
	return &out, nil
}

// MergePR merges pull request id at POST /api/prs/{id}/merge.
// When adopt is non-empty, it is sent as {"adopt": adopt}; otherwise {"adopt": null}.
func (c *Client) MergePR(ctx context.Context, id uint64, adopt string) (*PRMergeResponse, error) {
	if id == 0 {
		return nil, errors.New("PR id must be > 0")
	}
	var adoptVal any
	if a := strings.TrimSpace(adopt); a != "" {
		adoptVal = a
	}
	path := fmt.Sprintf("/api/prs/%d/merge", id)
	var out PRMergeResponse
	if _, _, err := c.doJSON(ctx, http.MethodPost, path, map[string]any{
		"adopt": adoptVal,
	}, &out, true); err != nil {
		return nil, err
	}
	return &out, nil
}

// ── Repo & Org Collaboration ─────────────────────────────────────────────────

// ListCollaborators returns the collaborators for owner/name from GET /api/agents/{owner}/{name}/collaborators.
func (c *Client) ListCollaborators(ctx context.Context, owner, name string) ([]Collaborator, error) {
	if err := validateRepoCoords(owner, name); err != nil {
		return nil, err
	}
	path := fmt.Sprintf("/api/agents/%s/%s/collaborators", url.PathEscape(owner), url.PathEscape(name))
	var out []Collaborator
	if _, _, err := c.doJSON(ctx, http.MethodGet, path, nil, &out, true); err != nil {
		return nil, err
	}
	return out, nil
}

// AddCollaborator adds or updates a collaborator's role on owner/name via PUT /api/agents/{owner}/{name}/collaborators/{username}.
func (c *Client) AddCollaborator(ctx context.Context, owner, name, username, role, expectedAgentID string) error {
	if err := validateRepoCoords(owner, name); err != nil {
		return err
	}
	if strings.TrimSpace(username) == "" || strings.TrimSpace(role) == "" {
		return errors.New("username and role are required")
	}
	path := fmt.Sprintf("/api/agents/%s/%s/collaborators/%s", url.PathEscape(owner), url.PathEscape(name), url.PathEscape(username))
	_, _, err := c.doJSON(ctx, http.MethodPut, path, map[string]string{
		"role":              role,
		"expected_agent_id": expectedAgentID,
	}, nil, true)
	return err
}

// RemoveCollaborator removes a collaborator from owner/name via DELETE /api/agents/{owner}/{name}/collaborators/{username}.
func (c *Client) RemoveCollaborator(ctx context.Context, owner, name, username, expectedAgentID string) error {
	if err := validateRepoCoords(owner, name); err != nil {
		return err
	}
	if strings.TrimSpace(username) == "" {
		return errors.New("username is required")
	}
	path := fmt.Sprintf("/api/agents/%s/%s/collaborators/%s", url.PathEscape(owner), url.PathEscape(name), url.PathEscape(username))
	var hdrs map[string]string
	if strings.TrimSpace(expectedAgentID) != "" {
		hdrs = map[string]string{ExpectedAgentIDHeader: expectedAgentID}
	}
	_, _, err := c.doJSONWithOptions(ctx, http.MethodDelete, path, nil, nil, true, hdrs, "", false)
	return err
}

// InviteRepo mints a repository invitation link at POST /api/agents/{owner}/{name}/invitations.
func (c *Client) InviteRepo(ctx context.Context, owner, name string, req RepoInviteRequest) (*CreatedInvitation, error) {
	if err := validateRepoCoords(owner, name); err != nil {
		return nil, err
	}
	if strings.TrimSpace(req.Role) == "" {
		return nil, errors.New("invitation role is required")
	}
	path := fmt.Sprintf("/api/agents/%s/%s/invitations", url.PathEscape(owner), url.PathEscape(name))
	var out CreatedInvitation
	if _, _, err := c.doJSON(ctx, http.MethodPost, path, req, &out, true); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetOrg returns the caller's membership view in org at GET /api/orgs/{org}.
func (c *Client) GetOrg(ctx context.Context, org string) (*OrgView, error) {
	if strings.TrimSpace(org) == "" {
		return nil, errors.New("organization name is required")
	}
	path := fmt.Sprintf("/api/orgs/%s", url.PathEscape(org))
	var out OrgView
	if _, _, err := c.doJSON(ctx, http.MethodGet, path, nil, &out, true); err != nil {
		return nil, err
	}
	return &out, nil
}

// InviteOrg invites username to org as a member via POST /api/orgs/{org}/invitations.
// Redirects are disabled to preserve the invitation-only contract.
func (c *Client) InviteOrg(ctx context.Context, org, username string) (*OrgInvitationResult, error) {
	if strings.TrimSpace(org) == "" || strings.TrimSpace(username) == "" {
		return nil, errors.New("organization and username are required")
	}
	path := fmt.Sprintf("/api/orgs/%s/invitations", url.PathEscape(org))
	var out OrgInvitationResult
	if _, _, err := c.doJSONWithOptions(ctx, http.MethodPost, path, map[string]string{
		"username": username,
		"role":     "member",
	}, &out, true, nil, "", true); err != nil {
		return nil, err
	}
	if !strings.EqualFold(out.Invitation.Org, org) ||
		!strings.EqualFold(out.Invitation.Username, username) ||
		out.Invitation.Role != "member" {
		return nil, errors.New("hub returned an invitation receipt that does not match the requested member invitation")
	}
	if _, err := time.Parse(time.RFC3339, out.Invitation.ExpiresAt); err != nil {
		return nil, fmt.Errorf("invalid invitation expires_at %q: %w", out.Invitation.ExpiresAt, err)
	}
	return &out, nil
}

// ListOrgTeams lists teams and their members for org at GET /api/orgs/{org}/teams.
func (c *Client) ListOrgTeams(ctx context.Context, org string) ([]TeamView, error) {
	if strings.TrimSpace(org) == "" {
		return nil, errors.New("organization name is required")
	}
	path := fmt.Sprintf("/api/orgs/%s/teams", url.PathEscape(org))
	var out []TeamView
	if _, _, err := c.doJSON(ctx, http.MethodGet, path, nil, &out, true); err != nil {
		return nil, err
	}
	return out, nil
}

// GrantOrgTeam grants team access to repository name within org at PUT /api/orgs/{org}/teams/{team}/agents/{name}.
func (c *Client) GrantOrgTeam(ctx context.Context, org, team, name string) (json.RawMessage, error) {
	if strings.TrimSpace(org) == "" || strings.TrimSpace(team) == "" || strings.TrimSpace(name) == "" {
		return nil, errors.New("org, team, and repository name are required")
	}
	path := fmt.Sprintf("/api/orgs/%s/teams/%s/agents/%s", url.PathEscape(org), url.PathEscape(team), url.PathEscape(name))
	_, raw, err := c.doJSON(ctx, http.MethodPut, path, map[string]any{}, nil, true)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(raw), nil
}

// GetSessionAuthors fetches session authorship counts at GET /api/agents/{owner}/{name}/sessions/authors.
func (c *Client) GetSessionAuthors(ctx context.Context, owner, name string) (*SessionAuthors, error) {
	if err := validateRepoCoords(owner, name); err != nil {
		return nil, err
	}
	path := fmt.Sprintf("/api/agents/%s/%s/sessions/authors", url.PathEscape(owner), url.PathEscape(name))
	var out SessionAuthors
	if _, _, err := c.doJSON(ctx, http.MethodGet, path, nil, &out, true); err != nil {
		return nil, err
	}
	return &out, nil
}

// ── Sharing ──────────────────────────────────────────────────────────────────

// CreateShare creates a shareable link for a repository or session on the Hub.
func (c *Client) CreateShare(ctx context.Context, req ShareRequest) (*ShareInfo, error) {
	if req.Payload == "" {
		if err := validateRepoCoords(req.Owner, req.Repo); err != nil {
			return nil, err
		}
	}
	var out ShareInfo
	if _, _, err := c.doJSON(ctx, http.MethodPost, "/api/shares/privacy", req, &out, true); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListShares lists active share links created by the authenticated user at GET /api/shares.
func (c *Client) ListShares(ctx context.Context) ([]ShareInfo, error) {
	var out []ShareInfo
	if _, _, err := c.doJSON(ctx, http.MethodGet, "/api/shares", nil, &out, true); err != nil {
		return nil, err
	}
	return out, nil
}

// RevokeShare revokes a share link by slug at DELETE /api/shares/{slug}.
func (c *Client) RevokeShare(ctx context.Context, slug string) error {
	if strings.TrimSpace(slug) == "" {
		return errors.New("share slug is required")
	}
	path := fmt.Sprintf("/api/shares/%s", url.PathEscape(slug))
	_, _, err := c.doJSON(ctx, http.MethodDelete, path, nil, nil, true)
	return err
}

// ── Privacy Vault, Keys, Grants & Publication ────────────────────────────────

// GetPrivacyVault fetches a session's registered privacy vault configuration from
// GET /api/agents/{owner}/{name}/sessions/{session}/privacy-config.
func (c *Client) GetPrivacyVault(ctx context.Context, owner, name, sessionID, expectedAgentID string) (*SessionPrivacyResponse, error) {
	if err := validateRepoCoords(owner, name); err != nil {
		return nil, err
	}
	if strings.TrimSpace(sessionID) == "" {
		return nil, errors.New("session_id is required")
	}
	path := fmt.Sprintf("/api/agents/%s/%s/sessions/%s/privacy-config", url.PathEscape(owner), url.PathEscape(name), url.PathEscape(sessionID))
	var hdrs map[string]string
	if strings.TrimSpace(expectedAgentID) != "" {
		hdrs = map[string]string{ExpectedAgentIDHeader: expectedAgentID}
	}
	var out SessionPrivacyResponse
	if _, _, err := c.doJSONWithOptions(ctx, http.MethodGet, path, nil, &out, true, hdrs, "", false); err != nil {
		return nil, err
	}
	return &out, nil
}

// RegisterPrivacyVault registers a session's privacy configuration at
// POST /api/agents/{owner}/{name}/sessions/{session}/privacy-config.
func (c *Client) RegisterPrivacyVault(ctx context.Context, owner, name, sessionID, expectedAgentID string, privacy SessionPrivacy, declareCarriedRecordsProof bool) (*SessionPrivacyResponse, error) {
	if err := validateRepoCoords(owner, name); err != nil {
		return nil, err
	}
	if strings.TrimSpace(sessionID) == "" {
		return nil, errors.New("session_id is required")
	}
	if strings.TrimSpace(expectedAgentID) == "" {
		return nil, errors.New("expected_agent_id is required")
	}
	path := fmt.Sprintf("/api/agents/%s/%s/sessions/%s/privacy-config", url.PathEscape(owner), url.PathEscape(name), url.PathEscape(sessionID))
	hdrs := map[string]string{ExpectedAgentIDHeader: expectedAgentID}
	if declareCarriedRecordsProof {
		hdrs[CarriedRecordsProofHeader] = CarriedRecordsProof
	}
	body := map[string]any{
		"expected_repository_id": expectedAgentID,
		"privacy":                privacy,
	}
	var out SessionPrivacyResponse
	if _, _, err := c.doJSONWithOptions(ctx, http.MethodPost, path, body, &out, true, hdrs, "", false); err != nil {
		return nil, err
	}
	return &out, nil
}

// ExchangeKeys ensures the authenticated account's X25519 session key is provisioned on the Hub
// at POST /api/me/session-key/ensure.
func (c *Client) ExchangeKeys(ctx context.Context, expectedAccountID string) (*SessionKeyReadiness, error) {
	if strings.TrimSpace(expectedAccountID) == "" {
		return nil, errors.New("expected_account_id is required")
	}
	var out SessionKeyReadiness
	if _, _, err := c.doJSON(ctx, http.MethodPost, "/api/me/session-key/ensure", map[string]string{
		"expected_account_id": expectedAccountID,
	}, &out, true); err != nil {
		return nil, err
	}
	if out.Key.AccountID != expectedAccountID {
		return nil, fmt.Errorf("session key response belongs to account %q, expected %q", out.Key.AccountID, expectedAccountID)
	}
	return &out, nil
}

// GetSessionOriginalKey requests the wrapped content key for an accepted encrypted snapshot
// at POST /api/agents/{owner}/{name}/sessions/{session}/original-key.
func (c *Client) GetSessionOriginalKey(ctx context.Context, owner, name, expectedAgentID string, snapshot AcceptedSnapshot) (*ContentKeyResponse, error) {
	if err := validateRepoCoords(owner, name); err != nil {
		return nil, err
	}
	if strings.TrimSpace(snapshot.Binding.SessionID) == "" {
		return nil, errors.New("snapshot session_id is required")
	}
	path := fmt.Sprintf("/api/agents/%s/%s/sessions/%s/original-key", url.PathEscape(owner), url.PathEscape(name), url.PathEscape(snapshot.Binding.SessionID))
	var hdrs map[string]string
	if strings.TrimSpace(expectedAgentID) != "" {
		hdrs = map[string]string{ExpectedAgentIDHeader: expectedAgentID}
	}
	var out ContentKeyResponse
	if _, _, err := c.doJSONWithOptions(ctx, http.MethodPost, path, map[string]any{
		"snapshot": snapshot,
	}, &out, true, hdrs, "", false); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetOriginalGrants inspects the current original-access grants for a session or commit target
// at GET /api/agents/{owner}/{name}/sessions/{session}/original-grants.
func (c *Client) GetOriginalGrants(ctx context.Context, owner, name, expectedAgentID string, target GrantTarget, policyRevision int64) (*GrantState, error) {
	if err := validateRepoCoords(owner, name); err != nil {
		return nil, err
	}
	if strings.TrimSpace(target.SessionID) == "" || strings.TrimSpace(target.Scope) == "" {
		return nil, errors.New("target scope and session_id are required")
	}
	params := url.Values{}
	params.Set("scope", target.Scope)
	params.Set("expected_policy_revision", strconv.FormatInt(policyRevision, 10))
	if target.Scope == "commit" {
		if target.PublishedCommitID != "" {
			params.Set("published_commit_id", target.PublishedCommitID)
		}
		if target.EnvelopeDigest != "" {
			params.Set("envelope_digest", target.EnvelopeDigest)
		}
	}
	path := fmt.Sprintf("/api/agents/%s/%s/sessions/%s/original-grants?%s",
		url.PathEscape(owner), url.PathEscape(name), url.PathEscape(target.SessionID), params.Encode())
	var hdrs map[string]string
	if strings.TrimSpace(expectedAgentID) != "" {
		hdrs = map[string]string{ExpectedAgentIDHeader: expectedAgentID}
	}
	var out GrantState
	if _, _, err := c.doJSONWithOptions(ctx, http.MethodGet, path, nil, &out, true, hdrs, "", false); err != nil {
		return nil, err
	}
	return &out, nil
}

// PreviewOriginalGrants previews eligible recipients for an original-access grant
// at POST /api/agents/{owner}/{name}/sessions/{session}/original-grants/preview.
func (c *Client) PreviewOriginalGrants(ctx context.Context, owner, name, expectedAgentID string, target GrantTarget, policyRevision int64) (*GrantPreview, error) {
	if err := validateRepoCoords(owner, name); err != nil {
		return nil, err
	}
	if strings.TrimSpace(target.SessionID) == "" {
		return nil, errors.New("target session_id is required")
	}
	path := fmt.Sprintf("/api/agents/%s/%s/sessions/%s/original-grants/preview",
		url.PathEscape(owner), url.PathEscape(name), url.PathEscape(target.SessionID))
	var hdrs map[string]string
	if strings.TrimSpace(expectedAgentID) != "" {
		hdrs = map[string]string{ExpectedAgentIDHeader: expectedAgentID}
	}
	var out GrantPreview
	if _, _, err := c.doJSONWithOptions(ctx, http.MethodPost, path, map[string]any{
		"target":                   target,
		"expected_policy_revision": policyRevision,
	}, &out, true, hdrs, "", false); err != nil {
		return nil, err
	}
	return &out, nil
}

// GrantAccess executes an original-access grant mutation at POST /api/agents/{owner}/{name}/sessions/{session}/original-grants.
func (c *Client) GrantAccess(ctx context.Context, owner, name, expectedAgentID string, mutation GrantMutation) (*GrantResult, error) {
	if err := validateRepoCoords(owner, name); err != nil {
		return nil, err
	}
	if strings.TrimSpace(mutation.Target.SessionID) == "" {
		return nil, errors.New("mutation target session_id is required")
	}
	if strings.TrimSpace(mutation.IdempotencyKey) == "" {
		return nil, errors.New("idempotency_key is required")
	}
	path := fmt.Sprintf("/api/agents/%s/%s/sessions/%s/original-grants",
		url.PathEscape(owner), url.PathEscape(name), url.PathEscape(mutation.Target.SessionID))
	var hdrs map[string]string
	if strings.TrimSpace(expectedAgentID) != "" {
		hdrs = map[string]string{ExpectedAgentIDHeader: expectedAgentID}
	}
	var out GrantResult
	if _, _, err := c.doJSONWithOptions(ctx, http.MethodPost, path, mutation, &out, true, hdrs, "", false); err != nil {
		return nil, err
	}
	return &out, nil
}

// RevokeAccess revokes an account's original access to target at POST /api/agents/{owner}/{name}/sessions/{session}/original-grants.
func (c *Client) RevokeAccess(ctx context.Context, owner, name, expectedAgentID string, target GrantTarget, policyRevision, grantRevision int64, accountID, idempotencyKey string) (*GrantResult, error) {
	if strings.TrimSpace(accountID) == "" {
		return nil, errors.New("account_id is required")
	}
	return c.GrantAccess(ctx, owner, name, expectedAgentID, GrantMutation{
		Target:                 target,
		ExpectedPolicyRevision: policyRevision,
		ExpectedGrantRevision:  grantRevision,
		IdempotencyKey:         idempotencyKey,
		Action: GrantOperation{
			Operation: "revoke",
			AccountID: accountID,
		},
	})
}

// GetOriginalGrantPolicy fetches the session grant scope policy at
// GET /api/agents/{owner}/{name}/sessions/{session}/original-grant-policy.
func (c *Client) GetOriginalGrantPolicy(ctx context.Context, owner, name, sessionID, expectedAgentID string) (*SessionGrantPolicy, error) {
	if err := validateRepoCoords(owner, name); err != nil {
		return nil, err
	}
	if strings.TrimSpace(sessionID) == "" {
		return nil, errors.New("session_id is required")
	}
	path := fmt.Sprintf("/api/agents/%s/%s/sessions/%s/original-grant-policy",
		url.PathEscape(owner), url.PathEscape(name), url.PathEscape(sessionID))
	var hdrs map[string]string
	if strings.TrimSpace(expectedAgentID) != "" {
		hdrs = map[string]string{ExpectedAgentIDHeader: expectedAgentID}
	}
	var out SessionGrantPolicy
	if _, _, err := c.doJSONWithOptions(ctx, http.MethodGet, path, nil, &out, true, hdrs, "", false); err != nil {
		return nil, err
	}
	return &out, nil
}

// ChangeOriginalGrantPolicy updates the session grant scope policy at
// POST /api/agents/{owner}/{name}/sessions/{session}/original-grant-policy.
func (c *Client) ChangeOriginalGrantPolicy(ctx context.Context, owner, name, expectedAgentID string, mutation GrantPolicyMutation) (*GrantPolicyResult, error) {
	if err := validateRepoCoords(owner, name); err != nil {
		return nil, err
	}
	if strings.TrimSpace(mutation.Target.SessionID) == "" {
		return nil, errors.New("target session_id is required")
	}
	path := fmt.Sprintf("/api/agents/%s/%s/sessions/%s/original-grant-policy",
		url.PathEscape(owner), url.PathEscape(name), url.PathEscape(mutation.Target.SessionID))
	var hdrs map[string]string
	if strings.TrimSpace(expectedAgentID) != "" {
		hdrs = map[string]string{ExpectedAgentIDHeader: expectedAgentID}
	}
	var out GrantPolicyResult
	if _, _, err := c.doJSONWithOptions(ctx, http.MethodPost, path, mutation, &out, true, hdrs, "", false); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetPublicationStatus fetches display readiness and original-access status for a published commit
// at GET /api/agents/{owner}/{name}/sessions/{session}/privacy?ref={commit}.
func (c *Client) GetPublicationStatus(ctx context.Context, owner, name, sessionID, commit, expectedAgentID string) (*PublicationStatus, error) {
	if err := validateRepoCoords(owner, name); err != nil {
		return nil, err
	}
	if strings.TrimSpace(sessionID) == "" || strings.TrimSpace(commit) == "" {
		return nil, errors.New("session_id and commit are required")
	}
	path := fmt.Sprintf("/api/agents/%s/%s/sessions/%s/privacy?ref=%s",
		url.PathEscape(owner), url.PathEscape(name), url.PathEscape(sessionID), url.QueryEscape(commit))
	var hdrs map[string]string
	if strings.TrimSpace(expectedAgentID) != "" {
		hdrs = map[string]string{ExpectedAgentIDHeader: expectedAgentID}
	}
	var out PublicationStatus
	if _, _, err := c.doJSONWithOptions(ctx, http.MethodGet, path, nil, &out, true, hdrs, "", false); err != nil {
		return nil, err
	}
	return &out, nil
}

// SetPrivacyStrategy registers a repository's privacy strategy at PUT /api/agents/{owner}/{name}/privacy/strategy.
func (c *Client) SetPrivacyStrategy(ctx context.Context, owner, name string, req PrivacyStrategyRequest) (*PrivacyStrategyResponse, error) {
	if err := validateRepoCoords(owner, name); err != nil {
		return nil, err
	}
	path := fmt.Sprintf("/api/agents/%s/%s/privacy/strategy", url.PathEscape(owner), url.PathEscape(name))
	var out PrivacyStrategyResponse
	if _, _, err := c.doJSON(ctx, http.MethodPut, path, req, &out, true); err != nil {
		return nil, err
	}
	return &out, nil
}

// PreviewPublication requests a publication receipt preview at POST /api/agents/{owner}/{name}/privacy/publication/preview.
func (c *Client) PreviewPublication(ctx context.Context, owner, name string, req PublicationPreviewRequest) (*PublicationPreviewResponse, error) {
	if err := validateRepoCoords(owner, name); err != nil {
		return nil, err
	}
	path := fmt.Sprintf("/api/agents/%s/%s/privacy/publication/preview", url.PathEscape(owner), url.PathEscape(name))
	var out PublicationPreviewResponse
	if _, _, err := c.doJSON(ctx, http.MethodPost, path, req, &out, true); err != nil {
		return nil, err
	}
	return &out, nil
}

// ConfirmPublication confirms a previewed publication receipt at POST /api/agents/{owner}/{name}/privacy/publication/confirm.
func (c *Client) ConfirmPublication(ctx context.Context, owner, name string, req PublicationConfirmRequest) (*PublicationConfirmResponse, error) {
	if err := validateRepoCoords(owner, name); err != nil {
		return nil, err
	}
	if strings.TrimSpace(req.PreviewID) == "" {
		return nil, errors.New("preview_id is required")
	}
	path := fmt.Sprintf("/api/agents/%s/%s/privacy/publication/confirm", url.PathEscape(owner), url.PathEscape(name))
	var out PublicationConfirmResponse
	if _, _, err := c.doJSON(ctx, http.MethodPost, path, req, &out, true); err != nil {
		return nil, err
	}
	return &out, nil
}

// ── Search, Activity, Reports & Secret Allowances ────────────────────────────

// Search queries the legacy Hub search index and returns matching hits.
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

func buildSearchHubPath(req SearchHubRequest) (string, error) {
	kind := strings.TrimSpace(req.Kind)
	if kind == "" {
		kind = "sessions"
	}
	params := url.Values{}
	params.Set("q", req.Query)
	if v := strings.TrimSpace(req.Filters.CodeOrigin); v != "" {
		params.Set("code_origin", v)
	}
	if v := strings.TrimSpace(req.Scope); v != "" {
		params.Set("scope", v)
	}
	if v := strings.TrimSpace(req.Sort); v != "" {
		params.Set("sort", v)
	}
	if req.Page > 1 {
		params.Set("page", strconv.Itoa(req.Page))
	}
	if req.Per > 0 {
		params.Set("per", strconv.Itoa(req.Per))
	}
	if v := strings.TrimSpace(req.Filters.Author); v != "" {
		params.Set("author", strings.ToLower(v))
	}
	if v := strings.TrimSpace(req.Filters.Since); v != "" {
		params.Set("since", v)
	}
	if v := strings.TrimSpace(req.Filters.Before); v != "" {
		params.Set("before", v)
	}
	return fmt.Sprintf("/api/search/%s?%s", url.PathEscape(kind), params.Encode()), nil
}

// SearchHub executes a scoped and paginated Hub search at GET /api/search/{kind}.
func (c *Client) SearchHub(ctx context.Context, req SearchHubRequest) (*SearchPage[json.RawMessage], error) {
	return SearchPageTyped[json.RawMessage](ctx, c, req)
}

// SearchPageTyped executes a scoped and paginated Hub search and decodes items into T
// (e.g., SearchHit, AgentHit, PRHit, PersonHit).
func SearchPageTyped[T any](ctx context.Context, c *Client, req SearchHubRequest) (*SearchPage[T], error) {
	if c == nil {
		return nil, errors.New("hub client is nil")
	}
	path, err := buildSearchHubPath(req)
	if err != nil {
		return nil, err
	}
	var out SearchPage[T]
	if _, _, err := c.doJSON(ctx, http.MethodGet, path, nil, &out, true); err != nil {
		return nil, err
	}
	return &out, nil
}

// SearchCounts fetches per-category hit counts from GET /api/search/counts?q=...
func (c *Client) SearchCounts(ctx context.Context, query string) (*SearchCounts, error) {
	path := "/api/search/counts?q=" + url.QueryEscape(query)
	var out SearchCounts
	if _, _, err := c.doJSON(ctx, http.MethodGet, path, nil, &out, true); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetActivity fetches paginated conversation activity for owner/name from
// GET /api/agents/{owner}/{name}/activity with the x-agentgit-activity-schema header.
func (c *Client) GetActivity(ctx context.Context, owner, name string, q ActivityQuery) (*ActivityPage, error) {
	if err := validateRepoCoords(owner, name); err != nil {
		return nil, err
	}
	author := strings.ToLower(strings.TrimSpace(q.Author))
	if author == "" {
		return nil, errors.New("activity author is required")
	}
	if strings.TrimSpace(q.Since) == "" || strings.TrimSpace(q.Before) == "" {
		return nil, errors.New("activity since and before are required")
	}
	limit := q.Limit
	if limit <= 0 {
		limit = DefaultActivityLimit
	}
	if limit > MaxActivityLimit {
		return nil, fmt.Errorf("activity limit %d exceeds maximum %d", limit, MaxActivityLimit)
	}
	params := url.Values{}
	params.Set("author", author)
	params.Set("since", strings.TrimSpace(q.Since))
	params.Set("before", strings.TrimSpace(q.Before))
	params.Set("limit", strconv.Itoa(limit))
	if s := strings.TrimSpace(q.Session); s != "" {
		params.Set("session", s)
	}
	if cur := strings.TrimSpace(q.Cursor); cur != "" {
		params.Set("cursor", cur)
	}
	if strings.EqualFold(strings.TrimSpace(q.Assistant), "last") {
		params.Set("assistant", "last")
	}
	path := fmt.Sprintf("/api/agents/%s/%s/activity?%s", url.PathEscape(owner), url.PathEscape(name), params.Encode())
	hdrs := map[string]string{
		ActivitySchemaHeader: strconv.Itoa(ActivitySchemaVersion),
	}
	var out ActivityPage
	if _, _, err := c.doJSONWithOptions(ctx, http.MethodGet, path, nil, &out, true, hdrs, "", false); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetMonthReport fetches the caller's monthly activity report for org/month at
// GET /api/orgs/{org}/activity/months/{month}. Returns (nil, nil) if the report does not exist (404).
func (c *Client) GetMonthReport(ctx context.Context, org, month string) (json.RawMessage, error) {
	if strings.TrimSpace(org) == "" || strings.TrimSpace(month) == "" {
		return nil, errors.New("org and month are required")
	}
	path := fmt.Sprintf("/api/orgs/%s/activity/months/%s", url.PathEscape(org), url.PathEscape(month))
	status, raw, err := c.doJSON(ctx, http.MethodGet, path, nil, nil, true)
	if err != nil {
		if status == http.StatusNotFound {
			return nil, nil
		}
		return nil, err
	}
	return json.RawMessage(raw), nil
}

// BuildMonthReport asks the Hub to build or rebuild the caller's monthly activity report at
// POST /api/orgs/{org}/activity/months/{month}.
func (c *Client) BuildMonthReport(ctx context.Context, org, month string) (json.RawMessage, error) {
	if strings.TrimSpace(org) == "" || strings.TrimSpace(month) == "" {
		return nil, errors.New("org and month are required")
	}
	path := fmt.Sprintf("/api/orgs/%s/activity/months/%s", url.PathEscape(org), url.PathEscape(month))
	_, raw, err := c.doJSON(ctx, http.MethodPost, path, map[string]any{}, nil, true)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(raw), nil
}

// PutMonthAuthored saves authored text for a repository section of a monthly report at
// PUT /api/orgs/{org}/activity/months/{month}/sections/{repositoryID}/author.
func (c *Client) PutMonthAuthored(ctx context.Context, org, month, repositoryID, version, text string, sources []string) (json.RawMessage, error) {
	if strings.TrimSpace(org) == "" || strings.TrimSpace(month) == "" || strings.TrimSpace(repositoryID) == "" {
		return nil, errors.New("org, month, and repository_id are required")
	}
	if sources == nil {
		sources = []string{}
	}
	path := fmt.Sprintf("/api/orgs/%s/activity/months/%s/sections/%s/author",
		url.PathEscape(org), url.PathEscape(month), url.PathEscape(repositoryID))
	_, raw, err := c.doJSON(ctx, http.MethodPut, path, map[string]any{
		"text":    text,
		"sources": sources,
		"version": version,
	}, nil, true)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(raw), nil
}

// GetSecretAllowances fetches the repository secret-allowance policy snapshot from
// GET /api/agents/{owner}/{name}/secret-allowances?expected_agent_id=...
func (c *Client) GetSecretAllowances(ctx context.Context, owner, name, expectedAgentID string) (*SecretPolicySnapshot, error) {
	if err := validateRepoCoords(owner, name); err != nil {
		return nil, err
	}
	if strings.TrimSpace(expectedAgentID) == "" {
		return nil, errors.New("expected_agent_id is required")
	}
	path := fmt.Sprintf("/api/agents/%s/%s/secret-allowances?expected_agent_id=%s",
		url.PathEscape(owner), url.PathEscape(name), url.QueryEscape(expectedAgentID))
	var out SecretPolicySnapshot
	if _, _, err := c.doJSON(ctx, http.MethodGet, path, nil, &out, true); err != nil {
		return nil, err
	}
	return &out, nil
}

// SetSecretAllowances mutates the repository secret-allowance policy at
// POST /api/agents/{owner}/{name}/secret-allowances.
func (c *Client) SetSecretAllowances(ctx context.Context, owner, name string, change SecretPolicyChange) (*SecretPolicyChangeResponse, error) {
	if err := validateRepoCoords(owner, name); err != nil {
		return nil, err
	}
	if strings.TrimSpace(change.ExpectedAgentID) == "" {
		return nil, errors.New("expected_agent_id is required")
	}
	if change.Version == 0 {
		change.Version = 1
	}
	path := fmt.Sprintf("/api/agents/%s/%s/secret-allowances", url.PathEscape(owner), url.PathEscape(name))
	var out SecretPolicyChangeResponse
	if _, _, err := c.doJSON(ctx, http.MethodPost, path, change, &out, true); err != nil {
		return nil, err
	}
	return &out, nil
}

// ── Peer / Device Control Plane ──────────────────────────────────────────────

// RegisterPeerDevice enrolls a peer device at POST /api/peer/devices.
func (c *Client) RegisterPeerDevice(ctx context.Context, req PeerDeviceEnrollment) (*PeerDeviceCredential, error) {
	if strings.TrimSpace(req.MachineID) == "" {
		return nil, errors.New("machine_id is required")
	}
	var out PeerDeviceCredential
	if _, _, err := c.doJSON(ctx, http.MethodPost, "/api/peer/devices", req, &out, true); err != nil {
		return nil, err
	}
	return &out, nil
}

// RegisterPeerController enrolls a peer controller at POST /api/peer/controllers.
func (c *Client) RegisterPeerController(ctx context.Context, req PeerDeviceEnrollment) (*PeerDeviceCredential, error) {
	if strings.TrimSpace(req.MachineID) == "" {
		return nil, errors.New("machine_id is required")
	}
	var out PeerDeviceCredential
	if _, _, err := c.doJSON(ctx, http.MethodPost, "/api/peer/controllers", req, &out, true); err != nil {
		return nil, err
	}
	return &out, nil
}

// HeartbeatPeerDevice reports live session activity for a peer device at PUT /api/peer/devices/{deviceID}/activity.
func (c *Client) HeartbeatPeerDevice(ctx context.Context, deviceID string, sessions []ReportedSession) (*DeviceActivityReportAnswer, error) {
	if strings.TrimSpace(deviceID) == "" {
		return nil, errors.New("device_id is required")
	}
	if sessions == nil {
		sessions = []ReportedSession{}
	}
	path := fmt.Sprintf("/api/peer/devices/%s/activity", url.PathEscape(deviceID))
	var out DeviceActivityReportAnswer
	if _, _, err := c.doJSON(ctx, http.MethodPut, path, map[string]any{
		"sessions": sessions,
	}, &out, true); err != nil {
		return nil, err
	}
	return &out, nil
}

// RenewPeerController renews a controller lease using its device token at PUT /api/peer/controllers/me.
func (c *Client) RenewPeerController(ctx context.Context, deviceToken string) error {
	if strings.TrimSpace(deviceToken) == "" {
		return errors.New("device token is required")
	}
	_, _, err := c.doJSONWithOptions(ctx, http.MethodPut, "/api/peer/controllers/me", nil, nil, true, nil, deviceToken, false)
	return err
}

// ListPeerDevices lists registered peer devices at GET /api/peer/devices (optionally paginated via after).
func (c *Client) ListPeerDevices(ctx context.Context, after string) (*PeerDevicePage, error) {
	path := "/api/peer/devices"
	if a := strings.TrimSpace(after); a != "" {
		path += "?after=" + url.QueryEscape(a)
	}
	var out PeerDevicePage
	if _, _, err := c.doJSON(ctx, http.MethodGet, path, nil, &out, true); err != nil {
		return nil, err
	}
	return &out, nil
}

// RenamePeerDevice updates a registered peer device's display name at PATCH /api/peer/devices/{deviceID}.
func (c *Client) RenamePeerDevice(ctx context.Context, deviceID, displayName string) error {
	if strings.TrimSpace(deviceID) == "" || strings.TrimSpace(displayName) == "" {
		return errors.New("device_id and display_name are required")
	}
	path := fmt.Sprintf("/api/peer/devices/%s", url.PathEscape(deviceID))
	_, _, err := c.doJSON(ctx, http.MethodPatch, path, map[string]string{
		"display_name": displayName,
	}, nil, true)
	return err
}

// RevokePeerDevice revokes a registered peer device at DELETE /api/peer/devices/{deviceID}.
func (c *Client) RevokePeerDevice(ctx context.Context, deviceID string) error {
	if strings.TrimSpace(deviceID) == "" {
		return errors.New("device_id is required")
	}
	path := fmt.Sprintf("/api/peer/devices/%s", url.PathEscape(deviceID))
	_, _, err := c.doJSON(ctx, http.MethodDelete, path, nil, nil, true)
	return err
}

// SetDeviceWorkspace gets or creates the caller's workspace on deviceID at PUT /api/peer/devices/{deviceID}/workspace.
func (c *Client) SetDeviceWorkspace(ctx context.Context, deviceID, name string) (*DeviceWorkspace, error) {
	if strings.TrimSpace(deviceID) == "" || strings.TrimSpace(name) == "" {
		return nil, errors.New("device_id and workspace name are required")
	}
	path := fmt.Sprintf("/api/peer/devices/%s/workspace", url.PathEscape(deviceID))
	var out DeviceWorkspace
	if _, _, err := c.doJSON(ctx, http.MethodPut, path, map[string]string{
		"name": name,
	}, &out, true); err != nil {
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
