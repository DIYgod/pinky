package screen

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSetFull(t *testing.T) {
	e := Element{Ref: 3, Role: RoleText, Label: "The app's own…", States: []string{StateSelected}}
	e.SetFull("The app's own…")
	if e.Clipped || e.Full != "" || e.Line() != `[3] text "The app's own…" selected` {
		t.Fatalf("the app's ellipsis: %+v", e)
	}
	e.SetFull("The app's own words, and SECRET more")
	if !e.Clipped || e.FullCut || e.Line() != `[3] text "The app's own…" selected clipped` || e.Has(StateClipped) {
		t.Fatalf("a cut label: %+v, line %s", e, e.Line())
	}
	if b, err := json.Marshal(e); err != nil || strings.Contains(string(b), "SECRET") {
		t.Fatalf("the text past the cut is in JSON: %s, %v", b, err)
	}
	e.DropFull()
	if !e.Clipped || e.Full != "" {
		t.Fatalf("dropped: %+v", e)
	}
}

// The end of Full never splits a number, whose first part would not look
// like a code any more.
func TestSetFullBound(t *testing.T) {
	for _, c := range []struct {
		name, full string
		want       int
	}{
		{"just fits", strings.Repeat("文", MaxFull), MaxFull},
		{"too long", strings.Repeat("文", MaxFull+1), MaxFull},
		{"a number across the end", strings.Repeat("文", MaxFull-3) + "482913", MaxFull - 3},
		{"a grouped number across the end", strings.Repeat("文", MaxFull-4) + "482 913", MaxFull - 4},
		{"a number that ends there", strings.Repeat("文", MaxFull-6) + "482913文", MaxFull},
	} {
		e := Element{Label: "文…"}
		e.SetFull(c.full)
		if n := len([]rune(e.Full)); n != c.want || e.FullCut != (c.want < len([]rune(c.full))) {
			t.Errorf("%s: kept %d runes, cut %v, want %d", c.name, n, e.FullCut, c.want)
		}
	}
}
