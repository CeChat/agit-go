package rc

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/CeChat/agit-go/internal/infra"
	"github.com/CeChat/agit-go/internal/protocol"
	"github.com/google/uuid"
)

// ---------------------------------------------------------------------------
// Sources Registry ($AGIT_HOME/rc/sources.json)
// ---------------------------------------------------------------------------

type SourceRegistry struct {
	mu      sync.RWMutex
	sources map[string]protocol.RuntimeSource
}

func NewSourceRegistry() *SourceRegistry {
	r := &SourceRegistry{
		sources: make(map[string]protocol.RuntimeSource),
	}
	_ = r.Load()
	return r
}

func sourcesFilePath() (string, error) {
	home, err := infra.AgitHome()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "rc", "sources.json"), nil
}

func (r *SourceRegistry) Load() error {
	p, err := sourcesFilePath()
	if err != nil {
		return err
	}
	data, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	var list []protocol.RuntimeSource
	if err := json.Unmarshal(data, &list); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sources = make(map[string]protocol.RuntimeSource, len(list))
	for _, s := range list {
		r.sources[s.SourceID] = s
	}
	return nil
}

func (r *SourceRegistry) saveLocked() error {
	p, err := sourcesFilePath()
	if err != nil {
		return err
	}
	list := r.listLocked()
	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	return infra.WriteStateFile(p, append(data, '\n'))
}

func (r *SourceRegistry) listLocked() []protocol.RuntimeSource {
	out := make([]protocol.RuntimeSource, 0, len(r.sources))
	for _, s := range r.sources {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].SourceID < out[j].SourceID
	})
	return out
}

func (r *SourceRegistry) List() []protocol.RuntimeSource {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.listLocked()
}

func (r *SourceRegistry) Add(sourceID, runtime, homePath string) ([]protocol.RuntimeSource, error) {
	rt, err := CanonicalRuntime(runtime)
	if err != nil {
		return nil, err
	}
	homePath = strings.TrimSpace(homePath)
	if homePath == "" {
		return nil, errors.New("home_path is required")
	}
	if strings.TrimSpace(sourceID) == "" {
		sourceID = "src-" + uuid.NewString()
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	gen := uint64(1)
	if prev, ok := r.sources[sourceID]; ok {
		gen = prev.Generation + 1
	}
	r.sources[sourceID] = protocol.RuntimeSource{
		SourceID:   sourceID,
		Runtime:    rt,
		HomePath:   homePath,
		Generation: gen,
		Enabled:    true,
		UpdatedAt:  time.Now().UTC().Format(time.RFC3339Nano),
	}
	if err := r.saveLocked(); err != nil {
		return nil, err
	}
	return r.listLocked(), nil
}

func (r *SourceRegistry) Remove(sourceID string) ([]protocol.RuntimeSource, error) {
	if strings.TrimSpace(sourceID) == "" {
		return nil, errors.New("source_id is required")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.sources, sourceID)
	if err := r.saveLocked(); err != nil {
		return nil, err
	}
	return r.listLocked(), nil
}

// ---------------------------------------------------------------------------
// Cloud Enrollment & Revocation State ($AGIT_HOME/rc/cloud.json)
// ---------------------------------------------------------------------------

type CloudState struct {
	Enrolled  bool   `json:"enrolled"`
	Revoked   bool   `json:"revoked"`
	RevokedAt string `json:"revoked_at,omitempty"`
	HubURL    string `json:"hub_url,omitempty"`
	DeviceID  string `json:"device_id,omitempty"`
	Token     string `json:"token,omitempty"`
}

type CloudStore struct {
	mu    sync.RWMutex
	state CloudState
}

func NewCloudStore() *CloudStore {
	c := &CloudStore{}
	_ = c.Load()
	return c
}

func cloudFilePath() (string, error) {
	home, err := infra.AgitHome()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "rc", "cloud.json"), nil
}

func (c *CloudStore) Load() error {
	p, err := cloudFilePath()
	if err != nil {
		return err
	}
	data, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	var st CloudState
	if err := json.Unmarshal(data, &st); err != nil {
		return err
	}
	c.mu.Lock()
	c.state = st
	c.mu.Unlock()
	return nil
}

