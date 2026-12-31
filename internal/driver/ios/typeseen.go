package ios

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// When the focused field cannot be read (an app that draws its own text
// field, such as Xianyu's search box: its element has no value, and empty it
// reads as a text with the placeholder), Type compares what the app shows
// before and after typing instead (GitHub issue #76). The text showing up
// in one more element means it went in; nothing changed at all means it did
// not, which for a paste is most likely iOS's Allow Paste prompt: such an
// app reads the pasteboard itself, iOS asks the person first, and nothing
// is pasted unless they allow it. Pinky cannot see that prompt: it is in
// neither the app's tree nor the screenshot. An app switch stops further
// input. An app that changed otherwise is a note for the agent, unless the
// field itself is found as it was (heldField); when nothing tells, as
// without a whole read before and after, typing is an error too (errUnread,
// GitHub issue #487), and Return is not pressed.
//
// A field whose value read before typing, and not after, has only itself to
// compare (heldField): a walk before every typing would cost up to a second
// for the sake of the few fields that stop answering.
//
// Only the accessibility tree is compared. OCR would also cover apps that
// show no text in their tree, but a screenshot here would bypass the
// capture gate that decides what Pinky may picture (observe's MayCapture).

// shownText is the text the app in front shows outside the keyboard, from
// one walk: each element's label, value and placeholder joined, counted.
type shownText struct {
	pid      int // the app's process
	items    map[string]int
	complete bool // the walk reached every element
}

// readShown walks the app in front for shownText; ok is false when
// remoteAXService cannot be asked or the walk failed. Callers hold inputMu.
func (d *Device) readShown(ctx context.Context) (shownText, bool) {
	els, complete, ok := d.walkShown(ctx, d.walkLimits())
	if !ok {
		return shownText{}, false
	}
	return shownFrom(els, complete), true
}

// walkShown is readShown's walk, within lim.
func (d *Device) walkShown(ctx context.Context, lim walkLimits) ([]raxElement, bool, bool) {
	rax, err := d.typeRAX(ctx)
	if err != nil {
		return nil, false, false
	}
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), lim.Budget+raxRequestTimeout)
	els, complete, err := rax.walk(wctx, lim)
	cancel()
	if err != nil || len(els) == 0 || els[0].Object == nil {
		return nil, false, false
	}
	return els, complete, true
}

// shownFrom turns a walk into shownText: the elements of the app's own
// process, outside a keyboard (a Keyboard element, or keys of iOS's own
// keyboard without one: systemKeys). The keyboard's process, and with it
// the suggestion bar that offers to paste, is left out, as it changes when
// the pasteboard does.
func shownFrom(els []raxElement, complete bool) shownText {
	s := shownText{pid: els[0].Object.PID, items: map[string]int{}, complete: complete}
	appPID := s.pid
	inKeyboard := make([]bool, len(els))
	sysKeys := systemKeys(els)
	for i, e := range els {
		if p := e.Parent; p > 0 && p < i {
			inKeyboard[i] = inKeyboard[p]
		}
		if e.Type == xcKeyboard || sysKeys[i] {
			inKeyboard[i] = true
		}
		if i == 0 || inKeyboard[i] || e.Object.PID != appPID || !e.IsElement || !e.Visible {
			continue
		}
		if e.Label == "" && e.Value == "" && e.Placeholder == "" {
			continue
		}
		s.items[e.Label+"\x00"+e.Value+"\x00"+e.Placeholder]++
	}
	return s
}

// showing counts the elements whose label or value holds text.
func (s shownText) showing(text string) int {
	text = strings.TrimSpace(text)
	if text == "" {
		return 0
	}
	n := 0
	for k, c := range s.items {
		label, rest, _ := strings.Cut(k, "\x00")
		value, _, _ := strings.Cut(rest, "\x00")
		if strings.Contains(label, text) || strings.Contains(value, text) {
			n += c
		}
	}
	return n
}

// same reports whether s and t show the same text.
func (s shownText) same(t shownText) bool {
	if len(s.items) != len(t.items) {
		return false
	}
	for k, c := range s.items {
		if t.items[k] != c {
			return false
		}
	}
	return true
}

// shownVerdict is what comparing the app before and after typing tells.
type shownVerdict int

const (
	shownUnknown   shownVerdict = iota // something changed, but not to show the text
	shownSeen                          // one more element shows the text
	shownUnchanged                     // the app shows exactly what it did
)

