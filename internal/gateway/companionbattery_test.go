package gateway

import (
	"context"
	"errors"
	"testing"

	"github.com/DIYgod/pinky/internal/demo"
	"github.com/DIYgod/pinky/internal/driver"
	"github.com/DIYgod/pinky/internal/policy"
)

// batteryDev is an extraDev that tells its companion app's battery setting.
type batteryDev struct {
	*extraDev
	asks int
}

func (b *batteryDev) CompanionBattery(context.Context) (driver.CompanionBattery, error) {
	return driver.CompanionBattery{Limits: driver.BatteryOptimized, Freezes: true}, nil
}

func (b *batteryDev) AskCompanionBattery(context.Context) (driver.BatteryScreen, error) {
	b.asks++
	return driver.BatteryAppInfo, nil
}

type batteryProvider struct {
	*demo.Provider
	dev *batteryDev
}

func (p batteryProvider) Open(context.Context, string) (driver.Device, error) { return p.dev, nil }

// TestAskCompanionBattery: opening the phone's question is the person's
// input. It wakes the phone and pauses an agent on the phone's own screen,
// which could answer the question; reading the setting does neither.
func TestAskCompanionBattery(t *testing.T) {
	ctx := context.Background()
	x := newExtraDev("galaxy", "Galaxy M35")
	dev := &batteryDev{extraDev: x}
	g := newExtraGateway(t, x, func(o *Options) {
		o.Providers = []driver.Provider{batteryProvider{demo.NewProvider(driver.Android, x.Device), dev}}
	})
	if err := g.Policy().SetPreset(policy.PresetPayments); err != nil {
		t.Fatal(err)
	}
	s, _ := connect(t, g, "Test the battery question")
	back := Action{Tool: "key", Key: "back"}
	mustStatus(t, s.Act(ctx, Call{}, back), StatusSettled)
	if b, err := g.CompanionBattery(ctx, "galaxy"); err != nil || !b.Hurts() {
		t.Fatalf("battery %+v, %v", b, err)
	}
	mustStatus(t, s.Act(ctx, Call{}, back), StatusSettled)

	x.mu.Lock()
	x.screenOn = false
	x.mu.Unlock()
	if scr, err := g.AskCompanionBattery(ctx, "galaxy"); err != nil || scr != driver.BatteryAppInfo {
		t.Fatalf("opened %q, %v", scr, err)
	}
	if on, _ := x.ScreenOn(ctx); !on || dev.asks != 1 {
		t.Errorf("screen on %v, asked %d times", on, dev.asks)
	}
	mustStatus(t, s.Act(ctx, Call{}, back), StatusTookOver)
}

// TestCompanionBatteryUnsupported: a phone that does not tell says so, and
// asking pauses nothing.
func TestCompanionBatteryUnsupported(t *testing.T) {
	ctx := context.Background()
	g := newExtraGateway(t, newExtraDev("pixel", "Pixel 9"))
	if _, err := g.CompanionBattery(ctx, "pixel"); !errors.Is(err, driver.ErrUnsupported) {
		t.Errorf("read: %v", err)
	}
	if _, err := g.AskCompanionBattery(ctx, "pixel"); !errors.Is(err, driver.ErrUnsupported) {
		t.Errorf("ask: %v", err)
	}
}
