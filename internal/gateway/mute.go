package gateway

import (
	"context"
	"fmt"
	"time"

	"github.com/DIYgod/pinky/internal/driver"
)

// Muting a virtual phone's audio (an iOS Simulator or an Android emulator).
// Only the person toggles it from the client; agents have no tool for it.
// State is saved so a muted virtual phone stays muted when Pinky restarts
// or the virtual phone boots again.

const muteTimeout = 15 * time.Second

func (g *Gateway) muteSupportedLocked(d *device) bool {
	if d == nil || d.provider == nil || !d.info.Virtual {
		return false
	}
	m, ok := d.provider.(driver.Muter)
	return ok && m.MuteSupported(d.info)
}

// DeviceMuted reports whether the person muted the virtual phone's audio.
func (g *Gateway) DeviceMuted(deviceID string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.muted[deviceID]
}

// SetMuted mutes or unmutes a virtual phone's audio. It returns
// ErrUnknownDevice for an unlisted phone and driver.ErrUnsupported when
// the phone's provider cannot mute it.
func (g *Gateway) SetMuted(ctx context.Context, deviceID string, muted bool) error {
	g.mu.Lock()
	d := g.devices[deviceID]
	if d == nil {
		g.mu.Unlock()
		return ErrUnknownDevice
	}
	if !g.muteSupportedLocked(d) {
		g.mu.Unlock()
		return fmt.Errorf("mute %s: %w", deviceID, driver.ErrUnsupported)
	}
	muter := d.provider.(driver.Muter)
	id, name := d.id, d.name()
	g.mu.Unlock()

	if err := muter.SetMuted(ctx, id, muted); err != nil {
		return err
	}

	g.mu.Lock()
	if muted {
		g.muted[id] = true
	} else {
		delete(g.muted, id)
	}
	if g.store != nil {
		g.rec.do(func(ctx context.Context) error { return g.store.SetDeviceMuted(ctx, id, muted) })
	}
	g.mu.Unlock()

	g.log.Info("virtual phone mute changed", "device", id, "name", name, "muted", muted)
	g.emit(Event{Kind: EventDevices, DeviceID: id})
	return nil
}

// loadMuted reads the virtual phones the person muted earlier.
func (g *Gateway) loadMuted() {
	ids, err := g.store.MutedDevices(context.Background())
	if err != nil {
		g.log.Warn("history: muted devices", "err", err)
		return
	}
	for _, id := range ids {
		if g.removed[id] {
			continue
		}
		g.muted[id] = true
	}
}

// reapplyMuteLocked applies saved mute state in the background when a
// muted virtual phone comes online.
func (g *Gateway) reapplyMuteLocked(d *device) {
	if !g.muted[d.id] || !g.muteSupportedLocked(d) {
		return
	}
	muter := d.provider.(driver.Muter)
	id := d.id
	go func() {
		ctx, cancel := context.WithTimeout(g.ctx, muteTimeout)
		defer cancel()
		if err := muter.SetMuted(ctx, id, true); err != nil {
			g.log.Warn("reapply virtual phone mute", "device", id, "err", err)
		}
	}()
}

// unmuteAllLocked releases any active audio mute taps when the gateway
// shuts down.
func (g *Gateway) unmuteAllLocked() {
	for id := range g.muted {
		d := g.devices[id]
		if d == nil || d.provider == nil {
			continue
		}
		if m, ok := d.provider.(driver.Muter); ok {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = m.SetMuted(ctx, id, false)
			cancel()
		}
	}
}
