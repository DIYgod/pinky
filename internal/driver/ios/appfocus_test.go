package ios

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DIYgod/pinky/internal/driver"
	"github.com/DIYgod/pinky/internal/screen"
)

// flutterField is GitHub issue #487's: the type of a button, the
// translator's role of a text field, and no word on the focus.
func flutterField() raxElement {
	return raxElement{Type: xcButton, AXRole: axpRoleTextField, Traits: traitButton, Label: "Entry"}
}

func newFlutterPhone() *formPhone {
	p := newFormPhone(flutterField())
	p.silent = true
	return p
}

func isTyping(e screen.Element) bool {
	return e.Has(screen.StateEditable) && e.Has(screen.StateFocused)
}

// A field that does not say it has the focus has it when the app names it,
// with the ref it has without. One request asks, on the app of the read.
func TestAppNamesFocusedField(t *testing.T) {
	p, refs := newFlutterPhone(), screen.NewRefs()
	ref := func(e screen.Element) int {
		s := &screen.Screen{Elements: []screen.Element{e}}
		refs.Assign(s)
		return s.Elements[0].Ref
	}
	_, idle := p.read(t)
	if idle.Role != screen.RoleButton || len(idle.States) != 0 {
		t.Errorf("without the focus it reads %+v", idle)
	}
	p.set(func() { p.names = true })
	button, field := p.read(t)
	if field.Role != screen.RoleButton || !isTyping(field) || len(button.States) != 0 {
		t.Errorf("named by the app, it reads %+v, and the button %+v", field, button)
	}
	if a, b := ref(idle), ref(field); a != b {
		t.Errorf("its ref went from %d to %d with the focus", a, b)
	}
	if asked, _ := p.counts(); asked != 2 {
		t.Errorf("%d requests for the focus in two reads", asked)
	}
	// Another process's object of that ID, and an element without evidence
	// of being a text field.
	for name, set := range map[string]func(){"other": func() { p.other = true }, "button": func() { p.other, p.button = false, true }} {
		p.set(set)
		if button, field := p.read(t); len(field.States) != 0 || len(button.States) != 0 {
			t.Errorf("%s: read %+v and %+v", name, button, field)
		}
		p.set(func() { p.other, p.button = false, false })
	}
}

// Only a read that the answer may change asks: others make the requests of
// their walk, frontmost app, app, button and field, and no more.
func TestAppFocusCostsNothingElse(t *testing.T) {
	const walk = 4
	for _, tc := range []struct {
		name string
		el   raxElement
		want int
	}{
		{"a field listed as a button", flutterField(), walk + 1},
		{"it says it is focused", raxElement{Type: xcButton, AXRole: axpRoleTextField, Focused: true}, walk},
		{"a plain button", raxElement{Type: xcButton, AXRole: axpRoleButton, Traits: traitButton}, walk},
		{"a text field", raxElement{Type: xcTextField, AXRole: axpRoleTextField, Traits: traitTextEntry}, walk},
		{"a switch", raxElement{Type: xcSwitch, AXRole: axpRoleSwitch, Traits: traitTextEntry}, walk},
		{"a check box", raxElement{Type: xcCheckBox, Traits: traitTextEntry}, walk},
	} {
		tc.el.Label = "Entry"
		p := newFormPhone(tc.el)
		p.read(t)
		if _, n := p.counts(); n != tc.want {
			t.Errorf("%s: %d requests, want %d", tc.name, n, tc.want)
		}
	}
}

// An answer that does not come holds a read up for appFocusWait at most, and
// leaves it and the session as they were; the next read has the answer.
func TestAppFocusSlow(t *testing.T) {
	p := newFlutterPhone()
	release := make(chan struct{})
	p.names, p.onFocus = true, func() error { <-release; return nil }
	start := time.Now()
	_, field := p.read(t)
	if took := time.Since(start); took < appFocusWait || took > appFocusWait+2*time.Second {
		t.Errorf("the read took %v", took)
	}
	if len(field.States) != 0 {
		t.Errorf("the field reads %+v", field)
	}
	close(release)
	if !p.d.rax.alive() {
		t.Error("the session broke")
	}
	if _, field = p.read(t); !isTyping(field) {
		t.Errorf("the next read has %+v", field)
	}
}

// A request left unanswered leaves the read as it was, and that app is not
// asked again; one that failed otherwise is.
func TestAppFocusFails(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want int // requests for the focus in two reads
	}{{errRAXTimeout, 1}, {errors.New("no such attribute"), 2}} {
		p := newFlutterPhone()
		p.names, p.onFocus = true, func() error { return tc.err }
		for range 2 {
			if _, field := p.read(t); field.Label != "Entry" || len(field.States) != 0 {
				t.Errorf("%v: the field reads %+v", tc.err, field)
			}
		}
		if asked, _ := p.counts(); asked != tc.want {
			t.Errorf("%v: asked %d times, want %d", tc.err, asked, tc.want)
		}
	}
}

// A request given up while others' go first is never sent, and one that
// finds the session broken by another does not count as unanswered.
func TestAppFocusBehindOthers(t *testing.T) {
	p := newFlutterPhone()
	_, els := p.walk(t)
	rax := p.d.rax
	before, _ := p.counts()
	rax.reqMu.Lock() // SpringBoard's read, say
	if o := p.d.askAppFocus(t.Context(), rax, els)(); o != nil {
		t.Errorf("an answer: %+v", o)
	}
	rax.reqMu.Unlock()
	time.Sleep(50 * time.Millisecond)
	if after, _ := p.counts(); after != before || !rax.alive() {
		t.Errorf("%d requests sent after giving up, session alive %v", after-before, rax.alive())
	}
	rax.mu.Lock()
	rax.broken = true
	rax.mu.Unlock()
	p.d.askAppFocus(t.Context(), rax, els)()
	if p.d.focusMute != 0 {
		t.Error("another request's timeout muted the app")
	}
}

