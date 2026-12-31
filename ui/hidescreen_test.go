package ui

import (
	"context"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	mg "github.com/egoist/mygo/ui"

	"github.com/DIYgod/pinky/cmd/pinky/locales"
	"github.com/DIYgod/pinky/internal/approval"
	"github.com/DIYgod/pinky/internal/driver"
	"github.com/DIYgod/pinky/internal/gateway"
	"github.com/DIYgod/pinky/ui/fakeapi"
)

// streamCounter counts the streams the client asks for, and opens none.
type streamCounter struct {
	*fakeapi.API
	own, agent atomic.Int32
}

func (s *streamCounter) Stream(context.Context, string, driver.StreamOptions) (driver.Stream, error) {
	s.own.Add(1)
	return nil, fmt.Errorf("no streams in this test: %w", driver.ErrOffline)
}

func (s *streamCounter) AgentStream(context.Context, string, driver.StreamOptions) (driver.Stream, error) {
	s.agent.Add(1)
	return nil, fmt.Errorf("not open yet: %w", driver.ErrNotFound)
}

// hideTest is a client with one idle phone that works in the background,
// whose views the test sets itself.
type hideTest struct {
	*testApp
	api    *streamCounter
	tt, wt *mg.Tester // the main window, and the phone's own
}

const hidePhone = "pixel-9"

func newHideTest(t *testing.T, hide bool) *hideTest {
	t.Helper()
	ta := newTestApp(t, fakeapi.Companion) // one phone and no script
	if err := ta.api.SetBackground(hidePhone, true); err != nil {
		t.Fatal(err)
	}
	ta.sync()
	h := &hideTest{testApp: ta, api: &streamCounter{API: ta.api}}
	ta.app.api = h.api
	ta.app.videoErr = nil
	if hide {
		ta.settings.HidePhoneScreen = map[string]bool{hidePhone: true}
	}
	h.tt = mg.NewTester(ta.view, 1280, 820)
	return h
}

// frames builds the windows a few times, running what was posted, long
// enough for a mirror to ask for its stream.
func (h *hideTest) frames() {
	for range 6 {
		h.mu.Lock()
		q := h.q
		h.q = nil
		h.mu.Unlock()
		for _, fn := range q {
			fn()
		}
		h.tt.Frame()
		if h.wt != nil && h.phoneWins[hidePhone] != nil {
			h.wt.Frame()
		}
		time.Sleep(3 * time.Millisecond)
	}
}

// work gives the phone a running task, in the background or not.
func (h *hideTest) work(id string, state gateway.TaskState, ownScreen bool) {
	h.tasks = []gateway.TaskView{{ID: id, DeviceID: hidePhone, Agent: "Claude Code", Title: "Lunch", State: state, Started: time.Now()}}
	h.devices[0].TaskID, h.devices[0].OwnScreen, h.devices[0].Status = id, ownScreen, gateway.DeviceWorking
	h.afterRefresh(false)
}

func (h *hideTest) endWork() {
	h.tasks[0].State, h.tasks[0].Ended = gateway.TaskDone, time.Now()
	h.devices[0].TaskID, h.devices[0].OwnScreen, h.devices[0].Status = "", false, gateway.DeviceIdle
	h.afterRefresh(false)
}

// want checks whether a window shows the phone's own screen or the card.
func (h *hideTest) want(t *testing.T, what string, tt *mg.Tester, shown bool) {
	t.Helper()
	h.frames()
	_, live := tt.Find(locales.MirrorScreenLabel("Pixel 9"))
	_, once := tt.Find(locales.PhoneHiddenShowLabel("Pixel 9"))
	if live != shown || once == shown {
		t.Errorf("%s: the screen shows: %v, Show once: %v; want %v, %v: %q", what, live, once, shown, !shown, tt.Texts())
	}
}

func (h *hideTest) showOnce(t *testing.T, tt *mg.Tester) {
	t.Helper()
	if err := tt.Click(locales.PhoneHiddenShowLabel("Pixel 9")); err != nil {
		t.Fatal(err)
	}
}

func (h *hideTest) openWindow() {
	h.openPhoneWindow(hidePhone)
	h.wt = windowTester(h.testApp, hidePhone, 300, 640)
}

// addPhone lists a second phone, so that All phones stays.
func (h *hideTest) addPhone() {
	d := h.devices[0]
	d.Info.ID, d.Info.Name, d.Info.State, d.Status = "other", "Other", driver.StateOffline, gateway.DeviceOffline
	h.devices = append(h.devices, d)
}

