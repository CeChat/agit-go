package install

import (
	"errors"
	"testing"

	"github.com/CeChat/agit-go/internal/adapter"
)

type failingInstallAdapter struct {
	mockAdapter
}

func (f *failingInstallAdapter) Install(*adapter.Session, []byte, string, string) (*adapter.Installed, error) {
	return nil, errors.New("disk full")
}

func TestInstallSession_ErrorPaths(t *testing.T) {
	if _, err := InstallSession("   ", &adapter.Session{ID: "s1"}, nil, "", ""); err == nil {
		t.Error("InstallSession(empty runtime) expected error")
	}
	if _, err := InstallSession("mock-omp", nil, nil, "", ""); err == nil {
		t.Error("InstallSession(nil session) expected error")
	}

	adapter.Register(adapter.RuntimeRegistration{
		ID:    "mock-fail-install",
		Label: "Mock Fail Install",
		Create: func() adapter.Adapter {
			return &failingInstallAdapter{mockAdapter: mockAdapter{id: "mock-fail-install", canRender: true}}
		},
	})
	sess := &adapter.Session{ID: "s2", Runtime: "mock-fail-install", Cwd: "/tmp"}
	if _, err := InstallSession("mock-fail-install", sess, nil, "", ""); err == nil {
		t.Error("InstallSession(adapter error) expected error")
	}
}