// walk is the elements of the app as a read has them.
func (p *formPhone) walk(t *testing.T) (*raxSession, []raxElement) {
	t.Helper()
	els, complete, err := p.d.rax.walk(t.Context(), p.d.walkLimits())
	if err != nil || !complete {
		t.Fatalf("walk: %v, complete %v", err, complete)
	}
	return p.d.rax, els
}

// A read answered by a pushed tree asks too, and leaves the pushed tree as
// it is: the next read may find the focus gone.
func TestAppFocusOnPushedTree(t *testing.T) {
	p := newFlutterPhone()
	rax, els := p.walk(t)
	p.names = true
	now := time.Now()
	p.d.lastInput.Store(now.Add(-3 * time.Second).UnixNano())
	rax.mu.Lock()
	rax.tree = &raxTree{els: els, at: now, start: now.Add(-time.Second), appPID: 951}
	rax.mu.Unlock()
	for _, named := range []bool{true, false} {
		p.set(func() { p.names = named })
		s, st, err := p.d.ObserveWithStats(t.Context(), driver.ObserveOptions{MayCapture: mayCapture})
		if err != nil || st.Source != "remoteax-push" {
			t.Fatalf("source %q, %v", st.Source, err)
		}
		for _, e := range s.Elements {
			if e.Label == "Entry" && isTyping(e) != named {
				t.Errorf("named %v: the field reads %+v", named, e)
			}
		}
	}
}

// While something of the system's is in front, the app is not asked.
func TestAppFocusNotUnderSystem(t *testing.T) {
	p := newFlutterPhone()
	p.names = true
	p.d.pidApps = nil
	p.d.procsFn = func(context.Context) (map[uint64]string, error) {
		return map[uint64]string{951: "/System/Library/CoreServices/CoreAuthUI.app/CoreAuthUI"}, nil
	}
	s, _, err := p.d.ObserveWithStats(t.Context(), driver.ObserveOptions{MayCapture: mayCapture})
	if err != nil || !s.SystemInFront {
		t.Fatalf("read %+v, %v", s, err)
	}
	if _, ok := s.Focused(); ok {
		t.Errorf("a field has the focus: %+v", s.Elements)
	}
	if asked, _ := p.counts(); asked != 0 {
		t.Errorf("asked %d times", asked)
	}
}

// tapIO is deviceFocusIO with a finger of the test's.
type tapIO struct {
	deviceFocusIO
	onTap func(screen.Point)
}

func (f tapIO) tap(_ context.Context, p screen.Point) error { f.onTap(p); return nil }

// Such a field from end to end, on one phone: the tap by ref gives it the
// focus, which the read then shows; Pinky's keyboard takes the focus, and
// refocus finds the same field and taps it once; and the text is pasted,
// read back and sent.
func TestTypeIntoFlutterField(t *testing.T) {
	const text = "ละคร"
	p := newFlutterPhone()
	d := p.d
	_, idle := p.read(t)
	p.set(func() { p.names = true }) // the tap
	_, field := p.read(t)
	if !isTyping(field) || field.Bounds != idle.Bounds {
		t.Fatalf("tapped, it reads %+v", field)
	}
	var strokes []keyStroke
	d.pressFn = func(ss []keyStroke) error {
		p.mu.Lock()
		defer p.mu.Unlock()
		for _, s := range ss {
			strokes = append(strokes, s)
			switch {
			case s.mod == keyLeftGUI && s.usage == keyV && p.names:
				p.field.Value += text
			case s.usage == keyBackspace:
				p.field.Value = ""
			}
		}
		return nil
	}
	var taps []screen.Point
	io := tapIO{deviceFocusIO{d: d, rax: d.rax}, func(at screen.Point) {
		taps = append(taps, at)
		p.set(func() { p.names = true })
	}}
	snap, err := io.focused(t.Context())
	if err != nil || snap == nil {
		t.Fatalf("the focused element: %+v, %v", snap, err)
	}
	p.set(func() { p.names = false }) // Pinky's keyboard attached
	res, err := keepFocus(t.Context(), io, snap, refocusTestTimes)
	if err != nil || res.Outcome != "tapped" || len(taps) != 1 || !field.Bounds.Contains(taps[0]) {
		t.Fatalf("refocus %+v, %v, taps %v; the field is at %v", res, err, taps, field.Bounds)
	}

	d.inputMu.Lock()
	defer d.inputMu.Unlock()
	d.typing = &typeCall{snap: snap}
	defer func() { d.typing = nil }()
	st := TypeStats{Method: "paste"}
	clear := func() error {
		return d.pressKeys(t.Context(), []keyStroke{{usage: keyA, mod: keyLeftGUI}, {usage: keyBackspace}})
	}
	paste := func() error {
		el, before, err := d.beforePaste(t.Context())
		if err != nil {
			return err
		}
		_, err = d.pasteKey(t.Context(), el, before, &st)
		return err
	}
	note, err := d.typeInto(t.Context(), text, driver.TypeOptions{Submit: true}, nil, nil, clear, paste, &st)
	if err != nil || note != "" || st.Checked != "same" || strokesText(strokes) != "⌘A ⌫ ⌘V <0x28> " {
		t.Errorf("checked %q, note %q, error %v, keys %s", st.Checked, note, err, strokesText(strokes))
	}
}