// Off, as at first, or on for a phone that does not work in the background,
// nothing changes: the page, the tile and the window show the screen.
func TestHideScreenOff(t *testing.T) {
	for _, bg := range []bool{true, false} {
		h := newHideTest(t, !bg)
		h.bg.on[hidePhone] = bg
		h.openWindow()
		h.want(t, "the page", h.tt, true)
		h.want(t, "the window", h.wt, true)
		h.closePhoneWindow(hidePhone)
		h.addPhone()
		h.selectPhone(allPhones)
		h.frames()
		if hasText(h.tt, locales.PhoneHiddenTitle()) || h.mirrors[hidePhone] == nil {
			t.Errorf("background %v: the tile does not show the screen: %q", bg, h.tt.Texts())
		}
		if h.api.own.Load() == 0 {
			t.Errorf("background %v: no stream", bg)
		}
	}
}

// On, an idle phone's page, tile and window show the card, and no stream
// opens for them.
func TestHideScreenHides(t *testing.T) {
	h := newHideTest(t, true)
	h.addPhone()
	h.openWindow()
	h.want(t, "the page", h.tt, false)
	h.want(t, "the window", h.wt, false)
	if !hasText(h.tt, locales.PhoneHiddenTitle()) || !hasText(h.wt, locales.PhoneHiddenTitle()) {
		t.Errorf("no words: %q, %q", h.tt.Texts(), h.wt.Texts())
	}
	h.selectPhone(allPhones)
	h.want(t, "the tile", h.tt, false)
	// An idle, locked phone asks nothing of the person.
	h.devices[0].Status = gateway.DeviceLocked
	h.want(t, "a locked phone's tile", h.tt, false)
	if n := h.api.own.Load(); n != 0 || len(h.mirrors) != 0 {
		t.Errorf("%d streams, mirrors %v; want none", n, h.mirrors)
	}
}

// Switched on, an open stream closes at once with its picture, without a
// build of the phone's own window, which may be covered; switched off, the
// screen is back.
func TestHideScreenSwitch(t *testing.T) {
	h := newHideTest(t, false)
	var saved []Settings
	h.opt.OnSettings = func(_, s Settings) { saved = append(saved, s) }
	h.openWindow()
	h.want(t, "the window", h.wt, true)
	m := stillMirror(h.testApp, hidePhone, image.NewRGBA(image.Rect(0, 0, 9, 20)))
	h.frames()
	if h.phoneWins[hidePhone].mirror != m {
		t.Fatal("the window does not show the test's mirror")
	}
	h.page, h.set.sec = pageSettings, secPhones
	h.tt.Frame()
	if err := h.tt.Click(locales.PhoneHideScreen()); err != nil {
		t.Fatal(err)
	}
	if !m.closed || h.mirrors[hidePhone] != nil || h.phoneWins[hidePhone].mirror != nil {
		t.Errorf("the open stream stays: closed %v, mirrors %v", m.closed, h.mirrors)
	}
	if len(saved) != 1 || !saved[0].HidePhoneScreen[hidePhone] {
		t.Fatalf("saved %+v", saved)
	}
	h.want(t, "the window, on", h.wt, false)
	if err := h.tt.Click(locales.PhoneHideScreen()); err != nil {
		t.Fatal(err)
	}
	if len(saved) != 2 || saved[1].HidePhoneScreen[hidePhone] || !saved[0].HidePhoneScreen[hidePhone] {
		t.Fatalf("saved %+v", saved)
	}
	h.want(t, "the window, off again", h.wt, true)

	// Without background work the switch is not offered.
	h.bg.on[hidePhone] = false
	h.frames()
	if hasText(h.tt, locales.PhoneHideScreen()) {
		t.Error("the switch shows without background work")
	}
}

// The switch is in ⋯ under the mirror too, and takes effect there.
func TestHideScreenMenu(t *testing.T) {
	h := newHideTest(t, false)
	h.want(t, "the page", h.tt, true)
	if err := h.tt.Click(locales.PhoneMoreControls()); err != nil {
		t.Fatal(err)
	}
	h.tt.Frame()
	sw, ok := h.tt.AccessByRole(mg.RoleSwitch, locales.PhoneHideScreen())
	if !ok {
		t.Fatalf("no switch: %q", h.tt.Texts())
	}
	clickMid(h.tt, sw.Bounds)
	h.want(t, "the page, on", h.tt, false)
	if len(h.mirrors) != 0 {
		t.Errorf("mirrors %v", h.mirrors)
	}
	// Take screenshot is off, with nothing to save, and says why.
	shot, ok := h.tt.Access(locales.PhoneTakeScreenshot())
	if !ok || !shot.Disabled || shot.Description != locales.PhoneHiddenFirst() {
		t.Errorf("Take screenshot while hidden: %+v", shot)
	}
	clickMid(h.tt, shot.Bounds)
	if h.frames(); len(h.toasts) != 0 || !h.more[hidePhone] {
		t.Errorf("Take screenshot took a click: toasts %q", h.toasts)
	}
}

