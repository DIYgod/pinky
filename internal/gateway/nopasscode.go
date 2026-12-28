package gateway

import "context"

// A phone with no lock screen passcode. The person marks it so in Settings
// › Phones when the phone locks with Swipe or nothing: unlocking from the
// computer then needs no saved PIN, and Unlock without asking
// (unlockwindow.go) opens without asking the person to confirm, entering
// no PIN (the lock screen opens with a swipe). The mark is saved per phone
// and is the person's word; Pinky does not check it on the phone.

// SetNoPasscode marks a phone as having no lock screen passcode, or clears
// the mark. An open unlock window ends: whether its PIN is needed has
// changed.
func (g *Gateway) SetNoPasscode(deviceID string, on bool) error {
	d, err := g.device(deviceID)
	if err != nil {
		return err
	}
	g.mu.Lock()
	if g.noPasscode == nil {
		g.noPasscode = map[string]bool{}
	}
	if on {
		g.noPasscode[d.id] = true
		d.lockAsks, d.openFailed = false, false
		delete(g.pinRefused, d.id)
	} else {
		delete(g.noPasscode, d.id)
	}
	if g.windows[d.id] != nil {
		g.endWindowLocked(d.id, "the phone's lock setting changed")
	}
	if g.store != nil {
		id := d.id
		g.rec.do(func(ctx context.Context) error { return g.store.SetDeviceNoPasscode(ctx, id, on) })
	}
	g.mu.Unlock()
	g.emit(Event{Kind: EventDevices, DeviceID: d.id})
	g.emit(Event{Kind: EventNeeds, DeviceID: d.id})
	return nil
}

// NoPasscode reports whether the person marked the phone as having no lock
// screen passcode.
func (g *Gateway) NoPasscode(deviceID string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.noPasscode[deviceID]
}
