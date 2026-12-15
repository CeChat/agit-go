package all_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CeChat/agit-go/internal/adapter"
	"github.com/CeChat/agit-go/internal/adapter/all"
	"github.com/CeChat/agit-go/internal/adapter/omp"
	"github.com/CeChat/agit-go/internal/adapter/pi"
)

// locateUnqualified simulates `aggo import <session-id>` without `--from`,
// walking adapter.All() in registration order (where omp precedes pi).
func locateUnqualified(sessionID string) (runtimeID string, path string, ok bool) {
	for _, reg := range adapter.All() {
		cand := reg.Create()
		if p, err := cand.Locate(sessionID); err == nil && p != "" {
			return cand.ID(), p, true
		}
	}
	return "", "", false
}

func TestOMPPiSharedEnvDisambiguation(t *testing.T) {
	all.RegisterAll()

	home := t.TempDir()
	sharedAgentDir := t.TempDir()
	sharedFlatDir := t.TempDir()

	// Isolate all unrelated runtime env vars.
	t.Setenv("HOME", home)
	t.Setenv("OMP_PROFILE", "")
	t.Setenv("OMP_SESSION_DIR", "")
	t.Setenv("PI_CODING_AGENT_DIR", sharedAgentDir)
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", sharedFlatDir)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", "")
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("GEMINI_HOME", "")

	sharedBucket := filepath.Join(sharedAgentDir, "sessions", "--workspace-shared--")
	if err := os.MkdirAll(sharedBucket, 0o755); err != nil {
		t.Fatalf("MkdirAll sharedBucket: %v", err)
	}

	writeFile := func(path, content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatalf("WriteFile %s: %v", path, err)
		}
	}

	// 1. OMP sessions in shared PI_CODING_AGENT_DIR distinguished by OMP-exclusive signatures.
	writeFile(
		filepath.Join(sharedBucket, "2026-12-15T01-00-00Z_omp-title-1.jsonl"),
		omp.FormatTitleSlot("OMP Title Slot Session")+
			`{"type":"session","version":3,"id":"omp-title-1","timestamp":"2026-12-15T01:00:00Z","cwd":"/workspace/shared"}`+"\n"+
			`{"type":"message","id":"n1","parentId":null,"timestamp":"2026-12-15T01:00:01Z","message":{"role":"user","content":"Hello from OMP"}}`+"\n",
	)
	writeFile(
		filepath.Join(sharedBucket, "2026-12-15T01-01-00Z_omp-runtime-2.jsonl"),
		`{"type":"session","version":3,"id":"omp-runtime-2","runtime":{"name":"omp","version":"19.6.1"},"timestamp":"2026-12-15T01:01:00Z","cwd":"/workspace/shared"}`+"\n"+
			`{"type":"message","id":"n1","parentId":null,"timestamp":"2026-12-15T01:01:01Z","message":{"role":"user","content":"Runtime header OMP"}}`+"\n",
	)
	writeFile(
		filepath.Join(sharedBucket, "2026-12-15T01-02-00Z_omp-init-3.jsonl"),
		`{"type":"session","version":3,"id":"omp-init-3","timestamp":"2026-12-15T01:02:00Z","cwd":"/workspace/shared"}`+"\n"+
			`{"type":"session_init","id":"n1","parentId":null,"agent":"reviewer","task":"Inspect PR"}`+"\n",
	)
	writeFile(
		filepath.Join(sharedBucket, "2026-12-15T01-03-00Z_omp-titlechange-4.jsonl"),
		`{"type":"session","version":3,"id":"omp-titlechange-4","timestamp":"2026-12-15T01:03:00Z","cwd":"/workspace/shared"}`+"\n"+
			`{"type":"title_change","id":"n1","parentId":null,"title":"Updated OMP Title"}`+"\n",
	)
	writeFile(
		filepath.Join(sharedBucket, "2026-12-15T01-04-00Z_omp-bash-5.jsonl"),
		`{"type":"session","version":3,"id":"omp-bash-5","timestamp":"2026-12-15T01:04:00Z","cwd":"/workspace/shared"}`+"\n"+
			`{"type":"message","id":"n1","parentId":null,"message":{"role":"bashExecution","command":"go test ./...","output":"ok","exitCode":0}}`+"\n",
	)

	// 2. Plain Pi sessions in shared PI_CODING_AGENT_DIR (first line {"type":"session",...}, no OMP markers).
	piRaw, err := pi.New().Render(&adapter.Session{
		ID:      "pi-plain-1",
		Runtime: "pi",
		Cwd:     "/workspace/shared",
		Title:   "Plain Pi Session",
		Events: []adapter.Event{
			{Kind: adapter.EventUserPrompt, Text: "Explain Pi tree sessions", Timestamp: "2026-12-15T01:05:00Z"},
			{Kind: adapter.EventAssistantReply, Text: "Pi writes session v3 JSONL.", Timestamp: "2026-12-15T01:05:01Z"},
		},
	})
	if err != nil {
		t.Fatalf("pi.Render: %v", err)
	}
	writeFile(filepath.Join(sharedBucket, "2026-12-15T01-05-00Z_pi-plain-1.jsonl"), string(piRaw))

	writeFile(
		filepath.Join(sharedBucket, "2026-12-15T01-06-00Z_pi-runtime-2.jsonl"),
		`{"type":"session","version":3,"id":"pi-runtime-2","runtime":{"name":"pi","version":"0.9.0"},"timestamp":"2026-12-15T01:06:00Z","cwd":"/workspace/shared"}`+"\n"+
			`{"type":"message","id":"n1","parentId":null,"message":{"role":"user","content":"Hello from Pi"}}`+"\n",
	)

	// 3. Shared flat PI_CODING_AGENT_SESSION_DIR containing one OMP and one Pi session.
	writeFile(
		filepath.Join(sharedFlatDir, "2026-12-15T01-07-00Z_omp-flat-1.jsonl"),
		omp.FormatTitleSlot("Flat OMP")+
			`{"type":"session","version":3,"id":"omp-flat-1","timestamp":"2026-12-15T01:07:00Z","cwd":"/workspace/flat"}`+"\n",
	)
	writeFile(
		filepath.Join(sharedFlatDir, "2026-12-15T01-08-00Z_pi-flat-1.jsonl"),
		`{"type":"session","version":3,"id":"pi-flat-1","timestamp":"2026-12-15T01:08:00Z","cwd":"/workspace/flat"}`+"\n"+
			`{"type":"session_info","id":"n1","parentId":null,"name":"Flat Pi"}`+"\n",
	)

	// Verify unqualified Locate assigns every session to the exact right runtime.
	wantRuntime := map[string]string{
		"omp-title-1":       "omp",
		"omp-runtime-2":     "omp",
		"omp-init-3":        "omp",
		"omp-titlechange-4": "omp",
		"omp-bash-5":        "omp",
		"omp-flat-1":        "omp",
		"pi-plain-1":        "pi",
		"pi-runtime-2":      "pi",
		"pi-flat-1":         "pi",
	}
	for id, want := range wantRuntime {
		got, path, ok := locateUnqualified(id)
		if !ok {
			t.Fatalf("locateUnqualified(%q) not found; want runtime %q", id, want)
		}
		if got != want {
			t.Fatalf("locateUnqualified(%q) = runtime %q (path=%q), want %q", id, got, path, want)
		}
	}

	// Verify Discover() across omp and pi is completely disjoint (zero overlap).
	ompRefs, err := omp.New().Discover()
	if err != nil {
		t.Fatalf("omp.Discover: %v", err)
	}
	piRefs, err := pi.New().Discover()
	if err != nil {
		t.Fatalf("pi.Discover: %v", err)
	}

	ompIDs := make(map[string]bool, len(ompRefs))
	ompPaths := make(map[string]bool, len(ompRefs))
	for _, r := range ompRefs {
		ompIDs[r.ID] = true
		ompPaths[r.Path] = true
	}
	piIDs := make(map[string]bool, len(piRefs))
	for _, r := range piRefs {
		piIDs[r.ID] = true
		if ompPaths[r.Path] {
			t.Fatalf("duplicate path claimed by both omp and pi: %q (id=%q)", r.Path, r.ID)
		}
	}
	for id, want := range wantRuntime {
		if want == "omp" && (!ompIDs[id] || piIDs[id]) {
			t.Fatalf("shared Discover mismatch for %q: omp=%v pi=%v, want omp only", id, ompIDs[id], piIDs[id])
		}
		if want == "pi" && (!piIDs[id] || ompIDs[id]) {
			t.Fatalf("shared Discover mismatch for %q: omp=%v pi=%v, want pi only", id, ompIDs[id], piIDs[id])
		}
	}

	// 4. Legacy OMP session under ~/.omp/agent/sessions WITHOUT title slot or OMP markers
	// must still belong to omp (both with default env and when PI_CODING_AGENT_DIR points to ~/.omp/agent).
	legacyOMPDir := filepath.Join(home, ".omp", "agent", "sessions", "--legacy--")
	defaultPiDir := filepath.Join(home, ".pi", "agent", "sessions", "--legacy--")
	if err := os.MkdirAll(legacyOMPDir, 0o755); err != nil {
		t.Fatalf("MkdirAll legacyOMPDir: %v", err)
	}
	if err := os.MkdirAll(defaultPiDir, 0o755); err != nil {
		t.Fatalf("MkdirAll defaultPiDir: %v", err)
	}
	writeFile(
		filepath.Join(legacyOMPDir, "2025-01-01T00-00-00Z_omp-legacy-1.jsonl"),
		`{"type":"session","version":3,"id":"omp-legacy-1","timestamp":"2025-01-01T00:00:00Z","cwd":"/legacy"}`+"\n"+
			`{"type":"message","id":"n1","parentId":null,"message":{"role":"user","content":"Legacy OMP without title slot"}}`+"\n",
	)
	writeFile(
		filepath.Join(defaultPiDir, "2025-01-01T00-00-00Z_pi-home-1.jsonl"),
		`{"type":"session","version":3,"id":"pi-home-1","timestamp":"2025-01-01T00:00:00Z","cwd":"/legacy"}`+"\n"+
			`{"type":"message","id":"n1","parentId":null,"message":{"role":"user","content":"Default home Pi"}}`+"\n",
	)

	t.Setenv("PI_CODING_AGENT_DIR", "")
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", "")
	if got, _, ok := locateUnqualified("omp-legacy-1"); !ok || got != "omp" {
		t.Fatalf("default env locateUnqualified(omp-legacy-1) = (%q, %v), want (omp, true)", got, ok)
	}
	if got, _, ok := locateUnqualified("pi-home-1"); !ok || got != "pi" {
		t.Fatalf("default env locateUnqualified(pi-home-1) = (%q, %v), want (pi, true)", got, ok)
	}

	// Even when PI_CODING_AGENT_DIR explicitly points to ~/.omp/agent, legacy OMP stays omp and is not duplicated by pi.
	t.Setenv("PI_CODING_AGENT_DIR", filepath.Join(home, ".omp", "agent"))
	if got, _, ok := locateUnqualified("omp-legacy-1"); !ok || got != "omp" {
		t.Fatalf("PI_CODING_AGENT_DIR=~/.omp/agent locateUnqualified(omp-legacy-1) = (%q, %v), want (omp, true)", got, ok)
	}
	if _, err := pi.New().Locate("omp-legacy-1"); err == nil {
		t.Fatalf("pi.Locate(omp-legacy-1) should not claim files inside ~/.omp")
	}
}

