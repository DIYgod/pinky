package ui

import (
	"image"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	mg "github.com/egoist/mygo/ui"

	"github.com/DIYgod/pinky/cmd/pinky/locales"
	"github.com/DIYgod/pinky/internal/driver"
	"github.com/DIYgod/pinky/internal/gateway"
	"github.com/DIYgod/pinky/internal/video"
	"github.com/DIYgod/pinky/ui/fakeapi"
)

const restPhone = "iphone-17"

// restApp is a client with three phones and real test streams, with
// iPhone 17's task stopped, whose page and window rest after rest.
func restApp(t *testing.T, rest time.Duration) *testApp {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("needs the ffmpeg command")
	}
	if err := video.Load(); err != nil {
		t.Skip(err)
	}
	ta := newTestApp(t, fakeapi.ThreePhones)
	ta.app.videoErr = nil
	ta.restAfter = rest
	t.Cleanup(func() {
		ta.closePhoneWindow(restPhone)
		ta.closeMirrors()
	})
	ta.sync()
	return ta
}

func (ta *testApp) streaming(id string) bool {
	for _, d := range ta.api.Devices() {
		if d.Info.ID == id {
			return d.Streaming
		}
	}
	return false
}

func (ta *testApp) live(id string) bool {
	m := ta.mirrors[id]
	return m != nil && m.state == "playing" && m.bitmap != nil && !m.waking && ta.streaming(id)
}

func (ta *testApp) resting(id string) bool {
	m := ta.mirrors[id]
	return m != nil && m.state == "still" && m.bitmap != nil && m.player == nil && !ta.streaming(id)
}

// stayLive is a restAfter no test reaches. The tests wait for a live view
// with it: under the race detector one frame can take longer than a short
// restAfter, and the view would rest again before the test saw it live.
const stayLive = time.Hour

// wakes does what should wake iPhone 17's view, checks that it counted as
// use, which is all that wakes a still, and keeps the view live from then on.
func (ta *testApp) wakes(t *testing.T, what string, do func()) {
	t.Helper()
	// Compared with the last use, seconds ago, not with the time now: the
	// clock may stand still for a moment, as on Windows.
	before := ta.mirrors[restPhone].usedAt
	do()
	if m := ta.mirrors[restPhone]; !m.usedAt.After(before) {
		t.Fatalf("%s did not count as use", what)
	}
	ta.restAfter = stayLive
}

// TestPageRests: the page of an unlocked iPhone stays live while its task
// runs and for restAfter after, then holds its picture, says so, and lets
// the stream go. The pointer wakes it; a pointer that only rests on it does
// not keep it live; and a click on the paused picture wakes it without
// reaching the phone.
func TestPageRests(t *testing.T) {
	const rest = 2 * time.Second
	ta := restApp(t, rest)
	ta.selectPhone(restPhone)
	tt := mg.NewTester(ta.view, 1280, 820)
	tt.Frame()
	ta.frameUntil(t, tt, "the page live", func() bool { return ta.live(restPhone) })
	from := time.Now()
	ta.frameUntil(t, tt, "a while with the task running", func() bool { return time.Since(from) > rest+time.Second })
	if !ta.live(restPhone) {
		t.Fatal("the page went still while the task runs")
	}

	if err := ta.api.Stop(restPhone); err != nil {
		t.Fatal(err)
	}
	from = time.Now()
	ta.frameUntil(t, tt, "the page still after its task", func() bool { return ta.resting(restPhone) })
	if d := time.Since(from); d < rest {
		t.Errorf("still %v after the task ended, want %v at least", d, rest)
	}
	if !hasText(tt, locales.MirrorPaused()) {
		t.Errorf("the still does not say it is paused: %q", tt.Texts())
	}

	// The pointer wakes it, and it rests again under a pointer that stays.
	scr := findPhone(t, tt, "iPhone 17").screen
	x, y := scr.X+scr.W/2, scr.Y+scr.H/2
	ta.wakes(t, "the pointer coming onto the still", func() { tt.Move(x, y) })
	ta.frameUntil(t, tt, "the page live under the pointer", func() bool { return ta.live(restPhone) })
	if hasText(tt, locales.MirrorPaused()) {
		t.Error("the live page says it is paused")
	}
	ta.restAfter = rest
	ta.frameUntil(t, tt, "the page still under a resting pointer", func() bool { return ta.resting(restPhone) })
	ta.wakes(t, "the pointer moving on the still", func() { tt.Move(x+3, y) })
	ta.frameUntil(t, tt, "the page live as the pointer moves", func() bool { return ta.live(restPhone) })
	ta.restAfter = rest
	ta.frameUntil(t, tt, "the page still again", func() bool { return ta.resting(restPhone) })

	n := len(ta.api.Inputs())
	ta.wakes(t, "a click on the still", func() {
		tt.Press(x+3, y)
		tt.Release(x+3, y)
	})
	ta.frameUntil(t, tt, "the page live after a click", func() bool { return ta.live(restPhone) })
	if got := ta.api.Inputs()[n:]; len(got) > 0 {
		t.Errorf("a click on the paused picture reached the phone: %+v", got)
	}
	ta.frameUntil(t, tt, "the live picture seen", func() bool { return time.Since(ta.mirrors[restPhone].wokeAt) > wakeLook })
	tt.Press(x+3, y)
	tt.Release(x+3, y)
	ta.waitFor(t, "a click on the live picture", func() bool { return len(ta.api.Inputs()) > n })
	ta.restAfter = rest
	ta.frameUntil(t, tt, "the page still a last time", func() bool { return ta.resting(restPhone) })

	// A task starts: live at once, for as long as it runs.
	ta.api.Play(fakeapi.ThreePhones)
	ta.frameUntil(t, tt, "the page live for a task", func() bool { return ta.live(restPhone) })
}

