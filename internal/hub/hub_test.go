package hub

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/CeChat/agit-go/internal/infra"
)

func newTestClient(t *testing.T, handler http.HandlerFunc, token string) (*Client, *httptest.Server) {
	t.Helper()
	t.Setenv("AGIT_HOME", t.TempDir())
	t.Setenv("AGIT_TOKEN", "")
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	c, err := NewClient(srv.URL)
	if err != nil {
		t.Fatalf("NewClient(%q) failed: %v", srv.URL, err)
	}
	if token != "" {
		c.SetCredential(&infra.Credential{
			Hub:         infra.CanonicalHub(srv.URL),
			AccessToken: token,
			Username:    "alice",
		})
	}
	return c, srv
}

func TestNewClientValidationAndDefault(t *testing.T) {
	t.Setenv("AGIT_HOME", t.TempDir())
	t.Setenv("AGIT_HUB_URL", "https://hub.example.com/")
	t.Setenv("AGIT_TOKEN", "env-token")

	c, err := NewClient("")
	if err != nil {
		t.Fatalf("NewClient default failed: %v", err)
	}
	if c.BaseURL() != "https://hub.example.com" {
		t.Fatalf("expected normalized hub URL, got %q", c.BaseURL())
	}
	if c.Credential() == nil || c.Credential().AccessToken != "env-token" {
		t.Fatalf("expected AGIT_TOKEN credential to be loaded, got %+v", c.Credential())
	}

	if _, err := NewClient("ftp://invalid.example.com"); err == nil {
		t.Fatal("expected error for non-http scheme")
	}
	if _, err := NewClient("https://"); err == nil {
		t.Fatal("expected error for hub URL missing host")
	}
	if _, err := NewClient("https://hub.example.com?foo=bar"); err == nil {
		t.Fatal("expected error for hub URL with query")
	}
	if _, err := NewClient("https://hub.example.com#frag"); err == nil {
		t.Fatal("expected error for hub URL with fragment")
	}
}

func TestAuthWhoAmIAndDeviceLogin(t *testing.T) {
	pollCount := 0
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/auth/me":
			if r.Header.Get("Authorization") != "Bearer secret-tok" {
				w.WriteHeader(http.StatusUnauthorized)
				_ = json.NewEncoder(w).Encode(map[string]string{
					"kind":  "unauthorized",
					"error": "invalid or expired token",
				})
				return
			}
			_ = json.NewEncoder(w).Encode(UserInfo{
				ID:        "u_1",
				AccountID: "acc_1",
				Username:  "alice",
				Email:     "alice@example.com",
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/auth/device/code":
			_ = json.NewEncoder(w).Encode(DeviceLoginStart{
				DeviceCode:      "dev-code-123",
				UserCode:        "ABCD-EFGH",
				VerificationURI: "https://agent-git.com/device",
				Interval:        5,
				ExpiresIn:       600,
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/auth/device/token":
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["device_code"] != "dev-code-123" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			pollCount++
			if pollCount == 1 {
				w.WriteHeader(http.StatusAccepted)
				_ = json.NewEncoder(w).Encode(map[string]string{"status": "authorization_pending"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  "secret-tok",
				"refresh_token": "refresh-tok",
				"username":      "alice",
				"email":         "alice@example.com",
				"expires_in":    3600,
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}, "")

	ctx := context.Background()

	// Unauthenticated WhoAmI should fail with 401 APIError.
	if _, err := c.WhoAmI(ctx); err == nil {
		t.Fatal("expected 401 error without token")
	} else {
		var apiErr *APIError
		if !errors.As(err, &apiErr) || !apiErr.IsUnauthorized() {
			t.Fatalf("expected 401 APIError, got %v", err)
		}
	}

	// Device login start + poll pending + poll approved.
	start, err := c.StartDeviceLogin(ctx)
	if err != nil {
		t.Fatalf("StartDeviceLogin failed: %v", err)
	}
	if start.DeviceCode != "dev-code-123" || start.UserCode != "ABCD-EFGH" {
		t.Fatalf("unexpected device start response: %+v", start)
	}

	if _, err := c.PollDeviceLogin(ctx, start.DeviceCode); !errors.Is(err, ErrAuthorizationPending) {
		t.Fatalf("expected ErrAuthorizationPending on first poll, got %v", err)
	}

	cred, err := c.PollDeviceLogin(ctx, start.DeviceCode)
	if err != nil {
		t.Fatalf("second PollDeviceLogin failed: %v", err)
	}
	if cred.AccessToken != "secret-tok" || cred.RefreshToken != "refresh-tok" || cred.Username != "alice" || cred.ExpiresAt == nil {
		t.Fatalf("unexpected credential: %+v", cred)
	}

	// Attach credential and verify WhoAmI succeeds.
	c.SetCredential(cred)
	me, err := c.WhoAmI(ctx)
	if err != nil {
		t.Fatalf("WhoAmI failed: %v", err)
	}
	if me.Username != "alice" || me.Email != "alice@example.com" {
		t.Fatalf("unexpected UserInfo: %+v", me)
	}
}

func TestRepoCRUDAndShareAndSearch(t *testing.T) {
	repos := map[string]RepoInfo{}
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok-123" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/agents":
			var req CreateRepoRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			owner := req.Owner
			if owner == "" {
				owner = "alice"
			}
			key := owner + "/" + req.Name
			if _, exists := repos[key]; exists {
				w.WriteHeader(http.StatusConflict)
				_ = json.NewEncoder(w).Encode(map[string]string{
					"kind":  "conflict",
					"error": "repository already exists",
				})
				return
			}
			vis := req.Visibility
			if vis == "" {
				vis = "private"
			}
			info := RepoInfo{
				ID:          "repo-1",
				Owner:       owner,
				Name:        req.Name,
				FullName:    key,
				Visibility:  vis,
				Description: req.Description,
			}
			repos[key] = info
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(info)

		case r.Method == http.MethodGet && r.URL.Path == "/api/agents":
			ownerFilter := r.URL.Query().Get("owner")
			out := make([]RepoInfo, 0, len(repos))
			for _, repo := range repos {
				if ownerFilter != "" && repo.Owner != ownerFilter {
					continue
				}
				out = append(out, repo)
			}
			_ = json.NewEncoder(w).Encode(out)

		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/agents/"):
			key := strings.TrimPrefix(r.URL.Path, "/api/agents/")
			info, ok := repos[key]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				_ = json.NewEncoder(w).Encode(map[string]string{"kind": "not_found", "error": "not found"})
				return
			}
			_ = json.NewEncoder(w).Encode(info)

		case r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, "/api/agents/"):
			key := strings.TrimPrefix(r.URL.Path, "/api/agents/")
			info, ok := repos[key]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			var patch map[string]string
			_ = json.NewDecoder(r.Body).Decode(&patch)
			if newName, ok := patch["name"]; ok && newName != "" {
				delete(repos, key)
				info.Name = newName
				info.FullName = info.Owner + "/" + newName
				repos[info.FullName] = info
			}
			if vis, ok := patch["visibility"]; ok && vis != "" {
				info.Visibility = vis
				repos[info.FullName] = info
			}
			_ = json.NewEncoder(w).Encode(info)

		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/api/agents/"):
			key := strings.TrimPrefix(r.URL.Path, "/api/agents/")
			if _, ok := repos[key]; !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			delete(repos, key)
			w.WriteHeader(http.StatusNoContent)

		case r.Method == http.MethodGet && r.URL.Path == "/api/search":
			q := r.URL.Query().Get("q")
			limit := r.URL.Query().Get("limit")
			if q != "omp rpc" || (limit != "5" && limit != "20") {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode([]SearchHit{
				{ID: "h1", Owner: "alice", Repo: "notes", SessionID: "sess-1", Title: "OMP RPC design", Score: 0.95},
			})

		case r.Method == http.MethodPost && r.URL.Path == "/api/shares/privacy":
			var req ShareRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			_ = json.NewEncoder(w).Encode(ShareInfo{
				ID:        "sh-1",
				Slug:      "abc123",
				URL:       "https://agent-git.com/s/abc123",
				Owner:     req.Owner,
				Repo:      req.Repo,
				SessionID: req.SessionID,
			})

		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}, "tok-123")

	ctx := context.Background()

	// Create
	created, err := c.CreateRepo(ctx, CreateRepoRequest{
		Name:        "notes",
		Owner:       "alice",
		Visibility:  "private",
		Description: "agent notes",
	})
	if err != nil {
		t.Fatalf("CreateRepo failed: %v", err)
	}
	if created.FullName != "alice/notes" || created.Visibility != "private" {
		t.Fatalf("unexpected created repo: %+v", created)
	}

	// Duplicate Create -> 409 Conflict
	if _, err := c.CreateRepo(ctx, CreateRepoRequest{Name: "notes", Owner: "alice"}); err == nil {
		t.Fatal("expected conflict error")
	} else {
		var apiErr *APIError
		if !errors.As(err, &apiErr) || !apiErr.IsConflict() {
			t.Fatalf("expected 409 APIError, got %v", err)
		}
	}

	// List
	list, err := c.ListRepos(ctx, "alice")
	if err != nil || len(list) != 1 {
		t.Fatalf("ListRepos failed: err=%v list=%+v", err, list)
	}

	// Get
	got, err := c.GetRepo(ctx, "alice", "notes")
	if err != nil || got.Name != "notes" {
		t.Fatalf("GetRepo failed: err=%v got=%+v", err, got)
	}

	// Get missing -> 404 with Subject
	if _, err := c.GetRepo(ctx, "alice", "missing"); err == nil {
		t.Fatal("expected 404 error")
	} else {
		var apiErr *APIError
		if !errors.As(err, &apiErr) || !apiErr.IsNotFound() || apiErr.Subject != "alice/missing" {
			t.Fatalf("expected 404 APIError with subject alice/missing, got %v", err)
		}
	}

	// SetVisibility (valid & invalid)
	if err := c.SetVisibility(ctx, "alice", "notes", "invalid"); err == nil {
		t.Fatal("expected validation error for invalid visibility")
	}
	if err := c.SetVisibility(ctx, "alice", "notes", "public"); err != nil {
		t.Fatalf("SetVisibility failed: %v", err)
	}
	got, _ = c.GetRepo(ctx, "alice", "notes")
	if got.Visibility != "public" {
		t.Fatalf("expected visibility public, got %q", got.Visibility)
	}

	// Rename
	renamed, err := c.RenameRepo(ctx, "alice", "notes", "notes-v2")
	if err != nil || renamed.Name != "notes-v2" {
		t.Fatalf("RenameRepo failed: err=%v renamed=%+v", err, renamed)
	}

	// Search (explicit limit and default limit <= 0 -> 20)
	hits, err := c.Search(ctx, "omp rpc", 5)
	if err != nil || len(hits) != 1 || hits[0].SessionID != "sess-1" {
		t.Fatalf("Search failed: err=%v hits=%+v", err, hits)
	}
	if hits, err := c.Search(ctx, "omp rpc", 0); err != nil || len(hits) != 1 {
		t.Fatalf("Search(limit=0) failed: err=%v hits=%+v", err, hits)
	}

	// CreateShare
	share, err := c.CreateShare(ctx, ShareRequest{
		Owner:     "alice",
		Repo:      "notes-v2",
		SessionID: "sess-1",
		Redact:    true,
	})
	if err != nil || share.Slug != "abc123" {
		t.Fatalf("CreateShare failed: err=%v share=%+v", err, share)
	}

	// Delete
	if err := c.DeleteRepo(ctx, "alice", "notes-v2"); err != nil {
		t.Fatalf("DeleteRepo failed: %v", err)
	}
	if _, err := c.GetRepo(ctx, "alice", "notes-v2"); err == nil {
		t.Fatal("expected 404 after delete")
	}
}

func TestGitHelpersAuthHeaders(t *testing.T) {
	tmpDir := t.TempDir()
	logFile := filepath.Join(tmpDir, "git-args.log")
	fakeGit := filepath.Join(tmpDir, "fake-git.sh")

	script := "#!/bin/sh\nprintf '%s|%s|%s|%s\\n' \"$*\" \"$GIT_CONFIG_COUNT\" \"$GIT_CONFIG_KEY_0\" \"$GIT_CONFIG_VALUE_0\" >> " + logFile + "\n"
	if err := os.WriteFile(fakeGit, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake git: %v", err)
	}
	t.Setenv("AGIT_GIT_BIN", fakeGit)

	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {}, "my-secret-token")
	ctx := context.Background()

	if err := c.Clone(ctx, "alice", "demo", filepath.Join(tmpDir, "dest")); err != nil {
		t.Fatalf("Clone failed: %v", err)
	}
	// Empty remote defaults to "origin" in Fetch and Push.
	if err := c.Fetch(ctx, tmpDir, ""); err != nil {
		t.Fatalf("Fetch default origin failed: %v", err)
	}
	if err := c.Push(ctx, tmpDir, "", "HEAD:refs/heads/main"); err != nil {
		t.Fatalf("Push default origin failed: %v", err)
	}

	// Also verify git helpers without credentials (SetCredential(nil)).
	c.SetCredential(nil)
	if c.Credential() != nil {
		t.Fatal("expected Credential() == nil after SetCredential(nil)")
	}
	if err := c.Fetch(ctx, tmpDir, "upstream"); err != nil {
		t.Fatalf("Fetch without cred failed: %v", err)
	}

	// Validation errors for git helpers.
	if err := c.Clone(ctx, "", "demo", tmpDir); err == nil {
		t.Fatal("expected error for empty owner in Clone")
	}
	if err := c.Clone(ctx, "alice", "demo", ""); err == nil {
		t.Fatal("expected error for empty destDir in Clone")
	}
	if err := c.Fetch(ctx, "", "origin"); err == nil {
		t.Fatal("expected error for empty repoDir in Fetch")
	}
	if err := c.Push(ctx, "", "origin", ""); err == nil {
		t.Fatal("expected error for empty repoDir in Push")
	}

	raw, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatalf("read git log: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 4 {
		t.Fatalf("expected 4 git invocations, got %d: %q", len(lines), string(raw))
	}
	for i := 0; i < 3; i++ {
		parts := strings.SplitN(lines[i], "|", 4)
		if len(parts) != 4 {
			t.Fatalf("unexpected log format on line %d: %q", i, lines[i])
		}
		if strings.Contains(parts[0], "my-secret-token") || strings.Contains(parts[0], "http.extraHeader") {
			t.Fatalf("invocation %d leaked token into argv: %q", i, parts[0])
		}
		if parts[1] != "1" || parts[2] != "http.extraHeader" || parts[3] != "Authorization: Bearer my-secret-token" {
			t.Fatalf("invocation %d missing env auth config: %q", i, lines[i])
		}
	}
	if !strings.Contains(lines[0], "clone -- "+c.BaseURL()+"/alice/demo.git") {
		t.Fatalf("unexpected clone args: %q", lines[0])
	}
	if !strings.HasPrefix(lines[1], "fetch -- origin|") {
		t.Fatalf("unexpected fetch args (expected default origin): %q", lines[1])
	}
	if !strings.HasPrefix(lines[2], "push -- origin HEAD:refs/heads/main|") {
		t.Fatalf("unexpected push args (expected default origin): %q", lines[2])
	}
	if strings.Contains(lines[3], "Authorization") || lines[3] != "fetch -- upstream|||" {
		t.Fatalf("expected unauthenticated fetch -- upstream, got %q", lines[3])
	}

	// Reject leading '-' option injection on remote and refspec.
	if err := c.Fetch(ctx, tmpDir, "--upload-pack=evil"); err == nil {
		t.Fatal("expected error for leading '-' remote in Fetch")
	}
	if err := c.Push(ctx, tmpDir, "--receive-pack=evil", "main"); err == nil {
		t.Fatal("expected error for leading '-' remote in Push")
	}
	if err := c.Push(ctx, tmpDir, "origin", "--force"); err == nil {
		t.Fatal("expected error for leading '-' refspec in Push")
	}
}

func TestAPIErrorFormattingAndHelpers(t *testing.T) {
	tests := []struct {
		name string
		err  *APIError
		want string
	}{
		{
			name: "404 with subject",
			err:  &APIError{StatusCode: 404, Subject: "alice/repo", Hub: "https://hub.example.com"},
			want: "repository alice/repo not found on https://hub.example.com (or private without access)",
		},
		{
			name: "with kind and message",
			err:  &APIError{StatusCode: 409, Kind: "conflict", Message: "already exists"},
			want: "hub error (409 conflict): already exists",
		},
		{
			name: "plain without kind",
			err:  &APIError{StatusCode: 500, Message: "internal boom"},
			want: "hub error (500): internal boom",
		},
		{
			name: "empty message fallback",
			err:  &APIError{StatusCode: 502, Message: "   "},
			want: "hub error (502): hub returned HTTP 502",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.err.Error(); got != tc.want {
				t.Errorf("APIError.Error() = %q, want %q", got, tc.want)
			}
		})
	}

	var nilErr *APIError
	if nilErr.IsNotFound() || nilErr.IsUnauthorized() || nilErr.IsConflict() {
		t.Fatal("nil *APIError predicates must return false")
	}
}