// compareShown tells what typing text did to an app that showed before
// and shows after. Unchanged needs both walks complete, and the text not
// shown before: typing the same text over itself changes nothing either.
func compareShown(before, after shownText, text string) shownVerdict {
	switch {
	case before.pid != after.pid:
		return shownUnknown
	case after.showing(text) > before.showing(text):
		return shownSeen
	case before.complete && after.complete && before.showing(text) == 0 && before.same(after):
		return shownUnchanged
	}
	return shownUnknown
}

// shownWait is how long checkUnread watches the app for the text, after
// the paste's own wait: apps redraw a moment after the keys.
const shownWait = 1500 * time.Millisecond

// heldField is the focused field as it was before typing: its element and
// its value, nil when unknown. front is the process of the app that was in
// front then, which need not be the field's own: a web page's fields are
// WebKit's.
//
// whole says that el was read whole, its label and place among the rest.
type heldField struct {
	el    raxElement
	whole bool
	value *string
	front int
}

// heldField describes the field typing goes into, from what was read of it
// already: el and value from focusedField (nil when that failed) and the
// element attachKeyboard read. It returns nil when neither knows it.
// Callers hold inputMu.
func (d *Device) heldField(el *axpObject, value *string) *heldField {
	var h heldField
	if c := d.typing; c != nil && c.snap != nil && c.snap.Object != nil && (el == nil || *el == *c.snap.Object) {
		h.el, h.whole, h.value = *c.snap, true, &c.snap.Value
	}
	if el != nil {
		h.el.Object, h.value = el, value
	}
	if h.el.Object == nil {
		return nil
	}
	if d.typing != nil {
		h.front = d.typing.front
	}
	return &h
}

// frontPID is the process of the app in front before typing, 0 when unknown.
func (h *heldField) frontPID() int {
	if h == nil {
		return 0
	}
	return h.front
}

// heldState is what a walk after typing shows of a held field.
type heldState int

const (
	heldUnknown heldState = iota // the walk does not have it, or it reads otherwise
	heldTook                     // it shows the text
	heldSame                     // it reads as before typing, or empty
	heldApart                    // heldUnknown, for a field of another process than the app, whose text shownText leaves out
)

// look finds the field in a walk (find), and tells what it shows of the text:
// in its value, or in a label that is another than before, as an app's own
// field may be named by what is in it (GitHub issue #487: `button "hello"`).
// Appended text that leaves the value as it was does not count.
func (h *heldField) look(els []raxElement, text string, appended bool, spaces string) heldState {
	at, itself := h.find(els)
	if at < 0 {
		return heldUnknown
	}
	v, label := els[at].Value, els[at].Label
	same := h.value != nil && v == *h.value
	relabeled := h.whole && strings.TrimSpace(label) != strings.TrimSpace(h.el.Label)
	switch {
	case !(appended && (h.value == nil || same)) && typedAs(v, text, appended, h.value, spaces):
		return heldTook
	case relabeled && typedAs(label, text, appended, &h.el.Label, spaces):
		return heldTook
	case !itself || relabeled:
	case same, h.value != nil && (v == "" || v == els[at].Placeholder):
		// Typing clears the field first, which then has its placeholder.
		return heldSame
	}
	return heldUnknown
}

// find returns where the field is in a walk, -1 when that cannot be told:
//
//   - the very same element;
//   - else, as apps build theirs anew, the only one of its kind, with an
//     identifier or a label to know it by;
//   - else the only one like it but for the label, which may show the text
//     now: where the field was, or, for one the phone calls a text field (the
//     translator's role), anywhere. A button elsewhere that has the text is
//     not the field.
//
// itself is false for the last, which only the text can tell to be the field.
func (h *heldField) find(els []raxElement) (at int, itself bool) {
	only := func(is func(raxElement) bool) int {
		at := -1
		for i, e := range els {
			if e.Object == nil || !is(e) {
				continue
			}
			if at >= 0 {
				return -1
			}
			at = i
		}
		return at
	}
	if i := only(func(e raxElement) bool { return *e.Object == *h.el.Object }); i >= 0 {
		return i, true
	}
	if !h.whole {
		return -1, false
	}
	if h.el.Ident != "" || strings.TrimSpace(h.el.Label) != "" {
		if i := only(func(e raxElement) bool { return sameEditorKind(e, h.el) }); i >= 0 {
			return i, true
		}
	}
	alike := func(e raxElement) bool {
		e.Label = h.el.Label
		return sameEditorKind(e, h.el) && e.textEvidence() == h.el.textEvidence()
	}
	if i := only(func(e raxElement) bool {
		there := e
		there.Label = h.el.Label
		return alike(e) && sameEditorElement(there, h.el)
	}); i >= 0 {
		return i, false
	}
	if h.el.AXRole == axpRoleTextField {
		return only(alike), false
	}
	return -1, false
}

