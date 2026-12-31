package android

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DIYgod/pinky/internal/driver/android/adb"
)

// inputPhone is a phone whose input devices a test controls: what
// `getevent -lp` lists and what each running getevent prints.
type inputPhone struct {
	t       *testing.T
	d       *Device
	streams chan *inputStream // each getevent started
	// begun closes once the first stream has announced something: a probe
	// answered before would find it without its screens.
	begun chan struct{}
	once  sync.Once

	mu     sync.Mutex
	list   func() (string, error)
	probes []time.Time
	opened int
	killed []string
}

type inputStream struct {
	t      *testing.T
	begin  func()
	pid    string
	conn   net.Conn
	closed chan struct{} // the driver hung up
}

func (s *inputStream) send(lines ...string) {
	s.t.Helper()
	// Reading the empty line means the one before was handled.
	for _, l := range append(lines, "") {
		_ = s.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		if _, err := io.WriteString(s.conn, l+"\n"); err != nil {
			s.t.Fatalf("send %q: %v", l, err)
		}
	}
	s.begin()
}

func newInputPhone(t *testing.T, list string) *inputPhone {
	p := &inputPhone{t: t, d: &Device{}, streams: make(chan *inputStream, 8), begun: make(chan struct{})}
	p.lists(list)
	p.d.info.ID = "pixel"
	p.d.client = &adb.Client{Direct: p.dial}
	p.d.person.probeMin, p.d.person.probeMax = 10*time.Millisecond, 80*time.Millisecond
	p.d.PersonInput()
	t.Cleanup(p.d.person.close)
	return p
}

func (p *inputPhone) lists(out string) {
	p.answer(func() (string, error) { return out, nil })
}

func (p *inputPhone) answer(f func() (string, error)) {
	p.mu.Lock()
	p.list = f
	p.mu.Unlock()
}

func (p *inputPhone) dial(ctx context.Context, _, service string) (net.Conn, error) {
	near, far := net.Pipe()
	p.mu.Lock()
	defer p.mu.Unlock()
	switch {
	case service == "shell:getevent -lp":
		p.probes = append(p.probes, time.Now())
		first := len(p.probes) == 1
		go func() {
			defer far.Close()
			if !first {
				<-p.begun
			}
			p.mu.Lock()
			list := p.list
			p.mu.Unlock()
			if out, err := list(); err == nil {
				_, _ = io.WriteString(far, out)
			}
		}()
	case strings.Contains(service, "exec getevent"):
		p.opened++
		s := &inputStream{t: p.t, begin: func() { p.once.Do(func() { close(p.begun) }) }, pid: fmt.Sprint(100 + p.opened), conn: far, closed: make(chan struct{})}
		go func() {
			_, _ = io.WriteString(far, "pid:"+s.pid+"\n")
			p.streams <- s
			_, _ = io.Copy(io.Discard, far)
			close(s.closed)
		}()
	case strings.HasPrefix(service, "shell:kill "):
		p.killed = append(p.killed, strings.Fields(service)[1])
		far.Close()
	default:
		return nil, errors.New("unexpected service " + service)
	}
	return near, nil
}

func (p *inputPhone) stream() *inputStream {
	p.t.Helper()
	select {
	case s := <-p.streams:
		return s
	case <-time.After(10 * time.Second):
		p.t.Fatal("no getevent started")
		return nil
	}
}

func (p *inputPhone) until(what string, ok func() bool) {
	p.t.Helper()
	for end := time.Now().Add(10 * time.Second); !ok(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			p.t.Fatalf("timed out: %s; state %+v", what, p.d.PersonWatchState())
		}
	}
}

func (p *inputPhone) covered() bool { return !p.d.PersonWatchState().Since.IsZero() }

func (p *inputPhone) count() (probes, opened int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.probes), p.opened
}

// gate has the next probes wait until the returned function is called.
func (p *inputPhone) gate(out string) (asked chan struct{}, release func()) {
	asked = make(chan struct{}, 64)
	open := make(chan struct{})
	var once sync.Once
	release = func() { once.Do(func() { close(open) }) }
	p.t.Cleanup(release)
	p.answer(func() (string, error) {
		asked <- struct{}{}
		<-open
		return out, nil
	})
	return asked, release
}

