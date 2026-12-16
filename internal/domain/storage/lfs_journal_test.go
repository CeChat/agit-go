package storage

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLFSPointer_EncodeDecodeAndValidate(t *testing.T) {
	payload := []byte("large binary artifact content")
	ptr := NewLFSPointerFromBytes(payload)
	if err := ptr.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if ptr.Size != uint64(len(payload)) {
		t.Fatalf("Size = %d, want %d", ptr.Size, len(payload))
	}

	encoded, err := ptr.Encode()
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if !IsLFSPointer([]byte(encoded)) {
		t.Fatalf("expected IsLFSPointer=true for %q", encoded)
	}
	parsed, err := ParseLFSPointer(encoded)
	if err != nil {
		t.Fatalf("ParseLFSPointer: %v", err)
	}
	if parsed != ptr {
		t.Fatalf("round-trip mismatch: got %+v, want %+v", parsed, ptr)
	}

	// Reader helper matches bytes helper.
	fromReader, err := NewLFSPointerFromReader(strings.NewReader(string(payload)))
	if err != nil || fromReader != ptr {
		t.Fatalf("NewLFSPointerFromReader: got %+v err=%v", fromReader, err)
	}

	// Invalid pointers rejected.
	if IsLFSPointer([]byte("not an lfs pointer")) {
		t.Fatal("plain text should not be valid LFS pointer")
	}
	if _, err := ParseLFSPointer("version https://git-lfs.github.com/spec/v1\noid sha256:short\nsize 10\n"); err == nil {
		t.Fatal("short OID should fail ParseLFSPointer")
	}
}

func TestStopJournal_EnqueueClaimRecoverAndPrune(t *testing.T) {
	dir := t.TempDir()
	j := OpenStopJournal(filepath.Join(dir, "stop-journal.json"))

	req1, err := j.Enqueue(StopRequest{Runtime: "claude-code", SessionID: "s1", Branch: "main"})
	if err != nil {
		t.Fatalf("Enqueue 1: %v", err)
	}
	req2, err := j.Enqueue(StopRequest{Runtime: "codex", SessionID: "s2", Branch: "feat"})
	if err != nil {
		t.Fatalf("Enqueue 2: %v", err)
	}

	claimed, err := j.Claim("worker-a")
	if err != nil || claimed == nil || claimed.ID != req1.ID || claimed.Attempts != 1 {
		t.Fatalf("Claim 1: got %+v err=%v", claimed, err)
	}

	// Simulate stale claim recovery (use 1ns staleAfter so claimed becomes pending again).
	time.Sleep(2 * time.Millisecond)
	recovered, err := j.RecoverPending(1 * time.Millisecond)
	if err != nil {
		t.Fatalf("RecoverPending: %v", err)
	}
	if len(recovered) != 2 {
		t.Fatalf("expected 2 recovered pending requests, got %d", len(recovered))
	}

	// Claim and complete req1, fail req2, then prune completed.
	c1, err := j.Claim("worker-b")
	if err != nil || c1 == nil {
		t.Fatalf("re-claim: %v", err)
	}
	if err := j.Complete(c1.ID); err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if err := j.Fail(req2.ID, "transient network error"); err != nil {
		t.Fatalf("Fail: %v", err)
	}
	pruned, err := j.PruneCompleted()
	if err != nil || pruned != 1 {
		t.Fatalf("PruneCompleted: pruned=%d err=%v", pruned, err)
	}
}
