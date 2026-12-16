package hub

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Git LFS protocol constants.
const (
	LFSMediaType       = "application/vnd.git-lfs+json"
	LFSVersionURL      = "https://git-lfs.github.com/spec/v1"
	LFSMaxBatchObjects = 100
)

// LFSObjectSpec identifies a Git LFS object by its SHA-256 OID and byte size.
type LFSObjectSpec struct {
	OID  string `json:"oid"`
	Size int64  `json:"size"`
}

// Validate checks that the LFS object OID is a 64-char lowercase hex SHA-256 and size is non-negative.
func (o LFSObjectSpec) Validate() error {
	if len(o.OID) != 64 {
		return fmt.Errorf("invalid LFS oid %q: expected 64 lowercase hex characters", o.OID)
	}
	for i := 0; i < len(o.OID); i++ {
		ch := o.OID[i]
		if !((ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f')) {
			return fmt.Errorf("invalid LFS oid %q: expected 64 lowercase hex characters", o.OID)
		}
	}
	if o.Size < 0 {
		return fmt.Errorf("invalid LFS object size %d", o.Size)
	}
	return nil
}

// LFSBatchRequest is the request payload for POST /{owner}/{name}.git/info/lfs/objects/batch.
type LFSBatchRequest struct {
	Operation string          `json:"operation"` // "download" or "upload"
	Transfers []string        `json:"transfers,omitempty"`
	Objects   []LFSObjectSpec `json:"objects"`
	HashAlgo  string          `json:"hash_algo,omitempty"`
}

// LFSAction describes a single transfer or verification action returned by the LFS Batch API.
type LFSAction struct {
	Href      string            `json:"href"`
	Header    map[string]string `json:"header,omitempty"`
	ExpiresIn int               `json:"expires_in,omitempty"`
	ExpiresAt string            `json:"expires_at,omitempty"`
}

// LFSObjectError describes a per-object error returned inside an LFS Batch API response.
type LFSObjectError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// LFSBatchObject describes one object entry in an LFS Batch API response.
type LFSBatchObject struct {
	OID           string               `json:"oid"`
	Size          int64                `json:"size"`
	Authenticated bool                 `json:"authenticated,omitempty"`
	Actions       map[string]LFSAction `json:"actions,omitempty"`
	Error         *LFSObjectError      `json:"error,omitempty"`
}

// LFSBatchResponse is the response payload from POST /{owner}/{name}.git/info/lfs/objects/batch.
type LFSBatchResponse struct {
	Transfer string           `json:"transfer,omitempty"`
	HashAlgo string           `json:"hash_algo,omitempty"`
	Objects  []LFSBatchObject `json:"objects"`
}

// FormatLFSPointer formats a canonical Git LFS v1 pointer file.
func FormatLFSPointer(oid string, size int64) (string, error) {
	spec := LFSObjectSpec{OID: oid, Size: size}
	if err := spec.Validate(); err != nil {
		return "", err
	}
	return fmt.Sprintf("version %s\noid sha256:%s\nsize %d\n", LFSVersionURL, oid, size), nil
}

// ParseLFSPointer parses a Git LFS v1 pointer file into an LFSObjectSpec.
func ParseLFSPointer(data []byte) (LFSObjectSpec, error) {
	var (
		hasVersion bool
		oid        string
		size       int64 = -1
	)
	for _, rawLine := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		k, v, ok := strings.Cut(line, " ")
		if !ok {
			return LFSObjectSpec{}, fmt.Errorf("malformed LFS pointer line %q", line)
		}
		switch k {
		case "version":
			if v != LFSVersionURL {
				return LFSObjectSpec{}, fmt.Errorf("unsupported LFS pointer version %q", v)
			}
			hasVersion = true
		case "oid":
			hexOID, ok := strings.CutPrefix(v, "sha256:")
			if !ok {
				return LFSObjectSpec{}, fmt.Errorf("unsupported LFS pointer oid %q", v)
			}
			oid = hexOID
		case "size":
			n, err := strconv.ParseInt(v, 10, 64)
			if err != nil {
				return LFSObjectSpec{}, fmt.Errorf("invalid LFS pointer size %q: %w", v, err)
			}
			size = n
		}
	}
	if !hasVersion {
		return LFSObjectSpec{}, errors.New("LFS pointer missing version")
	}
	spec := LFSObjectSpec{OID: oid, Size: size}
	if err := spec.Validate(); err != nil {
		return LFSObjectSpec{}, err
	}
	return spec, nil
}

