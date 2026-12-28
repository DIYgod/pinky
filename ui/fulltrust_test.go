package ui

import (
	"testing"

	mg "github.com/egoist/mygo/ui"

	"github.com/DIYgod/pinky/cmd/pinky/locales"
	"github.com/DIYgod/pinky/ui/fakeapi"
)

// Full trust starts off, persists through OnSettings, reaches the gateway,
// disables the overridden protections without losing them, and restores
// them when turned off.
func TestFullTrustSettingsUI(t *testing.T) {
	if DefaultSettings().FullTrust {
		t.Fatal("Full trust is on by default")
	}
	ta := newTestApp(t, fakeapi.OnePhone)
	var reported []Settings
	ta.opt.OnSettings = func(_, s Settings) { reported = append(reported, s) }
	blocked := len(ta.settings.BlockedApps)
	ta.page, ta.set.sec = pageSettings, secSafety
	tt := mg.NewTester(ta.view, 1280, 2400)
	tt.Frame()
	if !hasText(tt, locales.SettingsSafetyFullTrust()) || hasText(tt, locales.SettingsSafetyFullTrustActive()) {
		t.Fatalf("Full trust switch/note at start: %q", tt.Texts())
	}

	if err := tt.Click(locales.SettingsSafetyFullTrust()); err != nil {
		t.Fatal(err)
	}
	if !ta.settings.FullTrust || len(reported) == 0 || !reported[len(reported)-1].FullTrust {
		t.Fatalf("switch did not turn on or report: %+v", ta.settings)
	}
	ta.waitFor(t, "Full trust on the gateway", func() bool { return ta.api.FullTrust() })
	tt.Frame()
	if !hasText(tt, locales.SettingsSafetyFullTrustActive()) {
		t.Fatalf("no overridden notice while Full trust is on: %q", tt.Texts())
	}

	// Overridden controls take no click and the saved choices stay.
	_ = tt.Click(locales.SettingsSafetyReadOnly())
	_ = tt.Click(locales.SettingsSafetyPresetEvery())
	_ = tt.Click(locales.SettingsSafetyHideCodes())
	_ = tt.Click(locales.SettingsSafetyUnblockApp("Northbank"))
	if ta.settings.ReadOnly || ta.settings.Preset != 2 || !ta.settings.HideCodes || len(ta.settings.BlockedApps) != blocked {
		t.Fatalf("overridden controls changed settings: %+v", ta.settings)
	}

	for _, lang := range testLanguages() {
		inLanguage(t, lang)
		tt.SetLocale(lang)
		tt.Frame()
		if !hasText(tt, locales.SettingsSafetyFullTrust()) || !hasText(tt, locales.SettingsSafetyFullTrustActive()) {
			t.Errorf("%s: Full trust words missing: %q", lang, tt.Texts())
		}
	}
	inLanguage(t, "en")
	tt.SetLocale("en")
	tt.Frame()

	if err := tt.Click(locales.SettingsSafetyFullTrust()); err != nil {
		t.Fatal(err)
	}
	if ta.settings.FullTrust || reported[len(reported)-1].FullTrust {
		t.Fatalf("switch did not turn off: %+v", ta.settings)
	}
	ta.waitFor(t, "Full trust off on the gateway", func() bool { return !ta.api.FullTrust() })
	tt.Frame()
	if hasText(tt, locales.SettingsSafetyFullTrustActive()) {
		t.Fatal("overridden notice stayed after Full trust turned off")
	}
	// The controls work and the saved choices are intact.
	if err := tt.Click(locales.SettingsSafetyReadOnly()); err != nil {
		t.Fatal(err)
	}
	if !ta.settings.ReadOnly || !reported[len(reported)-1].ReadOnly {
		t.Fatal("read-only did not work again after Full trust turned off")
	}
	ta.waitFor(t, "read-only on the gateway", func() bool { return ta.api.ReadOnly("") })
	if ta.settings.Preset != 2 || !ta.settings.HideCodes || len(ta.settings.BlockedApps) != blocked {
		t.Fatalf("saved protections changed: %+v", ta.settings)
	}
}
