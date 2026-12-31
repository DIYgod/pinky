package android

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/DIYgod/pinky/internal/driver"
)

// The person's own input is read with `getevent` from the phone's input
// devices. Input that Pinky injects through scrcpy goes to the input
// dispatcher directly and never passes through /dev/input, so it is not
// seen here.

const (
	// personMinGap keeps PersonInput to a few signals a second.
	personMinGap = 300 * time.Millisecond
	// personRetryMax caps the wait before watching again after an error.
	personRetryMax = 30 * time.Second

	// personProbeMin is the least pause before the input devices are listed
	// again while touch coverage is in doubt. It doubles with every try, up
	// to personProbeMax, and starts over after personProbeCalm without need.
	personProbeMin  = 5 * time.Second
	personProbeMax  = 5 * time.Minute
	personProbeCalm = 2 * time.Minute
	// personProbeTimeout bounds one listing, and the start of one stream
	// that is to replace another.
	personProbeTimeout = 10 * time.Second
)

// Linux input event types and codes (linux/input-event-codes.h).
const (
	evKey = 0x01
	evAbs = 0x03

	// btnDigi to btnDigiLast are the keys of a touchscreen or pen that mean
	// a touch: BTN_TOOL_PEN (0x140) to 0x14f, BTN_TOUCH (0x14a) and the
	// stylus buttons among them.
	btnDigi     = 0x140
	btnDigiLast = 0x14f
)

// Keys that mean someone pressed a button on the phone.
var personKeys = []string{"KEY_POWER", "KEY_VOLUMEUP", "KEY_VOLUMEDOWN", "KEY_HOME", "KEY_BACK", "KEY_MENU", "KEY_APPSELECT"}

// inputDevices are the device nodes watched, by kind.
type inputDevices struct {
	known map[string]bool // all nodes seen by the probe, including ignored ones
	btn   map[string]bool // nodes with BTN_TOUCH, whose held is known
	held  map[string]bool // BTN_TOUCH was already down during the probe
	touch map[string]bool // touchscreens: any touch event counts
	keys  map[string]bool // hardware keys: a key press counts
}

// classifyInputDevices reads `getevent -lp` and picks the touchscreens
// (multi-touch or single-touch axes on a direct input device) and the
// devices with hardware keys. Devices that user space created with uinput
// (fingerprint gestures, injection tools) are left out: they can report
// keys nobody pressed. A phone without any direct touch device (the
// emulator's virtio touchscreens have no input properties; an .idc file
// makes them touchscreens) uses its multi-touch devices instead.
func classifyInputDevices(out string) inputDevices {
	devs := inputDevices{
		known: map[string]bool{}, btn: map[string]bool{}, held: map[string]bool{},
		touch: map[string]bool{}, keys: map[string]bool{},
	}
	multi := map[string]bool{} // multi-touch devices that are not direct
	var path, name string
	var caps strings.Builder
	flush := func() {
		if path == "" {
			return
		}
		devs.known[path] = true
		c := caps.String()
		if strings.Contains(c, "BTN_TOUCH") {
			devs.btn[path] = true
		}
		if strings.Contains(c, "BTN_TOUCH*") {
			devs.held[path] = true
		}
		uinput := strings.HasPrefix(strings.ToLower(name), "uinput")
		direct := strings.Contains(c, "INPUT_PROP_DIRECT")
		axes := strings.Contains(c, "ABS_MT_POSITION_X") || strings.Contains(c, "ABS_X") && strings.Contains(c, "BTN_TOUCH")
		switch {
		case uinput:
		case axes && direct:
			devs.touch[path] = true
		case strings.Contains(c, "ABS_MT_POSITION_X"):
			multi[path] = true
		case hasAnyWord(c, personKeys):
			devs.keys[path] = true
		}
		path, name = "", ""
		caps.Reset()
	}
	for _, line := range strings.Split(strings.ReplaceAll(out, "\r", ""), "\n") {
		t := strings.TrimSpace(line)
		if rest, ok := strings.CutPrefix(t, "add device "); ok {
			flush()
			if i := strings.Index(rest, ": "); i >= 0 {
				path = strings.TrimSpace(rest[i+2:])
			}
			continue
		}
		if n, ok := strings.CutPrefix(t, "name:"); ok && name == "" {
			name = strings.Trim(strings.TrimSpace(n), `"`)
			continue
		}
		caps.WriteString(t)
		caps.WriteByte('\n')
	}
	flush()
	if len(devs.touch) == 0 {
		devs.touch = multi
	}
	return devs
}

