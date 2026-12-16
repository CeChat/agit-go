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

// gitAuthEnv returns git config environment variables needed to authenticate
// with the Hub when a bearer token is configured, avoiding secrets in argv.
func (c *Client) gitAuthEnv() []string {
	cred := c.Credential()
	if cred == nil {
		return nil
	}
	tok := strings.TrimSpace(cred.AccessToken)
	if tok == "" {
		return nil
	}
	return []string{
		"GIT_CONFIG_COUNT=1",
		"GIT_CONFIG_KEY_0=http.extraHeader",
		"GIT_CONFIG_VALUE_0=Authorization: Bearer " + tok,
	}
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
	_, err := infra.RunGitWithEnv(ctx, repoDir, c.gitAuthEnv(), gitArgs...)
	if err != nil && isGitAuthError(err) {
		cred := c.Credential()
		if cred != nil && strings.TrimSpace(cred.RefreshToken) != "" {
			if _, rerr := c.RefreshAccessToken(ctx); rerr == nil {
				_, err = infra.RunGitWithEnv(ctx, repoDir, c.gitAuthEnv(), gitArgs...)
			}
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
	return c.runAuthenticatedGit(ctx, "", "clone", "--", c.RepoGitURL(owner, name), destDir)
}

// Fetch runs git fetch against remote in repoDir with Hub bearer authentication when configured.
func (c *Client) Fetch(ctx context.Context, repoDir, remote string) error {
	if strings.TrimSpace(repoDir) == "" {
		return errors.New("repository directory is required")
	}
	remote = strings.TrimSpace(remote)
	if remote == "" {
		remote = "origin"
	}
	if strings.HasPrefix(remote, "-") {
		return fmt.Errorf("invalid git remote %q: must not start with '-'", remote)
	}
	return c.runAuthenticatedGit(ctx, repoDir, "fetch", "--", remote)
}

// FetchPR verifies PR metadata via GetPR and fetches refs/pr/{id} into local ref refs/agit-pr/{id}.
func (c *Client) FetchPR(ctx context.Context, repoDir, remote string, id uint64) (*PR, error) {
	if id == 0 {
		return nil, errors.New("PR id must be > 0")
	}
	if strings.TrimSpace(repoDir) == "" {
		return nil, errors.New("repository directory is required")
	}
	remote = strings.TrimSpace(remote)
	if remote == "" {
		remote = "origin"
	}
	if strings.HasPrefix(remote, "-") {
		return nil, fmt.Errorf("invalid git remote %q: must not start with '-'", remote)
	}
	pr, err := c.GetPR(ctx, id)
	if err != nil {
		return nil, err
	}
	refspec := fmt.Sprintf("+refs/pr/%d:refs/agit-pr/%d", id, id)
	if err := c.runAuthenticatedGit(ctx, repoDir, "fetch", "--", remote, refspec); err != nil {
		return nil, err
	}
	return pr, nil
}

// Push runs git push against remote (with optional refspec) in repoDir with Hub bearer authentication.
func (c *Client) Push(ctx context.Context, repoDir, remote, refspec string) error {
	if strings.TrimSpace(repoDir) == "" {
		return errors.New("repository directory is required")
	}
	remote = strings.TrimSpace(remote)
	if remote == "" {
		remote = "origin"
	}
	if strings.HasPrefix(remote, "-") {
		return fmt.Errorf("invalid git remote %q: must not start with '-'", remote)
	}
	refspec = strings.TrimSpace(refspec)
	if refspec != "" && strings.HasPrefix(refspec, "-") {
		return fmt.Errorf("invalid git refspec %q: must not start with '-'", refspec)
	}
	gitArgs := []string{"push", "--", remote}
	if refspec != "" {
		gitArgs = append(gitArgs, refspec)
	}
	return c.runAuthenticatedGit(ctx, repoDir, gitArgs...)
}
