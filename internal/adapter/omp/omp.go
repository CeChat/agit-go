// Package omp implements the first-class runtime adapter for OMP (oh-my-pi).
package omp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/CeChat/agit-go/internal/adapter"
	"github.com/google/uuid"
)

const (
	// RuntimeID is the canonical identifier for OMP (oh-my-pi).
	RuntimeID = "omp"
	// RuntimeLabel is the human-readable display name.
	RuntimeLabel = "OMP (oh-my-pi)"
	// SessionVersion is the OMP/Pi JSONL session format version.
	SessionVersion = 3
	// TitleSlotBytes is the fixed-width byte length (including trailing '\n')
	// of the modern OMP title header slot.
	TitleSlotBytes = 256
	// maxSubSessionDepth bounds recursive subagent directory traversal.
	maxSubSessionDepth = 16
)

// Adapter implements adapter.Adapter for OMP (oh-my-pi).
type Adapter struct{}

var _ adapter.Adapter = (*Adapter)(nil)

// New returns a new OMP adapter instance.
func New() *Adapter {
	return &Adapter{}
}

// Registration returns the RuntimeRegistration for OMP.
func Registration() adapter.RuntimeRegistration {
	return adapter.RuntimeRegistration{
		ID:      RuntimeID,
		Label:   RuntimeLabel,
		Aliases: []string{"oh-my-pi"},
		Create:  func() adapter.Adapter { return New() },
	}
}

func (a *Adapter) ID() string        { return RuntimeID }
func (a *Adapter) Label() string     { return RuntimeLabel }
func (a *Adapter) Aliases() []string { return []string{"oh-my-pi"} }

func (a *Adapter) Capabilities() adapter.Capability {
	return adapter.Capability{
		CanDiscover: true,
		CanParse:    true,
		CanRender:   true,
		CanLaunch:   true,
		CanSetup:    true,
	}
}

// AgentDir resolves the active OMP agent directory:
//  1. OMP_PROFILE (if set and != "default") -> ~/.omp/profiles/<profile>/agent
//  2. Else if PI_CODING_AGENT_DIR is set and non-empty -> $PI_CODING_AGENT_DIR
//  3. Else -> ~/.omp/agent
func isValidProfileName(profile string) bool {
	if profile == "" || profile == "." || strings.Contains(profile, "..") {
		return false
	}
	if strings.ContainsAny(profile, "/\\\x00") {
		return false
	}
	return true
}

func AgentDir() (string, error) {
	rawProfile := os.Getenv("OMP_PROFILE")
	if profile := strings.TrimSpace(rawProfile); profile != "" && profile != "default" {
		if strings.ContainsAny(rawProfile, "/\\\x00") || !isValidProfileName(profile) {
			return "", fmt.Errorf("omp: invalid OMP_PROFILE %q", profile)
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("resolve user home for OMP_PROFILE: %w", err)
		}
		return filepath.Join(home, ".omp", "profiles", profile, "agent"), nil
	}
	if dir := strings.TrimSpace(os.Getenv("PI_CODING_AGENT_DIR")); dir != "" {
		return filepath.Clean(dir), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve user home: %w", err)
	}
	return filepath.Join(home, ".omp", "agent"), nil
}

// SessionsDir returns the default OMP sessions directory (<agent_dir>/sessions).
func SessionsDir() (string, error) {
	dir, err := AgentDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "sessions"), nil
}

// FlatSessionDirs returns optional flat session directories configured via
// OMP_SESSION_DIR or PI_CODING_AGENT_SESSION_DIR.
func FlatSessionDirs() []string {
	var dirs []string
	seen := make(map[string]struct{})
	for _, key := range []string{"OMP_SESSION_DIR", "PI_CODING_AGENT_SESSION_DIR"} {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			cleaned := filepath.Clean(v)
			if _, ok := seen[cleaned]; !ok {
				seen[cleaned] = struct{}{}
				dirs = append(dirs, cleaned)
			}
		}
	}
	return dirs
}

