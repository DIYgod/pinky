package driver

import (
	"strings"
	"time"

	"github.com/DIYgod/pinky/internal/screen"
)

// TypeJudged is what the rules let a Type go into, by a read of the screen
// made before it (TypeOptions.Judged). A prompt may open after that read and
// take the focus (GitHub issue #490), so the driver looks at the focus again
// as late as it can and refuses what the rules did not judge (Check).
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
}

func (e *FocusTakenError) Error() string {
	return "type: another field took the focus after the screen was read (" + string(e.Taken) + ")"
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
