package policy

import (
	"strings"
	"testing"

	"github.com/DIYgod/pinky/internal/screen"
)

// cutAt is an element with text cut to n runes, as the drivers cut it.
func cutAt(text string, n int) screen.Element {
	e := screen.Element{Role: screen.RoleText, Label: string([]rune(text)[:n-1]) + "…",
		Source: screen.SourceTree, Bounds: screen.Rect{X: 0, Y: 0, W: 1000, H: 400}}
	e.SetFull(text)
	return e
}

// Whatever side of the cut a code and the words about it are on, the whole
// text shows none of it, nor any digit the label hides.
func TestMaskElementsMasksTextPastTheCut(t *testing.T) {
	fill := strings.Repeat("词", 60)
	for _, c := range []struct {
		name, text string
		cut        int
		secret     string
		label      string // the label's end; "" when it stays as it was
		masked     bool
		want       string // in the masked text
	}{
		{"both past the cut", fill + "Your code is 482913.", 50, "482913", "", true, "Your code is ••••••."},
		{"words before, code after", "Your code: " + fill + " 482913 end", 50, "482913", "", true, " •••••• end"},
		{"code before, words after", "482913 " + fill + " is your verification code", 50, "482913", "", true, "•••••• 词"},
		{"across the cut", "Your code is 482913, thanks" + fill, 18, "482913", "Your code is ••••…", true, "Your code is ••••••, thanks"},
		{"across the cut, too short to mask in the label", "Your code is 482913, thanks" + fill, 16, "482913", "", true, "Your code is ••••••, thanks"},
		{"a grouped code across the cut", "Your code is 4829 1357, thanks" + fill, 18, "1357", "Your code is ••••…", true, "•••• ••••, thanks"},
		{"a number the label hides", "Your code is 1234567890123" + fill, 18, "1234", "Your code is ••••…", true, "Your code is •••••••••••••词"},
		{"an amount the label hides", "验证码 1234元" + fill, 9, "1234", "验证码 ••••…", true, "验证码 ••••元"},
		{"both before the cut", "Your code is 482913. " + fill, 50, "482913", "", true, "Your code is ••••••. "},
		{"no code", fill + " Order 482913 shipped", 50, "", "", false, "Order 482913 shipped"},
		{"a promo code", fill + " Your promo code is 482913", 50, "", "", false, "promo code is 482913"},
	} {
		in := []screen.Element{cutAt(c.text, c.cut)}
		was := in[0]
		got, n := MaskElements(in)
		e := got[0]
		if c.secret != "" && strings.Contains(e.Full, c.secret) {
			t.Errorf("%s: %q is in the text: %q", c.name, c.secret, e.Full)
		}
		if !strings.Contains(e.Full, c.want) || len([]rune(e.Full)) != len([]rune(c.text)) {
			t.Errorf("%s: text %q, want %q in it", c.name, e.Full, c.want)
		}
		if c.label != "" && e.Label != c.label {
			t.Errorf("%s: label %q, want %q", c.name, e.Label, c.label)
		}
		if !e.Clipped || e.Masked != c.masked || (n == 1) != c.masked {
			t.Errorf("%s: clipped %v, masked %v (%d)", c.name, e.Clipped, e.Masked, n)
		}
		if in[0].Full != was.Full || in[0].Label != was.Label {
			t.Errorf("%s: changed its input", c.name)
		}
	}
}

// A code only past the cut leaves the label, and so the ref, as it was.
func TestMaskElementsKeepsTheLabelWithACodePastTheCut(t *testing.T) {
	e := cutAt("482913 "+strings.Repeat("词", 60)+"验证码", 50)
	got, _ := MaskElements([]screen.Element{e})
	if got[0].Label != e.Label || !got[0].Masked {
		t.Fatalf("%+v", got[0])
	}
}

// Where the label's masked digits have no certain place in the whole text,
// that text goes.
func TestMaskElementsDropsTextItCannotAlign(t *testing.T) {
	long := "Verification code " + strings.Repeat("词", 60)
	e := screen.Element{Role: screen.RoleOther, Label: string([]rune(long)[:50]) + "…, 482913"}
	e.SetFull(long + ", 482913")
	got, _ := MaskElements([]screen.Element{e})
	if got[0].Full != "" || !got[0].Clipped || strings.Contains(got[0].Label, "482913") {
		t.Fatalf("%+v", got[0])
	}
}

// A text longer than Pinky keeps may say past its end that a number is a
// code, so all shaped like one are masked there; no picture is covered for
// it, as nothing says that there is a code.
func TestMaskElementsInATextWithoutItsEnd(t *testing.T) {
	e := cutAt("词 482913 "+strings.Repeat("词", screen.MaxFull)+" 验证码", 50)
	if !e.FullCut {
		t.Fatal("not cut")
	}
	got, n := MaskElements([]screen.Element{e})
	if strings.Contains(got[0].Full, "482913") || got[0].Masked || n != 0 || got[0].Label != e.Label {
		t.Fatalf("masked %v (%d): %.40q", got[0].Masked, n, got[0].Full)
	}
}

func TestMaskScreenLeavesTextPastTheCutWithTheSettingOff(t *testing.T) {
	off := false
	e := cutAt(strings.Repeat("词", 60)+"验证码 482913", 50)
	s := &screen.Screen{Elements: []screen.Element{e}}
	if n := New(File{MaskCodes: &off}, nil).MaskScreen(s); n != 0 || s.Elements[0].Full != e.Full {
		t.Fatalf("masked with the setting off: %+v", s.Elements)
	}
}
