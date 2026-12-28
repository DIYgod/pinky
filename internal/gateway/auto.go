package gateway

import (
	"time"

	"github.com/DIYgod/pinky/internal/approval"
)

// TimeoutAction says what an automatic timeout does: allow once or deny.
type TimeoutAction string

// Timeout actions.
const (
	TimeoutAllow TimeoutAction = "allow"
	TimeoutDeny  TimeoutAction = "deny"
)

func (a TimeoutAction) normalized() TimeoutAction {
	if a == TimeoutDeny {
		return TimeoutDeny
	}
	return TimeoutAllow
}

// Defaults for the automatic timeout settings when enabled.
const (
	DefaultAutoHandbackAfter   = 30 * time.Second
	DefaultHandoffAutoTimeout  = 30 * time.Second
	DefaultApprovalAutoTimeout = 30 * time.Second
)

const (
	autoHandbackNote = "The person stopped using the phone, so Pinky handed control back automatically."
	autoDeclineNote  = "No answer in time; Pinky declined the handoff automatically."
)

// AutoTimeouts are the global automatic hand-back and approval timeout
// choices from Settings › Safety › Protections. The zero value keeps the
// old behavior: both automatic modes are off, and their delays and actions
// default to 30 s and Allow.
type AutoTimeouts struct {
	// AutoHandback hands a phone back to the agent once the person stops
	// using it for AutoHandbackAfter.
	AutoHandback      bool
	AutoHandbackAfter time.Duration
	// AutoHandbackAction is what the idle timer does: TimeoutAllow hands
	// control back; TimeoutDeny refuses a waiting handoff and keeps manual
	// control.
	AutoHandbackAction TimeoutAction
	// HandoffAfter and HandoffAction govern a phone_handoff waiting for the
	// person while AutoHandback is on. Off, a handoff keeps Options.HandoffTimeout
	// (15 min) and times out with Deny.
	HandoffAfter  time.Duration
	HandoffAction TimeoutAction
	// ApprovalAutoTimeout handles non-handoff approval cards when nobody
	// answers: after ApprovalAutoTimeoutAfter, with ApprovalAutoTimeoutAction.
	ApprovalAutoTimeout       bool
	ApprovalAutoTimeoutAfter  time.Duration
	ApprovalAutoTimeoutAction TimeoutAction
}

// DefaultAutoTimeouts are the defaults for the automatic timeout settings.
func DefaultAutoTimeouts() AutoTimeouts {
	return AutoTimeouts{
		AutoHandbackAfter:         DefaultAutoHandbackAfter,
		AutoHandbackAction:        TimeoutAllow,
		HandoffAfter:              DefaultHandoffAutoTimeout,
		HandoffAction:             TimeoutAllow,
		ApprovalAutoTimeoutAfter:  DefaultApprovalAutoTimeout,
		ApprovalAutoTimeoutAction: TimeoutAllow,
	}
}

func (t AutoTimeouts) normalized() AutoTimeouts {
	set := func(d *time.Duration, v time.Duration) {
		if *d <= 0 {
			*d = v
		}
	}
	set(&t.AutoHandbackAfter, DefaultAutoHandbackAfter)
	set(&t.HandoffAfter, DefaultHandoffAutoTimeout)
	set(&t.ApprovalAutoTimeoutAfter, DefaultApprovalAutoTimeout)
	t.AutoHandbackAction = t.AutoHandbackAction.normalized()
	t.HandoffAction = t.HandoffAction.normalized()
	t.ApprovalAutoTimeoutAction = t.ApprovalAutoTimeoutAction.normalized()
	return t
}

// AutoTimeouts returns the automatic hand-back and approval timeout settings
// in force.
func (g *Gateway) AutoTimeouts() AutoTimeouts {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.auto
}

