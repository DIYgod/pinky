package gateway

import (
	"context"
	"testing"
	"time"

	"github.com/DIYgod/pinky/internal/approval"
	"github.com/DIYgod/pinky/internal/demo"
	"github.com/DIYgod/pinky/internal/driver"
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

// Regression for #461. The answer to an earlier request is Decided,
// not Open. It must neither block a new hand-back nor lose its note.
func TestAndroidHandBackWithUncollectedAnswer(t *testing.T) {
	g, _ := newTestGateway(t, func(o *Options) {
		o.MaxBlock = 20 * time.Millisecond
		o.IdleTimeout = 2 * time.Second // the idle loop checks every 100 ms
	})
	g.SetAndroidHandBack(50 * time.Millisecond)
	s, _ := connect(t, g, "Lunch")
	ctx := context.Background()
	req := HandoffRequest{Reason: "Sign in"}
	first := s.Handoff(ctx, req)
	mustStatus(t, first, StatusPending)
	if err := g.HandBack("pixel", "signed in"); err != nil {
		t.Fatal(err)
	}
	if err := g.PersonTouched("pixel"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "idle hand-back with a decided card", func() bool {
		return g.Devices()[0].Status != DeviceInControl
	})
	info, err := g.approvals.Get(first.ApprovalID)
	if err != nil || info.State != approval.Decided || g.Devices()[0].Status == DeviceInControl {
		t.Fatalf("after hand-back: answer %s, err %v, device %s", info.State, err, g.Devices()[0].Status)
	}
	req.ApprovalID = first.ApprovalID
	r := s.Handoff(ctx, req)
	mustStatus(t, r, StatusSettled)
	if r.Note != "signed in" {
		t.Fatalf("lost answer: %q", r.Note)
	}
	mustStatus(t, launch(s, "", "Dinely"), StatusSettled)
}

func TestAndroidHandBackNeverAnswersHelp(t *testing.T) {
	for _, order := range []string{"help first", "takeover first", "after idle hand-back"} {
		t.Run(order, func(t *testing.T) {
			g, _ := newTestGateway(t, func(o *Options) { o.MaxBlock = 20 * time.Millisecond })
			g.SetAndroidHandBack(time.Minute)
			s, _ := connect(t, g, "Lunch")
			if order != "help first" {
				if err := g.TakeOver("pixel"); err != nil {
					t.Fatal(err)
				}
				if order == "after idle hand-back" {
					expireTakeover(t, g)
				}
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