func TestOMPMultiAgentRichCrossRuntimeRoundTrip(t *testing.T) {
	all.RegisterAll()

	// Build a realistic OMP v19.6.1 multi-agent transcript containing:
	// - 256-byte title slot + session header + title_change + model_change
	// - user prompt + steering interjection
	// - assistant thinking block + text
	// - `task` multi-agent tool call + result with structured details
	// - `bashExecution` (both success and non-zero exit error)
	// - multi-tool FIFO (read + edit + bash in one assistant turn, followed by 3 FIFO toolResults)
	// - final assistant reply
	rawOMP := strings.Join([]string{
		strings.TrimSuffix(omp.FormatTitleSlot("Multi-Agent Auth Audit"), "\n"),
		`{"type":"session","version":3,"id":"omp-rich-rt-1","timestamp":"2026-12-15T09:00:00Z","cwd":"/workspace/auth-service"}`,
		`{"type":"title_change","id":"e1","parentId":null,"timestamp":"2026-12-15T09:00:01Z","title":"Multi-Agent Auth Audit v2"}`,
		`{"type":"model_change","id":"e2","parentId":"e1","timestamp":"2026-12-15T09:00:02Z","model":"claude-opus-4-6"}`,
		`{"type":"message","id":"m1","parentId":"e2","timestamp":"2026-12-15T09:00:03Z","message":{"role":"user","content":"Audit auth middleware and run tests","timestamp":1765789203000}}`,
		`{"type":"message","id":"m2","parentId":"m1","timestamp":"2026-12-15T09:00:04Z","message":{"role":"assistant","model":"claude-opus-4-6","content":[` +
			`{"type":"thinking","thinking":"First delegate a parallel security review via task, then verify with tests."},` +
			`{"type":"text","text":"Starting security review and test verification."},` +
			`{"type":"toolCall","id":"call_task_1","name":"task","arguments":{"agent":"reviewer","context":"Check JWT expiry","tasks":[{"id":"AuditJWT","description":"Review JWT validation"}]}}` +
			`],"timestamp":1765789204000}}`,
		`{"type":"message","id":"m3","parentId":"m2","timestamp":"2026-12-15T09:00:05Z","message":{"role":"toolResult","toolCallId":"call_task_1","toolName":"task","content":[{"type":"text","text":"reviewer finished: no auth bypasses found"}],"details":{"agent":"reviewer","aborted":false},"timestamp":1765789205000}}`,
		`{"type":"message","id":"m4","parentId":"m3","timestamp":"2026-12-15T09:00:06Z","message":{"role":"user","steering":true,"content":"Also check race detector","timestamp":1765789206000}}`,
		`{"type":"message","id":"m5","parentId":"m4","timestamp":"2026-12-15T09:00:07Z","message":{"role":"bashExecution","command":"go test -race ./internal/auth/...","output":"PASS ok auth","exitCode":0,"cancelled":false,"timestamp":1765789207000}}`,
		`{"type":"message","id":"m6","parentId":"m5","timestamp":"2026-12-15T09:00:08Z","message":{"role":"bashExecution","command":"go vet ./internal/auth/...","output":"vet warning: shadowed err","exitCode":1,"cancelled":false,"timestamp":1765789208000}}`,
		// Multi-tool FIFO: 3 toolCalls in one assistant message followed by 3 FIFO toolResults
		`{"type":"message","id":"m7","parentId":"m6","timestamp":"2026-12-15T09:00:09Z","message":{"role":"assistant","model":"claude-opus-4-6","content":[` +
			`{"type":"toolCall","id":"call_fifo_1","name":"read","arguments":{"path":"internal/auth/middleware.go"}},` +
			`{"type":"toolCall","id":"call_fifo_2","name":"edit","arguments":{"path":"internal/auth/middleware.go","oldText":"err := verify()","newText":"verifyErr := verify()"}},` +
			`{"type":"toolCall","id":"call_fifo_3","name":"bash","arguments":{"command":"go vet ./internal/auth/..."}}` +
			`],"timestamp":1765789209000}}`,
		`{"type":"message","id":"m8","parentId":"m7","timestamp":"2026-12-15T09:00:10Z","message":{"role":"toolResult","toolCallId":"call_fifo_1","toolName":"read","content":[{"type":"text","text":"package auth\nfunc Verify() error { return nil }"}],"timestamp":1765789210000}}`,
		`{"type":"message","id":"m9","parentId":"m8","timestamp":"2026-12-15T09:00:11Z","message":{"role":"toolResult","toolCallId":"call_fifo_2","toolName":"edit","content":[{"type":"text","text":"updated internal/auth/middleware.go"}],"timestamp":1765789211000}}`,
		`{"type":"message","id":"m10","parentId":"m9","timestamp":"2026-12-15T09:00:12Z","message":{"role":"toolResult","toolCallId":"call_fifo_3","toolName":"bash","content":[{"type":"text","text":"go vet clean"}],"timestamp":1765789212000}}`,
		`{"type":"message","id":"m11","parentId":"m10","timestamp":"2026-12-15T09:00:13Z","message":{"role":"assistant","model":"claude-opus-4-6","content":[{"type":"text","text":"Audit complete and tests passed."}],"timestamp":1765789213000}}`,
	}, "\n") + "\n"

	src, err := omp.New().Parse([]byte(rawOMP))
	if err != nil {
		t.Fatalf("omp.Parse: %v", err)
	}
	srcCounts := src.Counts()
	// Source sanity check:
	// Prompts: 1, Interjections: 1, Replies: 2, Tools: task + 2 bashExec + read + bash = 5, Edits: 1 (edit), Outputs: 6
	if srcCounts.Prompts != 1 || srcCounts.Interjections != 1 {
		t.Fatalf("unexpected source prompt counts: %+v", srcCounts)
	}
	if srcCounts.Replies != 2 {
		t.Fatalf("unexpected source reply count: %+v", srcCounts)
	}
	if srcCounts.Tools+srcCounts.Edits != 6 || srcCounts.Outputs != 6 {
		t.Fatalf("unexpected source tool counts: %+v", srcCounts)
	}

	targets := []string{"omp", "pi", "codex", "claude-code", "opencode"}
	for _, rt := range targets {
		t.Run(rt, func(t *testing.T) {
			ad, err := adapter.Get(rt)
			if err != nil {
				t.Fatalf("adapter.Get(%q): %v", rt, err)
			}

			var rendered []byte
			var reparsed *adapter.Session
			func() {
				defer func() {
					if rec := recover(); rec != nil {
						t.Fatalf("%s Render/Parse panicked: %v", rt, rec)
					}
				}()
				rendered, err = ad.Render(src)
				if err != nil {
					t.Fatalf("%s Render: %v", rt, err)
				}
				if len(rendered) == 0 {
					t.Fatalf("%s Render returned empty bytes", rt)
				}
				reparsed, err = ad.Parse(rendered)
				if err != nil {
					t.Fatalf("%s Parse(rendered): %v", rt, err)
				}
			}()

			if reparsed.ID != src.ID {
				t.Fatalf("%s ID = %q, want %q", rt, reparsed.ID, src.ID)
			}
			if reparsed.Runtime != rt {
				t.Fatalf("%s Runtime = %q, want %q", rt, reparsed.Runtime, rt)
			}

			gotCounts := reparsed.Counts()
			// Core conversation: user prompts + interjections (some runtimes merge interjection into user_prompt)
			wantUserTotal := srcCounts.Prompts + srcCounts.Interjections
			gotUserTotal := gotCounts.Prompts + gotCounts.Interjections
			if gotUserTotal < wantUserTotal {
				t.Fatalf("%s lost user messages: got %d (%+v), want >= %d", rt, gotUserTotal, gotCounts, wantUserTotal)
			}
			if gotCounts.Replies < srcCounts.Replies {
				t.Fatalf("%s lost assistant replies: got %d, want >= %d", rt, gotCounts.Replies, srcCounts.Replies)
			}
			// Tool chain zero-loss: all 6 tool calls (task, 2x bashExecution, read, edit, bash) & all 6 tool outputs
			wantToolCalls := srcCounts.Tools + srcCounts.Edits
			gotToolCalls := gotCounts.Tools + gotCounts.Edits
			if gotToolCalls < wantToolCalls {
				t.Fatalf("%s lost tool calls: got %d (%+v), want >= %d", rt, gotToolCalls, gotCounts, wantToolCalls)
			}
			if gotCounts.Outputs < srcCounts.Outputs {
				t.Fatalf("%s lost tool outputs: got %d (%+v), want >= %d", rt, gotCounts.Outputs, gotCounts, srcCounts.Outputs)
			}

			// Verify key content payloads survived verbatim across the round-trip.
			var (
				sawPrompt       bool
				sawInterjection bool
				sawFinalReply   bool
				sawTaskCall     bool
				sawTaskResult   bool
				sawBashExecCmd  bool
				sawBashExecOut  bool
				sawEditPath     bool
				sawVetClean     bool
			)
			for _, ev := range reparsed.Events {
				switch ev.Kind {
				case adapter.EventUserPrompt, adapter.EventUserInterjection:
					if strings.Contains(ev.Text, "Audit auth middleware and run tests") {
						sawPrompt = true
					}
					if strings.Contains(ev.Text, "Also check race detector") {
						sawInterjection = true
					}
				case adapter.EventAssistantReply:
					if strings.Contains(ev.Text, "Audit complete and tests passed.") {
						sawFinalReply = true
					}
				case adapter.EventToolUse, adapter.EventFileEdit:
					if ev.Tool == "task" && strings.Contains(ev.Text, "reviewer") {
						sawTaskCall = true
					}
					if ev.Tool == "bash" && strings.Contains(ev.Text, "go test -race ./internal/auth/...") {
						sawBashExecCmd = true
					}
					if strings.Contains(ev.Text, "internal/auth/middleware.go") && ev.Tool == "edit" {
						sawEditPath = true
					}
				case adapter.EventToolResult:
					if strings.Contains(ev.Text, "reviewer finished: no auth bypasses found") {
						sawTaskResult = true
					}
					if strings.Contains(ev.Text, "PASS ok auth") {
						sawBashExecOut = true
					}
					if strings.Contains(ev.Text, "go vet clean") {
						sawVetClean = true
					}
				}
			}

			if !sawPrompt || !sawInterjection || !sawFinalReply {
				t.Fatalf("%s missing core conversation: prompt=%v interjection=%v finalReply=%v",
					rt, sawPrompt, sawInterjection, sawFinalReply)
			}
			if !sawTaskCall || !sawTaskResult || !sawBashExecCmd || !sawBashExecOut || !sawEditPath || !sawVetClean {
				t.Fatalf("%s missing tool chain payloads: taskCall=%v taskResult=%v bashCmd=%v bashOut=%v editPath=%v vetClean=%v",
					rt, sawTaskCall, sawTaskResult, sawBashExecCmd, sawBashExecOut, sawEditPath, sawVetClean)
			}

			// For OMP and Pi, also verify multi-tool FIFO pairing produced distinct matched toolCallIds.
			if rt == "omp" || rt == "pi" {
				callIDs := make(map[string]string)
				resultIDs := make(map[string]bool)
				for _, rawLine := range strings.Split(strings.TrimSpace(string(rendered)), "\n") {
					var rec map[string]any
					if json.Unmarshal([]byte(rawLine), &rec) != nil || rec["type"] != "message" {
						continue
					}
					msg, _ := rec["message"].(map[string]any)
					switch msg["role"] {
					case "assistant":
						if arr, ok := msg["content"].([]any); ok {
							for _, item := range arr {
								if b, ok := item.(map[string]any); ok && b["type"] == "toolCall" {
									id, _ := b["id"].(string)
									name, _ := b["name"].(string)
									if id != "" {
										callIDs[id] = name
									}
								}
							}
						}
					case "toolResult":
						id, _ := msg["toolCallId"].(string)
						if id == "" {
							t.Fatalf("%s rendered toolResult with empty toolCallId", rt)
						}
						if _, exists := callIDs[id]; !exists {
							t.Fatalf("%s rendered toolResult toolCallId=%q not found in toolCalls %v", rt, id, callIDs)
						}
						if resultIDs[id] {
							t.Fatalf("%s rendered duplicate toolCallId=%q across FIFO toolResults", rt, id)
						}
						resultIDs[id] = true
					}
				}
				if len(resultIDs) != srcCounts.Outputs {
					t.Fatalf("%s distinct matched FIFO toolCallIds = %d, want %d", rt, len(resultIDs), srcCounts.Outputs)
				}
			}
		})
	}
}
