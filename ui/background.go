package ui

import (
	"errors"
	"time"

	mg "github.com/egoist/mygo/ui"

	"github.com/DIYgod/pinky/cmd/pinky/locales"
	"github.com/DIYgod/pinky/internal/driver"
	"github.com/DIYgod/pinky/internal/gateway"
)

// Work in the background: on phones that offer it (Android), agents use a
// second, hidden display while the phone's own screen stays the person's,
// or stays off and locked. While such a task runs the mirror shows the
// agent's display, and a switch shows the phone's own screen instead.

// bgState is the background displays' part of the client.
type bgState struct {
	on    map[string]bool   // Background(id), read with the devices
	busy  map[string]bool   // a SetBackground is under way
	phone map[string]string // the task during which the person chose the phone's own screen, by phone
	// phoneAt is where they chose it: a hidden screen shows only there.
	phoneAt map[string]screenAt
	once    map[screenAt]string // where the person shows a hidden screen once (hidescreen.go)
}

// readBackground asks the gateway which phones work in the background, off
// the main thread, as Devices is read.
func (a *app) readBackground(devs []gateway.DeviceView) map[string]bool {
	bs, ok := a.api.(backgroundSetter)
	if !ok {
		return nil
	}
	out := map[string]bool{}
	for _, d := range devs {
		if d.Features.Background {
			out[d.Info.ID] = bs.Background(d.Info.ID)
		}
	}
	return out
}

// setBackground turns background work on or off for a phone; it applies
// from the next task.
func (a *app) setBackground(d gateway.DeviceView, on bool) {
	bs, ok := a.api.(backgroundSetter)
	id, name := d.Info.ID, d.Info.Name
	if !ok || a.bg.busy[id] {
		return
	}
	a.bg.on[id], a.bg.busy[id] = on, true
	go func() {
		err := bs.SetBackground(id, on)
		now := bs.Background(id) // what the gateway kept, after an error too
		a.post(func() {
			a.bg.busy[id], a.bg.on[id] = false, now
			if err != nil {
				msg := locales.BackgroundChangeFailed(name, err.Error())
				if errors.Is(err, driver.ErrUnsupported) {
					msg = locales.BackgroundUnsupported(name)
				}
				a.toasts = append(a.toasts, msg)
			}
		})
	}()
}

// backgroundRow is the "Work in the background" switch with its words.
func (a *app) backgroundRow(c *mg.Context, d gateway.DeviceView, last bool) {
	on := a.bg.on[d.Info.ID]
	if a.toggleRowFor(c, "bg-"+d.Info.ID, locales.BackgroundTitle(), locales.BackgroundDesc(), last, &on) {
		a.setBackground(d, on)
	}
}

// backgroundTask reports whether an agent works on the phone's background
// display now: a task runs, the phone works in the background, and the
// gateway can show that display.
func (a *app) backgroundTask(d gateway.DeviceView, t *gateway.TaskView) bool {
	_, ok := a.api.(agentStreamer)
	return ok && d.Features.Background && a.bg.on[d.Info.ID] && t != nil && running(t.State)
}

// phoneChosen reports whether the person chose the phone's own screen
// during this task. For a phone whose own screen is hidden that counts only
// where they chose it, the phone's page or one canvas (hidescreen.go).
func (a *app) phoneChosen(id string, t *gateway.TaskView) bool {
	if t == nil || a.bg.phone[id] != t.ID {
		return false
	}
	d := a.device(id)
	return d == nil || !a.hidesScreen(*d) || a.stillAt(a.bg.phoneAt[id])
}

// choosePhone shows the phone's own screen during the task instead of the
// agent's display, or the display again, as the person chose on the surface.
func (a *app) choosePhone(id string, t *gateway.TaskView, own bool, where surface) {
	a.bg.phone[id] = ""
	if own {
		a.bg.phone[id], a.bg.phoneAt[id] = t.ID, a.screenOn(id, where)
	}
}

// agentMirrorFor returns the mirror of the display an agent works on
// during the task. Until the display opens it asks again every few
// seconds, but not while the task works on the phone's own screen: none
// opens for it then.
func (a *app) agentMirrorFor(id, task string) *mirror {
	key := "agent:" + id
	m := a.mirrors[key]
	if m == nil {
		m = &mirror{a: a, id: id, agent: true, task: task}
		a.mirrors[key] = m
		if a.unseen {
			m.state = "still"
		} else {
			m.open()
		}
	}
	m.used = a.buildSeq
	m.task = task
	if a.unseen {
		return m
	}
	own := errors.Is(m.err, gateway.ErrOwnScreen) && m.ownTask == task
	if m.state == "failed" && !m.opening && !own && time.Now().After(m.retry) && a.videoErr == nil {
		m.open()
	}
	return m
}

// screenFor picks the mirror a phone shows on its page, its tile or a canvas:
// the agent's display while it works in the background, unless the person
// chose the phone's own screen for this task, holds the phone (took over, or
// the agent handed it to them, which the person does on the phone's screen),
// or the gateway has no such display open. m is nil where the phone's own
// screen would show and the person has it hidden (screenHidden).
func (a *app) screenFor(d gateway.DeviceView, t *gateway.TaskView, where surface) (m *mirror, bg bool) {
	own := func() *mirror {
		if a.screenHidden(d, t, where) {
			return nil
		}
		return a.mirrorFor(d.Info.ID)
	}
	if !a.backgroundTask(d, t) {
		return own(), false
	}
	_, handoff := a.handoffFor(d.Info.ID)
	holds := d.Status == gateway.DeviceInControl || handoff || t.State == gateway.TaskPaused
	if !holds && (!a.phoneChosen(d.Info.ID, t) || where == onTile) {
		if am := a.agentMirrorFor(d.Info.ID, t.ID); !am.missing() {
			delete(a.bg.once, a.screenOn(d.Info.ID, where)) // the task shows
			return am, true
		}
	}
	return own(), true
}