// RepoLFSBatchURL returns the Git LFS Batch API endpoint URL for owner/name on this Hub.
func (c *Client) RepoLFSBatchURL(owner, name string) string {
	return fmt.Sprintf("%s/%s/%s.git/info/lfs/objects/batch", c.baseURL, url.PathEscape(owner), url.PathEscape(name))
}

// LFSBatch calls POST /{owner}/{name}.git/info/lfs/objects/batch using pure Go net/http.
func (c *Client) LFSBatch(ctx context.Context, owner, name string, req LFSBatchRequest, expectedAgentID string) (*LFSBatchResponse, error) {
	if err := validateRepoCoords(owner, name); err != nil {
		return nil, err
	}
	op := strings.ToLower(strings.TrimSpace(req.Operation))
	if op != "upload" && op != "download" {
		return nil, fmt.Errorf("invalid LFS batch operation %q: must be \"upload\" or \"download\"", req.Operation)
	}
	if len(req.Objects) == 0 {
		return nil, errors.New("LFS batch requires at least one object")
	}
	seen := make(map[string]struct{}, len(req.Objects))
	for _, obj := range req.Objects {
		if err := obj.Validate(); err != nil {
			return nil, err
		}
		if _, dup := seen[obj.OID]; dup {
			return nil, fmt.Errorf("duplicate LFS object identity %q", obj.OID)
		}
		seen[obj.OID] = struct{}{}
	}
	wire := LFSBatchRequest{
		Operation: op,
		Transfers: req.Transfers,
		Objects:   req.Objects,
		HashAlgo:  req.HashAlgo,
	}
	if len(wire.Transfers) == 0 {
		wire.Transfers = []string{"basic"}
	}
	if strings.TrimSpace(wire.HashAlgo) == "" {
		wire.HashAlgo = "sha256"
	}

	path := fmt.Sprintf("/%s/%s.git/info/lfs/objects/batch", url.PathEscape(owner), url.PathEscape(name))
	hdrs := map[string]string{
		"Accept":       LFSMediaType,
		"Content-Type": LFSMediaType,
	}
	if strings.TrimSpace(expectedAgentID) != "" {
		hdrs[ExpectedAgentIDHeader] = expectedAgentID
	}

	var out LFSBatchResponse
	if _, _, err := c.doJSONWithOptions(ctx, http.MethodPost, path, wire, &out, true, hdrs, "", true); err != nil {
		return nil, err
	}
	if out.Transfer != "" && out.Transfer != "basic" {
		return nil, fmt.Errorf("unsupported LFS batch transfer %q", out.Transfer)
	}
	if out.HashAlgo != "" && out.HashAlgo != "sha256" {
		return nil, fmt.Errorf("unsupported LFS batch hash_algo %q", out.HashAlgo)
	}
	return &out, nil
}

