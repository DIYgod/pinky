package companion

import (
	"context"
	"errors"
	"os"
	"time"
)

// Slow is a request the app took unusually long to answer, or never did.
// A phone that freezes the app in the background shows this way: the
// connection stays open and nothing answers until the phone wakes the app
// (Samsung, GitHub issue #489). It holds nothing of the phone's screen.
type Slow struct {
	Cmd string // the first command that waited, such as "tree"
	// Waited is the time without an answer, over every request in a row
	// that got none.
	Waited   time.Duration
	Answered bool // the app then answered; else the client gave up on it
}

// slowAfter is how long a wait must be to tell. Trees take 30 ms to a few
// seconds. A variable for tests.
var slowAfter = 10 * time.Second

// silenceGap is the longest pause between two unanswered requests that
// still count as one wait: the app may have been fine meanwhile.
const silenceGap = 5 * time.Second

// silence is a run of requests that got no answer in time.
type silence struct {
	cmd      string
	from, to time.Time // from is zero while there is none
}

// noteLocked follows how long the app leaves requests unanswered. Only
// silence counts: a connection that ends at once means the service is off,
// not frozen.
func (c *Client) noteLocked(ctx context.Context, cmd string, start time.Time, usual time.Duration, err error) {
	now := time.Now()
	own := min(usual, now.Sub(start)) // the command's own time, as far as it got
	if c.silent.from.IsZero() || start.Sub(c.silent.to) > silenceGap {
		c.gaveUpLocked()
		c.silent = silence{cmd: cmd, from: start}
	}
	c.silent.from = c.silent.from.Add(own)
	c.silent.to = now
	var answer *Error
	switch {
	case err == nil || errors.As(err, &answer):
		s := c.silent
		c.silent = silence{}
		c.tellSlow(s, true)
	case ctx.Err() != nil || errors.Is(err, os.ErrDeadlineExceeded):
		// No answer yet: the next request may get one.
	default:
		c.gaveUpLocked()
	}
}

// gaveUpLocked ends a silence without an answer.
func (c *Client) gaveUpLocked() {
	s := c.silent
	c.silent = silence{}
	if !s.from.IsZero() {
		c.tellSlow(s, false)
	}
}

func (c *Client) tellSlow(s silence, answered bool) {
	if waited := s.to.Sub(s.from); waited >= slowAfter && c.OnSlow != nil {
		c.OnSlow(Slow{Cmd: s.cmd, Waited: waited, Answered: answered})
	}
}
