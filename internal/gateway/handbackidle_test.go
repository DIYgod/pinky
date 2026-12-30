package gateway

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DIYgod/pinky/internal/demo"
	"github.com/DIYgod/pinky/internal/driver"
	"github.com/DIYgod/pinky/internal/screen"
)

// Move just the takeover deadline past the next idle check, without
// sleeping or changing the lease's own idle timeout.
func expireTakeover(t *testing.T, g *Gateway) {
	t.Helper()
	g.mu.Lock()
	l := g.devices["pixel"].lease
	if l == nil || l.handBackAt.IsZero() {
		g.mu.Unlock()
		t.Fatal("no hand-back scheduled")
	}
	l.handBackAt = time.Now().Add(-time.Second)
	g.mu.Unlock()
	g.expireIdle()
}

func TestAndroidHandBack(t *testing.T) {
	g, dev := newTestGateway(t)
	s, _ := connect(t, g, "Lunch")
	if err := g.TakeOver("pixel"); err != nil {
		t.Fatal(err)
	}
	g.SetAndroidHandBack(2 * time.Minute)
	if g.Devices()[0].HandBackAfter != 0 {
		t.Fatal("enabling the setting affected an existing manual takeover")
	}
	if err := g.HandBack("pixel", ""); err != nil {
		t.Fatal(err)
	}
	dev.PersonTouch()
	waitUntil(t, "touch on Android", func() bool { return g.Devices()[0].HandBackAfter == 2*time.Minute })
	g.mu.Lock()
	g.devices["pixel"].lease.handBackAt = time.Now().Add(time.Second)
	g.mu.Unlock()
	start := time.Now()
	if err := g.Key("pixel", driver.KeyBack); err != nil {
		t.Fatal(err)
	}
	g.mu.Lock()
	reset := g.devices["pixel"].lease.handBackAt
	g.mu.Unlock()
	if reset.Before(start.Add(2 * time.Minute)) {
		t.Fatal("mirror input did not restart the wait")
	}
	mustStatus(t, launch(s, "", "Dinely"), StatusTookOver)
	expireTakeover(t, g)
	if g.Devices()[0].Status == DeviceInControl || g.Tasks()[0].State != TaskWorking {
		t.Fatal("idle takeover did not resume")
	}
	r := launch(s, "", "Dinely")
	mustStatus(t, r, StatusStale)
	checkIdleNotice(t, r)
	if dev.Current() != "home" {
		t.Fatal("an action targeting the old screen ran")
	}
	mustStatus(t, s.Observe(t.Context(), ObserveRequest{}), StatusSettled)
	mustStatus(t, launch(s, "", "Dinely"), StatusSettled)
	if err := g.TakeOver("pixel"); err != nil {
		t.Fatal(err)
	}
	if g.Devices()[0].HandBackAfter == 0 {
		t.Fatal("button did not start the wait")
	}
	g.SetAndroidHandBack(0)
	if g.Devices()[0].HandBackAfter != 0 {
		t.Fatal("disabling did not cancel the wait")
	}
	mustStatus(t, launch(s, "", "Dinely"), StatusTookOver)
}

// A new takeover invalidates the earlier answer, even with its ID.
// The new request still waits for the original idle timer.
func TestAndroidHandBackWithUncollectedAnswer(t *testing.T) {
	for _, expired := range []bool{false, true} {
		g, _ := newTestGateway(t, func(o *Options) {
			o.MaxBlock = 20 * time.Millisecond
			o.ApprovalTimeout = 200 * time.Millisecond
		})
		g.SetAndroidHandBack(time.Minute)
		s, _ := connect(t, g, "Lunch")
		req := HandoffRequest{Reason: "Sign in"}
		first := s.Handoff(t.Context(), req)
		mustStatus(t, first, StatusPending)
		if err := g.HandBack("pixel", "signed in"); err != nil {
			t.Fatal(err)
		}
		if expired {
			forgotten(t, g, first.ApprovalID)
		}
		if err := g.PersonTouched("pixel"); err != nil {
			t.Fatal(err)
		}
		req.ApprovalID = first.ApprovalID
		next := s.Handoff(t.Context(), req)
		mustStatus(t, next, StatusPending)
		if next.ApprovalID == "" || next.ApprovalID == first.ApprovalID || next.Note != "" {
			t.Fatalf("expected a fresh request, got %+v", next)
		}
		req.ApprovalID = next.ApprovalID
		expireTakeover(t, g)
		checkIdleNotice(t, s.Handoff(t.Context(), req))
		mustStatus(t, launch(s, "", "Dinely"), StatusSettled)
	}
}

