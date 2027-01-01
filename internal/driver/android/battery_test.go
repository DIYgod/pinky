package android

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DIYgod/pinky/internal/driver"
	"github.com/DIYgod/pinky/internal/driver/android/companion"
)

// whitelistHead is the start of `dumpsys deviceidle whitelist`, as AOSP's
// DeviceIdleController prints it.
const whitelistHead = "system-excidle,com.android.vending,10120\nsystem-excidle,com.google.android.gms,10105\n" +
	"system,com.google.android.gms,10105\nsystem,com.android.shell,2000\n"

func TestParseBatteryList(t *testing.T) {
	const pkg = "app.pinky.companion"
	for _, c := range []struct {
		name, out string
		want      driver.BatteryLimits
	}{
		{"exempt", whitelistHead + "user,app.pinky.companion,10234\n", driver.BatteryExempt},
		{"exempt, CRLF", strings.ReplaceAll(whitelistHead+"user,app.pinky.companion,10234\n", "\n", "\r\n"), driver.BatteryExempt},
		{"exempt by the system", "system,app.pinky.companion,10234\n", driver.BatteryExempt},
		{"not exempt", whitelistHead, driver.BatteryOptimized},
		{"others exempt", whitelistHead + "user,com.example.app,10300\n", driver.BatteryOptimized},
		{"the development build is another app", whitelistHead + "user,app.pinky.companion.debug,10300\n", driver.BatteryOptimized},
		{"only outside Doze", whitelistHead + "system-excidle,app.pinky.companion,10234\n", driver.BatteryOptimized},
		{"empty", "", driver.BatteryUnknown},
		{"blank", "\n\r\n", driver.BatteryUnknown},
		{"no service", "Can't find service: deviceidle\n", driver.BatteryUnknown},
		{"refused", "Permission Denial: can't dump deviceidle from from pid=1, uid=2000\n", driver.BatteryUnknown},
		{"cut short", whitelistHead + "user,app.pinky.com", driver.BatteryUnknown},
		{"an error after the list", whitelistHead + "java.lang.NullPointerException\n", driver.BatteryUnknown},
		{"no uid", whitelistHead + "user,com.example.app,\n", driver.BatteryUnknown},
		{"a kind of the maker's", whitelistHead + "vendor,app.pinky.companion,10234\n", driver.BatteryUnknown},
		{"a kind of the maker's for others", whitelistHead + "vendor,com.example.app,10300\n", driver.BatteryOptimized},
	} {
		if got := parseBatteryList(c.out, pkg); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// batteryRunner answers the commands of the battery setting, and fails
// those it does not know.
type batteryRunner struct {
	refusingRunner
	props, list string
	listErr     error
	noDialog    bool

	mu   sync.Mutex
	cmds []string
}

func (r *batteryRunner) Shell(_ context.Context, cmd string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cmds = append(r.cmds, cmd)
	switch {
	case cmd == "getprop":
		return r.props, nil
	case cmd == batteryListCmd:
		return r.list, r.listErr
	case strings.HasPrefix(cmd, "am start "):
		if r.noDialog && strings.Contains(cmd, "REQUEST_IGNORE") {
			return "Starting: Intent { }\nError: Activity not started, unable to resolve Intent { }\n", errors.New("exit status 1")
		}
		return "Starting: Intent { }\n", nil
	}
	return "", errors.New("unexpected " + cmd)
}

const samsungProps = "[ro.product.manufacturer]: [samsung]\n[ro.build.version.oneui]: [80500]\n"

func batteryDevice(t *testing.T, r companion.Runner) (*Device, func() []string) {
	t.Helper()
	d, _, infos := quietDeviceInfo(t, newQuietPhone(t), "")
	d.compRun = r
	return d, infos
}

func TestCompanionBattery(t *testing.T) {
	for _, c := range []struct {
		name  string
		r     *batteryRunner
		want  driver.CompanionBattery
		hurts bool
		check driver.CheckStatus
		fix   string
	}{
		{"Samsung, optimized", &batteryRunner{props: samsungProps, list: whitelistHead},
			driver.CompanionBattery{Limits: driver.BatteryOptimized, Freezes: true}, true, driver.CheckWarn, driver.FixCompanionBattery},
		{"Samsung, exempt", &batteryRunner{props: samsungProps, list: whitelistHead + "user,app.pinky.companion,10234\n"},
			driver.CompanionBattery{Limits: driver.BatteryExempt, Freezes: true}, false, driver.CheckPass, ""},
		{"Samsung, odd output", &batteryRunner{props: samsungProps, list: "what?"},
			driver.CompanionBattery{Freezes: true}, false, driver.CheckSkip, ""},
		{"Samsung, no answer", &batteryRunner{props: samsungProps, listErr: errors.New("closed")},
			driver.CompanionBattery{Freezes: true}, false, driver.CheckSkip, ""},
		{"Pixel, optimized", &batteryRunner{props: "[ro.product.manufacturer]: [Google]\n[ro.product.model]: [Pixel 9]\n", list: whitelistHead},
			driver.CompanionBattery{Limits: driver.BatteryOptimized}, false, driver.CheckSkip, ""},
		{"LineageOS on a Galaxy", &batteryRunner{props: samsungProps + "[ro.lineage.build.version]: [23.0]\n", list: whitelistHead},
			driver.CompanionBattery{Limits: driver.BatteryOptimized}, false, driver.CheckSkip, ""},
	} {
		d, _ := batteryDevice(t, c.r)
		got, err := d.CompanionBattery(t.Context())
		if got != c.want || got.Hurts() != c.hurts || (err != nil) != (c.r.listErr != nil) {
			t.Errorf("%s: %+v (hurts %v), %v; want %+v (hurts %v)", c.name, got, got.Hurts(), err, c.want, c.hurts)
		}
		if ck := batteryCheck(got, err); ck.Status != c.check || ck.Fix != c.fix {
			t.Errorf("%s: the checkup says %q, fix %q; want %q, %q", c.name, ck.Status, ck.Fix, c.check, c.fix)
		}
		// Reading changes nothing: no argument after the list's command.
		if want := []string{"getprop", "dumpsys deviceidle whitelist"}; !slices.Equal(c.r.cmds, want) {
			t.Errorf("%s: ran %q, want %q", c.name, c.r.cmds, want)
		}
	}
}

// TestBatteryCheckNeedsTheApp: without the app, the checkup has no battery
// item: there is nothing to exempt.
func TestBatteryCheckNeedsTheApp(t *testing.T) {
	batt := driver.Check{ID: driver.CheckCompanionBattery, Status: driver.CheckWarn, Fix: driver.FixCompanionBattery}
	for _, c := range []struct {
		name string
		app  driver.Check
		want int
	}{
		{"ready", driver.Check{ID: driver.CheckCompanion, Status: driver.CheckPass}, 2},
		{"outdated", driver.Check{ID: driver.CheckCompanion, Status: driver.CheckWarn, Fix: driver.FixUpdateCompanion}, 2},
		{"missing", driver.Check{ID: driver.CheckCompanion, Status: driver.CheckFail, Fix: driver.FixInstallCompanion}, 1},
		{"no app to install", driver.Check{ID: driver.CheckCompanion, Status: driver.CheckSkip}, 1},
	} {
		if got := withoutIdleBattery([]driver.Check{c.app, batt}); len(got) != c.want {
			t.Errorf("%s: %+v, want %d items", c.name, got, c.want)
		}
	}
}

// TestAskCompanionBattery: Pinky opens the phone's question, or App info on
// a phone without it, and never changes the list itself.
func TestAskCompanionBattery(t *testing.T) {
	const dialog = "am start --user current -a android.settings.REQUEST_IGNORE_BATTERY_OPTIMIZATIONS -f 0x10000000 -d 'package:app.pinky.companion' 2>&1"
	const info = "am start --user current -a android.settings.APPLICATION_DETAILS_SETTINGS -f 0x10000000 -d 'package:app.pinky.companion' 2>&1"
	for _, c := range []struct {
		r    *batteryRunner
		want []string
		scr  driver.BatteryScreen
	}{
		{&batteryRunner{}, []string{dialog}, driver.BatteryQuestion},
		{&batteryRunner{noDialog: true}, []string{dialog, info}, driver.BatteryAppInfo},
	} {
		d, _ := batteryDevice(t, c.r)
		if scr, err := d.AskCompanionBattery(t.Context()); err != nil || scr != c.scr {
			t.Errorf("opened %q, %v; want %q", scr, err, c.scr)
		}
		if !slices.Equal(c.r.cmds, c.want) {
			t.Errorf("ran %q, want %q", c.r.cmds, c.want)
		}
	}
}

// TestCompanionSlowLog: a slow companion is logged with the battery setting,
// once a minute at most.
func TestCompanionSlowLog(t *testing.T) {
	d, infos := batteryDevice(t, &batteryRunner{props: samsungProps, list: whitelistHead})
	slow := d.newCompanion().OnSlow
	if slow == nil {
		t.Fatal("the driver's client tells nobody of a slow companion")
	}
	slow(companion.Slow{Cmd: "tree", Waited: 47100 * time.Millisecond, Answered: true})
	slow(companion.Slow{Cmd: "tree", Waited: 50 * time.Second, Answered: true})
	waitFor(t, "the line is logged", func() bool { return len(infos()) > 0 })
	const want = "android: phone: the companion answered only after 47.1s (tree); the phone may have frozen it in the background (battery use: optimized, a maker known to freeze apps: true)"
	time.Sleep(50 * time.Millisecond) // a second line would be here by now
	if got := infos(); len(got) != 1 || got[0] != want {
		t.Fatalf("logged %q, want once %q", got, want)
	}
	d.slowLogged.Store(time.Now().Add(-slowLogEvery - time.Second).UnixNano())
	slow(companion.Slow{Cmd: "ping", Waited: 30 * time.Second})
	waitFor(t, "the next minute's line is logged", func() bool { return len(infos()) == 2 })
	if got := infos()[1]; !strings.Contains(got, "the companion did not answer for 30s (ping)") {
		t.Errorf("logged %q", got)
	}
}
