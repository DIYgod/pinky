package companion

import (
	"context"

	"github.com/DIYgod/pinky/internal/driver"
	"github.com/DIYgod/pinky/internal/screen"
)

// JudgedTarget returns the field that SetText is to write into for a typing
// the rules judged by an earlier read (GitHub issue #490): the input that has
// the focus now, or, with at, the one there, named by its node. What was
// looked at is then what gets the text, if something takes the focus meanwhile.
// It returns a driver.FocusTakenError when the rules did not judge that
// field. It costs one tree, about 5 to 50 ms.
//
// Without a field in the tree, the same tree is looked through for a secure
// field that the judged read did not show, when look has that due, and with
// one the typing is refused too. Else, and without a tree, the target is the
// one SetText finds itself, as with a nil j. guard says how that went, for
// the log: "looked", "partial" (the tree was cut short), "blind" (none came),
// or "" when a field was found or nothing looked.
func (c *Client) JudgedTarget(ctx context.Context, display int, j *driver.TypeJudged, look *driver.FocusLook, at *screen.Point) (to Target, guard string, err error) {
	to = Target{Point: at}
	if j == nil {
		return to, "", nil
	}
	t, err := c.Dump(ctx, DumpOptions{Display: display})
	if err != nil {
		return to, "blind", nil
	}
	return t.judge(j, look, at)
}

// judge is JudgedTarget on the tree t.
func (t *Tree) judge(j *driver.TypeJudged, look *driver.FocusLook, at *screen.Point) (to Target, guard string, err error) {
	to = Target{Point: at}
	w, n := t.field(at)
	// In split screen the app in front need not be the field's.
	app := w.Package
	if app == "" {
		app = t.foreground().ID
	}
	other := app != "" && j.App.ID != "" && app != j.App.ID
	if n == nil {
		switch {
		case j.Credential || !look.Due():
			return to, "", nil
		case j.NewSecure(t.Screen(ScreenOptions{}).Elements, other):
			return Target{}, "", &driver.FocusTakenError{Taken: driver.FocusSecure, Unsure: true}
		case t.Truncated:
			return to, "partial", nil
		}
		return to, "looked", nil
	}
	look.Known()
	f := driver.TypeFocus{Secure: n.Password, OtherApp: other}
	f.OtherField = f.Secure && !judgedNode(j, n)
	if taken := j.Check(f); taken != "" {
		return Target{}, "", &driver.FocusTakenError{Taken: taken}
	}
	if n.Handle != 0 {
		to = Target{Node: n.Handle, Window: w.ID}
	}
	return to, "", nil
}

// field is the input that has the focus, or with at the smallest editable node
// there, and its window. Without one the window is the one looked in, if any.
//
// Every window keeps a focus of its own, so only one window counts, as in the
// app's TextSetter.focusedOn: the one that has the phone's input focus, or,
// where none has (a display that was not touched last), the top-most
// application window. The other pane of a split screen and what lies behind a
// dialog have focused fields too, which no key reaches.
func (t *Tree) field(at *screen.Point) (Window, *Node) {
	if at == nil {
		w := t.focusWindow()
		return w, w.Root.find(func(best, n *Node) bool { return best == nil && n.Focused })
	}
	size := func(n *Node) int { r := n.Bounds.rect(); return r.W * r.H }
	for _, w := range t.Windows {
		if w.Type == WindowInputMethod {
			continue
		}
		if n := w.Root.find(func(best, n *Node) bool {
			return n.Bounds.rect().Contains(*at) && (best == nil || size(n) < size(best))
		}); n != nil {
			return w, n
		}
	}
	return Window{}, nil
}

// focusWindow is the window whose focus keys go to; the zero Window when
// there is none.
func (t *Tree) focusWindow() Window {
	var top Window
	found := false
	for _, w := range t.Windows {
		switch {
		case w.Type == WindowInputMethod:
		case w.Focused:
			return w
		case w.Type == WindowApplication && (!found || w.Layer > top.Layer):
			top, found = w, true
		}
	}
	return top
}

// find returns the editable node below n, or n itself, that better says is
// better than the best one so far, nil for none.
func (n *Node) find(better func(best, n *Node) bool) (best *Node) {
	var walk func(n *Node)
	walk = func(n *Node) {
		if n == nil {
			return
		}
		if n.Editable && better(best, n) {
			best = n
		}
		for _, c := range n.Children {
			walk(c)
		}
	}
	walk(n)
	return best
}

// judgedNode reports whether the secure field n is the one that was judged,
// by its resource id and name, and by its place when those do not tell it
// from another.
func judgedNode(j *driver.TypeJudged, n *Node) bool {
	f, name := j.Field, ownLabel(n)
	switch {
	case f == nil:
		return true
	case f.ID != n.ID, name != "" && f.Label != name:
		return false
	case !j.Alike && (name != "" || n.ID != ""):
		return true
	}
	return f.Bounds.Contains(n.Bounds.rect().Center())
}
