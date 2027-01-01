package ios

import (
	"context"
	"slices"
	"time"
)

// Waiting for the on-screen keyboard after typing (GitHub issue #470).
//
// Type attaches Pinky's virtual keyboard, which hides the on-screen one, and
// removes it as it ends; the phone shows its own again a moment later (about
// 1.5 s on an iPhone 13 mini), and moves what sits on it, such as a search
// field and its close button. A read in between has the old places, and a tap
// by them hits the keyboard. So when the on-screen keyboard was up, Type waits
// until a walk shows it again; the gateway then waits for the picture to
// hold still, as after any action, and reads.
//
// Whether it was up is taken from the last read, when no input came after it.
// After a tap, most likely on the field, nothing tells: the keyboard may be
// on its way up. It is then expected, unless it did not come the last time it
// was, as with a hardware keyboard of the person's, until a read shows one.
//
// Only an agent's typing waits (TypeOptions.Judged), only after the text went
// in, and without inputMu, so that the person's touches do not.

// keyboardTiming bounds awaitKeyboard; tests shorten it.
type keyboardTiming struct {
	limit time.Duration // for the keyboard to come back
	walk  time.Duration // for one walk that looks for it
	poll  time.Duration // between looks
	left  time.Duration // without focus in the same app, which ends the wait
}

var keyboardTimes = keyboardTiming{limit: 3 * time.Second, walk: 1500 * time.Millisecond, poll: 150 * time.Millisecond, left: 800 * time.Millisecond}

// noteKeyboardLate is Type's note when the keyboard was not seen in time.
const noteKeyboardLate = "Pinky hid the on-screen keyboard to type and has not seen it come back yet. When it does, the field and what is beside it may move: observe again before you tap."

// readKeyboard is what the last read said of the on-screen keyboard.
type readKeyboard struct {
	at     time.Time // when the read began
	shown  bool
	absent bool // it was expected after a typing and did not come
}

// noteReadKeyboard keeps whether a read that began at at showed the keyboard.
func (d *Device) noteReadKeyboard(at time.Time, shown bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.kbRead.at, d.kbRead.shown = at, shown
	if shown {
		d.kbRead.absent = false
	}
}

// keyboardExpected reports whether the on-screen keyboard is up, or about to
// be, before Type attaches its own.
func (d *Device) keyboardExpected() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.kbRead.at.After(d.lastInputAt()) {
		return d.kbRead.shown
	}
	return !d.kbRead.absent
}

// awaitKeyboard waits until the on-screen keyboard shows again, once Pinky's
// own is gone, with the app of process front in front. submit says Return was
// pressed, and field is what was typed into, nil when not known: they tell a
// page the Return left, where no keyboard comes back. It returns how it went
// (TypeStats.Keyboard). Callers do not hold inputMu.
func (d *Device) awaitKeyboard(ctx context.Context, front int, submit bool, field *raxElement, tm keyboardTiming) string {
	input := d.lastInputAt()
	c := context.WithoutCancel(ctx) // a request cut short breaks the session
	focused := time.Now()
	for start := time.Now(); ; {
		rax, err := d.raxNow()
		if err != nil {
			return "unread"
		}
		app, el, err := rax.focusedIn(c)
		switch {
		case err != nil:
			return "unread"
		case el == nil || app.PID != front:
			// A keyboard extension reads as the app in front for a moment.
			if time.Since(focused) < tm.left {
				break
			}
			if submit && (app.PID != front || d.fieldGone(c, rax, field, tm.walk)) {
				return "left"
			}
			return "lost"
		default:
			focused = time.Now()
			lim := d.walkLimits()
			lim.Budget = min(lim.Budget, tm.walk)
			wctx, cancel := context.WithTimeout(c, lim.Budget+raxRequestTimeout)
			els, _, err := rax.walk(wctx, lim)
			cancel()
			if err != nil {
				return "unread"
			}
			if shown, _ := keyboardShown(els, d.screen()); shown {
				// A tree the phone pushed before this shows the old places.
				d.markInput()
				return "back"
			}
		}
		if d.lastInputAt() != input {
			return "input" // the person's
		}
		if time.Since(start) >= tm.limit {
			d.mu.Lock()
			d.kbRead.absent = true
			d.mu.Unlock()
			return "late"
		}
		if sleepCtx(ctx, tm.poll) != nil {
			return "canceled"
		}
	}
}

// fieldGone reports whether a walk made now, and whole, no longer has field.
func (d *Device) fieldGone(ctx context.Context, rax *raxSession, field *raxElement, budget time.Duration) bool {
	if field == nil || field.Object == nil {
		return false
	}
	lim := d.walkLimits()
	lim.Budget = min(lim.Budget, budget)
	ctx, cancel := context.WithTimeout(ctx, lim.Budget+raxRequestTimeout)
	defer cancel()
	els, complete, err := rax.walk(ctx, lim)
	if err != nil || !complete {
		return false
	}
	return !slices.ContainsFunc(els, func(e raxElement) bool {
		return e.Visible && e.Object != nil && (*e.Object == *field.Object || sameEditorKind(e, *field))
	})
}
