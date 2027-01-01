package android

import (
	"context"
	"strings"
	"time"

	"github.com/DIYgod/pinky/internal/driver"
	"github.com/DIYgod/pinky/internal/driver/android/companion"
)

// Looking at the focus again right before typing (GitHub issue #490): the
// rules judge a typing by a read made before it, and a field that takes the
// focus meanwhile must not get the text. With the companion the text goes
// into the very node that was looked at (companion.Client.JudgedTarget), so
// nothing can come between. Keys, a paste and Enter go to the focus,
// whatever it is by then.
//
// Without the companion only uiautomator tells a secure field, and it takes
// about 2.2 s. So the window that has the focus is compared with the one at
// the read first, which costs one short command: a prompt is a window of its
// own. uiautomator reads the screen again only when the window is another, or
// Pinky tapped since that read, which moves the focus within a window.

// focusWindowCmd prints the window that has the focus, one line a display.
const focusWindowCmd = "dumpsys window displays | grep -E 'mCurrentFocus=' || true"

// noteFocusWindow keeps the window that had the focus as a read by
// uiautomator began at at, for focusMoved.
func (d *Device) noteFocusWindow(at time.Time, win string) {
	d.stateMu.Lock()
	d.focusWinAt, d.focusWin = at, strings.TrimSpace(win)
	d.stateMu.Unlock()
}

// focusMoved reports whether the focus may be elsewhere than on the read
// that j was judged by, with win the window that has it now.
func (d *Device) focusMoved(j *driver.TypeJudged, win string) bool {
	d.stateMu.Lock()
	defer d.stateMu.Unlock()
	return win == "" || win != d.focusWin || d.focusWinAt.Before(j.ReadAt) || d.tapAt.After(d.focusWinAt)
}

// checkTyping returns a driver.FocusTakenError when the field with the focus
// on display is not one the rules judged; typed says the text went out
// before, and only Enter is left. It checks nothing for a nil j, or when the
// screen cannot be read. c is the companion, nil without one.
func (d *Device) checkTyping(ctx context.Context, c *companion.Client, display int, j *driver.TypeJudged, typed bool) error {
	var taken driver.FocusTaken
	switch {
	case j == nil:
		return nil
	case c != nil && (display == 0 || d.comp.displays()):
		if _, err := c.JudgedTarget(ctx, display, j, nil); err != nil {
			taken = err.(*driver.FocusTakenError).Taken
		}
	case display == 0:
		out, err := d.client.Shell(ctx, d.info.ID, focusWindowCmd)
		win := strings.TrimSpace(string(out))
		if err == nil && !d.focusMoved(j, win) {
			return nil
		}
		if _, restless := d.stillRestless(); restless {
			return nil // uiautomator would wait 10 s in vain
		}
		at := time.Now()
		t, err := d.dumpUI(ctx)
		if err != nil {
			d.cfg.logf("android: %s: typing without a look at the focus: %v", d.info.ID, err)
			return ctx.Err()
		}
		d.noteFocusWindow(at, win)
		taken = judgeDump(j, t)
	}
	if taken == "" {
		return nil
	}
	return &driver.FocusTakenError{Taken: taken, Typed: typed}
}

// judgeDump judges the input that has the focus in a uiautomator tree.
func judgeDump(j *driver.TypeJudged, t *uiTree) driver.FocusTaken {
	var n *uiNode
	var walk func(u *uiNode)
	walk = func(u *uiNode) {
		if n == nil && u.Focused && isInputNode(u) {
			n = u
		}
		for _, c := range u.Children {
			walk(c)
		}
	}
	for _, r := range t.Roots {
		walk(r)
	}
	if n == nil {
		return ""
	}
	app := t.Package()
	f := driver.TypeFocus{Secure: n.Password, OtherApp: app != "" && j.App.ID != "" && app != j.App.ID}
	if want := j.Field; f.Secure && want != nil {
		name := ownLabel(n)
		f.OtherField = want.ID != n.ResID || name != "" && want.Label != name ||
			(j.Alike || name == "" && n.ResID == "") && !want.Bounds.Contains(n.Bounds.Center())
	}
	return j.Check(f)
}
