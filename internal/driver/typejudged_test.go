package driver

import "testing"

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
