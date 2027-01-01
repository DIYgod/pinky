package driver

import (
	"errors"
	"fmt"
	"testing"
)

// A focus that is not told is worth one read, and another only once it was
// known in between.
func TestFocusLook(t *testing.T) {
	var l FocusLook
	if !l.Due() || l.Due() {
		t.Error("not once before the first key")
	}
	l.Known()
	if !l.Due() || l.Due() {
		t.Error("not once more when the focus is gone")
	}
}

// What a refusal before Enter says had been done by then.
func TestBeforeEnter(t *testing.T) {
	for _, tc := range []struct {
		text           string
		append         bool
		cleared, typed bool
	}{{"hi", false, false, true}, {"hi", true, false, true}, {"", false, true, false}, {"", true, false, false}} {
		e := &FocusTakenError{Taken: FocusSecure}
		err := BeforeEnter(fmt.Errorf("type: %w", e), tc.text, TypeOptions{Append: tc.append})
		if !errors.Is(err, e) || e.Cleared != tc.cleared || e.Typed != tc.typed {
			t.Errorf("%+v: %+v", tc, *e)
		}
	}
	if err := BeforeEnter(nil, "", TypeOptions{}); err != nil {
		t.Error(err)
	}
}