func TestParseAPIErrorVariants(t *testing.T) {
	c := &Client{baseURL: "https://hub.example.com"}

	// JSON with "message" field (no "error" field).
	e1 := c.parseAPIError(http.StatusBadRequest, []byte(`{"kind":"bad_request","message":"missing field"}`))
	if e1.StatusCode != 400 || e1.Kind != "bad_request" || e1.Message != "missing field" {
		t.Fatalf("unexpected parseAPIError for message field: %+v", e1)
	}

	// Non-JSON / HTML body.
	e2 := c.parseAPIError(http.StatusBadGateway, []byte("<html>502 Bad Gateway</html>"))
	if e2.StatusCode != 502 || e2.Kind != "" || e2.Message != "<html>502 Bad Gateway</html>" {
		t.Fatalf("unexpected parseAPIError for HTML body: %+v", e2)
	}

	// Empty body falls back to http.StatusText.
	e3 := c.parseAPIError(http.StatusServiceUnavailable, []byte("   "))
	if e3.Message != http.StatusText(http.StatusServiceUnavailable) {
		t.Fatalf("expected status text fallback, got %q", e3.Message)
	}

	// >64 KiB body is truncated to maxErrorBodyBytes.
	oversized := []byte(strings.Repeat("x", maxErrorBodyBytes+512))
	e4 := c.parseAPIError(http.StatusInternalServerError, oversized)
	if len(e4.Message) != maxErrorBodyBytes {
		t.Fatalf("expected truncated error body of %d bytes, got %d", maxErrorBodyBytes, len(e4.Message))
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestDoJSONErrorsAndSetHTTPClient(t *testing.T) {
	// Bad JSON response body -> decode error.
	c, srv := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{not valid json`))
	}, "tok")

	if _, err := c.WhoAmI(context.Background()); err == nil || !strings.Contains(err.Error(), "decode hub response") {
		t.Fatalf("expected decode error for bad JSON, got %v", err)
	}

	// Endpoint without leading slash still builds valid URL.
	if got := c.endpoint("api/ping"); got != srv.URL+"/api/ping" {
		t.Fatalf("endpoint without slash = %q, want %q", got, srv.URL+"/api/ping")
	}

	// Request body marshal error.
	if _, _, err := c.doJSON(context.Background(), http.MethodPost, "/api/test", make(chan int), nil, false); err == nil || !strings.Contains(err.Error(), "marshal request body") {
		t.Fatalf("expected marshal error, got %v", err)
	}

	// Canceled context error.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.WhoAmI(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	// SetHTTPClient(nil) is a no-op; custom failing transport triggers transport error.
	prevClient := c.httpClient
	c.SetHTTPClient(nil)
	if c.httpClient != prevClient {
		t.Fatal("SetHTTPClient(nil) should not overwrite httpClient")
	}
	transportErr := errors.New("dial tcp refused")
	c.SetHTTPClient(&http.Client{
		Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return nil, transportErr
		}),
	})
	if _, err := c.WhoAmI(context.Background()); !errors.Is(err, transportErr) {
		t.Fatalf("expected transport error, got %v", err)
	}
}

func TestPollDeviceLoginEdgeCases(t *testing.T) {
	var mode string
	expTime := time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)

	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch mode {
		case "pending":
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "pending"})
		case "missing_token":
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "complete"})
		case "bad_json":
			_, _ = w.Write([]byte(`{invalid`))
		case "expires_at":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "tok-exp",
				"username":     "bob",
				"expires_at":   expTime.Format(time.RFC3339),
			})
		}
	}, "")

	ctx := context.Background()

	// Empty deviceCode rejected.
	if _, err := c.PollDeviceLogin(ctx, "   "); err == nil || !strings.Contains(err.Error(), "device code is required") {
		t.Fatalf("expected error for empty deviceCode, got %v", err)
	}

	// status: "pending" -> ErrAuthorizationPending.
	mode = "pending"
	if _, err := c.PollDeviceLogin(ctx, "dev-1"); !errors.Is(err, ErrAuthorizationPending) {
		t.Fatalf("expected ErrAuthorizationPending for status=pending, got %v", err)
	}

	// Missing access_token -> error.
	mode = "missing_token"
	if _, err := c.PollDeviceLogin(ctx, "dev-1"); err == nil || !strings.Contains(err.Error(), "missing access_token") {
		t.Fatalf("expected missing access_token error, got %v", err)
	}

	// Invalid JSON -> decode error.
	mode = "bad_json"
	if _, err := c.PollDeviceLogin(ctx, "dev-1"); err == nil || !strings.Contains(err.Error(), "decode device login response") {
		t.Fatalf("expected decode error, got %v", err)
	}

	// Explicit expires_at preserved.
	mode = "expires_at"
	cred, err := c.PollDeviceLogin(ctx, "dev-1")
	if err != nil {
		t.Fatalf("PollDeviceLogin(expires_at) failed: %v", err)
	}
	if cred.ExpiresAt == nil || !cred.ExpiresAt.Equal(expTime) {
		t.Fatalf("expected ExpiresAt=%v, got %v", expTime, cred.ExpiresAt)
	}
}

func TestValidateRepoCoordsAndInputValidation(t *testing.T) {
	badPairs := [][2]string{
		{"", "repo"},
		{"owner", ""},
		{"   ", "repo"},
		{"a/b", "repo"},
		{"owner", "a/b"},
		{"a\\b", "repo"},
		{"owner", "a\\b"},
	}
	for _, p := range badPairs {
		if err := validateRepoCoords(p[0], p[1]); err == nil {
			t.Errorf("validateRepoCoords(%q, %q) = nil, want error", p[0], p[1])
		}
	}

	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {}, "tok")
	ctx := context.Background()

	if _, err := c.CreateRepo(ctx, CreateRepoRequest{Name: "  "}); err == nil {
		t.Fatal("expected error for empty repo name in CreateRepo")
	}
	if _, err := c.GetRepo(ctx, "a/b", "repo"); err == nil {
		t.Fatal("expected error for slash in GetRepo")
	}
	if err := c.DeleteRepo(ctx, "", "repo"); err == nil {
		t.Fatal("expected error for empty owner in DeleteRepo")
	}
	if _, err := c.RenameRepo(ctx, "a/b", "repo", "new"); err == nil {
		t.Fatal("expected error for invalid coords in RenameRepo")
	}
	if _, err := c.RenameRepo(ctx, "alice", "repo", "  "); err == nil {
		t.Fatal("expected error for empty newName in RenameRepo")
	}
	if err := c.SetVisibility(ctx, "alice", "a/b", "public"); err == nil {
		t.Fatal("expected error for invalid coords in SetVisibility")
	}
	if _, err := c.CreateShare(ctx, ShareRequest{Owner: "", Repo: "repo"}); err == nil {
		t.Fatal("expected error for invalid coords in CreateShare")
	}
}

func TestPollDeviceLogin_AccessExpiresAt(t *testing.T) {
	wantExp := time.Date(2027, 1, 15, 12, 0, 0, 0, time.UTC)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/api/auth/device/token" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":       "tok_live_schema",
				"refresh_token":      "ref_live_schema",
				"access_expires_at":  wantExp.Format(time.RFC3339),
				"refresh_expires_at": wantExp.Add(24 * time.Hour).Format(time.RFC3339),
				"account_id":         "acc_123",
				"username":           "cechat",
				"email":              "cechat@donz.si",
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	c, err := NewClient(srv.URL)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	cred, err := c.PollDeviceLogin(context.Background(), "dev-live")
	if err != nil {
		t.Fatalf("PollDeviceLogin: %v", err)
	}
	if cred.ExpiresAt == nil || !cred.ExpiresAt.Equal(wantExp) {
		t.Fatalf("ExpiresAt = %v, want %v", cred.ExpiresAt, wantExp)
	}
	if cred.RefreshToken != "ref_live_schema" || cred.Username != "cechat" || cred.Email != "cechat@donz.si" {
		t.Fatalf("unexpected credential fields: %+v", cred)
	}
}

func TestClient_AutoRefreshOn401AndPersist(t *testing.T) {
	t.Setenv("AGIT_HOME", t.TempDir())
	t.Setenv("AGIT_TOKEN", "")

	refreshCalls := 0
	meCalls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/auth/me":
			meCalls++
			if r.Header.Get("Authorization") == "Bearer expired-at" {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":"authentication required"}`))
				return
			}
			if r.Header.Get("Authorization") != "Bearer fresh-at" {
				t.Fatalf("unexpected auth header: %q", r.Header.Get("Authorization"))
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"username": "cechat", "email": "cechat@donz.si"})
		case "/api/auth/refresh":
			refreshCalls++
			if r.Header.Get("Authorization") != "" {
				t.Fatalf("refresh request must not send Authorization header")
			}
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["refresh_token"] != "rt-1" {
				t.Fatalf("unexpected refresh_token: %q", body["refresh_token"])
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":       "fresh-at",
				"refresh_token":      "rt-2",
				"access_expires_at":  time.Now().UTC().Add(time.Hour).Format(time.RFC3339),
				"refresh_expires_at": time.Now().UTC().Add(30 * 24 * time.Hour).Format(time.RFC3339),
			})
		default:
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer srv.Close()

	initial := &infra.Credential{
		Hub:          srv.URL,
		AccessToken:  "expired-at",
		RefreshToken: "rt-1",
		Username:     "cechat",
	}
	if err := infra.SaveCredential(initial); err != nil {
		t.Fatalf("SaveCredential: %v", err)
	}
	c, err := NewClient(srv.URL)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	u, err := c.WhoAmI(context.Background())
	if err != nil {
		t.Fatalf("WhoAmI after auto-refresh failed: %v", err)
	}
	if u.Username != "cechat" || refreshCalls != 1 || meCalls != 2 {
		t.Fatalf("unexpected counts/user: user=%+v refreshCalls=%d meCalls=%d", u, refreshCalls, meCalls)
	}
	persisted, err := infra.GetCredential(srv.URL)
	if err != nil || persisted == nil {
		t.Fatalf("GetCredential: %v", err)
	}
	if persisted.AccessToken != "fresh-at" || persisted.RefreshToken != "rt-2" || persisted.RefreshExpiresAt == nil {
		t.Fatalf("rotated credential not persisted: %+v", persisted)
	}
}

