package gateway

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DIYgod/pinky/internal/driver"
)

func TestNoPasscodeEndsWindow(t *testing.T) {
	var g *Gateway
	confirm := func() error { return nil }
	g, _ = windowGateway(t, fakePIN, func(o *Options) {
		o.UnlockWindowPIN = func(context.Context, string, time.Duration) (string, error) {
			return fakePIN, confirm()
		}
	})
	if err := g.OpenUnlockWindow("pixel", time.Hour); err != nil {
		t.Fatal(err)
	}
	if err := g.SetNoPasscode("pixel", true); err != nil || !unlockUntil(g).IsZero() {
		t.Fatalf("after marking: %v, window ends %v", err, unlockUntil(g))
	}
	if err := g.SetNoPasscode("pixel", false); err != nil {
		t.Fatal(err)
	}
	confirm = func() error { return g.SetNoPasscode("pixel", true) }
	if err := g.OpenUnlockWindow("pixel", time.Hour); !errors.Is(err, ErrUnlockWindowEnded) || !unlockUntil(g).IsZero() {
		t.Fatalf("marked while confirming: %v, window ends %v", err, unlockUntil(g))
	}
}

func TestNoPasscodeRejectsIOS(t *testing.T) {
	g := &Gateway{devices: map[string]*device{"ios": {id: "ios", info: driver.Info{Platform: driver.IOS}}}}
	if err := g.SetNoPasscode("ios", true); !errors.Is(err, driver.ErrUnsupported) {
		t.Fatalf("marking an iPhone: %v", err)
	}
}

// TestNoPasscodeAutoUnlocks: a phone marked as having no lock screen
// passcode unlocks by swipe-up when an agent's step finds it locked, with
// no unlock window and no PIN.
func TestNoPasscodeAutoUnlocks(t *testing.T) {
	ctx := context.Background()
	g, x := swipeGateway(t)
	x.set(func(x *swipeDev) { x.unknown = true })
	if err := g.SetNoPasscode("pixel", true); err != nil {
		t.Fatal(err)
	}
	s, _ := connect(t, g, "Lunch")
	lockPhone(t, g, x.extraDev)
	mustStatus(t, s.Act(ctx, Call{}, Action{Tool: "launch", App: "Dinely"}), StatusSettled)
	if got := x.enteredPINs(); len(got) != 1 || got[0] != "" {
		t.Errorf("entered %q, want one empty swipe", got)
	}
	if gatewaySeesLocked(g, "pixel") {
		t.Error("the phone is still locked")
	}
}

// TestNoPasscodeUnlockFromComputer: with the mark on, Unlock from this
// computer needs no saved PIN and enters an empty PIN (the lock screen
// opens with a swipe); LockOpen shows the phone needs none.
func TestNoPasscodeUnlockFromComputer(t *testing.T) {
	x := newExtraDev("pixel", "Pixel 9")
	x.pin = ""
	g := newExtraGateway(t, x)
	waitUntil(t, "the phone", func() bool {
		d := g.Devices()
		return len(d) == 1 && d[0].Info.State == driver.StateOnline
	})
	x.SetLocked(true)
	waitUntil(t, "the lock poll", func() bool { return gatewaySeesLocked(g, "pixel") })
	if err := g.Unlock("pixel"); err != ErrNoUnlock {
		t.Fatalf("unlock before the mark: %v, want ErrNoUnlock", err)
	}
	if err := g.SetNoPasscode("pixel", true); err != nil {
		t.Fatal(err)
	}
	if err := g.Unlock("pixel"); err != nil {
		t.Fatalf("unlock with the mark: %v", err)
	}
	if gatewaySeesLocked(g, "pixel") {
		t.Error("the phone is still locked")
	}
	if got := x.enteredPINs(); len(got) != 1 || got[0] != "" {
		t.Errorf("entered %q, want one empty PIN", got)
	}
	if !g.Devices()[0].LockOpen {
		t.Error("LockOpen is false for a phone marked as having no passcode")
	}
}

// TestNoPasscodePersists: the mark is saved per phone and read back when
// Pinky starts again.
func TestNoPasscodePersists(t *testing.T) {
	dir := t.TempDir()
	x := newExtraDev("pixel", "Pixel 9")
	g := newExtraGateway(t, x, func(o *Options) { o.DataDir = dir })
	waitUntil(t, "the phone", func() bool {
		d := g.Devices()
		return len(d) == 1 && d[0].Info.State == driver.StateOnline
	})
	if err := g.SetNoPasscode("pixel", true); err != nil {
		t.Fatal(err)
	}
	g.Flush()
	g.Close()
	g2 := newExtraGateway(t, x, func(o *Options) { o.DataDir = dir })
	waitUntil(t, "the phone again", func() bool {
		d := g2.Devices()
		return len(d) == 1 && d[0].Info.State == driver.StateOnline
	})
	if !g2.Devices()[0].NoPasscode {
		t.Error("the no-passcode mark did not persist")
	}
}
