package ios

import (
	"errors"
	"testing"

	"github.com/DIYgod/pinky/internal/driver"
)

// withWebField has the fake phones' field belong to WebKit's process, as a
// web page's do, with the app in front its own.
func withWebField(t *testing.T) {
	old := hungField
	hungField = &axpObject{PID: 400, ID: 2}
	t.Cleanup(func() { hungField = old })
}

// A field of another process than the app in front is checked as any other
// once it stops answering, and the app in front is still the one compared.
func TestTypeWebFieldStopsAnswering(t *testing.T) {
	withWebField(t)
	const thai = "ละคร" // keys cannot type it
	for _, tc := range []struct {
		name        string
		text, takes string
		append      bool
		leaves      bool // another app comes to the front after the paste
		checked     string
		fallback    string
		value       string
		err         error
	}{
		{"ASCII replaced, taken", "lamp", "lamp", false, false, "shown", "no:check", "lamp", nil},
		{"ASCII replaced, not taken", "lamp", "", false, false, "shown", "keys", "lamp", nil},
		{"non-ASCII replaced, taken", thai, thai, false, false, "shown", "no:check", thai, nil},
		{"non-ASCII appended, not taken", thai, "", true, false, "unreadable", "no:append", "old", errUnread},
		{"another app in front", "lamp", "", false, true, "unreadable", "no:check", "", errOtherApp},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newHungFieldPhone(true)
			p.okReads, p.takes, p.value = 2, tc.takes, "old"
			if tc.leaves {
				p.afterPaste = func(int) (int, string) { return 301, "" }
			}
			st, _, err := p.typeHere(t, tc.text, driver.TypeOptions{Append: tc.append, Submit: true})
			if !errors.Is(err, tc.err) || st.Checked != tc.checked || st.Fallback != tc.fallback || p.value != tc.value {
				t.Errorf("checked %q, fallback %q, value %q, error %v", st.Checked, st.Fallback, p.value, err)
			}
			if returned := p.strokes[len(p.strokes)-1].usage == keyEnter; returned != (tc.err == nil) {
				t.Errorf("Return pressed: %v", returned)
			}
		})
	}
}

// A page's field that took other text than the paste: the app around the
// page shows what it did, which says nothing of the field.
func TestTypeWebFieldReadsOtherwise(t *testing.T) {
	withWebField(t)
	p := newHungFieldPhone(true)
	p.okReads, p.takes, p.value = 1, "ละ", "old"
	st, _, err := p.typeHere(t, "ละคร", driver.TypeOptions{Submit: true})
	if !errors.Is(err, errUnread) || errors.Is(err, errNotTaken) || st.Checked != "unreadable" {
		t.Errorf("checked %q, error %v", st.Checked, err)
	}
}
