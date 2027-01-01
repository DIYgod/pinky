package ui

import (
	"errors"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	mg "github.com/egoist/mygo/ui"

	"github.com/DIYgod/pinky/cmd/pinky/locales"
	"github.com/DIYgod/pinky/internal/driver"
	"github.com/DIYgod/pinky/internal/update"
	"github.com/DIYgod/pinky/ui/fakeapi"
)

var (
	samsungOptimized = driver.CompanionBattery{Limits: driver.BatteryOptimized, Freezes: true}
	samsungExempt    = driver.CompanionBattery{Limits: driver.BatteryExempt, Freezes: true}
)

// batteryApp is the Pixel with the app ready and battery setting b, and its
// page once the client knows both.
func batteryApp(t *testing.T, b driver.CompanionBattery) (*updateTest, *mg.Tester) {
	t.Helper()
	ut := newUpdateTest(t, fakeapi.Companion)
	ut.api.SetCompanion("pixel-9", driver.CompanionReady)
	ut.api.SetCompanionBattery("pixel-9", b)
	return ut, batteryPage(t, ut)
}

func batteryPage(t *testing.T, ut *updateTest) *mg.Tester {
	t.Helper()
	ut.sync()
	tt := mg.NewTester(ut.view, 1280, 1000)
	ut.frameUntil(t, tt, "the companion state", func() bool { return ut.comp.state["pixel-9"] == driver.CompanionReady })
	return tt
}

// readBattery has the client ask for the setting again now.
func readBattery(ut *updateTest) { ut.comp.battery.at["pixel-9"] = time.Time{} }

func TestBatteryCardOnlyWhereItHurts(t *testing.T) {
	for _, c := range []struct {
		name string
		b    driver.CompanionBattery
		want bool
	}{
		{"Samsung, optimized", samsungOptimized, true},
		{"Samsung, exempt", samsungExempt, false},
		{"Samsung, unknown", driver.CompanionBattery{Freezes: true}, false},
		{"another maker, optimized", driver.CompanionBattery{Limits: driver.BatteryOptimized}, false},
		{"nothing known", driver.CompanionBattery{}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			ut, tt := batteryApp(t, c.b)
			ut.frameUntil(t, tt, "the setting", func() bool { return !ut.comp.battery.at["pixel-9"].IsZero() })
			if got := hasText(tt, locales.CompanionBatteryTitle()); got != c.want {
				t.Errorf("the card shows: %v, want %v: %q", got, c.want, tt.Texts())
			}
		})
	}
}

// TestBatteryCardWaitsForTheApp: while the app is not installed or needs an
// update, its own card is the one to show.
func TestBatteryCardWaitsForTheApp(t *testing.T) {
	ut, tt := batteryApp(t, samsungOptimized)
	ut.frameUntil(t, tt, "the card", func() bool { return hasText(tt, locales.CompanionBatteryTitle()) })
	for _, cs := range []driver.CompanionState{driver.CompanionMissing, driver.CompanionOff, ""} {
		ut.comp.state["pixel-9"] = cs
		tt.Frame()
		if hasText(tt, locales.CompanionBatteryTitle()) {
			t.Errorf("the card shows while the app is %q", cs)
		}
	}
}

// TestBatteryCardPutAwayStaysAway: also at the next connect and the next
// start, until the person removes the phone.
func TestBatteryCardPutAwayStaysAway(t *testing.T) {
	ut, tt := batteryApp(t, samsungOptimized)
	ut.frameUntil(t, tt, "the card", func() bool { return hasText(tt, locales.CompanionBatteryTitle()) })
	if err := tt.Click(locales.CompanionBatteryDismiss()); err != nil {
		t.Fatal(err)
	}
	gone := func(when string) {
		t.Helper()
		for range 5 {
			tt.Frame()
			ut.sync()
		}
		if hasText(tt, locales.CompanionBatteryTitle()) {
			t.Errorf("%s: the card is back", when)
		}
	}
	gone("put away")
	ut.api.Unplug("pixel-9")
	ut.frameUntil(t, tt, "offline", func() bool { return ut.device("pixel-9").Info.State == driver.StateOffline })
	ut.api.Reconnect("pixel-9")
	ut.frameUntil(t, tt, "online", func() bool { return ut.device("pixel-9").Info.State == driver.StateOnline })
	gone("connected again")

	path := ut.u.StatePath
	if !update.LoadState(path).BatteryHintSeen["pixel-9"] {
		t.Fatal("update.json does not remember it")
	}
	ut2 := newUpdateTest(t, fakeapi.Companion)
	ut2.u.StatePath = path
	ut2.api.SetCompanion("pixel-9", driver.CompanionReady)
	ut2.api.SetCompanionBattery("pixel-9", samsungOptimized)
	ut, tt = ut2, batteryPage(t, ut2)
	gone("started again")

	ut.forgetBattery("pixel-9")
	if update.LoadState(path).BatteryHintSeen["pixel-9"] {
		t.Error("a removed phone is still remembered")
	}
	ut.frameUntil(t, tt, "the card of the phone added again", func() bool { return hasText(tt, locales.CompanionBatteryTitle()) })
}

