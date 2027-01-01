package ui

import (
	"context"
	"maps"
	"time"

	mg "github.com/egoist/mygo/ui"

	"github.com/DIYgod/pinky/cmd/pinky/locales"
	"github.com/DIYgod/pinky/internal/driver"
	"github.com/DIYgod/pinky/internal/gateway"
	"github.com/DIYgod/pinky/internal/update"
)

// A Samsung phone freezes Pinky on the phone seconds after its last use
// unless the person exempts it from battery optimization, and the next step
// then waits close to a minute (GitHub issue #489). The phone's page says so
// with a card, and the checkup with an item. Both open the phone's own
// question, which the person answers there: Pinky never changes the setting.
// The card shows only on phones whose maker is known to do this
// (driver.CompanionBattery.Freezes), and put away it stays away.

// batteryState is what the client knows of each phone's battery setting for
// Pinky on the phone.
type batteryState struct {
	got     map[string]driver.CompanionBattery
	at      map[string]time.Time
	loading map[string]bool
	asked   map[string]time.Time            // when the question was opened on the phone
	screen  map[string]driver.BatteryScreen // what opened then
	seen    map[string]bool                 // phones whose card the person put away; nil until read
}

const (
	// batteryWait is how long after the question was opened the client
	// looks for the answer, every batterySoon instead of companionEvery.
	batteryWait = 2 * time.Minute
	batterySoon = 3 * time.Second
)

func (s *batteryState) init() {
	if s.got == nil {
		s.got, s.at = map[string]driver.CompanionBattery{}, map[string]time.Time{}
		s.loading, s.asked = map[string]bool{}, map[string]time.Time{}
		s.screen = map[string]driver.BatteryScreen{}
	}
}

// batteryAsked reports whether the phone's question was opened just now.
func (a *app) batteryAsked(id string) bool {
	at, ok := a.comp.battery.asked[id]
	return ok && time.Since(at) < batteryWait
}

// batteryAskedText says what to do on the screen that opened on the phone.
func (a *app) batteryAskedText(id string) string {
	if a.comp.battery.screen[id] == driver.BatteryAppInfo {
		return locales.CompanionBatteryAskedInfo()
	}
	return locales.CompanionBatteryAsked()
}

// batteryFor returns what the gateway last said of the phone's battery
// setting, asking again in the background when that is old; the zero value,
// unknown, before.
func (a *app) batteryFor(c *mg.Context, d gateway.DeviceView) driver.CompanionBattery {
	br, ok := a.api.(companionBatteryReader)
	if !ok {
		return driver.CompanionBattery{}
	}
	s := &a.comp.battery
	s.init()
	id := d.Info.ID
	every := companionEvery
	if a.batteryAsked(id) {
		every = batterySoon
	}
	if !s.loading[id] && time.Since(s.at[id]) >= every {
		s.loading[id] = true
		go func() {
			ctx, cancel := context.WithTimeout(a.ctx, 15*time.Second)
			defer cancel()
			b, err := br.CompanionBattery(ctx, id)
			a.post(func() {
				s.loading[id], s.at[id] = false, time.Now()
				if err != nil && a.batteryAsked(id) {
					return // the person is answering: keep saying what to tap
				}
				if err != nil {
					b = driver.CompanionBattery{} // unknown, which shows nothing
				}
				s.got[id] = b
				if b.Limits == driver.BatteryExempt && a.batteryAsked(id) {
					delete(s.asked, id)
					if d := a.device(id); d != nil && a.chk.showing == id {
						a.runCheckup(*d) // its item passes now
					}
				}
			})
		}()
	}
	c.After(every)
	return s.got[id]
}

// batterySeen are the phones whose card the person put away, read from
// update.json the first time.
func (a *app) batterySeen() map[string]bool {
	s := &a.comp.battery
	if s.seen == nil {
		s.seen = map[string]bool{}
		if a.opt.Updates != nil {
			maps.Copy(s.seen, a.opt.Updates.State().BatteryHintSeen)
		}
	}
	return s.seen
}