// Show once shows the screen where it was clicked, until the person leaves
// there or a task starts.
func TestHideScreenShowOnce(t *testing.T) {
	h := newHideTest(t, true)
	h.addPhone()
	h.openWindow()
	h.frames()
	h.showOnce(t, h.tt)
	h.want(t, "the page, once", h.tt, true)
	h.want(t, "the window beside it", h.wt, false)
	if h.api.own.Load() == 0 {
		t.Error("no stream for the screen shown once")
	}
	h.page = pageActivity
	h.frames()
	if len(h.mirrors) != 0 {
		t.Errorf("the stream stays after the page: %v", h.mirrors)
	}
	h.selectPhone(hidePhone)
	h.want(t, "the page, left", h.tt, false)

	// Hiding the main window leaves its page.
	h.showOnce(t, h.tt)
	h.want(t, "the page, once more", h.tt, true)
	h.mainHid()
	h.hidAt = time.Time{} // it shows again
	h.want(t, "the page, hidden and shown", h.tt, false)

	// The tile.
	h.selectPhone(allPhones)
	h.frames()
	h.showOnce(t, h.tt)
	h.frames()
	if h.sel != allPhones || h.mirrors[hidePhone] == nil {
		t.Errorf("the tile, once: selected %q, mirrors %v", h.sel, h.mirrors)
	}
	h.selectPhone(hidePhone)
	h.want(t, "the page after the tile", h.tt, false)

	// The window, which another page of the main window does not end.
	h.showOnce(t, h.wt)
	h.page = pageActivity
	h.want(t, "the window, once", h.wt, true)
	h.closePhoneWindow(hidePhone)
	h.openWindow()
	h.want(t, "the window, opened again", h.wt, false)

	// A task that starts ends it, also when it is over by the next build.
	h.selectPhone(hidePhone)
	h.frames()
	h.showOnce(t, h.tt)
	h.showOnce(t, h.wt)
	h.want(t, "the page before a task", h.tt, true)
	h.work("t1", gateway.TaskWorking, false)
	if len(h.mirrors) != 0 {
		t.Errorf("a task started, and the phone's stream stays: %v", h.mirrors)
	}
	h.endWork()
	h.want(t, "the page after a task", h.tt, false)
	h.want(t, "the window after a task", h.wt, false)
}

// A background task shows the agent's display, and never the phone's own
// screen before that opens; the person can still choose it for the task.
func TestHideScreenBackgroundTask(t *testing.T) {
	h := newHideTest(t, true)
	h.openWindow()
	h.frames()
	h.showOnce(t, h.tt)
	h.work("t1", gateway.TaskWorking, false)
	h.frames()
	am := h.mirrors["agent:"+hidePhone]
	if am == nil || !am.missing() {
		t.Fatalf("agent's mirror %+v", am)
	}
	h.want(t, "the page before the display opens", h.tt, false)
	h.want(t, "the window", h.wt, false)
	if !hasText(h.wt, locales.PhoneWorksInBackground("Claude Code")) {
		t.Errorf("the window: %q", h.wt.Texts())
	}
	n := gateway.NeedView{ID: "n1", Kind: gateway.NeedApproval, DeviceID: hidePhone, TaskID: "t1",
		Screenshot: image.NewRGBA(image.Rect(0, 0, 9, 20))}
	h.setNeeds([]gateway.NeedView{n})
	if h.want(t, "the page with an approval", h.tt, false); !h.cardShot(n) {
		t.Error("the approval's card leaves its screenshot out while the page shows none")
	}
	h.setNeeds(nil)

	own := h.api.own.Load()
	am.state, am.err = "playing", nil // it opens
	h.frames()
	if _, ok := h.tt.Find(locales.MirrorAgentScreenLabel("Claude Code", "Pixel 9")); !ok {
		t.Errorf("the page does not show the agent's display: %q", h.tt.Texts())
	}
	if h.cardShot(n) {
		t.Error("the approval's card repeats the display beside it")
	}
	if own != 0 && h.api.own.Load() != own {
		t.Error("the phone's own stream opened during the task")
	}
	if err := h.tt.Click(locales.PhonePhoneScreen()); err != nil {
		t.Fatal(err)
	}
	h.want(t, "the phone's screen chosen", h.tt, true)
	h.page = pageActivity
	h.frames()
	h.selectPhone(hidePhone)
	h.frames()
	if _, ok := h.tt.Find(locales.MirrorScreenLabel("Pixel 9")); ok {
		t.Error("the choice outlives the page")
	}
	h.endWork()
	h.want(t, "the page after the task", h.tt, false)
}

