package pi

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/CeChat/agit-go/internal/adapter"
	"github.com/google/uuid"
)

// UserImage holds an inline base64-encoded user image attachment (matching Rust pi.rs).
type UserImage struct {
	MimeType string `json:"mimeType"`
	Data     string `json:"data"`
}

// UserContentBlock represents an ordered text or image block inside a Pi user message.
type UserContentBlock struct {
	Type  string     `json:"type"` // "text" or "image"
	Text  string     `json:"text,omitempty"`
	Image *UserImage `json:"image,omitempty"`
}

// ValidateUserImage checks that mimeType is a supported image MIME type and data
// is valid non-empty base64.
func ValidateUserImage(img UserImage) error {
	switch strings.ToLower(strings.TrimSpace(img.MimeType)) {
	case "image/png", "image/jpeg", "image/jpg", "image/webp", "image/gif":
	default:
		return fmt.Errorf("pi: unsupported image mimeType %q", img.MimeType)
	}
	data := strings.TrimSpace(img.Data)
	if data == "" {
		return errors.New("pi: empty image data")
	}
	decoded, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		decoded, err = base64.RawStdEncoding.DecodeString(data)
		if err != nil {
			return fmt.Errorf("pi: invalid base64 image data: %w", err)
		}
	}
	if len(decoded) == 0 {
		return errors.New("pi: decoded image data is empty")
	}
	return nil
}

// ExtractUserImages extracts validated inline base64 UserImage content blocks
// keyed by the 0-based event index in Parse(raw).
func (a *Adapter) ExtractUserImages(raw []byte) (map[int][]UserContentBlock, int) {
	sess, err := a.Parse(raw)
	if err != nil || sess == nil {
		return nil, 0
	}
	lines := strings.Split(string(raw), "\n")
	out := make(map[int][]UserContentBlock)
	rejected := 0

	for idx, ev := range sess.Events {
		if ev.Kind != adapter.EventUserPrompt || ev.Line == nil {
			continue
		}
		lineIdx := *ev.Line - 1
		if lineIdx < 0 || lineIdx >= len(lines) {
			continue
		}
		var rec map[string]any
		if json.Unmarshal([]byte(lines[lineIdx]), &rec) != nil {
			continue
		}
		msg, _ := rec["message"].(map[string]any)
		if msg == nil {
			msg = rec
		}
		blocks, ok := msg["content"].([]any)
		if !ok {
			continue
		}
		hasImage := false
		for _, item := range blocks {
			if b, ok := item.(map[string]any); ok && strVal(b["type"]) == "image" {
				hasImage = true
				break
			}
		}
		if !hasImage {
			continue
		}
		var content []UserContentBlock
		for _, item := range blocks {
			b, ok := item.(map[string]any)
			if !ok {
				continue
			}
			switch strVal(b["type"]) {
			case "text":
				if t := strVal(b["text"]); t != "" {
					content = append(content, UserContentBlock{Type: "text", Text: t})
				}
			case "image":
				img := UserImage{
					MimeType: strVal(b["mimeType"]),
					Data:     strVal(b["data"]),
				}
				if ValidateUserImage(img) == nil {
					imgCopy := img
					content = append(content, UserContentBlock{Type: "image", Image: &imgCopy})
				} else {
					rejected++
				}
			}
		}
		if len(content) > 0 {
			out[idx] = content
		}
	}
	return out, rejected
}

// RenderWithImages renders a Session IR to Pi v3 JSONL while restoring inline
// base64 UserImage blocks for user prompt events present in images.
func (a *Adapter) RenderWithImages(session *adapter.Session, images map[int][]UserContentBlock) ([]byte, error) {
	if len(images) == 0 {
		return a.Render(session)
	}
	base, err := a.Render(session)
	if err != nil {
		return nil, err
	}
	// Map user prompt occurrence ordinal -> restored content blocks.
	userImgByOrdinal := make(map[int][]map[string]any)
	userOrd := 0
	for idx, ev := range session.Events {
		if ev.Kind == adapter.EventUserPrompt || ev.Kind == adapter.EventUserInterjection {
			if blocks, ok := images[idx]; ok && len(blocks) > 0 {
				var rawBlocks []map[string]any
				for _, b := range blocks {
					if b.Type == "text" {
						rawBlocks = append(rawBlocks, map[string]any{"type": "text", "text": b.Text})
					} else if b.Type == "image" && b.Image != nil {
						if ValidateUserImage(*b.Image) == nil {
							rawBlocks = append(rawBlocks, map[string]any{
								"type":     "image",
								"mimeType": b.Image.MimeType,
								"data":     b.Image.Data,
							})
						}
					}
				}
				if len(rawBlocks) > 0 {
					userImgByOrdinal[userOrd] = rawBlocks
				}
			}
			userOrd++
		}
	}
	if len(userImgByOrdinal) == 0 {
		return base, nil
	}

	var out bytes.Buffer
	sc := bufio.NewScanner(bytes.NewReader(base))
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	seenUser := 0
	for sc.Scan() {
		line := sc.Bytes()
		var rec map[string]any
		if json.Unmarshal(line, &rec) == nil && strVal(rec["type"]) == "message" {
			if msg, ok := rec["message"].(map[string]any); ok && strVal(msg["role"]) == "user" {
				if rawBlocks, ok := userImgByOrdinal[seenUser]; ok {
					msg["content"] = rawBlocks
					rec["message"] = msg
					if encoded, merr := json.Marshal(rec); merr == nil {
						out.Write(encoded)
						out.WriteByte('\n')
						seenUser++
						continue
					}
				}
				seenUser++
			}
		}
		out.Write(line)
		out.WriteByte('\n')
	}
	return out.Bytes(), sc.Err()
}

// StartCommandWith returns the shell command to start Pi with an optional
// --append-system-prompt argument (matching Rust pi.rs).
func (a *Adapter) StartCommandWith(cwd string, systemPrompt string) string {
	cmd := "pi"
	if strings.TrimSpace(cwd) != "" {
		cmd = "cd " + adapter.ShellQuote(cwd) + " && pi"
	}
	if strings.TrimSpace(systemPrompt) != "" {
		cmd += " --append-system-prompt " + adapter.ShellQuote(systemPrompt)
	}
	return cmd
}

// ResumeCommandWithSystem returns the shell command to resume a Pi session with
// optional --append-system-prompt and positional prompt (after `--`).
func (a *Adapter) ResumeCommandWithSystem(sessionID string, sessionPath string, cwd string, prompt string, systemPrompt string) string {
	target := sessionPath
	if target == "" {
		target = sessionID
	}
	if target == "" {
		return ""
	}
	cmd := "pi"
	if strings.TrimSpace(cwd) != "" {
		cmd = "cd " + adapter.ShellQuote(cwd) + " && pi"
	}
	cmd += " --session " + adapter.ShellQuote(target)
	if strings.TrimSpace(systemPrompt) != "" {
		cmd += " --append-system-prompt " + adapter.ShellQuote(systemPrompt)
	}
	if prompt != "" {
		cmd += " -- " + adapter.ShellQuote(prompt)
	}
	return cmd
}

// Ensure unused imports stay clean if needed.
var _ = time.RFC3339
var _ = uuid.NewString

func hasImageBlock(content any) bool {
	arr, ok := content.([]any)
	if !ok {
		return false
	}
	for _, item := range arr {
		if b, ok := item.(map[string]any); ok && strVal(b["type"]) == "image" {
			return true
		}
	}
	return false
}