// TestCoveredPageRests: the page and the phone's own window let the stream
// go though their windows build nothing.
func TestCoveredPageRests(t *testing.T) {
	for _, where := range []string{"page", "window"} {
		t.Run(where, func(t *testing.T) {
			ta := restApp(t, stayLive)
			if err := ta.api.Stop(restPhone); err != nil {
				t.Fatal(err)
			}
			ta.sync()
			var tt *mg.Tester
			if where == "page" {
				ta.selectPhone(restPhone)
				tt = mg.NewTester(ta.view, 1280, 820)
			} else {
				ta.openPhoneWindow(restPhone)
				tt = windowTester(ta, restPhone, 300, 640)
			}
			ta.frameUntil(t, tt, "the phone live", func() bool { return ta.live(restPhone) })
			// Its builds set the timer; set it again for a short time, and
			// build no more frames, nor read news from the gateway.
			m := ta.mirrors[restPhone]
			if !m.lookDue {
				t.Fatal("no timer to look at the live view again")
			}
			ta.restAfter, m.usedAt = 1500*time.Millisecond, time.Now()
			if ta.pageStill(*ta.device(restPhone), ta.taskOf(restPhone)) {
				t.Fatal("still right after use")
			}
			for end := time.Now().Add(20 * time.Second); !ta.resting(restPhone); time.Sleep(10 * time.Millisecond) {
				if time.Now().After(end) {
					t.Fatal("a window that builds nothing keeps the stream open")
				}
				ta.drain()
			}
		})
	}
}