func TestClient_ProactiveRefreshBeforeExpiry(t *testing.T) {
	t.Setenv("AGIT_HOME", t.TempDir())
	t.Setenv("AGIT_TOKEN", "")

	refreshCalls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/auth/refresh":
			refreshCalls++
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":      "proactive-at",
				"refresh_token":     "rt-next",
				"access_expires_at": time.Now().UTC().Add(time.Hour).Format(time.RFC3339),
			})
		case "/api/auth/me":
			if r.Header.Get("Authorization") != "Bearer proactive-at" {
				t.Fatalf("expected proactively refreshed token, got %q", r.Header.Get("Authorization"))
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"username": "cechat"})
		default:
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer srv.Close()

	nearExp := time.Now().UTC().Add(15 * time.Second)
	if err := infra.SaveCredential(&infra.Credential{
		Hub:          srv.URL,
		AccessToken:  "almost-expired",
		RefreshToken: "rt-old",
		ExpiresAt:    &nearExp,
		Username:     "cechat",
	}); err != nil {
		t.Fatalf("SaveCredential: %v", err)
	}
	c, err := NewClient(srv.URL)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	if _, err := c.WhoAmI(context.Background()); err != nil {
		t.Fatalf("WhoAmI: %v", err)
	}
	if refreshCalls != 1 {
		t.Fatalf("expected 1 proactive refresh, got %d", refreshCalls)
	}
}

