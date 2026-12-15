// Package all registers all 16 supported runtime adapters (the 15 from agent-git + omp).
package all

import (
	"github.com/CeChat/agit-go/internal/adapter"
	"github.com/CeChat/agit-go/internal/adapter/antigravity"
	"github.com/CeChat/agit-go/internal/adapter/claudecode"
	"github.com/CeChat/agit-go/internal/adapter/codex"
	"github.com/CeChat/agit-go/internal/adapter/extra"
	"github.com/CeChat/agit-go/internal/adapter/geminicli"
	"github.com/CeChat/agit-go/internal/adapter/omp"
	"github.com/CeChat/agit-go/internal/adapter/opencode"
	"github.com/CeChat/agit-go/internal/adapter/pi"
)

// RegisterAll registers all 16 runtime adapters with the global adapter registry.
func RegisterAll() {
	adapter.Register(omp.Registration())
	adapter.Register(pi.Registration())
	adapter.Register(claudecode.Registration())
	adapter.Register(codex.Registration())
	adapter.Register(opencode.Registration())
	adapter.Register(geminicli.Registration())
	adapter.Register(antigravity.CLIRegistration())
	adapter.Register(antigravity.IDERegistration())
	for _, reg := range extra.Registrations() {
		adapter.Register(reg)
	}
}
