package gateway

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/DIYgod/pinky/internal/demo"
	"github.com/DIYgod/pinky/internal/policy"
	"github.com/DIYgod/pinky/internal/screen"
)

// A secure field listed as a button is a credentials field: by ref it is
// refused, or asked with the text masked; without ref nothing is typed
// beside it. Buttons named after passwords are none.
func TestSecureFieldListedAsButton(t *testing.T) {
	ctx := context.Background()
	var secure atomic.Bool
	g, hd := newHookGateway(t, func(o *Options) { o.Policy = loadPolicy(t, t.TempDir()) })
	hd.setObserve(func(sc *screen.Screen) {
		if sc.App.ID != demo.Dinely {
			return
		}
		kept := sc.Elements[:0]
		for _, e := range sc.Elements {
			if e.Role != screen.RoleInput {
				kept = append(kept, e)
			}
		}
		sc.Elements = append(kept,
			screen.Element{Role: screen.RoleButton, Label: "Change password", Source: screen.SourceTree, Bounds: screen.Rect{X: 100, Y: 1000, W: 800, H: 120}},
			screen.Element{Role: screen.RoleButton, Label: "Forgot password?", Source: screen.SourceTree, Bounds: screen.Rect{X: 100, Y: 1150, W: 800, H: 120}})
		if secure.Load() {
			sc.Elements = append(sc.Elements, screen.Element{Role: screen.RoleButton, Label: "Entry", Source: screen.SourceTree,
				States: []string{screen.StateEditable, screen.StatePassword}, Bounds: screen.Rect{X: 100, Y: 1300, W: 800, H: 120}})
		}
	})
	s, _ := connect(t, g, "Sign in to the test account")
	if res := s.Act(ctx, Call{}, Action{Tool: "launch", App: "Dinely"}); res.IsError() {
		t.Fatalf("launch: %+v", res)
	}
	refused := func(res *Result) bool { return res.Status == StatusBlocked && res.Rule == policy.RuleCredentials }

	// The buttons alone: typing goes on, and one by ref is no text field.
	obs := s.Observe(ctx, ObserveRequest{})
	if res := s.Act(ctx, Call{}, Action{Tool: "type", Ref: ref(t, obs, "Change password"), Text: "noodles"}); res.Error != ErrInvalidArgument {
		t.Fatalf("typed into a button: %+v", res)
	}
	if res := s.Act(ctx, Call{}, Action{Tool: "type", Text: "noodles"}); res.Status == StatusBlocked {
		t.Fatalf("typing beside buttons named after passwords: %+v", res)
	}

	secure.Store(true)
	obs = s.Observe(ctx, ObserveRequest{})
	if res := s.Act(ctx, Call{}, Action{Tool: "type", Text: leakPassword}); !refused(res) {
		t.Fatalf("typed without ref beside it: %+v", res)
	}
	entry := Action{Tool: "type", Ref: ref(t, obs, "Entry"), Text: leakPassword}
	if res := s.Act(ctx, Call{}, entry); !refused(res) {
		t.Fatalf("typed by ref with the switch off: %+v", res)
	}
	if err := g.Policy().SetPhoneCredentials(true); err != nil {
		t.Fatal(err)
	}
	asked := false
	answer(t, g, AllowOnce, func(n NeedView) {
		asked = n.Rule == policy.RuleCredentials && !strings.Contains(n.Title+n.Detail, leakPassword)
	})
	if res := s.Act(ctx, Call{}, entry); res.IsError() || res.Status == StatusBlocked || !asked {
		t.Fatalf("allowed typing: asked %v, %+v", asked, res)
	}
	for _, st := range taskSteps(g, s) {
		if strings.Contains(st.Text+st.Args, leakPassword) {
			t.Errorf("step %s shows the text: %q %s", st.Tool, st.Text, st.Args)
		}
	}
}

// What a secure field of any role shows is masked in history's screen text
// and covered in its pictures.
func TestHideTypedInSecureButton(t *testing.T) {
	s := &screen.Screen{Width: 100, Height: 200, Elements: []screen.Element{
		{Ref: 1, Role: screen.RoleButton, Label: "Entry, " + leakPassword, Content: leakPassword,
			States: []string{screen.StatePassword}, Bounds: screen.Rect{X: 10, Y: 50, W: 80, H: 20}},
		{Ref: 2, Role: screen.RoleButton, Label: "Change password", Bounds: screen.Rect{X: 10, Y: 100, W: 80, H: 20}},
	}}
	if got := body(hideTyped(s)); strings.Contains(got, leakPassword) || !strings.Contains(got, "Change password") {
		t.Errorf("history's screen text:\n%s", got)
	}
	if boxes, unplaced := credentialPlaces(100, 200, s); len(boxes) != 1 || unplaced || boxes[0].Min.Y > 50 {
		t.Errorf("covers %v, unplaced %v", boxes, unplaced)
	}
}

// A masked text that nothing is typed into, as Android marks a hidden
// balance, keeps nobody from typing beside it. The text typed is masked all
// the same, and what it shows is covered.
func TestTypeBesideMaskedText(t *testing.T) {
	ctx := context.Background()
	g, hd := newHookGateway(t, func(o *Options) { o.Policy = loadPolicy(t, t.TempDir()) })
	hd.setObserve(func(sc *screen.Screen) {
		kept := sc.Elements[:0]
		for _, e := range sc.Elements {
			if e.Role != screen.RoleInput && !e.Has(screen.StateFocused) {
				kept = append(kept, e)
			}
		}
		sc.Elements = append(kept, screen.Element{Role: screen.RoleText, Label: "Balance", Source: screen.SourceTree,
			States: []string{screen.StatePassword}, Bounds: screen.Rect{X: 100, Y: 1300, W: 800, H: 120}})
	})
	s, _ := connect(t, g, "Lunch")
	if res := s.Act(ctx, Call{}, Action{Tool: "launch", App: "Dinely"}); res.IsError() {
		t.Fatalf("launch: %+v", res)
	}
	if res := s.Act(ctx, Call{}, Action{Tool: "type", Text: leakPassword}); res.Status != StatusSettled {
		t.Fatalf("typed beside it: %+v", res)
	}
	if res := s.Act(ctx, Call{}, Action{Tool: "type", Ref: ref(t, s.Observe(ctx, ObserveRequest{}), "Balance"), Text: leakPassword}); res.Error != ErrInvalidArgument {
		t.Fatalf("typed into it: %+v", res)
	}
	for _, st := range taskSteps(g, s) {
		if strings.Contains(st.Text+st.Args, leakPassword) {
			t.Errorf("step %s shows the text: %q %s", st.Tool, st.Text, st.Args)
		}
	}
	shown := &screen.Element{Role: screen.RoleText, Label: "$1,204", Content: "$1,204", States: []string{screen.StatePassword}}
	if !typedSecret(shown) {
		t.Error("what it shows is not covered")
	}
}