// MissingLFSUploads checks which objects in objects need to be uploaded to owner/name,
// chunking requests into batches of LFSMaxBatchObjects matching upstream Rust.
func (c *Client) MissingLFSUploads(ctx context.Context, owner, name string, objects []LFSObjectSpec, expectedAgentID string) ([]LFSObjectSpec, error) {
	if len(objects) == 0 {
		return nil, nil
	}
	var missing []LFSObjectSpec
	for start := 0; start < len(objects); start += LFSMaxBatchObjects {
		end := start + LFSMaxBatchObjects
		if end > len(objects) {
			end = len(objects)
		}
		chunk := objects[start:end]
		expected := make(map[string]LFSObjectSpec, len(chunk))
		for _, obj := range chunk {
			expected[obj.OID] = obj
		}
		resp, err := c.LFSBatch(ctx, owner, name, LFSBatchRequest{
			Operation: "upload",
			Transfers: []string{"basic"},
			Objects:   chunk,
			HashAlgo:  "sha256",
		}, expectedAgentID)
		if err != nil {
			return nil, err
		}
		for _, item := range resp.Objects {
			spec, ok := expected[item.OID]
			if !ok {
				return nil, fmt.Errorf("unexpected or duplicate LFS batch object %q", item.OID)
			}
			delete(expected, item.OID)
			if item.Size != spec.Size {
				return nil, fmt.Errorf("LFS batch object %s size mismatch: got %d, want %d", item.OID, item.Size, spec.Size)
			}
			if item.Error != nil {
				return nil, fmt.Errorf("hub rejected LFS object %s (%d): %s", item.OID, item.Error.Code, item.Error.Message)
			}
			if len(item.Actions) > 0 {
				if _, hasUpload := item.Actions["upload"]; hasUpload {
					missing = append(missing, spec)
				}
			}
		}
		if len(expected) > 0 {
			return nil, errors.New("LFS batch response omitted requested objects")
		}
	}
	return missing, nil
}

// LFSUploadObject uploads a single LFS object via the Git LFS Batch API.
// If the server omits the "upload" action, the object already exists on the Hub and upload succeeds as a no-op.
// If a "verify" action is returned, it is invoked after the PUT completes.
func (c *Client) LFSUploadObject(ctx context.Context, owner, name, oid string, size int64, body io.Reader, expectedAgentID string) error {
	spec := LFSObjectSpec{OID: oid, Size: size}
	if err := spec.Validate(); err != nil {
		return err
	}
	if body == nil {
		return errors.New("LFS upload body is required")
	}
	batch, err := c.LFSBatch(ctx, owner, name, LFSBatchRequest{
		Operation: "upload",
		Transfers: []string{"basic"},
		Objects:   []LFSObjectSpec{spec},
		HashAlgo:  "sha256",
	}, expectedAgentID)
	if err != nil {
		return err
	}
	if len(batch.Objects) != 1 || batch.Objects[0].OID != oid {
		return fmt.Errorf("LFS upload batch response did not match object %s", oid)
	}
	obj := batch.Objects[0]
	if obj.Error != nil {
		return fmt.Errorf("LFS upload rejected for %s (%d): %s", oid, obj.Error.Code, obj.Error.Message)
	}
	uploadAction, needsUpload := obj.Actions["upload"]
	if !needsUpload {
		// Object is already stored on the server.
		return nil
	}
	if strings.TrimSpace(uploadAction.Href) == "" {
		return fmt.Errorf("LFS upload action for %s is missing href", oid)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPut, uploadAction.Href, body)
	if err != nil {
		return fmt.Errorf("build LFS upload request: %w", err)
	}
	req.ContentLength = size
	req.Header.Set("User-Agent", "agit-go/1.0")
	req.Header.Set("Content-Type", "application/octet-stream")
	for k, v := range uploadAction.Header {
		req.Header.Set(k, v)
	}
	if req.Header.Get("Authorization") == "" && strings.HasPrefix(uploadAction.Href, c.baseURL) {
		if cred := c.Credential(); cred != nil && strings.TrimSpace(cred.AccessToken) != "" {
			req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(cred.AccessToken))
		}
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("LFS PUT %s: %w", oid, err)
	}
	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyBytes))
	_ = resp.Body.Close()
	if readErr != nil {
		return fmt.Errorf("read LFS upload response: %w", readErr)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return c.parseAPIError(resp.StatusCode, raw)
	}

	if verifyAction, hasVerify := obj.Actions["verify"]; hasVerify && strings.TrimSpace(verifyAction.Href) != "" {
		payload, err := json.Marshal(spec)
		if err != nil {
			return fmt.Errorf("marshal LFS verify payload: %w", err)
		}
		vreq, err := http.NewRequestWithContext(ctx, http.MethodPost, verifyAction.Href, bytes.NewReader(payload))
		if err != nil {
			return fmt.Errorf("build LFS verify request: %w", err)
		}
		vreq.Header.Set("User-Agent", "agit-go/1.0")
		vreq.Header.Set("Accept", LFSMediaType)
		vreq.Header.Set("Content-Type", LFSMediaType)
		for k, v := range verifyAction.Header {
			vreq.Header.Set(k, v)
		}
		vresp, err := c.httpClient.Do(vreq)
		if err != nil {
			return fmt.Errorf("LFS verify %s: %w", oid, err)
		}
		vraw, vreadErr := io.ReadAll(io.LimitReader(vresp.Body, maxErrorBodyBytes))
		_ = vresp.Body.Close()
		if vreadErr != nil {
			return fmt.Errorf("read LFS verify response: %w", vreadErr)
		}
		if vresp.StatusCode < 200 || vresp.StatusCode >= 300 {
			return c.parseAPIError(vresp.StatusCode, vraw)
		}
	}
	return nil
}

