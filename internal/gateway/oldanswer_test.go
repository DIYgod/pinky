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

// TestDroppedAnswer: once the person took over again, an answer nobody
// collected is no hand-back any more, whether or not the approval center
// still keeps it: the next handoff asks them, for the same or something
// else. Its approval_id still gets it.
func TestDroppedAnswer(t *testing.T) {
	ctx := context.Background()
	for _, reason := range []string{"Sign in", "Enter the delivery address"} {
		for _, forget := range []bool{false, true} {
			g, _ := newTestGateway(t, func(o *Options) {
				o.MaxBlock = 20 * time.Millisecond
				if forget {
					o.ApprovalTimeout = 60 * time.Millisecond
				}
			})
			s, _ := connect(t, g, "Lunch")
			first := s.Handoff(ctx, HandoffRequest{Reason: "Sign in"})
			mustStatus(t, first, StatusPending)
			if err := g.HandBack("pixel", "signed in"); err != nil {
				t.Fatal(err)
			}
			if forget {
				forgotten(t, g, first.ApprovalID)
			}
			if err := g.PersonTouched("pixel"); err != nil {
				t.Fatal(err)
			}
			r := s.Handoff(ctx, HandoffRequest{Reason: reason})
			if r.Status != StatusPending || r.Note != "" || r.ApprovalID == first.ApprovalID {
				t.Errorf("%q, forgotten %v: status %q, note %q, message %q; want a new request", reason, forget, r.Status, r.Note, r.Message)
			}
			if !forget {
				old := s.Handoff(ctx, HandoffRequest{Call: Call{ApprovalID: first.ApprovalID}, Reason: "Sign in"})
				if old.Status != StatusSettled || old.Note != "signed in" {
					t.Errorf("with the old approval_id: %q, note %q", old.Status, old.Note)
				}
			}
		}
	}
}

// TestHandBackBeforeAnyHandoff: a hand-back while no handoff was open goes
// to the next one, which says that the person never saw what it asks for.
func TestHandBackBeforeAnyHandoff(t *testing.T) {
	ctx := context.Background()
	g, _ := newTestGateway(t, func(o *Options) { o.MaxBlock = 20 * time.Millisecond })
	s, _ := connect(t, g, "Lunch")
	if err := g.PersonTouched("pixel"); err != nil {
		t.Fatal(err)
	}
	if err := g.HandBack("pixel", "all yours"); err != nil {
		t.Fatal(err)
	}
	r := s.Handoff(ctx, HandoffRequest{Reason: "Enter the delivery address"})
	if r.Status != StatusSettled || r.Note != "all yours" || !strings.Contains(r.Message, "have not seen it") {
		t.Fatalf("status %q, note %q, message %q", r.Status, r.Note, r.Message)
	}
	mustStatus(t, s.Handoff(ctx, HandoffRequest{Reason: "Enter the delivery address"}), StatusPending)
}

// TestHandoffWithoutAnswer: nobody declined a handoff that ran out of time.
func TestHandoffWithoutAnswer(t *testing.T) {
	ctx := context.Background()
	g, _ := newTestGateway(t, func(o *Options) { o.MaxBlock = 5 * time.Second; o.HandoffTimeout = 50 * time.Millisecond })
	s, _ := connect(t, g, "Lunch")
	r := s.Handoff(ctx, HandoffRequest{Reason: "Sign in"})
	if r.Status != StatusDenied || !strings.HasPrefix(r.Note, "No answer") || r.Message != "The handoff ended without an answer." {
		t.Fatalf("status %q, note %q, message %q", r.Status, r.Note, r.Message)
	}
}
