package ui

import (
	"testing"

	mg "github.com/egoist/mygo/ui"

	"github.com/DIYgod/pinky/cmd/pinky/locales"
	"github.com/DIYgod/pinky/internal/driver"
	"github.com/DIYgod/pinky/ui/fakeapi"
)

// TestNoPasscode: marking a phone as having no lock screen passcode turns
// off Unlock without asking's switch in Settings › Phones (it unlocks by a
// swipe-up automatically) and lets Unlock from this computer work without
// a saved PIN.
func TestNoPasscode(t *testing.T) {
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
	ta.waitFor(t, "the no-passcode mark", func() bool { return ta.device(uwPhone).NoPasscode })
	if !ta.lockOpen(uwPhone) || !ta.unlockReady(uwPhone) {
		t.Fatalf("no-passcode phone: lockOpen %v, unlockReady %v", ta.lockOpen(uwPhone), ta.unlockReady(uwPhone))
	}
	tt.Frame()
	if hasText(tt, locales.UnlockWindowTitle()) {
		t.Errorf("Unlock without asking is still offered for a phone without a passcode: %q", tt.Texts())
	}
	if len(ta.api.UnlockWindowsOpened()) != 0 {
		t.Errorf("unlock windows opened: %v", ta.api.UnlockWindowsOpened())
	}
}

func TestNoPasscodeHiddenOnIOS(t *testing.T) {
	ta := newWindowApp(t)
	ta.settings.UnlockFromComputer = true
	d := *ta.device(uwPhone)
	d.Info.Platform = driver.IOS
	tt := mg.NewTester(func(c *mg.Context) { ta.noPasscodeRow(c, d) }, 600, 240)
	tt.Frame()
	if hasText(tt, locales.UnlockNoPasscode()) {
		t.Error("no-passcode switch shown on iOS")
	}
}

// TestUnlockWindowHiddenForOpenLock: a phone whose lock screen asks for
// nothing also leaves out the Unlock without asking switch, in Settings ›
// Phones and in the ⋯ menu, because it unlocks by a swipe-up by itself.
func TestUnlockWindowHiddenForOpenLock(t *testing.T) {
	clockAt(t, wallTime(2026, 11, 26, 14, 30))
	ta := newTestApp(t, fakeapi.Locked)
	ta.settings.UnlockFromComputer = true
	ta.waitFor(t, "the phone", func() bool { return ta.device(uwPhone) != nil })
	ta.devices[0].LockOpen = true
	d := ta.devices[0]
	for name, card := range map[string]func(c *mg.Context){
		"settings": func(c *mg.Context) { ta.windowSettingsRow(c, d) },
		"menu":     func(c *mg.Context) { ta.windowMenuRow(c, d) },
	} {
		tt := mg.NewTester(card, 600, 240)
		tt.Frame()
		if hasText(tt, locales.UnlockWindowTitle()) {
			t.Errorf("%s shows Unlock without asking for an open lock screen: %q", name, tt.Texts())
		}
	}
	if !ta.unlockReady(uwPhone) {
		t.Error("unlockReady is false for an open lock screen")
	}
}