func TestAndroidHandBackNeverAnswersHelp(t *testing.T) {
	for _, order := range []string{"help first", "after idle hand-back"} {
		t.Run(order, func(t *testing.T) {
			g, _ := newTestGateway(t, func(o *Options) { o.MaxBlock = 20 * time.Millisecond })
			g.SetAndroidHandBack(time.Minute)
			s, _ := connect(t, g, "Lunch")
			if order != "help first" {
				if err := g.TakeOver("pixel"); err != nil {
					t.Fatal(err)
				}
				expireTakeover(t, g)
			}
			req := HandoffRequest{Reason: "Please sign in"}
			first := s.Handoff(context.Background(), req)
			mustStatus(t, first, StatusPending)
			if err := g.PersonTouched("pixel"); err != nil {
				t.Fatal(err)
			}
			g.expireIdle()
			if g.Devices()[0].HandBackAfter != 0 || len(g.Needs()) != 1 {
				t.Fatal("a request for help must wait for manual hand-back")
			}
			if err := g.HandBack("pixel", "ready"); err != nil {
				t.Fatal(err)
			}
			req.ApprovalID = first.ApprovalID
			mustStatus(t, s.Handoff(context.Background(), req), StatusSettled)
		})
	}
}

func TestAndroidHandBackExclusions(t *testing.T) {
	t.Run("iPhone", func(t *testing.T) {
		g, _ := newTestGateway(t, func(o *Options) {
			o.Providers = []driver.Provider{demo.NewProvider(driver.IOS, demo.NewDevice("phone", "iPhone", driver.IOS))}
		})
		g.SetAndroidHandBack(time.Minute)
		connect(t, g, "Lunch")
		if err := g.TakeOver("phone"); err != nil {
			t.Fatal(err)
		}
		if d := g.Devices()[0]; d.Status != DeviceInControl || d.HandBackAfter != 0 {
			t.Fatal("iPhone takeover was not manual")
		}
	})
	t.Run("background", func(t *testing.T) {
		g := newExtraGateway(t, newExtraDev("pixel", "Pixel"))
		g.SetAndroidHandBack(time.Minute)
		if err := g.SetBackground("pixel", true); err != nil {
			t.Fatal(err)
		}
		connect(t, g, "Lunch")
		if err := g.TakeOver("pixel"); err != nil {
			t.Fatal(err)
		}
		if g.Devices()[0].HandBackAfter != 0 {
			t.Fatal("background takeover scheduled")
		}
	})
	t.Run("offline", func(t *testing.T) {
		g, dev := newTestGateway(t)
		g.SetAndroidHandBack(time.Minute)
		connect(t, g, "Lunch")
		if err := g.TakeOver("pixel"); err != nil {
			t.Fatal(err)
		}
		dev.SetOffline(true)
		waitUntil(t, "offline", func() bool { return g.Devices()[0].Status == DeviceOffline })
		if g.Devices()[0].HandBackAfter != 0 {
			t.Fatal("timer survived disconnect")
		}
	})
}

func checkIdleNotice(t *testing.T, r *Result) {
	t.Helper()
	for _, want := range []string{"automatically", "without input", "did not answer", "Observe"} {
		if !strings.Contains(r.Message, want) {
			t.Fatalf("missing %q in %q", want, r.Message)
		}
	}
}

func TestIdleHandBackWhileWaiting(t *testing.T) {
	for _, tc := range []string{"waiting", "collect later", "declined"} {
		t.Run(tc, func(t *testing.T) {
			g, _ := newTestGateway(t, func(o *Options) {
				if tc == "collect later" {
					o.MaxBlock = 20 * time.Millisecond
					o.ApprovalTimeout = 100 * time.Millisecond
				}
			})
			g.SetAndroidHandBack(time.Minute)
			s, _ := connect(t, g, "Lunch")
			if err := g.PersonTouched("pixel"); err != nil {
				t.Fatal(err)
			}
			mustStatus(t, launch(s, "", "Dinely"), StatusTookOver)
			req := HandoffRequest{Reason: "Wait for control"}
			done := make(chan *Result, 1)
			go func() { done <- s.Handoff(t.Context(), req) }()
			n := waitNeedKind(t, g, NeedHandoff)
			if tc == "declined" {
				if err := g.Decide(n.ID, Deny, "stay paused"); err != nil {
					t.Fatal(err)
				}
				mustStatus(t, <-done, StatusDenied)
				if d := g.Devices()[0]; d.HandBackAfter != 0 || d.Status != DeviceInControl {
					t.Fatal("decline did not keep manual control")
				}
				return
			}
			if tc == "collect later" {
				mustStatus(t, <-done, StatusPending)
			}
			expireTakeover(t, g)
			var r *Result
			if tc == "collect later" {
				forgotten(t, g, n.ID)
				req.ApprovalID = n.ID
				r = s.Handoff(t.Context(), req)
			} else {
				r = <-done
			}
			mustStatus(t, r, StatusSettled)
			checkIdleNotice(t, r)
			if len(g.Needs()) != 0 || g.Devices()[0].Status == DeviceInControl {
				t.Fatal("waiting handoff did not end")
			}
		})
	}
}

