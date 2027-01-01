package android

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/DIYgod/pinky/internal/driver"
	"github.com/DIYgod/pinky/internal/driver/android/companion"
)

// Battery optimization of Pinky on the phone (driver.CompanionBatteryReader,
// GitHub issue #489). Samsung freezes apps in the background that are not
// exempt from it, the companion too, although its accessibility service is
// on: the next call then waits until Android finds that the service does not
// respond and wakes the app, 43 to 54 s on a Galaxy M35. The driver reads
// the setting and can open the phone's question about it. It never changes
// it: that is the person's.

// batteryListCmd lists the apps exempt from battery optimization, one
// "kind,package,uid" a line. With an argument the same command changes the
// list, so it never gets one.
const batteryListCmd = "dumpsys deviceidle whitelist"

// slowLogEvery is how often a slow companion is logged at most.
const slowLogEvery = time.Minute

// CompanionBattery implements driver.CompanionBatteryReader.
func (d *Device) CompanionBattery(ctx context.Context) (driver.CompanionBattery, error) {
	run := d.companionRunner()
	props, err := run.Shell(ctx, "getprop")
	if err != nil {
		return driver.CompanionBattery{}, err
	}
	family, _ := familyOf(parseProps(props))
	b := driver.CompanionBattery{Freezes: freezesApps(family)}
	out, err := run.Shell(ctx, batteryListCmd)
	if err != nil {
		return b, err
	}
	b.Limits = parseBatteryList(out, companionApp().Package)
	return b, nil
}

// freezesApps reports whether the makers of a system (familyOf) are known to
// freeze the companion while its service is on. Android itself does not: it
// freezes cached apps only, and an app whose accessibility service is bound
// is not cached.
func freezesApps(family string) bool { return family == "samsung" }

// parseBatteryList reads batteryListCmd's output for one app. Anything that
// does not look like the whole list is unknown, never "optimized".
func parseBatteryList(out, pkg string) driver.BatteryLimits {
	limits := driver.BatteryUnknown
	odd := false
	for _, line := range strings.Split(out, "\n") {
		if line = strings.TrimSpace(line); line == "" {
			continue
		}
		f := strings.Split(line, ",")
		if len(f) != 3 {
			odd = true
			continue
		}
		if _, err := strconv.Atoi(f[2]); err != nil {
			odd = true
			continue
		}
		switch f[0] {
		case "system", "user":
			if f[1] == pkg {
				return driver.BatteryExempt
			}
			limits = driver.BatteryOptimized
		case "system-excidle": // exempt except while the phone dozes, which is not what the dialog sets
			limits = driver.BatteryOptimized
		default: // a kind this Pinky does not know may exempt the app
			odd = odd || f[1] == pkg
		}
	}
	if odd {
		return driver.BatteryUnknown
	}
	return limits
}

// AskCompanionBattery implements driver.CompanionBatteryReader with
// Android's own dialog ("Let app always run in background?"), or the app's
// App info on a phone without that dialog. The dialog closes at once unless
// the app it asks about, not the caller, holds
// REQUEST_IGNORE_BATTERY_OPTIMIZATIONS, which the companion has since
// November 2026.
func (d *Device) AskCompanionBattery(ctx context.Context) (driver.BatteryScreen, error) {
	pkg := companionApp().Package
	err := d.startSettings(ctx, "android.settings.REQUEST_IGNORE_BATTERY_OPTIMIZATIONS", pkg)
	if err == nil {
		return driver.BatteryQuestion, nil
	}
	if ctx.Err() != nil {
		return "", err
	}
	d.cfg.logf("android: %s: %v; opening App info instead", d.info.ID, err)
	if err := d.startSettings(ctx, "android.settings.APPLICATION_DETAILS_SETTINGS", pkg); err != nil {
		return "", err
	}
	return driver.BatteryAppInfo, nil
}

// startSettings opens one of the phone's settings screens about an app.
func (d *Device) startSettings(ctx context.Context, action, pkg string) error {
	out, err := d.companionRunner().Shell(ctx, fmt.Sprintf("am start --user current -a %s -f 0x10000000 -d 'package:%s' 2>&1", action, pkg))
	if msg, bad := amStartError(out); bad {
		return fmt.Errorf("android: open %s: %s", action, msg)
	}
	return err
}

// companionSlow logs that the companion left the driver waiting, at most
// once a minute, with what the phone's battery settings say, so that a
// report tells a frozen app from a slow one. It runs while the client is
// busy, so it reads the phone in the background.
func (d *Device) companionSlow(s companion.Slow) {
	now := time.Now().UnixNano()
	last := d.slowLogged.Load()
	if last != 0 && now-last < int64(slowLogEvery) || !d.slowLogged.CompareAndSwap(last, now) {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		b, _ := d.CompanionBattery(ctx)
		limits := "unknown"
		if b.Limits != driver.BatteryUnknown {
			limits = string(b.Limits)
		}
		what := "answered only after"
		if !s.Answered {
			what = "did not answer for"
		}
		d.cfg.infof("android: %s: the companion %s %v (%s); the phone may have frozen it in the background (battery use: %s, a maker known to freeze apps: %t)",
			d.info.ID, what, s.Waited.Round(100*time.Millisecond), s.Cmd, limits, b.Freezes)
	}()
}

var _ driver.CompanionBatteryReader = (*Device)(nil)