// checkUnread is checkTyped for a field that cannot be read: it compares
// what the app shows now with before (nil when it was not read before
// typing), as described at the top of this file, and asks inField (nil when
// the field is unknown) what the field shows. frontPID is the
// app in front before typing, for when before does not tell. Callers hold
// inputMu.
func (d *Device) checkUnread(ctx context.Context, text string, before *shownText, frontPID int, inField func([]raxElement) heldState, method string, st *TypeStats) (string, error) {
	const unread = "Pinky could not read the field back to check the text; look at the screen to be sure."
	st.Checked = "unreadable"
	if before == nil && inField == nil {
		return "", d.unreadError(ctx, method, st)
	}
	pid := frontPID
	if before != nil {
		pid = before.pid
	}
	verdict, changed := shownUnknown, false
	lastPID := pid
	for deadline := time.Now().Add(shownWait); ; {
		els, complete, ok := d.walkShown(ctx, d.walkLimits())
		if !ok {
			verdict, changed = shownUnknown, false
			break
		}
		after := shownFrom(els, complete)
		lastPID = after.pid
		if before != nil {
			verdict = compareShown(*before, after, text)
			// A walk cut short differs by what it did not reach.
			changed = before.complete && after.complete && !before.same(after)
		}
		if inField != nil && after.pid == pid {
			switch inField(els) {
			case heldTook:
				verdict = shownSeen
			case heldSame:
				// Whatever else changed is not the text.
				changed = false
			case heldApart:
				if verdict == shownUnchanged {
					verdict = shownUnknown
				}
			}
		}
		if verdict == shownSeen || !time.Now().Before(deadline) {
			break
		}
		if err := sleepCtx(ctx, 150*time.Millisecond); err != nil {
			return "", err
		}
	}
	// A keyboard extension may briefly be in front. If the original app
	// never came back, a note alone would allow the keys fallback or Return.
	if lastPID != pid {
		return "", errOtherApp
	}
	switch verdict {
	case shownSeen:
		st.Checked = "shown"
		return "", nil
	case shownUnchanged:
		st.Checked = "unchanged"
		return "", notTakenError(method, d.frontName(ctx))
	}
	if !changed {
		return "", d.unreadError(ctx, method, st)
	}
	return unread, nil
}

// unreadError is errUnread, with what to do about iOS's Allow Paste prompt
// (pasteAdvice) when the text was pasted and the field never showed a change:
// the prompt may be up (seen in GitHub issue #487). Callers hold inputMu.
func (d *Device) unreadError(ctx context.Context, method string, st *TypeStats) error {
	if method != "paste" || st.Confirmed {
		return errUnread
	}
	return fmt.Errorf("%w. %s", errUnread, pasteAdvice(d.frontName(ctx)))
}

// frontName names the app in front for an error, "the app" when unknown.
func (d *Device) frontName(ctx context.Context) string {
	if a, ok := d.foregroundApp(ctx); ok && a.Name != "" {
		return a.Name
	}
	return "the app"
}

// errUnread is checkUnread's error when nothing tells whether the text went
// in: the field could not be read back, and what the app shows could not be
// compared.
var errUnread = errors.New("type: Pinky could not read the field back, and nothing else it could read tells whether the text went in: look at the screen, and type again only if the text is not in the field")

// errOtherApp is checkUnread's error when the last walk was of another
// process than the one before typing. That one may have been a keyboard
// extension, so it does not say that the app changed. keysFallback does not
// take it: keys would go to whatever is in front.
var errOtherApp = errors.New("type: the app in front is not the one Pinky read before typing, so it cannot tell whether the text went in: look at the screen, and check the field before typing again")

// errNotTaken marks checkUnread's error: the screen did not change.
var errNotTaken = errors.New("type: the screen reads as it did before typing, so the text most likely did not go in")

// notTakenError is checkUnread's error when the app shows exactly what it
// did before typing. A paste names iOS's Allow Paste prompt and where the
// person turns it off for app.
func notTakenError(method, app string) error {
	if method != "paste" {
		return fmt.Errorf("%w: look at the screen, and if the text is not there, tap the field until it shows a cursor or the keyboard, then type again", errNotTaken)
	}
	return fmt.Errorf("%w. %s. If no such prompt came up, tap the field until it shows a cursor or the keyboard, then type again", errNotTaken, pasteAdvice(app))
}