// SetAutoTimeouts applies Settings › Safety › Protections' automatic
// hand-back and approval timeout choices at once. Running idle timers restart
// with the new delay (or stop when turned off), and open approvals are
// re-timed to the new choices; turning automatic approve off makes every
// open card fall back to Deny at its normal timeout, so a card already open
// never gets allowed after the switch is off.
func (g *Gateway) SetAutoTimeouts(t AutoTimeouts) {
	t = t.normalized()
	g.mu.Lock()
	old := g.auto
	if old == t {
		g.mu.Unlock()
		return
	}
	g.auto = t
	handbackChanged := old.AutoHandback != t.AutoHandback ||
		old.AutoHandbackAfter != t.AutoHandbackAfter || old.AutoHandbackAction != t.AutoHandbackAction
	if handbackChanged {
		for _, d := range g.devices {
			if t.AutoHandback {
				g.resetAutoHandbackLocked(d)
			} else {
				g.cancelAutoHandbackLocked(d)
			}
		}
	}
	// Only a change to this card's policy restarts its countdown. Give
	// existing cards the full delay from opting in, even if they are old.
	handoffChanged := old.AutoHandback != t.AutoHandback ||
		old.HandoffAfter != t.HandoffAfter || old.HandoffAction != t.HandoffAction
	approvalChanged := old.ApprovalAutoTimeout != t.ApprovalAutoTimeout ||
		old.ApprovalAutoTimeoutAfter != t.ApprovalAutoTimeoutAfter ||
		old.ApprovalAutoTimeoutAction != t.ApprovalAutoTimeoutAction
	now := time.Now()
	for _, info := range g.approvals.List(false) {
		if info.Kind == approval.KindHandoff && !handoffChanged || info.Kind != approval.KindHandoff && !approvalChanged {
			continue
		}
		timeout, decision, auto := g.approvalPolicyLocked(info.Kind)
		start := info.Created
		if auto {
			start = now
		}
		g.approvals.Retime(info.ID, start.Add(timeout), decision, auto)
	}
	g.mu.Unlock()
	g.emit(Event{Kind: EventNeeds})
	g.emit(Event{Kind: EventDevices})
}

func timeoutDecision(a TimeoutAction) approval.Decision {
	if a.normalized() == TimeoutDeny {
		return approval.Deny
	}
	return approval.AllowOnce
}

// approvalPolicyLocked returns the timeout, timeout decision and whether an
// automatic setting chose them for an approval of kind. Callers hold g.mu.
func (g *Gateway) approvalPolicyLocked(kind approval.Kind) (time.Duration, approval.Decision, bool) {
	if kind == approval.KindHandoff {
		if g.auto.AutoHandback {
			return g.auto.HandoffAfter, timeoutDecision(g.auto.HandoffAction), true
		}
		return g.opt.HandoffTimeout, approval.Deny, false
	}
	if g.auto.ApprovalAutoTimeout {
		return g.auto.ApprovalAutoTimeoutAfter, timeoutDecision(g.auto.ApprovalAutoTimeoutAction), true
	}
	switch kind {
	case approval.KindAgent, approval.KindAfterStop:
		return g.newAgentTimeout(), approval.Deny, false
	}
	return g.opt.ApprovalTimeout, approval.Deny, false
}

// openApproval opens an approval with the timeout and timeout decision of
// the current automatic timeout settings.
func (g *Gateway) openApproval(req approval.Request) approval.Info {
	g.mu.Lock()
	defer g.mu.Unlock()
	req.Timeout, req.TimeoutDecision, req.AutoTimeout = g.approvalPolicyLocked(req.Kind)
	info := g.approvals.Open(req)
	// The policy may have changed while the caller was building the card.
	// Serialize this check with SetFullTrust so neither misses the other.
	if req.Kind == approval.KindAction && g.policy.FullTrust() {
		g.resolveTrustedActionLocked(info)
	}
	return info
}

// openApprovalOnce is openApproval for an approval that reuses a matching
// open or decided card.
func (g *Gateway) openApprovalOnce(req approval.Request) approval.Info {
	g.mu.Lock()
	defer g.mu.Unlock()
	req.Timeout, req.TimeoutDecision, req.AutoTimeout = g.approvalPolicyLocked(req.Kind)
	return g.approvals.OpenOnce(req)
}

// autoEligibleLocked reports whether d may have a pending automatic
// hand-back: online, with an active foreground lease and the person in
// control. Callers hold g.mu.
func (g *Gateway) autoEligibleLocked(d *device) bool {
	l := d.lease
	return g.auto.AutoHandback && d.person && d.online && d.dev != nil && !g.paused[d.id] &&
		l != nil && !l.ended && !l.background()
}

// cancelAutoHandbackLocked stops a pending automatic hand-back and
// invalidates its callback. Callers hold g.mu.
func (g *Gateway) cancelAutoHandbackLocked(d *device) {
	if d.autoBackTimer != nil {
		d.autoBackTimer.Stop()
		d.autoBackTimer = nil
	}
	d.autoBackGen++
}

// resetAutoHandbackLocked restarts the automatic hand-back countdown for d,
// or cancels it when d is not eligible. Callers hold g.mu.
func (g *Gateway) resetAutoHandbackLocked(d *device) {
	g.cancelAutoHandbackLocked(d)
	if !g.autoEligibleLocked(d) {
		return
	}
	l := d.lease
	gen, leaseID, id := d.autoBackGen, l.id, d.id
	d.autoBackTimer = time.AfterFunc(g.auto.AutoHandbackAfter, func() {
		g.autoHandbackFired(id, d, gen, leaseID)
	})
}