func (p *inputPhone) await(c <-chan struct{}, what string) {
	p.t.Helper()
	select {
	case <-c:
	case <-time.After(10 * time.Second):
		p.t.Fatalf("timed out: %s", what)
	}
}

const (
	screenNode  = "add device 1: /dev/input/event5"
	touchDown   = "/dev/input/event5: 0001 014a 00000001"
	touchUp     = "/dev/input/event5: 0001 014a 00000000"
	syncDropped = "/dev/input/event5: 0000 0003 00000000"
	earbuds     = `add device 9: /dev/input/event42
  name:     "Earbuds"
  events:
    KEY (0001): KEY_PLAYPAUSE
`
	secondScreen = `add device 9: /dev/input/event42
  name:     "cover"
  events:
    KEY (0001): BTN_TOUCH
    ABS (0003): ABS_MT_POSITION_X     : value 0, min 0, max 1079, fuzz 0, flat 0, resolution 0
  input props:
    INPUT_PROP_DIRECT
`
)

var geteventHeld = strings.Replace(geteventDevices, "BTN_TOUCH", "BTN_TOUCH*", 1)

// Coverage comes back on the same stream, which is read all the while, and
// with another Since, so that a wait begun before stays manual.
func TestPersonWatchRestored(t *testing.T) {
	for name, tc := range map[string]struct{ loss, list string }{
		"events dropped": {syncDropped, geteventDevices},
		"earbuds":        {"add device 9: /dev/input/event42", geteventDevices + earbuds},
		"new screen":     {"add device 9: /dev/input/event42", geteventDevices + secondScreen},
	} {
		t.Run(name, func(t *testing.T) {
			p := newInputPhone(t, geteventDevices)
			s := p.stream()
			s.send(screenNode)
			p.until("coverage", p.covered)
			before := p.d.PersonWatchState().Since
			asked, release := p.gate(tc.list)
			s.send(tc.loss)
			if p.covered() {
				t.Fatal("still claiming coverage")
			}
			p.await(asked, "another probe")
			s.send("/dev/input/event4: 0001 0073 00000001") // volume up
			p.await(p.d.person.ch, "input during the probe")
			if p.covered() {
				t.Fatal("covered before the probe answered")
			}
			release()
			p.until("coverage to come back", p.covered)
			if since := p.d.PersonWatchState().Since; !since.After(before) {
				t.Fatalf("since %v, before the loss %v", since, before)
			}
			if _, opened := p.count(); opened != 1 {
				t.Fatalf("%d streams", opened)
			}
			if name == "new screen" {
				s.send("/dev/input/event42: 0001 014a 00000001")
				if !p.d.PersonWatchState().Touching {
					t.Fatal("the new screen's touches do not count")
				}
			}
		})
	}
}

// A touchscreen the running getevent did not open takes a second one. The
// first is read until the second has announced its devices.
func TestPersonWatchReplaced(t *testing.T) {
	p := newInputPhone(t, geteventDevices)
	old := p.stream()
	old.send(screenNode, touchDown)
	p.until("coverage", p.covered)
	p.await(p.d.person.ch, "the first touch")
	p.lists(geteventHeld + secondScreen)
	old.send(syncDropped)
	next := p.stream()
	next.send(screenNode)
	if p.covered() {
		t.Fatal("covered with a screen missing")
	}
	time.Sleep(personMinGap)
	old.send("/dev/input/event4: 0001 0073 00000001")
	p.await(p.d.person.ch, "input before the second stream took over")
	select {
	case <-old.closed:
		t.Fatal("the first stream ended early")
	default:
	}
	next.send("add device 2: /dev/input/event42")
	p.until("coverage by the second stream", p.covered)
	p.await(old.closed, "the first stream to end")
	if !p.d.PersonWatchState().Touching {
		t.Fatal("forgot the finger that is still down")
	}
	next.send(touchUp)
	if p.d.PersonWatchState().Touching {
		t.Fatal("the finger never lifted")
	}
	p.until("the first getevent to be killed", func() bool {
		p.mu.Lock()
		defer p.mu.Unlock()
		return len(p.killed) == 1 && p.killed[0] == old.pid
	})
	// The end of the first stream must not revoke what the second covers.
	if !p.covered() {
		t.Fatal("lost coverage with the first stream")
	}
}

