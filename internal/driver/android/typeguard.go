package android

import (
	"context"
	"strings"
	"time"

	"github.com/DIYgod/pinky/internal/driver"
	"github.com/DIYgod/pinky/internal/driver/android/companion"
	"github.com/DIYgod/pinky/internal/screen"
)

// Looking at the focus again right before typing (GitHub issue #490): the
// rules judge a typing by a read made before it, and a field that takes the
// focus meanwhile must not get the text. With the companion the text goes
// into the very node that was looked at (companion.Client.JudgedTarget).
// Keys, a paste and Enter go to the focus, whatever it is by then: there, and
// where no field reports the focus, the gap is small, not closed.
//
// When no field reports it, and the text was not judged as a credential, a
// secure field that the judged read did not show stops the typing too
// (driver.TypeJudged.NewSecure).
//
// Without the companion only uiautomator tells a secure field, and it takes
// about 2.2 s. So the window that has the focus is compared with the one at
// the read first, which costs one short command: a prompt is a window of its
// own. uiautomator reads the screen again only when the window is another, or
// Pinky tapped since that read, which moves the focus within a window, or that
// read found no focus.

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
func (d *Device) checkTyping(ctx context.Context, c *companion.Client, display int, j *driver.TypeJudged, look *driver.FocusLook, typed bool) error {
	var taken driver.FocusTaken
	var unsure bool
	switch {
	case j == nil:
		return nil
	case c != nil && (display == 0 || d.comp.displays()):
		_, guard, err := c.JudgedTarget(ctx, display, j, look, nil)
		d.logGuard(guard)
		if e, ok := err.(*driver.FocusTakenError); ok {
			taken, unsure = e.Taken, e.Unsure
		}
	case display == 0:
		out, err := d.client.Shell(ctx, d.info.ID, focusWindowCmd)
		win := strings.TrimSpace(string(out))
		unknown := j.Field == nil && !j.Credential && look.Pending()
		if err == nil && !d.focusMoved(j, win) && !unknown {
			return nil
		}
		if _, restless := d.stillRestless(); restless {
			d.logGuard("blind")
			return nil // uiautomator would wait 10 s in vain
		}
		at := time.Now()
		t, err := d.dumpUI(ctx)
		if err != nil {
			d.logGuard("blind")
			return ctx.Err()
		}
		d.noteFocusWindow(at, win)
		var guard string
		taken, guard = judgeDump(j, look, t)
		d.logGuard(guard)
		unsure = taken != "" && guard != ""
	}
	if taken == "" {
		return nil
	}
	return &driver.FocusTakenError{Taken: taken, Typed: typed, Unsure: unsure}
}

// logGuard logs how a look without a known focus went; "" logs nothing.
func (d *Device) logGuard(guard string) {
	if guard != "" {
		d.cfg.logf("android: %s: type: the phone tells no focused field: guard=%s", d.info.ID, guard)
	}
}

// judgeDump judges the input that has the focus in a uiautomator tree, or
// without one the secure fields in it. guard is "" when one has the focus, or
// no look was due, else how the look went.
func judgeDump(j *driver.TypeJudged, look *driver.FocusLook, t *uiTree) (taken driver.FocusTaken, guard string) {
	var n *uiNode
	var secure []screen.Element
	var walk func(u *uiNode)
	walk = func(u *uiNode) {
		if n == nil && u.Focused && isInputNode(u) {
			n = u
		}
		if u.Password && isInputNode(u) {
			secure = append(secure, screen.Element{Role: screen.RoleInput, Label: ownLabel(u), ID: u.ResID, States: []string{screen.StatePassword}})
		}
		for _, c := range u.Children {
			walk(c)
		}
	}
	for _, r := range t.Roots {
		walk(r)
	}
	app := t.Package()
	other := app != "" && j.App.ID != "" && app != j.App.ID
	if n == nil {
		switch {
		case j.Credential || !look.Due():
			return "", ""
		case j.NewSecure(secure, other):
			return driver.FocusSecure, "refused"
		}
		return "", "looked"
	}
	look.Known()
	f := driver.TypeFocus{Secure: n.Password, OtherApp: other}
	if want := j.Field; f.Secure && want != nil {
		name := ownLabel(n)
		f.OtherField = want.ID != n.ResID || name != "" && want.Label != name ||
			(j.Alike || name == "" && n.ResID == "") && !want.Bounds.Contains(n.Bounds.Center())
	}
	return j.Check(f), ""
}
