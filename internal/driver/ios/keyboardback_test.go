package ios

import (
	"strings"
	"testing"
	"time"

	"github.com/DIYgod/pinky/internal/driver"
)

// quickKeyboard shortens awaitKeyboard's waits.
func quickKeyboard(t *testing.T) {
	old := keyboardTimes
	keyboardTimes = keyboardTiming{limit: 400 * time.Millisecond, walk: time.Second, poll: 10 * time.Millisecond, left: 50 * time.Millisecond}
	t.Cleanup(func() { keyboardTimes = old })
}

// After an agent's typing Type returns once the on-screen keyboard is back,
// when it was up before or a tap may have brought it up, and says when it was
// not seen. Where no keyboard was up nothing waits (GitHub issue #470).
func TestTypeWaitsForTheKeyboard(t *testing.T) {
	judged := &driver.TypeJudged{}
	for _, tc := range []struct {
		name   string
		set    func(p *latePhone)
		judged *driver.TypeJudged
		want   string
		note   bool
	}{
		{"up before, and back", func(p *latePhone) { p.d.noteReadKeyboard(time.Now(), true) }, judged, "back", false},
		{"up before, and late", func(p *latePhone) { p.d.noteReadKeyboard(time.Now(), true); p.kbBack = time.Hour }, judged, "late", true},
		{"not up before", func(p *latePhone) { p.d.noteReadKeyboard(time.Now(), false) }, judged, "", false},
		{"a tap since the read", func(p *latePhone) { p.d.noteReadKeyboard(time.Now().Add(-time.Second), false); p.d.markInput() }, judged, "back", false},
		{"a tap, and none came the last time", func(p *latePhone) { p.d.markInput(); p.d.kbRead.absent = true }, judged, "", false},
		{"the field gives up its focus", func(p *latePhone) { p.d.noteReadKeyboard(time.Now(), true); p.leaves = true }, judged, "lost", true},
		{"the Return leaves the page", func(p *latePhone) { p.d.noteReadKeyboard(time.Now(), true); p.leaves, p.turns = true, true }, judged, "left", false},
		{"the person's typing", func(p *latePhone) { p.d.noteReadKeyboard(time.Now(), true) }, nil, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			quickKeyboard(t)
			p := newLatePhone(t)
			p.kbBack = 200 * time.Millisecond
			tc.set(p)
			if err := p.d.Type(t.Context(), lateText, driver.TypeOptions{Submit: true, Judged: tc.judged}); err != nil {
				t.Fatal(err)
			}
			if got := p.d.LastTypeStats().Keyboard; got != tc.want {
				t.Errorf("keyboard %q, want %q", got, tc.want)
			}
			if note := p.d.TakeInputNote(); strings.Contains(note, "observe again before you tap") != tc.note {
				t.Errorf("note %q", note)
			}
			if tc.want == "back" && !p.keyboardUp() {
				t.Error("returned before the keyboard was back")
			}
			if tc.want == "late" && !p.d.kbRead.absent {
				t.Error("it is expected again after the next tap")
			}
		})
	}
}

// A read that shows a keyboard has the next one expected again.
func TestKeyboardExpectedAgain(t *testing.T) {
	d := &Device{}
	d.kbRead.absent = true
	d.noteReadKeyboard(time.Now().Add(-time.Second), true)
	d.markInput()
	if !d.keyboardExpected() {
		t.Error("not expected")
	}
}
