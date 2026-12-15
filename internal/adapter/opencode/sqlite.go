package opencode

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/CeChat/agit-go/internal/adapter"
)

const sqliteCmdTimeout = 10 * time.Second

// sqliteSessionRow represents a session row from OpenCode's opencode.db.
type sqliteSessionRow struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Directory   string `json:"directory"`
	ParentID    string `json:"parent_id"`
	TimeCreated int64  `json:"time_created"`
	TimeUpdated int64  `json:"time_updated"`
}

// discoverSQLite reads sessions from <dataDir>/opencode.db without CGO by
// delegating read-only queries to sqlite3 CLI, python3's stdlib sqlite3, or
// the opencode CLI, materializing each session as an opencode-export-compatible
// JSON file under <dataDir>/.aggo-cache/<id>.json so downstream file readers
// work seamlessly.
func discoverSQLite(dataDir string) ([]adapter.SessionRef, error) {
	dbPath := filepath.Join(dataDir, "opencode.db")
	info, err := os.Stat(dbPath)
	if err != nil || info.IsDir() {
		return nil, nil
	}

	rows, err := querySQLiteSessions(dbPath)
	if err != nil || len(rows) == 0 {
		return nil, err
	}

	cacheDir := filepath.Join(dataDir, ".aggo-cache")
	if err := os.MkdirAll(cacheDir, 0o700); err != nil {
		return nil, err
	}

	a := New()
	refs := make([]adapter.SessionRef, 0, len(rows))
	for _, row := range rows {
		if strings.TrimSpace(row.ID) == "" {
			continue
		}
		cachePath := filepath.Join(cacheDir, sanitizeFilenameID(row.ID)+".json")
		updatedTime := millisToTime(row.TimeUpdated)

		// Refresh cache if missing, unknown updatedTime, or stale compared to DB row time_updated.
		needExport := true
		if st, err := os.Stat(cachePath); err == nil && !st.IsDir() && st.Size() > 0 {
			if !updatedTime.IsZero() && !updatedTime.After(st.ModTime()) {
				needExport = false
			}
		}

		var raw []byte
		if needExport {
			exported, err := exportSQLiteSession(dbPath, row.ID)
			if err != nil || len(exported) == 0 {
				continue
			}
			if err := writeFileAtomic(cacheDir, cachePath, exported, updatedTime); err != nil {
				continue
			}
			raw = exported
		} else {
			raw, err = os.ReadFile(cachePath)
			if err != nil {
				continue
			}
		}

		sess, err := a.Parse(raw)
		if err != nil {
			continue
		}
		absPath, err := filepath.Abs(cachePath)
		if err != nil {
			absPath = cachePath
		}
		updatedStr := time.Now().UTC().Format(time.RFC3339)
		if !updatedTime.IsZero() {
			updatedStr = updatedTime.UTC().Format(time.RFC3339)
		} else if st, err := os.Stat(absPath); err == nil {
			updatedStr = st.ModTime().UTC().Format(time.RFC3339)
		}

		refs = append(refs, adapter.SessionRef{
			ID:        row.ID,
			Runtime:   RuntimeID,
			Path:      absPath,
			Cwd:       firstNonEmpty(sess.Cwd, row.Directory),
			Title:     firstNonEmpty(sess.Title, row.Title),
			Preview:   truncateRunes(sess.Gist(120), 120),
			UpdatedAt: updatedStr,
			SizeBytes: int64(len(raw)),
		})
	}
	return refs, nil
}

func millisToTime(ms int64) time.Time {
	if ms <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms).UTC()
}

// stripJSONPrefix strips any leading non-JSON CLI banner (such as
// "Exporting session: <id>\n") before the first occurrence of startByte.
func stripJSONPrefix(raw []byte, startByte byte) []byte {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] == startByte {
		return trimmed
	}
	if idx := bytes.IndexByte(trimmed, startByte); idx >= 0 {
		return bytes.TrimSpace(trimmed[idx:])
	}
	return trimmed
}