// LFSDownloadObject downloads a single LFS object via the Git LFS Batch API into dst,
// verifying both the exact byte length and SHA-256 digest against oid and size.
func (c *Client) LFSDownloadObject(ctx context.Context, owner, name, oid string, size int64, dst io.Writer, expectedAgentID string) (int64, error) {
	spec := LFSObjectSpec{OID: oid, Size: size}
	if err := spec.Validate(); err != nil {
		return 0, err
	}
	if dst == nil {
		return 0, errors.New("LFS download destination writer is required")
	}
	batch, err := c.LFSBatch(ctx, owner, name, LFSBatchRequest{
		Operation: "download",
		Transfers: []string{"basic"},
		Objects:   []LFSObjectSpec{spec},
		HashAlgo:  "sha256",
	}, expectedAgentID)
	if err != nil {
		return 0, err
	}
	if len(batch.Objects) != 1 || batch.Objects[0].OID != oid {
		return 0, fmt.Errorf("LFS download batch response did not match object %s", oid)
	}
	obj := batch.Objects[0]
	if obj.Error != nil {
		return 0, fmt.Errorf("LFS download rejected for %s (%d): %s", oid, obj.Error.Code, obj.Error.Message)
	}
	dlAction, ok := obj.Actions["download"]
	if !ok || strings.TrimSpace(dlAction.Href) == "" {
		return 0, fmt.Errorf("LFS download action missing for %s", oid)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, dlAction.Href, nil)
	if err != nil {
		return 0, fmt.Errorf("build LFS download request: %w", err)
	}
	req.Header.Set("User-Agent", "agit-go/1.0")
	for k, v := range dlAction.Header {
		req.Header.Set(k, v)
	}
	if req.Header.Get("Authorization") == "" && strings.HasPrefix(dlAction.Href, c.baseURL) {
		if cred := c.Credential(); cred != nil && strings.TrimSpace(cred.AccessToken) != "" {
			req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(cred.AccessToken))
		}
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return 0, fmt.Errorf("LFS GET %s: %w", oid, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyBytes))
		return 0, c.parseAPIError(resp.StatusCode, raw)
	}

	hasher := sha256.New()
	limited := io.LimitReader(resp.Body, size+1)
	n, err := io.Copy(io.MultiWriter(dst, hasher), limited)
	if err != nil {
		return n, fmt.Errorf("stream LFS object %s: %w", oid, err)
	}
	if n != size {
		return n, fmt.Errorf("LFS object %s size mismatch: got %d bytes, expected %d", oid, n, size)
	}
	gotOID := hex.EncodeToString(hasher.Sum(nil))
	if gotOID != oid {
		return n, fmt.Errorf("LFS object digest mismatch: got %s, expected %s", gotOID, oid)
	}
	return n, nil
}

// ensure time import is used if needed for future expiry checks
var _ = time.RFC3339
