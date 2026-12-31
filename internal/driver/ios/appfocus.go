package ios

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"time"

	"github.com/DIYgod/pinky/internal/screen"
)

// An app may name its focused element (axpAttrFocusedElement) while the
// element itself does not say that it has the focus (axpAttrIsFocused), as an
// app's own text field may not (GitHub issue #487, Flutter). A read asks the
// app when that would tell something: no element says it is focused, and one
// that is not listed as a text field has evidence of being one.

// appFocusWait bounds what a read waits for the answer, from when it asks.
// Answers take 5 to 60 ms, but SpringBoard's and AssistiveTouch's reads use
// the same session, one request at a time.
const appFocusWait = 500 * time.Millisecond

// wantsAppFocus reports whether a read of els is to ask for the focus.
func wantsAppFocus(els []raxElement) bool {
	want := false
	for i, e := range els {
		if e.Focused {
			return false
		}
		if i == 0 || want || !e.IsElement || !e.Visible || !e.HasFrame || !e.textEvidence() {
			continue
		}
		switch role, _ := raxRole(e, false); role {
		case screen.RoleInput, screen.RoleSwitch, screen.RoleCheckbox:
		default:
			want = true
		}
	}
	return want
}

// askAppFocus asks the app of a read, els, for its focused element, with one
// request, when wantsAppFocus says so. The function it returns waits for the
// answer, until appFocusWait after the asking, and returns nil without one.
//
// The request is not cut short then, which would break the session under
// everything else that uses it: one not sent yet is not sent, and one sent
// goes on in the background. An app that left one unanswered, which does
// break the session, is not asked again while its process runs.
func (d *Device) askAppFocus(ctx context.Context, rax *raxSession, els []raxElement) func() *axpObject {
	none := func() *axpObject { return nil }
	if len(els) == 0 || !wantsAppFocus(els) {
		return none
	}
	app := els[0].Object
	d.mu.Lock()
	mute := d.focusMute == app.PID
	d.mu.Unlock()
	if mute {
		return none
	}
	var off atomic.Bool
	got := make(chan *axpObject, 1)
	go func() {
		r, err := rax.requestUnless(context.WithoutCancel(ctx),
			axpRequest{Type: axpReqAttribute, Attribute: axpAttrFocusedElement, Object: app, Client: raxClientType}, &off)
		if err != nil {
			if errors.Is(err, errRAXTimeout) {
				d.mu.Lock()
				d.focusMute = app.PID
				d.mu.Unlock()
			}
			got <- nil
			return
		}
		o, _ := r.Result.(*axpObject)
		got <- o
	}()
	deadline := time.Now().Add(appFocusWait)
	return func() *axpObject {
		// An answer that is there counts, however late it is looked for.
		select {
		case o := <-got:
			return o
		default:
		}
		t := time.NewTimer(time.Until(deadline))
		defer t.Stop()
		select {
		case o := <-got:
			return o
		case <-t.C:
		case <-ctx.Done():
		}
		off.Store(true)
		return nil
	}
}

// markAppFocus returns els with the element o, the very same object, marked
// focused, if it is among them and has evidence of being a text field. It
// leaves els alone, which may be the session's pushed tree.
func markAppFocus(els []raxElement, o *axpObject) []raxElement {
	for i, e := range els {
		if i == 0 || e.Object == nil || e.Object.PID != o.PID || e.Object.ID != o.ID {
			continue
		}
		if !e.textEvidence() {
			return els
		}
		els = slices.Clone(els)
		els[i].Focused = true
		return els
	}
	return els
}
