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
// the log: "looked", "blind", or "" when a field was found or nothing looked.
func (c *Client) JudgedTarget(ctx context.Context, display int, j *driver.TypeJudged, look *driver.FocusLook, at *screen.Point) (to Target, guard string, err error) {
	to = Target{Point: at}
	if j == nil {
		return to, "", nil
	}
	t, err := c.Dump(ctx, DumpOptions{Display: display})
	if err != nil {
		return to, "blind", nil
	}
	app := t.foreground().ID
	other := app != "" && j.App.ID != "" && app != j.App.ID
	w, n := t.field(at)
	if n == nil {
		switch {
		case j.Credential || !look.Due():
			return to, "", nil
		case j.NewSecure(t.Screen(ScreenOptions{}).Elements, other):
			return Target{}, "", &driver.FocusTakenError{Taken: driver.FocusSecure, Unsure: true}
		case t.Truncated:
			return to, "blind", nil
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

// field is the focused editable node, or with at the smallest one there, of
// the top-most window that has one, the keyboard's left out.
func (t *Tree) field(at *screen.Point) (Window, *Node) {
	for _, w := range t.Windows {
		if w.Type == WindowInputMethod || w.Root == nil {
			continue
		}
		var found *Node
		size := 0
		var walk func(n *Node)
		walk = func(n *Node) {
			r := n.Bounds.rect()
			switch {
			case !n.Editable:
			case at == nil:
				if n.Focused && found == nil {
					found = n
				}
			case r.Contains(*at) && (found == nil || r.W*r.H < size):
				found, size = n, r.W*r.H
			}
			for _, c := range n.Children {
				walk(c)
			}
		}
		walk(w.Root)
		if found != nil {
			return w, found
		}
	}
	return Window{}, nil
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
