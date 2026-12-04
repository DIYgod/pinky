package ios

import (
	"context"
	"slices"
	"time"

	"github.com/DIYgod/pinky/internal/driver"
)

// Settling watches the display stream (docs/notes/ios.md, "Settling"). The
// phone sends a frame each 1/60 s while the screen changes and for some
// seconds after, then only an RTCP report about once a second until the
// next change. A frame's size says how much changed: a still picture makes
// frames of one size, or of a few sizes that come back in turn while the
// encoder refreshes it; motion, and the encoder refining a picture that has
// just stopped, make new sizes.
const (
	// settleQuiet is how long the picture must have held still.
	settleQuiet = 250 * time.Millisecond
	// settleMin is the least WaitSettled waits, so that a quiet stretch
	// right after the input proves nothing: a tap on a list row starts
	// moving the picture up to about 330 ms after touch-down, and over Wi-Fi
	// the first moving frame came up to 432 ms after a tap went out (525 ms
	// after a launch, while frames had paused: see settleIdle).
	settleMin = 500 * time.Millisecond
	// settleIdle is how long a stream must have sent no frame before its
	// silence counts as a phone with nothing to send rather than a network
	// holding packets back: over Wi-Fi, frames paused for up to 280 ms while
	// the picture moved.
	settleIdle = time.Second
	// settleRepeatMin is how many frames each of two windows needs before a
	// few sizes that come back in turn count as a still picture.
	settleRepeatMin = 6
)

// WaitSettled implements driver.Settler: it returns true once settleMin
// passed since the call and the picture held still for settleQuiet (see
// settleView.still).
func (d *Device) WaitSettled(ctx context.Context, limit time.Duration) (bool, error) {
	start := time.Now()
	deadline := start.Add(limit)
	for {
		m, _, err := d.live(ctx)
		if err != nil {
			return false, err
		}
		now := time.Now()
		if now.Sub(start) >= settleMin {
			if still, _ := d.settleView(m, now, now.Add(-2*settleQuiet)).still(); still {
				return true, nil
			}
		}
		if now.After(deadline) {
			return false, nil
		}
		if err := sleepCtx(ctx, 30*time.Millisecond); err != nil {
			return false, err
		}
	}
}

// settleView reads what settling looks at on m, at now, with the frames
// that came since from.
func (d *Device) settleView(m *media, now, from time.Time) settleView {
	v := m.settleView(now, from)
	d.svcMu.Lock()
	ax := d.ax
	d.svcMu.Unlock()
	if ax != nil {
		v.axAt = ax.lastChange()
	}
	return v
}

// settleView is what settling reads of the stream at one moment.
type settleView struct {
	now      time.Time
	marks    []frameMark // the frames of the last moments, dropped ones too, oldest first
	lastMark time.Time   // when the newest frame came, dropped or not; zero before any
	lastRTP  time.Time   // when the newest video packet came
	lastRTCP time.Time   // when the newest RTCP report came
	alive    bool        // the phone still sends: a packet came within 2.5 s
	needKey  bool        // the stream drops frames until a key frame comes
	axAt     time.Time   // the newest accessibility change, zero when none
}

// still reports whether the picture held still for the settleQuiet up to
// v.now, and what showed it, or why not. It held still when, in that time,
// no accessibility change came, the stream dropped no frame and waits for
// no key frame, no frame is on its way, and
//
//   - at least three frames came, all of about one size (the encoder's
//     padding and rate control vary it by up to 2% or 64 bytes);
//   - or at least settleRepeatMin came, of a few sizes that came in the
//     settleQuiet before too (repeats): the encoder refreshes some still
//     pictures in a cycle of frames, which the first rule never accepts;
//   - or none came for settleIdle and an RTCP report came after the last
//     one (idle).
//
// Frames that pause while the picture moves, as they do over Wi-Fi, or
// that the stream dropped after losing packets, never count as still.
func (v settleView) still() (bool, string) {
	from := v.now.Add(-settleQuiet)
	if v.axAt.After(from) {
		return false, "accessibility change"
	}
	if v.needKey {
		// What the screen shows is unknown until the key frame comes.
		return false, "waiting for a key frame"
	}
	if v.lastRTP.After(v.lastMark) && v.lastRTP.After(from) {
		return false, "frame on its way"
	}
	cur, lost := framesIn(v.marks, from, v.now)
	if lost {
		return false, "frames dropped"
	}
	if len(cur) == 0 {
		return v.idle()
	}
	prev, lost := framesIn(v.marks, from.Add(-settleQuiet), from)
	return stillFrames(cur, prev, lost)
}

