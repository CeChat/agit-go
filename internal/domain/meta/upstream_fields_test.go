package meta

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSessionMeta_UpstreamPrivacyCommitterForkAndCwdState(t *testing.T) {
	m := NewV1("agit-"+strings.Repeat("a", 40), "claude-code", "/workspace/demo")
	m.SessionPrivacy = &SessionPrivacy{
		Scheme:         SchemeSessionOwnerV2,
		OwnerID:        "user-123",
		RepositoryID:   "repo-456",
		ConfigRevision: 2,
		ViewingKeyID:   "vk-1",
	}
	m.CommitterAccount = &AccountIdentity{
		Hub:       "hub.agent-git.dev",
		AccountID: "acct-789",
		Handle:    "alice",
	}
	m.ForkOrigin = &ForkOrigin{
		Repository:    "alice/upstream",
		SourceRef:     "alice/upstream@main#4",
		SourceCommit:  strings.Repeat("b", 40),
		SourceSession: "agit-" + strings.Repeat("c", 40),
		Turn:          4,
	}
	m.CwdState = &CwdState{
		Origin:     "https://github.com/alice/demo.git",
		Head:       strings.Repeat("d", 40),
		Branch:     "main",
		Worktree:   WorktreeDirty,
		Staged:     1,
		Unstaged:   2,
		Untracked:  3,
		Conflicted: 0,
	}

	raw, err := MarshalV1(m)
	if err != nil {
		t.Fatalf("MarshalV1: %v", err)
	}
	var decoded SessionMeta
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if decoded.SessionPrivacy == nil || decoded.SessionPrivacy.Scheme != SchemeSessionOwnerV2 {
		t.Fatalf("SessionPrivacy round-trip failed: %+v", decoded.SessionPrivacy)
	}
	if decoded.CommitterAccount == nil || decoded.CommitterAccount.AccountID != "acct-789" {
		t.Fatalf("CommitterAccount round-trip failed: %+v", decoded.CommitterAccount)
	}
	if decoded.ForkOrigin == nil || decoded.ForkOrigin.Turn != 4 {
		t.Fatalf("ForkOrigin round-trip failed: %+v", decoded.ForkOrigin)
	}
	if decoded.CwdState == nil || decoded.CwdState.Worktree != WorktreeDirty {
		t.Fatalf("CwdState round-trip failed: %+v", decoded.CwdState)
	}

	// File line cannot own session_privacy or fork_origin.
	fl := NewFileLine()
	fl.SessionPrivacy = &SessionPrivacy{Scheme: SchemePlain}
	if err := Validate(fl); err == nil {
		t.Fatal("expected file line with session_privacy to fail Validate")
	}
	fl.SessionPrivacy = nil
	fl.ForkOrigin = &ForkOrigin{SourceCommit: strings.Repeat("e", 40)}
	if err := Validate(fl); err == nil {
		t.Fatal("expected file line with fork_origin to fail Validate")
	}
}
