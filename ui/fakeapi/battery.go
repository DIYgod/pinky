package fakeapi

import (
	"context"
	"fmt"

	"github.com/DIYgod/pinky/internal/driver"
	"github.com/DIYgod/pinky/internal/gateway"
)

// SetCompanionBattery sets what a fake phone's battery settings mean for its
// companion app. The zero value, the default, is a phone that does not tell.
func (a *API) SetCompanionBattery(deviceID string, b driver.CompanionBattery) {
	a.mu.Lock()
	if d := a.device(deviceID); d != nil {
		d.battery = b
	}
	a.mu.Unlock()
	a.emit(gateway.Event{Kind: gateway.EventDevices, DeviceID: deviceID})
}

// CompanionBattery reports a fake phone's battery setting.
func (a *API) CompanionBattery(ctx context.Context, deviceID string) (driver.CompanionBattery, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	d := a.device(deviceID)
	if d == nil {
		return driver.CompanionBattery{}, fmt.Errorf("fakeapi: no device %q: %w", deviceID, driver.ErrNotFound)
	}
	return d.battery, d.batteryErr
}

// SetBatteryError makes CompanionBattery fail on the phone with err; nil lets
// it answer again.
func (a *API) SetBatteryError(deviceID string, err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if d := a.device(deviceID); d != nil {
		d.batteryErr = err
	}
}

// AskCompanionBattery opens the fake phone's question, which nobody answers
// until SetCompanionBattery.
func (a *API) AskCompanionBattery(ctx context.Context, deviceID string) (driver.BatteryScreen, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	d := a.device(deviceID)
	if d == nil {
		return "", fmt.Errorf("fakeapi: no device %q: %w", deviceID, driver.ErrNotFound)
	}
	d.batteryAsk++
	if d.batteryOld {
		return driver.BatteryAppInfo, nil
	}
	return driver.BatteryQuestion, nil
}

// BatteryAsks is how often the phone's question was opened.
func (a *API) BatteryAsks(deviceID string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	if d := a.device(deviceID); d != nil {
		return d.batteryAsk
	}
	return 0
}

// batteryCheck is the battery item of a fake phone's checkup, as the
// Android driver's.
func batteryCheck(b driver.CompanionBattery, cs driver.CompanionState) (driver.Check, bool) {
	c := driver.Check{ID: driver.CheckCompanionBattery, Status: driver.CheckSkip}
	switch {
	case !b.Freezes || cs == driver.CompanionMissing || cs == driver.CompanionNoAPK:
		return c, false
	case b.Limits == driver.BatteryExempt:
		c.Status = driver.CheckPass
	case b.Hurts():
		c.Status, c.Fix = driver.CheckWarn, driver.FixCompanionBattery
	}
	return c, true
}

// SetNoBatteryQuestion makes AskCompanionBattery open App info, as on a
// phone without the question.
func (a *API) SetNoBatteryQuestion(deviceID string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if d := a.device(deviceID); d != nil {
		d.batteryOld = true
	}
}