// stillFrames reports whether the frames of one settleQuiet show a still
// picture, by the first two rules of settleView.still, given those of the
// settleQuiet before and whether the stream dropped any of them.
func stillFrames(cur, prev []frameMark, prevLost bool) (bool, string) {
	switch {
	case len(cur) < 3:
		return false, "few frames"
	case oneSize(cur):
		return true, "one size"
	case !prevLost && len(cur) >= settleRepeatMin && len(prev) >= settleRepeatMin && repeats(cur, prev):
		return true, "repeating sizes"
	}
	return false, "sizes change"
}

// idle reports whether a stream that sent no frame in the last
// settleQuiet stopped because nothing changes. The phone stops sending
// frames a few seconds after the screen stops changing, but over Wi-Fi
// frames also pause for a few hundred milliseconds while it changes. So
// the silence must have lasted settleIdle, and an RTCP report must have
// come after the last frame: a network that held packets back would have
// held the report too.
func (v settleView) idle() (bool, string) {
	switch {
	case !v.alive:
		return false, "no stream"
	case !v.lastMark.IsZero() && v.now.Sub(v.lastMark) < settleIdle,
		!v.lastRTCP.After(v.lastMark):
		return false, "frames paused"
	}
	return true, "idle"
}

// framesIn returns the frames among marks that came after from until to,
// and whether the stream dropped any in that time.
func framesIn(marks []frameMark, from, to time.Time) (fs []frameMark, lost bool) {
	for _, f := range marks {
		if !f.at.After(from) || f.at.After(to) {
			continue
		}
		if f.lost {
			lost = true
			continue
		}
		fs = append(fs, f)
	}
	return fs, lost
}

// sameSize is how far apart the sizes of frames of one still picture may
// fall.
func sameSize(n int) int { return max(64, n/50) }

// oneSize reports whether frames are all of about one size.
func oneSize(fs []frameMark) bool {
	lo, hi := fs[0].size, fs[0].size
	for _, f := range fs[1:] {
		lo, hi = min(lo, f.size), max(hi, f.size)
	}
	return hi-lo <= sameSize(lo)
}

// nearSize is how close the sizes of two frames come when the encoder
// refreshes a still picture in a cycle: they come back within a few bytes.
func nearSize(n int) int { return max(16, n/100) }

// repeats reports whether two runs of frames show the same few sizes, as
// when the encoder refreshes a still picture in a cycle of frames: each
// run's sizes fall into groups no wider than sameSize, at most half as
// many groups as frames, and every group of either run lies within
// nearSize of a group of the other. A moving picture, and one the encoder
// still refines, makes sizes that do not come back.
func repeats(a, b []frameMark) bool {
	ga, gb := sizeGroups(a), sizeGroups(b)
	return ga != nil && gb != nil && covers(ga, gb) && covers(gb, ga)
}

type sizeRange struct{ lo, hi int }

// sizeGroups sorts the sizes of frames into groups of sizes each within
// nearSize of the next. It returns nil when a group spans more than
// sameSize or there are more than half as many groups as frames.
func sizeGroups(fs []frameMark) []sizeRange {
	sizes := make([]int, len(fs))
	for i, f := range fs {
		sizes[i] = f.size
	}
	slices.Sort(sizes)
	var gs []sizeRange
	for _, s := range sizes {
		if n := len(gs); n > 0 && s-gs[n-1].hi <= nearSize(gs[n-1].hi) {
			if s-gs[n-1].lo > sameSize(gs[n-1].lo) {
				return nil
			}
			gs[n-1].hi = s
			continue
		}
		gs = append(gs, sizeRange{s, s})
	}
	if 2*len(gs) > len(fs) {
		return nil
	}
	return gs
}

// covers reports whether every group of a lies within nearSize of a group
// of b.
func covers(a, b []sizeRange) bool {
	for _, x := range a {
		if !slices.ContainsFunc(b, func(y sizeRange) bool {
			return x.lo-y.hi <= nearSize(y.hi) && y.lo-x.hi <= nearSize(x.hi)
		}) {
			return false
		}
	}
	return true
}

var _ driver.Settler = (*Device)(nil)