// The screen shows as ever when the person has to act on the phone, and
// while a task works on its own screen.
func TestHideScreenShowsWhenNeeded(t *testing.T) {
	need := func(k gateway.NeedKind, task string) func(*hideTest) {
		return func(h *hideTest) {
			h.setNeeds([]gateway.NeedView{{ID: "n1", Kind: k, DeviceID: hidePhone, TaskID: task, Agent: "Claude Code", Title: "Sign in"}})
		}
	}
	for _, tc := range []struct {
		name string
		set  func(h *hideTest)
	}{
		{"in control", func(h *hideTest) { h.devices[0].Status = gateway.DeviceInControl }},
		{"a handoff", func(h *hideTest) {
			h.work("t1", gateway.TaskWaiting, false)
			need(gateway.NeedHandoff, "t1")(h)
		}},
		{"an unlock for a task on the phone's own screen", func(h *hideTest) {
			h.work("t1", gateway.TaskWorking, true)
			h.devices[0].Status = gateway.DeviceLocked
			need(gateway.NeedUnlock, "t1")(h)
		}},
		{"a setup step", need(gateway.NeedSetup, "")},
		{"a paused task", func(h *hideTest) { h.work("t1", gateway.TaskPaused, false) }},
		{"a task on the phone's own screen", func(h *hideTest) { h.work("t1", gateway.TaskWorking, true) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHideTest(t, true)
			h.openWindow()
			h.want(t, "the page before", h.tt, false)
			tc.set(h)
			h.want(t, "the page", h.tt, true)
			h.want(t, "the window", h.wt, true)
			h.setNeeds(nil)
			h.tasks, h.devices[0].Status = nil, gateway.DeviceIdle
			h.devices[0].TaskID, h.devices[0].OwnScreen = "", false
			h.want(t, "the page after", h.tt, false)
			if len(h.mirrors) != 0 {
				t.Errorf("a stream stays: %v", h.mirrors)
			}
		})
	}
}

// An approval of no task, as when an agent asks to use the phone again
// after a Stop, does not show the hidden screen.
func TestHideScreenApprovalAfterStop(t *testing.T) {
	h := newHideTest(t, true)
	h.openWindow()
	h.work("t1", gateway.TaskWorking, false)
	h.endWork()
	h.tasks[0].State = gateway.TaskStopped
	h.setNeeds([]gateway.NeedView{{ID: "n1", Kind: gateway.NeedApproval, Approval: approval.KindAfterStop, DeviceID: hidePhone,
		Agent: "Claude Code", Title: "Let Claude Code use Pixel 9 again?"}})
	h.devices[0].Status = gateway.DeviceNeedsYou
	h.want(t, "the page", h.tt, false)
	h.want(t, "the window", h.wt, false)
	if n := h.api.own.Load(); n != 0 {
		t.Errorf("%d streams of the phone's own screen", n)
	}
}