// pasteAdvice tells an agent of iOS's Allow Paste prompt, which app may have
// up after a paste, and where the person turns it off.
func pasteAdvice(app string) string {
	return fmt.Sprintf("Pinky types by pasting, and if %s reads pasted text itself, iOS may be asking the person to Allow Paste, which Pinky cannot see on the screen; unanswered, nothing is pasted. Call phone_handoff and ask the person to tap Don't Allow if the prompt is showing (Pinky has put their own clipboard back, so Allow Paste would paste that), and to set Settings › %s › Paste from Other Apps to Allow; then type again", app, app)
}

// An app whose own text boxes never report focus (GitHub issue #449,
// Xianyu): the search box takes the paste all the same, and the chat's box
// most likely gives up its focus when Pinky's keyboard hides the on-screen
// one, which keepFocus cannot mend without an editor to go by. Neither can
// be told from an app where no box was tapped, so Type stays an error, but
// one that says what was seen. The text showing now is no proof either: a
// list of earlier searches or a message that came may hold it.

// errUnfocusedShown is checkTyped's error when nothing has focus and the
// app shows the text where it did not before typing.
var errUnfocusedShown = errors.New("type: the app in front reports no field with focus, so Pinky cannot check the field, but the app now shows the text in one more place, which may be the field or something else, such as a suggestion or an earlier search: look at the screen, and do not type it again if it is in the field")

// errUnfocusedKeyboard is checkTyped's error when nothing has focus and an
// on-screen keyboard showed before typing.
var errUnfocusedKeyboard = errors.New("type: the app in front reports no field with focus, though the on-screen keyboard was showing, so Pinky cannot tell whether the text went in. Typing attaches a keyboard of Pinky's, which hides the on-screen keyboard, and some apps' own fields may give up focus when it hides; typing again may then fail the same way: look at the screen, and if the text is not in the field, tap the field to bring back the on-screen keyboard and enter the text by tapping its keys")

// errUnfocusedBoth is errUnfocusedShown when an on-screen keyboard showed
// before typing, with what to do when the text is elsewhere.
var errUnfocusedBoth = fmt.Errorf("%w. If it is not, typing again will most likely fail the same way, as Pinky's keyboard hides the on-screen one and some apps' own fields may give up focus then: tap the field to bring back the on-screen keyboard and enter the text by tapping its keys", errUnfocusedShown)

// unfocusedWalk bounds each of the two walks for an app that reports no
// focus: one cut short tells nothing, and typing waits for them.
const unfocusedWalk = 3 * time.Second

func (d *Device) unfocusedLimits() walkLimits {
	lim := d.walkLimits()
	lim.Budget = min(lim.Budget, unfocusedWalk)
	return lim
}

// lookUnfocused asks which field has focus as Type begins and, when none
// has, keeps what the app shows, for unfocusedError. A walk that breaks the
// session is made up for by connecting again. Callers hold inputMu.
func (d *Device) lookUnfocused(ctx context.Context) {
	c := d.typing
	rax, err := d.raxNow()
	if c == nil || err != nil {
		return
	}
	if el, err := rax.focusedElement(context.WithoutCancel(ctx)); err != nil || el != nil {
		return
	}
	c.none = true
	els, complete, ok := d.walkShown(ctx, d.unfocusedLimits())
	if !ok {
		if _, err := d.raxNow(); err != nil {
			c.lost = true
			d.typeRAX(ctx)
		}
		return
	}
	if complete {
		s := shownFrom(els, complete)
		c.unfocused = &s
	}
	c.keyboard, _ = keyboardShown(els, d.screen())
}

// unfocusedError is checkTyped's error when nothing had focus before
// typing nor, as far as the phone says, after. The text counts as new only
// next to a whole walk of the same process before: the keyboard's may read
// as the app in front for a moment. Callers hold inputMu.
func (d *Device) unfocusedError(ctx context.Context, text string) error {
	c := d.typing
	if c == nil {
		return errUnfocused
	}
	if c.unfocused != nil {
		if els, complete, ok := d.walkShown(ctx, d.unfocusedLimits()); ok {
			after := shownFrom(els, complete)
			if after.pid == c.unfocused.pid && after.showing(text) > c.unfocused.showing(text) {
				if c.keyboard {
					return errUnfocusedBoth
				}
				return errUnfocusedShown
			}
		}
	}
	if c.keyboard {
		return errUnfocusedKeyboard
	}
	return errUnfocused
}