func TestIdleHandBackBetweenCalls(t *testing.T) {
	g, _ := newTestGateway(t)
	g.SetAndroidHandBack(time.Minute)
	s, _ := connect(t, g, "Lunch")
	if err := g.TakeOver("pixel"); err != nil {
		t.Fatal(err)
	}
	expireTakeover(t, g)
	checkIdleNotice(t, s.Observe(t.Context(), ObserveRequest{}))
	if r := s.Observe(t.Context(), ObserveRequest{}); strings.Contains(r.Message, idleReturnMessage) {
		t.Fatal("repeated notice")
	}
}

type watchedPhone struct {
	*demo.Device
	state atomic.Value
}

func (d *watchedPhone) PersonWatchState() driver.PersonWatchState {
	return d.state.Load().(driver.PersonWatchState)
}

func TestIdleHandBackRequiresContinuousTouchWatch(t *testing.T) {
	for _, tc := range []string{"absent", "interrupted", "restarted", "held", "sliding"} {
		t.Run(tc, func(t *testing.T) {
			g, dev := newTestGateway(t)
			g.SetAndroidHandBack(time.Minute)
			connect(t, g, "Lunch")
			w := &watchedPhone{Device: dev}
			state := driver.PersonWatchState{Since: time.Now().Add(-time.Hour)}
			if tc == "absent" {
				state.Since = time.Time{}
			}
			w.state.Store(state)
			g.mu.Lock()
			g.devices["pixel"].dev = w
			g.mu.Unlock()
			if err := g.TakeOver("pixel"); err != nil {
				t.Fatal(err)
			}
			switch tc {
			case "interrupted":
				state.Since = time.Time{}
			case "restarted":
				state.Since = time.Now()
			case "held":
				state.Touching = true
			case "sliding":
				state.LastInput = time.Now()
			}
			w.state.Store(state)
			if tc != "absent" {
				expireTakeover(t, g)
			}
			d := g.Devices()[0]
			if d.Status != DeviceInControl || (d.HandBackAfter != 0) != (tc == "held" || tc == "sliding") {
				t.Fatalf("status %v, hand-back delay %v", d.Status, d.HandBackAfter)
			}
		})
	}
}

func TestIdleHandBackScreenAndMirror(t *testing.T) {
	for _, tc := range []string{"locked", "screen off", "mirror held"} {
		t.Run(tc, func(t *testing.T) {
			g, dev := newTestGateway(t)
			g.SetAndroidHandBack(time.Minute)
			connect(t, g, "Lunch")
			if err := g.Touch("pixel", driver.TouchDown, screen.Point{}); err != nil {
				t.Fatal(err)
			}
			if tc == "mirror held" {
				expireTakeover(t, g)
				if g.Devices()[0].Status != DeviceInControl {
					t.Fatal("returned with a finger down")
				}
			}
			if err := g.Touch("pixel", driver.TouchUp, screen.Point{}); err != nil {
				t.Fatal(err)
			}
			switch tc {
			case "locked":
				dev.SetLocked(true)
			case "screen off":
				dev.SetScreen(false)
			}
			// Check even if the periodic poll has not run yet.
			g.mu.Lock()
			l := g.devices["pixel"].lease
			l.handBackAt = time.Now().Add(-time.Second)
			g.mu.Unlock()
			g.expireIdle()
			g.mu.Lock()
			defer g.mu.Unlock()
			if l.dev.person != (tc != "mirror held") || !l.handBackAt.IsZero() {
				t.Fatalf("person %v, deadline %v", l.dev.person, l.handBackAt)
			}
		})
	}
}
