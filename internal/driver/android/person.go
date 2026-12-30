package android

import (
	"bufio"
	"context"
	"fmt"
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
		known: map[string]bool{}, held: map[string]bool{},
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

// getevent announces each device it actually opened. A successful -lp
// probe or a running shell alone does not establish touch coverage.
type touchStream struct {
	open map[string]bool
	slot map[string]int32
	down map[contact]bool
}

type contact struct {
	path string
	slot int32
}

func (w *personWatch) readEvents(sc *bufio.Scanner, devs inputDevices) error {
	defer func() {
		w.mu.Lock()
		w.state = driver.PersonWatchState{}
		w.mu.Unlock()
	}()
	stream := touchStream{map[string]bool{}, map[string]int32{}, map[contact]bool{}}
	for path := range devs.held {
		if devs.touch[path] {
			stream.down[contact{path, -1}] = true
		}
	}
	// A gap invalidates idle detection until the next probe. Keep reading
	// this stream so ordinary takeover still works without a retry delay.
	lost := false
	loseCoverage := func() {
		lost = true
		w.mu.Lock()
		w.state.Since = time.Time{}
		w.mu.Unlock()
	}
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "add device ") || strings.HasPrefix(line, "remove device ") {
			_, path, _ := strings.Cut(line, ": ")
			switch {
			case strings.HasPrefix(line, "remove"):
				delete(devs.known, path) // a later device may reuse the node
				if devs.touch[path] {
					loseCoverage()
				}
			case !devs.known[path]:
				// A device added since the probe could be another touchscreen.
				loseCoverage()
			case !lost && devs.touch[path] && !stream.open[path]:
				stream.open[path] = true
				if len(stream.open) == len(devs.touch) {
					w.mu.Lock()
					w.state.Since = time.Now()
					w.state.Touching = len(stream.down) != 0
					w.mu.Unlock()
				}
			}
			continue
		}
		ev, ok := parseEventLine(line)
		if !ok {
			continue
		}
		if devs.touch[ev.path] && ev.typ == 0 && ev.code == 3 { // SYN_DROPPED
			loseCoverage()
			continue
		}
		if !devs.personEvent(ev) {
			continue
		}
		now := time.Now()
		if devs.touch[ev.path] {
			w.touch(now)
			stream.track(ev)
		}
		w.mu.Lock()
		w.state.LastInput, w.state.Touching = now, len(stream.down) != 0
		w.mu.Unlock()
		w.signal(now)
	}
	return sc.Err()
}

// track covers single-touch BTN_TOUCH and multi-touch tracking IDs.
// A long press need not produce another event until the finger lifts.
func (s *touchStream) track(ev inputEvent) {
	var c contact
	var down bool
	switch {
	case ev.typ == evKey && ev.code == 0x14a: // BTN_TOUCH
		c, down = contact{ev.path, -1}, ev.value != 0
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

// signal sends one value, at most every personMinGap, never blocking.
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
// stream ends or ctx is done.
func (d *Device) watchPersonOnce(ctx context.Context) error {
	out, err := d.client.Shell(ctx, d.info.ID, "getevent -lp")
	if err != nil {
		return wrapErr(err)
	}
	devs := classifyInputDevices(string(out))
	if len(devs.touch)+len(devs.keys) == 0 {
		return fmt.Errorf("no touchscreen or key device in getevent -lp")
	}
	d.cfg.logf("android: %s: watching the person's input on %s", d.info.ID, devs)
	// The shell prints its pid first, so getevent can be stopped on the
	// phone when the watch ends.
	conn, err := d.client.Dial(ctx, d.info.ID, "shell:echo pid:$$; exec getevent")
	if err != nil {
		return wrapErr(err)
	}
	pid := ""
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer func() {
		stop()
		conn.Close()
		if pid != "" {
			kctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_, _ = d.client.Shell(kctx, d.info.ID, "kill "+pid+" 2>/dev/null")
		}
	}()
	sc := bufio.NewScanner(conn)
	if sc.Scan() {
		if p, ok := strings.CutPrefix(strings.TrimSpace(sc.Text()), "pid:"); ok {
			if _, err := strconv.Atoi(p); err == nil {
				pid = p
			}
		}
	}
	if err := d.person.readEvents(sc, devs); err != nil && ctx.Err() == nil {
		return err
	}
	return fmt.Errorf("getevent ended")
}