// TestBatteryAsk: the button opens the question on the phone, the card says
// what to do there, and it goes once the phone says the app is exempt.
func TestBatteryAsk(t *testing.T) {
	ut, tt := batteryApp(t, samsungOptimized)
	ut.frameUntil(t, tt, "the card", func() bool { return hasText(tt, locales.CompanionBatteryTitle()) })
	mustHave(t, tt, locales.CompanionBatteryBody(), locales.CompanionBatteryWhere())
	if hasText(tt, locales.CompanionBatteryAsked()) || ut.api.BatteryAsks("pixel-9") != 0 {
		t.Fatal("the question opened by itself")
	}
	if err := tt.Click(locales.CompanionBatteryOpen()); err != nil {
		t.Fatal(err)
	}
	ut.frameUntil(t, tt, "what to do on the phone", func() bool { return hasText(tt, locales.CompanionBatteryAsked()) })
	if n := ut.api.BatteryAsks("pixel-9"); n != 1 {
		t.Errorf("the question opened %d times", n)
	}
	ut.api.SetCompanionBattery("pixel-9", samsungExempt)
	readBattery(ut)
	ut.frameUntil(t, tt, "the card gone", func() bool { return !hasText(tt, locales.CompanionBatteryTitle()) })
}

// TestBatteryAskOpensAppInfo: where the phone opened App info instead of the
// question, the card and the checkup speak of its battery setting, not of
// Allow.
func TestBatteryAskOpensAppInfo(t *testing.T) {
	ut, tt := batteryApp(t, samsungOptimized)
	ut.api.SetNoBatteryQuestion("pixel-9")
	ut.frameUntil(t, tt, "the card", func() bool { return hasText(tt, locales.CompanionBatteryTitle()) })
	if err := tt.Click(locales.CompanionBatteryOpen()); err != nil {
		t.Fatal(err)
	}
	ut.frameUntil(t, tt, "what to do in App info", func() bool { return hasText(tt, locales.CompanionBatteryAskedInfo()) })
	ut.openCheckup(*ut.device("pixel-9"))
	ut.frameUntil(t, tt, "the checkup", func() bool { return hasText(tt, locales.CheckCompanionBatteryTitle()) })
	mustHave(t, tt, locales.CompanionBatteryAskedInfo())
	if hasText(tt, locales.CompanionBatteryAsked()) {
		t.Errorf("it speaks of Allow: %q", tt.Texts())
	}
}

// TestBatteryCardOutlastsAFailedRead: while the person answers on the phone, a
// read that fails leaves the card, which says what to tap. Otherwise the
// setting is unknown then, and the card goes.
func TestBatteryCardOutlastsAFailedRead(t *testing.T) {
	ut, tt := batteryApp(t, samsungOptimized)
	ut.frameUntil(t, tt, "the card", func() bool { return hasText(tt, locales.CompanionBatteryTitle()) })
	if err := tt.Click(locales.CompanionBatteryOpen()); err != nil {
		t.Fatal(err)
	}
	ut.frameUntil(t, tt, "what to do on the phone", func() bool { return hasText(tt, locales.CompanionBatteryAsked()) })
	ut.api.SetBatteryError("pixel-9", errors.New("closed"))
	failedRead := func() {
		t.Helper()
		ut.waitFor(t, "no read under way", func() bool { return !ut.comp.battery.loading["pixel-9"] })
		readBattery(ut)
		ut.frameUntil(t, tt, "the failed read", func() bool { return !ut.comp.battery.at["pixel-9"].IsZero() })
	}
	failedRead()
	mustHave(t, tt, locales.CompanionBatteryTitle(), locales.CompanionBatteryAsked())

	ut.comp.battery.asked["pixel-9"] = time.Now().Add(-batteryWait)
	failedRead()
	if hasText(tt, locales.CompanionBatteryTitle()) {
		t.Error("the card shows with the setting unknown")
	}
}

