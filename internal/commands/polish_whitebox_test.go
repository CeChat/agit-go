package commands

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/CeChat/agit-go/internal/adapter"
	"github.com/CeChat/agit-go/internal/domain/meta"
	"github.com/CeChat/agit-go/internal/domain/store"
	"github.com/CeChat/agit-go/internal/domain/turn"
	"github.com/CeChat/agit-go/internal/exitcode"
	"github.com/CeChat/agit-go/internal/rc"
)

func runPolishCLI(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	var out, errOut bytes.Buffer
	app := &App{
		Out:    &out,
		ErrOut: &errOut,
		In:     strings.NewReader(""),
	}
	root := NewRootCmd(app)
	root.SetArgs(args)
	err := root.Execute()
	return out.String(), errOut.String(), err
}

func TestUpgradeOfflineAndCheck(t *testing.T) {
	setupExtraTestEnv(t)

	// 1. Offline `agit upgrade` must not make any HTTP call even if AGIT_UPGRADE_API_URL is set.
	var hitCount atomic.Int32
	offlineGuard := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hitCount.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer offlineGuard.Close()
	t.Setenv("AGIT_UPGRADE_API_URL", offlineGuard.URL)

	out, _, err := runPolishCLI(t, "upgrade")
	if err != nil {
		t.Fatalf("offline upgrade failed: %v", err)
	}
	if hitCount.Load() != 0 {
		t.Fatalf("expected offline upgrade not to hit network, got %d requests", hitCount.Load())
	}
	if !strings.Contains(out, "aggo version: "+Version) || !strings.Contains(out, "go install github.com/CeChat/agit-go/cmd/aggo@latest") {
		t.Fatalf("unexpected offline upgrade output:\n%s", out)
	}

	out, _, err = runPolishCLI(t, "--json", "upgrade")
	if err != nil {
		t.Fatalf("offline upgrade --json failed: %v", err)
	}
	var env struct {
		Data struct {
			CurrentVersion  string `json:"current_version"`
			Check           bool   `json:"check"`
			Status          string `json:"status"`
			LatestVersion   string `json:"latest_version"`
			UpdateAvailable bool   `json:"update_available"`
			ReleaseURL      string `json:"release_url"`
			AssetURL        string `json:"asset_url"`
			CheckError      string `json:"check_error"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("parse offline upgrade JSON: %v\n%s", err, out)
	}
	if env.Data.Check || env.Data.Status != "instructions" || env.Data.CurrentVersion != Version {
		t.Fatalf("unexpected offline upgrade JSON: %+v", env.Data)
	}

	// 2. `agit upgrade --check` with newer version available + matching platform archive.
	target := platformTarget(runtime.GOOS, runtime.GOARCH)
	expectedAssetName := fmt.Sprintf("aggo-9.9.9-%s.tar.gz", target)
	expectedAssetURL := "https://github.com/CeChat/agit-go/releases/download/aggo-v9.9.9/" + expectedAssetName
	var seenUA string
	newerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenUA = r.Header.Get("User-Agent")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"tag_name": "aggo-v9.9.9",
			"html_url": "https://github.com/CeChat/agit-go/releases/tag/aggo-v9.9.9",
			"assets": []map[string]any{
				{"name": "SHA256SUMS", "browser_download_url": "https://example.invalid/SHA256SUMS"},
				{"name": expectedAssetName, "browser_download_url": expectedAssetURL},
			},
		})
	}))
	defer newerSrv.Close()
	t.Setenv("AGIT_UPGRADE_API_URL", newerSrv.URL)

	out, _, err = runPolishCLI(t, "--json", "upgrade", "--check")
	if err != nil {
		t.Fatalf("upgrade --check (newer, json) failed: %v", err)
	}
	if seenUA != "aggo/"+Version {
		t.Fatalf("expected User-Agent %q, got %q", "aggo/"+Version, seenUA)
	}
	env.Data = struct {
		CurrentVersion  string `json:"current_version"`
		Check           bool   `json:"check"`
		Status          string `json:"status"`
		LatestVersion   string `json:"latest_version"`
		UpdateAvailable bool   `json:"update_available"`
		ReleaseURL      string `json:"release_url"`
		AssetURL        string `json:"asset_url"`
		CheckError      string `json:"check_error"`
	}{}
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("parse newer upgrade JSON: %v\n%s", err, out)
	}
	if !env.Data.Check || env.Data.Status != "update_available" || env.Data.LatestVersion != "9.9.9" || !env.Data.UpdateAvailable {
		t.Fatalf("unexpected newer upgrade JSON: %+v", env.Data)
	}
	if env.Data.ReleaseURL != "https://github.com/CeChat/agit-go/releases/tag/aggo-v9.9.9" {
		t.Fatalf("unexpected release_url: %q", env.Data.ReleaseURL)
	}
	if target != "" && env.Data.AssetURL != expectedAssetURL {
		t.Fatalf("expected asset_url %q, got %q", expectedAssetURL, env.Data.AssetURL)
	}

	// Plain-text output for newer version available.
	out, _, err = runPolishCLI(t, "upgrade", "--check")
	if err != nil {
		t.Fatalf("upgrade --check (newer, text) failed: %v", err)
	}
	if !strings.Contains(out, "update available") || !strings.Contains(out, "9.9.9") {
		t.Fatalf("expected update available text, got:\n%s", out)
	}
	if target != "" && !strings.Contains(out, expectedAssetURL) {
		t.Fatalf("expected platform archive URL in text output, got:\n%s", out)
	}

	// 3. `agit upgrade --check` already up-to-date (without html_url to cover both text branches).
	upToDateSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"tag_name": "v" + Version,
			"assets":   []map[string]any{},
		})
	}))
	defer upToDateSrv.Close()
	t.Setenv("AGIT_UPGRADE_API_URL", upToDateSrv.URL)

	out, _, err = runPolishCLI(t, "--json", "upgrade", "--check")
	if err != nil {
		t.Fatalf("upgrade --check (up-to-date, json) failed: %v", err)
	}
	env.Data = struct {
		CurrentVersion  string `json:"current_version"`
		Check           bool   `json:"check"`
		Status          string `json:"status"`
		LatestVersion   string `json:"latest_version"`
		UpdateAvailable bool   `json:"update_available"`
		ReleaseURL      string `json:"release_url"`
		AssetURL        string `json:"asset_url"`
		CheckError      string `json:"check_error"`
	}{}
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("parse up-to-date JSON: %v\n%s", err, out)
	}
	if env.Data.Status != "up_to_date" || env.Data.UpdateAvailable {
		t.Fatalf("expected up_to_date, got %+v", env.Data)
	}

	out, _, err = runPolishCLI(t, "upgrade", "--check")
	if err != nil {
		t.Fatalf("upgrade --check (up-to-date, text) failed: %v", err)
	}
	if !strings.Contains(out, "already up to date") {
		t.Fatalf("expected already up to date in text output, got:\n%s", out)
	}

	// 4. `agit upgrade --check` HTTP 500 graceful fallback.
	errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer errSrv.Close()
	t.Setenv("AGIT_UPGRADE_API_URL", errSrv.URL)

	out, _, err = runPolishCLI(t, "--json", "upgrade", "--check")
	if err != nil {
		t.Fatalf("upgrade --check (HTTP 500) must gracefully degrade, got err: %v", err)
	}
	env.Data = struct {
		CurrentVersion  string `json:"current_version"`
		Check           bool   `json:"check"`
		Status          string `json:"status"`
		LatestVersion   string `json:"latest_version"`
		UpdateAvailable bool   `json:"update_available"`
		ReleaseURL      string `json:"release_url"`
		AssetURL        string `json:"asset_url"`
		CheckError      string `json:"check_error"`
	}{}
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("parse HTTP 500 fallback JSON: %v\n%s", err, out)
	}
	if env.Data.Status != "check_failed" || env.Data.UpdateAvailable || !strings.Contains(env.Data.CheckError, "500") {
		t.Fatalf("unexpected HTTP 500 fallback JSON: %+v", env.Data)
	}

	out, _, err = runPolishCLI(t, "upgrade", "--check")
	if err != nil {
		t.Fatalf("upgrade --check (HTTP 500, text) failed: %v", err)
	}
	if !strings.Contains(out, "unable to check latest release") || !strings.Contains(out, "go install") {
		t.Fatalf("expected graceful degradation message + instructions, got:\n%s", out)
	}

	// 5. Invalid JSON response graceful fallback.
	badJSONSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("{not-json"))
	}))
	defer badJSONSrv.Close()
	t.Setenv("AGIT_UPGRADE_API_URL", badJSONSrv.URL)

	out, _, err = runPolishCLI(t, "--json", "upgrade", "--check")
	if err != nil {
		t.Fatalf("upgrade --check (bad json) must gracefully degrade, got err: %v", err)
	}
	if !strings.Contains(out, "check_error") {
		t.Fatalf("expected check_error on bad json, got:\n%s", out)
	}
}

func TestUpgradeVersionAndAssetHelpers(t *testing.T) {
	if got := normalizeReleaseVersion("  aggo-v1.2.3 "); got != "1.2.3" {
		t.Fatalf("normalizeReleaseVersion(aggo-v1.2.3) = %q", got)
	}
	if got := normalizeReleaseVersion("  agit-v1.2.3 "); got != "1.2.3" {
		t.Fatalf("normalizeReleaseVersion(agit-v1.2.3) = %q", got)
	}
	if got := normalizeReleaseVersion("v0.3.0-go"); got != "0.3.0-go" {
		t.Fatalf("normalizeReleaseVersion(v0.3.0-go) = %q", got)
	}

	if _, ok := parseSemverTriplet(""); ok {
		t.Fatalf("expected empty semver to fail")
	}
	if _, ok := parseSemverTriplet("1"); ok {
		t.Fatalf("expected single-part semver to fail")
	}
	if _, ok := parseSemverTriplet("1.abc.3"); ok {
		t.Fatalf("expected non-numeric semver to fail")
	}
	if tri, ok := parseSemverTriplet("v1.2.3+build42"); !ok || tri != [3]int{1, 2, 3} {
		t.Fatalf("unexpected semver triplet: %v, %v", tri, ok)
	}

	if !isNewerVersion("0.3.0-go", "0.4.0") {
		t.Fatalf("expected 0.4.0 > 0.3.0-go")
	}
	if isNewerVersion("0.3.0-go", "0.3.0") {
		t.Fatalf("expected 0.3.0 == 0.3.0-go")
	}
	if isNewerVersion("0.3.0-go", "0.2.9") {
		t.Fatalf("expected 0.2.9 < 0.3.0-go")
	}
	if isNewerVersion("0.3.0-go", "") {
		t.Fatalf("expected empty latest not newer")
	}
	if !isNewerVersion("dev", "0.4.0") {
		t.Fatalf("expected 0.4.0 newer than dev")
	}

	cases := [][3]string{
		{"linux", "amd64", "x86_64-unknown-linux-musl"},
		{"linux", "arm64", "aarch64-unknown-linux-musl"},
		{"darwin", "amd64", "x86_64-apple-darwin"},
		{"darwin", "arm64", "aarch64-apple-darwin"},
		{"windows", "amd64", "x86_64-pc-windows-msvc"},
		{"plan9", "386", ""},
	}
	for _, tc := range cases {
		if got := platformTarget(tc[0], tc[1]); got != tc[2] {
			t.Fatalf("platformTarget(%s, %s) = %q, want %q", tc[0], tc[1], got, tc[2])
		}
	}

	assets := []githubReleaseAsset{
		{Name: "aggo-0.4.0-x86_64-unknown-linux-musl.tar.gz", BrowserDownloadURL: ""},
		{Name: "aggo-0.3.9-x86_64-unknown-linux-musl.tar.gz", BrowserDownloadURL: "https://example.invalid/fallback.tar.gz"},
		{Name: "aggo-0.4.0-aarch64-apple-darwin.tar.gz", BrowserDownloadURL: "https://example.invalid/darwin-arm64.tar.gz"},
	}
	if got := findMatchingAssetURL(assets, "0.4.0", "darwin", "arm64"); got != "https://example.invalid/darwin-arm64.tar.gz" {
		t.Fatalf("expected exact darwin/arm64 asset, got %q", got)
	}
	if got := findMatchingAssetURL(assets, "0.4.0", "linux", "amd64"); got != "https://example.invalid/fallback.tar.gz" {
		t.Fatalf("expected suffix fallback linux/amd64 asset, got %q", got)
	}
	if got := findMatchingAssetURL(assets, "0.4.0", "plan9", "386"); got != "" {
		t.Fatalf("expected empty asset for unsupported platform, got %q", got)
	}

	// Cover fetchLatestRelease with nil context and invalid URL.
	if _, err := fetchLatestRelease(nil, "://bad-url"); err == nil {
		t.Fatalf("expected error for invalid URL")
	}
	if _, err := fetchLatestRelease(context.Background(), "http://127.0.0.1:1"); err == nil {
		t.Fatalf("expected network error for unreachable port")
	}
}

func TestPolishHelperFunctions(t *testing.T) {
	// extractTurnPrompt
	if got := extractTurnPrompt(turn.Turn{Prompt: "direct prompt"}); got != "direct prompt" {
		t.Fatalf("extractTurnPrompt direct = %q", got)
	}
	if got := extractTurnPrompt(turn.Turn{
		Prompt: "   ",
		Events: []adapter.Event{
			{Kind: adapter.EventAssistantReply, Text: "ignore"},
			{Kind: adapter.EventUserPrompt, Text: "   "},
			{Kind: adapter.EventUserPrompt, Text: "from event"},
		},
	}); got != "from event" {
		t.Fatalf("extractTurnPrompt fallback = %q", got)
	}
	if got := extractTurnPrompt(turn.Turn{}); got != "" {
		t.Fatalf("extractTurnPrompt empty = %q", got)
	}

	// extractTurnTools
	tools := extractTurnTools(turn.Turn{
		Events: []adapter.Event{
			{Kind: adapter.EventUserPrompt, Text: "hi"},
			{Kind: adapter.EventToolUse, Tool: "   "},
			{Kind: adapter.EventToolUse, Tool: "bash"},
			{Kind: adapter.EventToolUse, Tool: "read"},
			{Kind: adapter.EventToolUse, Tool: "bash"},
		},
	})
	if len(tools) != 2 || tools[0] != "bash" || tools[1] != "read" {
		t.Fatalf("extractTurnTools = %v, want [bash read]", tools)
	}

	// isTTYWriter
	if isTTYWriter(&bytes.Buffer{}) {
		t.Fatalf("expected bytes.Buffer not to be a TTY")
	}
	rPipe, wPipe, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer rPipe.Close()
	defer wPipe.Close()
	if isTTYWriter(wPipe) {
		t.Fatalf("expected os.Pipe writer not to be a TTY")
	}

	// matchesMonth
	if matchesMonth("   ", "2026-03") {
		t.Fatalf("expected blank timestamp to return false")
	}
	if !matchesMonth("2026-03-15T12:00:00Z", "2026-03") {
		t.Fatalf("expected RFC3339 match")
	}
	if matchesMonth("2026-04-15T12:00:00Z", "2026-03") {
		t.Fatalf("expected RFC3339 mismatch")
	}
	if !matchesMonth("2026-03-15", "2026-03") {
		t.Fatalf("expected prefix match")
	}
	if matchesMonth("2025-03-15", "2026-03") {
		t.Fatalf("expected prefix mismatch")
	}

	// firstLine
	if got := firstLine("  hello world  "); got != "hello world" {
		t.Fatalf("firstLine short = %q", got)
	}
	if got := firstLine("first line\nsecond line"); got != "first line" {
		t.Fatalf("firstLine multiline = %q", got)
	}
	longLine := strings.Repeat("a", 80)
	if got := firstLine(longLine); len(got) != 72 || !strings.HasSuffix(got, "...") {
		t.Fatalf("firstLine long = %q (len=%d)", got, len(got))
	}

	// shortHash
	if got := shortHash("1234567890abcdef"); got != "12345678" {
		t.Fatalf("shortHash long = %q", got)
	}
	if got := shortHash("abc"); got != "abc" {
		t.Fatalf("shortHash short = %q", got)
	}
}

func TestPolishRepairPlainTextAndInvalidFilter(t *testing.T) {
	setupExtraTestEnv(t)

	// 1. Invalid filter argument returns exitcode.Ref.
	_, _, err := runPolishCLI(t, "repair", "invalid-ref")
	if err == nil {
		t.Fatalf("expected error for invalid repair filter")
	}
	var catErr *exitcode.CategorizedError
	if !errors.As(err, &catErr) || catErr.Code != exitcode.Ref {
		t.Fatalf("expected exitcode.Ref (%d), got %v", exitcode.Ref, err)
	}

	// 2. Healthy plain-text output (generate key first, no stale links).
	if _, err := meta.LoadOrGenerateKey(); err != nil {
		t.Fatal(err)
	}
	out, _, err := runPolishCLI(t, "repair")
	if err != nil {
		t.Fatalf("repair healthy failed: %v", err)
	}
	if !strings.Contains(out, "Everything looks healthy.") {
		t.Fatalf("expected healthy message, got:\n%s", out)
	}

	// 3. Corrupt signing key + two stale links (one matching filter, one not).
	keyPath, err := meta.SigningKeyPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, []byte("not-a-valid-key"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := store.Upsert(store.Link{
		SessionID:  "stale-match",
		Runtime:    "omp",
		NativePath: filepath.Join(t.TempDir(), "missing.jsonl"),
		Owner:      "alice",
		Repo:       "demo",
		Branch:     "main",
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.Upsert(store.Link{
		SessionID:  "stale-other",
		Runtime:    "omp",
		NativePath: filepath.Join(t.TempDir(), "missing2.jsonl"),
		Owner:      "bob",
		Repo:       "other",
		Branch:     "main",
	}); err != nil {
		t.Fatal(err)
	}

	// Plain-text dry-run with owner/repo filter.
	out, _, err = runPolishCLI(t, "repair", "--dry-run", "alice/demo")
	if err != nil {
		t.Fatalf("repair --dry-run failed: %v", err)
	}
	if !strings.Contains(out, "dry-run") || !strings.Contains(out, "would repair") || !strings.Contains(out, "stale-match") {
		t.Fatalf("unexpected repair dry-run output:\n%s", out)
	}

	// Plain-text live repair with owner/repo filter.
	out, _, err = runPolishCLI(t, "repair", "alice/demo")
	if err != nil {
		t.Fatalf("repair live failed: %v", err)
	}
	if !strings.Contains(out, "repaired") || !strings.Contains(out, "corrupt signing key") {
		t.Fatalf("unexpected repair live output:\n%s", out)
	}
	if link, _ := store.Get("stale-match"); link != nil {
		t.Fatalf("expected stale-match to be removed")
	}
	if link, _ := store.Get("stale-other"); link == nil {
		t.Fatalf("expected stale-other to be untouched by alice/demo filter")
	}
}

func TestPolishAttachMissingRCSubcommands(t *testing.T) {
	setupExtraTestEnv(t)

	// 1. rc capabilities (plain text).
	out, _, err := runPolishCLI(t, "rc", "capabilities")
	if err != nil {
		t.Fatalf("rc capabilities failed: %v", err)
	}
	if !strings.Contains(out, "RUNTIME") || !strings.Contains(out, "omp") {
		t.Fatalf("unexpected rc capabilities output:\n%s", out)
	}

	// 2. rc stop when daemon state file does not exist.
	out, _, err = runPolishCLI(t, "rc", "stop")
	if err != nil {
		t.Fatalf("rc stop (not running) failed: %v", err)
	}
	if !strings.Contains(out, "RC daemon is not running.") {
		t.Fatalf("unexpected rc stop output:\n%s", out)
	}

	// 3. rc stop when daemon state file is corrupt JSON.
	statePath, err := rc.DaemonStatePath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(statePath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(statePath, []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, _, err = runPolishCLI(t, "rc", "stop")
	if err != nil {
		t.Fatalf("rc stop (corrupt) failed: %v", err)
	}
	if !strings.Contains(out, "Removed invalid RC daemon state file.") {
		t.Fatalf("unexpected rc stop corrupt output:\n%s", out)
	}

	// 4. rc stop when daemon state file points to a dead PID.
	deadCmd := exec.Command("true")
	if err := deadCmd.Run(); err != nil {
		t.Fatal(err)
	}
	deadState, _ := json.Marshal(rc.DaemonState{
		PID:       deadCmd.Process.Pid,
		Addr:      "127.0.0.1:0",
		StartedAt: time.Now().UTC().Format(time.RFC3339),
	})
	if err := os.WriteFile(statePath, deadState, 0o600); err != nil {
		t.Fatal(err)
	}
	out, _, err = runPolishCLI(t, "rc", "stop")
	if err != nil {
		t.Fatalf("rc stop (stale pid) failed: %v", err)
	}
	if !strings.Contains(out, "Removed stale RC daemon state file") {
		t.Fatalf("unexpected rc stop stale output:\n%s", out)
	}

	// 5. rc stop when daemon state file points to a live subprocess.
	liveCmd := exec.Command("sleep", "30")
	if err := liveCmd.Start(); err != nil {
		t.Skipf("cannot start sleep helper: %v", err)
	}
	defer func() {
		_ = liveCmd.Process.Kill()
		_ = liveCmd.Wait()
	}()
	liveState, _ := json.Marshal(rc.DaemonState{
		PID:       liveCmd.Process.Pid,
		Addr:      "127.0.0.1:9999",
		StartedAt: time.Now().UTC().Format(time.RFC3339),
	})
	if err := os.WriteFile(statePath, liveState, 0o600); err != nil {
		t.Fatal(err)
	}
	out, _, err = runPolishCLI(t, "rc", "stop")
	if err != nil {
		t.Fatalf("rc stop (live pid) failed: %v", err)
	}
	if !strings.Contains(out, "Sent SIGTERM to RC daemon") {
		t.Fatalf("unexpected rc stop live output:\n%s", out)
	}
	_ = liveCmd.Wait()
}

func TestPolishRunInteractiveHome(t *testing.T) {
	setupExtraTestEnv(t)

	// 1. Empty store in plain-text mode.
	var buf bytes.Buffer
	app := &App{Out: &buf, ErrOut: &buf, In: strings.NewReader("")}
	if err := runInteractiveHome(context.Background(), app); err != nil {
		t.Fatalf("runInteractiveHome (empty) failed: %v", err)
	}
	if !strings.Contains(buf.String(), "No adopted sessions yet.") {
		t.Fatalf("unexpected empty home output:\n%s", buf.String())
	}

	// 2. Empty store in JSON mode.
	buf.Reset()
	app.Flags.JSON = true
	if err := runInteractiveHome(context.Background(), app); err != nil {
		t.Fatalf("runInteractiveHome (json) failed: %v", err)
	}
	if !strings.Contains(buf.String(), `"runtimes"`) {
		t.Fatalf("expected runtimes in JSON home output:\n%s", buf.String())
	}

	// 3. Populated store with NoTUI = true prints table.
	if err := store.Upsert(store.Link{
		SessionID:  "home-sess-1",
		Runtime:    "omp",
		NativePath: "/tmp/home-sess-1.jsonl",
		Cwd:        "/tmp/proj",
		Owner:      "alice",
		Repo:       "demo",
		Branch:     "main",
		UpdatedAt:  time.Now().UTC().Format(time.RFC3339),
	}); err != nil {
		t.Fatal(err)
	}
	buf.Reset()
	app.Flags.JSON = false
	app.Flags.NoTUI = true
	if err := runInteractiveHome(context.Background(), app); err != nil {
		t.Fatalf("runInteractiveHome (table) failed: %v", err)
	}
	if !strings.Contains(buf.String(), "home-sess-1") || !strings.Contains(buf.String(), "alice/demo@main") {
		t.Fatalf("expected table row in home output:\n%s", buf.String())
	}

	// 4. Interactive TTY branch via PickSessionFallback (stdout=TTY, stdin=pipe):
	// covers selection, cancel (q), and EOF error without platform-specific syscalls.
	if runtime.GOOS != "windows" {
		if pyPath, lookErr := exec.LookPath("python3"); lookErr == nil {
			ptyCmd := exec.Command(pyPath, "-c", "import os, pty, sys; m, s = pty.openpty(); print(os.ttyname(s), flush=True); sys.stdin.read()")
			ptyIn, err := ptyCmd.StdinPipe()
			if err == nil {
				ptyOut, err := ptyCmd.StdoutPipe()
				if err == nil && ptyCmd.Start() == nil {
					defer func() {
						_ = ptyIn.Close()
						_ = ptyCmd.Wait()
					}()
					scanner := bufio.NewScanner(ptyOut)
					if scanner.Scan() {
						ttyPath := strings.TrimSpace(scanner.Text())
						if slave, openErr := os.OpenFile(ttyPath, os.O_RDWR, 0); openErr == nil {
							defer slave.Close()
							origStdout := os.Stdout
							origStdin := os.Stdin
							defer func() {
								os.Stdout = origStdout
								os.Stdin = origStdin
							}()

							runWithStdin := func(input string) (string, error) {
								rp, wp, perr := os.Pipe()
								if perr != nil {
									t.Fatal(perr)
								}
								_, _ = wp.WriteString(input)
								_ = wp.Close()
								defer rp.Close()
								os.Stdout = slave
								os.Stdin = rp
								var out bytes.Buffer
								a := &App{Out: &out, ErrOut: &out, In: strings.NewReader("")}
								err := runInteractiveHome(context.Background(), a)
								return out.String(), err
							}

							if got, err := runWithStdin("1\n"); err != nil || !strings.Contains(got, "Selected home-sess-1") {
								t.Fatalf("expected selection output, got %q, err=%v", got, err)
							}
							if _, err := runWithStdin("q\n"); err != nil {
								t.Fatalf("expected nil on cancel, got %v", err)
							}
							if _, err := runWithStdin(""); err == nil {
								t.Fatalf("expected error on EOF")
							}
						}
					}
				}
			}
		}
	}

}
