package gateway

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/DIYgod/pinky/internal/demo"
	"github.com/DIYgod/pinky/internal/driver"
	"github.com/DIYgod/pinky/internal/policy"
	"github.com/DIYgod/pinky/internal/screen"
)

// lateDev refuses typing as a driver does when another field has the focus.
type lateDev struct {
	*demo.Device
	taken  driver.FocusTakenError
	judged []*driver.TypeJudged
	read   func(s *screen.Screen)
}

func (d *lateDev) Type(_ context.Context, _ string, opt driver.TypeOptions) error {
	d.judged = append(d.judged, opt.Judged)
	e := d.taken
	return &e
}

func (d *lateDev) Observe(ctx context.Context, o driver.ObserveOptions) (*screen.Screen, error) {
	s, err := d.Device.Observe(ctx, o)
	if err == nil && d.read != nil {
		d.read(s)
	}
	return s, err
}

// A field that took the focus late: a secure one is blocked by the
// credentials rule and makes the text a secret, in the intents of the steps
// before it too, though the batch typed into an ordinary field by its ref;
// another app's is stale and leaves the text as it is. The driver gets what
// was judged, for a text without a space as well.
func TestFocusTakenResults(t *testing.T) {
	const text = "zebra7crossing"
	for _, tc := range []struct {
		taken  driver.FocusTakenError
		status Status
		rule   string
		says   string
	}{
		{driver.FocusTakenError{Taken: driver.FocusSecure}, StatusBlocked, policy.RuleCredentials, "Nothing was typed. Call phone_handoff"},
		{driver.FocusTakenError{Taken: driver.FocusOtherSecure, Cleared: true}, StatusBlocked, policy.RuleCredentials, "may have been emptied"},
		{driver.FocusTakenError{Taken: driver.FocusOtherApp}, StatusStale, "", "Another app came to the front"},
		{driver.FocusTakenError{Taken: driver.FocusOtherApp, Typed: true}, StatusUncertain, "", "may be in the field"},
	} {
		base := demo.NewDevice("pixel", "Pixel 9", driver.Android)
		email := screen.Element{Role: screen.RoleInput, Label: "Email", Source: screen.SourceTree, Bounds: screen.Rect{X: 100, Y: 1000, W: 800, H: 120}}
		dev := &lateDev{Device: base, taken: tc.taken, read: func(s *screen.Screen) { s.Elements = append(s.Elements, email) }}
		var logs bytes.Buffer
		g := newDevGateway(t, base, dev, func(o *Options) {
			o.DataDir = t.TempDir()
			o.Logger = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
		})
		s, _ := connect(t, g, "Fill a form")
		obs := s.Observe(t.Context(), ObserveRequest{})
		res := s.Batch(t.Context(), BatchRequest{Call: Call{Intent: "Enter " + text}, Steps: []Action{
			{Tool: "tap", Point: &screen.Point{X: 20, Y: 2000}},
			{Tool: "type", Ref: ref(t, obs, "Email"), Text: text},
		}})
		last := res.Steps[len(res.Steps)-1]
		if len(res.Steps) != 2 || last.Status != tc.status || last.Rule != tc.rule || !strings.Contains(last.Message, tc.says) || last.Screen == nil {
			t.Errorf("%+v: %+v", tc.taken, last)
		}
		if len(dev.judged) != 1 || dev.judged[0] == nil || dev.judged[0].Credential || dev.judged[0].Field == nil ||
			dev.judged[0].App != obs.Screen.App || dev.judged[0].ReadAt.IsZero() {
			t.Errorf("judged %+v", dev.judged)
		}
		s.Release(context.Background(), ReleaseRequest{})
		g.Flush()
		tasks, err := g.History(context.Background(), HistoryQuery{})
		if err != nil || len(tasks) != 1 {
			t.Fatal(tasks, err)
		}
		steps, err := g.store.Steps(context.Background(), tasks[0].ID)
		if err != nil {
			t.Fatal(err)
		}
		kept := 0
		for _, st := range steps {
			kept += strings.Count(st.Text+st.Args+st.Intent, text)
		}
		if secret := tc.rule != ""; secret == (kept > 0) {
			t.Errorf("%+v: history has the text %d times: %+v", tc.taken, kept, steps)
		}
		if strings.Contains(logs.String(), text) {
			t.Error("the log has the text")
		}
	}
}

