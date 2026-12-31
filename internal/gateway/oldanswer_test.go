package gateway

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/DIYgod/pinky/internal/approval"
)

// TestAnswerToAnotherHandoff: an answer nobody collected goes to the
// agent's next handoff, which may ask for something else: the result then
// says which request it answers and that the person never saw the new one,
// whether or not the approval center still keeps the answer. One that asks
// for the same, or comes with the approval_id, reads as ever.
func TestAnswerToAnotherHandoff(t *testing.T) {
	ctx := context.Background()
	const signIn, address = "Please sign in to Dinely", "Please enter the delivery address"
	const says = "This is about your earlier request, “" + signIn + "”."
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
// collected, or a handoff that ran out of time, is over, whether or not the
// approval center still kept it: the next handoff asks them, with its old
// approval_id too, and nothing of the old one holds the phone afterwards.
func TestDroppedAnswer(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		name, reason            string
		forget, timeout, withID bool
	}{
		{name: "the same request", reason: "Sign in"},
		{name: "another request", reason: "Enter the delivery address"},
		{name: "with the old approval_id", reason: "Sign in", withID: true},
		{name: "forgotten", reason: "Enter the delivery address", forget: true},
		{name: "timed out", reason: "Enter the delivery address", timeout: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			g, _ := newTestGateway(t, func(o *Options) {
				o.MaxBlock = 20 * time.Millisecond
				o.ApprovalTimeout = time.Minute // an answer is kept as long
				if c.forget {
					o.ApprovalTimeout = 60 * time.Millisecond
				}
				if c.timeout {
					o.HandoffTimeout = 60 * time.Millisecond
				}
			})
			s, _ := connect(t, g, "Lunch")
			first := s.Handoff(ctx, HandoffRequest{Reason: "Sign in"})
			mustStatus(t, first, StatusPending)
			if c.timeout {
				waitUntil(t, "the handoff to run out of time", func() bool { return len(g.approvals.List(false)) == 0 })
			} else if err := g.HandBack("pixel", "signed in"); err != nil {
				t.Fatal(err)
			}
			if c.forget {
				forgotten(t, g, first.ApprovalID)
			}
			if err := g.PersonTouched("pixel"); err != nil {
				t.Fatal(err)
			}
			if c.timeout {
				g.opt.HandoffTimeout = time.Minute
			}
			req := HandoffRequest{Reason: c.reason}
			if c.withID {
				req.ApprovalID = first.ApprovalID
			}
			next := s.Handoff(ctx, req)
			if next.Status != StatusPending || next.Note != "" || next.ApprovalID == first.ApprovalID {
				t.Fatalf("status %q, note %q, message %q; want a new request", next.Status, next.Note, next.Message)
			}
			if err := g.HandBack("pixel", "done"); err != nil {
				t.Fatal(err)
			}
			got := s.Handoff(ctx, HandoffRequest{Call: Call{ApprovalID: next.ApprovalID}, Reason: c.reason})
			if got.Status != StatusSettled || got.Note != "done" {
				t.Fatalf("status %q, note %q, message %q", got.Status, got.Note, got.Message)
			}
			if info, busy := g.approvals.Busy("pixel"); busy {
				t.Fatalf("%q still holds the phone", info.Title)
			}
			mustStatus(t, s.Act(ctx, Call{}, Action{Tool: "launch", App: "Dinely"}), StatusSettled)
		})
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
	if r.Status != StatusSettled || r.Note != "all yours" || !strings.Contains(r.Message, "has not seen it") {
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

// TestTakeOverRightAfterHandBack: the person hands back and touches the
// phone again at once, while the agent's call waits. The call says that
// they took over, or that they handed back when it was quicker, never that
// the request was refused; the step shows their answer either way.
func TestTakeOverRightAfterHandBack(t *testing.T) {
	ctx := context.Background()
	g, _ := newTestGateway(t, func(o *Options) { o.MaxBlock = 5 * time.Second })
	s, _ := connect(t, g, "Lunch")
	for range 20 {
		res := make(chan *Result, 1)
		go func() { res <- s.Handoff(ctx, HandoffRequest{Reason: "Sign in"}) }()
		waitUntil(t, "the handoff to open", func() bool { return len(g.approvals.List(false)) == 1 })
		if err := g.HandBack("pixel", "signed in"); err != nil {
			t.Fatal(err)
		}
		if err := g.PersonTouched("pixel"); err != nil {
			t.Fatal(err)
		}
		r := <-res
		if r.Status != StatusTookOver && (r.Status != StatusSettled || r.Note != "signed in") {
			t.Fatalf("status %q, note %q, message %q", r.Status, r.Note, r.Message)
		}
		if err := g.HandBack("pixel", ""); err != nil {
			t.Fatal(err)
		}
		// Goes on without that hand-back, which the next request would get.
		mustStatus(t, s.Act(ctx, Call{}, Action{Tool: "launch", App: "Dinely"}), StatusSettled)
	}
	for _, step := range handoffSteps(g) {
		if step.Status != string(StatusSettled) {
			t.Errorf("a step the person answered reads %q", step.Status)
		}
	}
}

// TestTakeOverBeforeTheAnswerIsNoted: a takeover between the person's
// answer and its note on the step does not turn the step into an expired one.
func TestTakeOverBeforeTheAnswerIsNoted(t *testing.T) {
	g, _ := newTestGateway(t, func(o *Options) { o.MaxBlock = 20 * time.Millisecond })
	s, _ := connect(t, g, "Lunch")
	first := s.Handoff(context.Background(), HandoffRequest{Reason: "Sign in"})
	mustStatus(t, first, StatusPending)
	if err := g.approvals.Decide(first.ApprovalID, approval.AllowOnce, "signed in"); err != nil { // as answerHandoff begins
		t.Fatal(err)
	}
	if err := g.PersonTouched("pixel"); err != nil {
		t.Fatal(err)
	}
	handoffStatus(t, g, StatusSettled)
}
