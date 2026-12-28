package gateway

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/DIYgod/pinky/internal/approval"
	"github.com/DIYgod/pinky/internal/driver"
	"github.com/DIYgod/pinky/internal/screen"
)

func autoDevicePerson(g *Gateway, id string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	d := g.devices[id]
	return d != nil && d.person
}

func autoDeviceQuiet(g *Gateway, id string) uint8 {
	g.mu.Lock()
	defer g.mu.Unlock()
	d := g.devices[id]
	if d == nil {
		return 0
	}
	return d.quietWhy
}

func autoLeaseAnswer(g *Gateway, id string) *handoffAnswer {
	g.mu.Lock()
	defer g.mu.Unlock()
	if d := g.devices[id]; d != nil && d.lease != nil {
		return d.lease.answer
	}
	return nil
}

func TestAutoTimeoutDefaults(t *testing.T) {
	var o Options
	o.defaults()
	want := DefaultAutoTimeouts()
	if o.AutoTimeouts != want {
		t.Fatalf("defaults %+v, want %+v", o.AutoTimeouts, want)
	}
	if want.AutoHandback || want.ApprovalAutoTimeout || want.AutoHandbackAfter != 30*time.Second ||
		want.HandoffAfter != 30*time.Second || want.ApprovalAutoTimeoutAfter != 30*time.Second ||
		want.AutoHandbackAction != TimeoutAllow || want.HandoffAction != TimeoutAllow || want.ApprovalAutoTimeoutAction != TimeoutAllow {
		t.Fatalf("defaults %+v", want)
	}
	g, _ := newTestGateway(t)
	if got := g.AutoTimeouts(); got != want {
		t.Fatalf("gateway defaults %+v, want %+v", got, want)
	}
	// Turning a mode on without choosing a delay or action uses 30 s and Allow.
	var onlyOn Options
	onlyOn.AutoTimeouts = AutoTimeouts{AutoHandback: true}
	onlyOn.defaults()
	if onlyOn.AutoTimeouts.AutoHandbackAfter != 30*time.Second || onlyOn.AutoTimeouts.AutoHandbackAction != TimeoutAllow ||
		onlyOn.AutoTimeouts.HandoffAfter != 30*time.Second || onlyOn.AutoTimeouts.HandoffAction != TimeoutAllow ||
		onlyOn.AutoTimeouts.ApprovalAutoTimeoutAfter != 30*time.Second || onlyOn.AutoTimeouts.ApprovalAutoTimeoutAction != TimeoutAllow {
		t.Fatalf("enabled defaults %+v", onlyOn.AutoTimeouts)
	}
}