// String lists the watched device nodes.
func (devs inputDevices) String() string {
	list := func(m map[string]bool) string {
		var names []string
		for p := range m {
			names = append(names, strings.TrimPrefix(p, "/dev/input/"))
		}
		sort.Strings(names)
		return strings.Join(names, ", ")
	}
	return "touchscreens [" + list(devs.touch) + "] and keys [" + list(devs.keys) + "]"
}

func hasAnyWord(s string, words []string) bool {
	for _, f := range strings.Fields(s) {
		for _, w := range words {
			if f == w {
				return true
			}
		}
	}
	return false
}

// inputEvent is one line of `getevent` output.
type inputEvent struct {
	path      string
	typ, code uint16
	value     int32
}

// parseEventLine parses "[ 123.456] /dev/input/event5: 0003 0035 0000021c";
// the time stamp is optional.
func parseEventLine(line string) (inputEvent, bool) {
	line = strings.TrimSpace(line)
	if strings.HasPrefix(line, "[") {
		if i := strings.IndexByte(line, ']'); i >= 0 {
			line = strings.TrimSpace(line[i+1:])
		}
	}
	path, rest, ok := strings.Cut(line, ": ")
	if !ok || !strings.HasPrefix(path, "/dev/input/") {
		return inputEvent{}, false
	}
	f := strings.Fields(rest)
	if len(f) != 3 {
		return inputEvent{}, false
	}
	typ, err1 := strconv.ParseUint(f[0], 16, 16)
	code, err2 := strconv.ParseUint(f[1], 16, 16)
	val, err3 := strconv.ParseUint(f[2], 16, 32)
	if err1 != nil || err2 != nil || err3 != nil {
		return inputEvent{}, false
	}
	return inputEvent{path: path, typ: uint16(typ), code: uint16(code), value: int32(uint32(val))}, true
}

// personEvent reports whether an event is the person's input: a touch on
// a touchscreen, or a key going down on a key device. Of a touchscreen's
// keys only the touch and tool ones count (BTN_TOUCH, BTN_TOOL_*, the
// stylus buttons): a Galaxy Z Flip4 (Android 16) sends key 0x1c7 from its
// touchscreen right after the phone wakes, with nobody touching it
// (GitHub issue #346).
func (devs inputDevices) personEvent(ev inputEvent) bool {
	switch {
	case devs.touch[ev.path]:
		return ev.typ == evAbs || ev.typ == evKey && ev.code >= btnDigi && ev.code <= btnDigiLast
	case devs.keys[ev.path]:
		return ev.typ == evKey && ev.value == 1
	}
	return false
}

// personWatch runs `getevent` for PersonInput.
type personWatch struct {
	mu     sync.Mutex
	ch     chan struct{}
	cancel context.CancelFunc
	done   chan struct{}
	closed bool
	last   time.Time // the last signal sent
	state  driver.PersonWatchState
	cur    *touchStream // the stream state speaks for

	probeMin, probeMax time.Duration // for tests; zero: personProbeMin, personProbeMax

	// Touches on the phone's own touchscreen, for a background display that
	// keeps the phone dark (dark.go): when, and a wake-up for its watch.
	touchAt   atomic.Int64 // Unix nanoseconds
	touchOnce sync.Once
	touchCh   chan struct{}
}

// touched returns a channel that receives after a touch on the phone's own
// touchscreen, while PersonInput is being watched.
func (w *personWatch) touched() <-chan struct{} { return w.touchChan() }

