package companion

import (
	"testing"

	"github.com/DIYgod/pinky/internal/driver"
	"github.com/DIYgod/pinky/internal/screen"
)

// Every window keeps a focus of its own: only the one keys go to counts, the
// window with the phone's focus or, where none has, the top-most app's.
func TestFieldOfTheFocusedWindow(t *testing.T) {
	pane := func(id, layer int, pkg string, focused, secure bool) Window {
		return Window{ID: id, Layer: layer, Type: WindowApplication, Package: pkg, Focused: focused,
			Root: &Node{Children: []*Node{{Handle: int64(10 * id), Editable: true, Focused: true, Password: secure, ID: pkg, Bounds: Bounds{0, 100 * id, 500, 100*id + 50}}}}}
	}
	dialog := Window{ID: 9, Layer: 9, Type: WindowApplication, Package: "notes", Focused: true, Root: &Node{Children: []*Node{{Handle: 90}}}}
	keyboard := pane(8, 20, "keyboard", true, false)
	keyboard.Type = WindowInputMethod
	quiet := dialog
	quiet.Focused = false
	for _, tc := range []struct {
		name    string
		windows []Window
		want    int64 // the field's node, 0 for none
		app     string
	}{
		{"split screen, the lower window has the focus", []Window{pane(2, 2, "mail", false, false), pane(1, 1, "notes", true, false)}, 10, "notes"},
		{"a secure field left focused in the other pane", []Window{pane(2, 2, "mail", false, true), pane(1, 1, "notes", true, false)}, 10, "notes"},
		{"a dialog without a field", []Window{dialog, pane(1, 1, "notes", false, false)}, 0, "notes"},
		{"no window has the focus", []Window{pane(1, 1, "mail", false, false), pane(2, 2, "notes", false, false)}, 20, "notes"},
		{"nor a dialog on top", []Window{quiet, pane(1, 1, "notes", false, false)}, 0, "notes"},
		{"the keyboard's own search box", []Window{keyboard, pane(1, 1, "notes", false, false)}, 10, "notes"},
	} {
		w, n := (&Tree{Windows: tc.windows}).field(nil)
		got := int64(0)
		if n != nil {
			got = n.Handle
		}
		if got != tc.want || w.Package != tc.app {
			t.Errorf("%s: node %d of %q, want %d of %q", tc.name, got, w.Package, tc.want, tc.app)
		}
	}
}

// The judged app is compared with that of the window the field is in.
func TestTargetInSplitScreen(t *testing.T) {
	tree := &Tree{Display: Display{Width: 1000, Height: 2000}, Windows: []Window{
		{ID: 2, Layer: 2, Type: WindowApplication, Package: "mail", Active: true, Bounds: Bounds{0, 0, 1000, 1000},
			Root: &Node{Handle: 20, Editable: true, Focused: true, Password: true, Bounds: Bounds{0, 10, 100, 20}}},
		{ID: 1, Layer: 1, Type: WindowApplication, Package: "notes", Focused: true, Bounds: Bounds{0, 1000, 1000, 2000},
			Root: &Node{Handle: 10, Editable: true, Focused: true, Bounds: Bounds{0, 1100, 100, 1200}}},
	}}
	to, _, err := tree.judge(&driver.TypeJudged{App: screen.App{ID: "notes"}}, &driver.FocusLook{}, nil)
	if err != nil || to != (Target{Node: 10, Window: 1}) {
		t.Errorf("target %+v, %v", to, err)
	}
	tree.Truncated, tree.Windows[1].Root = true, nil
	if _, guard, err := tree.judge(&driver.TypeJudged{App: screen.App{ID: "notes"}, Secure: tree.Screen(ScreenOptions{}).Elements}, &driver.FocusLook{}, nil); err != nil || guard != "partial" {
		t.Errorf("a tree cut short: %q, %v", guard, err)
	}
}
