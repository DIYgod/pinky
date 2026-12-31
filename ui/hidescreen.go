package ui

import (
	"maps"

	mg "github.com/egoist/mygo/ui"

	"github.com/DIYgod/pinky/cmd/pinky/locales"
	"github.com/DIYgod/pinky/internal/gateway"
)

// Hide the phone's own screen (#467): with work in the background on, the
// person uses the phone themself, and may not want this computer to show its
// screen whenever no agent works. Per phone and off by default, kept in
// Settings.HidePhoneScreen. While it is on, the phone's page, its tile in All
// phones, its place on a canvas and its own window show a card in place of
// the phone's own screen, and no stream of that screen opens for them. Show
// once on the card shows it there until the person leaves the page, canvas or
// window, or a task starts. The screen shows as ever when the person has to act on
// the phone, and while a task works on it.

// screenAt is a phone's screen on one of the surfaces; canvas is which one
// for onCanvas.
type screenAt struct {
	id     string
	where  surface
	canvas string
}

// screenOn is the phone's screen on the surface as it is now: on the open
// canvas, for onCanvas.
func (a *app) screenOn(id string, where surface) screenAt {
	at := screenAt{id: id, where: where}
	if where == onCanvas {
		at.canvas = a.cv.id
	}
	return at
}

// stillAt reports whether the main window still shows the phone there.
func (a *app) stillAt(at screenAt) bool {
	return a.mainShows(at.id, at.where) && at == a.screenOn(at.id, at.where)
}

// canHideScreen reports whether the phone has the switch: it works in the
// background now.
func (a *app) canHideScreen(d gateway.DeviceView) bool {
	return d.Features.Background && a.bg.on[d.Info.ID]
}

// hidesScreen reports whether the person has the phone's own screen hidden.
func (a *app) hidesScreen(d gateway.DeviceView) bool {
	return a.settings.HidePhoneScreen[d.Info.ID] && a.canHideScreen(d)
}

// screenHidden reports whether the phone's own screen may not show on the
// surface now. The agent's display is another screen: screenFor shows it
// whatever this says.
func (a *app) screenHidden(d gateway.DeviceView, t *gateway.TaskView, where surface) bool {
	id := d.Info.ID
	if !a.hidesScreen(d) || d.Status == gateway.DeviceInControl {
		return false
	}
	for _, n := range a.needs {
		switch {
		case n.DeviceID != id, n.Kind == gateway.NeedApproval:
			// An approval of a task on the phone's own screen shows it
			// below; any other is about the agent's display or no screen.
		case n.Kind == gateway.NeedUnlock && !d.OwnScreen:
			// The gateway lists one for a locked phone until a background
			// task's display opens, which needs no unlock, and the client
			// may keep it after.
		default:
			return false
		}
	}
	work := t != nil && running(t.State)
	if work {
		if t.State == gateway.TaskPaused || d.OwnScreen || !a.backgroundTask(d, t) {
			return false
		}
		if (where == onPage || where == onCanvas) && a.phoneChosen(id, t) {
			return false
		}
	}
	return !a.shownOnceAt(id, where, t)
}

// shownOnceAt reports whether the person shows the hidden screen once on
// the surface. A task that started since ends that.
func (a *app) shownOnceAt(id string, where surface, t *gateway.TaskView) bool {
	at := a.screenOn(id, where)
	task, ok := a.bg.once[at]
	if ok && task != taskID(t) {
		delete(a.bg.once, at)
		return false
	}
	return ok
}

func taskID(t *gateway.TaskView) string {
	if t == nil {
		return ""
	}
	return t.ID
}

// mainShows reports whether the main window's page has the phone on the
// surface.
func (a *app) mainShows(id string, where surface) bool {
	switch where {
	case onPage:
		return a.page == pagePhones && a.sel == id
	case onTile:
		return a.page == pagePhones && a.sel == allPhones
	case onCanvas:
		return a.onOpenCanvas(id)
	}
	return false
}

// leaveHiddenScreens hides again the screens shown once, or chosen during a
// background task, on pages of the main window that the person left: all of
// them once the window hid.
func (a *app) leaveHiddenScreens(hid bool) {
	for at := range a.bg.once {
		if at.where != onWindow && (hid || !a.stillAt(at)) {
			delete(a.bg.once, at)
		}
	}
	for id := range a.bg.phone {
		if d := a.device(id); d != nil && a.hidesScreen(*d) && (hid || !a.stillAt(a.bg.phoneAt[id])) {
			delete(a.bg.phone, id)
		}
	}
}

