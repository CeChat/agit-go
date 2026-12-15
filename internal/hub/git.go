package hub

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/CeChat/agit-go/internal/infra"
)

// RepoGitURL returns the smart-HTTP Git URL for owner/name on this Hub.
func (c *Client) RepoGitURL(owner, name string) string {
	return fmt.Sprintf("%s/%s/%s.git", c.baseURL, url.PathEscape(owner), url.PathEscape(name))
}

// gitAuthArgs returns the git -c arguments needed to authenticate with the Hub
// when a bearer token is configured.
func (c *Client) gitAuthArgs() []string {
	if c.cred == nil {
		return nil
	}
	tok := strings.TrimSpace(c.cred.AccessToken)
	if tok == "" {
		return nil
	}
	return []string{"-c", "http.extraHeader=Authorization: Bearer " + tok}
}

func isGitAuthError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "could not read username") ||
		strings.Contains(msg, "authentication failed") ||
		strings.Contains(msg, "terminal prompts disabled") ||
		strings.Contains(msg, "http 401") ||
		strings.Contains(msg, "status 401") ||
		strings.Contains(msg, "401 unauthorized")
}

func (c *Client) runAuthenticatedGit(ctx context.Context, repoDir string, gitArgs ...string) error {
	_ = c.EnsureFreshToken(ctx)
	args := append(c.gitAuthArgs(), gitArgs...)
	_, err := infra.RunGit(ctx, repoDir, nil, args...)
	if err != nil && isGitAuthError(err) && c.cred != nil && strings.TrimSpace(c.cred.RefreshToken) != "" {
		if _, rerr := c.RefreshAccessToken(ctx); rerr == nil {
			args = append(c.gitAuthArgs(), gitArgs...)
			_, err = infra.RunGit(ctx, repoDir, nil, args...)
		}
	}
	return err
}

// Clone clones owner/name from the Hub into destDir using authenticated Git when credentials exist.
func (c *Client) Clone(ctx context.Context, owner, name, destDir string) error {
	if err := validateRepoCoords(owner, name); err != nil {
		return err
	}
	if strings.TrimSpace(destDir) == "" {
		return errors.New("destination directory is required")
	}
	return c.runAuthenticatedGit(ctx, "", "clone", c.RepoGitURL(owner, name), destDir)
}

// Fetch runs git fetch against remote in repoDir with Hub bearer authentication when configured.
func (c *Client) Fetch(ctx context.Context, repoDir, remote string) error {
	if strings.TrimSpace(repoDir) == "" {
		return errors.New("repository directory is required")
	}
	if strings.TrimSpace(remote) == "" {
		remote = "origin"
	}
	return c.runAuthenticatedGit(ctx, repoDir, "fetch", remote)
}

// Push runs git push against remote (with optional refspec) in repoDir with Hub bearer authentication.
func (c *Client) Push(ctx context.Context, repoDir, remote, refspec string) error {
	if strings.TrimSpace(repoDir) == "" {
		return errors.New("repository directory is required")
	}
	if strings.TrimSpace(remote) == "" {
		remote = "origin"
	}
	gitArgs := []string{"push", remote}
	if strings.TrimSpace(refspec) != "" {
		gitArgs = append(gitArgs, refspec)
	}
	return c.runAuthenticatedGit(ctx, repoDir, gitArgs...)
}