// CwdSlug encodes a working directory path into an OMP/Pi session folder slug.
// Leading '/' or '\' are trimmed, and '/', '\', ':' are replaced with '-'.
func CwdSlug(cwd string) string {
	trimmed := strings.TrimLeft(cwd, `/\`)
	if trimmed == "" {
		return "default"
	}
	var b strings.Builder
	b.Grow(len(trimmed))
	for _, r := range trimmed {
		switch r {
		case '/', '\\', ':':
			b.WriteByte('-')
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// EncodeSessionDirName encodes cwd into the canonical OMP v19.6.1 session
// bucket directory name (matching session-paths.ts):
//   - Under os.TempDir(): "-tmp" or "-tmp-<rel>"
//   - Under os.UserHomeDir(): "-" or "-<rel>"
//   - Otherwise: "--<CwdSlug(cwd)>--"
func EncodeSessionDirName(cwd string) string {
	if strings.TrimSpace(cwd) == "" {
		return "--default--"
	}
	canonicalCwd := resolveEquivalentPath(cwd)

	// Temp root is checked first (more specific when temp nests under home).
	if tmpRoot := strings.TrimSpace(os.TempDir()); tmpRoot != "" {
		canonicalTmp := resolveEquivalentPath(tmpRoot)
		if rel, ok := relativeWithin(canonicalTmp, canonicalCwd); ok {
			return encodeRelativeDirName("-tmp", rel)
		}
	}

	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		canonicalHome := resolveEquivalentPath(home)
		if rel, ok := relativeWithin(canonicalHome, canonicalCwd); ok {
			return encodeRelativeDirName("-", rel)
		}
	}

	return "--" + CwdSlug(canonicalCwd) + "--"
}

// SessionDirNames returns all candidate bucket directory names (canonical OMP
// v19.6.1 name plus legacy "--<cwd-slug>--" name) for cwd, deduplicated.
func SessionDirNames(cwd string) []string {
	primary := EncodeSessionDirName(cwd)
	legacy := "--" + CwdSlug(cwd) + "--"
	if primary == legacy {
		return []string{primary}
	}
	return []string{primary, legacy}
}

func resolveEquivalentPath(p string) string {
	cleaned := filepath.Clean(p)
	if abs, err := filepath.Abs(cleaned); err == nil {
		cleaned = abs
	}
	if resolved, err := filepath.EvalSymlinks(cleaned); err == nil {
		return filepath.Clean(resolved)
	}
	return cleaned
}

func relativeWithin(root, target string) (string, bool) {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return "", false
	}
	if rel == "." {
		return "", true
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", false
	}
	return rel, true
}

func encodeRelativeDirName(prefix, rel string) string {
	if rel == "" {
		return prefix
	}
	encoded := CwdSlug(rel)
	if strings.HasSuffix(prefix, "-") {
		return prefix + encoded
	}
	return prefix + "-" + encoded
}

// ProjectDir returns the per-cwd session directory: <sessions_dir>/<encoded-cwd>.
func ProjectDir(cwd string) (string, error) {
	root, err := SessionsDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, EncodeSessionDirName(cwd)), nil
}

// SkillDir returns <agent_dir>/skills/agit.
func (a *Adapter) SkillDir() (string, error) {
	dir, err := AgentDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "skills", "agit"), nil
}

func (a *Adapter) StartCommand(_ string) string {
	return "omp"
}

func (a *Adapter) ResumeCommand(sessionID string, sessionPath string, _ string, prompt string) string {
	target := sessionPath
	if target == "" {
		target = sessionID
	}
	if target == "" {
		return ""
	}
	cmd := "omp --session " + adapter.ShellQuote(target)
	if prompt != "" {
		cmd += " " + adapter.ShellQuote(prompt)
	}
	return cmd
}

// ExtensionScript returns an OMP extension/hook JS/MJS script that calls
// `agit hooks stop --runtime omp --session <id> --path <file>` on turn completion.
func ExtensionScript() string {
	return `// agit hook extension for OMP (oh-my-pi)
import { spawn } from "node:child_process";

function notifyAgitStop(ctx) {
  const env = { ...process.env };
  const sessionId =
    ctx?.sessionId ??
    ctx?.sessionManager?.getSessionId?.() ??
    ctx?.session?.id ??
    "";
  const sessionPath =
    ctx?.sessionPath ??
    ctx?.sessionFile ??
    ctx?.sessionManager?.getSessionFile?.() ??
    ctx?.session?.path ??
    "";
  const cwd = ctx?.cwd ?? "";

  const args = ["hooks", "stop", "--runtime", "omp"];
  if (sessionId) {
    args.push("--session", String(sessionId));
    env.AGIT_SESSION_ID = String(sessionId);
  }
  if (sessionPath) {
    args.push("--path", String(sessionPath));
    env.AGIT_SESSION_PATH = String(sessionPath);
  }
  if (cwd) {
    env.AGIT_CWD = String(cwd);
  }

  try {
    const child = spawn("agit", args, {
      stdio: "ignore",
      detached: true,
      env,
    });
    child.on("error", () => {
      // Missing agit binary or spawn failure: ignore so OMP never crashes.
    });
    child.unref();
  } catch {
    // Best-effort hook notification; never block OMP turn completion.
  }
}

export default function agitExtension(api) {
  if (api && typeof api.on === "function") {
    api.on("agent_end", (event, ctx) => notifyAgitStop(ctx || event));
    api.on("turn_end", (event, ctx) => notifyAgitStop(ctx || event));
  }
}
`
}

// SubSessionRef describes a persisted OMP subagent child session stored beside
// its parent transcript (<parent_stem>/<AgentId>.jsonl).
type SubSessionRef struct {
	Key              string             `json:"key"`
	AgentID          string             `json:"agent_id"`
	ParentKey        string             `json:"parent_key,omitempty"`
	Path             string             `json:"path"`
	SessionID        string             `json:"session_id,omitempty"`
	Agent            string             `json:"agent,omitempty"`
	Task             string             `json:"task,omitempty"`
	ParentToolCallID string             `json:"parent_tool_call_id,omitempty"`
	Aborted          bool               `json:"aborted,omitempty"`
	Ref              adapter.SessionRef `json:"ref"`
}

// DiscoverSubSessions discovers nested OMP subagent transcripts stored under
// <session_stem>/<AgentId>.jsonl (and recursively <AgentId>/<Child>.jsonl),
// matching OMP v19.6.1's sub-sessions.ts layout.
func DiscoverSubSessions(sessionPath string) ([]SubSessionRef, error) {
	if !strings.HasSuffix(sessionPath, ".jsonl") {
		return nil, nil
	}
	rootDir := strings.TrimSuffix(sessionPath, ".jsonl")
	info, err := os.Stat(rootDir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	if !info.IsDir() {
		return nil, nil
	}
	var out []SubSessionRef
	walkSubSessionDir(rootDir, "", 0, &out)
	return out, nil
}

func walkSubSessionDir(dir, parentKey string, depth int, out *[]SubSessionRef) {
	if depth > maxSubSessionDepth {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	fileNames := make(map[string]struct{}, len(entries))
	childDirs := make(map[string]struct{})
	var sortedFiles []string
	for _, e := range entries {
		name := e.Name()
		// Skip symlinks to prevent directory cycles.
		if e.Type()&os.ModeSymlink != 0 {
			continue
		}
		if e.IsDir() {
			childDirs[name] = struct{}{}
		} else {
			fileNames[name] = struct{}{}
			sortedFiles = append(sortedFiles, name)
		}
	}
	sort.Strings(sortedFiles)
	for _, name := range sortedFiles {
		if !isSessionTranscriptName(name) || isAdvisorTranscriptName(name) {
			continue
		}
		agentID := strings.TrimSuffix(name, ".jsonl")
		if agentID == "" || agentID == "." || agentID == ".." {
			continue
		}
		fullPath := filepath.Join(dir, name)
		absPath, err := filepath.Abs(fullPath)
		if err == nil {
			fullPath = absPath
		}
		meta, ok := inspectSessionFileDetailed(fullPath)
		if !ok {
			continue
		}
		key := agentID
		if parentKey != "" {
			key = parentKey + "/" + agentID
		}
		_, abortedA := fileNames[name+".aborted"]
		_, abortedB := fileNames[agentID+".tombstone"]
		_, abortedC := fileNames[name+".tombstone"]
		*out = append(*out, SubSessionRef{
			Key:              key,
			AgentID:          agentID,
			ParentKey:        parentKey,
			Path:             fullPath,
			SessionID:        meta.ref.ID,
			Agent:            meta.agent,
			Task:             meta.task,
			ParentToolCallID: meta.parentToolCallID,
			Aborted:          abortedA || abortedB || abortedC,
			Ref:              meta.ref,
		})
		if _, hasSubDir := childDirs[agentID]; hasSubDir {
			walkSubSessionDir(filepath.Join(dir, agentID), key, depth+1, out)
		}
	}
}

func isSessionTranscriptName(name string) bool {
	return strings.HasSuffix(name, ".jsonl") && !strings.Contains(name, ".bak")
}

func isAdvisorTranscriptName(name string) bool {
	return strings.HasPrefix(name, "__advisor")
}

type flatDirSpec struct {
	dir    string
	shared bool
}

func isUnderOMPHome(dir string) bool {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return false
	}
	ompHome := resolveEquivalentPath(filepath.Join(home, ".omp"))
	_, ok := relativeWithin(ompHome, resolveEquivalentPath(dir))
	return ok
}

func sessionsDirWithShared() (string, bool, error) {
	if profile := strings.TrimSpace(os.Getenv("OMP_PROFILE")); profile != "" && profile != "default" {
		dir, err := SessionsDir()
		return dir, false, err
	}
	if envDir := strings.TrimSpace(os.Getenv("PI_CODING_AGENT_DIR")); envDir != "" {
		cleaned := filepath.Clean(envDir)
		return filepath.Join(cleaned, "sessions"), !isUnderOMPHome(cleaned), nil
	}
	dir, err := SessionsDir()
	return dir, false, err
}

func flatSessionDirSpecs() []flatDirSpec {
	var specs []flatDirSpec
	seen := make(map[string]struct{})
	add := func(envKey string, checkShared bool) {
		if v := strings.TrimSpace(os.Getenv(envKey)); v != "" {
			cleaned := filepath.Clean(v)
			if _, ok := seen[cleaned]; !ok {
				seen[cleaned] = struct{}{}
				shared := false
				if checkShared {
					shared = !isUnderOMPHome(cleaned)
				}
				specs = append(specs, flatDirSpec{dir: cleaned, shared: shared})
			}
		}
	}
	add("OMP_SESSION_DIR", false)
	add("PI_CODING_AGENT_SESSION_DIR", true)
	return specs
}

// Discover lists OMP sessions on disk (including all CWD bucket encodings and
// nested subagent transcripts) without parsing full transcripts.
// When scanning shared PI_CODING_AGENT_DIR / PI_CODING_AGENT_SESSION_DIR
// locations outside ~/.omp, only files carrying an OMP-exclusive signature are
// claimed so plain Pi transcripts remain owned by the pi adapter.
func (a *Adapter) Discover() ([]adapter.SessionRef, error) {
	var refs []adapter.SessionRef
	seenPath := make(map[string]struct{})

	addFile := func(path string, requireOMPSig bool) {
		abs, err := filepath.Abs(path)
		if err != nil {
			abs = path
		}
		if _, ok := seenPath[abs]; ok {
			return
		}
		meta, ok := inspectSessionFileDetailed(abs)
		if !ok {
			return
		}
		if requireOMPSig && !meta.hasOMPSignature {
			return
		}
		seenPath[abs] = struct{}{}
		refs = append(refs, meta.ref)
	}

	var scanDir func(dir string, depth int, requireOMPSig bool)
	scanDir = func(dir string, depth int, requireOMPSig bool) {
		if depth > maxSubSessionDepth {
			return
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, entry := range entries {
			name := entry.Name()
			if entry.Type()&os.ModeSymlink != 0 {
				continue
			}
			p := filepath.Join(dir, name)
			if entry.IsDir() {
				scanDir(p, depth+1, requireOMPSig)
			} else if isSessionTranscriptName(name) && !isAdvisorTranscriptName(name) {
				addFile(p, requireOMPSig)
			}
		}
	}

	if root, shared, err := sessionsDirWithShared(); err == nil {
		if info, statErr := os.Stat(root); statErr == nil && info.IsDir() {
			scanDir(root, 0, shared)
		}
	}

	for _, spec := range flatSessionDirSpecs() {
		if info, statErr := os.Stat(spec.dir); statErr == nil && info.IsDir() {
			scanDir(spec.dir, 0, spec.shared)
		}
	}

	sort.Slice(refs, func(i, j int) bool {
		return refs[i].UpdatedAt > refs[j].UpdatedAt
	})
	return refs, nil
}

// Locate finds the native transcript file for a given session ID.
func (a *Adapter) Locate(sessionID string) (string, error) {
	if strings.TrimSpace(sessionID) == "" {
		return "", errors.New("omp: empty session ID")
	}
	refs, err := a.Discover()
	if err != nil {
		return "", err
	}
	for _, ref := range refs {
		if ref.ID == sessionID {
			return ref.Path, nil
		}
	}
	// Fallback: check filename suffix _<id>.jsonl or <id>.jsonl
	suffixUnderscore := "_" + sessionID + ".jsonl"
	exactName := sessionID + ".jsonl"
	for _, ref := range refs {
		base := filepath.Base(ref.Path)
		if base == exactName || strings.HasSuffix(base, suffixUnderscore) {
			return ref.Path, nil
		}
	}
	return "", fmt.Errorf("omp: session %q not found: %w", sessionID, fs.ErrNotExist)
}

type inspectedMeta struct {
	ref              adapter.SessionRef
	agent            string
	task             string
	parentSession    string
	forkTrigger      string
	parentToolCallID string
	hasOMPSignature  bool
}

// isOMPRecordSignature reports whether a parsed JSONL record carries an
// OMP-exclusive signature (used to distinguish OMP transcripts from plain Pi
// transcripts inside shared PI_CODING_AGENT_* directories).
func isOMPRecordSignature(rec map[string]any) bool {
	if rec == nil {
		return false
	}
	if _, ok := rec["activeLeafId"]; ok {
		return true
	}
	switch strVal(rec["type"]) {
	case "title", "title_change", "session_init", "service_tier_change",
		"model_usage", "model_preset", "sampling_change", "mode_change",
		"reset_boundary", "ttsr_injection", "credential_pin":
		return true
	case "session":
		if strVal(rec["forkTrigger"]) != "" {
			return true
		}
		if hasOMPRuntimeField(rec["runtime"]) {
			return true
		}
	case "message":
		if msg, ok := rec["message"].(map[string]any); ok {
			switch strVal(msg["role"]) {
			case "bashExecution", "pythonExecution", "hookMessage",
				"fileMention", "branchSummary", "compactionSummary":
				return true
			}
		}
	}
	return false
}

func hasOMPRuntimeField(v any) bool {
	switch rt := v.(type) {
	case string:
		low := strings.ToLower(strings.TrimSpace(rt))
		return strings.Contains(low, "omp") || strings.Contains(low, "oh-my-pi")
	case map[string]any:
		name := strings.ToLower(strings.TrimSpace(firstNonEmpty(strVal(rt["name"]), strVal(rt["id"]))))
		if name != "" {
			return strings.Contains(name, "omp") || strings.Contains(name, "oh-my-pi")
		}
		return strings.TrimSpace(strVal(rt["version"])) != ""
	default:
		return false
	}
}

func inspectSessionFile(path string) (adapter.SessionRef, bool) {
	meta, ok := inspectSessionFileDetailed(path)
	if !ok {
		return adapter.SessionRef{}, false
	}
	return meta.ref, true
}

func inspectSessionFileDetailed(path string) (inspectedMeta, bool) {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return inspectedMeta{}, false
	}
	f, err := os.Open(path)
	if err != nil {
		return inspectedMeta{}, false
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)

	var (
		title            string
		sessionID        string
		cwd              string
		preview          string
		agent            string
		task             string
		parentSession    string
		forkTrigger      string
		parentToolCallID string
		foundHdr         bool
		hasOMPSig        bool
		linesRead        int
	)

	for scanner.Scan() && linesRead < 40 {
		linesRead++
		line := trimJSONLine(scanner.Text())
		if line == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			continue
		}
		if !hasOMPSig && isOMPRecordSignature(rec) {
			hasOMPSig = true
		}
		recType := strVal(rec["type"])
		switch recType {
		case "title":
			if t := strVal(rec["title"]); t != "" {
				title = t
			}
		case "title_change":
			if t := strVal(rec["title"]); t != "" {
				title = t
			}
		case "session":
			foundHdr = true
			if id := strVal(rec["id"]); id != "" {
				sessionID = id
			}
			if c := strVal(rec["cwd"]); c != "" {
				cwd = c
			}
			if t := strVal(rec["title"]); t != "" && title == "" {
				title = t
			}
			if ps := strVal(rec["parentSession"]); ps != "" {
				parentSession = ps
			}
			if ft := strVal(rec["forkTrigger"]); ft != "" {
				forkTrigger = ft
			}
		case "session_init":
			if c := strVal(rec["cwd"]); c != "" && cwd == "" {
				cwd = c
			}
			if ag := strVal(rec["agent"]); ag != "" {
				agent = ag
			}
			if tk := strVal(rec["task"]); tk != "" {
				task = tk
			}
			if ptc := strVal(rec["parentToolCallId"]); ptc != "" {
				parentToolCallID = ptc
			}
		case "session_info":
			if t := firstNonEmpty(strVal(rec["name"]), strVal(rec["title"])); t != "" {
				title = t
			}
		case "message":
			if preview == "" {
				if msg, ok := rec["message"].(map[string]any); ok && strVal(msg["role"]) == "user" {
					preview = extractMessageText(msg["content"])
				}
			}
		}
		if foundHdr && hasOMPSig && preview != "" && title != "" && (forkTrigger != "task" || agent != "") {
			break
		}
	}

	if !foundHdr {
		return inspectedMeta{}, false
	}
	if sessionID == "" {
		sessionID = sessionIDFromFilename(path)
	}
	if title == "" && agent != "" {
		if task != "" {
			title = fmt.Sprintf("[%s] %s", agent, truncateRunes(task, 80))
		} else {
			title = fmt.Sprintf("[%s]", agent)
		}
	}
	if preview == "" && task != "" {
		preview = task
	}
	if preview != "" {
		preview = truncateRunes(preview, 120)
	}
	ref := adapter.SessionRef{
		ID:        sessionID,
		Runtime:   RuntimeID,
		Path:      path,
		Cwd:       cwd,
		Title:     title,
		Preview:   preview,
		UpdatedAt: info.ModTime().UTC().Format(time.RFC3339),
		SizeBytes: info.Size(),
	}
	return inspectedMeta{
		ref:              ref,
		agent:            agent,
		task:             task,
		parentSession:    parentSession,
		forkTrigger:      forkTrigger,
		parentToolCallID: parentToolCallID,
		hasOMPSignature:  hasOMPSig,
	}, true
}

func sessionIDFromFilename(path string) string {
	base := strings.TrimSuffix(filepath.Base(path), ".jsonl")
	if idx := strings.LastIndex(base, "_"); idx >= 0 && idx+1 < len(base) {
		return base[idx+1:]
	}
	return base
}

type rawEntry struct {
	lineNum        int
	rec            map[string]any
	recType        string
	id             string
	parentID       string
	hasActiveLeaf  bool
	activeLeafID   string
	activeLeafNull bool
}

// Parse parses raw OMP JSONL transcript bytes into the unified Session IR.
// Supports both modern files (256-byte title slot + session header) and legacy
// files starting directly with the session header, and reconstructs the active
// branch by walking the id/parentId tree from root to leaf (honoring both
// OMP v19.6.1 activeLeafId on off-branch entries and legacy leaf markers).
func (a *Adapter) Parse(raw []byte) (*adapter.Session, error) {
	sess := &adapter.Session{
		Runtime: RuntimeID,
		Events:  []adapter.Event{},
	}

	var (
		entries            []rawEntry
		treeNodes          = make(map[string]rawEntry)
		lastSelfSelectedID string
		explicitLeafID     string
		leafCleared        bool
	)

	scanner := bufio.NewScanner(bytes.NewReader(raw))
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)

	lineNum := 0
	for scanner.Scan() {
		lineNum++
		trimmed := trimJSONLine(scanner.Text())
		if trimmed == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(trimmed), &rec); err != nil {
			continue
		}
		recType := strVal(rec["type"])
		switch recType {
		case "title":
			if t := strVal(rec["title"]); t != "" {
				sess.Title = t
			}
			continue
		case "session":
			if id := strVal(rec["id"]); id != "" {
				sess.ID = id
			}
			if cwd := strVal(rec["cwd"]); cwd != "" {
				sess.Cwd = cwd
			}
			if t := strVal(rec["title"]); t != "" && sess.Title == "" {
				sess.Title = t
			}
			continue
		case "leaf":
			if lid := firstNonEmpty(strVal(rec["leafId"]), strVal(rec["id"])); lid != "" {
				explicitLeafID = lid
				leafCleared = false
			}
			continue
		}

		e := rawEntry{
			lineNum:  lineNum,
			rec:      rec,
			recType:  recType,
			id:       strVal(rec["id"]),
			parentID: strVal(rec["parentId"]),
		}
		if rawLeaf, hasLeaf := rec["activeLeafId"]; hasLeaf {
			e.hasActiveLeaf = true
			if rawLeaf == nil {
				e.activeLeafNull = true
			} else if s, ok := rawLeaf.(string); ok {
				e.activeLeafID = s
			}
		}

		entries = append(entries, e)
		if e.id != "" {
			treeNodes[e.id] = e
		}
		if e.hasActiveLeaf {
			if e.activeLeafNull {
				explicitLeafID = ""
				leafCleared = true
			} else if e.activeLeafID != "" {
				explicitLeafID = e.activeLeafID
				leafCleared = false
				if e.id != "" && e.activeLeafID == e.id {
					lastSelfSelectedID = e.id
				}
			}
		} else if e.id != "" {
			lastSelfSelectedID = e.id
			// A self-selecting tree entry appended after a leaf pointer supersedes it.
			explicitLeafID = ""
			leafCleared = false
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("omp: scan transcript: %w", err)
	}

	// Reconstruct active branch if tree IDs are present (matching OMP resolveSessionLeafId).
	active := entries
	leafID := explicitLeafID
	if leafID == "" && !leafCleared {
		leafID = lastSelfSelectedID
	}
	if leafCleared && explicitLeafID == "" {
		var nonTree []rawEntry
		for _, e := range entries {
			if e.id == "" {
				nonTree = append(nonTree, e)
			}
		}
		active = nonTree
	} else if leafID != "" && len(treeNodes) > 0 {
		if _, exists := treeNodes[leafID]; !exists && lastSelfSelectedID != "" {
			leafID = lastSelfSelectedID
		}
		if _, exists := treeNodes[leafID]; exists {
			var branch []rawEntry
			visited := make(map[string]bool)
			curr := leafID
			for curr != "" && !visited[curr] {
				visited[curr] = true
				node, ok := treeNodes[curr]
				if !ok {
					break
				}
				branch = append(branch, node)
				curr = node.parentID
			}
			// Reverse to root-to-leaf order.
			for i, j := 0, len(branch)-1; i < j; i, j = i+1, j-1 {
				branch[i], branch[j] = branch[j], branch[i]
			}
			// Also include any non-tree entries (like session_init without id) in line order.
			inBranch := make(map[int]bool, len(branch))
			for _, b := range branch {
				inBranch[b.lineNum] = true
			}
			var merged []rawEntry
			for _, e := range entries {
				if inBranch[e.lineNum] || e.id == "" {
					merged = append(merged, e)
				}
			}
			active = merged
		}
	}

	calls := make(map[string]toolCallMeta)
	for _, e := range active {
		events := parseRecord(e.rec, e.lineNum, sess, calls)
		sess.Events = append(sess.Events, events...)
	}

	return sess, nil
}

type toolCallMeta struct {
	name  string
	paths []string
}

func parseRecord(rec map[string]any, lineNum int, sess *adapter.Session, calls map[string]toolCallMeta) []adapter.Event {
	recType := strVal(rec["type"])
	ts := timestampVal(rec["timestamp"])
	ln := intPtr(lineNum)

	switch recType {
	case "message":
		msg, ok := rec["message"].(map[string]any)
		if !ok {
			return nil
		}
		if ts == "" {
			ts = timestampVal(msg["timestamp"])
		}
		role := strVal(msg["role"])
		switch role {
		case "user":
			text := extractMessageText(msg["content"])
			if text == "" {
				if irc, ok := msg["parentIrc"].(map[string]any); ok {
					from := strVal(irc["from"])
					body := strVal(irc["body"])
					if body != "" {
						if from != "" {
							text = fmt.Sprintf("[%s] %s", from, body)
						} else {
							text = body
						}
					}
				}
			}
			if text == "" {
				return nil
			}
			kind := adapter.EventUserPrompt
			if boolVal(msg["interjection"]) || boolVal(msg["steering"]) || strVal(msg["source"]) == "interjection" {
				kind = adapter.EventUserInterjection
			}
			return []adapter.Event{{
				Kind:      kind,
				Text:      text,
				Timestamp: ts,
				Line:      ln,
			}}

		case "assistant":
			if m := strVal(msg["model"]); m != "" {
				sess.Model = m
			}
			evts := parseAssistantContent(msg["content"], ts, ln, calls)
			if len(evts) == 0 {
				if errMsg := strVal(msg["errorMessage"]); errMsg != "" && errMsg != "__omp.silent_abort__" {
					evts = append(evts, adapter.Event{
						Kind:      adapter.EventAssistantReply,
						Text:      prefixError(errMsg),
						Timestamp: ts,
						Line:      ln,
					})
				}
			}
			return evts

		case "toolResult", "tool_result", "tool":
			callID := firstNonEmpty(strVal(msg["toolCallId"]), strVal(msg["tool_call_id"]))
			toolName := firstNonEmpty(strVal(msg["toolName"]), strVal(msg["tool"]), strVal(msg["name"]))
			paths := mergePaths(extractPaths(msg), extractPaths(msg["details"]))
			if callID != "" && calls != nil {
				if meta, ok := calls[callID]; ok {
					if toolName == "" {
						toolName = meta.name
					}
					if len(paths) == 0 && len(meta.paths) > 0 {
						paths = append([]string(nil), meta.paths...)
					}
				}
			}
			text := extractMessageText(msg["content"])
			if text == "" {
				text = strVal(msg["output"])
			}
			if text == "" {
				text = formatTaskDetailsSummary(msg["details"])
			}
			if boolVal(msg["isError"]) || boolVal(msg["is_error"]) {
				text = prefixError(text)
			}
			return []adapter.Event{{
				Kind:      adapter.EventToolResult,
				Tool:      toolName,
				Text:      text,
				Paths:     paths,
				Timestamp: ts,
				Line:      ln,
			}}

		case "bashExecution":
			cmdStr := strVal(msg["command"])
			output := strVal(msg["output"])
			if imgs := extractImageDescriptors(msg["images"]); len(imgs) > 0 {
				if output != "" {
					output += "\n" + strings.Join(imgs, "\n")
				} else {
					output = strings.Join(imgs, "\n")
				}
			}
			exitCode, hasExitCode := intVal(msg["exitCode"])
			cancelled := boolVal(msg["cancelled"])
			isErr := cancelled || (hasExitCode && exitCode != 0)
			if isErr {
				if output == "" && cancelled {
					output = "cancelled"
				}
				output = prefixError(output)
			}
			var out []adapter.Event
			if cmdStr != "" {
				argsJSON, _ := json.Marshal(map[string]any{"command": cmdStr})
				out = append(out, adapter.Event{
					Kind:      adapter.EventToolUse,
					Tool:      "bash",
					Text:      string(argsJSON),
					Timestamp: ts,
					Line:      ln,
				})
			}
			out = append(out, adapter.Event{
				Kind:      adapter.EventToolResult,
				Tool:      "bash",
				Text:      output,
				Timestamp: ts,
				Line:      ln,
			})
			return out

		case "pythonExecution":
			codeStr := strVal(msg["code"])
			output := strVal(msg["output"])
			exitCode, hasExitCode := intVal(msg["exitCode"])
			cancelled := boolVal(msg["cancelled"])
			isErr := cancelled || (hasExitCode && exitCode != 0)
			if isErr {
				if output == "" && cancelled {
					output = "cancelled"
				}
				output = prefixError(output)
			}
			var out []adapter.Event
			if codeStr != "" {
				argsJSON, _ := json.Marshal(map[string]any{"code": codeStr})
				out = append(out, adapter.Event{
					Kind:      adapter.EventToolUse,
					Tool:      "python",
					Text:      string(argsJSON),
					Timestamp: ts,
					Line:      ln,
				})
			}
			out = append(out, adapter.Event{
				Kind:      adapter.EventToolResult,
				Tool:      "python",
				Text:      output,
				Timestamp: ts,
				Line:      ln,
			})
			return out

		case "branchSummary":
			summary := firstNonEmpty(strVal(msg["summary"]), extractMessageText(msg["content"]))
			if summary == "" {
				return nil
			}
			return []adapter.Event{{
				Kind:      adapter.EventCompactSummary,
				Tool:      "branch_summary",
				Text:      summary,
				Timestamp: ts,
				Line:      ln,
			}}

		case "compactionSummary":
			summary := firstNonEmpty(strVal(msg["summary"]), strVal(msg["shortSummary"]), extractMessageText(msg["content"]))
			if summary == "" {
				return nil
			}
			return []adapter.Event{{
				Kind:      adapter.EventCompactSummary,
				Text:      summary,
				Timestamp: ts,
				Line:      ln,
			}}

		case "custom", "hookMessage":
			toolLabel := firstNonEmpty(strVal(msg["customType"]), role)
			text := extractMessageText(msg["content"])
			if text == "" {
				text = extractCustomDetailsText(msg["details"])
			}
			paths := extractPaths(msg["details"])
			if text == "" && len(paths) == 0 {
				return nil
			}
			return []adapter.Event{{
				Kind:      adapter.EventOther,
				Tool:      toolLabel,
				Text:      text,
				Paths:     paths,
				Timestamp: ts,
				Line:      ln,
			}}

		case "fileMention":
			paths, summary := extractFileMention(msg["files"])
			if len(paths) == 0 && summary == "" {
				return nil
			}
			return []adapter.Event{{
				Kind:      adapter.EventOther,
				Tool:      "fileMention",
				Text:      summary,
				Paths:     paths,
				Timestamp: ts,
				Line:      ln,
			}}

		default:
			text := extractMessageText(msg["content"])
			if text == "" {
				return nil
			}
			return []adapter.Event{{
				Kind:      adapter.EventOther,
				Tool:      role,
				Text:      text,
				Timestamp: ts,
				Line:      ln,
			}}
		}

	case "compaction":
		return []adapter.Event{{
			Kind:      adapter.EventCompactSummary,
			Text:      firstNonEmpty(strVal(rec["summary"]), strVal(rec["text"])),
			Timestamp: ts,
			Line:      ln,
		}}

	case "branch_summary":
		return []adapter.Event{{
			Kind:      adapter.EventCompactSummary,
			Tool:      "branch_summary",
			Text:      firstNonEmpty(strVal(rec["summary"]), strVal(rec["text"])),
			Timestamp: ts,
			Line:      ln,
		}}

	case "custom":
		customType := firstNonEmpty(strVal(rec["customType"]), "custom")
		text := ""
		if rec["data"] != nil {
			text = formatArgs(rec["data"])
		}
		return []adapter.Event{{
			Kind:      adapter.EventOther,
			Tool:      customType,
			Text:      text,
			Timestamp: ts,
			Line:      ln,
		}}

	case "custom_message":
		text := extractMessageText(rec["content"])
		if text == "" {
			text = firstNonEmpty(strVal(rec["text"]), extractCustomDetailsText(rec["details"]))
		}
		return []adapter.Event{{
			Kind:      adapter.EventOther,
			Tool:      firstNonEmpty(strVal(rec["customType"]), "custom_message"),
			Text:      text,
			Paths:     extractPaths(rec["details"]),
			Timestamp: ts,
			Line:      ln,
		}}

	case "label":
		labelText := firstNonEmpty(strVal(rec["label"]), strVal(rec["name"]))
		return []adapter.Event{{
			Kind:      adapter.EventOther,
			Tool:      "label",
			Text:      labelText,
			Timestamp: ts,
			Line:      ln,
		}}

	case "title_change":
		if t := strVal(rec["title"]); t != "" {
			sess.Title = t
		}
		return []adapter.Event{{
			Kind:      adapter.EventOther,
			Tool:      "title_change",
			Text:      strVal(rec["title"]),
			Timestamp: ts,
			Line:      ln,
		}}

	case "session_init":
		if cwd := strVal(rec["cwd"]); cwd != "" && sess.Cwd == "" {
			sess.Cwd = cwd
		}
		if m := firstNonEmpty(strVal(rec["resolvedModel"]), strVal(rec["model"])); m != "" && sess.Model == "" {
			sess.Model = m
		}
		initText := strVal(rec["cwd"])
		if initText == "" {
			ag := strVal(rec["agent"])
			tk := strVal(rec["task"])
			if ag != "" && tk != "" {
				initText = fmt.Sprintf("[%s] %s", ag, tk)
			} else {
				initText = firstNonEmpty(tk, ag)
			}
		}
		return []adapter.Event{{
			Kind:      adapter.EventOther,
			Tool:      "session_init",
			Text:      initText,
			Timestamp: ts,
			Line:      ln,
		}}

	case "session_info":
		if t := firstNonEmpty(strVal(rec["name"]), strVal(rec["title"])); t != "" {
			sess.Title = t
		}
		return nil

	case "model_change":
		m := firstNonEmpty(strVal(rec["modelId"]), strVal(rec["model"]))
		if m != "" {
			sess.Model = m
		}
		return []adapter.Event{{
			Kind:      adapter.EventOther,
			Tool:      "model_change",
			Text:      m,
			Timestamp: ts,
			Line:      ln,
		}}

	case "thinking_level_change":
		level := firstNonEmpty(strVal(rec["thinkingLevel"]), strVal(rec["configured"]), strVal(rec["level"]))
		return []adapter.Event{{
			Kind:      adapter.EventOther,
			Tool:      "thinking_level_change",
			Text:      level,
			Timestamp: ts,
			Line:      ln,
		}}

	case "service_tier_change":
		tier := firstNonEmpty(strVal(rec["serviceTier"]), strVal(rec["tier"]))
		if tier == "" && rec["serviceTier"] != nil {
			tier = formatArgs(rec["serviceTier"])
		}
		return []adapter.Event{{
			Kind:      adapter.EventOther,
			Tool:      "service_tier_change",
			Text:      tier,
			Timestamp: ts,
			Line:      ln,
		}}

	case "model_usage":
		purpose := strVal(rec["purpose"])
		model := strVal(rec["model"])
		txt := firstNonEmpty(purpose, model)
		if purpose != "" && model != "" {
			txt = purpose + ":" + model
		}
		return []adapter.Event{{
			Kind:      adapter.EventOther,
			Tool:      "model_usage",
			Text:      txt,
			Timestamp: ts,
			Line:      ln,
		}}

	case "model_preset":
		return []adapter.Event{{
			Kind:      adapter.EventOther,
			Tool:      "model_preset",
			Text:      strVal(rec["preset"]),
			Timestamp: ts,
			Line:      ln,
		}}

	case "sampling_change":
		return []adapter.Event{{
			Kind:      adapter.EventOther,
			Tool:      "sampling_change",
			Text:      formatArgs(rec["sampling"]),
			Timestamp: ts,
			Line:      ln,
		}}

	case "mode_change":
		return []adapter.Event{{
			Kind:      adapter.EventOther,
			Tool:      "mode_change",
			Text:      strVal(rec["mode"]),
			Timestamp: ts,
			Line:      ln,
		}}

	case "reset_boundary":
		return []adapter.Event{{
			Kind:      adapter.EventOther,
			Tool:      "reset_boundary",
			Text:      "reset",
			Timestamp: ts,
			Line:      ln,
		}}

	case "ttsr_injection":
		var rules []string
		if list, ok := rec["injectedRules"].([]any); ok {
			for _, item := range list {
				if s := strVal(item); s != "" {
					rules = append(rules, s)
				}
			}
		}
		return []adapter.Event{{
			Kind:      adapter.EventOther,
			Tool:      "ttsr_injection",
			Text:      strings.Join(rules, ", "),
			Timestamp: ts,
			Line:      ln,
		}}

	default:
		return nil
	}
}

func parseAssistantContent(content any, ts string, ln *int, calls map[string]toolCallMeta) []adapter.Event {
	switch c := content.(type) {
	case string:
		if strings.TrimSpace(c) == "" {
			return nil
		}
		return []adapter.Event{{
			Kind:      adapter.EventAssistantReply,
			Text:      c,
			Timestamp: ts,
			Line:      ln,
		}}
	case []any:
		var out []adapter.Event
		for _, item := range c {
			block, ok := item.(map[string]any)
			if !ok {
				continue
			}
			btype := strVal(block["type"])
			switch btype {
			case "text":
				if txt := strVal(block["text"]); strings.TrimSpace(txt) != "" {
					out = append(out, adapter.Event{
						Kind:      adapter.EventAssistantReply,
						Text:      txt,
						Timestamp: ts,
						Line:      ln,
					})
				}
			case "thinking":
				if txt := firstNonEmpty(strVal(block["thinking"]), strVal(block["text"])); strings.TrimSpace(txt) != "" {
					out = append(out, adapter.Event{
						Kind:      adapter.EventOther,
						Tool:      "thinking",
						Text:      txt,
						Timestamp: ts,
						Line:      ln,
					})
				}
			case "redactedThinking", "redacted_thinking":
				out = append(out, adapter.Event{
					Kind:      adapter.EventOther,
					Tool:      "redacted_thinking",
					Text:      "[redacted thinking]",
					Timestamp: ts,
					Line:      ln,
				})
			case "toolCall", "tool_use":
				name := firstNonEmpty(strVal(block["name"]), strVal(block["tool"]), "unknown")
				args := block["arguments"]
				if args == nil {
					args = block["input"]
				}
				argsText := formatArgs(args)
				paths := extractPaths(args)
				if callID := strVal(block["id"]); callID != "" && calls != nil {
					calls[callID] = toolCallMeta{name: name, paths: paths}
				}
				kind := adapter.EventToolUse
				if isEditTool(name) {
					kind = adapter.EventFileEdit
				}
				out = append(out, adapter.Event{
					Kind:      kind,
					Tool:      name,
					Text:      argsText,
					Paths:     paths,
					Timestamp: ts,
					Line:      ln,
				})
			case "anthropicServerTool":
				if inner, ok := block["block"].(map[string]any); ok {
					innerType := strVal(inner["type"])
					switch innerType {
					case "server_tool_use":
						name := firstNonEmpty(strVal(inner["name"]), "server_tool")
						argsText := formatArgs(inner["input"])
						if callID := strVal(inner["id"]); callID != "" && calls != nil {
							calls[callID] = toolCallMeta{name: name}
						}
						out = append(out, adapter.Event{
							Kind:      adapter.EventToolUse,
							Tool:      name,
							Text:      argsText,
							Timestamp: ts,
							Line:      ln,
						})
					default:
						name := firstNonEmpty(innerType, "server_tool_result")
						if callID := strVal(inner["tool_use_id"]); callID != "" && calls != nil {
							if meta, ok := calls[callID]; ok && meta.name != "" {
								name = meta.name
							}
						}
						resText := extractMessageText(inner["content"])
						if resText == "" && inner["content"] != nil {
							resText = formatArgs(inner["content"])
						}
						out = append(out, adapter.Event{
							Kind:      adapter.EventToolResult,
							Tool:      name,
							Text:      resText,
							Timestamp: ts,
							Line:      ln,
						})
					}
				}
			case "image", "document", "audio", "video":
				if desc := describeMediaBlock(block); desc != "" {
					out = append(out, adapter.Event{
						Kind:      adapter.EventAssistantReply,
						Text:      desc,
						Timestamp: ts,
						Line:      ln,
					})
				}
			case "fallback":
				fromModel := ""
				toModel := ""
				if fm, ok := block["from"].(map[string]any); ok {
					fromModel = strVal(fm["model"])
				}
				if tm, ok := block["to"].(map[string]any); ok {
					toModel = strVal(tm["model"])
				}
				if fromModel != "" || toModel != "" {
					out = append(out, adapter.Event{
						Kind:      adapter.EventOther,
						Tool:      "fallback",
						Text:      strings.TrimSpace(fromModel + " -> " + toModel),
						Timestamp: ts,
						Line:      ln,
					})
				}
			}
		}
		return out
	default:
		return nil
	}
}

// FormatTitleSlot formats a fixed-width 256-byte OMP v19.6.1 title line ending
// with '\n', matching session-title-slot.ts (`v: 1`, `updatedAt`, `pad`).
func FormatTitleSlot(title string) string {
	// Strip NULs, invalid UTF-8, and collapse newlines/tabs so it stays single-line JSON.
	title = strings.ToValidUTF8(strings.ReplaceAll(title, "\x00", ""), "")
	title = strings.Join(strings.Fields(title), " ")
	updatedAt := time.Now().UTC().Format(time.RFC3339)

	type titleRecord struct {
		Type      string `json:"type"`
		V         int    `json:"v"`
		Title     string `json:"title"`
		UpdatedAt string `json:"updatedAt"`
		Pad       string `json:"pad"`
	}
	encode := func(t, pad string) []byte {
		b, _ := json.Marshal(titleRecord{
			Type:      "title",
			V:         1,
			Title:     t,
			UpdatedAt: updatedAt,
			Pad:       pad,
		})
		return b
	}

	maxJSON := TitleSlotBytes - 1 // reserve 1 byte for trailing '\n'
	runes := []rune(title)
	if len(runes) > maxJSON {
		runes = runes[:maxJSON]
	}

	raw := encode(string(runes), "")
	for len(raw) > maxJSON && len(runes) > 0 {
		runes = runes[:len(runes)-1]
		raw = encode(string(runes), "")
	}
	if len(raw) > maxJSON {
		runes = nil
		raw = encode("", "")
	}

	padBytes := maxJSON - len(raw)
	if padBytes < 0 {
		padBytes = 0
	}
	finalJSON := encode(string(runes), strings.Repeat(" ", padBytes))
	return string(finalJSON) + "\n"
}

// Render converts a Session IR into valid OMP v19.6.1 JSONL with:
//  1. 256-byte fixed-width {"type":"title","v":1,...,"pad":"..."} slot
//  2. {"type":"session","version":3,...} header
//  3. Tree-linked entries (id / parentId)
func (a *Adapter) Render(session *adapter.Session) ([]byte, error) {
	if session == nil {
		return nil, errors.New("omp: nil session")
	}

	sessID := session.ID
	if sessID == "" {
		sessID = uuid.NewString()
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	title := session.Title
	if title == "" {
		title = session.Gist(80)
	}

	var buf bytes.Buffer
	// Line 1: fixed-width 256-byte title slot
	buf.WriteString(FormatTitleSlot(title))

	// Line 2: session header (version 3)
	hdr := map[string]any{
		"type":      "session",
		"version":   SessionVersion,
		"id":        sessID,
		"timestamp": now,
		"cwd":       session.Cwd,
	}
	if title != "" {
		hdr["title"] = title
	}
	if err := writeJSONLine(&buf, hdr); err != nil {
		return nil, err
	}

	var prevID string
	nextNodeID := func(idx int) string {
		return fmt.Sprintf("n%06d", idx)
	}
	type pendingCall struct {
		id   string
		tool string
	}
	var pendingCalls []pendingCall
	nodeIdx := 0

	popCallID := func(toolName string) string {
		for i, pc := range pendingCalls {
			if toolName == "" || pc.tool == toolName {
				pendingCalls = append(pendingCalls[:i], pendingCalls[i+1:]...)
				return pc.id
			}
		}
		if len(pendingCalls) > 0 {
			id := pendingCalls[0].id
			pendingCalls = pendingCalls[1:]
			return id
		}
		return ""
	}

	for _, ev := range session.Events {
		ts := ev.Timestamp
		if ts == "" {
			ts = now
		}
		msgTS := parseTimestampMs(ts)

		var rec map[string]any
		switch ev.Kind {
		case adapter.EventUserPrompt, adapter.EventUserInterjection:
			if ev.Kind == adapter.EventUserPrompt {
				pendingCalls = nil
			}
			nodeIdx++
			id := nextNodeID(nodeIdx)
			msg := map[string]any{
				"role":      "user",
				"content":   []map[string]any{{"type": "text", "text": ev.Text}},
				"timestamp": msgTS,
			}
			if ev.Kind == adapter.EventUserInterjection {
				msg["interjection"] = true
				msg["steering"] = true
			}
			rec = map[string]any{
				"type":      "message",
				"id":        id,
				"parentId":  nullableStr(prevID),
				"timestamp": ts,
				"message":   msg,
			}
			prevID = id

		case adapter.EventAssistantReply:
			nodeIdx++
			id := nextNodeID(nodeIdx)
			msg := map[string]any{
				"role":      "assistant",
				"content":   []map[string]any{{"type": "text", "text": ev.Text}},
				"timestamp": msgTS,
			}
			if session.Model != "" {
				msg["model"] = session.Model
			}
			rec = map[string]any{
				"type":      "message",
				"id":        id,
				"parentId":  nullableStr(prevID),
				"timestamp": ts,
				"message":   msg,
			}
			prevID = id

		case adapter.EventToolUse, adapter.EventFileEdit:
			nodeIdx++
			id := nextNodeID(nodeIdx)
			callID := fmt.Sprintf("call_%06d", nodeIdx)
			toolName := ev.Tool
			if toolName == "" {
				if ev.Kind == adapter.EventFileEdit {
					toolName = "edit"
				} else {
					toolName = "unknown"
				}
			}
			pendingCalls = append(pendingCalls, pendingCall{id: callID, tool: toolName})
			args := parseArgsForRender(ev.Text, ev.Paths)
			msg := map[string]any{
				"role": "assistant",
				"content": []map[string]any{{
					"type":      "toolCall",
					"id":        callID,
					"name":      toolName,
					"arguments": args,
				}},
				"timestamp": msgTS,
			}
			if session.Model != "" {
				msg["model"] = session.Model
			}
			rec = map[string]any{
				"type":      "message",
				"id":        id,
				"parentId":  nullableStr(prevID),
				"timestamp": ts,
				"message":   msg,
			}
			prevID = id

		case adapter.EventToolResult:
			nodeIdx++
			id := nextNodeID(nodeIdx)
			toolName := ev.Tool
			if toolName == "" {
				toolName = "unknown"
			}
			callID := popCallID(ev.Tool)
			if callID == "" {
				callID = fmt.Sprintf("call_%06d", nodeIdx)
			}
			isErr := false
			resultText := ev.Text
			if strings.HasPrefix(resultText, "[error] ") {
				isErr = true
				resultText = strings.TrimPrefix(resultText, "[error] ")
			} else if resultText == "[error]" {
				isErr = true
				resultText = ""
			}
			msg := map[string]any{
				"role":       "toolResult",
				"toolCallId": callID,
				"toolName":   toolName,
				"content":    []map[string]any{{"type": "text", "text": resultText}},
				"isError":    isErr,
				"timestamp":  msgTS,
			}
			if len(ev.Paths) == 1 {
				msg["details"] = map[string]any{"path": ev.Paths[0]}
			} else if len(ev.Paths) > 1 {
				msg["details"] = map[string]any{"path": ev.Paths[0], "paths": ev.Paths}
			}
			rec = map[string]any{
				"type":      "message",
				"id":        id,
				"parentId":  nullableStr(prevID),
				"timestamp": ts,
				"message":   msg,
			}
			prevID = id

		case adapter.EventCompactSummary, adapter.EventCompactFiltered:
			nodeIdx++
			id := nextNodeID(nodeIdx)
			recType := "compaction"
			if ev.Tool == "branch_summary" {
				recType = "branch_summary"
			}
			rec = map[string]any{
				"type":      recType,
				"id":        id,
				"parentId":  nullableStr(prevID),
				"timestamp": ts,
				"summary":   ev.Text,
			}
			prevID = id

		case adapter.EventTurnEnd:
			pendingCalls = nil
			continue

		case adapter.EventOther:
			continue
		}

		if rec != nil {
			if err := writeJSONLine(&buf, rec); err != nil {
				return nil, err
			}
		}
	}

	return buf.Bytes(), nil
}

// Install writes a Session IR (or lossless raw bytes when sourceRuntime == "omp"
// and raw != nil) into <sessions_dir>/<encoded-cwd>/<ts>_<id>.jsonl.
func (a *Adapter) Install(session *adapter.Session, raw []byte, sourceRuntime string, cwd string) (*adapter.Installed, error) {
	if session == nil && len(raw) == 0 {
		return nil, errors.New("omp: session and raw bytes are both empty")
	}
	toRender := session
	if toRender == nil && len(raw) > 0 {
		parsed, err := a.Parse(raw)
		if err != nil {
			if sourceRuntime != RuntimeID {
				return nil, err
			}
		} else {
			toRender = parsed
		}
	}

	targetCwd := cwd
	var sessID string
	if session != nil {
		sessID = session.ID
		if targetCwd == "" {
			targetCwd = session.Cwd
		}
	} else if toRender != nil {
		sessID = toRender.ID
		if targetCwd == "" {
			targetCwd = toRender.Cwd
		}
	}
	if sessID == "" {
		sessID = uuid.NewString()
	}

	var data []byte
	if sourceRuntime == RuntimeID && len(raw) > 0 {
		data = raw
	} else {
		cloned := *toRender
		if session == nil && cloned.ID != "" {
			sessID = cloned.ID
		} else {
			cloned.ID = sessID
		}
		if targetCwd == "" && cloned.Cwd != "" {
			targetCwd = cloned.Cwd
		}
		if cloned.Cwd == "" {
			cloned.Cwd = targetCwd
		}
		rendered, err := a.Render(&cloned)
		if err != nil {
			return nil, err
		}
		data = rendered
	}

	dir, err := ProjectDir(targetCwd)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("omp: create project dir: %w", err)
	}

	ts := time.Now().UTC().Format("2006-01-02T15-04-05-000Z")
	outPath := filepath.Join(dir, fmt.Sprintf("%s_%s.jsonl", ts, sanitizeFilenameID(sessID)))
	if err := os.WriteFile(outPath, data, 0o600); err != nil {
		return nil, fmt.Errorf("omp: write session file: %w", err)
	}

	return &adapter.Installed{
		Runtime:   RuntimeID,
		SessionID: sessID,
		Path:      outPath,
		Cwd:       targetCwd,
	}, nil
}

// RecordClass classifies a raw OMP JSONL record for tail settlement.
func (a *Adapter) RecordClass(record map[string]any) adapter.RecordClass {
	switch strVal(record["type"]) {
	case "title", "title_change", "thinking_level_change", "model_change", "service_tier_change",
		"model_usage", "model_preset", "sampling_change", "mode_change", "reset_boundary",
		"ttsr_injection", "credential_pin", "usage", "label", "session_info", "leaf",
		"context_edit", "session_init":
		return adapter.RecordMetadata
	case "session", "message", "compaction", "branch_summary", "custom", "custom_message":
		return adapter.RecordContent
	default:
		return adapter.RecordUnknown
	}
}

// --- helpers ---

func writeJSONLine(buf *bytes.Buffer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	buf.Write(b)
	buf.WriteByte('\n')
	return nil
}

func intPtr(v int) *int { return &v }

func nullableStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func strVal(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func boolVal(v any) bool {
	if b, ok := v.(bool); ok {
		return b
	}
	return false
}

func intVal(v any) (int, bool) {
	switch n := v.(type) {
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) {
			return 0, false
		}
		return int(n), true
	case int:
		return n, true
	case int64:
		return int(n), true
	case json.Number:
		if iv, err := n.Int64(); err == nil {
			return int(iv), true
		}
	}
	return 0, false
}

func timestampVal(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case float64:
		if math.IsNaN(t) || math.IsInf(t, 0) || t <= 0 {
			return ""
		}
		ms := int64(t)
		if ms < 1e11 {
			return time.Unix(ms, 0).UTC().Format(time.RFC3339Nano)
		}
		return time.UnixMilli(ms).UTC().Format(time.RFC3339Nano)
	case int64:
		if t <= 0 {
			return ""
		}
		if t < 1e11 {
			return time.Unix(t, 0).UTC().Format(time.RFC3339Nano)
		}
		return time.UnixMilli(t).UTC().Format(time.RFC3339Nano)
	case json.Number:
		if ms, err := t.Int64(); err == nil && ms > 0 {
			if ms < 1e11 {
				return time.Unix(ms, 0).UTC().Format(time.RFC3339Nano)
			}
			return time.UnixMilli(ms).UTC().Format(time.RFC3339Nano)
		}
	}
	return ""
}

func parseTimestampMs(ts string) int64 {
	if ts == "" {
		return time.Now().UTC().UnixMilli()
	}
	if parsed, err := time.Parse(time.RFC3339Nano, ts); err == nil {
		return parsed.UnixMilli()
	}
	if parsed, err := time.Parse(time.RFC3339, ts); err == nil {
		return parsed.UnixMilli()
	}
	if ms, err := strconv.ParseInt(ts, 10, 64); err == nil {
		return ms
	}
	return time.Now().UTC().UnixMilli()
}

func prefixError(text string) string {
	trimmed := strings.TrimSpace(text)
	lower := strings.ToLower(trimmed)
	if trimmed == "" {
		return "[error]"
	}
	if strings.HasPrefix(lower, "[error]") {
		return text
	}
	return "[error] " + text
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func describeMediaBlock(m map[string]any) string {
	btype := strVal(m["type"])
	mime := firstNonEmpty(strVal(m["mimeType"]), strVal(m["media_type"]), strVal(m["mime_type"]))
	if mime == "" {
		if src, ok := m["source"].(map[string]any); ok {
			mime = firstNonEmpty(strVal(src["media_type"]), strVal(src["mimeType"]))
		}
	}
	switch btype {
	case "image":
		if mime != "" {
			return fmt.Sprintf("[image: %s]", mime)
		}
		return "[image]"
	case "audio":
		if src := strVal(m["sourcePath"]); src != "" && mime != "" {
			return fmt.Sprintf("[audio: %s (%s)]", mime, src)
		}
		if mime != "" {
			return fmt.Sprintf("[audio: %s]", mime)
		}
		return "[audio]"
	case "video":
		vid := firstNonEmpty(strVal(m["videoId"]), strVal(m["sourcePath"]))
		if mime != "" && vid != "" {
			return fmt.Sprintf("[video: %s (%s)]", mime, vid)
		}
		if mime != "" {
			return fmt.Sprintf("[video: %s]", mime)
		}
		return "[video]"
	case "document":
		name := firstNonEmpty(strVal(m["title"]), strVal(m["name"]), strVal(m["filename"]))
		if mime != "" && name != "" {
			return fmt.Sprintf("[document: %s (%s)]", name, mime)
		}
		if name != "" {
			return fmt.Sprintf("[document: %s]", name)
		}
		if mime != "" {
			return fmt.Sprintf("[document: %s]", mime)
		}
		return "[document]"
	default:
		return ""
	}
}

func extractImageDescriptors(v any) []string {
	list, ok := v.([]any)
	if !ok {
		return nil
	}
	var out []string
	for _, item := range list {
		if m, ok := item.(map[string]any); ok {
			if strVal(m["type"]) == "" {
				m = map[string]any{"type": "image", "mimeType": m["mimeType"], "media_type": m["media_type"]}
			}
			if d := describeMediaBlock(m); d != "" {
				out = append(out, d)
			}
		}
	}
	return out
}

func extractMessageText(content any) string {
	switch c := content.(type) {
	case string:
		return c
	case []any:
		var parts []string
		for _, item := range c {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			switch strVal(m["type"]) {
			case "text":
				if t := strVal(m["text"]); t != "" {
					parts = append(parts, t)
				}
			case "image", "document", "audio", "video":
				if d := describeMediaBlock(m); d != "" {
					parts = append(parts, d)
				}
			}
		}
		return strings.Join(parts, "\n")
	default:
		return ""
	}
}

func formatTaskDetailsSummary(details any) string {
	m, ok := details.(map[string]any)
	if !ok || m == nil {
		return ""
	}
	results, ok := m["results"].([]any)
	if !ok || len(results) == 0 {
		return ""
	}
	var parts []string
	for _, item := range results {
		r, ok := item.(map[string]any)
		if !ok {
			continue
		}
		id := strVal(r["id"])
		ag := strVal(r["agent"])
		header := "[subagent"
		if id != "" {
			header += " " + id
		}
		if ag != "" {
			header += " (" + ag + ")"
		}
		header += "]"

		body := firstNonEmpty(strVal(r["output"]), strVal(r["error"]), strVal(r["stderr"]), strVal(r["assignment"]), strVal(r["task"]))
		if outPath := strVal(r["outputPath"]); outPath != "" {
			if body != "" {
				body += " (artifact: " + outPath + ")"
			} else {
				body = "artifact: " + outPath
			}
		}
		if body != "" {
			parts = append(parts, header+" "+body)
		} else {
			parts = append(parts, header)
		}
	}
	return strings.Join(parts, "\n")
}

func extractCustomDetailsText(details any) string {
	m, ok := details.(map[string]any)
	if !ok || m == nil {
		return ""
	}
	if report := strVal(m["report"]); report != "" {
		if ag := strVal(m["agentId"]); ag != "" {
			return fmt.Sprintf("[%s] %s", ag, report)
		}
		return report
	}
	if work := strVal(m["work"]); work != "" {
		if ag := strVal(m["agentId"]); ag != "" {
			return fmt.Sprintf("[%s] %s", ag, work)
		}
		return work
	}
	return ""
}

func extractFileMention(v any) ([]string, string) {
	list, ok := v.([]any)
	if !ok || len(list) == 0 {
		return nil, ""
	}
	var paths []string
	var parts []string
	for _, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		p := strVal(m["path"])
		if p != "" {
			paths = append(paths, p)
			parts = append(parts, "@"+p)
		}
	}
	return mergePaths(paths), strings.Join(parts, ", ")
}

func formatArgs(args any) string {
	if args == nil {
		return ""
	}
	if s, ok := args.(string); ok {
		return s
	}
	b, err := json.Marshal(args)
	if err != nil {
		return ""
	}
	return string(b)
}

func parseArgsForRender(text string, paths []string) map[string]any {
	if strings.TrimSpace(text) != "" {
		var m map[string]any
		if err := json.Unmarshal([]byte(text), &m); err == nil && m != nil {
			return m
		}
		out := map[string]any{"input": text}
		if len(paths) > 0 {
			out["path"] = paths[0]
		}
		return out
	}
	out := map[string]any{}
	if len(paths) > 0 {
		out["path"] = paths[0]
	}
	return out
}

func trimJSONLine(line string) string {
	return strings.Trim(line, " \t\r\n\x00")
}

func extractPaths(args any) []string {
	var m map[string]any
	switch v := args.(type) {
	case map[string]any:
		m = v
	case string:
		trimmed := strings.TrimSpace(v)
		if strings.HasPrefix(trimmed, "{") {
			_ = json.Unmarshal([]byte(trimmed), &m)
		}
	}
	if m == nil {
		return nil
	}
	var paths []string
	seen := make(map[string]struct{})
	add := func(p string) {
		if p == "" {
			return
		}
		if _, ok := seen[p]; ok {
			return
		}
		seen[p] = struct{}{}
		paths = append(paths, p)
	}
	for _, key := range []string{"path", "file_path", "filePath", "file", "target_file", "outputPath", "patchPath", "sessionFile"} {
		add(strVal(m[key]))
	}
	for _, listKey := range []string{"paths", "files", "outputPaths", "nestedPatchPaths"} {
		if list, ok := m[listKey].([]any); ok {
			for _, item := range list {
				add(strVal(item))
			}
		}
	}
	// OMP task toolResult details.results[] carries per-subagent outputPath / patchPath / nestedPatchPaths.
	if results, ok := m["results"].([]any); ok {
		for _, item := range results {
			if rm, ok := item.(map[string]any); ok {
				add(strVal(rm["outputPath"]))
				add(strVal(rm["patchPath"]))
				if np, ok := rm["nestedPatchPaths"].([]any); ok {
					for _, p := range np {
						add(strVal(p))
					}
				}
			}
		}
	}
	return paths
}

func mergePaths(groups ...[]string) []string {
	var out []string
	seen := make(map[string]struct{})
	for _, g := range groups {
		for _, p := range g {
			if p == "" {
				continue
			}
			if _, ok := seen[p]; ok {
				continue
			}
			seen[p] = struct{}{}
			out = append(out, p)
		}
	}
	return out
}

func isEditTool(name string) bool {
	switch strings.ToLower(name) {
	case "edit", "write", "multiedit", "write_file", "edit_file", "create_file", "apply_patch", "patch", "str_replace", "str_replace_editor", "notebookedit":
		return true
	default:
		return false
	}
}

func sanitizeFilenameID(id string) string {
	var b strings.Builder
	for _, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '.' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	if b.Len() == 0 {
		return "session"
	}
	return b.String()
}

func truncateRunes(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if max <= 0 || utf8.RuneCountInString(s) <= max {
		return s
	}
	runes := []rune(s)
	if max <= 1 {
		return string(runes[:max])
	}
	return string(runes[:max-1]) + "…"
}
