package gateway

import (
	"testing"
	"time"

	"github.com/DIYgod/pinky/internal/driver"
)

// TestNoPasscodeUnlockWindow: a phone marked as having no lock screen
// passcode opens an unlock window without a PIN source (no confirmation),
// and changing the mark ends an open window.
func TestNoPasscodeUnlockWindow(t *testing.T) {
	g, _ := windowGateway(t, fakePIN, func(o *Options) { o.UnlockWindowPIN = nil })
	if err := g.SetNoPasscode("pixel", true); err != nil {
		t.Fatal(err)
	}
	if err := g.OpenUnlockWindow("pixel", time.Hour); err != nil {
		t.Fatalf("unlock window without a PIN source: %v", err)
	}
	if until := g.Devices()[0].UnlockUntil; until.IsZero() {
		t.Error("no unlock window is open")
	}
	if err := g.SetNoPasscode("pixel", false); err != nil {
		t.Fatal(err)
	}
	if until := g.Devices()[0].UnlockUntil; !until.IsZero() {
		t.Errorf("the unlock window stayed open after the mark changed: %v", until)
	}
}

// TestOpenUnlockWindowForOpenLock: a phone whose lock screen asks for
// nothing (LockOpen) opens an unlock window without a saved PIN or a
// confirmation, as a phone marked no-passcode does.
func TestOpenUnlockWindowForOpenLock(t *testing.T) {
	g, _ := swipeGateway(t, func(o *Options) { o.UnlockWindowPIN = nil })
	waitUntil(t, "the phone", func() bool {
		d := g.Devices()
		return len(d) == 1 && d[0].LockOpen
	})
	if err := g.OpenUnlockWindow("pixel", time.Hour); err != nil {
		t.Fatalf("unlock window for an open lock screen: %v", err)
	}
	if until := g.Devices()[0].UnlockUntil; until.IsZero() {
		t.Error("no unlock window is open")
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
	if !g2.NoPasscode("pixel") {
		t.Error("the no-passcode mark did not persist")
	}
}
