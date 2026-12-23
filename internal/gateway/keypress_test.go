package gateway

import (
	"context"
	"testing"

	"github.com/DIYgod/pinky/internal/demo"
	"github.com/DIYgod/pinky/internal/screen"
)

// TestKeysOnAFocusedPayButtonAsk presses the focused Pay button with keys,
// as Android lets Enter and a space do: each asks as a tap on it does, is
// refused read-only, and reaches the phone only when the person allows it.
func TestKeysOnAFocusedPayButtonAsk(t *testing.T) {
	ctx := context.Background()
	g, dev := newTestGateway(t)
	s, _ := connect(t, g, "Lunch")
	mustStatus(t, s.Act(ctx, Call{}, Action{Tool: "launch", App: demo.Dinely}), StatusSettled)
	dev.SetOverlay([]screen.Element{{Role: screen.RoleButton, Label: "Pay $12.80", Source: screen.SourceTree,
		States: []string{screen.StateFocused}, Bounds: screen.Rect{X: 100, Y: 1500, W: 800, H: 120}}})
	sent := func() int {
		n := 0
		for _, in := range dev.Inputs() {
			if in.Kind == "key" || in.Kind == "type" {
				n++
			}
		}
		return n
	}
	acts := []Action{{Tool: "key", Key: "enter"}, {Tool: "type", Text: "a b"}, {Tool: "type", Submit: true}}
	for _, act := range acts {
		asked := make(chan NeedView, 1)
		answer(t, g, Deny, func(n NeedView) { asked <- n })
		mustStatus(t, s.Act(ctx, Call{}, act), StatusDenied)
		if n := <-asked; n.Rule != "Payments" || n.Title != "Pay: “Pay $12.80”?" {
			t.Fatalf("%+v asked under %q: %q", act, n.Rule, n.Title)
		}
	}
	if err := g.Policy().SetReadOnly(g.Devices()[0].Info.ID, true); err != nil {
		t.Fatal(err)
	}
	for _, act := range acts {
		mustStatus(t, s.Act(ctx, Call{}, act), StatusBlocked)
	}
	if err := g.Policy().SetReadOnly(g.Devices()[0].Info.ID, false); err != nil {
		t.Fatal(err)
	}
	if n := sent(); n != 0 {
		t.Fatalf("%d keys reached the phone without the person's yes", n)
	}
	answer(t, g, AllowOnce, nil)
	if res := s.Act(ctx, Call{}, acts[0]); res.IsError() || res.Status == StatusBlocked {
		t.Fatalf("allowed: %+v", res)
	}
	if n := sent(); n != 1 {
		t.Fatalf("%d keys after one allowed press", n)
	}
}
