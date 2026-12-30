package gateway

import (
	"context"
	"time"

	"github.com/DIYgod/pinky/internal/approval"
	"github.com/DIYgod/pinky/internal/driver"
)

const idleReturnMessage = "Pinky handed control back automatically after a period without input. The person did not answer a request. Observe the screen again before deciding what to do next."

type idleCheck struct {
	lease    *lease
	dev      driver.Device
	deadline time.Time
}

// idleReadyLocked checks the watch even before the deadline. Losing it
// makes this takeover manual, even if the driver has already reconnected.
func (g *Gateway) idleReadyLocked(l *lease, now time.Time) bool {
	d := l.dev
	w, ok := d.dev.(driver.PersonWatchReporter)
	if !ok || d.lease != l || !d.person || !d.online || d.locked || d.screenOff || g.paused[d.id] || l.background() || l.ended || g.closed {
		l.handBackAt = time.Time{}
		return false
	}
	state := w.PersonWatchState()
	if state.Since.IsZero() || state.Since != l.watchingSince {
		l.handBackAt = time.Time{}
		g.emit(Event{Kind: EventDevices, DeviceID: d.id})
		return false
	}
	// The channel coalesces touches. Even one that has not reached the
	// gateway yet restarts the delay, including the end of a long press.
	if next := state.LastInput.Add(g.androidHandBack); next.After(l.handBackAt) {
		l.handBackAt = next
	}
	return !state.Touching && !l.mirrorDown && !now.Before(l.handBackAt)
}

// Ask again at the deadline, without holding g.mu or waking the phone.
// A missed or failed poll must not let a locked or dark phone resume.
func (g *Gateway) handBackIdle(check idleCheck) {
	l := check.lease
	d := l.dev
	ctx, cancel := context.WithTimeout(l.ctx, freshLockTimeout)
	defer cancel()
	ready := false
	if w, ok := check.dev.(driver.Waker); ok {
		if on, err := w.ScreenOn(ctx); err == nil && on {
			if r, ok := check.dev.(driver.LockReporter); ok {
				locked, err := r.Locked(ctx)
				ready = err == nil && !locked
			}
		}
	}

	g.mu.Lock()
	if d.lease != l || l.handBackAt != check.deadline || !g.idleReadyLocked(l, time.Now()) {
		g.mu.Unlock()
		return
	}
	id := l.idleHandoff
	if !ready || id != "" && g.answerHandoffLocked(l, id, approval.AllowOnce, idleReturnMessage, true) != nil {
		l.handBackAt = time.Time{}
		g.mu.Unlock()
		g.emit(Event{Kind: EventDevices, DeviceID: d.id})
		return
	}
	g.resumeControlLocked(d)
	l.autoNotice = id == ""
	l.lastUsed = time.Now()
	g.mu.Unlock()
	if id != "" {
		if info, _ := g.approvals.Get(id); info.ID != "" {
			g.handoffAnswered(info)
		}
	}
	g.emit(Event{Kind: EventDevices, DeviceID: d.id})
	g.emit(Event{Kind: EventTasks, DeviceID: d.id, TaskID: l.task.id})
}
