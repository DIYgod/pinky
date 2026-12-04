package ios

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/DIYgod/pinky/internal/driver"
)

// TestSettleStill checks the rules of settleView.still on frames made up
// for each, read through media.settleView as WaitSettled reads them.
func TestSettleStill(t *testing.T) {
	now := time.Now()
	// stream makes a stream that brought frames of these sizes, one each
	// 16 ms up to now (a negative size is a dropped frame), and an RTCP
	// report at the time given.
	stream := func(rtcp time.Time, sizes ...int) *media {
		m := &media{started: now.Add(-time.Minute)}
		m.lastRTCP.Store(rtcp.UnixNano())
		for i, sz := range sizes {
			at := now.Add(time.Duration(i+1-len(sizes)) * 16 * time.Millisecond)
			m.frameLog = append(m.frameLog, frameMark{at: at, size: max(sz, -sz), lost: sz < 0})
			m.lastRTP.Store(at.Add(-time.Millisecond).UnixNano())
		}
		return m
	}
	rep := func(n int, sizes ...int) []int {
		var out []int
		for len(out) < n {
			out = append(out, sizes...)
		}
		return out[:n]
	}
	// Frames that stopped coming at the time given.
	stopped := func(at time.Time, rtcp time.Time) *media {
		m := stream(rtcp)
		for i := range 20 {
			m.frameLog = append(m.frameLog, frameMark{at: at.Add(time.Duration(i-19) * 16 * time.Millisecond), size: 1372})
		}
		m.lastRTP.Store(at.Add(-time.Millisecond).UnixNano())
		return m
	}
	inFlight := stream(now, rep(32, 1372)...)
	inFlight.lastRTP.Store(now.Add(-5 * time.Millisecond).UnixNano())
	inFlight.frameLog[len(inFlight.frameLog)-1].at = now.Add(-20 * time.Millisecond)
	waiting := stream(now, rep(32, 1372)...)
	waiting.rxNeedKey = true

	cases := []struct {
		name   string
		m      *media
		still  bool
		reason string
	}{
		{"idle skip frames", stream(now, rep(32, 1372, 1372, 1373)...), true, "one size"},
		{"padded still frames after motion", stream(now, rep(32, 10315, 10316, 10315, 10318)...), true, "one size"},
		// From a list scrolling over Wi-Fi (testdata/settle/wifi1/07-swipe-up).
		{"scrolling", stream(now, 10587, 10980, 9245, 9597, 9902, 9994, 10159, 5833, 9625, 6338, 5276, 4597, 4417, 3967, 10122, 5611,
			9489, 8818, 9425, 9880, 10269, 10305, 10096, 10393, 10201, 10241, 10553, 9258, 9896, 9998, 9697, 9436), false, "sizes change"},
		{"too few frames to tell", stream(now, 1372, 1372), false, "few frames"},
		{"a still picture refreshed every fourth frame", stream(now, rep(32, 1831, 1836, 1833, 1959)...), true, "repeating sizes"},
		{"a still picture refreshed in a cycle", stream(now, rep(32, 15760, 15760, 15759, 15760, 15760, 15760, 15760, 15759, 15760, 1060, 1644, 2978, 6186)...), true, "repeating sizes"},
		{"refining a picture that just stopped", stream(now, 256, 271, 307, 406, 440, 667, 892, 1092, 1537, 2878, 3844, 8311, 14085, 11103, 10554, 10350, 10317, 10343, 10304, 10299, 10296, 10297, 10302, 10300, 10297, 10298, 10301, 10298, 10299, 10300, 10296, 9800), false, "sizes change"},
		{"a frame dropped", stream(now, append(rep(31, 1372), -1372)...), false, "frames dropped"},
		{"waiting for a key frame", waiting, false, "waiting for a key frame"},
		{"a frame on its way", inFlight, false, "frame on its way"},
		{"frames paused for 300 ms", stopped(now.Add(-300*time.Millisecond), now.Add(-2*time.Second)), false, "frames paused"},
		{"frames stopped a second ago, a report since", stopped(now.Add(-1100*time.Millisecond), now.Add(-100*time.Millisecond)), true, "idle"},
		{"frames stopped a second ago, no report since", stopped(now.Add(-1100*time.Millisecond), now.Add(-1200*time.Millisecond)), false, "frames paused"},
		{"no frames for long", stream(now.Add(-500 * time.Millisecond)), true, "idle"},
	}
	for _, c := range cases {
		still, why := c.m.settleView(now, now.Add(-2*settleQuiet)).still()
		if still != c.still || why != c.reason {
			t.Errorf("%s: still %v (%s), want %v (%s)", c.name, still, why, c.still, c.reason)
		}
	}

	dead := &media{started: now.Add(-time.Minute)}
	if still, _ := dead.settleView(now, now.Add(-2*settleQuiet)).still(); still {
		t.Error("a stream that sends nothing is not still")
	}
	ax := stream(now, rep(32, 1372)...).settleView(now, now.Add(-2*settleQuiet))
	ax.axAt = now.Add(-100 * time.Millisecond)
	if still, _ := ax.still(); still {
		t.Error("an accessibility change is not still")
	}
}

