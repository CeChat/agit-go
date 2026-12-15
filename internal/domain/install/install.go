// Package install installs normalized or native sessions into a target AI
// coding runtime using the registered adapter.
package install

import (
	"errors"
	"fmt"
	"strings"

	"github.com/CeChat/agit-go/internal/adapter"
)

// InstallSession installs a session into targetRuntime using adapter.Get(targetRuntime).
// If sourceRuntime is empty, session.Runtime is used. If cwd is empty, session.Cwd is used.
func InstallSession(targetRuntime string, session *adapter.Session, raw []byte, sourceRuntime string, cwd string) (*adapter.Installed, error) {
	if strings.TrimSpace(targetRuntime) == "" {
		return nil, errors.New("target runtime is required")
	}
	if session == nil {
		return nil, errors.New("session is required")
	}

	adp, err := adapter.Get(targetRuntime)
	if err != nil {
		return nil, fmt.Errorf("resolve target runtime %q: %w", targetRuntime, err)
	}

	src := strings.TrimSpace(sourceRuntime)
	if src == "" {
		src = strings.TrimSpace(session.Runtime)
	}
	if src != "" {
		if norm, normErr := adapter.Normalize(src); normErr == nil {
			src = norm
		}
	}

	// If converting across runtimes, require rendering capability on target.
	if !strings.EqualFold(src, adp.ID()) && !adp.Capabilities().CanRender {
		return nil, fmt.Errorf("runtime %q does not support cross-runtime rendering from %q", adp.ID(), src)
	}

	targetCwd := strings.TrimSpace(cwd)
	if targetCwd == "" {
		targetCwd = strings.TrimSpace(session.Cwd)
	}

	installed, err := adp.Install(session, raw, src, targetCwd)
	if err != nil {
		return nil, fmt.Errorf("install session into %s: %w", adp.ID(), err)
	}
	return installed, nil
}