// putAwayBattery puts a phone's card away for good.
func (a *app) putAwayBattery(id string) {
	a.batterySeen()[id] = true
	if a.opt.Updates != nil {
		a.opt.Updates.Change(func(s *update.State) {
			if s.BatteryHintSeen == nil {
				s.BatteryHintSeen = map[string]bool{}
			}
			s.BatteryHintSeen[id] = true
		})
	}
}

// forgetBattery drops what the client knows of a phone the person removed.
func (a *app) forgetBattery(id string) {
	s := &a.comp.battery
	delete(s.got, id)
	delete(s.at, id)
	delete(s.loading, id)
	delete(s.asked, id)
	delete(s.screen, id)
	if !a.batterySeen()[id] {
		return
	}
	delete(s.seen, id)
	if a.opt.Updates != nil {
		a.opt.Updates.Change(func(s *update.State) { delete(s.BatteryHintSeen, id) })
	}
}

// askBattery opens the phone's question on the phone.
func (a *app) askBattery(d gateway.DeviceView) {
	br, ok := a.api.(companionBatteryReader)
	if !ok {
		return
	}
	id := d.Info.ID
	a.call(id, locales.CompanionBatteryCall(), func() error {
		ctx, cancel := context.WithTimeout(a.ctx, 15*time.Second)
		defer cancel()
		screen, err := br.AskCompanionBattery(ctx, id)
		if err == nil {
			a.post(func() {
				s := &a.comp.battery
				s.init()
				s.asked[id], s.screen[id] = time.Now(), screen
			})
		}
		return err
	})
}

// batteryAskButton opens the phone's question.
func (a *app) batteryAskButton(c *mg.Context, d gateway.DeviceView, o btnOpt) {
	if button(c, locales.CompanionBatteryOpen(), o).Clicked() {
		a.askBattery(d)
	}
}

// batteryCard says on a phone's page that the phone may freeze Pinky on the
// phone, and what to do about it. It waits while the app itself needs
// something (companionCard).
func (a *app) batteryCard(c *mg.Context, d gateway.DeviceView) {
	id := d.Info.ID
	if !vitalsShown(d) {
		return
	}
	switch a.comp.state[id] {
	case driver.CompanionOn, driver.CompanionReady, driver.CompanionManualOn:
	default:
		return
	}
	put := a.batterySeen()[id]
	if put && !a.batteryAsked(id) {
		return
	}
	if !a.batteryFor(c, d).Hurts() || put || a.chk.showing == id {
		return // the checkup says it all in its item
	}
	p := pal(c)
	title := locales.CompanionBatteryTitle()
	mg.Column(c.Key("battery-"+id)).Padding(14).Radius(12).Background(p.bg2).Border(1, p.line).Gap(8).
		Label(title).Children(func() {
		mg.Row(c).Gap(8).AlignItems(mg.Center).Children(func() {
			mg.Icon(c, icAndroid).FontSize(iconBody).TextColor(p.ink2)
			mg.Text(c, title).FontSize(fsHeadline).FontWeight(fwSemibold).Grow(1).MinWidth(0)
		})
		mg.Text(c, locales.CompanionBatteryBody()).FontSize(fsSmall).TextColor(p.ink2).LineHeight(1.4)
		if a.batteryAsked(id) {
			mg.Text(c, a.batteryAskedText(id)).FontSize(fsSmall).FontWeight(fwSemibold).LineHeight(1.4).Role(mg.RoleStatus)
		}
		mg.Row(c).Gap(12).Wrap().AlignItems(mg.Center).Margin(4, 0, 0, 0).Children(func() {
			a.batteryAskButton(c, d, btnOpt{kind: btnPrimary})
			if quietButton(c, locales.CompanionBatteryDismiss()).Clicked() {
				a.putAwayBattery(id)
			}
		})
		mg.Text(c, locales.CompanionBatteryWhere()).FontSize(fsCaption).TextColor(p.ink3).LineHeight(1.4)
		menuPath(c, locales.CompanionBatteryPath(), "")
	})
}
