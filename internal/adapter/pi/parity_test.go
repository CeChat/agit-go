package pi

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/CeChat/agit-go/internal/adapter"
)

func TestUserImageExtractionAndRestoration(t *testing.T) {
	validB64 := base64.StdEncoding.EncodeToString([]byte("\x89PNG\r\n\x1a\nfake-png-bytes"))
	raw := strings.Join([]string{
		`{"type":"session","version":3,"id":"pi-img-1","cwd":"/repo/img","timestamp":"2026-12-15T00:00:00Z"}`,
		`{"type":"message","id":"m1","parentId":null,"timestamp":"2026-12-15T00:00:01Z","message":{"role":"user","content":[{"type":"text","text":"Describe this screenshot"},{"type":"image","mimeType":"image/png","data":"` + validB64 + `"},{"type":"image","mimeType":"image/png","data":"!!!not-base64!!!"}]}}`,
		`{"type":"message","id":"m2","parentId":"m1","timestamp":"2026-12-15T00:00:02Z","message":{"role":"assistant","content":[{"type":"text","text":"It shows a dashboard."}]}}`,
		`{"type":"message","id":"m3","parentId":"m2","timestamp":"2026-12-15T00:00:03Z","message":{"role":"user","content":[{"type":"image","mimeType":"image/jpeg","data":"` + validB64 + `"}]}}`,
	}, "\n") + "\n"

	a := New()
	sess, err := a.Parse([]byte(raw))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	// Image-only user message (m3) must still be emitted as EventUserPrompt.
	if len(sess.Events) != 3 || sess.Events[2].Kind != adapter.EventUserPrompt {
		t.Fatalf("expected 3 events including image-only user prompt, got %+v", sess.Events)
	}

	imgs, rejected := a.ExtractUserImages([]byte(raw))
	if rejected != 1 {
		t.Fatalf("rejected = %d, want 1", rejected)
	}
	if len(imgs[0]) != 2 || imgs[0][1].Type != "image" || imgs[0][1].Image.Data != validB64 {
		t.Fatalf("extracted images[0] mismatch: %+v", imgs[0])
	}
	if len(imgs[2]) != 1 || imgs[2][0].Image.MimeType != "image/jpeg" {
		t.Fatalf("extracted images[2] mismatch: %+v", imgs[2])
	}

	restored, err := a.RenderWithImages(sess, imgs)
	if err != nil {
		t.Fatalf("RenderWithImages: %v", err)
	}
	if !strings.Contains(string(restored), `"mimeType":"image/png"`) || !strings.Contains(string(restored), validB64) {
		t.Fatalf("restored JSONL missing base64 image block: %s", string(restored))
	}
}

func TestPiAppendSystemPromptCommands(t *testing.T) {
	a := New()
	if got := a.StartCommandWith("/repo/app", "Be concise"); got != `cd '/repo/app' && pi --append-system-prompt 'Be concise'` {
		t.Fatalf("StartCommandWith = %q", got)
	}
	gotResume := a.ResumeCommandWithSystem("s1", "", "/repo/app", "-flag-like prompt", "system ctx")
	wantResume := `cd '/repo/app' && pi --session 's1' --append-system-prompt 'system ctx' -- '-flag-like prompt'`
	if gotResume != wantResume {
		t.Fatalf("ResumeCommandWithSystem = %q, want %q", gotResume, wantResume)
	}
}