// recordedTrace is a trace of the display stream around one action on a real
// phone, recorded by TestDeviceSettleTrace and turned into these lines by a
// decoder that compared each frame's picture with the one before
// (testdata/settle; docs/notes/ios.md, "Settling"). Times are milliseconds
// after the input went out:
//
//	# <action>: <when the decoded picture moved>; <where the trace ends>
//	start <when the action began, before the input went out>
//	f <ms> <size> <key frame 0|1> <change>
//	d <ms> <size>     a frame the stream dropped
//	r <ms>            an RTCP report
//	ax <ms>           an accessibility change
//
// where a frame's change is 0 when its picture showed no change, 1 when it
// changed a little (as when a scroll bar fades) and 2 when it moved.
type recordedTrace struct {
	name   string
	start  int
	events []traceEvent
}

type traceEvent struct {
	ms     int
	kind   string
	size   int
	key    bool
	change int
}

func readSettleTrace(t *testing.T, path string) recordedTrace {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	tr := recordedTrace{name: filepath.Base(filepath.Dir(path)) + "/" + strings.TrimSuffix(filepath.Base(path), ".txt")}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		w := strings.Fields(sc.Text())
		if len(w) == 0 || strings.HasPrefix(w[0], "#") {
			continue
		}
		n := make([]int, len(w))
		for i := 1; i < len(w); i++ {
			if n[i], err = strconv.Atoi(w[i]); err != nil {
				t.Fatalf("%s: %q: %v", path, sc.Text(), err)
			}
		}
		switch w[0] {
		case "start":
			tr.start = n[1]
		case "f":
			tr.events = append(tr.events, traceEvent{ms: n[1], kind: "f", size: n[2], key: n[3] == 1, change: n[4]})
		case "d":
			tr.events = append(tr.events, traceEvent{ms: n[1], kind: "d", size: n[2]})
		case "r", "ax":
			tr.events = append(tr.events, traceEvent{ms: n[1], kind: w[0]})
		default:
			t.Fatalf("%s: %q", path, sc.Text())
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return tr
}

// view is what WaitSettle would have read ms after the input went out, with
// the frames that came after from. The trace has no RTP packets, so no frame
// is ever on its way.
func (tr recordedTrace) view(base time.Time, ms int, from time.Time) settleView {
	now := base.Add(time.Duration(ms) * time.Millisecond)
	v := settleView{now: now}
	var last time.Time
	for _, e := range tr.events {
		if e.ms > ms {
			break
		}
		at := base.Add(time.Duration(e.ms) * time.Millisecond)
		switch e.kind {
		case "f", "d":
			if e.kind == "d" {
				v.needKey = true
			} else if e.key {
				v.needKey = false
			}
			v.lastMark, v.lastRTP = at, at.Add(-time.Millisecond)
			if at.After(from) {
				v.marks = append(v.marks, frameMark{at: at, size: e.size, key: e.key, lost: e.kind == "d"})
			}
		case "r":
			v.lastRTCP = at
		case "ax":
			v.axAt = at
		}
		last = at
	}
	v.alive = !last.IsZero() && now.Sub(last) < 2500*time.Millisecond
	return v
}

// replay replays WaitSettle from the moment the input went out, deciding at
// each poll by rule (settleView.decide, or oldRule), with since the moment
// the action began when live is set: how the wait would have ended, and
// when in milliseconds after the input went out (the limit when it timed
// out).
func (tr recordedTrace) replay(limit int, live bool, rule func(settleView, time.Duration, time.Time) (driver.Settle, bool)) (int, driver.Settle) {
	base := time.Unix(1e9, 0)
	var since time.Time
	if live {
		since = base.Add(time.Duration(tr.start) * time.Millisecond)
	}
	for ms := int(settleMin / time.Millisecond); ms <= limit; ms += 30 {
		now := base.Add(time.Duration(ms) * time.Millisecond)
		if st, ok := rule(tr.view(base, ms, viewFrom(now, since)), time.Duration(ms)*time.Millisecond, since); ok {
			return ms, st
		}
	}
	return limit, driver.SettleTimeout
}

// lastMove is when the decoded picture last moved after the input went
// out, or -1.
func (tr recordedTrace) lastMove() int {
	last := -1
	for _, e := range tr.events {
		if e.kind == "f" && e.change == 2 && e.ms > 0 {
			last = e.ms
		}
	}
	return last
}

// oldRule is the rule before GitHub issue #266, for comparison: the frames
// of the last settleQuiet kept one size, or none came while the stream
// lived; it never saw the frames the stream dropped.
func oldRule(v settleView, _ time.Duration, _ time.Time) (driver.Settle, bool) {
	from := v.now.Add(-settleQuiet)
	if v.axAt.After(from) {
		return driver.SettleTimeout, false
	}
	fs, _ := framesIn(v.marks, from, v.now)
	if len(fs) == 0 && v.alive || len(fs) >= 3 && oneSize(fs) {
		return driver.Settled, true
	}
	return driver.SettleTimeout, false
}

// outcome shows how a replayed wait ended.
func outcome(ms int, st driver.Settle) string {
	switch st {
	case driver.Settled:
		return fmt.Sprintf("%7d", ms)
	case driver.SettleLive:
		return fmt.Sprintf("live %d", ms)
	}
	return "timeout"
}

// TestSettleReplay replays the traces of testdata/settle, recorded on real
// phones, through WaitSettle's polling, up to the gateway's 3 s: the rule
// must never call the picture still while it moves, and none of those
// screens changes all the time.
func TestSettleReplay(t *testing.T) {
	paths, err := filepath.Glob("testdata/settle/*/*.txt")
	if err != nil || len(paths) == 0 {
		t.Fatalf("no traces: %v", err)
	}
	var b strings.Builder
	for _, p := range paths {
		tr := readSettleTrace(t, p)
		old, ost := tr.replay(3000, false, oldRule)
		got, st := tr.replay(3000, true, settleView.decide)
		fmt.Fprintf(&b, "%-32s moved until %5d  old %7s  new %7s\n", tr.name, tr.lastMove(), outcome(old, ost), outcome(got, st))
		switch st {
		case driver.SettleLive:
			t.Errorf("%s: live at %d ms", tr.name, got)
		case driver.Settled:
			for _, e := range tr.events {
				if e.kind == "f" && e.change == 2 && e.ms > got {
					t.Errorf("%s: still at %d ms, but the picture moved at %d ms", tr.name, got, e.ms)
					break
				}
			}
		}
	}
	t.Log("\n" + b.String())
}

// TestSettleLive replays made-up traces of a screen that changes all the
// time, as a video does, around a tap: none of the apps the device tests
// may open shows one. Its frames come each 16 ms, of the sizes a list
// scrolling over Wi-Fi made, in turn (testdata/settle/wifi1/07-swipe-up),
// and the tap's input began 120 ms before it went out.
func TestSettleLive(t *testing.T) {
	sizes := []int{10587, 10980, 9245, 9597, 9902, 9994, 10159, 5833, 9625, 6338, 5276, 4597, 4417, 3967, 10122, 5611,
		9489, 8818, 9425, 9880, 10269, 10305, 10096, 10393, 10201, 10241, 10553, 9258, 9896, 9998, 9697, 9436}
	// video makes the trace; edit, when set, gives the events in place of
	// each frame's.
	video := func(edit func(e traceEvent) []traceEvent) recordedTrace {
		tr := recordedTrace{name: "video", start: -120}
		for i, ms := 0, -4000; ms <= 3000; i, ms = i+1, ms+16 {
			e := traceEvent{ms: ms, kind: "f", size: sizes[i%len(sizes)]}
			if edit == nil {
				tr.events = append(tr.events, e)
				continue
			}
			tr.events = append(tr.events, edit(e)...)
		}
		return tr
	}
	// within changes the frames that came after from until to.
	within := func(from, to int, f func(e traceEvent) []traceEvent) func(traceEvent) []traceEvent {
		return func(e traceEvent) []traceEvent {
			if e.ms > from && e.ms <= to {
				return f(e)
			}
			return []traceEvent{e}
		}
	}
	sized := func(size func(int) int) func(traceEvent) []traceEvent {
		return func(e traceEvent) []traceEvent { e.size = size(e.size); return []traceEvent{e} }
	}
	cases := []struct {
		name     string
		tr       recordedTrace
		live     bool
		want     driver.Settle
		from, to int // when the wait ends, in ms after the input went out
	}{
		{"a video", video(nil), true, driver.SettleLive, 1500, 1530},
		{"no action to compare with", video(nil), false, driver.SettleTimeout, 3000, 3000},
		// The tap's effect delays the call until it has left the last
		// liveQuiet (at 1700 ms), or nearly: the mean size of a liveRun
		// that holds only a few of its frames stays in bounds.
		{"a sheet that slides over the video", video(within(300, 700, sized(func(n int) int { return 3 * n }))), true, driver.SettleLive, 1550, 1700},
		{"a sheet that covers most of the video", video(within(300, 3000, sized(func(n int) int { return n / 4 }))), true, driver.SettleTimeout, 3000, 3000},
		{"a tap that pauses the video", video(within(300, 3000, sized(func(int) int { return 1372 }))), true, driver.Settled, 560, 560},
		{"a moment it held still before the tap", video(within(-1300, -900, sized(func(int) int { return 1372 }))), true, driver.SettleTimeout, 3000, 3000},
		{"a key frame after the tap", video(within(200, 216, func(e traceEvent) []traceEvent { e.key = true; return []traceEvent{e} })), true, driver.SettleTimeout, 3000, 3000},
		{"frames dropped before the tap", video(within(-1510, -1490, func(e traceEvent) []traceEvent {
			return []traceEvent{{ms: e.ms, kind: "d", size: e.size}, {ms: e.ms + 1, kind: "f", size: 90000, key: true}}
		})), true, driver.SettleTimeout, 3000, 3000},
		{"an accessibility change after the tap", video(within(1190, 1206, func(e traceEvent) []traceEvent {
			return []traceEvent{e, {ms: e.ms, kind: "ax"}}
		})), true, driver.SettleLive, 2200, 2230},
		// Over Wi-Fi frames come in bunches after a pause.
		{"frames held back for 280 ms", video(within(900, 1180, func(e traceEvent) []traceEvent { e.ms = 1180; return []traceEvent{e} })), true, driver.SettleLive, 1500, 1530},
	}
	for _, c := range cases {
		ms, st := c.tr.replay(3000, c.live, settleView.decide)
		t.Logf("%-40s %s", c.name, outcome(ms, st))
		if st != c.want || ms < c.from || ms > c.to {
			t.Errorf("%s: %s, want %s between %d and %d ms", c.name, outcome(ms, st), outcome(c.from, c.want), c.from, c.to)
		}
	}
}