// TestPhoneWindowRests: the phone's own window goes still as the page does,
// All phones' tile with it, and a task or the pointer brings both back.
func TestPhoneWindowRests(t *testing.T) {
	const rest = 1500 * time.Millisecond
	ta := restApp(t, stayLive)
	if err := ta.api.Stop(restPhone); err != nil {
		t.Fatal(err)
	}
	ta.sync()
	ta.selectPhone(allPhones)
	tt := mg.NewTester(ta.view, 1280, 820)
	ta.openPhoneWindow(restPhone)
	wt := windowTester(ta, restPhone, 300, 640)
	frames := func(cond func() bool) func() bool {
		return func() bool { tt.Frame(); return cond() }
	}
	ta.frameUntil(t, wt, "the window live", frames(func() bool { return ta.live(restPhone) }))
	ta.restAfter = rest
	ta.frameUntil(t, wt, "the window still", frames(func() bool { return ta.resting(restPhone) }))
	if !hasText(wt, locales.MirrorPaused()) || !hasText(tt, locales.MirrorNotLiveTile()) {
		t.Errorf("the still window and tile: %q, %q", wt.Texts(), tt.Texts())
	}
	scr, ok := wt.Find(locales.MirrorScreenLabel("iPhone 17"))
	if !ok {
		t.Fatalf("no screen: %q", wt.Texts())
	}
	ta.wakes(t, "the pointer coming onto the still", func() { wt.Move(scr.X+scr.W/2, scr.Y+scr.H/2) })
	ta.frameUntil(t, wt, "the window live under the pointer", frames(func() bool { return ta.live(restPhone) }))
	ta.restAfter = rest
	ta.frameUntil(t, wt, "the window still again", frames(func() bool { return ta.resting(restPhone) }))
	ta.wakes(t, "opening the page", func() { ta.selectPhone(restPhone); tt.Frame() }) // both live
	ta.frameUntil(t, wt, "both live", frames(func() bool { return ta.live(restPhone) }))
}

// TestPageStillUnlocked: when an unlocked iPhone's page may hold its
// picture, and what counts as use.
func TestPageStillUnlocked(t *testing.T) {
	idle := gateway.DeviceView{Info: driver.Info{ID: "iphone", Platform: driver.IOS, State: driver.StateOnline}, Status: gateway.DeviceIdle}
	held := idle
	held.Status = gateway.DeviceInControl
	android := idle
	android.Info.Platform = driver.Android
	locked := idle
	locked.Status = gateway.DeviceLocked
	working := &gateway.TaskView{ID: "t1", DeviceID: "iphone", State: gateway.TaskWorking}
	paused := &gateway.TaskView{ID: "t1", DeviceID: "iphone", State: gateway.TaskPaused}
	done := &gateway.TaskView{ID: "t1", DeviceID: "iphone", State: gateway.TaskDone}
	pic := mg.NewBitmap(image.NewRGBA(image.Rect(0, 0, 2, 4)))
	long := time.Now().Add(-time.Hour)
	setup := func(t *testing.T) (*testApp, *mirror) {
		ta := newTestApp(t, fakeapi.OnePhone)
		m := &mirror{a: ta.app, id: "iphone", state: "still", bitmap: pic, usedAt: long, lookedAt: long}
		ta.mirrors["iphone"] = m
		return ta, m
	}
	if pageRestAfter != time.Minute || pageLookFor != 10*time.Second {
		t.Errorf("the times: %v unlocked, %v locked", pageRestAfter, pageLookFor)
	}
	for _, tc := range []struct {
		name string
		d    gateway.DeviceView
		t    *gateway.TaskView
		want bool
	}{
		{"idle", idle, nil, true},
		{"after its task", idle, done, true},
		{"a task starts", idle, working, false},
		{"a paused task", idle, paused, false},
		{"the person takes control", held, nil, false},
		{"an Android phone", android, nil, false},
	} {
		ta, m := setup(t)
		if got := ta.pageStill(tc.d, tc.t); got != tc.want {
			t.Errorf("%s: pageStill = %v, want %v", tc.name, got, tc.want)
		}
		if tc.d.Info.Platform == driver.IOS && !tc.want {
			// What kept it live ended: the time starts now.
			if ta.pageStill(idle, done) || !m.lookDue {
				t.Errorf("%s, right after it ended: still", tc.name)
			}
		}
	}

	ta, m := setup(t)
	ta.needs = []gateway.NeedView{{ID: "n1", Kind: gateway.NeedHandoff, DeviceID: "iphone"}}
	if ta.pageStill(idle, nil) {
		t.Error("still with a handoff open")
	}
	ta, m = setup(t)
	ta.pin.unlocking["iphone"] = true
	if ta.pageStill(locked, nil) {
		t.Error("still while this computer unlocks the phone")
	}
	ta, m = setup(t)
	m.usedAt = time.Now().Add(-59 * time.Second)
	if ta.pageStill(idle, nil) {
		t.Error("still 59 s after the last use")
	}
	// The phone locks: its own, shorter time takes the place of the minute.
	by := m.lookBy
	m.state, m.lookedAt = "playing", time.Now().Add(-pageLookFor+200*time.Millisecond)
	if ta.pageStill(locked, nil) || !m.lookBy.Before(by) {
		t.Errorf("locked: the next look at %v, was %v", m.lookBy, by)
	}
	// A pointer that rested on the still while the phone locked.
	ta, m = setup(t)
	m.pointerOn = true
	if !ta.pageStill(locked, nil) {
		t.Error("the still opened again as the phone locked")
	}
}