// The text of an approved typing leaves the approval's title too.
func TestFocusTakenApprovalTitle(t *testing.T) {
	text := "zebra7 " + strings.Repeat("crossing ", 12) // longer than a title shows
	base := demo.NewDevice("pixel", "Pixel 9", driver.Android)
	dev := &lateDev{Device: base, taken: driver.FocusTakenError{Taken: driver.FocusSecure}}
	g := newDevGateway(t, base, dev, func(o *Options) { o.DataDir = t.TempDir() })
	s, _ := connect(t, g, "Fill a form")
	if err := g.Policy().SetPreset(policy.PresetEvery); err != nil {
		t.Fatal(err)
	}
	answer(t, g, AllowOnce, func(n NeedView) {
		if !strings.Contains(n.Title, "zebra7") {
			t.Errorf("the card does not show an ordinary text: %q", n.Title)
		}
	})
	if res := s.Act(t.Context(), Call{}, Action{Tool: "type", Text: text}); res.Status != StatusBlocked {
		t.Fatalf("%+v", res)
	}
	id := g.Tasks()[0].ID
	g.Flush()
	got, err := g.store.Approvals(context.Background(), id)
	if err != nil || len(got) != 1 {
		t.Fatalf("approvals %+v, %v", got, err)
	}
	if strings.Contains(got[0].Title, "zebra7") || !strings.Contains(got[0].Title, secretMask) {
		t.Errorf("title %q", got[0].Title)
	}
}

// What the driver is told was judged: a credential only where one was
// allowed, and when its name does not tell the field from another.
func TestTypeJudged(t *testing.T) {
	g, _ := newTestGateway(t)
	field := func(label string, states ...string) screen.Element {
		return screen.Element{Role: screen.RoleInput, Label: label, Source: screen.SourceTree, States: states}
	}
	secret := field("Passphrase", screen.StatePassword)
	cur := &screen.Screen{Elements: []screen.Element{field("Name"), secret, field("Passphrase, •••", screen.StatePassword)}}
	if j := g.typeJudged(&prep{target: &cur.Elements[0]}, cur); j.Credential || j.Alike {
		t.Errorf("an ordinary field: %+v", j)
	}
	if j := g.typeJudged(&prep{target: &secret, secret: true}, cur); !j.Credential || !j.Alike || len(j.Secure) != 2 {
		t.Errorf("one of two alike: %+v", j)
	}
	cur.Elements = cur.Elements[:2]
	if j := g.typeJudged(&prep{target: &secret, secret: true}, cur); !j.Credential || j.Alike {
		t.Errorf("the only one: %+v", j)
	}
	// A hidden balance makes the text a secret, and allows no credential.
	p := &prep{secret: true, input: policy.Input{Op: policy.OpType, Screen: cur}}
	if j := g.typeJudged(p, cur); j.Credential {
		t.Errorf("an unknown focus: %+v", j)
	}
}

// noteDev counts reads, and has a note after each typing.
type noteDev struct {
	*demo.Device
	note  string
	reads int
}

func (d *noteDev) Observe(ctx context.Context, o driver.ObserveOptions) (*screen.Screen, error) {
	d.reads++
	return d.Device.Observe(ctx, o)
}

func (d *noteDev) Type(context.Context, string, driver.TypeOptions) error { return nil }
func (d *noteDev) TakeInputNote() string                                  { return d.note }

// A phone_batch step after a typing whose driver was not sure of the screen,
// as when the on-screen keyboard is still to come back (GitHub issue #470),
// reads the screen itself; after any other it starts from the last read.
func TestBatchReadsAgainAfterANote(t *testing.T) {
	reads := map[string]int{}
	for _, note := range []string{"", "Observe again."} {
		base := demo.NewDevice("pixel", "Pixel 9", driver.Android)
		dev := &noteDev{Device: base, note: note}
		g := newDevGateway(t, base, dev)
		s, _ := connect(t, g, "Type")
		before := dev.reads
		res := s.Batch(t.Context(), BatchRequest{Steps: []Action{{Tool: "type", Text: "hi"}, {Tool: "tap", Point: &screen.Point{X: 20, Y: 2000}}}})
		if len(res.Steps) != 2 || res.Status != StatusSettled {
			t.Fatalf("%+v", res)
		}
		reads[note] = dev.reads - before
	}
	if reads["Observe again."] != reads[""]+1 {
		t.Errorf("reads %v, want one more after a note", reads)
	}
}

// What the person types on the mirror is judged by nothing, so that no driver
// refuses it.
func TestPersonTypingIsNotJudged(t *testing.T) {
	base := demo.NewDevice("pixel", "Pixel 9", driver.Android)
	dev := &lateDev{Device: base}
	g := newDevGateway(t, base, dev)
	connect(t, g, "Watch")
	g.Text("pixel", "1234")
	if len(dev.judged) != 1 || dev.judged[0] != nil {
		t.Errorf("judged %+v", dev.judged)
	}
}