func (w *personWatch) touchChan() chan struct{} {
	w.touchOnce.Do(func() { w.touchCh = make(chan struct{}, 1) })
	return w.touchCh
}

// touchedSince reports whether the touchscreen was touched after t.
func (w *personWatch) touchedSince(t time.Time) bool {
	at := w.touchAt.Load()
	return at != 0 && time.Unix(0, at).After(t)
}

// touch records a touch on the touchscreen.
func (w *personWatch) touch(now time.Time) {
	w.touchAt.Store(now.UnixNano())
	select {
	case w.touchChan() <- struct{}{}:
	default:
	}
}

// PersonWatchState implements driver.PersonWatchReporter.
func (d *Device) PersonWatchState() driver.PersonWatchState {
	d.person.mu.Lock()
	defer d.person.mu.Unlock()
	return d.person.state
}

// touchStream is one running getevent. It announces each device it actually
// opened: a successful -lp probe or a running shell alone does not
// establish touch coverage. personWatch.mu guards the fields up to pid.
type touchStream struct {
	devs inputDevices
	open map[string]bool // the nodes it announced and still has
	slot map[string]int32
	down map[contact]bool
	// since is when it began to cover every touchscreen, zero while it does
	// not. lost: a gap or a change since the probe put that in doubt, until
	// another probe (accept).
	since time.Time
	lost  bool
	// unsure: down holds fingers taken from the probe or an earlier stream.
	// One that lifted before this stream began never shows here.
	unsure bool
	ended  bool
	// changes and touches count what a probe must not overlap with.
	changes, touches int
	pid              string

	ready     chan struct{} // closed when it first covers every touchscreen
	readyOnce sync.Once
	check     chan struct{} // receives when coverage is lost

	ctx    context.Context // ends with the stream
	cancel context.CancelFunc
	conn   net.Conn
	done   chan struct{} // closed when its reader has returned
	err    error         // why it ended, once done
}

type contact struct {
	path string
	slot int32
}

func newTouchStream(devs inputDevices) *touchStream {
	s := &touchStream{devs: devs, open: map[string]bool{}, slot: map[string]int32{}, down: map[contact]bool{},
		ready: make(chan struct{}), check: make(chan struct{}, 1), done: make(chan struct{})}
	s.hold(devs)
	s.unsure = len(s.down) != 0
	return s
}

// hold adds the fingers a probe saw on the touchscreens.
func (s *touchStream) hold(devs inputDevices) {
	for path := range devs.held {
		if devs.touch[path] {
			s.down[contact{path, -1}] = true
		}
	}
}

// keep has the devices of an earlier probe that this one does not list go
// on counting as the person's: one that comes back at its node takes the
// phone over at once, not only after the next probe.
func (d inputDevices) keep(earlier inputDevices) {
	for path := range earlier.touch {
		if !d.known[path] {
			d.touch[path] = true
		}
	}
	for path := range earlier.keys {
		if !d.known[path] {
			d.keys[path] = true
		}
	}
}

func (s *touchStream) covers(touch map[string]bool) bool {
	for path := range touch {
		if !s.open[path] {
			return false
		}
	}
	return len(touch) != 0
}

func (s *touchStream) lose() {
	s.lost, s.since = true, time.Time{}
	select {
	case s.check <- struct{}{}:
	default:
	}
}

// announce handles an "add device" or "remove device" line.
func (s *touchStream) announce(line string) {
	_, path, _ := strings.Cut(line, ": ")
	if strings.HasPrefix(line, "remove") {
		s.changes++
		delete(s.open, path)
		delete(s.devs.known, path) // a later device may reuse the node
		if s.devs.touch[path] {
			s.lose()
		}
		return
	}
	s.open[path] = true
	if !s.devs.known[path] {
		// A device added since the probe could be another touchscreen.
		s.changes++
		s.lose()
		return
	}
	if !s.lost && s.since.IsZero() && s.covers(s.devs.touch) {
		s.since = time.Now()
		s.readyOnce.Do(func() { close(s.ready) })
	}
}

