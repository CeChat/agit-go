package codex

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/CeChat/agit-go/internal/adapter"
)

// IndexedThread represents a row from Codex's state_<N>.sqlite threads table.
type IndexedThread struct {
	ID           string
	RolloutPath  string
	Cwd          string
	Gist         string
	ThreadSource string
	Source       string
	Title        string
	Name         string
	UpdatedAtMs  int64
	Archived     bool
}

// ArchivedSessionsDir returns <codex_home>/archived_sessions.
func ArchivedSessionsDir() (string, error) {
	dir, err := Home()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "archived_sessions"), nil
}

// IndexPath returns the newest state_<N>.sqlite in CODEX_HOME, if present.
func IndexPath() (string, bool) {
	dir, err := Home()
	if err != nil {
		return "", false
	}
	return IndexPathIn(dir)
}

// IndexPathIn finds the highest-numbered state_<N>.sqlite file in dir.
func IndexPathIn(dir string) (string, bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", false
	}
	var (
		bestNum  uint64
		bestPath string
		found    bool
	)
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasPrefix(name, "state_") || !strings.HasSuffix(name, ".sqlite") {
			continue
		}
		numStr := strings.TrimSuffix(strings.TrimPrefix(name, "state_"), ".sqlite")
		n, err := strconv.ParseUint(numStr, 10, 64)
		if err != nil {
			continue
		}
		if !found || n > bestNum {
			bestNum = n
			bestPath = filepath.Join(dir, name)
			found = true
		}
	}
	return bestPath, found
}

// QueryThreads reads non-archived user threads from a Codex state_<N>.sqlite index.
// Returns nil, false if the database is missing or its schema does not match.
func QueryThreads(dbPath string) ([]IndexedThread, bool) {
	cols, err := adapter.SQLiteColumns(dbPath, "threads")
	if err != nil || len(cols) == 0 {
		return nil, false
	}
	// Require core columns; fall back to filesystem scan if schema changed.
	for _, req := range []string{"id", "rollout_path", "cwd", "archived"} {
		if !cols[req] {
			return nil, false
		}
	}

	selCol := func(name string, def string) string {
		if cols[name] {
			return fmt.Sprintf("COALESCE(%s, %s) AS %s", name, def, name)
		}
		return fmt.Sprintf("%s AS %s", def, name)
	}

	updatedExpr := "0 AS updated_at_ms"
	if cols["updated_at_ms"] {
		updatedExpr = "COALESCE(updated_at_ms, 0) AS updated_at_ms"
	} else if cols["updated_at"] {
		updatedExpr = "COALESCE(updated_at, 0) AS updated_at_ms"
	}

	query := fmt.Sprintf(
		"SELECT id, rollout_path, %s, %s, %s, %s, %s, %s, %s, %s, COALESCE(archived, 0) AS archived FROM threads ORDER BY updated_at_ms DESC",
		selCol("cwd", "''"),
		selCol("first_user_message", "''"),
		selCol("preview", "''"),
		selCol("thread_source", "''"),
		selCol("source", "''"),
		selCol("title", "''"),
		selCol("name", "''"),
		updatedExpr,
	)

	rows, err := adapter.QuerySQLiteJSON(dbPath, query)
	if err != nil {
		return nil, false
	}

	out := make([]IndexedThread, 0, len(rows))
	for _, r := range rows {
		id := strVal(r["id"])
		rp := strVal(r["rollout_path"])
		if id == "" || rp == "" {
			continue
		}
		archived := int64Val(r["archived"]) != 0
		updatedMs := normalizeEpochMillis(int64Val(r["updated_at_ms"]))
		out = append(out, IndexedThread{
			ID:           id,
			RolloutPath:  rp,
			Cwd:          strVal(r["cwd"]),
			Gist:         firstNonEmpty(strVal(r["first_user_message"]), strVal(r["preview"])),
			ThreadSource: strVal(r["thread_source"]),
			Source:       strVal(r["source"]),
			Title:        strVal(r["title"]),
			Name:         strVal(r["name"]),
			UpdatedAtMs:  updatedMs,
			Archived:     archived,
		})
	}
	return out, true
}

// QueryThreadByID looks up a single thread by ID in state_<N>.sqlite.
func QueryThreadByID(dbPath, id string) (*IndexedThread, bool) {
	cols, err := adapter.SQLiteColumns(dbPath, "threads")
	if err != nil || !cols["id"] || !cols["rollout_path"] {
		return nil, false
	}
	rows, err := adapter.QuerySQLiteJSON(dbPath,
		"SELECT id, rollout_path, COALESCE(cwd, '') AS cwd FROM threads WHERE id = ? LIMIT 1",
		id,
	)
	if err != nil || len(rows) == 0 {
		return nil, false
	}
	r := rows[0]
	rp := strVal(r["rollout_path"])
	if rp == "" {
		return nil, false
	}
	return &IndexedThread{
		ID:          strVal(r["id"]),
		RolloutPath: rp,
		Cwd:         strVal(r["cwd"]),
	}, true
}

func isSubagentSource(threadSource, source string) bool {
	ts := strings.ToLower(strings.TrimSpace(threadSource))
	s := strings.ToLower(strings.TrimSpace(source))
	return strings.Contains(ts, "subagent") || strings.Contains(s, "subagent") ||
		ts == "exec" || ts == "internal"
}

func normalizeEpochMillis(v int64) int64 {
	if v <= 0 {
		return 0
	}
	// If timestamp is in seconds (e.g., 1_700_000_000), convert to ms.
	if v < 10_000_000_000 {
		return v * 1000
	}
	return v
}

func int64Val(v any) int64 {
	switch n := v.(type) {
	case float64:
		return int64(n)
	case int64:
		return n
	case int:
		return int64(n)
	case jsonNumber:
		i, _ := strconv.ParseInt(string(n), 10, 64)
		return i
	case string:
		i, _ := strconv.ParseInt(strings.TrimSpace(n), 10, 64)
		return i
	default:
		return 0
	}
}

type jsonNumber string

func threadToSessionRef(th IndexedThread) (adapter.SessionRef, bool) {
	info, err := os.Stat(th.RolloutPath)
	if err != nil || info.IsDir() {
		return adapter.SessionRef{}, false
	}
	updatedAt := info.ModTime().UTC().Format(time.RFC3339)
	if th.UpdatedAtMs > 0 {
		updatedAt = time.UnixMilli(th.UpdatedAtMs).UTC().Format(time.RFC3339)
	}
	return adapter.SessionRef{
		ID:        th.ID,
		Runtime:   RuntimeID,
		Path:      th.RolloutPath,
		Cwd:       th.Cwd,
		Title:     firstNonEmpty(th.Name, th.Title),
		Preview:   truncateRunes(th.Gist, 120),
		UpdatedAt: updatedAt,
		SizeBytes: info.Size(),
	}, true
}