// dropHiddenScreens closes the mirrors of phones' own screens that are
// hidden wherever they would show, with the last picture they hold. It
// does not wait for a build of the windows: one that is covered builds
// nothing, and its stream would stay open.
func (a *app) dropHiddenScreens() {
	for key, m := range a.mirrors {
		d := a.device(m.id)
		if m.agent || d == nil || !a.hidesScreen(*d) {
			continue
		}
		t := a.taskOf(m.id)
		shows := false
		for _, where := range []surface{onPage, onTile, onCanvas} {
			shows = shows || a.mainShows(m.id, where) && !a.screenHidden(*d, t, where)
		}
		if pw := a.phoneWins[m.id]; pw != nil {
			if !a.screenHidden(*d, t, onWindow) {
				shows = true
			} else if pw.mirror == m {
				pw.mirror = nil
			}
		}
		if !shows {
			m.close()
			delete(a.mirrors, key)
		}
	}
}

// setHideScreen hides the phone's own screen or shows it again, at once,
// and saves the choice.
func (a *app) setHideScreen(id string, on bool) {
	if a.settings.HidePhoneScreen[id] == on {
		return
	}
	hide := map[string]bool{}
	for k, v := range a.settings.HidePhoneScreen {
		hide[k] = v
	}
	delete(hide, id)
	if on {
		hide[id] = true
	}
	a.settings.HidePhoneScreen = hide
	maps.DeleteFunc(a.bg.once, func(at screenAt, _ string) bool { return at.id == id })
	a.changed()
	a.dropHiddenScreens()
	a.post(func() {}) // the phone's own window shows it too
}

// hideScreenRow is the switch in Settings › Phones, after Work in the
// background while that is on.
func (a *app) hideScreenRow(c *mg.Context, d gateway.DeviceView) {
	if !a.canHideScreen(d) {
		return
	}
	id := d.Info.ID
	on := a.settings.HidePhoneScreen[id]
	if a.toggleRowFor(c, "hide-"+id, locales.PhoneHideScreen(), locales.PhoneHideScreenDesc(), false, &on) {
		a.setHideScreen(id, on)
	}
}

// hideScreenMenuRow is the switch in ⋯ under the mirror.
func (a *app) hideScreenMenuRow(c *mg.Context, d gateway.DeviceView) {
	if !a.canHideScreen(d) {
		return
	}
	id := d.Info.ID
	mg.Row(c.Key("hide-menu-"+id)).Gap(sp3).Padding(sp2, 10).AlignItems(mg.Center).Children(func() {
		menuText(c, icEyeOff, locales.PhoneHideScreen(), locales.PhoneHideScreenDesc(), pal(c).ink)
		on := a.settings.HidePhoneScreen[id]
		if toggle(c.Key("hide-pop-"+id), &on, locales.PhoneHideScreen()).Changed() {
			a.setHideScreen(id, on)
		}
	})
}

// hiddenScreen is the card in place of the phone's own screen, in its
// shape. On a tile, which is a button itself, phoneTiles puts Show once
// over it.
func (a *app) hiddenScreen(c *mg.Context, d gateway.DeviceView, t *gateway.TaskView, radius float32, where surface) {
	p := pal(c)
	title := locales.PhoneHiddenTitle()
	if a.backgroundTask(d, t) {
		// In the phone's own window, which does not show the agent's
		// display, and elsewhere until that opens.
		title = locales.PhoneWorksInBackground(agentOrTheAgent(t))
	}
	mg.Column(c).Fill().Radius(radius).Background(p.bg2).Center().Gap(sp2).Padding(sp3).Role(mg.RoleStatus).Children(func() {
		if where == onTile {
			mg.Icon(c, icEyeOff).FontSize(iconBig).TextColor(p.ink3)
			mg.Text(c, title).FontSize(fsSmall).FontWeight(fwSemibold).TextColor(p.ink2).TextAlign(mg.Center)
			return
		}
		mg.Icon(c, icEyeOff).FontSize(iconHero).TextColor(p.ink3)
		mg.Text(c, title).FontSize(fsBody).FontWeight(fwSemibold).TextAlign(mg.Center).LineHeight(1.4)
		mg.Text(c, locales.PhoneHiddenDetail(d.Info.Name)).FontSize(fsSmall).LineHeight(1.4).TextColor(p.ink2).TextAlign(mg.Center)
		mg.Box(c).Height(sp1)
		a.showOnceButton(c, d, t, where)
	})
}

// showOnceButton is Show once: it shows the hidden screen on the surface.
func (a *app) showOnceButton(c *mg.Context, d gateway.DeviceView, t *gateway.TaskView, where surface) {
	id := d.Info.ID
	if button(c.Key("show-once-"+id), locales.PhoneHiddenShow(), btnOpt{small: true}).
		Label(locales.PhoneHiddenShowLabel(d.Info.Name)).Clicked() {
		a.bg.once[a.screenOn(id, where)] = taskID(t)
		a.post(func() {})
	}
}