// Without the setting, taking over stays manual: no timer hands the phone
// back and the agent keeps getting the paused result.
func TestAutoHandbackOffByDefault(t *testing.T) {
	g, _ := newTestGateway(t)
	s, _ := connect(t, g, "Lunch")
	mustStatus(t, launch(s, "", "Dinely"), StatusSettled)
	if err := g.TakeOver("pixel"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if !autoDevicePerson(g, "pixel") {
		t.Fatal("the phone left manual control with automatic hand-back off")
	}
	mustStatus(t, s.Act(context.Background(), Call{}, Action{Tool: "key", Key: "back"}), StatusTookOver)
}

// With automatic hand-back on, a takeover starts the timer; when it runs out
// the same state as HandBack is cleared, the task keeps running, and the
// next handoff receives the accumulated answer without another card.
func TestAutoHandbackAfterTakeover(t *testing.T) {
	g, _ := newTestGateway(t, func(o *Options) {
		o.AutoTimeouts = AutoTimeouts{AutoHandback: true, AutoHandbackAfter: 60 * time.Millisecond, AutoHandbackAction: TimeoutAllow,
			HandoffAfter: 2 * time.Second, HandoffAction: TimeoutAllow}
	})
	s, _ := connect(t, g, "Lunch")
	mustStatus(t, launch(s, "", "Dinely"), StatusSettled)
	if err := g.TakeOver("pixel"); err != nil {
		t.Fatal(err)
	}
	if !autoDevicePerson(g, "pixel") {
		t.Fatal("TakeOver did not put the person in control")
	}
	waitUntil(t, "the automatic hand-back", func() bool { return !autoDevicePerson(g, "pixel") })
	if q := autoDeviceQuiet(g, "pixel"); q != 0 {
		t.Fatalf("quiet flags after hand-back: %d", q)
	}
	if d := g.Devices()[0]; d.Status == DeviceInControl {
		t.Fatalf("device still in control: %+v", d)
	}
	if tv := g.Tasks(); len(tv) != 1 || tv[0].State != TaskWorking {
		t.Fatalf("task after hand-back: %+v", tv)
	}
	// The answer waits for the next phone_handoff, as HandBack's does.
	res := s.Handoff(context.Background(), HandoffRequest{Reason: "Sign in"})
	mustStatus(t, res, StatusSettled)
	if !strings.Contains(res.Note, "automatically") || res.Screen == nil {
		t.Fatalf("handoff after automatic hand-back: %+v", res)
	}
	// The agent's following action is not blocked by d.person.
	mustStatus(t, s.Act(context.Background(), Call{}, Action{Tool: "key", Key: "back"}), StatusSettled)
}

// Mirror input, touches on the phone itself and TakeOver all start the
// automatic hand-back timer.
func TestAutoHandbackStartedByPersonInputs(t *testing.T) {
	g, _ := newTestGateway(t, func(o *Options) {
		o.AutoTimeouts = AutoTimeouts{AutoHandback: true, AutoHandbackAfter: 50 * time.Millisecond, AutoHandbackAction: TimeoutAllow,
			HandoffAfter: 2 * time.Second, HandoffAction: TimeoutAllow}
	})
	s, _ := connect(t, g, "Lunch")
	mustStatus(t, launch(s, "", "Dinely"), StatusSettled)
	triggers := map[string]func(){
		"mirror key": func() {
			if err := g.Key("pixel", driver.KeyBack); err != nil {
				t.Errorf("Key: %v", err)
			}
		},
		"person touch": func() {
			if err := g.PersonTouched("pixel"); err != nil {
				t.Errorf("PersonTouched: %v", err)
			}
		},
		"mirror touch": func() {
			if err := g.Touch("pixel", driver.TouchDown, screen.Point{X: 100, Y: 200}); err != nil {
				t.Errorf("Touch: %v", err)
			}
			if err := g.Touch("pixel", driver.TouchUp, screen.Point{X: 100, Y: 200}); err != nil {
				t.Errorf("Touch: %v", err)
			}
		},
		"take over": func() {
			if err := g.TakeOver("pixel"); err != nil {
				t.Errorf("TakeOver: %v", err)
			}
		},
	}
	for name, trigger := range triggers {
		t.Run(name, func(t *testing.T) {
			trigger()
			if !autoDevicePerson(g, "pixel") {
				t.Fatalf("%s did not take over", name)
			}
			waitUntil(t, "automatic hand-back after "+name, func() bool { return !autoDevicePerson(g, "pixel") })
		})
	}
}

// Every manual input during a takeover resets the countdown.
func TestAutoHandbackResetsOnInput(t *testing.T) {
	g, _ := newTestGateway(t, func(o *Options) {
		o.AutoTimeouts = AutoTimeouts{AutoHandback: true, AutoHandbackAfter: 500 * time.Millisecond, AutoHandbackAction: TimeoutAllow,
			HandoffAfter: 2 * time.Second, HandoffAction: TimeoutAllow}
	})
	s, _ := connect(t, g, "Lunch")
	mustStatus(t, launch(s, "", "Dinely"), StatusSettled)
	if err := g.TakeOver("pixel"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(250 * time.Millisecond)
	reset := time.Now()
	if err := g.PersonTouched("pixel"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(250 * time.Millisecond)
	if time.Since(reset) < 450*time.Millisecond && !autoDevicePerson(g, "pixel") {
		t.Fatal("the timer was not reset by the new input")
	}
	waitUntil(t, "hand-back after the reset countdown", func() bool { return !autoDevicePerson(g, "pixel") })
	if since := time.Since(reset); since < 400*time.Millisecond {
		t.Fatalf("handed back %v after the reset, want about 500 ms", since)
	}
}

// The automatic Deny action refuses a waiting handoff and keeps manual
// control, and does nothing while no handoff is open.
func TestAutoHandbackDenyAction(t *testing.T) {
	g, _ := newTestGateway(t, func(o *Options) {
		o.MaxBlock = 2 * time.Second
		o.AutoTimeouts = AutoTimeouts{AutoHandback: true, AutoHandbackAfter: 60 * time.Millisecond, AutoHandbackAction: TimeoutDeny,
			HandoffAfter: 2 * time.Second, HandoffAction: TimeoutAllow}
	})
	s, _ := connect(t, g, "Lunch")
	mustStatus(t, launch(s, "", "Dinely"), StatusSettled)
	if err := g.TakeOver("pixel"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(150 * time.Millisecond)
	if !autoDevicePerson(g, "pixel") {
		t.Fatal("the Deny timer handed control back")
	}
	if len(g.Needs()) != 0 {
		t.Fatalf("the Deny timer opened or answered something without a handoff: %+v", g.Needs())
	}
	// Reset the idle timer, then open a handoff: the timer declines it and
	// the person keeps the phone.
	if err := g.PersonTouched("pixel"); err != nil {
		t.Fatal(err)
	}
	res := s.Handoff(context.Background(), HandoffRequest{Reason: "Sign in"})
	mustStatus(t, res, StatusDenied)
	if !autoDevicePerson(g, "pixel") {
		t.Fatal("a declined handoff gave up manual control")
	}
	if q := autoDeviceQuiet(g, "pixel"); q&quietPerson == 0 {
		t.Fatalf("quiet person flag cleared: %d", q)
	}
	if len(g.Needs()) != 0 {
		t.Fatalf("handoff card stayed: %+v", g.Needs())
	}
}

// Background work does not start an idle timer, and a task working on a
// background display is not a foreground lease. Lease end, Stop, pause,
// offline, HandBack and turning the setting off all invalidate the timer.
func TestAutoHandbackCancellation(t *testing.T) {
	config := AutoTimeouts{AutoHandback: true, AutoHandbackAfter: 60 * time.Millisecond, AutoHandbackAction: TimeoutAllow,
		HandoffAfter: 2 * time.Second, HandoffAction: TimeoutAllow}

	t.Run("background", func(t *testing.T) {
		x := newExtraDev("pixel", "Pixel 9")
		g := newExtraGateway(t, x, func(o *Options) { o.AutoTimeouts = config })
		if err := g.SetBackground("pixel", true); err != nil {
			t.Fatal(err)
		}
		s, _ := connect(t, g, "Lunch")
		if len(x.backgrounds()) != 1 {
			t.Fatalf("%d background displays", len(x.backgrounds()))
		}
		if err := g.PersonTouched("pixel"); err != nil {
			t.Fatal(err)
		}
		time.Sleep(130 * time.Millisecond)
		if autoDevicePerson(g, "pixel") {
			t.Fatal("a touch while working in the background took over")
		}
		mustStatus(t, s.Act(context.Background(), Call{}, Action{Tool: "launch", App: "Dinely"}), StatusSettled)
		// Even an explicit TakeOver has no foreground lease to time.
		if err := g.TakeOver("pixel"); err != nil {
			t.Fatal(err)
		}
		time.Sleep(130 * time.Millisecond)
		if !autoDevicePerson(g, "pixel") {
			t.Fatal("automatic hand-back ran on a background lease")
		}
	})

	t.Run("lease end", func(t *testing.T) {
		g, _ := newTestGateway(t, func(o *Options) { o.AutoTimeouts = config })
		s, _ := connect(t, g, "Lunch")
		mustStatus(t, launch(s, "", "Dinely"), StatusSettled)
		if err := g.TakeOver("pixel"); err != nil {
			t.Fatal(err)
		}
		mustStatus(t, s.Release(context.Background(), ReleaseRequest{Summary: "done"}), StatusSettled)
		time.Sleep(150 * time.Millisecond)
		if !autoDevicePerson(g, "pixel") {
			t.Fatal("hand-back ran after the lease ended")
		}
		if d := g.Devices()[0]; d.Status != DeviceInControl {
			t.Fatalf("device after lease end: %+v", d)
		}
	})

	t.Run("stop", func(t *testing.T) {
		g, _ := newTestGateway(t, func(o *Options) { o.AutoTimeouts = config })
		s, _ := connect(t, g, "Lunch")
		mustStatus(t, launch(s, "", "Dinely"), StatusSettled)
		if err := g.TakeOver("pixel"); err != nil {
			t.Fatal(err)
		}
		if err := g.Stop("pixel"); err != nil {
			t.Fatal(err)
		}
		time.Sleep(150 * time.Millisecond)
		if !autoDevicePerson(g, "pixel") {
			t.Fatal("hand-back ran after Stop")
		}
		if !s.Stopped("pixel") {
			t.Fatal("the Stop was lost after the takeover")
		}
	})

	t.Run("offline", func(t *testing.T) {
		g, dev := newTestGateway(t, func(o *Options) {
			o.ReconnectGrace = 2 * time.Second
			o.AutoTimeouts = config
		})
		s, _ := connect(t, g, "Lunch")
		mustStatus(t, launch(s, "", "Dinely"), StatusSettled)
		if err := g.TakeOver("pixel"); err != nil {
			t.Fatal(err)
		}
		dev.SetOffline(true)
		waitUntil(t, "the phone to go offline", func() bool { return g.Devices()[0].Status == DeviceOffline })
		time.Sleep(130 * time.Millisecond)
		dev.SetOffline(false)
		waitUntil(t, "the phone to come back", func() bool { return g.Devices()[0].Info.State == driver.StateOnline })
		if !autoDevicePerson(g, "pixel") {
			t.Fatal("offline cancelled the person's control instead of the timer")
		}
		time.Sleep(100 * time.Millisecond)
		if !autoDevicePerson(g, "pixel") {
			t.Fatal("the timer restarted after the phone came back")
		}
	})

	t.Run("pause", func(t *testing.T) {
		g, _ := newTestGateway(t, func(o *Options) { o.AutoTimeouts = config })
		s, _ := connect(t, g, "Lunch")
		mustStatus(t, launch(s, "", "Dinely"), StatusSettled)
		if err := g.TakeOver("pixel"); err != nil {
			t.Fatal(err)
		}
		if err := g.PauseDevice("pixel"); err != nil {
			t.Fatal(err)
		}
		time.Sleep(130 * time.Millisecond)
		if err := g.ResumeDevice("pixel"); err != nil {
			t.Fatal(err)
		}
		waitUntil(t, "the phone to resume", func() bool { return g.Devices()[0].Info.State == driver.StateOnline })
		if autoDevicePerson(g, "pixel") {
			t.Fatal("a paused phone kept manual control")
		}
		if d := g.Devices()[0]; d.Status == DeviceInControl {
			t.Fatalf("device after resume: %+v", d)
		}
	})

	t.Run("setting off and on", func(t *testing.T) {
		long := config
		long.AutoHandbackAfter = 150 * time.Millisecond
		g, _ := newTestGateway(t, func(o *Options) { o.AutoTimeouts = long })
		s, _ := connect(t, g, "Lunch")
		mustStatus(t, launch(s, "", "Dinely"), StatusSettled)
		if err := g.TakeOver("pixel"); err != nil {
			t.Fatal(err)
		}
		g.SetAutoTimeouts(AutoTimeouts{})
		time.Sleep(220 * time.Millisecond)
		if !autoDevicePerson(g, "pixel") {
			t.Fatal("turning the setting off did not cancel the timer")
		}
		// Turning it on while the person is already in control starts it.
		on := config
		on.AutoHandbackAfter = 40 * time.Millisecond
		g.SetAutoTimeouts(on)
		waitUntil(t, "hand-back after turning the setting on", func() bool { return !autoDevicePerson(g, "pixel") })
	})

	t.Run("manual hand-back invalidates the old timer", func(t *testing.T) {
		g, _ := newTestGateway(t, func(o *Options) {
			o.AutoTimeouts = AutoTimeouts{AutoHandback: true, AutoHandbackAfter: 600 * time.Millisecond, AutoHandbackAction: TimeoutAllow}
		})
		s, _ := connect(t, g, "Lunch")
		mustStatus(t, launch(s, "", "Dinely"), StatusSettled)
		if err := g.TakeOver("pixel"); err != nil {
			t.Fatal(err)
		}
		time.Sleep(100 * time.Millisecond)
		if err := g.HandBack("pixel", ""); err != nil {
			t.Fatal(err)
		}
		time.Sleep(80 * time.Millisecond)
		if err := g.TakeOver("pixel"); err != nil {
			t.Fatal(err)
		}
		time.Sleep(460 * time.Millisecond)
		if !autoDevicePerson(g, "pixel") {
			t.Fatal("the old timer handed back a new takeover")
		}
		waitUntil(t, "the new timer", func() bool { return !autoDevicePerson(g, "pixel") })
	})

	t.Run("explicit deny", func(t *testing.T) {
		g, _ := newTestGateway(t, func(o *Options) {
			o.MaxBlock = 2 * time.Second
			o.AutoTimeouts = AutoTimeouts{AutoHandback: true, AutoHandbackAfter: 300 * time.Millisecond, AutoHandbackAction: TimeoutAllow,
				HandoffAfter: 2 * time.Second, HandoffAction: TimeoutAllow}
		})
		s, _ := connect(t, g, "Lunch")
		mustStatus(t, launch(s, "", "Dinely"), StatusSettled)
		if err := g.TakeOver("pixel"); err != nil {
			t.Fatal(err)
		}
		done := make(chan *Result, 1)
		go func() { done <- s.Handoff(context.Background(), HandoffRequest{Reason: "Sign in"}) }()
		n := waitNeedKind(t, g, NeedHandoff)
		if err := g.Decide(n.ID, Deny, "no"); err != nil {
			t.Fatal(err)
		}
		res := <-done
		mustStatus(t, res, StatusDenied)
		time.Sleep(380 * time.Millisecond)
		if !autoDevicePerson(g, "pixel") {
			t.Fatal("automatic hand-back overrode the person's Deny")
		}
		if ans := autoLeaseAnswer(g, "pixel"); ans != nil {
			t.Fatalf("a stale answer stayed after Deny: %+v", ans)
		}
	})
}

// The handoff timeout uses the automatic setting only while automatic
// hand-back is on: Allow hands control back and clears the person's state,
// Deny keeps manual control, and turning auto hand-back off keeps the old
// 15-minute Deny timeout.
func TestHandoffTimeoutAutoHandback(t *testing.T) {
	ctx := context.Background()

	t.Run("allow clears takeover and hands back", func(t *testing.T) {
		g, _ := newTestGateway(t, func(o *Options) {
			o.MaxBlock = 2 * time.Second
			o.AutoTimeouts = AutoTimeouts{AutoHandback: true, AutoHandbackAfter: 5 * time.Second, AutoHandbackAction: TimeoutAllow,
				HandoffAfter: 60 * time.Millisecond, HandoffAction: TimeoutAllow}
		})
		s, _ := connect(t, g, "Lunch")
		mustStatus(t, launch(s, "", "Dinely"), StatusSettled)
		if err := g.TakeOver("pixel"); err != nil {
			t.Fatal(err)
		}
		done := make(chan *Result, 1)
		go func() { done <- s.Handoff(ctx, HandoffRequest{Reason: "Sign in"}) }()
		n := waitNeedKind(t, g, NeedHandoff)
		if !n.AutoTimeout || n.TimeoutDecision != AllowOnce {
			t.Fatalf("handoff card %+v, want automatic AllowOnce", n)
		}
		if d := n.Deadline.Sub(n.Created); d < 40*time.Millisecond || d > 400*time.Millisecond {
			t.Fatalf("handoff waits %v, want about 60 ms", d)
		}
		res := <-done
		mustStatus(t, res, StatusSettled)
		if !strings.Contains(res.Note, "handed control back automatically") || res.Screen == nil {
			t.Fatalf("handoff result: %+v", res)
		}
		if autoDevicePerson(g, "pixel") || autoDeviceQuiet(g, "pixel") != 0 {
			t.Fatalf("person %v quiet %d after handoff timeout", autoDevicePerson(g, "pixel"), autoDeviceQuiet(g, "pixel"))
		}
		if tv := g.Tasks(); len(tv) != 1 || tv[0].State != TaskWorking {
			t.Fatalf("task after handoff timeout: %+v", tv)
		}
		mustStatus(t, s.Act(ctx, Call{}, Action{Tool: "key", Key: "back"}), StatusSettled)
	})

	t.Run("allow keeps the answer for the next handoff", func(t *testing.T) {
		g, _ := newTestGateway(t, func(o *Options) {
			o.MaxBlock = 15 * time.Millisecond
			o.AutoTimeouts = AutoTimeouts{AutoHandback: true, AutoHandbackAfter: 5 * time.Second, AutoHandbackAction: TimeoutAllow,
				HandoffAfter: 70 * time.Millisecond, HandoffAction: TimeoutAllow}
		})
		s, _ := connect(t, g, "Lunch")
		mustStatus(t, launch(s, "", "Dinely"), StatusSettled)
		if err := g.TakeOver("pixel"); err != nil {
			t.Fatal(err)
		}
		first := s.Handoff(ctx, HandoffRequest{Reason: "Sign in"})
		mustStatus(t, first, StatusPending)
		waitUntil(t, "the handoff timeout", func() bool { return len(g.Needs()) == 0 })
		waitUntil(t, "the automatic hand-back", func() bool { return !autoDevicePerson(g, "pixel") })
		if autoDeviceQuiet(g, "pixel") != 0 {
			t.Fatalf("quiet %d after timeout", autoDeviceQuiet(g, "pixel"))
		}
		if tv := g.Tasks(); len(tv) != 1 || tv[0].State != TaskWorking {
			t.Fatalf("task after timeout: %+v", tv)
		}
		next := s.Handoff(ctx, HandoffRequest{Reason: "Another reason"})
		mustStatus(t, next, StatusSettled)
		if !strings.Contains(next.Note, "automatically") {
			t.Fatalf("next handoff note: %q", next.Note)
		}
	})

	t.Run("deny keeps control", func(t *testing.T) {
		g, _ := newTestGateway(t, func(o *Options) {
			o.MaxBlock = 2 * time.Second
			o.AutoTimeouts = AutoTimeouts{AutoHandback: true, AutoHandbackAfter: 5 * time.Second, AutoHandbackAction: TimeoutAllow,
				HandoffAfter: 60 * time.Millisecond, HandoffAction: TimeoutDeny}
		})
		s, _ := connect(t, g, "Lunch")
		mustStatus(t, launch(s, "", "Dinely"), StatusSettled)
		if err := g.TakeOver("pixel"); err != nil {
			t.Fatal(err)
		}
		done := make(chan *Result, 1)
		go func() { done <- s.Handoff(ctx, HandoffRequest{Reason: "Sign in"}) }()
		n := waitNeedKind(t, g, NeedHandoff)
		if !n.AutoTimeout || n.TimeoutDecision != Deny {
			t.Fatalf("handoff card %+v, want automatic Deny", n)
		}
		res := <-done
		mustStatus(t, res, StatusDenied)
		if !autoDevicePerson(g, "pixel") {
			t.Fatal("a Denied handoff gave up manual control")
		}
		if q := autoDeviceQuiet(g, "pixel"); q&quietPerson == 0 || q&quietHandoff != 0 {
			t.Fatalf("quiet flags after Denied handoff: %d", q)
		}
		mustStatus(t, s.Act(ctx, Call{}, Action{Tool: "key", Key: "back"}), StatusTookOver)
	})

	t.Run("deny keeps the answer for the next handoff", func(t *testing.T) {
		g, _ := newTestGateway(t, func(o *Options) {
			o.MaxBlock = 15 * time.Millisecond
			o.AutoTimeouts = AutoTimeouts{AutoHandback: true, AutoHandbackAfter: 5 * time.Second, AutoHandbackAction: TimeoutAllow,
				HandoffAfter: 60 * time.Millisecond, HandoffAction: TimeoutDeny}
		})
		s, _ := connect(t, g, "Lunch")
		mustStatus(t, launch(s, "", "Dinely"), StatusSettled)
		first := s.Handoff(ctx, HandoffRequest{Reason: "Sign in"})
		mustStatus(t, first, StatusPending)
		waitUntil(t, "the handoff timeout", func() bool { return len(g.Needs()) == 0 })
		next := s.Handoff(ctx, HandoffRequest{Reason: "Another reason"})
		mustStatus(t, next, StatusDenied)
		if !strings.Contains(next.Note, "No answer") {
			t.Fatalf("next handoff note: %q", next.Note)
		}
	})

	t.Run("off keeps the existing timeout", func(t *testing.T) {
		g, _ := newTestGateway(t, func(o *Options) {
			o.MaxBlock = 2 * time.Second
			o.HandoffTimeout = 60 * time.Millisecond
			o.AutoTimeouts = AutoTimeouts{HandoffAfter: 20 * time.Millisecond, HandoffAction: TimeoutAllow}
		})
		s, _ := connect(t, g, "Lunch")
		mustStatus(t, launch(s, "", "Dinely"), StatusSettled)
		done := make(chan *Result, 1)
		go func() { done <- s.Handoff(ctx, HandoffRequest{Reason: "Sign in"}) }()
		n := waitNeedKind(t, g, NeedHandoff)
		if n.AutoTimeout || n.TimeoutDecision == AllowOnce {
			t.Fatalf("handoff card %+v, want the default Deny timeout", n)
		}
		if d := n.Deadline.Sub(n.Created); d < 40*time.Millisecond || d > 400*time.Millisecond {
			t.Fatalf("handoff waits %v, want HandoffTimeout 60 ms", d)
		}
		res := <-done
		mustStatus(t, res, StatusDenied)
	})

	t.Run("turning off retimes an open handoff", func(t *testing.T) {
		g, _ := newTestGateway(t, func(o *Options) {
			o.MaxBlock = 15 * time.Millisecond
			o.HandoffTimeout = 2 * time.Second
			o.AutoTimeouts = AutoTimeouts{AutoHandback: true, AutoHandbackAfter: 5 * time.Second, AutoHandbackAction: TimeoutAllow,
				HandoffAfter: 80 * time.Millisecond, HandoffAction: TimeoutAllow}
		})
		s, _ := connect(t, g, "Lunch")
		mustStatus(t, launch(s, "", "Dinely"), StatusSettled)
		res := s.Handoff(ctx, HandoffRequest{Reason: "Sign in"})
		mustStatus(t, res, StatusPending)
		n := waitNeedKind(t, g, NeedHandoff)
		if !n.AutoTimeout || n.TimeoutDecision != AllowOnce {
			t.Fatalf("before turning off: %+v", n)
		}
		g.SetAutoTimeouts(AutoTimeouts{})
		n = waitNeedKind(t, g, NeedHandoff)
		if n.AutoTimeout || n.TimeoutDecision != Deny {
			t.Fatalf("after turning off: %+v", n)
		}
		if d := n.Deadline.Sub(n.Created); d < 1500*time.Millisecond {
			t.Fatalf("retimed handoff deadline %v, want HandoffTimeout 2 s", d)
		}
		time.Sleep(130 * time.Millisecond) // past the old 80 ms automatic timeout
		if len(g.Needs()) != 1 {
			t.Fatal("the handoff expired at the automatic timeout after it was turned off")
		}
		if err := g.Decide(n.ID, Deny, "no"); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("idle allow answers the waiting handoff", func(t *testing.T) {
		g, _ := newTestGateway(t, func(o *Options) {
			o.MaxBlock = 2 * time.Second
			o.AutoTimeouts = AutoTimeouts{AutoHandback: true, AutoHandbackAfter: 50 * time.Millisecond, AutoHandbackAction: TimeoutAllow,
				HandoffAfter: 2 * time.Second, HandoffAction: TimeoutAllow}
		})
		s, _ := connect(t, g, "Lunch")
		mustStatus(t, launch(s, "", "Dinely"), StatusSettled)
		if err := g.TakeOver("pixel"); err != nil {
			t.Fatal(err)
		}
		done := make(chan *Result, 1)
		go func() { done <- s.Handoff(ctx, HandoffRequest{Reason: "Sign in"}) }()
		waitNeedKind(t, g, NeedHandoff)
		res := <-done
		mustStatus(t, res, StatusSettled)
		if !strings.Contains(res.Note, "stopped using the phone") || res.Screen == nil {
			t.Fatalf("handoff result after idle hand-back: %+v", res)
		}
		if autoDevicePerson(g, "pixel") || autoDeviceQuiet(g, "pixel") != 0 {
			t.Fatalf("person %v quiet %d after idle hand-back", autoDevicePerson(g, "pixel"), autoDeviceQuiet(g, "pixel"))
		}
		mustStatus(t, s.Act(ctx, Call{}, Action{Tool: "key", Key: "back"}), StatusSettled)
	})
}

// The automatic approval timeout is opt-in, independent of automatic
// hand-back, and applies to non-handoff cards: AllowOnce goes through the
// usual re-check, Deny takes the deny path, and turning the setting off
// re-times cards already open so they cannot still auto-allow.
func TestApprovalAutoTimeout(t *testing.T) {
	ctx := context.Background()

	t.Run("off keeps existing deny", func(t *testing.T) {
		g, dev := newTestGateway(t, func(o *Options) {
			o.MaxBlock = 2 * time.Second
			o.ApprovalTimeout = 50 * time.Millisecond
		})
		s, _ := connect(t, g, "Lunch")
		cart := toCart(t, s)
		place := ref(t, cart, "Place order · $12.80")
		done := make(chan *Result, 1)
		go func() { done <- tap(s, place) }()
		n := waitNeedKind(t, g, NeedApproval)
		if n.AutoTimeout || n.TimeoutDecision == AllowOnce {
			t.Fatalf("default approval card %+v", n)
		}
		if d := n.Deadline.Sub(n.Created); d < 40*time.Millisecond || d > 400*time.Millisecond {
			t.Fatalf("approval waits %v, want ApprovalTimeout 50 ms", d)
		}
		res := <-done
		mustStatus(t, res, StatusDenied)
		if dev.Current() != "cart" {
			t.Fatalf("denied approval acted: screen %s", dev.Current())
		}
	})

	t.Run("allow runs after recheck", func(t *testing.T) {
		g, dev := newTestGateway(t, func(o *Options) {
			o.MaxBlock = 2 * time.Second
			o.ApprovalTimeout = 3 * time.Second
			o.AutoTimeouts = AutoTimeouts{ApprovalAutoTimeout: true, ApprovalAutoTimeoutAfter: 60 * time.Millisecond, ApprovalAutoTimeoutAction: TimeoutAllow}
		})
		s, _ := connect(t, g, "Lunch")
		cart := toCart(t, s)
		place := ref(t, cart, "Place order · $12.80")
		done := make(chan *Result, 1)
		go func() { done <- tap(s, place) }()
		n := waitNeedKind(t, g, NeedApproval)
		if !n.AutoTimeout || n.TimeoutDecision != AllowOnce {
			t.Fatalf("automatic approval card %+v", n)
		}
		if d := n.Deadline.Sub(n.Created); d < 40*time.Millisecond || d > 400*time.Millisecond {
			t.Fatalf("approval waits %v, want about 60 ms", d)
		}
		res := <-done
		mustStatus(t, res, StatusSettled)
		if !strings.Contains(res.Note, "allowed it automatically") || !strings.Contains(res.Message, "allowed this once") {
			t.Fatalf("automatic allow result: %+v", res)
		}
		if dev.Current() != "done" || len(g.Needs()) != 0 {
			t.Fatalf("screen %s needs %+v", dev.Current(), g.Needs())
		}
	})

	t.Run("allow re-checks the screen", func(t *testing.T) {
		g, dev := newTestGateway(t, func(o *Options) {
			o.MaxBlock = 2 * time.Second
			o.AutoTimeouts = AutoTimeouts{ApprovalAutoTimeout: true, ApprovalAutoTimeoutAfter: 80 * time.Millisecond, ApprovalAutoTimeoutAction: TimeoutAllow}
		})
		s, _ := connect(t, g, "Lunch")
		cart := toCart(t, s)
		place := ref(t, cart, "Place order · $12.80")
		done := make(chan *Result, 1)
		go func() { done <- tap(s, place) }()
		waitNeedKind(t, g, NeedApproval)
		dev.AddToCart()
		res := <-done
		mustStatus(t, res, StatusStale)
		if dev.Current() != "cart" || dev.Cart() != 2 {
			t.Fatalf("stale auto-allow acted: screen %s cart %d", dev.Current(), dev.Cart())
		}
	})

	t.Run("allow is kept for a later approval_id", func(t *testing.T) {
		g, dev := newTestGateway(t, func(o *Options) {
			o.MaxBlock = 15 * time.Millisecond
			o.ApprovalTimeout = 3 * time.Second
			o.AutoTimeouts = AutoTimeouts{ApprovalAutoTimeout: true, ApprovalAutoTimeoutAfter: 60 * time.Millisecond, ApprovalAutoTimeoutAction: TimeoutAllow}
		})
		s, _ := connect(t, g, "Lunch")
		cart := toCart(t, s)
		place := ref(t, cart, "Place order · $12.80")
		res := tap(s, place)
		mustStatus(t, res, StatusPending)
		waitUntil(t, "the automatic approval", func() bool { return len(g.Needs()) == 0 })
		res = s.Act(ctx, Call{ApprovalID: res.ApprovalID}, Action{Tool: "tap", Ref: place})
		mustStatus(t, res, StatusSettled)
		if dev.Current() != "done" {
			t.Fatalf("approved action did not run: screen %s", dev.Current())
		}
	})

	t.Run("deny", func(t *testing.T) {
		g, dev := newTestGateway(t, func(o *Options) {
			o.MaxBlock = 2 * time.Second
			o.ApprovalTimeout = 3 * time.Second
			o.AutoTimeouts = AutoTimeouts{ApprovalAutoTimeout: true, ApprovalAutoTimeoutAfter: 50 * time.Millisecond, ApprovalAutoTimeoutAction: TimeoutDeny}
		})
		s, _ := connect(t, g, "Lunch")
		cart := toCart(t, s)
		place := ref(t, cart, "Place order · $12.80")
		start := time.Now()
		res := tap(s, place)
		mustStatus(t, res, StatusDenied)
		if time.Since(start) > 2*time.Second {
			t.Fatalf("auto Deny used the old %v timeout", time.Since(start))
		}
		if !strings.Contains(res.Message, "Nobody answered in time") || dev.Current() != "cart" {
			t.Fatalf("auto Deny: %+v screen %s", res, dev.Current())
		}
	})

	t.Run("agent request", func(t *testing.T) {
		g, _ := newTestGateway(t, func(o *Options) {
			o.MaxBlock = 2 * time.Second
			o.AutoTimeouts = AutoTimeouts{ApprovalAutoTimeout: true, ApprovalAutoTimeoutAfter: 50 * time.Millisecond, ApprovalAutoTimeoutAction: TimeoutAllow}
		})
		s, _ := connect(t, g, "Lunch")
		res := s.RequestApproval(ctx, ApprovalRequest{Summary: "May I order lunch?"})
		mustStatus(t, res, StatusSettled)
		if res.Decision != "allow" || !strings.Contains(res.Note, "allowed it automatically") {
			t.Fatalf("auto-allowed request: %+v", res)
		}
	})

	t.Run("new agent allow", func(t *testing.T) {
		g, _ := newTestGateway(t, func(o *Options) {
			o.TrustNewAgents = false
			o.MaxBlock = 2 * time.Second
			o.AutoTimeouts = AutoTimeouts{ApprovalAutoTimeout: true, ApprovalAutoTimeoutAfter: 60 * time.Millisecond, ApprovalAutoTimeoutAction: TimeoutAllow}
		})
		s := g.OpenSession(agent)
		mustStatus(t, s.Connect(ctx, ConnectRequest{Task: "Book a table"}), StatusSettled)
		if !g.agentApproved(ctx, agent) {
			t.Fatal("auto-allowed agent was not remembered")
		}
	})

	t.Run("new agent allow with no waiting call", func(t *testing.T) {
		g, _ := newTestGateway(t, func(o *Options) {
			o.TrustNewAgents = false
			o.MaxBlock = 15 * time.Millisecond
			o.AutoTimeouts = AutoTimeouts{ApprovalAutoTimeout: true, ApprovalAutoTimeoutAfter: 60 * time.Millisecond, ApprovalAutoTimeoutAction: TimeoutAllow}
		})
		s := g.OpenSession(agent)
		res := s.Connect(ctx, ConnectRequest{Task: "Book a table"})
		mustStatus(t, res, StatusPending)
		waitUntil(t, "the agent approval timeout", func() bool { return len(g.Needs()) == 0 })
		waitUntil(t, "the agent to be allowed", func() bool { return g.agentApproved(ctx, agent) })
		res = s.Connect(ctx, ConnectRequest{Call: Call{ApprovalID: res.ApprovalID}, Task: "Book a table"})
		mustStatus(t, res, StatusSettled)
	})

	t.Run("new agent deny", func(t *testing.T) {
		g, _ := newTestGateway(t, func(o *Options) {
			o.TrustNewAgents = false
			o.MaxBlock = 2 * time.Second
			o.AutoTimeouts = AutoTimeouts{ApprovalAutoTimeout: true, ApprovalAutoTimeoutAfter: 50 * time.Millisecond, ApprovalAutoTimeoutAction: TimeoutDeny}
		})
		s := g.OpenSession(agent)
		res := s.Connect(ctx, ConnectRequest{Task: "Book a table"})
		mustStatus(t, res, StatusDenied)
		if g.agentApproved(ctx, agent) {
			t.Fatal("auto-denied agent was approved")
		}
		if len(g.Needs()) != 0 {
			t.Fatalf("cards left: %+v", g.Needs())
		}
	})

	t.Run("after stop allow", func(t *testing.T) {
		g, _ := newTestGateway(t, func(o *Options) {
			o.MaxBlock = 2 * time.Second
			o.AutoTimeouts = AutoTimeouts{ApprovalAutoTimeout: true, ApprovalAutoTimeoutAfter: 50 * time.Millisecond, ApprovalAutoTimeoutAction: TimeoutAllow}
		})
		s, _ := connect(t, g, "Lunch")
		if err := g.Stop("pixel"); err != nil {
			t.Fatal(err)
		}
		res := s.Connect(ctx, ConnectRequest{Task: "Dinner"})
		mustStatus(t, res, StatusSettled)
		if len(g.Needs()) != 0 {
			t.Fatalf("cards left: %+v", g.Needs())
		}
	})

	t.Run("after stop allow with no waiting call", func(t *testing.T) {
		g, _ := newTestGateway(t, func(o *Options) {
			o.MaxBlock = 15 * time.Millisecond
			o.AutoTimeouts = AutoTimeouts{ApprovalAutoTimeout: true, ApprovalAutoTimeoutAfter: 60 * time.Millisecond, ApprovalAutoTimeoutAction: TimeoutAllow}
		})
		s, _ := connect(t, g, "Lunch")
		if err := g.Stop("pixel"); err != nil {
			t.Fatal(err)
		}
		res := s.Connect(ctx, ConnectRequest{Task: "Dinner"})
		mustStatus(t, res, StatusPending)
		if res.Rule != afterStopRule {
			t.Fatalf("asked rule %q, want %q", res.Rule, afterStopRule)
		}
		waitUntil(t, "the After Stop timeout", func() bool { return len(g.Needs()) == 0 })
		res = s.Connect(ctx, ConnectRequest{Call: Call{ApprovalID: res.ApprovalID}, Task: "Dinner"})
		mustStatus(t, res, StatusSettled)
	})

	t.Run("after stop deny", func(t *testing.T) {
		g, _ := newTestGateway(t, func(o *Options) {
			o.MaxBlock = 2 * time.Second
			o.AutoTimeouts = AutoTimeouts{ApprovalAutoTimeout: true, ApprovalAutoTimeoutAfter: 50 * time.Millisecond, ApprovalAutoTimeoutAction: TimeoutDeny}
		})
		s, _ := connect(t, g, "Lunch")
		if err := g.Stop("pixel"); err != nil {
			t.Fatal(err)
		}
		res := s.Connect(ctx, ConnectRequest{Task: "Dinner"})
		mustStatus(t, res, StatusDenied)
		if res.Rule != afterStopRule {
			t.Fatalf("denied rule %q, want %q", res.Rule, afterStopRule)
		}
	})

	t.Run("turning off retimes open cards to deny", func(t *testing.T) {
		g, dev := newTestGateway(t, func(o *Options) {
			o.MaxBlock = 15 * time.Millisecond
			o.ApprovalTimeout = 250 * time.Millisecond
			o.AutoTimeouts = AutoTimeouts{ApprovalAutoTimeout: true, ApprovalAutoTimeoutAfter: 60 * time.Millisecond, ApprovalAutoTimeoutAction: TimeoutAllow}
		})
		s, _ := connect(t, g, "Lunch")
		cart := toCart(t, s)
		place := ref(t, cart, "Place order · $12.80")
		res := tap(s, place)
		mustStatus(t, res, StatusPending)
		n := waitNeedKind(t, g, NeedApproval)
		if !n.AutoTimeout || n.TimeoutDecision != AllowOnce {
			t.Fatalf("before turning off: %+v", n)
		}
		g.SetAutoTimeouts(AutoTimeouts{})
		n = waitNeedKind(t, g, NeedApproval)
		if n.AutoTimeout || n.TimeoutDecision != Deny {
			t.Fatalf("after turning off: %+v", n)
		}
		if d := n.Deadline.Sub(n.Created); d < 200*time.Millisecond {
			t.Fatalf("retimed deadline %v, want the original 250 ms", d)
		}
		time.Sleep(100 * time.Millisecond) // past the old 60 ms automatic timeout
		if len(g.Needs()) != 1 {
			t.Fatal("the card still expired at the automatic timeout after it was turned off")
		}
		waitUntil(t, "the normal timeout to deny", func() bool { return len(g.Needs()) == 0 })
		res = s.Act(ctx, Call{ApprovalID: res.ApprovalID}, Action{Tool: "tap", Ref: place})
		mustStatus(t, res, StatusDenied)
		if dev.Current() != "cart" {
			t.Fatalf("card acted after being turned off: screen %s", dev.Current())
		}
	})

	t.Run("turning on retimes open cards to allow", func(t *testing.T) {
		g, dev := newTestGateway(t, func(o *Options) {
			o.MaxBlock = 15 * time.Millisecond
			o.ApprovalTimeout = 2 * time.Second
		})
		s, _ := connect(t, g, "Lunch")
		cart := toCart(t, s)
		place := ref(t, cart, "Place order · $12.80")
		res := tap(s, place)
		mustStatus(t, res, StatusPending)
		waitNeedKind(t, g, NeedApproval)
		g.SetAutoTimeouts(AutoTimeouts{ApprovalAutoTimeout: true, ApprovalAutoTimeoutAfter: 40 * time.Millisecond, ApprovalAutoTimeoutAction: TimeoutAllow})
		waitUntil(t, "the retimed automatic allow", func() bool { return len(g.Needs()) == 0 })
		res = s.Act(ctx, Call{ApprovalID: res.ApprovalID}, Action{Tool: "tap", Ref: place})
		mustStatus(t, res, StatusSettled)
		if dev.Current() != "done" {
			t.Fatalf("retimed approval did not run: screen %s", dev.Current())
		}
	})
}

// approvalPolicyLocked covers every approval kind: automatic hand-back only
// changes handoffs, automatic approval handling changes every card except a
// handoff, and with both off the old timeouts and Deny return.
func TestApprovalPolicyByKind(t *testing.T) {
	g, _ := newTestGateway(t, func(o *Options) {
		o.ApprovalTimeout = 70 * time.Millisecond
		o.NewAgentTimeout = 90 * time.Millisecond
		o.HandoffTimeout = 110 * time.Millisecond
		o.AutoTimeouts = AutoTimeouts{ApprovalAutoTimeout: true, ApprovalAutoTimeoutAfter: 30 * time.Millisecond, ApprovalAutoTimeoutAction: TimeoutAllow}
	})
	g.mu.Lock()
	for _, kind := range []approval.Kind{approval.KindAction, approval.KindAgent, approval.KindRequest, approval.KindAfterStop} {
		timeout, decision, auto := g.approvalPolicyLocked(kind)
		if timeout != 30*time.Millisecond || decision != approval.AllowOnce || !auto {
			t.Errorf("%s: %v %s %v, want 30ms AllowOnce auto", kind, timeout, decision, auto)
		}
	}
	if timeout, decision, auto := g.approvalPolicyLocked(approval.KindHandoff); timeout != 110*time.Millisecond || decision != approval.Deny || auto {
		t.Errorf("handoff with auto hand-back off: %v %s %v, want 110ms Deny", timeout, decision, auto)
	}
	g.auto.ApprovalAutoTimeout = false
	for kind, want := range map[approval.Kind]time.Duration{
		approval.KindAction: 70 * time.Millisecond, approval.KindRequest: 70 * time.Millisecond,
		approval.KindAgent: 90 * time.Millisecond, approval.KindAfterStop: 90 * time.Millisecond,
	} {
		timeout, decision, auto := g.approvalPolicyLocked(kind)
		if timeout != want || decision != approval.Deny || auto {
			t.Errorf("%s with auto approval off: %v %s %v, want %v Deny", kind, timeout, decision, auto, want)
		}
	}
	g.auto.AutoHandback = true
	g.auto.HandoffAfter = 25 * time.Millisecond
	g.auto.HandoffAction = TimeoutAllow
	if timeout, decision, auto := g.approvalPolicyLocked(approval.KindHandoff); timeout != 25*time.Millisecond || decision != approval.AllowOnce || !auto {
		t.Errorf("handoff with auto hand-back on: %v %s %v", timeout, decision, auto)
	}
	g.mu.Unlock()
}

func TestAutoCountdownStartsWithNewPolicy(t *testing.T) {
	g, _ := newTestGateway(t, func(o *Options) { o.ApprovalTimeout = time.Minute })
	card := g.openApproval(approval.Request{Kind: approval.KindAction})
	time.Sleep(20 * time.Millisecond)
	before := time.Now()
	cfg := AutoTimeouts{ApprovalAutoTimeout: true, ApprovalAutoTimeoutAfter: time.Second}
	g.SetAutoTimeouts(cfg)
	got, _ := g.approvals.Get(card.ID)
	if got.Deadline.Before(before.Add(time.Second)) || got.TimeoutDecision != approval.AllowOnce {
		t.Fatalf("counted time before enabling automatic approval: %+v", got)
	}
	cfg.AutoHandback = true
	g.SetAutoTimeouts(cfg)
	if same, _ := g.approvals.Get(card.ID); !same.Deadline.Equal(got.Deadline) {
		t.Fatal("unrelated setting restarted automatic approval")
	}
	cfg.ApprovalAutoTimeout = false
	g.SetAutoTimeouts(cfg)
	if off, _ := g.approvals.Get(card.ID); !off.Deadline.Equal(card.Deadline) || off.TimeoutDecision != approval.Deny {
		t.Fatal("did not restore original deadline and deny")
	}
}

func TestAutoHandoffResetsWhilePersonUsesPhone(t *testing.T) {
	g, _ := newTestGateway(t, func(o *Options) {
		o.MaxBlock = 10 * time.Millisecond
		o.AutoTimeouts = AutoTimeouts{AutoHandback: true, AutoHandbackAfter: 2 * time.Second, HandoffAfter: time.Second}
	})
	s, _ := connect(t, g, "Lunch")
	res := s.Handoff(context.Background(), HandoffRequest{Reason: "Sign in"})
	mustStatus(t, res, StatusPending)
	for range 2 {
		before := time.Now()
		if err := g.PersonTouched("pixel"); err != nil {
			t.Fatal(err)
		}
		card, _ := g.approvals.Get(res.ApprovalID)
		if card.State != approval.Open || card.Deadline.Before(before.Add(time.Second)) {
			t.Fatalf("old handoff could interrupt phone input: %+v", card)
		}
		time.Sleep(time.Millisecond)
	}
}
