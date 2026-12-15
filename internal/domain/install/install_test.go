package install

import (
	"testing"

	"github.com/CeChat/agit-go/internal/adapter"
)

type mockAdapter struct {
	id        string
	canRender bool
	gotSource string
	gotCwd    string
	gotRawLen int
}

func (m *mockAdapter) ID() string        { return m.id }
func (m *mockAdapter) Label() string     { return "Mock " + m.id }
func (m *mockAdapter) Aliases() []string { return []string{m.id + "-alias"} }
func (m *mockAdapter) Capabilities() adapter.Capability {
	return adapter.Capability{CanRender: m.canRender}
}
func (m *mockAdapter) Discover() ([]adapter.SessionRef, error)             { return nil, nil }
func (m *mockAdapter) Locate(string) (string, error)                       { return "", nil }
func (m *mockAdapter) Parse([]byte) (*adapter.Session, error)              { return nil, nil }
func (m *mockAdapter) Render(*adapter.Session) ([]byte, error)             { return []byte("rendered"), nil }
func (m *mockAdapter) RecordClass(map[string]any) adapter.RecordClass      { return adapter.RecordUnknown }
func (m *mockAdapter) StartCommand(string) string                          { return "" }
func (m *mockAdapter) ResumeCommand(string, string, string, string) string { return "" }
func (m *mockAdapter) SkillDir() (string, error)                           { return "", nil }
func (m *mockAdapter) Install(s *adapter.Session, raw []byte, sourceRuntime, cwd string) (*adapter.Installed, error) {
	m.gotSource = sourceRuntime
	m.gotCwd = cwd
	m.gotRawLen = len(raw)
	return &adapter.Installed{
		Runtime:   m.id,
		SessionID: s.ID,
		Path:      "/installed/" + m.id + "/" + s.ID + ".jsonl",
		Cwd:       cwd,
	}, nil
}

func TestInstallSession(t *testing.T) {
	var lastMock *mockAdapter
	adapter.Register(adapter.RuntimeRegistration{
		ID:      "mock-omp",
		Label:   "Mock OMP",
		Aliases: []string{"mock-omp-alias"},
		Create: func() adapter.Adapter {
			lastMock = &mockAdapter{id: "mock-omp", canRender: true}
			return lastMock
		},
	})
	adapter.Register(adapter.RuntimeRegistration{
		ID:    "mock-norender",
		Label: "Mock NoRender",
		Create: func() adapter.Adapter {
			return &mockAdapter{id: "mock-norender", canRender: false}
		},
	})

	sess := &adapter.Session{
		ID:      "sess-99",
		Runtime: "mock-omp",
		Cwd:     "/repo/cwd",
	}

	// Same-runtime install via alias with fallback sourceRuntime and cwd.
	res, err := InstallSession("mock-omp-alias", sess, []byte("raw-bytes"), "", "")
	if err != nil {
		t.Fatalf("InstallSession failed: %v", err)
	}
	if res.Runtime != "mock-omp" || res.SessionID != "sess-99" || res.Cwd != "/repo/cwd" {
		t.Fatalf("unexpected Installed: %+v", res)
	}
	if lastMock.gotSource != "mock-omp" || lastMock.gotCwd != "/repo/cwd" || lastMock.gotRawLen != 9 {
		t.Fatalf("mock args mismatch: source=%q cwd=%q rawLen=%d", lastMock.gotSource, lastMock.gotCwd, lastMock.gotRawLen)
	}

	// Cross-runtime install into a non-rendering adapter must fail.
	if _, err := InstallSession("mock-norender", sess, nil, "mock-omp", "/override"); err == nil {
		t.Fatalf("expected error for cross-runtime install on non-rendering adapter")
	}

	// Unknown runtime must fail.
	if _, err := InstallSession("does-not-exist", sess, nil, "", ""); err == nil {
		t.Fatalf("expected error for unknown runtime")
	}
}