func querySQLiteSessions(dbPath string) ([]sqliteSessionRow, error) {
	if sqlite3Bin, err := exec.LookPath("sqlite3"); err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), sqliteCmdTimeout)
		defer cancel()
		cmd := exec.CommandContext(ctx, sqlite3Bin, "-readonly", "-json", "-cmd", ".timeout 5000", "--", dbPath,
			"SELECT id, COALESCE(title, '') AS title, COALESCE(directory, '') AS directory, COALESCE(parent_id, '') AS parent_id, COALESCE(time_created, 0) AS time_created, COALESCE(time_updated, 0) AS time_updated FROM session ORDER BY time_updated DESC;")
		out, err := cmd.Output()
		if err == nil {
			trimmed := bytes.TrimSpace(out)
			if len(trimmed) == 0 {
				return nil, nil
			}
			var rows []sqliteSessionRow
			if json.Unmarshal(trimmed, &rows) == nil {
				return rows, nil
			}
		}
	}

	if pyBin, err := exec.LookPath("python3"); err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), sqliteCmdTimeout)
		defer cancel()
		cmd := exec.CommandContext(ctx, pyBin, "-c", pyListSessionsScript, dbPath)
		out, err := cmd.Output()
		if err == nil {
			trimmed := bytes.TrimSpace(out)
			if len(trimmed) == 0 {
				return nil, nil
			}
			var rows []sqliteSessionRow
			if json.Unmarshal(trimmed, &rows) == nil {
				return rows, nil
			}
		}
	}

	if ocBin, err := exec.LookPath("opencode"); err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), sqliteCmdTimeout)
		defer cancel()
		cmd := exec.CommandContext(ctx, ocBin, "session", "list", "--format", "json")
		out, err := cmd.Output()
		if err == nil {
			trimmed := stripJSONPrefix(out, '[')
			if len(trimmed) == 0 {
				return nil, nil
			}
			var rawItems []map[string]any
			if json.Unmarshal(trimmed, &rawItems) == nil {
				rows := make([]sqliteSessionRow, 0, len(rawItems))
				for _, item := range rawItems {
					id := firstNonEmpty(strVal(item["id"]), strVal(item["sessionID"]))
					if id == "" {
						continue
					}
					row := sqliteSessionRow{
						ID:        id,
						Title:     strVal(item["title"]),
						Directory: firstNonEmpty(strVal(item["directory"]), strVal(item["cwd"])),
						ParentID:  firstNonEmpty(strVal(item["parentID"]), strVal(item["parent_id"])),
					}
					if tmap, ok := item["time"].(map[string]any); ok {
						row.TimeCreated = int64Val(tmap["created"])
						row.TimeUpdated = int64Val(tmap["updated"])
					}
					if row.TimeCreated == 0 {
						row.TimeCreated = int64Val(item["time_created"])
					}
					if row.TimeUpdated == 0 {
						row.TimeUpdated = firstNonZeroInt64(int64Val(item["time_updated"]), int64Val(item["updated"]))
					}
					rows = append(rows, row)
				}
				return rows, nil
			}
		}
	}

	return nil, errors.New("opencode: neither sqlite3, python3, nor opencode CLI available to read opencode.db")
}

func writeFileAtomic(dir, destPath string, data []byte, modTime time.Time) error {
	tmp, err := os.CreateTemp(dir, ".tmp-*.json")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if !modTime.IsZero() {
		_ = os.Chtimes(tmpName, modTime, modTime)
	}
	if err := os.Rename(tmpName, destPath); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func exportSQLiteSession(dbPath, sessionID string) ([]byte, error) {
	// Prefer single-connection python3 read transaction for snapshot consistency.
	if pyBin, err := exec.LookPath("python3"); err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), sqliteCmdTimeout)
		defer cancel()
		cmd := exec.CommandContext(ctx, pyBin, "-c", pyExportSessionScript, dbPath, sessionID)
		out, err := cmd.Output()
		if err == nil && len(bytes.TrimSpace(out)) > 0 {
			return out, nil
		}
	}

	if sqlite3Bin, err := exec.LookPath("sqlite3"); err == nil {
		if data, err := exportViaSQLite3CLI(sqlite3Bin, dbPath, sessionID); err == nil && len(data) > 0 {
			return data, nil
		}
	}

	if ocBin, err := exec.LookPath("opencode"); err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), sqliteCmdTimeout)
		defer cancel()
		cmd := exec.CommandContext(ctx, ocBin, "export", "--", sessionID)
		out, err := cmd.Output()
		if err == nil {
			cleaned := stripJSONPrefix(out, '{')
			if len(cleaned) > 0 && cleaned[0] == '{' {
				return append(cleaned, '\n'), nil
			}
		}
	}

	return nil, fmt.Errorf("opencode: failed to export session %q from opencode.db", sessionID)
}

