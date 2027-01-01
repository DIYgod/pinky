package screen

import (
	"unicode"
	"unicode/utf8"
)

// MaxFull bounds Element.Full, in runes.
const MaxFull = 20000

// SetFull notes what e.Label was cut from: full is the whole label,
// whitespace collapsed. Nothing changes when Label is all of it, whatever
// it ends in: an ellipsis of the app's own is no cut.
func (e *Element) SetFull(full string) {
	if full == "" || full == e.Label {
		return
	}
	e.Clipped = true
	e.Full, e.FullCut = full, false
	if utf8.RuneCountInString(full) <= MaxFull {
		return
	}
	// A number across the end goes whole: part of a one-time code no longer
	// looks like one, and would stay unmasked.
	rs := []rune(full)
	n := MaxFull
	for n > 0 && numberRune(rs[n]) && numberRune(rs[n-1]) {
		n--
	}
	e.Full, e.FullCut = string(rs[:n]), true
}

// DropFull forgets the text past the cut; the element stays Clipped.
func (e *Element) DropFull() { e.Full, e.FullCut = "", false }

// numberRune reports whether r may be part of a number written in groups.
func numberRune(r rune) bool {
	return unicode.IsDigit(r) || unicode.IsSpace(r) || unicode.Is(unicode.Pd, r)
}
