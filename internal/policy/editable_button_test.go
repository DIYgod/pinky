package policy

import (
	"slices"
	"testing"

	"github.com/DIYgod/pinky/internal/screen"
)

// A tap, Enter or a typed space on a button or link is judged by its label,
// whatever states it has.
func TestEditableButtonIsJudgedByItsLabel(t *testing.T) {
	for _, role := range []string{screen.RoleButton, screen.RoleLink} {
		for _, label := range []string{"Place order", "Pay $12", "Send", "Delete account"} {
			kinds := func(op Op, key, text string, states ...string) []Kind {
				e := screen.Element{Ref: 1, Role: role, Label: label, States: states, Bounds: screen.Rect{X: 100, Y: 1500, W: 800, H: 120}}
				in := Input{Op: op, Key: key, Text: text, Target: &e, Screen: &screen.Screen{Width: 1080, Height: 2400, Elements: []screen.Element{e}}}
				out := detect(in, nil)
				if press, ok := in.keyPress(); ok {
					out = append(out, detect(press, nil)...)
				}
				return out
			}
			want := kinds(OpTap, "", "")
			if len(want) == 0 {
				t.Fatalf("a tap on %s %q is nothing", role, label)
			}
			for _, states := range [][]string{{screen.StateFocused}, {screen.StateEditable, screen.StateFocused}} {
				for name, got := range map[string][]Kind{
					"tap":   kinds(OpTap, "", "", states...),
					"enter": kinds(OpKey, "enter", "", states...),
					"space": kinds(OpType, "", "a b", states...),
				} {
					if !slices.Equal(got, want) {
						t.Errorf("%s on %s %q %v: %v, want %v", name, role, label, states, got, want)
					}
				}
			}
		}
	}
	// A text field is typed into, and pressed by none of them.
	e := screen.Element{Role: screen.RoleInput, Label: "Place order", States: []string{screen.StateEditable, screen.StateFocused}}
	if _, ok := (Input{Op: OpKey, Key: "enter", Target: &e}).keyPress(); ok || len(detect(Input{Op: OpTap, Target: &e}, nil)) != 0 {
		t.Error("a text field is judged as a button")
	}
}

// An editable button beside Send is no chat's composer: the amount on the
// screen makes Send a payment.
func TestEditableButtonIsNoComposer(t *testing.T) {
	for _, tc := range []struct {
		role string
		want bool // a payment
	}{{screen.RoleInput, false}, {screen.RoleButton, true}} {
		send := screen.Element{Ref: 3, Role: screen.RoleButton, Label: "Send", Bounds: screen.Rect{X: 900, Y: 2200, W: 150, H: 100}}
		s := &screen.Screen{Width: 1080, Height: 2400, Elements: []screen.Element{
			{Ref: 1, Role: screen.RoleText, Label: "You owe $12", Bounds: screen.Rect{X: 50, Y: 400, W: 500, H: 60}},
			{Ref: 2, Role: tc.role, Label: "Entry", States: []string{screen.StateEditable, screen.StateFocused}, Bounds: screen.Rect{X: 50, Y: 2200, W: 800, H: 100}},
			send,
		}}
		if got := hasKind(detect(Input{Op: OpTap, Target: &send, Screen: s}, nil), Payment); got != tc.want {
			t.Errorf("beside an editable %s: payment %v, want %v", tc.role, got, tc.want)
		}
	}
}
