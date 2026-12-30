package gateway

import (
	"context"
	"strings"
	"testing"
	"time"
)

// TestAnswerToAnotherHandoff: an answer nobody collected goes to the
// agent's next handoff, which may ask for something else: the result then
// says which request it answers and that the person never saw the new one,
// whether or not the approval center still keeps the answer. One that asks
// for the same, or comes with the approval_id, reads as ever.
func TestAnswerToAnotherHandoff(t *testing.T) {
	ctx := context.Background()
	const signIn, address = "Please sign in to Dinely", "Please enter the delivery address"
	const says = "This answers your earlier request, “" + signIn + "”."
	for _, c := range []struct {
		name            string
		forget, decline bool
		reason          string
		withID          bool
		want            bool
	}{
		{"kept", false, false, address, false, true},
		{"forgotten", true, false, address, false, true},
		{"declined", false, true, address, false, true},
		{"declined and forgotten", true, true, address, false, true},
		{"the same request", false, false, signIn, false, false},
		{"the same request, forgotten", true, false, signIn, false, false},
		{"with the approval_id", false, false, "Sign in, please", true, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			g, _ := newTestGateway(t, func(o *Options) {
				o.MaxBlock = 50 * time.Millisecond
				o.ApprovalTimeout = time.Minute
				if c.forget {
					o.ApprovalTimeout = 200 * time.Millisecond // an answer is kept as long
				}
			})
			s := g.OpenSession(agent)
			t.Cleanup(s.CloseNow)
			mustStatus(t, s.Connect(ctx, ConnectRequest{Task: "Lunch"}), StatusSettled)
			first := s.Handoff(ctx, HandoffRequest{Reason: signIn})
			mustStatus(t, first, StatusPending)
			want := StatusSettled
			if c.decline {
				want = StatusDenied
				if err := g.Decide(first.ApprovalID, "deny", "not now"); err != nil {
					t.Fatal(err)
				}
			} else if err := g.HandBack("pixel", "signed in"); err != nil {
				t.Fatal(err)
			}
			if c.forget {
				forgotten(t, g, first.ApprovalID)
			}
			req := HandoffRequest{Reason: c.reason}
			if c.withID {
				req.ApprovalID = first.ApprovalID
			}
			res := s.Handoff(ctx, req)
			mustStatus(t, res, want)
			if got := strings.HasPrefix(res.Message, says) && strings.Contains(res.Message, "has not seen this new one"); got != c.want {
				t.Errorf("message %q; want it to name the earlier request: %v", res.Message, c.want)
			}
			if c.want {
				// Asking again reaches the person.
				mustStatus(t, s.Handoff(ctx, HandoffRequest{Reason: c.reason}), StatusPending)
			}
		})
	}
}