// A second getevent that never announces the screen is dropped, and the
// first goes on.
func TestPersonWatchReplacementFails(t *testing.T) {
	p := newInputPhone(t, geteventDevices)
	old := p.stream()
	old.send(screenNode)
	p.lists(geteventDevices + secondScreen)
	old.send(syncDropped)
	next := p.stream()
	p.lists(geteventDevices)
	next.conn.Close()
	p.until("coverage by the first stream", p.covered)
	old.send(touchDown)
	if !p.d.PersonWatchState().Touching {
		t.Fatal("the first stream is not read")
	}
}

// The finger the probe saw may lift before the stream opens the screen.
func TestPersonWatchLiftedBeforeStream(t *testing.T) {
	p := newInputPhone(t, geteventHeld)
	s := p.stream()
	asked, release := p.gate(geteventDevices)
	s.send(screenNode)
	p.until("coverage", p.covered)
	first := p.d.PersonWatchState()
	if !first.Touching {
		t.Fatal("ignored the finger the probe saw")
	}
	p.await(asked, "another probe")
	release()
	p.until("the lift", func() bool { return !p.d.PersonWatchState().Touching })
	if st := p.d.PersonWatchState(); st.Since != first.Since || !st.LastInput.After(first.Since) {
		t.Fatalf("coverage was never in doubt, and the lift restarts the wait: %+v, was %+v", st, first)
	}
}

// A probe that overlaps with a touch cannot tell whether the finger it saw
// is still down: the next one can.
func TestPersonWatchTouchedDuringProbe(t *testing.T) {
	p := newInputPhone(t, geteventDevices)
	s := p.stream()
	s.send(screenNode)
	p.until("coverage", p.covered)
	asked, release := p.gate(geteventHeld)
	s.send(syncDropped)
	p.await(asked, "another probe")
	s.send(touchDown, touchUp)
	p.answer(func() (string, error) { return geteventDevices, nil })
	release()
	p.until("coverage", p.covered)
	if p.d.PersonWatchState().Touching {
		t.Fatal("took a finger from before the lift")
	}
}