// publishLocked updates the state from s, if s is the stream it speaks for.
func (w *personWatch) publishLocked(s *touchStream) {
	if w.cur == s {
		w.state.Since, w.state.Touching = s.since, len(s.down) != 0
	}
}

// readEvents reads one stream to its end. While one stream replaces
// another both are read, and both signal the person's input.
func (w *personWatch) readEvents(sc *bufio.Scanner, s *touchStream) error {
	defer func() {
		w.mu.Lock()
		s.ended = true
		if w.cur == s {
			w.cur, w.state = nil, driver.PersonWatchState{}
		}
		w.mu.Unlock()
	}()
	for sc.Scan() {
		w.readLine(strings.TrimSpace(sc.Text()), s)
	}
	return sc.Err()
}

func (w *personWatch) readLine(line string, s *touchStream) {
	w.mu.Lock()
	defer w.mu.Unlock()
	defer w.publishLocked(s)
	if p, ok := strings.CutPrefix(line, "pid:"); ok && s.pid == "" {
		if _, err := strconv.Atoi(p); err == nil {
			s.pid = p
		}
		return
	}
	if strings.HasPrefix(line, "add device ") || strings.HasPrefix(line, "remove device ") {
		s.announce(line)
		return
	}
	ev, ok := parseEventLine(line)
	if !ok {
		return
	}
	if s.devs.touch[ev.path] && ev.typ == 0 && ev.code == 3 { // SYN_DROPPED
		s.changes++
		s.lose()
		return
	}
	if !s.devs.personEvent(ev) {
		return
	}
	now := time.Now()
	if s.devs.touch[ev.path] {
		w.touch(now)
		s.touches++
		s.track(ev)
	}
	w.state.LastInput = now
	w.signal(now)
}

// track covers single-touch BTN_TOUCH and multi-touch tracking IDs.
// A long press need not produce another event until the finger lifts.
func (s *touchStream) track(ev inputEvent) {
	var c contact
	var down bool
	switch {
	case ev.typ == evKey && ev.code == 0x14a: // BTN_TOUCH
		if ev.value == 0 {
			// The last finger left, also one whose slot a gap hid.
			s.lift(ev.path)
			return
		}
		c, down = contact{ev.path, -1}, true
	case ev.typ == evAbs && ev.code == 0x2f: // ABS_MT_SLOT
		s.slot[ev.path] = ev.value
		return
	case ev.typ == evAbs && ev.code == 0x39: // ABS_MT_TRACKING_ID
		c, down = contact{ev.path, s.slot[ev.path]}, ev.value >= 0
	default:
		return
	}
	if down {
		s.down[c] = true
	} else {
		delete(s.down, c)
	}
}

func (s *touchStream) lift(path string) {
	for c := range s.down {
		if c.path == path {
			delete(s.down, c)
		}
	}
}

// inDoubt reports whether another probe can tell more about s: whether it
// covers the touchscreens, or whether a finger is still down.
func (w *personWatch) inDoubt(s *touchStream) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return s.lost || s.since.IsZero() && len(s.devs.touch) != 0 || s.unsure && len(s.down) != 0
}

// verdict is what a probe says about the running stream.
type verdict int

const (
	probeAccepted  verdict = iota // the stream covers every touchscreen
	probeTouched                  // someone touched meanwhile: fingers unclear
	probeStale                    // devices changed meanwhile, or none found
	probeUncovered                // a touchscreen the stream did not open
)