func exportViaSQLite3CLI(sqlite3Bin, dbPath, sessionID string) ([]byte, error) {
	// Bind sessionID safely via hex blob cast to avoid SQL literal escaping issues.
	escapedID := "CAST(X'" + hex.EncodeToString([]byte(sessionID)) + "' AS TEXT)"

	runJSON := func(sql string) ([]map[string]any, error) {
		ctx, cancel := context.WithTimeout(context.Background(), sqliteCmdTimeout)
		defer cancel()
		cmd := exec.CommandContext(ctx, sqlite3Bin, "-readonly", "-json", "-cmd", ".timeout 5000", "--", dbPath, sql)
		out, err := cmd.Output()
		if err != nil {
			return nil, err
		}
		trimmed := bytes.TrimSpace(out)
		if len(trimmed) == 0 {
			return nil, nil
		}
		var rows []map[string]any
		if err := json.Unmarshal(trimmed, &rows); err != nil {
			return nil, err
		}
		return rows, nil
	}

	sessRows, err := runJSON("SELECT id, COALESCE(title,'') AS title, COALESCE(directory,'') AS directory, COALESCE(parent_id,'') AS parent_id, COALESCE(version,'') AS version, COALESCE(time_created,0) AS time_created, COALESCE(time_updated,0) AS time_updated FROM session WHERE id = " + escapedID + " LIMIT 1;")
	if err != nil || len(sessRows) == 0 {
		return nil, fs.ErrNotExist
	}
	srow := sessRows[0]

	msgRows, err := runJSON("SELECT id, time_created, data FROM message WHERE session_id = " + escapedID + " ORDER BY time_created ASC, id ASC;")
	if err != nil {
		return nil, err
	}
	partRows, err := runJSON("SELECT id, message_id, time_created, data FROM part WHERE session_id = " + escapedID + " ORDER BY time_created ASC, id ASC;")
	if err != nil {
		return nil, err
	}

	partsByMsg := make(map[string][]any)
	for _, pr := range partRows {
		mid := strVal(pr["message_id"])
		var pdata map[string]any
		if rawData := strVal(pr["data"]); rawData != "" && json.Unmarshal([]byte(rawData), &pdata) == nil {
			if _, ok := pdata["id"]; !ok {
				pdata["id"] = strVal(pr["id"])
			}
			partsByMsg[mid] = append(partsByMsg[mid], pdata)
		}
	}

	messages := make([]map[string]any, 0, len(msgRows))
	for _, mr := range msgRows {
		mid := strVal(mr["id"])
		var mdata map[string]any
		if rawData := strVal(mr["data"]); rawData != "" {
			_ = json.Unmarshal([]byte(rawData), &mdata)
		}
		if mdata == nil {
			mdata = map[string]any{}
		}
		if _, ok := mdata["id"]; !ok {
			mdata["id"] = mid
		}
		parts := partsByMsg[mid]
		if parts == nil {
			parts = []any{}
		}
		messages = append(messages, map[string]any{
			"info":  mdata,
			"parts": parts,
		})
	}

	doc := map[string]any{
		"info": map[string]any{
			"id":        strVal(srow["id"]),
			"title":     strVal(srow["title"]),
			"directory": strVal(srow["directory"]),
			"parentID":  strVal(srow["parent_id"]),
			"version":   strVal(srow["version"]),
			"time": map[string]any{
				"created": srow["time_created"],
				"updated": srow["time_updated"],
			},
		},
		"messages": messages,
	}
	b, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

const pyListSessionsScript = `import json, pathlib, sqlite3, sys
db = sys.argv[1]
uri = pathlib.Path(db).resolve().as_uri() + "?mode=ro"
con = sqlite3.connect(uri, uri=True, timeout=5.0)
try:
    con.execute("PRAGMA busy_timeout = 5000")
    con.row_factory = sqlite3.Row
    cur = con.cursor()
    rows = cur.execute(
        "SELECT id, COALESCE(title, '') AS title, COALESCE(directory, '') AS directory, "
        "COALESCE(parent_id, '') AS parent_id, COALESCE(time_created, 0) AS time_created, "
        "COALESCE(time_updated, 0) AS time_updated FROM session ORDER BY time_updated DESC"
    ).fetchall()
    print(json.dumps([dict(r) for r in rows]))
finally:
    con.close()
`

const pyExportSessionScript = `import json, pathlib, sqlite3, sys
db, sid = sys.argv[1], sys.argv[2]
uri = pathlib.Path(db).resolve().as_uri() + "?mode=ro"
con = sqlite3.connect(uri, uri=True, timeout=5.0, isolation_level=None)
try:
    con.execute("PRAGMA busy_timeout = 5000")
    con.row_factory = sqlite3.Row
    cur = con.cursor()
    cur.execute("BEGIN DEFERRED")
    srow = cur.execute(
    "SELECT id, COALESCE(title, '') AS title, COALESCE(directory, '') AS directory, "
    "COALESCE(parent_id, '') AS parent_id, COALESCE(version, '') AS version, "
    "COALESCE(time_created, 0) AS time_created, COALESCE(time_updated, 0) AS time_updated "
        "FROM session WHERE id = ? LIMIT 1", (sid,)
    ).fetchone()
    if srow is None:
        sys.exit(1)
    mrows = cur.execute(
        "SELECT id, time_created, data FROM message WHERE session_id = ? ORDER BY time_created ASC, id ASC",
        (sid,)
    ).fetchall()
    prows = cur.execute(
        "SELECT id, message_id, time_created, data FROM part WHERE session_id = ? ORDER BY time_created ASC, id ASC",
        (sid,)
    ).fetchall()
    parts_by_msg = {}
    for pr in prows:
        try:
            pdata = json.loads(pr["data"])
        except Exception:
            continue
        if isinstance(pdata, dict):
            pdata.setdefault("id", pr["id"])
            parts_by_msg.setdefault(pr["message_id"], []).append(pdata)
    messages = []
    for mr in mrows:
        try:
            mdata = json.loads(mr["data"])
        except Exception:
            mdata = {}
        if not isinstance(mdata, dict):
            mdata = {}
        mdata.setdefault("id", mr["id"])
        messages.append({"info": mdata, "parts": parts_by_msg.get(mr["id"], [])})
    doc = {
        "info": {
            "id": srow["id"],
            "title": srow["title"],
            "directory": srow["directory"],
            "parentID": srow["parent_id"],
            "version": srow["version"],
            "time": {"created": srow["time_created"], "updated": srow["time_updated"]},
        },
        "messages": messages,
    }
    print(json.dumps(doc, separators=(",", ":")))
finally:
    con.close()
`

// mergeSessionRefs deduplicates refs by session ID, keeping the most recently
// updated entry, and sorts descending by UpdatedAt.
func mergeSessionRefs(a, b []adapter.SessionRef) []adapter.SessionRef {
	byID := make(map[string]adapter.SessionRef, len(a)+len(b))
	add := func(r adapter.SessionRef) {
		key := r.ID
		if key == "" {
			key = r.Path
		}
		if prev, ok := byID[key]; !ok || r.UpdatedAt > prev.UpdatedAt {
			byID[key] = r
		}
	}
	for _, r := range a {
		add(r)
	}
	for _, r := range b {
		add(r)
	}
	out := make([]adapter.SessionRef, 0, len(byID))
	for _, r := range byID {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].UpdatedAt != out[j].UpdatedAt {
			return out[i].UpdatedAt > out[j].UpdatedAt
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func int64Val(v any) int64 {
	switch n := v.(type) {
	case float64:
		return int64(n)
	case int64:
		return n
	case json.Number:
		iv, _ := n.Int64()
		return iv
	case string:
		iv, _ := strconv.ParseInt(strings.TrimSpace(n), 10, 64)
		return iv
	}
	return 0
}

func firstNonZeroInt64(vals ...int64) int64 {
	for _, v := range vals {
		if v > 0 {
			return v
		}
	}
	return 0
}

func numMillisToRFC3339(v any) string {
	switch n := v.(type) {
	case float64:
		if n > 0 {
			return time.UnixMilli(int64(n)).UTC().Format(time.RFC3339Nano)
		}
	case int64:
		if n > 0 {
			return time.UnixMilli(n).UTC().Format(time.RFC3339Nano)
		}
	case json.Number:
		if iv, err := n.Int64(); err == nil && iv > 0 {
			return time.UnixMilli(iv).UTC().Format(time.RFC3339Nano)
		}
	case string:
		if iv, err := strconv.ParseInt(strings.TrimSpace(n), 10, 64); err == nil && iv > 0 {
			return time.UnixMilli(iv).UTC().Format(time.RFC3339Nano)
		}
	}
	return ""
}
