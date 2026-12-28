package ui

import (
	"slices"
	"testing"
	"time"

	mg "github.com/egoist/mygo/ui"

	"github.com/DIYgod/pinky/cmd/pinky/locales"
	"github.com/DIYgod/pinky/ui/fakeapi"
)

// TestNoPasscodeUnlockWindow: a phone marked as having no lock screen
// passcode turns on Unlock without asking directly from Settings › Phones,
// with no saved PIN and no confirmation; unlocking it from this computer
// needs no PIN either.
func TestNoPasscodeUnlockWindow(t *testing.T) {
	clockAt(t, wallTime(2026, 11, 26, 14, 30))
	ta := newTestApp(t, fakeapi.Locked)
	ta.settings.UnlockFromComputer = true
	ta.waitFor(t, "the phone and keychain", func() bool { return ta.pin.ready && ta.device(uwPhone) != nil })
	ta.page, ta.set.sec = pageSettings, secPhones
	tt := mg.NewTester(ta.view, 1280, 820)
	tt.Frame()
	if sw := uwSwitch(t, tt); !sw.Disabled {
		t.Fatalf("unlock without asking is enabled without a PIN and without the mark: %+v", sw)
	}
	if err := tt.Click(locales.UnlockNoPasscode()); err != nil {
		t.Fatal(err)
	}
	ta.waitFor(t, "the no-passcode mark", func() bool { return ta.api.NoPasscode(uwPhone) && ta.noPasscode(uwPhone) })
	if !ta.lockOpen(uwPhone) || !ta.unlockReady(uwPhone) {
		t.Fatalf("no-passcode phone: lockOpen %v, unlockReady %v", ta.lockOpen(uwPhone), ta.unlockReady(uwPhone))
	}
	tt.Frame()
	if sw := uwSwitch(t, tt); sw.Disabled {
		t.Fatalf("unlock without asking is still disabled: %+v", sw)
	}
	confirmed := false
	ta.api.SetUnlockWindowConfirm(func(string, time.Duration) error {
		confirmed = true
		return nil
	})
	if err := tt.Click(locales.UnlockWindowTitle()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(locales.UnlockWindowFor(4)); err != nil {
		t.Fatal(err)
	}
	ta.windowSettled(t, "the window to open", true)
	if confirmed {
		t.Error("asked the person to confirm the no-passcode unlock window")
	}
	if got := ta.api.UnlockWindowsOpened(); !slices.Equal(got, []time.Duration{4 * time.Hour}) {
		t.Fatalf("opened %v, want 4h", got)
	}
}

// TestUnlockWindowOpenLock: a phone whose lock screen asks for nothing
// has Unlock without asking enabled without a saved PIN, as a phone marked
// no-passcode does.
func TestUnlockWindowOpenLock(t *testing.T) {
	clockAt(t, wallTime(2026, 11, 26, 14, 30))
	ta := newTestApp(t, fakeapi.Locked)
	ta.settings.UnlockFromComputer = true
	ta.waitFor(t, "the phone", func() bool { return ta.device(uwPhone) != nil })
	ta.devices[0].LockOpen = true
	d := ta.devices[0]
	if why := ta.windowBlocked(d); why != "" {
		t.Fatalf("windowBlocked for an open lock screen: %q", why)
	}
	if !ta.unlockReady(uwPhone) {
		t.Error("unlockReady is false for an open lock screen")
	}
}