// accept has s vouch for the touchscreens of a later probe, if it opened
// them all and nothing changed since the probe began, when s had counted
// changes and touches.
func (w *personWatch) accept(s *touchStream, devs inputDevices, changes, touches int) verdict {
	w.mu.Lock()
	defer w.mu.Unlock()
	defer w.publishLocked(s)
	if s.changes != changes || len(devs.known) == 0 {
		return probeStale
	}
	for path := range s.open {
		if !devs.known[path] {
			return probeStale // gone by now, or the list is cut short
		}
	}
	if len(devs.touch) == 0 {
		if len(s.devs.touch) != 0 {
			return probeStale // its screen went away: look for it again
		}
		// A phone without a touchscreen, such as a TV, has none to cover.
		devs.keep(s.devs)
		s.devs, s.lost = devs, false
		return probeAccepted
	}
	if !s.covers(devs.touch) {
		s.lose()
		return probeUncovered
	}
	if s.touches != touches {
		return probeTouched
	}
	was := len(s.down) != 0
	for c := range s.down {
		// Without BTN_TOUCH the probe cannot tell: keep what was read.
		if !devs.touch[c.path] || devs.btn[c.path] {
			delete(s.down, c)
		}
	}
	s.hold(devs)
	devs.keep(s.devs)
	s.devs, s.lost, s.unsure = devs, false, false
	now := time.Now()
	if s.since.IsZero() {
		s.since = now
	}
	if was && len(s.down) == 0 {
		w.state.LastInput = now // it lifted at some time before
	}
	return probeAccepted
}

// adopt makes next the stream that the state speaks for, in place of old
// (nil: the first one).
func (w *personWatch) adopt(old, next *touchStream) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.cur != old || next.ended || old != nil && next.since.IsZero() {
		return false
	}
	if old != nil {
		next.devs.keep(old.devs)
		// next hears of a finger that is down already only once it lifts.
		for c := range old.down {
			if next.devs.touch[c.path] {
				next.down[c] = true
			}
		}
		for path, slot := range old.slot {
			if _, ok := next.slot[path]; !ok {
				next.slot[path] = slot
			}
		}
		next.unsure = len(next.down) != 0
	}
	w.cur = next
	w.publishLocked(next)
	return true
}

// PersonInput implements driver.PersonWatcher. The first call starts
// watching the phone's touchscreens and hardware keys with `getevent`;
// the channel is closed when the device closes.
func (d *Device) PersonInput() <-chan struct{} {
	w := &d.person
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.ch != nil {
		return w.ch
	}
	w.ch = make(chan struct{}, 1)
	if w.closed {
		close(w.ch)
		return w.ch
	}
	ctx, cancel := context.WithCancel(context.Background())
	w.cancel, w.done = cancel, make(chan struct{})
	go d.watchPerson(ctx)
	return w.ch
}

func (w *personWatch) close() {
	w.mu.Lock()
	w.closed = true
	cancel, done := w.cancel, w.done
	w.mu.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
}

// signal sends one value, at most every personMinGap, never blocking. The
// caller holds w.mu.
func (w *personWatch) signal(now time.Time) {
	if now.Sub(w.last) < personMinGap {
		return
	}
	w.last = now
	select {
	case w.ch <- struct{}{}:
	default:
	}
}

func (d *Device) watchPerson(ctx context.Context) {
	w := &d.person
	defer close(w.done)
	defer close(w.ch)
	wait := 2 * time.Second
	lastErr := ""
	for ctx.Err() == nil {
		start := time.Now()
		err := d.watchPersonOnce(ctx)
		if ctx.Err() != nil {
			return
		}
		if msg := fmt.Sprint(err); msg != lastErr {
			lastErr = msg
			d.cfg.logf("android: %s: watching for the person's input: %v; retrying", d.info.ID, err)
		}
		if time.Since(start) > time.Minute {
			wait = 2 * time.Second
		}
		if sleepCtx(ctx, wait) != nil {
			return
		}
		wait = min(wait*2, personRetryMax)
	}
}