// A locked phone's unlock card, listed until a background task's display
// opens and maybe kept after, does not show the hidden screen. It shows once
// the task moves to it.
func TestHideScreenLockedBackgroundTask(t *testing.T) {
	h := newHideTest(t, true)
	h.openWindow()
	unlock := []gateway.NeedView{{ID: "unlock:" + hidePhone, Kind: gateway.NeedUnlock, DeviceID: hidePhone, TaskID: "t1", Agent: "Claude Code"}}
	// The card may come before the task it is for.
	h.devices[0].Status = gateway.DeviceLocked
	h.setNeeds(unlock)
	h.want(t, "the page before the task", h.tt, false)
	h.work("t1", gateway.TaskWorking, false)
	h.devices[0].Status = gateway.DeviceLocked
	h.want(t, "the page before the display opens", h.tt, false)
	h.want(t, "the window", h.wt, false)

	am := h.mirrors["agent:"+hidePhone]
	am.state, am.err = "playing", nil // it opens; the card stays
	h.devices[0].Status = gateway.DeviceWorking
	h.want(t, "the window beside the agent's display", h.wt, false)
	if _, ok := h.tt.Find(locales.MirrorAgentScreenLabel("Claude Code", "Pixel 9")); !ok {
		t.Errorf("the page does not show the agent's display: %q", h.tt.Texts())
	}
	if n := h.api.own.Load(); n != 0 {
		t.Errorf("%d streams of the phone's own screen", n)
	}

	am.state, am.err = "failed", fmt.Errorf("%w (%w)", gateway.ErrOwnScreen, driver.ErrNotFound)
	am.ownTask = "t1"
	h.devices[0].OwnScreen, h.devices[0].Status = true, gateway.DeviceLocked
	h.want(t, "the page on the phone's own screen", h.tt, true)
	h.want(t, "the window on the phone's own screen", h.wt, true)
	if h.api.own.Load() == 0 {
		t.Error("no stream of the phone's own screen")
	}
}

// In the smallest window every item of ⋯ can be reached, also with the
// lengths of Unlock without asking open: the menu scrolls.
func TestMoreMenuInSmallWindow(t *testing.T) {
	const w, height = 960, 620
	for _, lang := range []string{"en", "zh-Hans", "ja"} {
		for _, lengths := range []bool{false, true} {
			h := newHideTest(t, true)
			h.tt = mg.NewTester(h.view, w, height)
			inLanguage(t, lang, h.tt)
			h.frames()
			if err := h.tt.Click(locales.PhoneMoreControls()); err != nil {
				t.Fatal(err)
			}
			if lengths {
				h.uw.choosing, h.uw.where = hidePhone, "menu"
			}
			h.frames()
			h.tt.Advance(time.Second)
			h.tt.Frame()
			reach := func(name string) mg.Rect {
				t.Helper()
				it, ok := h.tt.Access(name)
				if !ok || it.Bounds.H < 28 || it.Bounds.Y < 0 || it.Bounds.Y+it.Bounds.H > height {
					t.Errorf("%s, lengths %v: %q is out of reach at %v", lang, lengths, name, it.Bounds)
				}
				return it.Bounds
			}
			top := reach(locales.PhoneTakeScreenshot())
			h.tt.Scroll(top.X+top.W/2, height/2, 0, 1000)
			h.tt.Advance(time.Second)
			h.tt.Frame()
			reach(locales.RemovePhoneMenu())
			if dir := os.Getenv("PINKY_SCREENSHOTS"); dir != "" && lengths {
				f, err := os.Create(filepath.Join(dir, "small-menu-"+lang+".png"))
				if err != nil {
					t.Fatal(err)
				}
				if err := png.Encode(f, h.tt.Image()); err != nil {
					t.Fatal(err)
				}
				f.Close()
			}
			if err := h.tt.Click(locales.RemovePhoneMenu()); err != nil {
				t.Fatal(err)
			}
			if !h.rm.open {
				t.Errorf("%s, lengths %v: Remove did not open its dialog", lang, lengths)
			}
		}
	}
}

// On a canvas too, a hidden screen is a card with Show once, which lasts
// until the person leaves the canvas; no stream opens for it, its keys are
// off, and shown small it is the card without the button.
func TestHideScreenCanvas(t *testing.T) {
	h := newHideTest(t, true)
	h.addToCanvas(h.newCanvas(), hidePhone, nil)
	id := h.cv.id
	h.want(t, "on the canvas", h.tt, false)
	if n := h.api.own.Load(); n != 0 || h.mirrors[hidePhone] != nil {
		t.Errorf("%d streams for a hidden screen, mirror %v", n, h.mirrors[hidePhone])
	}
	if k, ok := h.tt.Access(locales.PhoneKeyHome()); !ok || !k.Disabled {
		t.Errorf("Home on the hidden screen: %+v", k)
	}
	h.showOnce(t, h.tt)
	h.want(t, "shown once", h.tt, true)
	h.page = pageSettings
	h.frames()
	h.openCanvas(id)
	h.want(t, "back on the canvas", h.tt, false)

	h.canvas(id).Zoom = 0.3
	h.frames()
	if _, ok := h.tt.Find(locales.PhoneHiddenShowLabel("Pixel 9")); ok || !hasText(h.tt, locales.PhoneHiddenTitle()) {
		t.Errorf("small: %q", h.tt.Texts())
	}
	h.setHideScreen(hidePhone, false)
	h.frames()
	if _, ok := h.tt.Find(locales.MirrorScreenLabel("Pixel 9")); !ok {
		t.Errorf("the switch off: %q", h.tt.Texts())
	}
}