// autoHandbackFired runs an idle timer: with Allow it hands control back
// (the same state change as HandBack); with Deny it refuses any waiting
// handoff and keeps manual control.
func (g *Gateway) autoHandbackFired(id string, d *device, gen uint64, leaseID string) {
	g.mu.Lock()
	if g.devices[id] != d || d.autoBackGen != gen || !g.autoEligibleLocked(d) || d.lease.id != leaseID {
		g.mu.Unlock()
		return
	}
	l := d.lease
	if g.auto.AutoHandbackAction.normalized() == TimeoutDeny {
		var handoffs []string
		for _, info := range g.approvals.List(false) {
			if info.Binding.Lease == l.id && info.Kind == approval.KindHandoff &&
				g.answerHandoffLocked(l, info.ID, approval.Deny, autoDeclineNote, true) == nil {
				handoffs = append(handoffs, info.ID)
			}
		}
		g.cancelAutoHandbackLocked(d)
		g.mu.Unlock()
		g.recordHandoffAnswers(handoffs)
		return
	}
	// An explicit or timed-out Deny already waiting for the agent wins over
	// the idle hand-back.
	if l.answer != nil && l.answer.declined {
		g.cancelAutoHandbackLocked(d)
		g.mu.Unlock()
		return
	}
	l, handoffs := g.handBackLocked(d, autoHandbackNote, true)
	g.mu.Unlock()
	g.recordHandoffAnswers(handoffs)
	g.emit(Event{Kind: EventDevices, DeviceID: d.id})
	if l != nil {
		g.emit(Event{Kind: EventTasks, DeviceID: d.id, TaskID: l.task.id})
	}
}

// agentTimedOut applies an automatic Allow to an agent's first connection:
// as when the person clicks Allow, the agent is allowed from now on and its
// other open first-connection cards are answered too.
func (g *Gateway) agentTimedOut(info approval.Info) {
	if !info.Decision.Allows() {
		return
	}
	g.allowAgent(AgentInfo{Name: info.Agent})
	for _, o := range g.approvals.List(false) {
		if o.ID != info.ID && o.Kind == approval.KindAgent && o.Agent == info.Agent {
			_ = g.decide(o.ID, info.Decision, info.Note)
		}
	}
}

// handoffTimedOut applies a handoff timeout while automatic hand-back is
// on: an Allow clears the person's takeover and quiet state (as HandBack
// does) while keeping the lease alive, and the answer waits for the next
// phone_handoff if no call picked it up; a Deny keeps manual control. The
// old 15 min handoff timeout (automatic hand-back off) only wakes the
// waiting call with Deny and needs nothing here.
func (g *Gateway) handoffTimedOut(info approval.Info) {
	if !info.AutoTimeout && !info.Decision.Allows() {
		return
	}
	allows := info.Decision.Allows()
	g.mu.Lock()
	d := g.devices[info.Binding.Device]
	if d == nil {
		g.mu.Unlock()
		return
	}
	l := d.lease
	if l == nil || l.ended || l.id != info.Binding.Lease {
		g.mu.Unlock()
		return
	}
	// Input can arrive before the timer decides but while takeOver is
	// still resetting it. Withdraw before Wait can collect that decision.
	if d.person && d.inputAt.After(info.ArmedAt) {
		g.approvals.Withdraw(info.ID, reasonTookOver)
		g.quietLocked(d, quietHandoff, false)
		g.mu.Unlock()
		return
	}
	if allows && l.answer != nil && l.answer.declined {
		g.cancelAutoHandbackLocked(d)
		g.mu.Unlock()
		return
	}
	g.cancelAutoHandbackLocked(d)
	var taskChanged bool
	if allows {
		d.person, d.personInput = false, false
		g.inputLocked(d)
		g.quietLocked(d, quietPerson|quietHandoff, false)
		g.noteWorkLocked(d)
		if l.task.ended.IsZero() && l.task.state != TaskWorking {
			l.task.state = TaskWorking
			g.recordTaskLocked(l.task)
			taskChanged = true
		}
	} else {
		g.quietLocked(d, quietHandoff, false)
	}
	if l.answer == nil {
		l.answer = &handoffAnswer{id: info.ID, declined: !allows, auto: allows, note: info.Note}
	}
	l.lastUsed = time.Now()
	g.wakeLocked(d)
	taskID := l.task.id
	g.mu.Unlock()
	g.emit(Event{Kind: EventDevices, DeviceID: d.id})
	if taskChanged {
		g.emit(Event{Kind: EventTasks, DeviceID: d.id, TaskID: taskID})
	}
}
