package companion

import (
	"context"
	"testing"
	"time"

	"github.com/DIYgod/pinky/internal/screen"
)

// slowClient is a client whose phone answers set_text only when told to, and
// what OnSlow heard.
func slowClient(t *testing.T) (*fakePhone, *Client, *[]Slow) {
	t.Helper()
	old := slowAfter
	slowAfter = 200 * time.Millisecond
	t.Cleanup(func() { slowAfter = old })
	p, c := readyClient(t)
	heard := &[]Slow{}
	c.OnSlow = func(s Slow) { *heard = append(*heard, s) } // under c.mu, on the caller's goroutine
	return p, c, heard
}

func typeWithin(t *testing.T, c *Client, d time.Duration) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), d)
	defer cancel()
	_, err := c.SetText(ctx, Target{}, "x", SetTextOptions{})
	return err
}

func TestSlowAnswer(t *testing.T) {
	p, c, heard := slowClient(t)
	if err := typeWithin(t, c, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if len(*heard) != 0 {
		t.Fatalf("a quick answer reads as slow: %+v", *heard)
	}
	p.setText = func(map[string]any) (any, *Error) {
		time.Sleep(300 * time.Millisecond)
		return map[string]any{}, nil
	}
	if err := typeWithin(t, c, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if h := *heard; len(h) != 1 || !h[0].Answered || h[0].Cmd != "set_text" || h[0].Waited < 300*time.Millisecond {
		t.Fatalf("heard %+v, want one answer after 300 ms", h)
	}
}

// TestSlowAcrossRequests: requests that ran out of time one after another
// and then an answer are one wait, as when a frozen app outlasts a request.
func TestSlowAcrossRequests(t *testing.T) {
	p, c, heard := slowClient(t)
	p.setText = func(map[string]any) (any, *Error) { time.Sleep(time.Second); return nil, nil }
	for range 3 {
		if err := typeWithin(t, c, 100*time.Millisecond); err == nil {
			t.Fatal("an answer from a frozen app")
		}
	}
	if len(*heard) != 0 {
		t.Fatalf("heard %+v before the wait ended", *heard)
	}
	if _, err := c.Ping(t.Context()); err != nil {
		t.Fatal(err)
	}
	if h := *heard; len(h) != 1 || !h[0].Answered || h[0].Waited < 300*time.Millisecond {
		t.Fatalf("heard %+v, want one wait of 300 ms", h)
	}
}

// TestSlowGivenUp: closing the client ends a wait that got no answer.
func TestSlowGivenUp(t *testing.T) {
	p, c, heard := slowClient(t)
	p.setText = func(map[string]any) (any, *Error) { time.Sleep(time.Second); return nil, nil }
	if err := typeWithin(t, c, 250*time.Millisecond); err == nil {
		t.Fatal("an answer from a frozen app")
	}
	_ = c.Close()
	if h := *heard; len(h) != 1 || h[0].Answered || h[0].Waited < 200*time.Millisecond {
		t.Fatalf("heard %+v, want one wait without an answer", h)
	}
}

// TestNotSlow: a long gesture's own time, a service that is off, and an idle
// stretch between a cancelled request and the next are no waits.
func TestNotSlow(t *testing.T) {
	p, c, heard := slowClient(t)
	p.input = func(map[string]any) *Error { time.Sleep(300 * time.Millisecond); return nil }
	c.mu.Lock()
	err := c.callLocked(t.Context(), 5*time.Second, 300*time.Millisecond, "gesture", nil, nil)
	c.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	p.setText = func(map[string]any) (any, *Error) { time.Sleep(time.Second); return nil, nil }
	_ = typeWithin(t, c, 50*time.Millisecond)
	c.mu.Lock()
	c.silent.from, c.silent.to = c.silent.from.Add(-time.Hour), c.silent.to.Add(-time.Hour)
	c.mu.Unlock()
	if _, err := c.Ping(t.Context()); err != nil {
		t.Fatal(err)
	}
	p.mu.Lock()
	p.deaf = true
	p.mu.Unlock()
	_ = c.Close()
	if _, err := c.Ping(t.Context()); err == nil {
		t.Fatal("a ping of a service that is off")
	}
	_ = c.Close()
	if len(*heard) != 0 {
		t.Fatalf("heard %+v", *heard)
	}
}

// TestNotSlowGestureAfterACancel: a gesture's own time is no wait either when
// it goes on a silence that a cancelled request began.
func TestNotSlowGestureAfterACancel(t *testing.T) {
	p, c, heard := slowClient(t)
	p.setText = func(map[string]any) (any, *Error) { time.Sleep(time.Second); return nil, nil }
	p.input = func(map[string]any) *Error { time.Sleep(300 * time.Millisecond); return nil }
	if err := typeWithin(t, c, 20*time.Millisecond); err == nil {
		t.Fatal("the request was not cancelled")
	}
	if err := c.Gesture(t.Context(), 0, Stroke{Points: []screen.Point{{X: 1, Y: 1}}, Duration: 300 * time.Millisecond}); err != nil {
		t.Fatal(err)
	}
	if len(*heard) != 0 {
		t.Fatalf("heard %+v", *heard)
	}
}

// TestSlowInput: a gesture or an overlay display that a frozen app leaves
// unanswered is a wait: the slack in its limit is not its own time.
func TestSlowInput(t *testing.T) {
	old := overlayOwnWait
	overlayOwnWait = 50 * time.Millisecond
	t.Cleanup(func() { overlayOwnWait = old })
	pts := []screen.Point{{X: 1, Y: 1}}
	for name, call := range map[string]func(context.Context, *Client) error{
		"gesture": func(ctx context.Context, c *Client) error {
			return c.Gesture(ctx, 0, Stroke{Points: pts, Duration: 50 * time.Millisecond})
		},
		"segments": func(ctx context.Context, c *Client) error {
			return c.Segments(ctx, 0, []Segment{{Points: pts, Duration: 50 * time.Millisecond}}, SegmentOptions{})
		},
		"overlay display": func(ctx context.Context, c *Client) error {
			_, err := c.OpenOverlayDisplay(ctx, 1080, 2400, 420)
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			p, c, heard := slowClient(t)
			p.input = func(map[string]any) *Error { time.Sleep(time.Second); return nil }
			p.overlay = func(map[string]any) (any, *Error) { time.Sleep(time.Second); return nil, nil }
			ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
			defer cancel()
			if err := call(ctx, c); err == nil {
				t.Fatal("an answer from a frozen app")
			}
			_ = c.Close()
			if h := *heard; len(h) != 1 || h[0].Answered || h[0].Waited < 200*time.Millisecond {
				t.Fatalf("heard %+v, want one wait without an answer", h)
			}
		})
	}
}