// TestPausedPictureInput: on a picture that is not live, clicks, keys and
// text go no further than Pinky, but a click takes over from an agent at
// work; an Android phone's picture and a locked iPhone's take input as ever.
func TestPausedPictureInput(t *testing.T) {
	pic := mg.NewBitmap(image.NewRGBA(image.Rect(0, 0, 2, 4)))
	for _, tc := range []struct {
		name     string
		platform driver.Platform
		status   gateway.DeviceStatus
		state    string
		waking   bool
		task     bool
		inputs   bool // reach the phone
		takes    bool // the person takes over
	}{
		{"paused", driver.IOS, gateway.DeviceIdle, "still", false, false, false, false},
		{"waking", driver.IOS, gateway.DeviceIdle, "connecting", true, false, false, false},
		{"waking for a task", driver.IOS, gateway.DeviceWorking, "connecting", true, true, false, true},
		{"live", driver.IOS, gateway.DeviceIdle, "playing", false, false, true, false},
		{"locked", driver.IOS, gateway.DeviceLocked, "connecting", true, false, true, false},
		{"Android", driver.Android, gateway.DeviceIdle, "connecting", true, false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ta := newTestApp(t, fakeapi.OnePhone)
			ta.sync()
			if !tc.task {
				if err := ta.api.Stop("pixel-9"); err != nil {
					t.Fatal(err)
				}
			}
			ta.sync()
			d := ta.devices[0]
			d.Info.Platform, d.Status = tc.platform, tc.status
			if !tc.task {
				ta.tasks = nil
			}
			m := &mirror{a: ta.app, id: "pixel-9", state: tc.state, waking: tc.waking, bitmap: pic, openedAt: time.Now(),
				picW: 100, picH: 200, boxW: 100, boxH: 200}
			for _, ev := range []mg.InputEvent{
				{Kind: mg.InputPointerDown, X: 50, Y: 50}, {Kind: mg.InputPointerMove, X: 60, Y: 60}, {Kind: mg.InputPointerUp, X: 60, Y: 60},
				{Kind: mg.InputKeyDown, Key: mg.KeyEnter}, {Kind: mg.InputText, Text: "a"},
			} {
				ta.mirrorInput(m, d, ev)
			}
			flushed := make(chan struct{})
			ta.call("pixel-9", "", func() error { close(flushed); return nil })
			<-flushed
			if got := len(ta.api.Inputs()) > 0; got != tc.inputs {
				t.Errorf("inputs on the phone: %+v, want any: %v", ta.api.Inputs(), tc.inputs)
			}
			if got := ta.api.Devices()[0].Status == gateway.DeviceInControl; got != tc.takes {
				t.Errorf("in control: %v, want %v", got, tc.takes)
			}
			if ta.mirrorInput(m, d, mg.InputEvent{Kind: mg.InputKeyDown, Key: mg.KeyW, Mods: mg.Cmd}) {
				t.Error("the mirror took ⌘W")
			}
		})
	}
}

