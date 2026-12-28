package gateway

import (
	"context"

	"github.com/DIYgod/pinky/internal/approval"
)

type trustKey struct{}

// A decision may already be out of the approval center while its call
// re-reads the phone. Never reuse that work across a revocation, even if
// Full trust has since been turned on again.
func (g *Gateway) trustRevoked(ctx context.Context) bool {
	gen, ok := ctx.Value(trustKey{}).(uint64)
	return ok && gen != g.trustRevocations.Load()
}

func trustEndedResult() *Result {
	return statusResult(StatusDenied, "Full trust ended while this call was pending. Check the phone before trying again.")
}

const (
	// reasonFullTrust withdraws a first-connection card when Full trust in
	// agents turns on, without approving the agent for later connections.
	reasonFullTrust = "full_trust"
	// fullTrustAllowNote explains an approval that Full trust allowed. Turning
	// Full trust off withdraws any such decision no call picked up yet.
	fullTrustAllowNote = "Full trust in agents is on, so Pinky allowed this automatically."
)

// FullTrust reports whether Full trust in agents is on.
func (g *Gateway) FullTrust() bool { return g.policy.FullTrust() }

// SetFullTrust turns Full trust in agents on or off for the policy and the
// gateway at once. Turning it on releases open ordinary risk approvals and
// withdraws first-connection cards without remembering the agents as
// approved; turning it off withdraws the automatic Full trust allowances and
// ends leases of agents that were never approved, so they must ask again.
// Stop, takeover, locked phones, handoffs, agent questions and After Stop
// confirmations are left alone.
func (g *Gateway) SetFullTrust(on bool) {
	type goneApproval struct {
		info   approval.Info
		status string
	}
	var gone []goneApproval
	g.mu.Lock()
	wasOn := g.policy.FullTrust()
	g.policy.SetFullTrust(on)
	if wasOn && !on {
		g.trustRevocations.Add(1)
	}
	if on {
		for _, info := range g.approvals.List(false) {
			switch info.Kind {
			case approval.KindAgent:
				g.approvals.Withdraw(info.ID, reasonFullTrust)
			case approval.KindAction:
				if reason := g.resolveTrustedActionLocked(info); reason != "" {
					gone = append(gone, goneApproval{info, withdrawnStepStatus(reason)})
				}
			}
		}
	} else {
		// An automatic allowance that no call picked up must not outlive
		// Full trust.
		for _, info := range g.approvals.List(true) {
			if info.State == approval.Decided && info.PolicyAllowed {
				g.approvals.Withdraw(info.ID, "full trust ended")
				gone = append(gone, goneApproval{info, string(StatusDenied)})
			}
		}
		// Agents that connected during Full trust were never approved: their
		// leases end here, and phone_connect asks the person again.
		for _, d := range g.devices {
			l := d.lease
			if l == nil || l.ended || g.opt.TrustNewAgents || l.session.agent.Trusted {
				continue
			}
			if st, ok := g.agents[l.session.agent.Name]; ok && st.approved {
				continue
			}
			g.endLeaseLocked(l, OutcomeDisconnected, "")
		}
	}
	g.mu.Unlock()
	for _, x := range gone {
		g.closePendingSteps([]approval.Info{x.info}, x.status)
	}
	g.emit(Event{Kind: EventDevices})
	g.emit(Event{Kind: EventTasks})
	g.emit(Event{Kind: EventNeeds})
}

// resolveTrustedActionLocked handles both an existing card and one being
// opened while the switch changes. Return the reason if it was withdrawn.
func (g *Gateway) resolveTrustedActionLocked(info approval.Info) string {
	d := g.devices[info.Binding.Device]
	var reason string
	switch {
	case d == nil || d.lease == nil || d.lease.id != info.Binding.Lease:
		reason = OutcomeStopped
	case d.lease.ended:
		reason = d.lease.endedBy
		if reason == "" {
			reason = OutcomeStopped
		}
	case d.person:
		reason = reasonTookOver
	case g.paused[d.id]:
		reason = OutcomePaused
	case !d.online || d.dev == nil:
		reason = reasonFullTrust
	default:
		_ = g.approvals.AllowByPolicy(info.ID, fullTrustAllowNote)
		return ""
	}
	g.approvals.Withdraw(info.ID, reason)
	return reason
}

func withdrawnStepStatus(reason string) string {
	switch reason {
	case reasonTookOver:
		return string(StatusTookOver)
	case OutcomePaused:
		return string(StatusPaused)
	case OutcomeStopped:
		return string(StatusStopped)
	}
	return string(StatusDenied)
}
