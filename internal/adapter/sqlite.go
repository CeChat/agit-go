package adapter

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const sqliteQueryTimeout = 10 * time.Second

const pySQLiteQueryScript = `
import base64, json, sqlite3, sys

db_uri = sys.argv[1]
sql = sys.argv[2]
params = json.loads(sys.argv[3]) if len(sys.argv) > 3 else []

conn = sqlite3.connect(db_uri, uri=True, timeout=5.0)
conn.row_factory = sqlite3.Row
cur = conn.cursor()
cur.execute(sql, params)
out = []
for row in cur.fetchall():
    d = {}
    for k in row.keys():
        v = row[k]
        if isinstance(v, bytes):
            try:
                d[k] = v.decode("utf-8")
            except UnicodeDecodeError:
                d[k] = "base64:" + base64.b64encode(v).decode("ascii")
        else:
            d[k] = v
    out.append(d)
conn.close()
print(json.dumps(out))
`

// QuerySQLiteJSON runs a read-only SQLite query against dbPath without CGO,
// delegating to python3's stdlib sqlite3 module (or sqlite3 CLI when no args
// are provided and python3 is unavailable).
func QuerySQLiteJSON(dbPath string, query string, args ...any) ([]map[string]any, error) {
	info, err := os.Stat(dbPath)
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		return nil, fmt.Errorf("sqlite path is a directory: %s", dbPath)
	}

	absPath, err := filepath.Abs(dbPath)
	if err != nil {
		absPath = dbPath
	}

	if pyBin, err := exec.LookPath("python3"); err == nil {
		paramsJSON, err := json.Marshal(args)
		if err != nil {
			return nil, fmt.Errorf("marshal sqlite params: %w", err)
		}
		if args == nil {
			paramsJSON = []byte("[]")
		}
		uri := "file:" + url.PathEscape(absPath) + "?mode=ro"
		// Restore path separators for sqlite URI.
		uri = strings.ReplaceAll(uri, "%2F", "/")
		ctx, cancel := context.WithTimeout(context.Background(), sqliteQueryTimeout)
		defer cancel()
		cmd := exec.CommandContext(ctx, pyBin, "-c", pySQLiteQueryScript, uri, query, string(paramsJSON))
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			msg := strings.TrimSpace(stderr.String())
			if msg != "" {
				return nil, fmt.Errorf("sqlite query failed: %s: %w", msg, err)
			}
			return nil, fmt.Errorf("sqlite query failed: %w", err)
		}
		trimmed := bytes.TrimSpace(out)
		if len(trimmed) == 0 {
			return nil, nil
		}
		var rows []map[string]any
		if err := json.Unmarshal(trimmed, &rows); err != nil {
			return nil, fmt.Errorf("decode sqlite json: %w", err)
		}
		return rows, nil
	}

	if len(args) == 0 {
		if sqlite3Bin, err := exec.LookPath("sqlite3"); err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), sqliteQueryTimeout)
			defer cancel()
			cmd := exec.CommandContext(ctx, sqlite3Bin, "-readonly", "-json", "-cmd", ".timeout 5000", "--", absPath, query)
			out, err := cmd.Output()
			if err != nil {
				return nil, fmt.Errorf("sqlite3 cli failed: %w", err)
			}
			trimmed := bytes.TrimSpace(out)
			if len(trimmed) == 0 {
				return nil, nil
			}
			var rows []map[string]any
			if err := json.Unmarshal(trimmed, &rows); err != nil {
				return nil, fmt.Errorf("decode sqlite3 json: %w", err)
			}
			return rows, nil
		}
	}

	return nil, fmt.Errorf("no sqlite reader available (python3 or sqlite3 CLI required)")
}

// SQLiteTables returns the set of table names in dbPath.
func SQLiteTables(dbPath string) (map[string]bool, error) {
	rows, err := QuerySQLiteJSON(dbPath, "SELECT name FROM sqlite_master WHERE type IN ('table', 'view')")
	if err != nil {
		return nil, err
	}
	tables := make(map[string]bool, len(rows))
	for _, r := range rows {
		if name, ok := r["name"].(string); ok && name != "" {
			tables[name] = true
		}
	}
	return tables, nil
}

// SQLiteColumns returns the set of column names for table in dbPath.
func SQLiteColumns(dbPath, table string) (map[string]bool, error) {
	// Validate table identifier strictly (alphanumeric + underscore).
	for _, ch := range table {
		if !((ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_') {
			return nil, fmt.Errorf("invalid sqlite table name %q", table)
		}
	}
	rows, err := QuerySQLiteJSON(dbPath, fmt.Sprintf("PRAGMA table_info(%s)", table))
	if err != nil {
		return nil, err
	}
	cols := make(map[string]bool, len(rows))
	for _, r := range rows {
		if name, ok := r["name"].(string); ok && name != "" {
			cols[name] = true
		}
	}
	return cols, nil
}