// TestPausedPillFits: the line on a paused picture shows whole on it, in
// each language, on the page and in the phone's window down to its least
// width. With PINKY_SCREENSHOTS it writes paused-<page|window>-<lang>.png.
func TestPausedPillFits(t *testing.T) {
	for _, lang := range testLanguages() {
		inLanguage(t, lang)
		img, _ := fakeCheckout(t, 393, 852, 3, lang == "zh-Hans")
		ta := newTestApp(t, fakeapi.ThreePhones)
		if err := ta.api.Stop(restPhone); err != nil {
			t.Fatal(err)
		}
		ta.sync()
		m := stillMirror(ta, restPhone, img)
		check := func(name string, tt *mg.Tester) {
			t.Helper()
			inLanguage(t, lang, tt)
			tt.SetScale(2)
			tt.Frame()
			m.hold()
			m.usedAt = time.Now().Add(-time.Hour)
			tt.Frame()
			tt.Frame()
			scr, ok := tt.Find(locales.MirrorScreenLabel("iPhone 17"))
			pill, ok2 := tt.Find(locales.MirrorPaused())
			if !ok || !ok2 {
				t.Fatalf("%s, %s: no paused picture: %q", lang, name, tt.Texts())
			}
			if pill.X < scr.X+4 || pill.X+pill.W > scr.X+scr.W-4 || pill.Y+pill.H > scr.Y+scr.H || pill.H > 70 {
				t.Errorf("%s, %s: the line is %v on the screen %v", lang, name, pill, scr)
			}
			if dir := os.Getenv("PINKY_SCREENSHOTS"); dir != "" {
				f, err := os.Create(filepath.Join(dir, "paused-"+name+"-"+langShort(lang)+".png"))
				if err != nil {
					t.Fatal(err)
				}
				defer f.Close()
				if err := png.Encode(f, tt.Image()); err != nil {
					t.Fatal(err)
				}
			}
		}
		ta.selectPhone(restPhone)
		check("page", mg.NewTester(ta.view, 1280, 820))
		ta.openPhoneWindow(restPhone)
		check("window", windowTester(ta, restPhone, 300, 640))
		check("narrow", windowTester(ta, restPhone, winMinW, 450))
	}
}

// wakeRig feeds input to an iPhone's mirror whose picture wakes when the
// test says so. Its clock is the mirror's times, moved back.
type wakeRig struct {
	ta *testApp
	m  *mirror
	d  gateway.DeviceView
	n  int // the inputs got has returned
}

func newWakeRig(t *testing.T) *wakeRig {
	t.Helper()
	ta := newTestApp(t, fakeapi.OnePhone)
	ta.sync()
	if err := ta.api.Stop("pixel-9"); err != nil {
		t.Fatal(err)
	}
	ta.sync()
	d := ta.devices[0]
	d.Info.Platform, d.Status = driver.IOS, gateway.DeviceIdle
	img := image.NewRGBA(image.Rect(0, 0, 100, 200))
	m := stillMirror(ta, "pixel-9", img)
	m.boxW, m.boxH = 100, 200
	r := &wakeRig{ta: ta, m: m, d: d}
	r.sleep()
	return r
}

// sleep has the still's stream open, without a picture yet.
func (r *wakeRig) sleep() {
	r.m.state, r.m.waking, r.m.openedAt = "connecting", true, time.Now()
}

// wake is the first new picture.
func (r *wakeRig) wake() { r.m.state, r.m.waking, r.m.wokeAt = "playing", false, time.Now() }

// pass lets d go by.
func (r *wakeRig) pass(d time.Duration) {
	for _, at := range []*time.Time{&r.m.wokeAt, &r.m.droppedAt} {
		if !at.IsZero() {
			*at = at.Add(-d)
		}
	}
}

func (r *wakeRig) send(evs ...mg.InputEvent) {
	for _, ev := range evs {
		r.ta.mirrorInput(r.m, r.d, ev)
	}
}

func (r *wakeRig) text(s string) {
	for _, c := range s {
		r.send(mg.InputEvent{Kind: mg.InputText, Text: string(c)})
	}
}

// got is what reached the phone since the last call: text as it is, keys
// and touches by name.
func (r *wakeRig) got() string {
	done := make(chan struct{})
	r.ta.call("pixel-9", "", func() error { close(done); return nil })
	<-done
	out := ""
	for _, in := range r.ta.api.Inputs()[r.n:] {
		switch in.Kind {
		case "text":
			out += in.Text
		case "key":
			out += "<" + string(in.Key) + ">"
		default:
			out += "<" + in.Kind + ">"
		}
	}
	r.n = len(r.ta.api.Inputs())
	return out
}

