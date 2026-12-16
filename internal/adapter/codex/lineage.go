package codex

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/CeChat/agit-go/internal/adapter"
)

// MaxForkDepth bounds parent rollout traversal to prevent unbounded recursion.
const MaxForkDepth = 64

// HistoryPoint describes a Codex paginated fork reference to a parent rollout.
type HistoryPoint struct {
	SourceID         string
	OrdinalExclusive uint64
	ByteOffset       int64
}

type lineageNode struct {
	path    string
	header  []byte
	bodyEnd int64
	bodyOff int64
}

// ExtractHistoryBase inspects a rollout's first non-empty session_meta header line
// and returns the raw header line (including trailing newline) plus any paginated
// fork history_base pointer.
func ExtractHistoryBase(raw []byte) (headerLine []byte, headerEnd int64, history *HistoryPoint, err error) {
	var offset int64
	for offset < int64(len(raw)) {
		nl := bytes.IndexByte(raw[offset:], '\n')
		var line []byte
		var nextOff int64
		if nl < 0 {
			line = raw[offset:]
			nextOff = int64(len(raw))
		} else {
			line = raw[offset : offset+int64(nl)+1]
			nextOff = offset + int64(nl) + 1
		}
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) == 0 {
			offset = nextOff
			continue
		}
		var rec map[string]any
		if uerr := json.Unmarshal(trimmed, &rec); uerr != nil {
			return nil, 0, nil, fmt.Errorf("codex lineage: invalid header json: %w", uerr)
		}
		if strVal(rec["type"]) != "session_meta" {
			return nil, 0, nil, errors.New("codex lineage: first record is not session_meta")
		}
		headerLine = append([]byte(nil), line...)
		if !bytes.HasSuffix(headerLine, []byte("\n")) {
			headerLine = append(headerLine, '\n')
		}
		headerEnd = nextOff

		payload, _ := rec["payload"].(map[string]any)
		if payload != nil {
			if hb, ok := payload["history_base"].(map[string]any); ok {
				parentID := strVal(hb["thread_id"])
				if parentID == "" {
					parentID = strVal(payload["forked_from_id"])
				}
				if parentID != "" {
					history = &HistoryPoint{
						SourceID:         parentID,
						OrdinalExclusive: uint64(int64Val(hb["end_ordinal_exclusive"])),
						ByteOffset:       int64Val(hb["end_byte_offset"]),
					}
				}
			}
		}
		return headerLine, headerEnd, history, nil
	}
	return nil, 0, nil, errors.New("codex lineage: empty rollout")
}

// ReconstructLineage resolves a Codex paginated fork chain starting at rolloutPath
// and returns the reconstructed flat JSONL bytes (selected leaf header followed by
// root-to-leaf body records up to each fork's end_byte_offset).
func ReconstructLineage(rolloutPath string, lookup func(threadID string) (string, error)) ([]byte, error) {
	var (
		nodes          []lineageNode
		visited        = make(map[string]bool)
		selectedHeader []byte
		currentPath    = rolloutPath
		cut            *HistoryPoint
	)

	for {
		if len(nodes) >= MaxForkDepth {
			return nil, fmt.Errorf("codex lineage: fork depth exceeded %d", MaxForkDepth)
		}
		absPath, err := filepath.Abs(currentPath)
		if err != nil {
			absPath = currentPath
		}
		if visited[absPath] {
			return nil, fmt.Errorf("codex lineage: cycle detected at %s", absPath)
		}
		visited[absPath] = true

		data, err := os.ReadFile(currentPath)
		if err != nil {
			return nil, fmt.Errorf("codex lineage: read %s: %w", currentPath, err)
		}
		hdr, hdrEnd, hist, err := ExtractHistoryBase(data)
		if err != nil {
			return nil, err
		}
		end := int64(len(data))
		if cut != nil && cut.ByteOffset > 0 {
			if cut.ByteOffset > int64(len(data)) {
				return nil, fmt.Errorf("codex lineage: end_byte_offset %d exceeds file size %d", cut.ByteOffset, len(data))
			}
			end = cut.ByteOffset
		}
		if hdrEnd > end {
			return nil, fmt.Errorf("codex lineage: header end %d exceeds cut %d", hdrEnd, end)
		}
		if len(nodes) == 0 {
			selectedHeader = hdr
		}
		nodes = append(nodes, lineageNode{
			path:    currentPath,
			header:  hdr,
			bodyOff: hdrEnd,
			bodyEnd: end,
		})
		if hist == nil {
			break
		}
		if lookup == nil {
			return nil, fmt.Errorf("codex lineage: missing lookup for parent %q", hist.SourceID)
		}
		parentPath, err := lookup(hist.SourceID)
		if err != nil {
			return nil, fmt.Errorf("codex lineage: locate parent %q: %w", hist.SourceID, err)
		}
		currentPath = parentPath
		cut = hist
	}

	var out bytes.Buffer
	out.Write(selectedHeader)
	for i := len(nodes) - 1; i >= 0; i-- {
		n := nodes[i]
		data, err := os.ReadFile(n.path)
		if err != nil {
			return nil, err
		}
		if n.bodyEnd > int64(len(data)) {
			n.bodyEnd = int64(len(data))
		}
		if n.bodyOff < n.bodyEnd {
			chunk := data[n.bodyOff:n.bodyEnd]
			out.Write(chunk)
			if len(chunk) > 0 && chunk[len(chunk)-1] != '\n' {
				out.WriteByte('\n')
			}
		}
	}
	return out.Bytes(), nil
}

// ParseFileWithLineage reads rolloutPath, reconstructs any paginated fork lineage
// across sessions/ and archived_sessions/, and parses the resulting transcript.
func (a *Adapter) ParseFileWithLineage(rolloutPath string) (*adapter.Session, error) {
	raw, err := ReconstructLineage(rolloutPath, func(threadID string) (string, error) {
		return a.Locate(threadID)
	})
	if err != nil {
		// Fall back to direct file parse if parent is unavailable.
		direct, rerr := os.ReadFile(rolloutPath)
		if rerr != nil {
			return nil, rerr
		}
		return a.Parse(direct)
	}
	return a.Parse(raw)
}

func idFromRolloutFilename(path string) string {
	base := strings.TrimSuffix(filepath.Base(path), ".jsonl")
	return strings.TrimPrefix(base, "rollout-")
}