// Failing probes come ever further apart, and never two at once.
func TestPersonWatchProbePause(t *testing.T) {
	p := newInputPhone(t, geteventDevices)
	s := p.stream()
	s.send(screenNode)
	p.answer(func() (string, error) { return "", errors.New("no answer") })
	s.send(syncDropped)
	p.until("five more probes", func() bool { n, _ := p.count(); return n >= 6 })
	s.send(touchDown) // still read
	if !p.d.PersonWatchState().Touching || p.covered() {
		t.Fatalf("state %+v", p.d.PersonWatchState())
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for i, want := range []time.Duration{20, 40, 80, 80} {
		if gap := p.probes[i+2].Sub(p.probes[i+1]); gap < want*time.Millisecond {
			t.Errorf("probe %d came %v after the one before, want at least %d ms", i+2, gap, want)
		}
	}
}

// Closing the device ends every stream and probe it started.
func TestPersonWatchCloseWhileRechecking(t *testing.T) {
	for _, during := range []string{"probe", "second stream"} {
		t.Run(during, func(t *testing.T) {
			p := newInputPhone(t, geteventDevices)
			streams := []*inputStream{p.stream()}
			streams[0].send(screenNode)
			if during == "probe" {
				asked, _ := p.gate(geteventDevices)
				streams[0].send(syncDropped)
				p.await(asked, "another probe")
			} else {
				p.lists(geteventDevices + secondScreen)
				streams[0].send(syncDropped)
				streams = append(streams, p.stream())
			}
			p.d.person.close() // waits for the watch, which waits for its readers
			for _, s := range streams {
				p.await(s.closed, "the stream to end")
			}
			if _, ok := <-p.d.person.ch; ok {
				t.Fatal("the channel is still open")
			}
			p.mu.Lock()
			defer p.mu.Unlock()
			if len(p.killed) != len(streams) {
				t.Fatalf("killed %v of %d getevents", p.killed, len(streams))
			}
		})
	}
}

// After dropped events a finger's slot may be wrong: BTN_TOUCH going up
// means that none is left.
func TestPersonWatchLastFingerLifts(t *testing.T) {
	s := newTouchStream(classifyInputDevices(geteventDevices))
	for _, l := range []string{"0003 0039 00000005", "0001 014a 00000001", "0003 002f 00000001", "0003 0039 ffffffff", "0001 014a 00000000"} {
		ev, ok := parseEventLine("/dev/input/event5: " + l)
		if !ok {
			t.Fatal(l)
		}
		s.track(ev)
	}
	if len(s.down) != 0 {
		t.Fatalf("still down: %v", s.down)
	}
}

// A second stream that never covered the screens in time, or lost them
// again, does not take over.
func TestPersonWatchAdoptNeedsCoverage(t *testing.T) {
	w := &personWatch{}
	old, next := newTouchStream(classifyInputDevices(geteventDevices)), newTouchStream(classifyInputDevices(geteventDevices))
	if !w.adopt(nil, old) || w.adopt(old, next) {
		t.Fatal("adopted a stream that announced nothing")
	}
	next.announce(screenNode)
	if !w.adopt(old, next) || w.cur != next {
		t.Fatal("did not adopt a stream that covers the screen")
	}
}

// A touchscreen or key device that went away and comes back at its node
// takes the phone over at once, not only after another probe, whether the
// stream was kept or replaced meanwhile.
func TestPersonWatchDeviceReturns(t *testing.T) {
	const thirdScreen = `add device 10: /dev/input/event43
  name:     "third"
  events:
    KEY (0001): BTN_TOUCH
    ABS (0003): ABS_MT_POSITION_X     : value 0, min 0, max 1079, fuzz 0, flat 0, resolution 0
  input props:
    INPUT_PROP_DIRECT
`
	const remote = `add device 9: /dev/input/event42
  name:     "remote"
  events:
    KEY (0001): KEY_VOLUMEUP
`
	for name, tc := range map[string]struct {
		device, input string
		replaced      bool
	}{
		"screen":           {secondScreen, "/dev/input/event42: 0001 014a 00000001", false},
		"screen, replaced": {secondScreen, "/dev/input/event42: 0001 014a 00000001", true},
		"key":              {remote, "/dev/input/event42: 0001 0073 00000001", false},
		"key, replaced":    {remote, "/dev/input/event42: 0001 0073 00000001", true},
	} {
		t.Run(name, func(t *testing.T) {
			p := newInputPhone(t, geteventDevices+tc.device)
			s := p.stream()
			s.send(screenNode, "add device 2: /dev/input/event42")
			p.until("coverage", p.covered)
			before := p.d.PersonWatchState().Since
			list := geteventDevices
			if tc.replaced {
				list += thirdScreen
			}
			p.lists(list)
			s.send("remove device 2: /dev/input/event42", syncDropped)
			if tc.replaced {
				s = p.stream()
				s.send(screenNode, "add device 3: /dev/input/event43")
			}
			p.until("coverage again", func() bool { return p.d.PersonWatchState().Since.After(before) })
			p.gate(geteventDevices + tc.device) // no probe helps from here on
			s.send("add device 2: /dev/input/event42", tc.input)
			p.await(p.d.person.ch, "input on the device that came back")
		})
	}
}

// A device without a touchscreen does not go on listing its devices.
func TestPersonWatchNoTouchscreenSettles(t *testing.T) {
	const keys = `add device 1: /dev/input/event4
  name:     "keys"
  events:
    KEY (0001): KEY_VOLUMEUP
`
	p := newInputPhone(t, keys)
	s := p.stream()
	s.send("add device 1: /dev/input/event4")
	p.lists(keys + earbuds)
	s.send("add device 9: /dev/input/event42")
	p.until("another probe", func() bool { n, _ := p.count(); return n == 2 })
	time.Sleep(300 * time.Millisecond) // several pauses
	if n, _ := p.count(); n != 2 || p.covered() {
		t.Fatalf("%d probes, covered %v", n, p.covered())
	}
	s.send("/dev/input/event4: 0001 0073 00000001")
	p.await(p.d.person.ch, "a key")
}