func (r *wakeRig) want(t *testing.T, what, want string) {
	t.Helper()
	if got := r.got(); got != want {
		t.Errorf("%s: %q reached the phone, want %q", what, got, want)
	}
}

// TestWakingInputTail: what began on a picture that was not live does not
// reach the phone in part: not the end of a word, a composition or a
// scroll, nor the second click of a double click.
func TestWakingInputTail(t *testing.T) {
	enter := mg.InputEvent{Kind: mg.InputKeyDown, Key: mg.KeyEnter}
	down := mg.InputEvent{Kind: mg.InputPointerDown, X: 50, Y: 50}
	move := mg.InputEvent{Kind: mg.InputPointerMove, X: 60, Y: 60}
	up := mg.InputEvent{Kind: mg.InputPointerUp, X: 60, Y: 60}
	scroll := mg.InputEvent{Kind: mg.InputScroll, X: 50, Y: 50, DY: 20, Precise: true}
	momentum := scroll
	momentum.Momentum = true
	const beat = 150 * time.Millisecond // between two keys

	t.Run("typing", func(t *testing.T) {
		r := newWakeRig(t)
		r.text("hel")
		r.wake()
		for _, c := range "lo" {
			r.pass(beat)
			r.text(string(c))
		}
		r.pass(beat)
		r.send(enter)
		r.want(t, "the rest of hello and Enter", "")
		r.pass(wakeQuiet)
		r.text("hi")
		r.send(enter)
		r.want(t, "after a pause", "hi<"+string(driver.KeyEnter)+">")
	})
	t.Run("typed long before the picture", func(t *testing.T) {
		r := newWakeRig(t)
		r.text("hel")
		r.pass(2 * time.Second)
		r.wake()
		r.pass(beat)
		r.text("lo")
		r.want(t, "right after the picture", "")
	})
	t.Run("pointer only", func(t *testing.T) {
		r := newWakeRig(t)
		r.send(mg.InputEvent{Kind: mg.InputPointerMove, X: 50, Y: 50, Button: -1})
		r.wake()
		r.pass(beat)
		r.text("a")
		r.want(t, "typing with nothing dropped", "a")
		r.pass(wakeLook)
		r.send(down, up)
		r.want(t, "a click on the picture seen", "<touch><touch>")
	})
	t.Run("double click", func(t *testing.T) {
		r := newWakeRig(t)
		r.send(down, up)
		r.wake()
		r.pass(beat)
		r.send(down, move)
		r.pass(time.Second) // held past every wait
		r.send(move, up)
		r.want(t, "the second click, a drag", "")
		r.send(down, up)
		r.want(t, "the next click", "<touch><touch>")
	})
	t.Run("scroll", func(t *testing.T) {
		r := newWakeRig(t)
		r.send(scroll)
		r.wake()
		for range 40 { // six seconds, past wakeBound
			r.pass(beat)
			r.send(momentum)
		}
		r.want(t, "the momentum of the scroll", "")
		r.pass(beat)
		r.send(scroll)
		if got := r.got(); got == "" {
			t.Error("a scroll that never pauses stays locked out")
		}
	})
	t.Run("never pausing", func(t *testing.T) {
		r := newWakeRig(t)
		r.text("hel")
		r.wake()
		for range 30 {
			r.pass(beat)
			r.text("x ")
		}
		r.want(t, "typing on and on", "")
		held := enter
		held.Repeat = true
		r.send(held)
		r.text("a")
		r.want(t, "after a held Enter", "")
		r.send(enter)
		r.text("next")
		r.want(t, "after the message's Enter", "next")
	})
	t.Run("Android", func(t *testing.T) {
		r := newWakeRig(t)
		r.d.Info.Platform = driver.Android
		r.text("a")
		r.wake()
		r.text("b")
		r.send(down, up)
		r.want(t, "all of it", "ab<touch><touch>")
	})
}

