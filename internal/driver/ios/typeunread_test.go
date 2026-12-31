package ios

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/DIYgod/pinky/internal/driver"
)

// A field whose value reads at first and then gets no answer (GitHub issue
// #487): typing is settled, and Return pressed, only when something shows
// that the text went in.
func TestTypeFieldStopsAnswering(t *testing.T) {
	const text = "ละคร" // keys cannot type it
	for _, tc := range []struct {
		name    string
		okReads int // value reads before the first without an answer
		takes   string
		append  bool
		value   string // the field's text before
		checked string
		err     error
	}{
		// The read right before the paste fails: what the app shows is kept then.
		{"before the paste, taken", 1, text, false, "", "shown", nil},
		{"before the paste, not taken", 1, "", false, "", "unchanged", errNotTaken},
		// The read after the paste fails: only the field itself is known.
		{"after the paste, taken", 2, text, false, "old", "shown", nil},
		{"after the paste, not taken", 2, "", false, "old", "unreadable", errUnread},
		{"after the paste, cut", 2, "ละ", false, "", "unreadable", errUnread},
		{"appended, taken", 2, text, true, "old ", "shown", nil},
		{"appended, not taken", 2, "", true, "old ", "unreadable", errUnread},
		{"appended to the same text, not taken", 2, "", true, text, "unreadable", errUnread},
		// The paste showed, and the read back fails.
		{"after it showed", 3, text, false, "", "same", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newHungFieldPhone(true)
			p.okReads, p.takes, p.value = tc.okReads, tc.takes, tc.value
			st, note, err := p.typeHere(t, text, driver.TypeOptions{Append: tc.append, Submit: true})
			if !errors.Is(err, tc.err) || st.Checked != tc.checked || note != "" {
				t.Errorf("checked %q, note %q, error %v; want %q, %v", st.Checked, note, err, tc.checked, tc.err)
			}
			if st.Value != "ok+timeout" {
				t.Errorf("value reads %q", st.Value)
			}
			returned := p.strokes[len(p.strokes)-1].usage == keyEnter
			if returned != (tc.err == nil) {
				t.Errorf("Return pressed: %v, error %v", returned, err)
			}
			if err != nil && !strings.HasSuffix(err.Error(), "Return was not pressed") {
				t.Errorf("error %q", err)
			}
		})
	}
}

// A field that reads costs no walk of the app: what it held is remembered
// alone.
func TestTypeReadableFieldWalksNothing(t *testing.T) {
	p := newHungFieldPhone(false)
	p.takes = "lamp"
	p.afterPaste = func(int) (int, string) { return hungApp.PID, "lamp" }
	walked := 0
	s := p.d.rax
	answer := s.answer
	s.answer = func(r axpRequest) (*axpResponse, error) {
		if r.Type == axpReqAttributes {
			walked++
		}
		return answer(r)
	}
	st, note, err := p.typeHere(t, "lamp", driver.TypeOptions{})
	if err != nil || note != "" || st.Checked != "same" || walked != 0 {
		t.Errorf("checked %q, note %q, error %v, %d elements read whole", st.Checked, note, err, walked)
	}
}

// Without remoteAXService nothing tells.
func TestTypeWithoutRAX(t *testing.T) {
	p := newHungFieldPhone(false)
	p.d.rax = nil
	p.takes = "lamp"
	st, _, err := p.typeHere(t, "lamp", driver.TypeOptions{Submit: true})
	if !errors.Is(err, errUnread) || st.Checked != "unreadable" || p.strokes[len(p.strokes)-1].usage == keyEnter {
		t.Errorf("checked %q, error %v, keys %s", st.Checked, err, strokesText(p.strokes))
	}
}

// checkUnread's comparison without the text: a whole read before and after
// that differ are a note, and anything less tells nothing.
func TestCheckUnreadTellsNothing(t *testing.T) {
	for _, tc := range []struct {
		name     string
		complete bool
		before   []raxElement
		noted    bool
	}{
		{"changed otherwise", true, chatWalk(false, "typing"), true},
		{"cut short before", false, chatWalk(false, "typing"), false},
		{"cut short, the same", false, chatWalk(false), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newUnfocusedPhone(chatWalk(false))
			before := shownFrom(tc.before, tc.complete)
			var st TypeStats
			note, err := p.d.checkUnread(t.Context(), "lamp", &before, 0, nil, "paste", &st)
			if (note != "") != tc.noted || (err == nil) != tc.noted || err != nil && !errors.Is(err, errUnread) {
				t.Errorf("note %q, error %v", note, err)
			}
		})
	}
}