func (c *CloudStore) saveLocked() error {
	p, err := cloudFilePath()
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(c.state, "", "  ")
	if err != nil {
		return err
	}
	return infra.WriteStateFile(p, append(data, '\n'))
}

func (c *CloudStore) Get() CloudState {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.state
}

func (c *CloudStore) Enroll(hubURL, deviceID, token string) (CloudState, error) {
	hubURL = strings.TrimSpace(hubURL)
	if hubURL == "" {
		return CloudState{}, errors.New("hub_url is required")
	}
	if strings.TrimSpace(deviceID) == "" {
		deviceID = "dev-" + uuid.NewString()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.state = CloudState{
		Enrolled: true,
		Revoked:  false,
		HubURL:   hubURL,
		DeviceID: deviceID,
		Token:    token,
	}
	if err := c.saveLocked(); err != nil {
		return CloudState{}, err
	}
	return c.state, nil
}

func (c *CloudStore) Revoke(deviceID string) (CloudState, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if deviceID != "" && c.state.DeviceID != "" && c.state.DeviceID != deviceID {
		return CloudState{}, fmt.Errorf("device %q does not match enrolled device %q", deviceID, c.state.DeviceID)
	}
	if c.state.DeviceID == "" {
		c.state.DeviceID = deviceID
	}
	c.state.Enrolled = false
	c.state.Revoked = true
	c.state.Token = ""
	c.state.RevokedAt = time.Now().UTC().Format(time.RFC3339Nano)
	if err := c.saveLocked(); err != nil {
		return CloudState{}, err
	}
	return c.state, nil
}

// ---------------------------------------------------------------------------
// Landing Store ($AGIT_HOME/rc/landings.json)
// ---------------------------------------------------------------------------

type LandingStore struct {
	mu       sync.RWMutex
	landings map[string]protocol.LandResult
}

func NewLandingStore() *LandingStore {
	l := &LandingStore{
		landings: make(map[string]protocol.LandResult),
	}
	_ = l.Load()
	return l
}

func landingsFilePath() (string, error) {
	home, err := infra.AgitHome()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "rc", "landings.json"), nil
}

func (l *LandingStore) Load() error {
	p, err := landingsFilePath()
	if err != nil {
		return err
	}
	data, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	var m map[string]protocol.LandResult
	if err := json.Unmarshal(data, &m); err != nil {
		return err
	}
	l.mu.Lock()
	l.landings = m
	l.mu.Unlock()
	return nil
}

func (l *LandingStore) Land(p protocol.LandParams) (*protocol.LandResult, error) {
	if strings.TrimSpace(p.Slug) == "" || !strings.Contains(p.Slug, "/") {
		return nil, errors.New("slug must be in owner/name format")
	}
	if strings.TrimSpace(p.AgentID) == "" {
		return nil, errors.New("agent_id is required")
	}
	if strings.TrimSpace(p.Branch) == "" {
		return nil, errors.New("branch is required")
	}
	rt, err := CanonicalRuntime(p.Runtime)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Session) == "" {
		return nil, errors.New("session is required")
	}
	if strings.TrimSpace(p.Cwd) == "" {
		return nil, errors.New("cwd is required")
	}
	if (p.SourceID != "" && p.SourceGeneration == 0) || (p.SourceID == "" && p.SourceGeneration > 0) {
		return nil, errors.New("source_id and source_generation must be supplied together")
	}

	linkKey := p.Session
	if p.SourceID != "" {
		ref := protocol.NativeSourceRef{SourceID: p.SourceID, Generation: p.SourceGeneration}
		linkKey = ref.SessionRef(p.Session)
	}

	res := protocol.LandResult{
		Landed:   true,
		LinkKey:  linkKey,
		Slug:     p.Slug,
		AgentID:  p.AgentID,
		Branch:   p.Branch,
		Runtime:  rt,
		Session:  p.Session,
		Cwd:      p.Cwd,
		LandedAt: time.Now().UTC().Format(time.RFC3339Nano),
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	l.landings[linkKey] = res
	path, err := landingsFilePath()
	if err == nil {
		if data, merr := json.MarshalIndent(l.landings, "", "  "); merr == nil {
			_ = infra.WriteStateFile(path, append(data, '\n'))
		}
	}
	return &res, nil
}