// TestDroppedInputShows: while what the person types goes nowhere a pill
// says so, and a composition shows only when its text would reach the phone.
func TestDroppedInputShows(t *testing.T) {
	r := newWakeRig(t)
	ta, m := r.ta, r.m
	tt := mg.NewTester(func(c *mg.Context) {
		mg.Box(c).Size(300, 600).Children(func() { ta.mirrorView(c, m, r.d, nil, 0, onPage) })
	}, 300, 600)
	compose := func(s string) { r.send(mg.InputEvent{Kind: mg.InputCompose, Text: s}) }
	shows := func(what string, pill, comp bool) {
		t.Helper()
		tt.Frame()
		if got := hasText(tt, locales.MirrorInputDropped()); got != pill {
			t.Errorf("%s: the pill shows %v, want %v", what, got, pill)
		}
		if got := hasText(tt, "nihao"); got != comp {
			t.Errorf("%s: the composition shows %v, want %v", what, got, comp)
		}
	}
	// It composes as the picture pauses.
	r.wake()
	r.pass(time.Second)
	compose("nihao")
	shows("live", false, true)
	m.state = "still"
	shows("paused", false, false)
	r.text("好")
	if m.compose != "" {
		t.Errorf("the dropped text left %q composing", m.compose)
	}
	shows("dropped text", true, false)

	r.sleep()
	compose("nihao")
	shows("composing while it wakes", true, false)
	r.wake()
	shows("right after the picture", true, false)
	r.pass(wakeQuiet)
	shows("after a pause", false, true)
	compose("")
	if m.compose != "" {
		t.Errorf("the canceled composition stays: %q", m.compose)
	}
	r.want(t, "all of it", "")

	// A click alone says nothing about typing.
	r.sleep()
	m.droppedAt = time.Time{}
	r.send(mg.InputEvent{Kind: mg.InputPointerDown, X: 5, Y: 5}, mg.InputEvent{Kind: mg.InputPointerUp, X: 5, Y: 5})
	shows("a click", false, false)
}

// TestHeldFingerKeepsLive: a finger held on the picture keeps it live, with
// a timer to look again, as its lift may bring no build.
func TestHeldFingerKeepsLive(t *testing.T) {
	for name, hold := range map[string]func(*mirror){
		"touch":  func(m *mirror) { m.down = true },
		"scroll": func(m *mirror) { m.scrolling = true },
		"pinch":  func(m *mirror) { m.pinch = &mirrorPinch{} },
	} {
		r := newWakeRig(t)
		r.wake()
		m := r.m
		m.usedAt = time.Now().Add(-time.Hour)
		hold(m)
		if r.ta.pageStill(r.d, nil) || !m.lookDue {
			t.Errorf("%s: held under the finger, or no timer (%v)", name, m.lookDue)
		}
		m.down, m.scrolling, m.pinch = false, false, nil
		if r.ta.pageStill(r.d, nil) {
			t.Errorf("%s: still right after the lift", name)
		}
	}
}

// TestUnlockedByHandStaysLive: an iPhone unlocked on its live picture, under
// a pointer that rested there, gets its minute; one unlocked in the
// person's hands while Pinky shows a still keeps its camera.
func TestUnlockedByHandStaysLive(t *testing.T) {
	for state, want := range map[string]bool{"playing": false, "still": true} {
		r := newWakeRig(t)
		m := r.m
		m.state, m.waking, m.pointerOn = state, false, true
		m.usedAt = time.Now().Add(-time.Hour)
		m.lookedAt = m.usedAt
		locked := r.d
		locked.Status = gateway.DeviceLocked
		if got := r.ta.pageStill(locked, nil); got != want {
			t.Fatalf("%s, locked: pageStill = %v, want %v", state, got, want)
		}
		if got := r.ta.pageStill(r.d, nil); got != want {
			t.Errorf("%s, unlocked: pageStill = %v, want %v", state, got, want)
		}
	}
}

