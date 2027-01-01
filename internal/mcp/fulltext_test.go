package mcp

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/DIYgod/pinky/internal/screen"
)

func TestObserveTextOfOneElement(t *testing.T) {
	h := newHarness(t)
	c := h.connect(t, "Claude Code")
	c.call(t, "phone_connect", map[string]any{"task": "Read an article"})
	h.dev.Show("dinely")
	long := strings.Repeat("文", 1200) + "END"
	e := screen.Element{Role: screen.RoleText, Label: strings.Repeat("文", 999) + "…", Source: screen.SourceTree,
		Path: "article", Bounds: screen.Rect{X: 40, Y: 900, W: 1000, H: 400}}
	e.SetFull(long)
	h.dev.SetOverlay([]screen.Element{e})
	text, _ := c.call(t, "phone_observe", nil)
	m := regexp.MustCompile(`(?m)^\[(\d+)\] text "文+…" @540,1100 clipped$`).FindStringSubmatch(text)
	if m == nil {
		t.Fatalf("not marked:\n%s", text)
	}
	r, _ := strconv.Atoi(m[1])
	text, isErr := c.call(t, "phone_observe", map[string]any{"ref": r, "offset": 1000, "limit": 200})
	if isErr || !regexp.MustCompile(`^settled · Pixel 9 · characters: 1000-1200 of 1203 · next offset: 1200 · version: [0-9a-f]{8}\n`).MatchString(text) ||
		!strings.HasSuffix(text, fmt.Sprintf("\n[%d] text %q", r, strings.Repeat("文", 200))) {
		t.Fatalf("a part:\n%s", text)
	}
	text, _ = c.call(t, "phone_observe", map[string]any{"ref": r, "offset": 1200})
	if !strings.HasSuffix(text, fmt.Sprintf("\n[%d] text \"END\"", r)) || strings.Contains(text, "next offset") || strings.Contains(text, "partial") {
		t.Fatalf("the last part:\n%s", text)
	}
	if text, isErr = c.call(t, "phone_observe", map[string]any{"offset": 5}); !isErr || !strings.HasPrefix(text, "error: invalid_argument") {
		t.Fatalf("offset without ref:\n%s", text)
	}
	// Clients that fill in every argument still get the screen.
	if text, isErr = c.call(t, "phone_observe", map[string]any{"ref": 0, "offset": 0, "limit": 0}); isErr || !strings.Contains(text, "screen 1080x2400") {
		t.Fatalf("zeros:\n%s", text)
	}
}
