package driver

import (
	"errors"
	"strings"
	"time"

	"github.com/DIYgod/pinky/internal/screen"
)

// TypeJudged is what the rules let a Type go into, by a read of the screen
// made before it (TypeOptions.Judged). A prompt may open after that read and
// take the focus (GitHub issue #490), so the driver looks at the focus again
// as late as it can and refuses what the rules did not judge (Check). That
// makes the gap small; it does not close it.
type TypeJudged struct {
	// Credential says the text was judged, and allowed, as typing a
	// credential.
	Credential bool
	// App is the app in front on that read, and ReadAt the read's
	// CapturedAt, by which a driver may know the process it was.
	App    screen.App
	ReadAt time.Time
	// Field is the field that was judged; nil when the read did not tell.
	Field *screen.Element
	// Alike says another field of that read has Field's name and
	// identifier, so that only its place tells the two apart.
	Alike bool
	// Secure are the secure fields that read showed. Where the phone does not
	// tell what has the focus, one that is not among them may have taken it
	// (NewSecure).
	Secure []screen.Element
}

// TypeFocus is what a driver found to have the focus right before typing.
type TypeFocus struct {
	Secure     bool // the phone marks the field as a secure one
	OtherApp   bool // the app in front is not TypeJudged.App
	OtherField bool // the field is known not to be TypeJudged.Field
}

// FocusTaken says what took the focus (FocusTakenError).
type FocusTaken string

const (
	// FocusSecure: a secure field, for text not judged as a credential.
	FocusSecure FocusTaken = "secure field"
	// FocusOtherSecure: a secure field other than the one judged, or in
	// another app, for a credential.
	FocusOtherSecure FocusTaken = "other secure field"
	// FocusOtherApp: an ordinary field, with another app in front.
	FocusOtherApp FocusTaken = "other app"
)

// FocusTakenError is Type's error when a field that was not judged has the
// focus. Nothing went into that field. It never holds the text.
type FocusTakenError struct {
	Taken FocusTaken
	// Cleared: the field typed into before was emptied. Typed: the text, or
	// some of it, was sent before, when another field had the focus.
	Cleared, Typed bool
	// Unsure: the phone did not tell what has the focus, and a secure field
	// is on the screen that was not on the one judged.
	Unsure bool
}

func (e *FocusTakenError) Error() string {
	return "type: another field took the focus after the screen was read (" + string(e.Taken) + ")"
}

// BeforeEnter completes a FocusTakenError from the last look of a Type, when
// only Enter was left: text was in the field by then or, for none, the field
// had been emptied. Any other err comes back as it is.
func BeforeEnter(err error, text string, opt TypeOptions) error {
	var taken *FocusTakenError
	if errors.As(err, &taken) {
		taken.Typed, taken.Cleared = text != "", text == "" && !opt.Append
	}
	return err
}

// Check returns why typing must stop with f in focus, or "" when it may go
// on. A nil j, as for what the person types, checks nothing.
func (j *TypeJudged) Check(f TypeFocus) FocusTaken {
	switch {
	case j == nil:
		return ""
	case f.Secure && !j.Credential:
		return FocusSecure
	case f.Secure && (f.OtherApp || f.OtherField):
		return FocusOtherSecure
	case f.OtherApp:
		return FocusOtherApp
	}
	return ""
}

// NameOfField is a field's label without the dots of a secure field's text
// ("Passcode, •••"), to compare two reads of it.
func NameOfField(label string) string {
	if i := strings.LastIndex(label, ", "); i >= 0 && strings.Trim(label[i+2:], "•●") == "" {
		label = label[:i]
	}
	if strings.Trim(label, "•●") == "" {
		return ""
	}
	return strings.TrimSpace(label)
}

// NewSecure reports whether now, the elements of a read made right before
// typing, has a secure field that the judged read did not show. With another
// app in front (otherApp) every one is new, whatever it is called.
func (j *TypeJudged) NewSecure(now []screen.Element, otherApp bool) bool {
	known := make([]bool, len(j.Secure))
next:
	for i := range now {
		e := &now[i]
		if !e.Has(screen.StatePassword) || e.Role != screen.RoleInput && !e.Has(screen.StateEditable) {
			continue
		}
		if !otherApp {
			for k := range j.Secure {
				if !known[k] && sameSecure(&j.Secure[k], e) {
					known[k] = true
					continue next
				}
			}
		}
		return true
	}
	return false
}

// sameSecure compares two reads of a secure field by its identifier, unless
// the judged read was too early to tell it, its name and its placeholder.
func sameSecure(was, now *screen.Element) bool {
	name := func(e *screen.Element) string {
		n := NameOfField(e.Label)
		// A driver names a nameless field by its placeholder or identifier.
		if n == e.Hint || n == e.ID || n != "" && strings.HasSuffix(e.ID, "/"+n) {
			return ""
		}
		return n
	}
	return (was.ID == now.ID || was.Unidentified) && was.Hint == now.Hint && name(was) == name(now)
}

// FocusLook says, in one Type, when a focus the phone does not tell is worth
// a read of the screen: once, before the first key, and again when the focus
// was known since and no longer is.
type FocusLook struct{ known, looked bool }

// Known notes that the phone told what has the focus.
func (l *FocusLook) Known() { l.known = true }

// Due reports whether to read the screen now, and counts that read.
func (l *FocusLook) Due() bool {
	due := l.Pending()
	l.known, l.looked = false, true
	return due
}

// Pending is Due without counting a read.
func (l *FocusLook) Pending() bool { return l.known || !l.looked }