// TestLockedWithoutPictureGivesUp: a locked iPhone's stream that has sent no
// picture when its window gets covered closes after stillGiveUp, with no
// more builds, and a window that goes on building does not open it at once
// again; the pointer does.
func TestLockedWithoutPictureGivesUp(t *testing.T) {
	ta := newTestApp(t, fakeapi.ThreePhones)
	ta.sync()
	if err := ta.api.Stop(restPhone); err != nil {
		t.Fatal(err)
	}
	ta.sync()
	ta.selectPhone(restPhone)
	d := ta.device(restPhone)
	d.Status = gateway.DeviceLocked
	closed := false
	m := &mirror{a: ta.app, id: restPhone, state: "connecting", opening: true, gen: 1, openedAt: time.Now(),
		cancel: func() { closed = true }}
	ta.mirrors[restPhone] = m
	ta.stillFor(restPhone) // the page's last build
	if left := time.Until(m.lookBy); !m.lookDue || left < stillGiveUp-time.Second || left > stillGiveUp {
		t.Fatalf("no timer to give up: due %v, in %v", m.lookDue, left)
	}
	m.lookDue = false
	m.openedAt = time.Now().Add(300*time.Millisecond - stillGiveUp)
	ta.restMirrors()
	if closed || !m.lookDue {
		t.Fatalf("closed early (%v) or no timer (%v)", closed, m.lookDue)
	}
	for end := time.Now().Add(10 * time.Second); !closed; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the stream stays open")
		}
		ta.drain()
	}
	if ta.stillFor(restPhone); m.state != "still" {
		t.Errorf("the next build opened it again: %s", m.state)
	}
	m.pointerOn, m.usedAt = true, time.Now()
	if ta.pageStill(*d, nil) {
		t.Error("the pointer does not open it")
	}
}

// TestLatePictureDropsNothingMore: a first picture that comes long after
// the stream opened, when input went to the phone again, does not cut off
// what is being typed.
func TestLatePictureDropsNothingMore(t *testing.T) {
	r := newWakeRig(t)
	r.text("x")
	r.want(t, "typing while it wakes", "")
	r.pass(stillGiveUp)
	r.m.openedAt = r.m.openedAt.Add(-stillGiveUp)
	r.text("hel")
	r.wake()
	r.text("lo")
	r.send(mg.InputEvent{Kind: mg.InputKeyDown, Key: mg.KeyEnter})
	r.want(t, "typing across a late picture", "hello<"+string(driver.KeyEnter)+">")
}

// TestUnlockedAfterGivingUpOpens: an iPhone whose lock screen gave no
// picture shows one once it is unlocked.
func TestUnlockedAfterGivingUpOpens(t *testing.T) {
	ta := newTestApp(t, fakeapi.ThreePhones)
	ta.sync()
	if err := ta.api.Stop(restPhone); err != nil {
		t.Fatal(err)
	}
	ta.sync()
	ta.selectPhone(restPhone)
	d := ta.device(restPhone)
	d.Status = gateway.DeviceLocked
	m := &mirror{a: ta.app, id: restPhone, state: "still", gen: 1, gaveUp: time.Now(), wasLocked: true}
	ta.mirrors[restPhone] = m
	if !ta.pageStill(*d, nil) || ta.stillFor(restPhone).state != "still" {
		t.Fatal("opened again while locked")
	}
	d.Status = gateway.DeviceIdle
	if !ta.pageStill(*d, nil) {
		t.Fatal("unlocking on a still counts as use")
	}
	if ta.stillFor(restPhone).state == "still" {
		t.Fatal("no stream for a picture once it is unlocked")
	}
}

// TestWindowClosesUnderAFinger: closing the phone's own window while the
// button is down lifts the finger, which would hold the stream open.
func TestWindowClosesUnderAFinger(t *testing.T) {
	r := newWakeRig(t)
	r.wake()
	r.pass(time.Minute)
	r.m.inputOn = onWindow
	pw := &phoneWin{mirror: r.m}
	r.ta.phoneWins["pixel-9"] = pw
	r.send(mg.InputEvent{Kind: mg.InputPointerDown, X: 50, Y: 50}, mg.InputEvent{Kind: mg.InputPointerMove, X: 60, Y: 60})
	r.ta.closePhoneWindow("pixel-9")
	if r.m.down {
		t.Error("the finger is still down")
	}
	r.got() // waits until all were sent
	in := r.ta.api.Inputs()
	if last := in[len(in)-1]; last.Action != driver.TouchUp {
		t.Errorf("the last input is %+v, want the lift", last)
	}
}