// Whether a walk shows the text in the field held before typing: in the
// same element, or in the only one of its kind.
func TestHeldFieldLook(t *testing.T) {
	el := func(id uint64, label, value string) raxElement {
		return raxElement{Object: &axpObject{PID: 300, ID: id}, Type: xcButton, AXRole: axpRoleTextField, Label: label, Value: value}
	}
	placed := func(e raxElement, y float64) raxElement {
		e.Frame, e.HasFrame = axpRect{X: 20, Y: y, W: 300, H: 40}, true
		return e
	}
	button := func(id uint64, label string, y float64) raxElement {
		e := placed(el(id, label, ""), y)
		e.AXRole = axpRoleButton
		return e
	}
	entry := func(id uint64, label string, y float64) raxElement {
		e := button(id, label, y)
		e.Traits = traitTextEntry
		return e
	}
	old := "old "
	for _, tc := range []struct {
		name     string
		field    raxElement
		value    *string
		els      []raxElement
		appended bool
		want     heldState
	}{
		{"the same element", el(2, "", ""), nil, []raxElement{el(2, "", "lamp")}, false, heldTook},
		{"another element shows it", el(2, "Name", ""), nil, []raxElement{el(2, "Name", ""), el(3, "Name", "lamp")}, false, heldUnknown},
		{"built anew", el(2, "Name", ""), nil, []raxElement{el(9, "Name", "lamp")}, false, heldTook},
		{"built anew, no name", el(2, "", ""), nil, []raxElement{el(9, "", "lamp")}, false, heldTook},
		{"its label shows it", el(2, "Name", ""), nil, []raxElement{el(2, "lamp", "")}, false, heldTook},
		{"its label shows it, appended", el(2, "old ", ""), nil, []raxElement{el(2, "old lamp", "")}, true, heldTook},
		{"its label was the text before", el(2, "lamp", ""), nil, []raxElement{el(2, "lamp", "")}, false, heldUnknown},
		{"built anew, its label shows it", el(2, "Name", ""), nil, []raxElement{el(9, "lamp", "")}, false, heldTook},
		{"built anew, another label", el(2, "Name", ""), &old, []raxElement{el(9, "Email", "")}, false, heldUnknown},
		{"a button with the text", el(2, "Name", ""), nil, []raxElement{button(9, "lamp", 500)}, false, heldUnknown},
		{"a button with the text beside it", el(2, "Name", ""), &old, []raxElement{el(2, "Name", "old "), button(9, "lamp", 500)}, false, heldSame},
		{"a button where it was", el(2, "Name", ""), nil, []raxElement{button(9, "lamp", 100)}, false, heldUnknown},
		{"by its traits, where it was", entry(2, "Name", 100), nil, []raxElement{entry(9, "lamp", 101), entry(10, "Email", 200)}, false, heldTook},
		{"by its traits, elsewhere", entry(2, "Name", 100), nil, []raxElement{entry(9, "lamp", 500)}, false, heldUnknown},
		{"two alike, one where it was", placed(el(2, "Name", ""), 100), nil, []raxElement{placed(el(9, "lamp", ""), 100), placed(el(10, "Email", ""), 200)}, false, heldTook},
		{"built anew, two alike", el(2, "Name", ""), nil, []raxElement{el(9, "Name", "lamp"), el(10, "Name", "")}, false, heldUnknown},
		{"longer than the text", el(2, "Name", ""), nil, []raxElement{el(2, "Name", "lamps")}, false, heldUnknown},
		{"appended", el(2, "Name", ""), &old, []raxElement{el(2, "Name", "old lamp")}, true, heldTook},
		{"appended, value unknown", el(2, "Name", ""), nil, []raxElement{el(2, "Name", "old lamp")}, true, heldUnknown},
		{"as before", el(2, "Name", ""), &old, []raxElement{el(2, "Name", "old ")}, false, heldSame},
		{"appended, as before", el(2, "Name", ""), &old, []raxElement{el(2, "Name", "old ")}, true, heldSame},
		{"cleared", el(2, "Name", ""), &old, []raxElement{el(2, "Name", "")}, false, heldSame},
		{"cut", el(2, "Name", ""), &old, []raxElement{el(2, "Name", "la")}, false, heldUnknown},
	} {
		h := &heldField{el: tc.field, whole: true, value: tc.value}
		if got := h.look(tc.els, "lamp", tc.appended, ""); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

// attachKeyboard's read of the field is what heldField knows it by.
func TestHeldFieldFromSnap(t *testing.T) {
	snap := raxElement{Object: &axpObject{PID: 300, ID: 2}, Label: "Name", Value: "old"}
	d := &Device{typing: &typeCall{snap: &snap, front: 200}}
	v := "new"
	if h := d.heldField(nil, nil); h == nil || h.el.Label != "Name" || *h.value != "old" || h.frontPID() != 200 {
		t.Errorf("no later read: %+v", h)
	}
	if h := d.heldField(&axpObject{PID: 300, ID: 2}, &v); h.el.Label != "Name" || *h.value != "new" {
		t.Errorf("the same element: %+v", h)
	}
	if h := d.heldField(&axpObject{PID: 300, ID: 5}, &v); h.el.Label != "" || h.el.Object.ID != 5 {
		t.Errorf("another element: %+v", h)
	}
	d.typing = nil
	if h := d.heldField(nil, nil); h != nil || h.frontPID() != 0 {
		t.Errorf("unknown: %+v", h)
	}
}

// The app changed after the paste without showing the text. Where the field
// itself is found as it was, that tells nothing; where it is not, a note
// says so.
func TestTypeAppChangedOtherwise(t *testing.T) {
	for _, tc := range []struct {
		name  string
		takes string
		err   error
	}{
		{"the field as it was", "", errUnread},
		{"the field changed too", "ละ", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newHungFieldPhone(true)
			p.okReads, p.takes, p.value, p.news = 1, tc.takes, "old", true
			st, note, err := p.typeHere(t, "ละคร", driver.TypeOptions{Submit: true})
			if !errors.Is(err, tc.err) || (note != "") != (tc.err == nil) || st.Checked != "unreadable" {
				t.Errorf("checked %q, note %q, error %v", st.Checked, note, err)
			}
			if returned := p.strokes[len(p.strokes)-1].usage == keyEnter; returned != (tc.err == nil) {
				t.Errorf("Return pressed: %v", returned)
			}
		})
	}
}

// Where nothing tells, the error for a paste names the Allow Paste prompt,
// in errNotTaken's words; for keys, and for a paste that showed, it does not.
// After the keys fallback the paste's advice stays, as the prompt may be up.
func TestUnreadErrorAdvice(t *testing.T) {
	d := &Device{foreground: func(context.Context) []axApp { return nil }}
	advice := pasteAdvice("the app")
	for _, tc := range []struct {
		name   string
		method string
		st     TypeStats
		want   bool
	}{
		{"pasted", "paste", TypeStats{}, true},
		{"pasted, and it showed", "paste", TypeStats{Confirmed: true}, false},
		{"keys", "keys", TypeStats{}, false},
	} {
		_, err := d.checkUnread(t.Context(), "lamp", nil, 0, nil, tc.method, &tc.st)
		if !errors.Is(err, errUnread) || strings.Contains(err.Error(), advice) != tc.want || strings.Contains(err.Error(), "Allow Paste") != tc.want {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
	for _, want := range []string{"phone_handoff", "Don't Allow", "Settings › the app › Paste from Other Apps to Allow; then type again"} {
		if !strings.Contains(advice, want) {
			t.Errorf("the advice lacks %q: %s", want, advice)
		}
	}
	if err := notTakenError("paste", "the app"); !strings.Contains(err.Error(), advice) {
		t.Errorf("errNotTaken has other advice: %v", err)
	}

	f := &fakeTypeSteps{checks: []fakeCheck{{checked: "unreadable", err: d.unreadError(t.Context(), "paste", &TypeStats{})}, {checked: "unreadable", err: errUnread}}}
	st := pasted()
	_, err := finishType(t.Context(), "lamp", driver.TypeOptions{Submit: true}, nil, &st, f.steps(&st))
	if !errors.Is(err, errUnread) || strings.Count(err.Error(), advice) != 1 || !strings.HasSuffix(err.Error(), "Return was not pressed") {
		t.Errorf("after the keys: %v", err)
	}
}

// GitHub issue #487's run: a Flutter field, listed as a button, gives its
// value, then no answer; the paste does not show, the text goes in as keys,
// and the element shows it, as its label or value, the same one or another.
func TestTypeFlutterFieldByKeys(t *testing.T) {
	for _, labels := range []bool{false, true} {
		for _, anew := range []bool{false, true} {
			p := newHungFieldPhone(true)
			p.button, p.labels, p.anew, p.noneOnce, p.okReads = true, labels, anew, true, 2
			st, note, err := p.typeHere(t, "hello", driver.TypeOptions{Submit: true})
			if err != nil || st.Checked != "shown" || st.Fallback != "keys" || st.Value != "ok+timeout+none" || st.Redials != 1 {
				t.Errorf("label %v, anew %v: %+v, %v", labels, anew, st, err)
			}
			if !strings.HasPrefix(note, "Pasting did not show") || p.value != "hello" || p.strokes[len(p.strokes)-1].usage != keyEnter {
				t.Errorf("label %v, anew %v: note %q, value %q, keys %s", labels, anew, note, p.value, strokesText(p.strokes))
			}
		}
	}
}

// The same field takes the paste and stops answering after it, so only the
// field as it was read before typing tells.
func TestTypeFlutterFieldByPaste(t *testing.T) {
	for _, labels := range []bool{false, true} {
		for _, anew := range []bool{false, true} {
			p := newHungFieldPhone(true)
			p.button, p.labels, p.anew, p.okReads, p.takes = true, labels, anew, 2, "ละคร"
			st, note, err := p.typeHere(t, "ละคร", driver.TypeOptions{Submit: true})
			if err != nil || note != "" || st.Checked != "shown" || p.strokes[len(p.strokes)-1].usage != keyEnter {
				t.Errorf("label %v, anew %v: %+v, note %q, %v", labels, anew, st, note, err)
			}
		}
	}
}
