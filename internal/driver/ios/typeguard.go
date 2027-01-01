package ios

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/DIYgod/pinky/internal/driver"
	"github.com/DIYgod/pinky/internal/screen"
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
// are WebKit's.
//
// When the focus cannot be read, or nothing has it, and the text was not
// judged as a credential, Type walks the app in front, once before the first
// key and again only when a focus it knew is gone (driver.FocusLook), and
// stops when that shows a secure field the judged read did not have
// (lookSecure). Apps whose fields never report the focus are typed into as
// before, and so is everything when the walk fails.
//
// None of this closes the gap, it makes it small: a prompt may still come
// between the last answer and the key.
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
	unseen  driver.FocusLook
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
	if err != nil {
		return d.lookSecure(ctx, "blind")
	}
	if tc.app, tc.el, err = rax.focusedIn(context.WithoutCancel(ctx)); err != nil {
		tc.lost = true // connect again if that broke the session
		return d.lookSecure(ctx, "blind")
	}
	return d.judgeFocus(ctx, true)
}

// lookSecure is checkFocus where the phone does not tell what has the focus
// (why: "none" or "blind"): a walk made now, never a tree from before, of up
// to about a second, and unfocusedWalk at most.
func (d *Device) lookSecure(ctx context.Context, why string) error {
	tc := d.typing
	if tc.judged.Credential || !tc.unseen.Due() {
		tc.noteGuard(why)
		return nil
	}
	els, complete, ok := d.walkShown(ctx, d.unfocusedLimits())
	if !ok {
		tc.lost = true
		tc.noteGuard("blind")
		return nil
	}
	j := *tc.judged
	if was, ok := d.judgedSecure(j.ReadAt); ok {
		// With those the agent was not shown, as under the keyboard, which
		// Pinky's own hides.
		j.Secure = was
	}
	if j.NewSecure(secureFields(els, true), d.otherFront(ctx, &j, els[0].Object.PID) != frontSame) {
		tc.noteGuard("refused")
		return &driver.FocusTakenError{Taken: driver.FocusSecure, Cleared: tc.cleared, Typed: tc.typed, Unsure: true}
	}
	if !complete {
		tc.noteGuard("partial")
		return nil
	}
	tc.noteGuard("looked")
	return nil
}

// secureFields are the secure fields of a walk, those on the screen alone
// with visible, as driver.TypeJudged.NewSecure compares them.
func secureFields(els []raxElement, visible bool) []screen.Element {
	var out []screen.Element
	for _, e := range els {
		if !e.secure() || visible && !e.Visible {
			continue
		}
		out = append(out, screen.Element{Role: screen.RoleInput, Label: strings.TrimSpace(e.Label), ID: e.Ident,
			Hint: strings.TrimSpace(e.Placeholder), States: []string{screen.StatePassword}, Unidentified: e.Bare && e.Ident == ""})
	}
	return out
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
	if (tc.el == nil || tc.app == nil) && (tc.known != nil || tc.snap != nil) {
		// A keyboard extension reads as the app in front for a moment while
		// Pinky's keyboard comes or goes, with nothing focused.
		if err := d.refindFocus(ctx); err != nil {
			return err
		}
		fresh = true
	}
	if tc.el == nil || tc.app == nil {
		return d.lookSecure(ctx, "none")
	}
	if fresh || tc.known == nil || tc.known.Object == nil || *tc.known.Object != *tc.el {
		rax, err := d.typeRAX(ctx)
		if err != nil {
			return d.lookSecure(ctx, "blind")
		}
		e, err := rax.element(context.WithoutCancel(ctx), tc.el)
		if err != nil {
			tc.lost = true
			return d.lookSecure(ctx, "blind")
		}
		tc.known = &e
	}
	tc.unseen.Known()
	front := d.otherFront(ctx, tc.judged, tc.app.PID)
	f := driver.TypeFocus{Secure: tc.known.secure(), OtherApp: front == frontOther}
	if f.Secure && front == frontUnknown {
		f.OtherApp = true // a credential goes only where it is known to belong
	}
	f.OtherField = f.Secure && !judgedField(tc.judged, *tc.known, d.screen())
	if taken := tc.judged.Check(f); taken != "" {
		tc.noteGuard("refused")
		return &driver.FocusTakenError{Taken: taken, Cleared: tc.cleared, Typed: tc.typed}
	}
	tc.noteGuard("ok")
	return nil
}

// How long a focus that was there is asked for again before "none" counts.
const (
	refindWait = 300 * time.Millisecond
	refindPoll = 50 * time.Millisecond
)

// refindFocus asks for the focus, which nothing has, for refindWait.
func (d *Device) refindFocus(ctx context.Context) error {
	tc := d.typing
	for deadline := time.Now().Add(refindWait); time.Now().Before(deadline); {
		if err := sleepCtx(ctx, refindPoll); err != nil {
			return err
		}
		rax, err := d.typeRAX(ctx)
		if err != nil {
			return nil
		}
		app, el, err := rax.focusedIn(context.WithoutCancel(ctx))
		if err != nil {
			tc.lost = true
			return nil
		}
		if el != nil {
			tc.app, tc.el = app, el
			return nil
		}
	}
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

// readFront is the process a read found in front, with the secure fields of
// its tree, those not shown too.
type readFront struct {
	at     time.Time // the read's screen.Screen.CapturedAt
	pid    int
	secure []screen.Element
}

// keptFronts is how many reads' processes are kept: an action is judged by
// one of the last few reads.
const keptFronts = 16

// noteReadFront keeps the process a read found in front, for otherFront, and
// its secure fields, for lookSecure.
func (d *Device) noteReadFront(at time.Time, pid int, secure []screen.Element) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.fronts = append(d.fronts, readFront{at, pid, secure})
	if n := len(d.fronts) - keptFronts; n > 0 {
		d.fronts = slices.Delete(d.fronts, 0, n)
	}
}

// judgedSecure returns the secure fields of the read made at at; ok is false
// when that is not one of the last reads.
func (d *Device) judgedSecure(at time.Time) (secure []screen.Element, ok bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if i := slices.IndexFunc(d.fronts, func(f readFront) bool { return f.at.Equal(at) }); i >= 0 {
		return d.fronts[i].secure, true
	}
	return nil, false
}

// frontIs is what is known of the app in front now against the judged one.
type frontIs int

const (
	frontUnknown frontIs = iota
	frontSame
	frontOther
)

// otherFront compares the process pid, in front now, with the app in front on
// the read that j was judged by. It is another one only when the phone's lists
// say so: an app with another bundle id, or none of the apps, such as a prompt
// of the system's. A list that did not come, or a judged read without an app
// id, leaves it unknown, which does not stop an ordinary typing.
func (d *Device) otherFront(ctx context.Context, j *driver.TypeJudged, pid int) frontIs {
	d.mu.Lock()
	i := slices.IndexFunc(d.fronts, func(f readFront) bool { return f.at.Equal(j.ReadAt) })
	same := i >= 0 && d.fronts[i].pid == pid
	d.mu.Unlock()
	if same {
		return frontSame
	}
	if j.App.ID == "" {
		return frontUnknown
	}
	if app, ok := d.appForPID(ctx, uint64(pid)); ok {
		if app.ID == j.App.ID {
			return frontSame
		}
		return frontOther
	}
	d.svcMu.Lock()
	defer d.svcMu.Unlock()
	if _, noApp := d.pidMiss[uint64(pid)]; noApp { // listed, and no app
		return frontOther
	}
	return frontUnknown
}