// watchPersonOnce lists the input devices and reads their events until the
// stream ends or ctx is done. When coverage of the touchscreens comes into
// doubt it lists them again, and replaces the stream if that one misses a
// touchscreen, while the events keep being read.
func (d *Device) watchPersonOnce(ctx context.Context) error {
	w := &d.person
	out, err := d.client.Shell(ctx, d.info.ID, "getevent -lp")
	if err != nil {
		return wrapErr(err)
	}
	devs := classifyInputDevices(string(out))
	if len(devs.touch)+len(devs.keys) == 0 {
		return fmt.Errorf("no touchscreen or key device in getevent -lp")
	}
	d.cfg.logf("android: %s: watching the person's input on %s", d.info.ID, devs)
	cur, err := d.openTouchStream(ctx, ctx, devs)
	if err != nil {
		return err
	}
	defer func() { d.closeTouchStream(cur) }()
	w.adopt(nil, cur)

	least, most := w.probeMin, w.probeMax
	if least == 0 {
		least, most = personProbeMin, personProbeMax
	}
	pause := least
	for cur.ctx.Err() == nil {
		if !w.inDoubt(cur) {
			calm := time.Now()
			select {
			case <-cur.check:
			case <-cur.ctx.Done():
			}
			if time.Since(calm) >= personProbeCalm {
				pause = least
			}
			continue
		}
		if sleepCtx(cur.ctx, pause) != nil {
			break
		}
		if !w.inDoubt(cur) {
			continue // announced late, or the finger lifted
		}
		next, v := d.recheckTouch(ctx, cur)
		if next != cur {
			old := cur
			cur = next
			d.closeTouchStream(old)
		}
		if v != probeTouched {
			pause = min(pause*2, most)
		}
	}
	<-cur.done
	if cur.err != nil && ctx.Err() == nil {
		return cur.err
	}
	return fmt.Errorf("getevent ended")
}

// recheckTouch probes the input devices again and returns the stream to go
// on with: cur, or one that opened a touchscreen cur did not.
func (d *Device) recheckTouch(ctx context.Context, cur *touchStream) (*touchStream, verdict) {
	w := &d.person
	limit, cancel := context.WithTimeout(cur.ctx, personProbeTimeout)
	defer cancel()
	w.mu.Lock()
	changes, touches := cur.changes, cur.touches
	w.mu.Unlock()
	out, err := d.client.Shell(limit, d.info.ID, "getevent -lp")
	if err != nil {
		return cur, probeStale
	}
	devs := classifyInputDevices(string(out))
	v := w.accept(cur, devs, changes, touches)
	if v == probeAccepted {
		d.cfg.logf("android: %s: still watching the person's input, on %s", d.info.ID, devs)
	}
	if v != probeUncovered {
		return cur, v
	}
	next, err := d.openTouchStream(ctx, limit, devs)
	if err != nil {
		return cur, v
	}
	select {
	case <-next.ready:
	case <-next.ctx.Done():
	case <-limit.Done():
	}
	if !w.adopt(cur, next) {
		d.closeTouchStream(next)
		return cur, v
	}
	d.cfg.logf("android: %s: watching the person's input anew, on %s", d.info.ID, devs)
	return next, v
}

// openTouchStream starts getevent and a goroutine that reads it, which run
// until ctx is done or closeTouchStream. It gives up when limit ends first.
func (d *Device) openTouchStream(ctx, limit context.Context, devs inputDevices) (*touchStream, error) {
	s := newTouchStream(devs)
	s.ctx, s.cancel = context.WithCancel(ctx)
	stop := context.AfterFunc(limit, s.cancel)
	// The shell prints its pid first, so getevent can be stopped on the
	// phone when the watch ends.
	conn, err := d.client.Dial(s.ctx, d.info.ID, "shell:echo pid:$$; exec getevent")
	if !stop() && err == nil {
		conn.Close()
		err = limit.Err()
	}
	if err != nil {
		s.cancel()
		return nil, wrapErr(err)
	}
	s.conn = conn
	context.AfterFunc(s.ctx, func() { conn.Close() })
	go func() {
		defer close(s.done)
		defer s.cancel()
		s.err = d.person.readEvents(bufio.NewScanner(conn), s)
	}()
	return s, nil
}

// closeTouchStream ends s, waits for its reader and stops its getevent.
func (d *Device) closeTouchStream(s *touchStream) {
	s.cancel()
	s.conn.Close()
	<-s.done
	if s.pid != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, _ = d.client.Shell(ctx, d.info.ID, "kill "+s.pid+" 2>/dev/null")
	}
}
