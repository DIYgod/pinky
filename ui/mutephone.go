package ui

import (
	"context"
	"time"

	mg "github.com/egoist/mygo/ui"

	"github.com/DIYgod/pinky/cmd/pinky/locales"
	"github.com/DIYgod/pinky/internal/gateway"
)

// Muting a virtual phone's audio (an iOS Simulator or an Android emulator):
// a button beside ⋯ under its mirror, a toggle row in the ⋯ menu, and
// Mute/Unmute sound in its right-click menus.

// phoneMuter is the gateway's SetMuted (internal/gateway/mute.go).
type phoneMuter interface {
	SetMuted(ctx context.Context, deviceID string, muted bool) error
}

func (a *app) canMute(d gateway.DeviceView) bool {
	if !d.Features.Mute {
		return false
	}
	_, ok := a.api.(phoneMuter)
	return ok
}

func (a *app) setMuted(d gateway.DeviceView, muted bool) {
	pm, ok := a.api.(phoneMuter)
	if !ok {
		return
	}
	id, name := d.Info.ID, d.Info.Name
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := pm.SetMuted(ctx, id, muted); err != nil {
			a.post(func() { a.toasts = append(a.toasts, locales.PhoneMuteFailed(name, err.Error())) })
		}
	}()
}

// muteDockButton is the speaker button beside ⋯ under a virtual phone's
// mirror.
func (a *app) muteDockButton(c *mg.Context, d gateway.DeviceView) {
	if !a.canMute(d) {
		return
	}
	p := pal(c)
	label := locales.MutePhoneMenu()
	ic := icVolumeOn
	if d.Muted {
		label = locales.UnmutePhoneMenu()
		ic = icVolumeOff
	}
	b := mg.ButtonBase(c.Key("mute-dock-"+d.Info.ID)).Size(dockKey, dockKey-4).Radius(rControl).Center().Label(label).Tooltip(label)
	col := p.ink2
	if d.Muted {
		b.Background(p.sel)
		col = p.ink
	} else if b.Hovered() {
		b.Background(p.bg3)
		col = p.ink
	}
	if b.Clicked() {
		a.setMuted(d, !d.Muted)
	}
	b.TextColor(col).Children(func() { mg.Icon(c, ic).FontSize(iconLarge) })
}

// muteMenuRow is the Mute sound toggle row inside the ⋯ menu under a
// virtual phone's mirror.
func (a *app) muteMenuRow(c *mg.Context, d gateway.DeviceView) {
	if !a.canMute(d) {
		return
	}
	p := pal(c)
	mg.Row(c).Gap(sp3).Padding(sp2, 10).AlignItems(mg.Center).Children(func() {
		ic := icVolumeOn
		if d.Muted {
			ic = icVolumeOff
		}
		menuText(c, ic, locales.MutePhoneMenu(), locales.MutePhoneDesc(), p.ink)
		on := d.Muted
		sw := toggle(c.Key("mute-pop-"+d.Info.ID), &on, locales.MutePhoneMenu())
		if sw.Changed() {
			a.setMuted(d, on)
		}
	})
}

// muteMenuItem is Mute sound / Unmute sound in a virtual phone's
// right-click menu.
func (a *app) muteMenuItem(m *mg.Menu, d gateway.DeviceView) {
	if !a.canMute(d) {
		return
	}
	label := locales.MutePhoneMenu()
	if d.Muted {
		label = locales.UnmutePhoneMenu()
	}
	if m.Item(label).Chosen() {
		a.setMuted(d, !d.Muted)
	}
}
