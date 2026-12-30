package gateway

import (
	"context"
	"time"

	"github.com/DIYgod/pinky/internal/approval"
	"github.com/DIYgod/pinky/internal/driver"
)

const idleReturnMessage = "Pinky handed control back automatically after a period without input."

// idleNotice tells the agent of an automatic return. Only a request the
// return ended went unanswered: without one the sentence would contradict
// the person's answer to a later request in the same result.
func idleNotice(unanswered bool) string {
	msg := idleReturnMessage
	if unanswered {
		msg += " The person did not answer your request."
	}
	return msg + " Observe the screen again before deciding what to do next."
}

// forgetIdleAnswerLocked drops the automatic answer to a handoff from the
// approval center once a result tells the agent of the return: it holds
// the phone no more (approval.Center.Busy). The lease keeps it, so that a
// phone_handoff that comes next still hears of the return instead of
// opening a card. unanswered reports whether there was such a handoff. The
// caller hands the forgotten ones to settleForgotten without g.mu.
func (g *Gateway) forgetIdleAnswerLocked(l *lease) (told []approval.Info, unanswered bool) {
	a := l.answer
	if a == nil || !a.automatic {
		return nil, false
	}
	return g.approvals.Forget(func(i approval.Info) bool { return i.ID == a.id }), true
}

// settleForgotten finishes the history steps of forgotten answers.
func (g *Gateway) settleForgotten(infos []approval.Info) {
	for _, info := range infos {
		g.handoffAnswered(info)
		g.approvalExpired(info)
	}
}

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
	if !ready {
		l.handBackAt = time.Time{}
		g.mu.Unlock()
		g.emit(Event{Kind: EventDevices, DeviceID: d.id})
		return
	}
	// A handoff already open when the person took over would have kept
	// this takeover manual. A later request waits for this same timer.
	handoffs := g.answerOpenHandoffsLocked(l, "", true)
	g.resumeControlLocked(d)
	// The agent might never collect the handoff, even if one was open.
	l.autoNotice = true
	l.lastUsed = time.Now()
	g.mu.Unlock()
	g.handBackEvents(l, handoffs)
}