// TestBatteryCheckup: the checkup's item, which a card put away does not
// hide, and which passes once the person allowed it.
func TestBatteryCheckup(t *testing.T) {
	ut, tt := batteryApp(t, samsungOptimized)
	ut.putAwayBattery("pixel-9")
	done := func() bool { r := ut.checkupOf("pixel-9"); return r != nil && r.have && !r.running }
	ut.openCheckup(*ut.device("pixel-9"))
	ut.frameUntil(t, tt, "the checkup", done)
	mustHave(t, tt, locales.CheckCompanionBatteryTitle(), locales.CompanionBatteryBody(), locales.CompanionBatteryWhere(), locales.CheckupAllGood())
	if err := tt.Click(locales.CompanionBatteryOpen()); err != nil {
		t.Fatal(err)
	}
	ut.frameUntil(t, tt, "what to do on the phone", func() bool { return hasText(tt, locales.CompanionBatteryAsked()) })
	ut.api.SetCompanionBattery("pixel-9", samsungExempt)
	readBattery(ut)
	ut.frameUntil(t, tt, "the item passes", func() bool { return hasText(tt, locales.CheckCompanionBatteryPass()) })

	ut.api.SetCompanionBattery("pixel-9", driver.CompanionBattery{Freezes: true})
	ut.runCheckup(*ut.device("pixel-9"))
	ut.frameUntil(t, tt, "the unknown setting", func() bool { return hasText(tt, locales.CheckCompanionBatteryUnknown()) })
	if _, ok := tt.Find(locales.CompanionBatteryOpen()); ok {
		t.Error("an unknown setting asks for something")
	}
}

// TestBatteryTextsFit draws the card and the checkup's item in each
// language: every text lies inside the right panel or the window. With
// PINKY_SCREENSHOTS it writes them there too.
func TestBatteryTextsFit(t *testing.T) {
	dir := os.Getenv("PINKY_SCREENSHOTS")
	for _, lang := range testLanguages() {
		t.Run(lang, func(t *testing.T) {
			inLanguage(t, lang)
			ut, tt := batteryApp(t, samsungOptimized)
			tt.SetScale(2)
			inLanguage(t, lang, tt)
			ut.frameUntil(t, tt, "the card", func() bool { return hasText(tt, locales.CompanionBatteryTitle()) })
			ut.comp.battery.asked["pixel-9"] = time.Now()
			tt.Frame()
			fits := func(left float32, texts ...string) {
				t.Helper()
				for _, s := range texts {
					r, ok := tt.Find(s)
					if !ok {
						t.Errorf("no %q in %q", s, tt.Texts())
					} else if r.X < left || r.X+r.W > 1280 || r.Y < 0 || r.Y+r.H > 1000 {
						t.Errorf("%q does not fit: %+v", s, r)
					}
				}
			}
			shoot := func(name string) {
				if dir == "" {
					return
				}
				f, err := os.Create(filepath.Join(dir, name+"-"+langShort(lang)+".png"))
				if err != nil {
					t.Fatal(err)
				}
				defer f.Close()
				if err := png.Encode(f, tt.Image()); err != nil {
					t.Fatal(err)
				}
			}
			last := pathParts(locales.CompanionBatteryPath())
			fits(1280-rightPanelWidth, locales.CompanionBatteryTitle(), locales.CompanionBatteryBody(), locales.CompanionBatteryAsked(),
				locales.CompanionBatteryOpen(), locales.CompanionBatteryDismiss(), locales.CompanionBatteryWhere(), last[len(last)-1])
			shoot("battery-card")
			ut.comp.battery.screen["pixel-9"] = driver.BatteryAppInfo
			tt.Frame()
			fits(1280-rightPanelWidth, locales.CompanionBatteryAskedInfo(), last[len(last)-1])
			shoot("battery-card-appinfo")
			ut.comp.battery.screen["pixel-9"] = driver.BatteryQuestion
			ut.openCheckup(*ut.device("pixel-9"))
			ut.frameUntil(t, tt, "the checkup", func() bool { r := ut.checkupOf("pixel-9"); return r != nil && r.have && !r.running })
			fits(0, locales.CheckCompanionBatteryTitle(), locales.CompanionBatteryBody(), locales.CompanionBatteryOpen())
			shoot("battery-checkup")
		})
	}
}
