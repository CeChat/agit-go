package hub

import (
	"context"
	"encoding/json"
	"errors"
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
