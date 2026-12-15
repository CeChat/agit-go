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
	"testing"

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
	if _, err := NewClient("https://hub.example.com?foo=bar"); err == nil {
		t.Fatal("expected error for hub URL with query")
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
			if q != "omp rpc" || limit != "5" {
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

	// Search
	hits, err := c.Search(ctx, "omp rpc", 5)
	if err != nil || len(hits) != 1 || hits[0].SessionID != "sess-1" {
		t.Fatalf("Search failed: err=%v hits=%+v", err, hits)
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

	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> " + logFile + "\n"
	if err := os.WriteFile(fakeGit, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake git: %v", err)
	}
	t.Setenv("AGIT_GIT_BIN", fakeGit)

	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {}, "my-secret-token")
	ctx := context.Background()

	if err := c.Clone(ctx, "alice", "demo", filepath.Join(tmpDir, "dest")); err != nil {
		t.Fatalf("Clone failed: %v", err)
	}
	if err := c.Fetch(ctx, tmpDir, "origin"); err != nil {
		t.Fatalf("Fetch failed: %v", err)
	}
	if err := c.Push(ctx, tmpDir, "origin", "HEAD:refs/heads/main"); err != nil {
		t.Fatalf("Push failed: %v", err)
	}

	raw, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatalf("read git log: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected 3 git invocations, got %d: %q", len(lines), string(raw))
	}
	for i, line := range lines {
		if !strings.Contains(line, "-c http.extraHeader=Authorization: Bearer my-secret-token") {
			t.Fatalf("invocation %d missing auth header: %q", i, line)
		}
	}
	if !strings.Contains(lines[0], "clone "+c.BaseURL()+"/alice/demo.git") {
		t.Fatalf("unexpected clone args: %q", lines[0])
	}
	if !strings.Contains(lines[1], "fetch origin") {
		t.Fatalf("unexpected fetch args: %q", lines[1])
	}
	if !strings.Contains(lines[2], "push origin HEAD:refs/heads/main") {
		t.Fatalf("unexpected push args: %q", lines[2])
	}
}