func TestClient_NoRedundantRefreshOnProactiveFailureAndSaveError(t *testing.T) {
	t.Setenv("AGIT_HOME", t.TempDir())
	t.Setenv("AGIT_TOKEN", "")

	var refreshCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/auth/refresh":
			refreshCalls.Add(1)
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"refresh token revoked"}`))
		case "/api/auth/me":
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	nearExp := time.Now().UTC().Add(5 * time.Second)
	c, err := NewClient(srv.URL)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	c.SetCredential(&infra.Credential{
		Hub:          srv.URL,
		AccessToken:  "stale-at",
		RefreshToken: "revoked-rt",
		ExpiresAt:    &nearExp,
	})

	if _, err := c.WhoAmI(context.Background()); err == nil {
		t.Fatal("expected 401 error")
	}
	if got := refreshCalls.Load(); got != 1 {
		t.Fatalf("expected exactly 1 refresh attempt (no redundant second refresh), got %d", got)
	}

	// Verify RefreshAccessToken surfaces SaveCredential error when credentials.json cannot be written.
	badHome := t.TempDir()
	t.Setenv("AGIT_HOME", badHome)
	if err := os.MkdirAll(filepath.Join(badHome, "credentials.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token":  "new-at",
			"refresh_token": "new-rt",
			"expires_in":    3600,
		})
	}))
	defer okSrv.Close()

	c2, err := NewClient(okSrv.URL)
	if err == nil {
		t.Fatal("expected NewClient to fail when credentials.json is a directory")
	}
	// Construct client directly to test RefreshAccessToken save error surfacing.
	c2 = &Client{
		httpClient: okSrv.Client(),
		baseURL:    okSrv.URL,
		cred: &infra.Credential{
			Hub:          okSrv.URL,
			AccessToken:  "old-at",
			RefreshToken: "old-rt",
		},
	}
	if _, err := c2.RefreshAccessToken(context.Background()); err == nil || !strings.Contains(err.Error(), "save refreshed credential") {
		t.Fatalf("expected save refreshed credential error, got %v", err)
	}
}

func TestClient_ConcurrentCredentialAccess(t *testing.T) {
	t.Setenv("AGIT_HOME", t.TempDir())
	t.Setenv("AGIT_TOKEN", "")
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"username": "alice"})
	}, "tok-initial")

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			_ = c.Credential()
			_ = c.EnsureFreshToken(context.Background())
		}()
		go func() {
			defer wg.Done()
			c.SetCredential(&infra.Credential{Hub: c.BaseURL(), AccessToken: "tok-updated"})
		}()
	}
	wg.Wait()
}

func TestPRLifecycleAndFetch(t *testing.T) {
	ctx := context.Background()
	var mergeBodies []map[string]any

	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/agents/alice/notes/prs":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode create PR body: %v", err)
			}
			if body["source_owner"] != "bob" || body["source_name"] != "notes" || body["expected_source_agent_id"] != "agent-bob-1" {
				t.Errorf("unexpected create PR payload: %+v", body)
			}
			_ = json.NewEncoder(w).Encode(PR{
				ID:           7,
				Source:       "bob/notes:feat",
				TargetBranch: "main",
				State:        "open",
				Title:        "Add feature",
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/agents/alice/notes/prs":
			_ = json.NewEncoder(w).Encode([]PR{
				{ID: 7, Source: "bob/notes:feat", TargetBranch: "main", State: "open"},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/prs/7":
			_ = json.NewEncoder(w).Encode(PR{
				ID:           7,
				Source:       "bob/notes:feat",
				TargetBranch: "main",
				State:        "open",
				Title:        "Add feature",
				Summary:      "Merged summary",
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/prs/7/merge":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			mergeBodies = append(mergeBodies, body)
			mode := "fast-forward"
			if body["adopt"] != nil {
				mode = "adopt"
			}
			_ = json.NewEncoder(w).Encode(PRMergeResponse{Mode: mode})
		default:
			http.NotFound(w, r)
		}
	}, "pr-tok")

	created, err := c.CreatePR(ctx, "alice", "notes", CreatePRRequest{
		SourceOwner:           "bob",
		SourceName:            "notes",
		ExpectedSourceAgentID: "agent-bob-1",
		SourceBranch:          "feat",
		SourceHead:            strings.Repeat("a", 40),
		TargetBranch:          "main",
		Message:               "Add feature",
	})
	if err != nil || created.ID != 7 {
		t.Fatalf("CreatePR failed: pr=%+v err=%v", created, err)
	}

	prs, err := c.ListPRs(ctx, "alice", "notes")
	if err != nil || len(prs) != 1 || prs[0].ID != 7 {
		t.Fatalf("ListPRs failed: prs=%+v err=%v", prs, err)
	}

	shown, err := c.GetPR(ctx, 7)
	if err != nil || shown.Summary != "Merged summary" {
		t.Fatalf("GetPR failed: pr=%+v err=%v", shown, err)
	}

	m1, err := c.MergePR(ctx, 7, "")
	if err != nil || m1.Mode != "fast-forward" {
		t.Fatalf("MergePR (no adopt) failed: %+v err=%v", m1, err)
	}
	m2, err := c.MergePR(ctx, 7, "theirs")
	if err != nil || m2.Mode != "adopt" {
		t.Fatalf("MergePR (adopt) failed: %+v err=%v", m2, err)
	}
	if len(mergeBodies) != 2 || mergeBodies[0]["adopt"] != nil || mergeBodies[1]["adopt"] != "theirs" {
		t.Fatalf("unexpected merge payloads: %+v", mergeBodies)
	}

	// Test FetchPR against a local bare remote containing refs/pr/7.
	tmp := t.TempDir()
	bareDir := filepath.Join(tmp, "remote.git")
	workDir := filepath.Join(tmp, "work")
	if _, err := infra.RunGitWithEnv(ctx, tmp, nil, "init", "--bare", bareDir); err != nil {
		t.Fatalf("git init --bare: %v", err)
	}
	if _, err := infra.RunGitWithEnv(ctx, tmp, nil, "clone", bareDir, workDir); err != nil {
		t.Fatalf("git clone: %v", err)
	}
	if _, err := infra.RunGitWithEnv(ctx, workDir, nil, "config", "user.name", "Alice"); err != nil {
		t.Fatal(err)
	}
	if _, err := infra.RunGitWithEnv(ctx, workDir, nil, "config", "user.email", "alice@example.com"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "note.txt"), []byte("hello pr\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := infra.RunGitWithEnv(ctx, workDir, nil, "add", "note.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := infra.RunGitWithEnv(ctx, workDir, nil, "commit", "-m", "pr commit"); err != nil {
		t.Fatal(err)
	}
	if _, err := infra.RunGitWithEnv(ctx, workDir, nil, "push", "origin", "HEAD:refs/pr/7"); err != nil {
		t.Fatalf("push refs/pr/7: %v", err)
	}

	fetched, err := c.FetchPR(ctx, workDir, "origin", 7)
	if err != nil || fetched.ID != 7 {
		t.Fatalf("FetchPR failed: pr=%+v err=%v", fetched, err)
	}
	out, err := infra.RunGitWithEnv(ctx, workDir, nil, "rev-parse", "--verify", "refs/agit-pr/7")
	if err != nil || len(strings.TrimSpace(out.Stdout)) != 40 {
		t.Fatalf("expected local ref refs/agit-pr/7 after FetchPR, got out=%+v err=%v", out, err)
	}
}

func TestCollaborationAndOrgEndpoints(t *testing.T) {
	ctx := context.Background()
	var gotDeleteHeader string

	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/agents/alice/notes/collaborators":
			_ = json.NewEncoder(w).Encode([]Collaborator{
				{Username: "bob", Role: "write"},
			})
		case r.Method == http.MethodPut && r.URL.Path == "/api/agents/alice/notes/collaborators/carol":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["role"] != "read" || body["expected_agent_id"] != "agent-1" {
				t.Errorf("unexpected add collaborator payload: %+v", body)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		case r.Method == http.MethodDelete && r.URL.Path == "/api/agents/alice/notes/collaborators/carol":
			gotDeleteHeader = r.Header.Get(ExpectedAgentIDHeader)
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/api/agents/alice/notes/invitations":
			var req RepoInviteRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req.Role != "write" || req.ExpectedAgentID != "agent-1" || req.SessionID != "sess-9" {
				t.Errorf("unexpected invite repo payload: %+v", req)
			}
			_ = json.NewEncoder(w).Encode(CreatedInvitation{
				Invitation: RepositoryInvitation{ID: "inv-1", Role: "write", CreatedBy: "alice"},
				Token:      "inv-secret-tok",
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/orgs/acme":
			canCreate := true
			_ = json.NewEncoder(w).Encode(OrgView{
				Name:                         "acme",
				Role:                         "owner",
				CanCreatePrivateRepositories: &canCreate,
				BasePermission:               "read",
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/orgs/acme/invitations":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["username"] != "dave" || body["role"] != "member" {
				t.Errorf("unexpected org invite payload: %+v", body)
			}
			_ = json.NewEncoder(w).Encode(OrgInvitationResult{
				Invitation: OrgInvitation{
					Org:       "acme",
					Username:  "dave",
					Role:      "member",
					ExpiresAt: "2099-01-01T00:00:00Z",
				},
				Created: true,
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/orgs/redirect-org/invitations":
			http.Redirect(w, r, "/other", http.StatusTemporaryRedirect)
		case r.Method == http.MethodGet && r.URL.Path == "/api/orgs/acme/teams":
			_ = json.NewEncoder(w).Encode([]TeamView{
				{Name: "core", Members: []TeamMember{{Username: "alice"}, {Username: "bob"}}},
			})
		case r.Method == http.MethodPut && r.URL.Path == "/api/orgs/acme/teams/core/agents/notes":
			_ = json.NewEncoder(w).Encode(map[string]any{"granted": true})
		case r.Method == http.MethodGet && r.URL.Path == "/api/agents/alice/notes/sessions/authors":
			_ = json.NewEncoder(w).Encode(SessionAuthors{
				Authors:      []SessionAuthor{{Username: "alice", Count: 3}},
				Unattributed: 1,
				Truncated:    false,
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/agents/alice/notes/clone":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["name"] != "notes-copy" || body["expected_source_agent_id"] != "agent-1" {
				t.Errorf("unexpected clone payload: %+v", body)
			}
			_ = json.NewEncoder(w).Encode(RepoInfo{
				AgentID:    "agent-2",
				ForkedFrom: "agent-1",
				Owner:      "bob",
				Name:       "notes-copy",
				PushURL:    "https://hub.example/bob/notes-copy.git",
			})
		default:
			http.NotFound(w, r)
		}
	}, "collab-tok")

	collabs, err := c.ListCollaborators(ctx, "alice", "notes")
	if err != nil || len(collabs) != 1 || collabs[0].Username != "bob" {
		t.Fatalf("ListCollaborators failed: %+v err=%v", collabs, err)
	}
	if err := c.AddCollaborator(ctx, "alice", "notes", "carol", "read", "agent-1"); err != nil {
		t.Fatalf("AddCollaborator failed: %v", err)
	}
	if err := c.RemoveCollaborator(ctx, "alice", "notes", "carol", "agent-1"); err != nil {
		t.Fatalf("RemoveCollaborator failed: %v", err)
	}
	if gotDeleteHeader != "agent-1" {
		t.Fatalf("expected %s=agent-1, got %q", ExpectedAgentIDHeader, gotDeleteHeader)
	}

	inv, err := c.InviteRepo(ctx, "alice", "notes", RepoInviteRequest{
		Role:            "write",
		ExpectedAgentID: "agent-1",
		SessionID:       "sess-9",
	})
	if err != nil || inv.Token != "inv-secret-tok" {
		t.Fatalf("InviteRepo failed: %+v err=%v", inv, err)
	}

	org, err := c.GetOrg(ctx, "acme")
	if err != nil || org.Role != "owner" || org.BasePermission != "read" {
		t.Fatalf("GetOrg failed: %+v err=%v", org, err)
	}

	orgInv, err := c.InviteOrg(ctx, "acme", "dave")
	if err != nil || !orgInv.Created || orgInv.Invitation.Username != "dave" {
		t.Fatalf("InviteOrg failed: %+v err=%v", orgInv, err)
	}
	if _, err := c.InviteOrg(ctx, "redirect-org", "dave"); err == nil {
		t.Fatal("expected InviteOrg to reject HTTP redirect")
	}

	teams, err := c.ListOrgTeams(ctx, "acme")
	if err != nil || len(teams) != 1 || len(teams[0].Members) != 2 {
		t.Fatalf("ListOrgTeams failed: %+v err=%v", teams, err)
	}
	if raw, err := c.GrantOrgTeam(ctx, "acme", "core", "notes"); err != nil || !strings.Contains(string(raw), "true") {
		t.Fatalf("GrantOrgTeam failed: raw=%s err=%v", string(raw), err)
	}
	authors, err := c.GetSessionAuthors(ctx, "alice", "notes")
	if err != nil || len(authors.Authors) != 1 || authors.Unattributed != 1 {
		t.Fatalf("GetSessionAuthors failed: %+v err=%v", authors, err)
	}
	cloned, err := c.CloneRepoOnHub(ctx, "alice", "notes", "notes-copy", "agent-1")
	if err != nil || cloned.ID != "agent-2" || cloned.ForkedFrom != "agent-1" {
		t.Fatalf("CloneRepoOnHub failed: %+v err=%v", cloned, err)
	}
}

func TestSharingListAndRevoke(t *testing.T) {
	ctx := context.Background()
	revoked := false
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/shares":
			_ = json.NewEncoder(w).Encode([]ShareInfo{
				{Slug: "abc123", URL: "https://hub.example/s/abc123"},
			})
		case r.Method == http.MethodDelete && r.URL.Path == "/api/shares/abc123":
			revoked = true
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}, "share-tok")

	shares, err := c.ListShares(ctx)
	if err != nil || len(shares) != 1 || shares[0].Slug != "abc123" {
		t.Fatalf("ListShares failed: %+v err=%v", shares, err)
	}
	if err := c.RevokeShare(ctx, "abc123"); err != nil || !revoked {
		t.Fatalf("RevokeShare failed: revoked=%v err=%v", revoked, err)
	}
}

func TestPrivacyVaultKeysGrantsAndPublication(t *testing.T) {
	ctx := context.Background()
	agentID := "00000000-0000-0000-0000-000000000001"
	sessionID := "agit-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	commitID := strings.Repeat("b", 40)
	envDigest := "sha256:" + strings.Repeat("c", 64)

	var seenProofHeader string
	var seenGrantOps []string

	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/agents/team/notes/sessions/"+sessionID+"/privacy-config":
			if r.Header.Get(ExpectedAgentIDHeader) != agentID {
				t.Errorf("missing expected agent id header on GetPrivacyVault")
			}
			_ = json.NewEncoder(w).Encode(SessionPrivacyResponse{
				Config: SessionPrivacyConfig{
					RepositoryID: agentID,
					SessionID:    sessionID,
					Revision:     1,
					Privacy:      SessionPrivacy{Scheme: "session_owner_v2"},
				},
				OwnerKey: &AccountSessionKey{
					AccountID:          "acc-1",
					KeyVersion:         1,
					PublicKeyAlgorithm: "x25519",
					PublicKey:          "base64-pubkey",
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/agents/team/notes/sessions/"+sessionID+"/privacy-config":
			seenProofHeader = r.Header.Get(CarriedRecordsProofHeader)
			_ = json.NewEncoder(w).Encode(SessionPrivacyResponse{
				Config: SessionPrivacyConfig{
					RepositoryID: agentID,
					SessionID:    sessionID,
					Revision:     2,
					Privacy:      SessionPrivacy{Scheme: "session_owner_v2"},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/me/session-key/ensure":
			_ = json.NewEncoder(w).Encode(SessionKeyReadiness{
				Ready: true,
				Key: AccountSessionKey{
					AccountID:          "acc-1",
					KeyVersion:         2,
					PublicKeyAlgorithm: "x25519",
					PublicKey:          "base64-pubkey-v2",
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/agents/team/notes/sessions/"+sessionID+"/original-key":
			_ = json.NewEncoder(w).Encode(ContentKeyResponse{
				Snapshot: AcceptedSnapshot{
					Binding: SessionBinding{
						RepositoryID: agentID,
						SessionID:    sessionID,
						OwnerKey:     OwnerKeyBinding{AccountID: "acc-1", KeyVersion: 2},
					},
					PublishedCommit: commitID,
					EnvelopeDigest:  envDigest,
				},
				WrappedKey: "wrapped-key-b64",
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/agents/team/notes/sessions/"+sessionID+"/original-grants":
			if r.URL.Query().Get("scope") != "session" || r.URL.Query().Get("expected_policy_revision") != "1" {
				t.Errorf("unexpected original-grants query: %s", r.URL.RawQuery)
			}
			_ = json.NewEncoder(w).Encode(GrantState{
				Target:         GrantTarget{Scope: "session", AgentID: agentID, SessionID: sessionID},
				PolicyRevision: 1,
				GrantRevision:  1,
				Readers:        []OriginalReader{{AccountID: "bob", Username: "bob", CurrentMember: true, CanRead: true}},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/agents/team/notes/sessions/"+sessionID+"/original-grants/preview":
			_ = json.NewEncoder(w).Encode(GrantPreview{
				ID:             "prev-1",
				Target:         GrantTarget{Scope: "session", AgentID: agentID, SessionID: sessionID},
				PolicyRevision: 1,
				GrantRevision:  1,
				Members:        []GrantMember{{AccountID: "bob", Username: "bob"}},
				ExpiresAt:      "2099-01-01T00:00:00Z",
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/agents/team/notes/sessions/"+sessionID+"/original-grants":
			var mut GrantMutation
			_ = json.NewDecoder(r.Body).Decode(&mut)
			seenGrantOps = append(seenGrantOps, mut.Action.Operation)
			_ = json.NewEncoder(w).Encode(GrantResult{
				Target:         mut.Target,
				PolicyRevision: mut.ExpectedPolicyRevision,
				GrantRevision:  mut.ExpectedGrantRevision + 1,
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/agents/team/notes/sessions/"+sessionID+"/original-grant-policy":
			_ = json.NewEncoder(w).Encode(SessionGrantPolicy{
				AgentID:        agentID,
				SessionID:      sessionID,
				GrantScope:     "session",
				PolicyRevision: 1,
				GrantRevision:  2,
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/agents/team/notes/sessions/"+sessionID+"/original-grant-policy":
			_ = json.NewEncoder(w).Encode(GrantPolicyResult{
				Policy: SessionGrantPolicy{
					AgentID:        agentID,
					SessionID:      sessionID,
					GrantScope:     "commit",
					PolicyRevision: 2,
					GrantRevision:  3,
				},
				ConvertedRecipients: 1,
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/agents/team/notes/sessions/"+sessionID+"/privacy":
			if r.URL.Query().Get("ref") != commitID {
				t.Errorf("unexpected ref query: %s", r.URL.RawQuery)
			}
			_ = json.NewEncoder(w).Encode(PublicationStatus{
				AgentID:        agentID,
				SessionID:      sessionID,
				Commit:         commitID,
				Scheme:         "session_owner_v2",
				OriginalStatus: "saved_encrypted",
				DisplayStatus:  "ready",
			})
		case r.Method == http.MethodPut && r.URL.Path == "/api/agents/team/notes/privacy/strategy":
			_ = json.NewEncoder(w).Encode(PrivacyStrategyResponse{
				AgentID:                  agentID,
				PolicyVersion:            1,
				PolicyDigest:             "sha256:pol",
				PublicationFormatVersion: 2,
				MandatoryPolicyDigest:    "sha256:mand",
				MandatoryPolicy: MandatoryPolicy{
					Version:                  1,
					Source:                   "repository",
					RequireSessionConfig:     true,
					PublicationFormatVersion: 2,
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/agents/team/notes/privacy/publication/preview":
			_ = json.NewEncoder(w).Encode(PublicationPreviewResponse{
				PreviewID:             "pub-prev-1",
				SnapshotDigest:        "sha256:snap",
				PolicyDigest:          "sha256:pol",
				ReceiverScope:         "sessions:private:" + agentID,
				EnvelopeFormatVersion: 2,
				ExpectedRefsDigest:    "sha256:before",
				TargetRefsDigest:      "sha256:after",
				MandatoryPolicyDigest: "sha256:mand",
				ExpiresAt:             "2099-01-01T00:00:00Z",
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/agents/team/notes/privacy/publication/confirm":
			var req PublicationConfirmRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req.PreviewID != "pub-prev-1" {
				t.Errorf("unexpected preview_id: %q", req.PreviewID)
			}
			_ = json.NewEncoder(w).Encode(PublicationConfirmResponse{
				PreviewID:             req.PreviewID,
				SnapshotDigest:        req.SnapshotDigest,
				PolicyDigest:          req.PolicyDigest,
				ReceiverScope:         req.ReceiverScope,
				EnvelopeFormatVersion: req.EnvelopeFormatVersion,
				ExpectedRefsDigest:    req.ExpectedRefsDigest,
				TargetRefsDigest:      req.TargetRefsDigest,
				MandatoryPolicyDigest: "sha256:mand",
			})
		default:
			http.NotFound(w, r)
		}
	}, "priv-tok")

	vault, err := c.GetPrivacyVault(ctx, "team", "notes", sessionID, agentID)
	if err != nil || vault.OwnerKey == nil || vault.OwnerKey.PublicKey != "base64-pubkey" {
		t.Fatalf("GetPrivacyVault failed: %+v err=%v", vault, err)
	}
	reg, err := c.RegisterPrivacyVault(ctx, "team", "notes", sessionID, agentID, SessionPrivacy{Scheme: "session_owner_v2"}, true)
	if err != nil || reg.Config.Revision != 2 || seenProofHeader != CarriedRecordsProof {
		t.Fatalf("RegisterPrivacyVault failed: reg=%+v header=%q err=%v", reg, seenProofHeader, err)
	}
	keys, err := c.ExchangeKeys(ctx, "acc-1")
	if err != nil || !keys.Ready || keys.Key.KeyVersion != 2 {
		t.Fatalf("ExchangeKeys failed: %+v err=%v", keys, err)
	}
	origKey, err := c.GetSessionOriginalKey(ctx, "team", "notes", agentID, AcceptedSnapshot{
		Binding: SessionBinding{
			RepositoryID: agentID,
			SessionID:    sessionID,
			OwnerKey:     OwnerKeyBinding{AccountID: "acc-1", KeyVersion: 2},
		},
		PublishedCommit: commitID,
		EnvelopeDigest:  envDigest,
	})
	if err != nil || origKey.WrappedKey != "wrapped-key-b64" {
		t.Fatalf("GetSessionOriginalKey failed: %+v err=%v", origKey, err)
	}

	target := GrantTarget{Scope: "session", AgentID: agentID, SessionID: sessionID}
	state, err := c.GetOriginalGrants(ctx, "team", "notes", agentID, target, 1)
	if err != nil || len(state.Readers) != 1 || !state.Readers[0].CanRead {
		t.Fatalf("GetOriginalGrants failed: %+v err=%v", state, err)
	}
	preview, err := c.PreviewOriginalGrants(ctx, "team", "notes", agentID, target, 1)
	if err != nil || preview.ID != "prev-1" {
		t.Fatalf("PreviewOriginalGrants failed: %+v err=%v", preview, err)
	}
	granted, err := c.GrantAccess(ctx, "team", "notes", agentID, GrantMutation{
		Target:                 target,
		ExpectedPolicyRevision: 1,
		ExpectedGrantRevision:  1,
		IdempotencyKey:         "idem-grant-1",
		Action:                 GrantOperation{Operation: "grant", PreviewID: preview.ID},
	})
	if err != nil || granted.GrantRevision != 2 {
		t.Fatalf("GrantAccess failed: %+v err=%v", granted, err)
	}
	revoked, err := c.RevokeAccess(ctx, "team", "notes", agentID, target, 1, 2, "bob", "idem-revoke-1")
	if err != nil || revoked.GrantRevision != 3 {
		t.Fatalf("RevokeAccess failed: %+v err=%v", revoked, err)
	}
	if len(seenGrantOps) != 2 || seenGrantOps[0] != "grant" || seenGrantOps[1] != "revoke" {
		t.Fatalf("unexpected grant operations: %+v", seenGrantOps)
	}

	pol, err := c.GetOriginalGrantPolicy(ctx, "team", "notes", sessionID, agentID)
	if err != nil || pol.GrantScope != "session" {
		t.Fatalf("GetOriginalGrantPolicy failed: %+v err=%v", pol, err)
	}
	polRes, err := c.ChangeOriginalGrantPolicy(ctx, "team", "notes", agentID, GrantPolicyMutation{
		Target:                 target,
		GrantScope:             "commit",
		ExpectedPolicyRevision: 1,
		ExpectedGrantRevision:  2,
		IdempotencyKey:         "idem-pol-1",
	})
	if err != nil || polRes.Policy.GrantScope != "commit" || polRes.ConvertedRecipients != 1 {
		t.Fatalf("ChangeOriginalGrantPolicy failed: %+v err=%v", polRes, err)
	}

	pubStatus, err := c.GetPublicationStatus(ctx, "team", "notes", sessionID, commitID, agentID)
	if err != nil || pubStatus.DisplayStatus != "ready" {
		t.Fatalf("GetPublicationStatus failed: %+v err=%v", pubStatus, err)
	}

	strat, err := c.SetPrivacyStrategy(ctx, "team", "notes", PrivacyStrategyRequest{
		ExpectedRepositoryID:     agentID,
		PolicyVersion:            1,
		PolicyDigest:             "sha256:pol",
		PublicationFormatVersion: 2,
	})
	if err != nil || strat.MandatoryPolicyDigest != "sha256:mand" {
		t.Fatalf("SetPrivacyStrategy failed: %+v err=%v", strat, err)
	}

	pubPrev, err := c.PreviewPublication(ctx, "team", "notes", PublicationPreviewRequest{
		SnapshotDigest:        "sha256:snap",
		PolicyDigest:          "sha256:pol",
		ReceiverScope:         "sessions:private:" + agentID,
		EnvelopeFormatVersion: 2,
		ExpectedRefsDigest:    "sha256:before",
		TargetRefsDigest:      "sha256:after",
		PlannedRefs:           []string{"refs/heads/main"},
	})
	if err != nil || pubPrev.PreviewID != "pub-prev-1" {
		t.Fatalf("PreviewPublication failed: %+v err=%v", pubPrev, err)
	}

	pubConf, err := c.ConfirmPublication(ctx, "team", "notes", PublicationConfirmRequest{
		PreviewID:             pubPrev.PreviewID,
		SnapshotDigest:        pubPrev.SnapshotDigest,
		PolicyDigest:          pubPrev.PolicyDigest,
		ReceiverScope:         pubPrev.ReceiverScope,
		EnvelopeFormatVersion: pubPrev.EnvelopeFormatVersion,
		ExpectedRefsDigest:    pubPrev.ExpectedRefsDigest,
		TargetRefsDigest:      pubPrev.TargetRefsDigest,
	})
	if err != nil || pubConf.PreviewID != "pub-prev-1" {
		t.Fatalf("ConfirmPublication failed: %+v err=%v", pubConf, err)
	}
}

func TestVisibilityTwoStepAndExpected(t *testing.T) {
	ctx := context.Background()
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPatch && r.URL.Path == "/api/agents/alice/notes":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["visibility"] != "private" || body["expected_agent_id"] != "agent-1" {
				t.Errorf("unexpected SetVisibilityExpected payload: %+v", body)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"visibility": "private"})
		case r.Method == http.MethodPost && r.URL.Path == "/api/agents/alice/notes/visibility/public/prepare":
			_ = json.NewEncoder(w).Encode(PreparePublicResponse{
				IntentID:           "intent-42",
				ExpiresAt:          "2099-01-01T00:00:00Z",
				ConfirmationPhrase: "make alice/notes public",
				Snapshot:           PublicationSnapshot{RefsDigest: "sha256:r", RulesetDigest: "sha256:rs"},
				Findings:           PublicationFindings{SuspectedSecrets: 0, Complete: true},
				Warning:            "Repository will become public.",
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/agents/alice/notes/visibility/public/confirm":
			var req ConfirmPublicVisibilityRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req.IntentID != "intent-42" || req.Confirmation != "make alice/notes public" || req.ExpectedAgentID != "agent-1" {
				t.Errorf("unexpected confirm payload: %+v", req)
			}
			_ = json.NewEncoder(w).Encode(RepoInfo{
				AgentID:    "agent-1",
				Owner:      "alice",
				Name:       "notes",
				Visibility: "public",
			})
		default:
			http.NotFound(w, r)
		}
	}, "vis-tok")

	if err := c.SetVisibilityExpected(ctx, "alice", "notes", "private", "agent-1"); err != nil {
		t.Fatalf("SetVisibilityExpected failed: %v", err)
	}
	prep, err := c.PreparePublicVisibility(ctx, "alice", "notes", "agent-1")
	if err != nil || prep.IntentID != "intent-42" {
		t.Fatalf("PreparePublicVisibility failed: %+v err=%v", prep, err)
	}
	confirmed, err := c.ConfirmPublicVisibility(ctx, "alice", "notes", ConfirmPublicVisibilityRequest{
		IntentID:             prep.IntentID,
		Confirmation:         prep.ConfirmationPhrase,
		AcceptSecretFindings: false,
		ExpectedAgentID:      "agent-1",
	})
	if err != nil || confirmed.Visibility != "public" || confirmed.ID != "agent-1" {
		t.Fatalf("ConfirmPublicVisibility failed: %+v err=%v", confirmed, err)
	}
}

func TestSearchActivityReportsConfigAndSecretAllowances(t *testing.T) {
	ctx := context.Background()
	var gotActivitySchema string

	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/search/agents":
			q := r.URL.Query()
			if q.Get("q") != "auth" || q.Get("scope") != "org:acme" || q.Get("page") != "2" || q.Get("per") != "10" || q.Get("author") != "alice" {
				t.Errorf("unexpected search query: %s", r.URL.RawQuery)
			}
			_ = json.NewEncoder(w).Encode(SearchPage[AgentHit]{
				AppliedScope:   "org:acme",
				Kind:           "agents",
				AppliedFilters: SearchFilters{Author: "alice"},
				Total:          1,
				Page:           2,
				Per:            10,
				Items:          []AgentHit{{Owner: "acme", Name: "auth-bot", Slug: "acme/auth-bot", Visibility: "private"}},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/search/counts":
			_ = json.NewEncoder(w).Encode(SearchCounts{Sessions: 4, Agents: 2, PRs: 1, People: 3})
		case r.Method == http.MethodGet && r.URL.Path == "/api/agents/alice/notes/activity":
			gotActivitySchema = r.Header.Get(ActivitySchemaHeader)
			q := r.URL.Query()
			if q.Get("author") != "alice" || q.Get("assistant") != "last" || q.Get("limit") != "25" {
				t.Errorf("unexpected activity query: %s", r.URL.RawQuery)
			}
			_ = json.NewEncoder(w).Encode(ActivityPage{
				SchemaVersion: 4,
				Repo:          "alice/notes",
				AppliedFilters: ActivitySelection{
					Author: "alice",
					Since:  "2026-01-01",
					Before: "2026-02-01",
				},
				Contributions: []ActivityContribution{
					{
						Session:   "s1",
						Commit:    strings.Repeat("d", 40),
						SavedAt:   "2026-01-15T00:00:00Z",
						TimeBasis: "committed_at",
						Messages:  []ActivityMessage{{Role: "user", Line: 1, SentAt: "2026-01-15T00:00:00Z", SentBasis: "recorded", Text: "hi"}},
					},
				},
				HasMore:    true,
				NextCursor: "cur-2",
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/orgs/acme/activity/months/2026-01":
			_ = json.NewEncoder(w).Encode(map[string]any{"month": "2026-01", "status": "ready"})
		case r.Method == http.MethodGet && r.URL.Path == "/api/orgs/acme/activity/months/2025-01":
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "not found"})
		case r.Method == http.MethodPost && r.URL.Path == "/api/orgs/acme/activity/months/2026-01":
			_ = json.NewEncoder(w).Encode(map[string]any{"month": "2026-01", "rebuilt": true})
		case r.Method == http.MethodPut && r.URL.Path == "/api/orgs/acme/activity/months/2026-01/sections/repo-1/author":
			_ = json.NewEncoder(w).Encode(map[string]any{"saved": true})
		case r.Method == http.MethodGet && r.URL.Path == "/api/agents/for-repo":
			if r.URL.Query().Get("origin") != "github.com/acme/app" {
				t.Errorf("unexpected origin query: %s", r.URL.RawQuery)
			}
			_ = json.NewEncoder(w).Encode([]RepoInfo{{AgentID: "a1", Owner: "acme", Name: "app-agent"}})
		case r.Method == http.MethodGet && r.URL.Path == "/api/agents/alice/notes/secret-allowances":
			if r.URL.Query().Get("expected_agent_id") != "agent-1" {
				t.Errorf("unexpected expected_agent_id: %s", r.URL.RawQuery)
			}
			_ = json.NewEncoder(w).Encode(SecretPolicySnapshot{
				Version:             1,
				AgentID:             "agent-1",
				Revision:            3,
				ValueIdentityScheme: SecretValueIdentityScheme,
				Decisions: []SecretPolicyDecision{
					{ID: "dec-1", ValueIdentity: "sha256-v1:" + strings.Repeat("e", 64), State: "active", Revision: 3},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/agents/alice/notes/secret-allowances":
			var ch SecretPolicyChange
			_ = json.NewDecoder(r.Body).Decode(&ch)
			if ch.Action != "allow" || ch.ExpectedAgentID != "agent-1" {
				t.Errorf("unexpected secret allowance change: %+v", ch)
			}
			_ = json.NewEncoder(w).Encode(SecretPolicyChangeResponse{
				Version:  1,
				AgentID:  "agent-1",
				Revision: 4,
				Decision: SecretPolicyDecision{ID: "dec-2", ValueIdentity: ch.ValueIdentity, State: "active", Revision: 4, Reason: ch.Reason},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/hub/config":
			_ = json.NewEncoder(w).Encode(HubConfig{
				Limits: &PublishedLimits{
					Push: &PushLimits{MaxNewCommits: 1024, MaxRequestBytes: 64 * 1024 * 1024},
				},
				Capabilities: &PublishedCapabilities{
					GitFetchScope:          []uint32{1},
					PublicationPlannedRefs: true,
					CarriedRecordsProof:    []string{"v1"},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/cli/version":
			_ = json.NewEncoder(w).Encode(CLIVersion{Version: "1.2.3", Tag: "v1.2.3", Commit: "deadbeef"})
		case r.Method == http.MethodGet && r.URL.Path == "/api/health":
			_ = json.NewEncoder(w).Encode(HealthInfo{Status: "ok", Version: "2.0.0"})
		case r.Method == http.MethodPost && r.URL.Path == "/api/auth/login":
			_ = json.NewEncoder(w).Encode(LoginResponse{Username: "alice", AccessToken: "at-login", RefreshToken: "rt-login"})
		case r.Method == http.MethodPost && r.URL.Path == "/api/auth/logout":
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		default:
			http.NotFound(w, r)
		}
	}, "misc-tok")

	rawPage, err := c.SearchHub(ctx, SearchHubRequest{
		Kind:    "agents",
		Query:   "auth",
		Scope:   "org:acme",
		Page:    2,
		Per:     10,
		Filters: SearchFilters{Author: "Alice"},
	})
	if err != nil || rawPage.Total != 1 || len(rawPage.Items) != 1 {
		t.Fatalf("SearchHub failed: %+v err=%v", rawPage, err)
	}
	typedPage, err := SearchPageTyped[AgentHit](ctx, c, SearchHubRequest{
		Kind:    "agents",
		Query:   "auth",
		Scope:   "org:acme",
		Page:    2,
		Per:     10,
		Filters: SearchFilters{Author: "Alice"},
	})
	if err != nil || len(typedPage.Items) != 1 || typedPage.Items[0].Slug != "acme/auth-bot" {
		t.Fatalf("SearchPageTyped failed: %+v err=%v", typedPage, err)
	}
	counts, err := c.SearchCounts(ctx, "auth")
	if err != nil || counts.Sessions != 4 || counts.PRs != 1 {
		t.Fatalf("SearchCounts failed: %+v err=%v", counts, err)
	}

	act, err := c.GetActivity(ctx, "alice", "notes", ActivityQuery{
		Author:    "Alice",
		Since:     "2026-01-01",
		Before:    "2026-02-01",
		Limit:     25,
		Assistant: "last",
	})
	if err != nil || gotActivitySchema != "4" || !act.HasMore || act.NextCursor != "cur-2" {
		t.Fatalf("GetActivity failed: schema=%q page=%+v err=%v", gotActivitySchema, act, err)
	}

	monthRaw, err := c.GetMonthReport(ctx, "acme", "2026-01")
	if err != nil || !strings.Contains(string(monthRaw), "ready") {
		t.Fatalf("GetMonthReport failed: raw=%s err=%v", string(monthRaw), err)
	}
	missingMonth, err := c.GetMonthReport(ctx, "acme", "2025-01")
	if err != nil || missingMonth != nil {
		t.Fatalf("expected (nil, nil) for 404 month report, got raw=%s err=%v", string(missingMonth), err)
	}
	rebuilt, err := c.BuildMonthReport(ctx, "acme", "2026-01")
	if err != nil || !strings.Contains(string(rebuilt), "rebuilt") {
		t.Fatalf("BuildMonthReport failed: raw=%s err=%v", string(rebuilt), err)
	}
	authored, err := c.PutMonthAuthored(ctx, "acme", "2026-01", "repo-1", "v1", "Summary text", []string{"s1"})
	if err != nil || !strings.Contains(string(authored), "saved") {
		t.Fatalf("PutMonthAuthored failed: raw=%s err=%v", string(authored), err)
	}

	agents, err := c.GetAgentsForRepo(ctx, "github.com/acme/app")
	if err != nil || len(agents) != 1 || agents[0].Name != "app-agent" {
		t.Fatalf("GetAgentsForRepo failed: %+v err=%v", agents, err)
	}

	snap, err := c.GetSecretAllowances(ctx, "alice", "notes", "agent-1")
	if err != nil || snap.Revision != 3 || len(snap.Decisions) != 1 {
		t.Fatalf("GetSecretAllowances failed: %+v err=%v", snap, err)
	}
	chResp, err := c.SetSecretAllowances(ctx, "alice", "notes", SecretPolicyChange{
		ExpectedAgentID:  "agent-1",
		ExpectedRevision: 3,
		Action:           "allow",
		ValueIdentity:    "sha256-v1:" + strings.Repeat("f", 64),
		Reason:           "test fixture",
	})
	if err != nil || chResp.Revision != 4 || chResp.Decision.ID != "dec-2" {
		t.Fatalf("SetSecretAllowances failed: %+v err=%v", chResp, err)
	}

	cfg, err := c.GetHubConfig(ctx)
	if err != nil || cfg.EffectivePushLimits().MaxNewCommits != 1024 || !cfg.Capabilities.PublicationPlannedRefs {
		t.Fatalf("GetHubConfig failed: %+v err=%v", cfg, err)
	}
	ver, err := c.GetCLIVersion(ctx)
	if err != nil || ver.Version != "1.2.3" || ver.Tag != "v1.2.3" {
		t.Fatalf("GetCLIVersion failed: %+v err=%v", ver, err)
	}
	health, err := c.Health(ctx)
	if err != nil || health.Status != "ok" {
		t.Fatalf("Health failed: %+v err=%v", health, err)
	}
	loginResp, err := c.Login(ctx, "alice", "pw")
	if err != nil || loginResp.AccessToken != "at-login" {
		t.Fatalf("Login failed: %+v err=%v", loginResp, err)
	}
	if err := c.Logout(ctx); err != nil {
		t.Fatalf("Logout failed: %v", err)
	}
}

func TestPeerDeviceControlPlane(t *testing.T) {
	ctx := context.Background()
	var renewAuthHeader string
	var revoked bool

	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/peer/devices":
			var req PeerDeviceEnrollment
			_ = json.NewDecoder(r.Body).Decode(&req)
			_ = json.NewEncoder(w).Encode(PeerDeviceCredential{
				Device: PeerDevice{
					ID:              "dev-1",
					Owner:           PeerPrincipal{Issuer: "https://hub.example", Subject: "acc-1"},
					MachineID:       req.MachineID,
					DisplayName:     req.DisplayName,
					Certificate:     req.Certificate,
					CredentialEpoch: 1,
				},
				Token: "dev-secret-1",
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/peer/controllers":
			var req PeerDeviceEnrollment
			_ = json.NewDecoder(r.Body).Decode(&req)
			_ = json.NewEncoder(w).Encode(PeerDeviceCredential{
				Device: PeerDevice{ID: "ctrl-1", MachineID: req.MachineID, DisplayName: req.DisplayName},
				Token:  "ctrl-secret-1",
			})
		case r.Method == http.MethodPut && r.URL.Path == "/api/peer/devices/dev-1/activity":
			_ = json.NewEncoder(w).Encode(DeviceActivityReportAnswer{
				NextReportSeconds: 30,
				Sharing:           true,
				AcceptsAgentID:    true,
			})
		case r.Method == http.MethodPut && r.URL.Path == "/api/peer/controllers/me":
			renewAuthHeader = r.Header.Get("Authorization")
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		case r.Method == http.MethodGet && r.URL.Path == "/api/peer/devices":
			if r.URL.Query().Get("after") != "cursor-1" {
				t.Errorf("unexpected after cursor: %s", r.URL.RawQuery)
			}
			_ = json.NewEncoder(w).Encode(PeerDevicePage{
				Devices: []PeerDevicePresence{
					{Device: PeerDevice{ID: "dev-1", DisplayName: "Workstation"}, Online: true},
				},
				NextCursor: "cursor-2",
			})
		case r.Method == http.MethodPatch && r.URL.Path == "/api/peer/devices/dev-1":
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		case r.Method == http.MethodDelete && r.URL.Path == "/api/peer/devices/dev-1":
			revoked = true
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPut && r.URL.Path == "/api/peer/devices/dev-1/workspace":
			_ = json.NewEncoder(w).Encode(DeviceWorkspace{ID: "ws-1"})
		default:
			http.NotFound(w, r)
		}
	}, "acct-tok")

	enroll := PeerDeviceEnrollment{
		MachineID:   "mach-1",
		DisplayName: "Workstation",
		Certificate: PeerCertificate{Algorithm: "ed25519", PublicKey: "pk-1"},
	}
	devCred, err := c.RegisterPeerDevice(ctx, enroll)
	if err != nil || devCred.Device.ID != "dev-1" || devCred.Token != "dev-secret-1" {
		t.Fatalf("RegisterPeerDevice failed: %+v err=%v", devCred, err)
	}
	ctrlCred, err := c.RegisterPeerController(ctx, enroll)
	if err != nil || ctrlCred.Device.ID != "ctrl-1" {
		t.Fatalf("RegisterPeerController failed: %+v err=%v", ctrlCred, err)
	}
	hb, err := c.HeartbeatPeerDevice(ctx, "dev-1", []ReportedSession{
		{SessionID: "s1", ProjectID: "proj-1", Runtime: "codex", Status: "running", LastActivityAt: "2026-12-15T00:00:00Z"},
	})
	if err != nil || hb.NextReportSeconds != 30 || !hb.Sharing || !hb.AcceptsAgentID {
		t.Fatalf("HeartbeatPeerDevice failed: %+v err=%v", hb, err)
	}
	if err := c.RenewPeerController(ctx, "ctrl-secret-1"); err != nil {
		t.Fatalf("RenewPeerController failed: %v", err)
	}
	if renewAuthHeader != "Bearer ctrl-secret-1" {
		t.Fatalf("expected controller device token auth header, got %q", renewAuthHeader)
	}
	page, err := c.ListPeerDevices(ctx, "cursor-1")
	if err != nil || len(page.Devices) != 1 || !page.Devices[0].Online || page.NextCursor != "cursor-2" {
		t.Fatalf("ListPeerDevices failed: %+v err=%v", page, err)
	}
	if err := c.RenamePeerDevice(ctx, "dev-1", "New Name"); err != nil {
		t.Fatalf("RenamePeerDevice failed: %v", err)
	}
	ws, err := c.SetDeviceWorkspace(ctx, "dev-1", "default")
	if err != nil || ws.ID != "ws-1" {
		t.Fatalf("SetDeviceWorkspace failed: %+v err=%v", ws, err)
	}
	if err := c.RevokePeerDevice(ctx, "dev-1"); err != nil || !revoked {
		t.Fatalf("RevokePeerDevice failed: revoked=%v err=%v", revoked, err)
	}
}

func TestLFSBatchUploadDownloadAndPointers(t *testing.T) {
	ctx := context.Background()
	payload := []byte("hello pure-go git lfs object payload!")
	sum := sha256.Sum256(payload)
	oid := hex.EncodeToString(sum[:])
	size := int64(len(payload))

	existingPayload := []byte("already-on-server")
	existingSum := sha256.Sum256(existingPayload)
	existingOID := hex.EncodeToString(existingSum[:])
	existingSize := int64(len(existingPayload))

	// Pointer format + parse round-trip.
	ptrText, err := FormatLFSPointer(oid, size)
	if err != nil {
		t.Fatalf("FormatLFSPointer failed: %v", err)
	}
	parsedSpec, err := ParseLFSPointer([]byte(ptrText))
	if err != nil || parsedSpec.OID != oid || parsedSpec.Size != size {
		t.Fatalf("ParseLFSPointer mismatch: got %+v err=%v", parsedSpec, err)
	}

	var uploadedBytes []byte
	var verifyCalled bool
	var corruptDownload bool
	var srvURL string

	c, srv := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/alice/notes.git/info/lfs/objects/batch":
			if r.Header.Get("Accept") != LFSMediaType || r.Header.Get("Content-Type") != LFSMediaType {
				t.Errorf("unexpected LFS headers: Accept=%q Content-Type=%q", r.Header.Get("Accept"), r.Header.Get("Content-Type"))
			}
			if r.Header.Get(ExpectedAgentIDHeader) != "agent-lfs-1" {
				t.Errorf("missing %s header", ExpectedAgentIDHeader)
			}
			var req LFSBatchRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Errorf("decode LFS batch: %v", err)
			}
			resp := LFSBatchResponse{Transfer: "basic", HashAlgo: "sha256"}
			for _, obj := range req.Objects {
				item := LFSBatchObject{OID: obj.OID, Size: obj.Size}
				switch req.Operation {
				case "upload":
					if obj.OID == oid {
						item.Actions = map[string]LFSAction{
							"upload": {
								Href:   srvURL + "/lfs-store/" + obj.OID,
								Header: map[string]string{"X-Upload-Token": "up-1"},
							},
							"verify": {
								Href:   srvURL + "/lfs-verify",
								Header: map[string]string{"X-Verify-Token": "ver-1"},
							},
						}
					}
				case "download":
					item.Actions = map[string]LFSAction{
						"download": {
							Href:   srvURL + "/lfs-store/" + obj.OID,
							Header: map[string]string{"X-Download-Token": "dl-1"},
						},
					}
				}
				resp.Objects = append(resp.Objects, item)
			}
			w.Header().Set("Content-Type", LFSMediaType)
			_ = json.NewEncoder(w).Encode(resp)

		case r.Method == http.MethodPut && r.URL.Path == "/lfs-store/"+oid:
			if r.Header.Get("X-Upload-Token") != "up-1" {
				t.Errorf("missing upload action header")
			}
			b, _ := io.ReadAll(r.Body)
			uploadedBytes = b
			w.WriteHeader(http.StatusOK)

		case r.Method == http.MethodPost && r.URL.Path == "/lfs-verify":
			if r.Header.Get("X-Verify-Token") != "ver-1" {
				t.Errorf("missing verify action header")
			}
			verifyCalled = true
			w.WriteHeader(http.StatusOK)

		case r.Method == http.MethodGet && r.URL.Path == "/lfs-store/"+oid:
			if r.Header.Get("X-Download-Token") != "dl-1" {
				t.Errorf("missing download action header")
			}
			if corruptDownload {
				bad := append([]byte(nil), uploadedBytes...)
				bad[0] ^= 0xff
				_, _ = w.Write(bad)
				return
			}
			_, _ = w.Write(uploadedBytes)

		default:
			http.NotFound(w, r)
		}
	}, "lfs-tok")
	srvURL = srv.URL

	// 1. MissingLFSUploads identifies only the missing object.
	missing, err := c.MissingLFSUploads(ctx, "alice", "notes", []LFSObjectSpec{
		{OID: oid, Size: size},
		{OID: existingOID, Size: existingSize},
	}, "agent-lfs-1")
	if err != nil || len(missing) != 1 || missing[0].OID != oid {
		t.Fatalf("MissingLFSUploads failed: missing=%+v err=%v", missing, err)
	}

	// 2. Upload new object (PUT + verify).
	if err := c.LFSUploadObject(ctx, "alice", "notes", oid, size, bytes.NewReader(payload), "agent-lfs-1"); err != nil {
		t.Fatalf("LFSUploadObject failed: %v", err)
	}
	if !bytes.Equal(uploadedBytes, payload) || !verifyCalled {
		t.Fatalf("expected payload uploaded and verified, got len=%d verify=%v", len(uploadedBytes), verifyCalled)
	}

	// 3. Upload already-present object succeeds as no-op.
	if err := c.LFSUploadObject(ctx, "alice", "notes", existingOID, existingSize, bytes.NewReader(existingPayload), "agent-lfs-1"); err != nil {
		t.Fatalf("LFSUploadObject (already present) failed: %v", err)
	}

	// 4. Download object with SHA-256 and size verification.
	var dst bytes.Buffer
	n, err := c.LFSDownloadObject(ctx, "alice", "notes", oid, size, &dst, "agent-lfs-1")
	if err != nil || n != size || !bytes.Equal(dst.Bytes(), payload) {
		t.Fatalf("LFSDownloadObject failed: n=%d err=%v", n, err)
	}

	// 5. Corrupted download payload fails digest verification.
	corruptDownload = true
	dst.Reset()
	if _, err := c.LFSDownloadObject(ctx, "alice", "notes", oid, size, &dst, "agent-lfs-1"); err == nil || !strings.Contains(err.Error(), "digest mismatch") {
		t.Fatalf("expected digest mismatch error, got %v", err)
	}
}
