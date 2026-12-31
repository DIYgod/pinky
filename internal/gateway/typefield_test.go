package gateway

import (
	"context"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DIYgod/pinky/internal/demo"
	"github.com/DIYgod/pinky/internal/policy"
	"github.com/DIYgod/pinky/internal/screen"
)

// An app's own field, listed as a button, takes text by ref while the
// driver says that it is being typed into, by the ref it had before that;
// without the focus it is refused, and so is a search button. One named
// after a code is a credentials field.
func TestTypeIntoFieldListedAsButton(t *testing.T) {
	ctx := context.Background()
	var focused atomic.Bool
	var name atomic.Value
	name.Store("Entry")
	g, hd := newHookGateway(t, func(o *Options) { o.Policy = loadPolicy(t, t.TempDir()) })
	hd.setObserve(func(sc *screen.Screen) {
		if sc.App.ID != demo.Dinely {
			return
		}
		var states []string
		if focused.Load() {
			states = []string{screen.StateEditable, screen.StateFocused}
		}
		sc.Elements = append(sc.Elements,
			screen.Element{Role: screen.RoleButton, Label: name.Load().(string), Source: screen.SourceTree, States: states, Bounds: screen.Rect{X: 100, Y: 1000, W: 800, H: 120}},
			screen.Element{Role: screen.RoleButton, Label: "搜索", Source: screen.SourceTree, Bounds: screen.Rect{X: 100, Y: 1150, W: 800, H: 120}})
	})
	s, _ := connect(t, g, "Lunch")
	if res := s.Act(ctx, Call{}, Action{Tool: "launch", App: "Dinely"}); res.IsError() {
		t.Fatalf("launch: %+v", res)
	}
	obs := s.Observe(ctx, ObserveRequest{})
	entry := Action{Tool: "type", Ref: ref(t, obs, "Entry"), Text: "noodles"}
	search := Action{Tool: "type", Ref: ref(t, obs, "搜索"), Text: "noodles"}
	n := len(hd.Inputs())
	for _, a := range []Action{entry, search} {
		if res := s.Act(ctx, Call{}, a); res.Error != ErrInvalidArgument {
			t.Fatalf("typed into a button: %+v", res)
		}
	}
	if len(hd.Inputs()) != n {
		t.Fatalf("a refused type reached the phone: %+v", hd.Inputs()[n:])
	}

	// A tap gives it the focus; typing by the same ref then taps no more.
	hd.OnInput(func(in demo.Input) {
		if in.Kind == "tap" {
			focused.Store(true)
		}
	})
	if res := tap(s, entry.Ref); res.Status != StatusSettled {
		t.Fatalf("tapped it: %+v", res)
	}
	if res := s.Act(ctx, Call{}, entry); res.Status != StatusSettled {
		t.Fatalf("typed by its ref once focused: %+v", res)
	}
	if in := hd.Inputs()[n:]; len(in) != 2 || in[0].Kind != "tap" || in[1].Kind != "type" {
		t.Errorf("the phone got %+v", in)
	}
	if res := s.Act(ctx, Call{}, search); res.Error != ErrInvalidArgument {
		t.Fatalf("typed into the search button: %+v", res)
	}

	name.Store("Verification code")
	obs = s.Observe(ctx, ObserveRequest{})
	for _, r := range []int{ref(t, obs, "Verification code"), 0} {
		if res := s.Act(ctx, Call{}, Action{Tool: "type", Ref: r, Text: leakCode}); res.Status != StatusBlocked || res.Rule != policy.RuleCredentials {
			t.Errorf("typed a code with ref %d: %+v", r, res)
		}
	}
}

// An editable button that pays asks for the tap, for Enter and for a typed
// space, and counts among what text may press.
func TestEditableButtonAsks(t *testing.T) {
	ctx := context.Background()
	g, hd := newHookGateway(t, func(o *Options) { o.Policy = loadPolicy(t, t.TempDir()); o.MaxBlock = 50 * time.Millisecond })
	hd.setObserve(func(sc *screen.Screen) {
		if sc.App.ID == demo.Dinely {
			sc.Elements = append(sc.Elements, screen.Element{Role: screen.RoleButton, Label: "Pay $12", Source: screen.SourceTree,
				States: []string{screen.StateEditable, screen.StateFocused}, Bounds: screen.Rect{X: 100, Y: 1000, W: 800, H: 120}})
		}
	})
	s, _ := connect(t, g, "Lunch")
	if res := s.Act(ctx, Call{}, Action{Tool: "launch", App: "Dinely"}); res.IsError() {
		t.Fatalf("launch: %+v", res)
	}
	obs := s.Observe(ctx, ObserveRequest{})
	n := len(hd.Inputs())
	for _, a := range []Action{
		{Tool: "tap", Ref: ref(t, obs, "Pay $12")}, {Tool: "key", Key: "enter"}, {Tool: "type", Text: "a b"},
		{Tool: "type", Ref: ref(t, obs, "Pay $12"), Text: "a b"},
	} {
		res := s.Act(ctx, Call{}, a)
		mustStatus(t, res, StatusPending)
		g.Decide(res.ApprovalID, Deny, "")
		s.Act(ctx, Call{ApprovalID: res.ApprovalID}, a)
	}
	if len(hd.Inputs()) != n {
		t.Errorf("reached the phone: %+v", hd.Inputs()[n:])
	}
	if got := pressableByText(Action{Tool: "type", Text: "a b"}, obs.Screen); !slices.ContainsFunc(got, func(e screen.Element) bool { return e.Label == "Pay $12" }) {
		t.Errorf("text may press %+v", got)
	}
}
