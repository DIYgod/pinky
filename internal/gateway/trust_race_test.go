package gateway

import (
	"context"
	"testing"
	"time"

	"github.com/DIYgod/pinky/internal/approval"
	"github.com/DIYgod/pinky/internal/demo"
	"github.com/DIYgod/pinky/internal/driver"
	"github.com/DIYgod/pinky/internal/screen"
)

// Turn Full trust off after Wait consumed the decision but before the
// screen re-check completes. Even a second opt-in cannot revive the call.
func TestFullTrustRevokedDuringRecheck(t *testing.T) {
	for _, again := range []bool{false, true} {
		g, dev := newHookGateway(t)
		s, _ := connect(t, g, "Lunch")
		place := ref(t, toCart(t, s), "Place order · $12.80")
		done := make(chan *Result, 1)
		go func() { done <- tap(s, place) }()
		waitNeedKind(t, g, NeedApproval)
		block, entered, release := blockOnce()
		dev.setObserve(func(*screen.Screen) { block() })
		g.SetFullTrust(true)
		select {
		case <-entered:
		case <-time.After(3 * time.Second):
			release()
			t.Fatal("no screen re-check")
		}
		g.SetFullTrust(false)
		if again {
			g.SetFullTrust(true)
		}
		release()
		r := <-done
		if r.Status != StatusDenied || dev.Current() != "cart" {
			t.Errorf("on again %v: status %v, screen %s", again, r.Status, dev.Current())
		}
	}
}

// Hold the gateway lock just as takeOver does while the center expires
// the card. The input predates DecidedAt but came after the timer was set.
func TestAutoHandoffInputDuringExpiry(t *testing.T) {
	g, _ := newTestGateway(t, func(o *Options) {
		o.AutoTimeouts = AutoTimeouts{AutoHandback: true, HandoffAfter: 100 * time.Millisecond}
	})
	s, _ := connect(t, g, "Lunch")
	done := make(chan *Result, 1)
	go func() { done <- s.Handoff(context.Background(), HandoffRequest{Reason: "Sign in"}) }()
	n := waitNeedKind(t, g, NeedHandoff)
	func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		d := g.devices["pixel"]
		g.inputLocked(d)
		d.person, d.personInput = true, true
		g.resetAutoHandbackLocked(d)
		waitUntil(t, "timeout during takeover", func() bool {
			info, _ := g.approvals.Get(n.ID)
			return info.State == approval.Decided
		})
	}()
	r := <-done
	if !autoDevicePerson(g, "pixel") || r.Status != StatusTookOver {
		t.Fatalf("new input lost: person %v, status %s", autoDevicePerson(g, "pixel"), r.Status)
	}
}

func TestAutoTakeoverBeforeAppWrite(t *testing.T) {
	x := newExtraDev("pixel", "Pixel 9")
	g := newExtraGateway(t, x, func(o *Options) {
		o.AutoTimeouts = AutoTimeouts{ApprovalAutoTimeout: true, ApprovalAutoTimeoutAfter: 100 * time.Millisecond}
	})
	s, _ := connect(t, g, "Clean up")
	done := make(chan *Result, 1)
	go func() { done <- s.App(context.Background(), AppRequest{Action: "uninstall", App: "dinely"}) }()
	n := waitNeedKind(t, g, NeedApproval)
	d, _ := g.device("pixel")
	func() {
		d.act.Lock()
		defer d.act.Unlock()
		waitUntil(t, "approval consumed", func() bool {
			info, _ := g.approvals.Get(n.ID)
			return info.State == approval.Used
		})
		if err := g.TakeOver("pixel"); err != nil {
			t.Fatal(err)
		}
	}()
	r := <-done
	if !installed(t, x, demo.Dinely) || r.Status != StatusTookOver {
		t.Fatalf("uninstall after takeover: %s", r.Status)
	}
}

type takeoverFiles struct {
	*extraDev
	g *Gateway
}

func (f takeoverFiles) ListFiles(ctx context.Context) ([]driver.FileInfo, error) {
	if err := f.g.TakeOver("pixel"); err != nil {
		return nil, err
	}
	return f.extraDev.ListFiles(ctx)
}

func TestFullTrustTakeoverDuringFilePreparation(t *testing.T) {
	x := newExtraDev("pixel", "Pixel 9")
	g := newExtraGateway(t, x)
	s, _ := connect(t, g, "Copy")
	g.SetFullTrust(true)
	putFile(t, g, "sample.txt", "test")
	l, res := s.acquire("pixel")
	if res != nil {
		t.Fatal(res)
	}
	defer s.done(l)
	r := g.pushFiles(context.Background(), l, FilesRequest{Action: "push"}, takeoverFiles{x, g}, g.FilesDir("pixel"), nil, "", time.Now())
	if x.pushes != 0 || r.Status != StatusTookOver {
		t.Fatalf("pushes %d, status %s", x.pushes, r.Status)
	}
}

// The approval timer already decided Deny, but its callback has not
// acquired g.mu yet. An idle timer arriving then must not hand back.
func TestAutoIdleRespectsHandoffDecision(t *testing.T) {
	g, _ := newTestGateway(t, func(o *Options) {
		o.AutoTimeouts = AutoTimeouts{AutoHandback: true, HandoffAfter: 100 * time.Millisecond, HandoffAction: TimeoutDeny}
	})
	s, _ := connect(t, g, "Lunch")
	if err := g.TakeOver("pixel"); err != nil {
		t.Fatal(err)
	}
	done := make(chan *Result, 1)
	go func() { done <- s.Handoff(context.Background(), HandoffRequest{Reason: "Sign in"}) }()
	n := waitNeedKind(t, g, NeedHandoff)
	func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		waitUntil(t, "handoff timer decision", func() bool {
			info, _ := g.approvals.Get(n.ID)
			return info.State == approval.Decided
		})
		d := g.devices["pixel"]
		g.handBackLocked(d, autoHandbackNote, true)
		if !d.person {
			t.Fatal("idle hand-back overrode a handoff timeout refusal")
		}
	}()
	mustStatus(t, <-done, StatusDenied)
}
