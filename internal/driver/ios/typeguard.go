package ios

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/DIYgod/pinky/internal/driver"
)

// Looking at the focus again right before keys go (GitHub issue #490).
//
// The rules judge a typing by a read of the screen made before it. A prompt
// for an Apple Account's secret opened after that read, took the focus and
// got the text. So Type asks what has the focus as late as it can: before it
// clears the field, right before Command-V, before the keyboard probes and
// the keys, and before Return. It sends nothing more when that is a secure
// field the rules did not judge, or a field with another app in front
// (driver.TypeJudged.Check).
//
// The app in front is compared, not the field's process: a web page's fields
// are WebKit's. When the focus cannot be read, or nothing has it, typing
// goes on as before (TypeStats.Guard counts both).
//
// The keys of one call to pressKeys go out without another look: 24 ms a
// character, so a long text typed by keys stays open to a prompt that comes
// in the middle of it. A paste is one shortcut.

// typeGuard is the part of a typeCall the check goes by.
type typeGuard struct {
	judged *driver.TypeJudged // nil: nothing is checked
	// app and el are the app in front and its focused element, nil for
	// none, as focusedField last read them.
	app, el *axpObject
	known   *raxElement // the focused element last read whole
	cleared bool        // the field's text was cleared
	typed   bool        // Command-V or the text's keys went out
	guards  []string    // how the looks went, each once, in order
}

// sent notes that the text goes out.
func (c *typeCall) sent() {
	if c != nil {
		c.typed = true
	}
}

func (g *typeGuard) noteGuard(result string) {
	if !slices.Contains(g.guards, result) {
		g.guards = append(g.guards, result)
	}
}

// guardStat is TypeStats.Guard.
func (g *typeGuard) guardStat() string { return strings.Join(g.guards, "+") }

// checkFocus reads what has the focus and returns a driver.FocusTakenError
// when the call may not type there. It costs three requests, of 5 to 60 ms
// each. Callers hold inputMu.
func (d *Device) checkFocus(ctx context.Context) error {
	tc := d.typing
	if tc == nil || tc.judged == nil {
		return nil
	}
	rax, err := d.typeRAX(ctx)
	if err == nil {
		tc.app, tc.el, err = rax.focusedIn(context.WithoutCancel(ctx))
	}
	if err != nil {
		tc.noteGuard("blind")
		return nil
	}
	return d.judgeFocus(ctx, true)
}

// judgeFocus is checkFocus for the focus focusedField just read. The element
// is read whole for its traits, one request; without fresh, a read of the
// same element made in this call does. An app may turn the one field it has
// into a secure one, so what was read a while ago does not tell.
func (d *Device) judgeFocus(ctx context.Context, fresh bool) error {
	tc := d.typing
	if tc == nil || tc.judged == nil {
		return nil
	}
	if tc.el == nil || tc.app == nil {
		tc.noteGuard("none")
		return nil
	}
	if fresh || tc.known == nil || tc.known.Object == nil || *tc.known.Object != *tc.el {
		rax, err := d.typeRAX(ctx)
		if err != nil {
			tc.noteGuard("blind")
			return nil
		}
		e, err := rax.element(context.WithoutCancel(ctx), tc.el)
		if err != nil {
			tc.noteGuard("blind")
			return nil
		}
		tc.known = &e
	}
	f := driver.TypeFocus{Secure: tc.known.secure(), OtherApp: d.otherFront(ctx, tc.judged, tc.app.PID)}
	f.OtherField = f.Secure && !judgedField(tc.judged, *tc.known, d.screen())
	if taken := tc.judged.Check(f); taken != "" {
		tc.noteGuard("refused")
		return &driver.FocusTakenError{Taken: taken, Cleared: tc.cleared, Typed: tc.typed}
	}
	tc.noteGuard("ok")
	return nil
}

// judgedField reports whether the secure field e is the one that was judged,
// by its identifier, name and placeholder, and by its place when those do
// not tell it from another. True when the judged field is not known.
func judgedField(j *driver.TypeJudged, e raxElement, si screenInfo) bool {
	f := j.Field
	if f == nil {
		return true
	}
	name, hint := strings.TrimSpace(e.Label), strings.TrimSpace(e.Placeholder)
	if f.ID != e.Ident || f.Hint != hint || name != "" && driver.NameOfField(f.Label) != name {
		return false
	}
	if !j.Alike && (name != "" || hint != "" || e.Ident != "") {
		return true
	}
	return e.HasFrame && f.Bounds.Contains(pixelRect(e.Frame, si.Scale, si.Width, si.Height).Center())
}

// readFront is the process a read found in front.
type readFront struct {
	at  time.Time // the read's screen.Screen.CapturedAt
	pid int
}

// keptFronts is how many reads' processes are kept: an action is judged by
// one of the last few reads.
const keptFronts = 16

// noteReadFront keeps the process a read found in front, for otherFront.
func (d *Device) noteReadFront(at time.Time, pid int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.fronts = append(d.fronts, readFront{at, pid})
	if n := len(d.fronts) - keptFronts; n > 0 {
		d.fronts = slices.Delete(d.fronts, 0, n)
	}
}

// otherFront reports whether the process pid, in front now, is known to be
// of another app than the one in front on the read that j was judged by.
func (d *Device) otherFront(ctx context.Context, j *driver.TypeJudged, pid int) bool {
	d.mu.Lock()
	i := slices.IndexFunc(d.fronts, func(f readFront) bool { return f.at.Equal(j.ReadAt) })
	known := i >= 0
	same := known && d.fronts[i].pid == pid
	d.mu.Unlock()
	if same {
		return false
	}
	if j.App.ID != "" {
		if app, ok := d.appForPID(ctx, uint64(pid)); ok {
			return app.ID != j.App.ID
		}
	}
	// A process that is no app, such as a prompt of the system's.
	return known
}
