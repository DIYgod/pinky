package gateway

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DIYgod/pinky/internal/demo"
	"github.com/DIYgod/pinky/internal/driver"
	"github.com/DIYgod/pinky/internal/policy"
	"github.com/DIYgod/pinky/internal/screen"
)

// flickerDev is a demo phone whose element ancestry changes on every read,
// as iOS apps report it when their views get re-wrapped: the same button,
// with the same label and place, under another path.
type flickerDev struct {
	*demo.Device
	mu    sync.Mutex
	reads int
}

func (f *flickerDev) Observe(ctx context.Context, opt driver.ObserveOptions) (*screen.Screen, error) {
	s, err := f.Device.Observe(ctx, opt)
	if err != nil {
		return s, err
	}
	f.mu.Lock()
	f.reads++
	odd := f.reads%2 == 1
	f.mu.Unlock()
	if odd {
		for i := range s.Elements {
			s.Elements[i].Path += "/wrapper"
		}
	}
	return s, nil
}

// A tap on a ref from the last screen works when the fresh read gave that
// element another ref: its role, label, id and place are the same.
func TestRefSurvivesAncestryFlicker(t *testing.T) {
	ctx := context.Background()
	dev := &flickerDev{Device: demo.NewDevice("pixel", "Pixel 9", driver.Android)}
	pol := policy.Default()
	for cat, e := range demo.PolicyApps() {
		pol.AddApps(cat, e)
	}
	g, err := New(Options{
		Providers: []driver.Provider{videoProvider{demo.NewProvider(driver.Android, dev.Device), dev}}, Policy: pol,
		TrustNewAgents: true, DataDir: t.TempDir(), SettleMax: 50e6, PollInterval: 5e6, DiscoverEvery: 3600e9,
		NoScreenshots: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { g.Close() })
	s, _ := connect(t, g, "Lunch")
	res := s.Act(ctx, Call{}, Action{Tool: "launch", App: "Dinely"})
	mustStatus(t, res, StatusSettled)
	orders := ref(t, res, "Orders")
	res = tap(s, orders)
	mustStatus(t, res, StatusSettled)
	if n := len(dev.Inputs()); n == 0 || dev.Inputs()[n-1].Kind != "tap" {
		t.Fatalf("the tap did not reach the phone: %+v", dev.Inputs())
	}
}

// wrapDev is a demo phone whose element ancestry changes once wrap is
// set: the same elements, with the same labels and places, under other
// paths from then on.
type wrapDev struct {
	*demo.Device
	wrap atomic.Bool
}

func (w *wrapDev) Observe(ctx context.Context, opt driver.ObserveOptions) (*screen.Screen, error) {
	s, err := w.Device.Observe(ctx, opt)
	if err == nil && w.wrap.Load() {
		for i := range s.Elements {
			s.Elements[i].Path += "/wrapper"
		}
	}
	return s, err
}

// The field report of 2026-11-26 (an iPad on iPadOS 26 over Wi-Fi): a
// phone_batch step that tapped a ref from the screen the agent had seen
// got not_found ("is not on the screen anymore") after the refs changed
// meanwhile, though the element kept its label and place. The step looked
// for the ref in the screen the step before it ended on, which the agent
// had not seen and which lacked the ref, not in the screen the agent took
// it from.
func TestBatchRefSurvivesAncestryChange(t *testing.T) {
	ctx := context.Background()
	dev := &wrapDev{Device: demo.NewDevice("pixel", "Pixel 9", driver.Android)}
	pol := policy.Default()
	for cat, e := range demo.PolicyApps() {
		pol.AddApps(cat, e)
	}
	g, err := New(Options{
		Providers: []driver.Provider{videoProvider{demo.NewProvider(driver.Android, dev.Device), dev}}, Policy: pol,
		TrustNewAgents: true, DataDir: t.TempDir(), SettleMax: 50e6, PollInterval: 5e6, DiscoverEvery: 3600e9,
		NoScreenshots: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { g.Close() })
	s, _ := connect(t, g, "Lunch")
	res := s.Act(ctx, Call{}, Action{Tool: "launch", App: "Dinely"})
	mustStatus(t, res, StatusSettled)
	home, orders := ref(t, res, "Home"), ref(t, res, "Orders")
	dev.wrap.Store(true)
	res = s.Batch(ctx, BatchRequest{Steps: []Action{
		{Tool: "tap", Ref: home}, // the tab already shown: nothing changes
		{Tool: "tap", Ref: orders},
	}})
	if len(res.Steps) != 2 || res.IsError() || res.Status != StatusSettled {
		t.Fatalf("batch: %+v\nlast step: %s", res, res.Steps[len(res.Steps)-1].Message)
	}
	if got := dev.Current(); got != "orders" {
		t.Fatalf("on %q after tapping Orders", got)
	}
}

func TestRelocate(t *testing.T) {
	btn := func(ref int, label string, x int) screen.Element {
		return screen.Element{Ref: ref, Role: screen.RoleButton, Label: label, Source: screen.SourceTree,
			Bounds: screen.Rect{X: x, Y: 100, W: 80, H: 40}}
	}
	seen := &screen.Screen{Elements: []screen.Element{btn(7, "Left", 10), btn(8, "Filter", 500)}}
	cases := []struct {
		name string
		cur  []screen.Element
		want int // 0: not found
	}{
		{"renumbered", []screen.Element{btn(3, "Left", 12), btn(8, "Filter", 500)}, 3},
		{"moved away", []screen.Element{btn(3, "Left", 200)}, 0},
		{"relabelled", []screen.Element{btn(3, "Back", 10)}, 0},
		{"two candidates", []screen.Element{btn(3, "Left", 10), btn(4, "Left", 11)}, 0},
		{"now text", []screen.Element{{Ref: 5, Role: screen.RoleText, Label: "Left", Source: screen.SourceTree, Bounds: screen.Rect{X: 10, Y: 100, W: 80, H: 40}}}, 5},
		{"button and its text twin", []screen.Element{
			{Ref: 5, Role: screen.RoleText, Label: "Left", Source: screen.SourceTree, Bounds: screen.Rect{X: 10, Y: 100, W: 80, H: 40}},
			btn(6, "Left", 10)}, 6},
		{"text and other twins", []screen.Element{
			{Ref: 5, Role: screen.RoleText, Label: "Left", Source: screen.SourceTree, Bounds: screen.Rect{X: 10, Y: 100, W: 80, H: 40}},
			{Ref: 6, Role: screen.RoleOther, Label: "Left", Source: screen.SourceTree, Bounds: screen.Rect{X: 10, Y: 100, W: 80, H: 40}}}, 0},
		{"ocr only", []screen.Element{{Role: screen.RoleText, Label: "Left", Source: screen.SourceOCR, Bounds: screen.Rect{X: 10, Y: 100, W: 80, H: 40}}}, 0},
	}
	for _, c := range cases {
		e, ok := relocate(seen, &screen.Screen{Elements: c.cur}, 7)
		got := 0
		if ok {
			got = e.Ref
		}
		if got != c.want {
			t.Errorf("%s: got [%d], want [%d]", c.name, got, c.want)
		}
	}
	// Ids. One a read did not say (?) tells nothing; two that differ do, one
	// an element does not have among them, and a notification is no element
	// of the app's.
	at := func(ref int, role, id string, x int) screen.Element {
		e := btn(ref, "Left", x)
		e.Role, e.ID, e.Unidentified = role, id, id == "?"
		e.ID = strings.TrimPrefix(id, "?")
		return e
	}
	const b, txt = screen.RoleButton, screen.RoleText
	note := screen.NotificationID("com.apple.MobileSMS")
	for _, c := range []struct {
		name string
		seen string // the id the agent's screen gave it
		cur  []screen.Element
		want int
	}{
		{"said later", "?", []screen.Element{at(3, b, "left", 10)}, 3},
		{"said later, another role", "?", []screen.Element{at(3, txt, "left", 10)}, 3},
		{"said later, a text twin", "?", []screen.Element{at(9, txt, "left", 10), at(3, b, "left", 10)}, 3},
		{"said later, moved", "?", []screen.Element{at(3, b, "left", 200)}, 0},
		{"said later, two there", "?", []screen.Element{at(3, b, "a", 10), at(4, b, "b", 11)}, 0},
		{"said later, one of two without", "?", []screen.Element{at(3, b, "", 10), at(4, b, "b", 11)}, 0},
		{"said later, a text without", "?", []screen.Element{at(9, txt, "", 10), at(3, b, "left", 10)}, 3},
		{"not said now", "left", []screen.Element{at(3, b, "?", 10)}, 3},
		{"not said now, beside the same id", "left", []screen.Element{at(3, b, "?", 10), at(4, b, "left", 10)}, 4},
		{"another id", "left", []screen.Element{at(3, b, "back", 10)}, 0},
		{"none, then one", "", []screen.Element{at(3, b, "left", 10)}, 0},
		{"one, then none", "left", []screen.Element{at(3, b, "", 10)}, 0},
		{"a banner over it", "?", []screen.Element{at(3, b, note, 10)}, 0},
		{"a banner gone", note, []screen.Element{at(3, b, "?", 10)}, 0},
		{"the same banner", note, []screen.Element{at(3, b, note, 10)}, 3},
	} {
		got := 0
		if e, ok := relocate(&screen.Screen{Elements: []screen.Element{at(7, b, c.seen, 10)}}, &screen.Screen{Elements: c.cur}, 7); ok {
			got = e.Ref
		}
		if got != c.want {
			t.Errorf("%s: got [%d], want [%d]", c.name, got, c.want)
		}
	}
	// Rows with the same label, one of which went: the next one is in its
	// place, or the row is the only one left there.
	row := func(ref int, id string, y int) screen.Element {
		e := at(ref, b, id, 10)
		e.Bounds.Y = y
		return e
	}
	for _, c := range []struct {
		name      string
		seen, cur []screen.Element
	}{
		{"the next row moved up", []screen.Element{row(7, "?", 100), row(8, "?", 200)}, []screen.Element{row(3, "b", 100)}},
		{"rows moved up, no ids yet", []screen.Element{row(7, "a", 100), row(8, "b", 200), row(9, "c", 300)}, []screen.Element{row(3, "?", 100), row(4, "?", 200)}},
		{"a row came above", []screen.Element{row(7, "?", 100)}, []screen.Element{row(3, "b", 100), row(4, "a", 200)}},
		{"never an id", []screen.Element{row(7, "?", 100), row(8, "?", 200)}, []screen.Element{row(3, "?", 100)}},
	} {
		if e, ok := relocate(&screen.Screen{Elements: c.seen}, &screen.Screen{Elements: c.cur}, 7); ok {
			t.Errorf("%s: got [%d], want none", c.name, e.Ref)
		}
	}
	if _, ok := relocate(nil, &screen.Screen{}, 7); ok {
		t.Error("found an element with no screen seen")
	}
}

// orderDev is a demo phone whose Place order button has the id a test sets;
// "?" is one the read did not say.
type orderDev struct {
	*demo.Device
	id atomic.Value
}

func (o *orderDev) Observe(ctx context.Context, opt driver.ObserveOptions) (*screen.Screen, error) {
	s, err := o.Device.Observe(ctx, opt)
	if err != nil {
		return s, err
	}
	for i := range s.Elements {
		if e := &s.Elements[i]; strings.HasPrefix(e.Label, "Place order") {
			id := o.id.Load().(string)
			e.ID, e.Unidentified = strings.TrimPrefix(id, "?"), id == "?"
		}
	}
	return s, nil
}

// TestApprovalStaleByID: the agent's screen did not say the id of the button
// it taps. The person approves the tap on the one with order A's; when
// another order's lies there with the same words by then, or the read no
// longer says whose it is, nothing is tapped.
func TestApprovalStaleByID(t *testing.T) {
	for _, c := range []struct {
		asked, now string
		want       Status
	}{
		{"order-A", "order-A", StatusSettled},
		{"order-A", "order-B", StatusStale},
		{"order-A", "?", StatusStale},
		{"?", "order-A", StatusStale},
	} {
		t.Run(c.asked+" then "+c.now, func(t *testing.T) {
			dev := &orderDev{Device: demo.NewDevice("pixel", "Pixel 9", driver.Android)}
			dev.id.Store("?")
			g, _ := newTestGateway(t, func(o *Options) {
				o.Providers = []driver.Provider{videoProvider{demo.NewProvider(driver.Android, dev.Device), dev}}
				o.MaxBlock = 40 * time.Millisecond
			})
			s, _ := connect(t, g, "Lunch")
			place := ref(t, toCart(t, s), "Place order · $12.80")
			dev.id.Store(c.asked)
			res := tap(s, place)
			mustStatus(t, res, StatusPending)
			dev.id.Store(c.now)
			if err := g.Decide(waitNeed(t, g).ID, AllowOnce, ""); err != nil {
				t.Fatal(err)
			}
			res = s.Act(context.Background(), Call{ApprovalID: res.ApprovalID}, Action{Tool: "tap", Ref: place})
			mustStatus(t, res, c.want)
			if placed := dev.Current() != "cart"; placed != (c.want == StatusSettled) {
				t.Fatalf("the phone is on %q after %s", dev.Current(), res.Status)
			}
		})
	}
}