// What the person shows of a hidden screen on one canvas does not show on
// another, nor on the phone's page, not even for the first build: no stream
// opens for it.
func TestHideScreenOtherCanvas(t *testing.T) {
	h := newHideTest(t, true)
	one, two := h.newCanvas(), h.newCanvas()
	h.addToCanvas(two, hidePhone, nil)
	h.addToCanvas(one, hidePhone, nil)
	h.frames()
	h.showOnce(t, h.tt)
	h.want(t, "canvas 1, once", h.tt, true)
	own := h.api.own.Load()
	h.openCanvas(two)
	h.want(t, "canvas 2", h.tt, false)
	h.openCanvas(one)
	h.want(t, "canvas 1 again", h.tt, false)
	if n := h.api.own.Load(); n != own {
		t.Errorf("%d more streams of the hidden screen", n-own)
	}
}

func TestHideScreenChosenElsewhere(t *testing.T) {
	h := newHideTest(t, true)
	one, two := h.newCanvas(), h.newCanvas()
	h.addToCanvas(one, hidePhone, nil)
	h.addToCanvas(two, hidePhone, nil)
	places := []struct {
		name string
		open func()
	}{
		{"the page", func() { h.selectPhone(hidePhone) }},
		{"canvas 1", func() { h.openCanvas(one) }},
		{"canvas 2", func() { h.openCanvas(two) }},
	}
	h.work("t1", gateway.TaskWorking, false)
	h.frames()
	for i, from := range places {
		for j, to := range places {
			if i == j {
				continue
			}
			from.open()
			h.frames()
			am := h.mirrors["agent:"+hidePhone]
			if am == nil {
				t.Fatalf("%s: no agent's mirror", from.name)
			}
			am.state, am.err = "playing", nil // the display is open
			h.frames()
			if err := h.tt.Click(locales.PhonePhoneScreen()); err != nil {
				t.Fatalf("%s: %v", from.name, err)
			}
			h.want(t, from.name+", chosen", h.tt, true)
			own := h.api.own.Load()
			to.open()
			h.frames()
			if _, ok := h.tt.Find(locales.MirrorScreenLabel("Pixel 9")); ok || h.api.own.Load() != own || h.mirrors[hidePhone] != nil {
				t.Errorf("chosen on %s, the phone's own screen shows on %s", from.name, to.name)
			}
		}
	}
}

// Removing the phone forgets the choice.
func TestHideScreenForgotten(t *testing.T) {
	h := newHideTest(t, true)
	h.forgetPhone(hidePhone, false)
	if len(h.settings.HidePhoneScreen) != 0 {
		t.Errorf("kept %v", h.settings.HidePhoneScreen)
	}
}

// TestHideScreenShots draws the card and the switches into
// $PINKY_SCREENSHOTS, in the app's three languages.
func TestHideScreenShots(t *testing.T) {
	dir := os.Getenv("PINKY_SCREENSHOTS")
	if dir == "" {
		t.Skip("set PINKY_SCREENSHOTS to a folder to write the screenshots")
	}
	for _, lang := range []string{"en", "zh-Hans", "ja"} {
		t.Run(lang, func(t *testing.T) {
			inLanguage(t, lang)
			for _, dark := range []bool{false, true} {
				hideShots(t, dir, lang, dark)
			}
		})
	}
}

func hideShots(t *testing.T, dir, lang string, dark bool) {
	h := newHideTest(t, true)
	h.addPhone()
	h.openWindow()
	inLanguage(t, lang, h.tt, h.wt)
	save := func(name string, tt *mg.Tester) {
		tt.SetScale(2)
		tt.SetDark(dark)
		h.frames()
		tt.Advance(time.Second) // past the transitions
		tt.Frame()
		f, err := os.Create(filepath.Join(dir, fmt.Sprintf("%s-%s-%s.png", name, lang, map[bool]string{false: "light", true: "dark"}[dark])))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}
	save("hide-page", h.tt)
	save("hide-window", h.wt)
	if err := h.tt.Click(locales.PhoneMoreControls()); err != nil {
		t.Fatal(err)
	}
	save("hide-menu", h.tt)
	h.more[hidePhone] = false
	h.selectPhone(allPhones)
	save("hide-tile", h.tt)
	h.page, h.set.sec = pageSettings, secPhones
	save("hide-settings", h.tt)
}
