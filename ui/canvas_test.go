package ui

import (
	"encoding/json"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	mg "github.com/egoist/mygo/ui"

	"github.com/DIYgod/pinky/cmd/pinky/locales"
	"github.com/DIYgod/pinky/internal/driver"
	"github.com/DIYgod/pinky/internal/gateway"
	"github.com/DIYgod/pinky/internal/video"
	"github.com/DIYgod/pinky/ui/fakeapi"
)

// canvasApp is a client with eight phones, no task running, and a canvas
// open with the phones named.
func canvasApp(t *testing.T, phones ...string) (*testApp, *Canvas) {
	t.Helper()
	ta := newTestApp(t, fakeapi.ManyPhones)
	ta.sync()
	if err := ta.api.StopAll(); err != nil {
		t.Fatal(err)
	}
	ta.waitFor(t, "the tasks to stop", func() bool { return !ta.anyRunning() })
	id := ta.newCanvas()
	ta.openCanvas(id)
	for _, p := range phones {
		if ta.device(p) == nil {
			t.Fatalf("no phone %s", p)
		}
		ta.addToCanvas(id, p, nil)
	}
	return ta, ta.canvas(id)
}

// findScreen returns where the phone's screen shows.
func findScreen(t *testing.T, tt *mg.Tester, name string) mg.Rect {
	t.Helper()
	r, ok := tt.Find(locales.MirrorScreenLabel(name))
	if !ok || r.W <= 0 {
		t.Fatalf("no screen of %s: %q", name, tt.Texts())
	}
	return r
}

func center(r mg.Rect) (x, y float32) { return r.X + r.W/2, r.Y + r.H/2 }

// drag presses at x, y, moves by dx, dy in steps, and lets go.
func drag(tt *mg.Tester, x, y, dx, dy float32) {
	tt.Move(x, y)
	tt.Press(x, y)
	for i := float32(1); i <= 4; i++ {
		tt.Move(x+dx*i/4, y+dy*i/4)
		tt.Frame()
	}
	tt.Release(x+dx, y+dy)
	tt.Frame()
}

// TestCanvasFromTheSidebar: New canvas in the sidebar makes one and opens
// it, its button adds phones, a phone's right-click menu adds that phone,
// and the canvas's own renames and deletes it.
func TestCanvasFromTheSidebar(t *testing.T) {
	ta := newTestApp(t, fakeapi.ThreePhones)
	ta.sync()
	var saved []Settings
	ta.opt.OnSettings = func(_, s Settings) { saved = append(saved, s) }
	tt := mg.NewTester(ta.view, 1280, 820)
	tt.Frame()
	group, _ := tt.Find(locales.SidebarCanvases())
	phones, _ := tt.Find(locales.SidebarPhones())
	if group.H == 0 || group.Y >= phones.Y {
		t.Fatalf("Canvases at %v, Phones at %v", group, phones)
	}
	if err := tt.Click(locales.SidebarNewCanvas()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if ta.page != pageCanvas || len(ta.settings.Canvases) != 1 || !hasText(tt, locales.CanvasEmptyTitle()) {
		t.Fatalf("New canvas: page %v, canvases %v: %q", ta.page, ta.settings.Canvases, tt.Texts())
	}
	id := ta.cv.id

	if err := tt.Click(locales.CanvasAdd()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	names := []string{ta.devices[0].Info.Name, ta.devices[1].Info.Name}
	// The menu's first row, under the header's button: the sidebar shows the
	// same name.
	add, _ := tt.Find(locales.CanvasAdd())
	tt.ClickAt(add.X+20, add.Y+add.H+sp2+6+16)
	tt.Frame()
	if ta.canvas(id).item(ta.devices[0].Info.ID) == nil {
		t.Fatalf("the menu added nothing: %+v", ta.canvas(id))
	}
	if ta.sel != ta.devices[0].Info.ID {
		t.Errorf("the phone added is not selected: %q", ta.sel)
	}

	if err := tt.RightClick(locales.SidebarPhoneRow(names[1], sidebarLine(ta.devices[1]))); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem(locales.CanvasAdd(), locales.CanvasName()); err != nil {
		t.Fatalf("%v: %q", err, tt.Menu())
	}
	tt.Frame()
	if n := len(ta.canvas(id).Items); n != 2 {
		t.Fatalf("%d phones on the canvas after the right-click menu", n)
	}

	row := func() string {
		cv := ta.canvas(id)
		return locales.SidebarPhoneRow(cv.Name, locales.CanvasPhones(ta.canvasPhones(cv)))
	}
	if err := tt.RightClick(row()); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem(locales.CanvasRename()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	ta.cv.rename.name = " Shop "
	tt.Frame()
	if err := tt.Click(locales.SettingsSave()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if ta.canvas(id).Name != "Shop" {
		t.Errorf("renamed to %q", ta.canvas(id).Name)
	}

	// What was reported loads again, and is a copy of its own.
	last := saved[len(saved)-1]
	b, err := json.Marshal(last)
	if err != nil {
		t.Fatal(err)
	}
	var again Settings
	if err := json.Unmarshal(b, &again); err != nil {
		t.Fatal(err)
	}
	if len(again.Canvases) != 1 || again.Canvases[0].Name != "Shop" || !slices.Equal(again.Canvases[0].Items, last.Canvases[0].Items) {
		t.Errorf("loaded again: %+v", again.Canvases)
	}
	x := last.Canvases[0].Items[0].X
	ta.canvas(id).Items[0].X += 50
	if last.Canvases[0].Items[0].X != x {
		t.Error("the settings reported share the canvas's phones")
	}

	if err := tt.RightClick(row()); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem(locales.CanvasDelete()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(locales.CanvasDeleteConfirm()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(ta.settings.Canvases) != 0 || ta.page != pagePhones || len(ta.devices) != 3 {
		t.Errorf("deleted: %d canvases, page %v, %d phones", len(ta.settings.Canvases), ta.page, len(ta.devices))
	}
}

// TestCanvasInput: each phone on a canvas takes the person's clicks in its
// own pixels at any zoom, with the first click, which also selects it, and
// keys go to the phone clicked last only.
func TestCanvasInput(t *testing.T) {
	ta, cv := canvasApp(t, "pixel-9", "pixel-8a")
	ta.settings.CanvasPanelHidden = true
	img, _ := fakeCheckout(t, 360, 800, 3, false)
	names := map[string]string{"pixel-9": "Pixel 9", "pixel-8a": "Pixel 8a"}
	mirrors := map[string]*mirror{}
	for id := range names {
		mirrors[id] = stillMirror(ta, id, img)
	}
	tt := mg.NewTester(ta.view, 1920, 1500)
	tt.Frame()
	for _, zoom := range []float32{0.5, 1, 1.5} {
		cv.Zoom = zoom
		tt.Frame()
		for _, id := range []string{"pixel-9", "pixel-8a"} {
			tt.Frame()
			scr := findScreen(t, tt, names[id])
			if want := canvasLong * zoom; scr.H < want-1 || scr.H > want+1 {
				t.Errorf("at %v, %s's screen is %v high, want %v", zoom, id, scr.H, want)
			}
			m := mirrors[id]
			for _, f := range [][2]float32{{0.5, 0.5}, {0.2, 0.4}} {
				down, up := clickScreen(t, ta, tt, scr, f[0], f[1])
				x, y := int(f[0]*float32(m.picW)), int(f[1]*float32(m.picH))
				if !nearPoint(down, x, y) || down != up {
					t.Errorf("at %v, a click at %v of %s touched %v to %v, want %d, %d", zoom, f, id, down, up, x, y)
				}
			}
			in := ta.api.Inputs()
			if got := in[len(in)-1]; got.Device != id {
				t.Errorf("a click on %s went to %s", id, got.Device)
			}
			if ta.sel != id {
				t.Errorf("a click on %s selected %s", id, ta.sel)
			}
			tt.Frame()
			n := len(ta.api.Inputs())
			tt.Type("a")
			ta.waitFor(t, "the text", func() bool { return len(ta.api.Inputs()) > n })
			if got := ta.api.Inputs()[n]; got.Device != id {
				t.Errorf("typing after a click on %s went to %s", id, got.Device)
			}
		}
	}

	// Selected by its name, the other phone takes the keys.
	if err := tt.Click(locales.CanvasMovePhone("Pixel 9")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	n := len(ta.api.Inputs())
	tt.Type("b")
	ta.waitFor(t, "the text", func() bool { return len(ta.api.Inputs()) > n })
	if got := ta.api.Inputs()[n]; got.Device != "pixel-9" || ta.sel != "pixel-9" {
		t.Errorf("selected by name, the keys went to %s, selected %s", got.Device, ta.sel)
	}
}

// TestCanvasMoveAndZoom: a phone moves by its name and grows by its handle,
// without touching the phone; the wheel over a screen is the phone's, with
// Cmd the canvas's; and what began as moving the canvas goes on as that when
// a phone comes under the pointer.
func TestCanvasMoveAndZoom(t *testing.T) {
	ta, cv := canvasApp(t, "pixel-9", "pixel-8a")
	img, _ := fakeCheckout(t, 360, 800, 3, false)
	stillMirror(ta, "pixel-9", img)
	stillMirror(ta, "pixel-8a", img)
	tt := mg.NewTester(ta.view, 1440, 900)
	tt.Frame()
	tt.Frame()
	start := len(ta.api.Inputs())
	zoom := cv.Zoom

	// Pixel 9, under the other in the order, moves and comes on top.
	before, other := *cv.item("pixel-9"), *cv.item("pixel-8a")
	name, _ := tt.Find(locales.CanvasMovePhone("Pixel 9"))
	x, y := center(name)
	drag(tt, x, y, 40, 24)
	it := cv.item("pixel-9")
	if !near(it.X, before.X+40/zoom) || !near(it.Y, before.Y+24/zoom) {
		t.Errorf("moved from %v to %v by 40, 24 at %v", before, *it, zoom)
	}
	if *cv.item("pixel-8a") != other {
		t.Error("the other phone moved too")
	}
	if ta.sel != "pixel-9" || cv.Items[len(cv.Items)-1].Device != "pixel-9" {
		t.Errorf("the phone moved is not selected and on top: %q, %v", ta.sel, cv.Items)
	}

	// The handle.
	scr := findScreen(t, tt, "Pixel 9")
	h, ok := tt.Find(locales.CanvasResizePhone("Pixel 9"))
	if !ok {
		t.Fatal("no handle")
	}
	x, y = center(h)
	drag(tt, x, y, scr.W/10, scr.H/10)
	grown := findScreen(t, tt, "Pixel 9")
	if r := grown.H / scr.H; r < 1.08 || r > 1.12 {
		t.Errorf("a tenth out, the screen grew %v times", r)
	}
	if !near(grown.X, scr.X) || !near(grown.Y, scr.Y) {
		t.Errorf("the top left corner moved from %v to %v", scr, grown)
	}

	// The canvas itself.
	cx, cy := cv.CenterX, cv.CenterY
	drag(tt, 230, 880, 30, -20)
	if !near(cv.CenterX, cx-30/zoom) || !near(cv.CenterY, cy+20/zoom) {
		t.Errorf("dragged by 30, -20, the canvas moved from %v, %v to %v, %v", cx, cy, cv.CenterX, cv.CenterY)
	}
	tt.Scroll(230, 880, 0, 10)
	tt.Frame()
	if !near(cv.CenterY, cy+30/zoom) {
		t.Errorf("scrolled by 10, the canvas's middle is %v", cv.CenterY)
	}
	scr = findScreen(t, tt, "Pixel 9")
	x, y = center(scr)
	at := cv.CenterY
	tt.Scroll(x, y, 0, 10) // the same gesture, now over a phone
	tt.Frame()
	if !near(cv.CenterY, at+10/zoom) {
		t.Error("the gesture that moved the canvas went to the phone under the pointer")
	}
	if n := len(ta.api.Inputs()); n != start {
		t.Fatalf("moving the canvas touched a phone: %+v", ta.api.Inputs()[start:])
	}

	ta.cv.movedAt = time.Time{} // a while later
	tt.HoldModifiers(mg.Cmd)
	tt.Scroll(x, y, 0, -20)
	tt.HoldModifiers(0)
	tt.Frame()
	if cv.Zoom <= zoom || len(ta.api.Inputs()) != start {
		t.Errorf("Cmd and the wheel: zoom %v from %v, inputs %+v", cv.Zoom, zoom, ta.api.Inputs()[start:])
	}
	ta.cv.movedAt = time.Time{}
	z, at := cv.Zoom, cv.CenterY
	tt.Scroll(x, y, 0, 10)
	ta.waitFor(t, "the scroll on the phone", func() bool { return len(ta.api.Inputs()) > start })
	if cv.Zoom != z || cv.CenterY != at {
		t.Error("a scroll on the phone moved the canvas")
	}

	// The buttons and keys.
	for _, s := range []struct {
		do   func()
		want func() bool
	}{
		{func() { tt.Key(mg.Cmd, mg.Key0) }, func() bool { return cv.Zoom == 1 }},
		{func() { tt.Key(mg.Cmd, mg.KeyMinus) }, func() bool { return near(cv.Zoom*100, 80) }},
		{func() { _ = tt.Click(locales.CanvasZoomIn()) }, func() bool { return near(cv.Zoom*100, 100) }},
		{func() { _ = tt.Click(locales.CanvasArrange()) }, func() bool {
			a, b := *cv.item("pixel-9"), *cv.item("pixel-8a")
			return near(a.Y, b.Y) && a.X != b.X && cv.Zoom <= 1
		}},
	} {
		s.do()
		tt.Frame()
		if !s.want() {
			t.Errorf("zoom %v, phones %v", cv.Zoom, cv.Items)
		}
	}
	if !ta.cv.unsaved {
		t.Fatal("the moves do not wait to be saved")
	}
	saves := 0
	ta.opt.OnSettings = func(_, s Settings) { saves++ }
	ta.waitFor(t, "the canvas to be saved", func() bool { return !ta.cv.unsaved })
	if saves != 1 {
		t.Errorf("saved %d times", saves)
	}
}

// TestCanvasDropFromTheSidebar: a phone's row dragged onto the canvas goes
// where it is dropped.
func TestCanvasDropFromTheSidebar(t *testing.T) {
	ta, cv := canvasApp(t, "pixel-9")
	tt := mg.NewTester(ta.view, 1440, 900)
	tt.Frame()
	d := ta.device("galaxy-s25")
	row, ok := tt.Find(locales.SidebarPhoneRow(d.Info.Name, sidebarLine(*d)))
	if !ok {
		t.Fatalf("no row: %q", tt.Texts())
	}
	x, y := center(row)
	drag(tt, x, y, 300-x, 500-y)
	tt.Frame()
	it := cv.item("galaxy-s25")
	if it == nil {
		t.Fatalf("dropped, the canvas has %v", cv.Items)
	}
	v := canvasView{zoom: cv.Zoom, cx: cv.CenterX, cy: cv.CenterY, w: 1440 - sidebarWidth - rightPanelWidth, h: 900 - headerHeight}
	if sx, sy := v.toStage(it.X, it.Y); !near(sx, 300-sidebarWidth) || !near(sy, 500-headerHeight) {
		t.Errorf("dropped at 300, 500, it is at %v, %v of the stage", sx, sy)
	}
}

// TestCanvasControl: taking over a phone from Needs you keeps the canvas,
// where Hand back gives it back; and folded away, the column no longer
// counts as showing the approvals, which then go to the floating panel.
func TestCanvasControl(t *testing.T) {
	ta := newTestAppTimeout(t, fakeapi.OnePhone, 10*time.Minute)
	ta.waitFor(t, "the payment approval", func() bool { _, ok := ta.approval(); return ok })
	id := ta.newCanvas()
	ta.addToCanvas(id, "pixel-9", nil)
	img, _ := fakeCheckout(t, 360, 800, 3, false)
	stillMirror(ta, "pixel-9", img)
	tt := mg.NewTester(ta.view, 1280, 820)
	tt.Frame()
	n, _ := ta.approval()
	if !hasText(tt, locales.NeedsSection()) || !ta.needsColumn() || !ta.cardShot(n) {
		t.Fatalf("no approval with its screenshot beside the canvas: %q", tt.Texts())
	}
	if err := tt.Click(locales.CanvasPanelHide()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.Find(locales.NeedsAndTasksLabel()); ok || ta.needsColumn() || !ta.reported.CanvasPanelHidden {
		t.Error("the panel did not fold away")
	}
	if err := tt.Click(locales.CanvasPanelShow()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	ta.decide(n, gateway.TakeOver, "")
	if ta.page != pageCanvas {
		t.Fatal("Take over left the canvas")
	}
	ta.waitFor(t, "the takeover", func() bool { return ta.devices[0].Status == gateway.DeviceInControl })
	tt.Frame()
	if err := tt.Click(locales.PhoneHandBack()); err != nil {
		t.Fatal(err)
	}
	ta.waitFor(t, "the hand back", func() bool { return ta.devices[0].Status != gateway.DeviceInControl })

	// A phone that is not on the canvas opens on its page.
	ta.canvas(id).Items = nil
	ta.takeOver("pixel-9")
	if ta.page != pagePhones || ta.sel != "pixel-9" {
		t.Errorf("a phone off the canvas shows on page %v", ta.page)
	}
}

// TestCanvasKeepsPlaces: a phone that is offline stays on the canvas and
// says so; Remove from canvas keeps it in Pinky; removed from Pinky, it
// leaves every canvas.
func TestCanvasKeepsPlaces(t *testing.T) {
	ta := newTestApp(t, fakeapi.ThreePhones)
	ta.sync()
	id := ta.newCanvas()
	for _, d := range ta.devices {
		ta.addToCanvas(id, d.Info.ID, nil)
	}
	second := ta.newCanvas()
	ta.addToCanvas(second, "galaxy-s25", nil)
	ta.openCanvas(id)
	tt := mg.NewTester(ta.view, 1920, 1000)
	tt.Frame()
	d := ta.device("galaxy-s25")
	if d.Status != gateway.DeviceOffline {
		t.Fatalf("galaxy-s25 is %v", d.Status)
	}
	if _, ok := tt.Find(locales.PhoneOffline(d.Info.Name)); !ok {
		t.Errorf("the canvas does not say that %s is offline: %q", d.Info.Name, tt.Texts())
	}
	if ta.mirrors["galaxy-s25"] != nil {
		t.Error("an offline phone has a mirror")
	}
	// Clicks on its body and on another's bezel select them, and touch
	// neither phone.
	ta.selectOnCanvas("pixel-9")
	tt.Frame()
	inputs := len(ta.api.Inputs())
	for _, id := range []string{"galaxy-s25", "pixel-9"} {
		r, ok := tt.Find(locales.PhoneScreenLabel(ta.device(id).Info.Name))
		if !ok {
			t.Fatalf("no %s", id)
		}
		x, y := r.X+1.5, r.Y+r.H/2
		if id == "galaxy-s25" {
			x, y = r.X+r.W/2, r.Y+r.H*0.2
		}
		tt.ClickAt(x, y)
		tt.Frame()
		if ta.sel != id {
			t.Errorf("a click on %s selected %q", id, ta.sel)
		}
	}
	if n := len(ta.api.Inputs()); n != inputs {
		t.Errorf("selecting phones touched one: %+v", ta.api.Inputs()[inputs:])
	}
	ta.selectOnCanvas("pixel-9")
	tt.Frame()
	tt.Frame()
	if err := tt.Click(locales.CanvasRemove()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if ta.canvas(id).item("pixel-9") != nil || ta.device("pixel-9") == nil || ta.sel == "pixel-9" {
		t.Errorf("Remove from canvas: %v, selected %q", ta.canvas(id).Items, ta.sel)
	}
	ta.forgetPhone("galaxy-s25", false)
	if ta.canvas(id).item("galaxy-s25") != nil || ta.canvas(second).item("galaxy-s25") != nil {
		t.Error("a phone removed from Pinky stayed on a canvas")
	}
}

// TestCanvasLearnsShapes: phones placed before their first picture make
// room once one turns out to be on its side, whether added or arranged;
// where the person puts a phone it stays.
func TestCanvasLearnsShapes(t *testing.T) {
	phones := []string{"pixel-9", "oneplus-13", "pixel-8a"}
	portrait, _ := fakeCheckout(t, 360, 800, 3, false)
	wide, _ := fakeCheckout(t, 1000, 700, 3, false)
	overlap := func(ta *testApp, cv *Canvas) bool {
		boxes := ta.canvasBoxes(cv)
		for i, a := range boxes {
			for _, b := range boxes[i+1:] {
				if max(a.x-b.x, b.x-a.x) < (a.w+b.w)/2 && max(a.y-b.y, b.y-a.y) < (a.h+b.h)/2 {
					return true
				}
			}
		}
		return false
	}
	for _, how := range []string{"added", "arranged", "moved"} {
		ta, cv := canvasApp(t, phones...)
		tt := mg.NewTester(ta.view, 1440, 900)
		tt.Frame()
		tt.Frame()
		switch how {
		case "arranged":
			if err := tt.Click(locales.CanvasArrange()); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
		case "moved":
			r, _ := tt.Find(locales.CanvasMovePhone("Pixel 8a"))
			x, y := center(r)
			drag(tt, x, y, 10, 10)
		}
		before := slices.Clone(cv.Items)
		stillMirror(ta, "pixel-9", wide)
		stillMirror(ta, "oneplus-13", wide)
		stillMirror(ta, "pixel-8a", portrait)
		tt.Frame()
		tt.Frame()
		if a := cv.item("pixel-9").Aspect; a < 1.4 || a > 1.45 {
			t.Errorf("%s: the shape learned is %v", how, a)
		}
		if how == "moved" {
			for i, it := range cv.Items {
				if it.X != before[i].X || it.Y != before[i].Y {
					t.Errorf("a phone in the person's layout moved: %v to %v", before[i], it)
				}
			}
			continue
		}
		if overlap(ta, cv) {
			t.Errorf("%s: the phones overlap: %v", how, cv.Items)
		}
	}
}

// TestCanvasSmallWords: a phone shown small has the short words from its
// first build on, and the long ones once there is room.
func TestCanvasSmallWords(t *testing.T) {
	ta, cv := canvasApp(t, "oneplus-13")
	d := ta.device("oneplus-13")
	if d.Status != gateway.DeviceLocked {
		t.Fatalf("oneplus-13 is %v", d.Status)
	}
	img, _ := fakeCheckout(t, 360, 800, 3, false)
	stillMirror(ta, "oneplus-13", img)
	cv.Zoom, ta.cv.fit, ta.cv.guessed = 0.4, false, nil
	tt := mg.NewTester(ta.view, 1440, 900)
	for _, small := range []bool{true, false} {
		if !small {
			cv.Zoom = 1
			tt.Frame()
		}
		if hasText(tt, locales.MirrorLocked(d.Info.Name)) == small {
			t.Errorf("at %v: %q", cv.Zoom, tt.Texts())
		}
	}
}

// TestCanvasStreams: every phone on the stage streams, once each, and one
// moved out of it lets its stream go after a while, as all do when the
// person leaves the canvas.
func TestCanvasStreams(t *testing.T) {
	ta, cv := canvasApp(t, "pixel-9", "oneplus-13", "pixel-8a")
	bars := video.TestStreamOptions{Codec: driver.H264, Width: 540, Height: 1200, FPS: 10, Source: "pal100bars"}
	sa := &streamAPI{API: ta.api, next: slices.Repeat([]video.TestStreamOptions{bars}, 16)}
	ta.app.api, ta.app.videoErr = sa, nil
	t.Cleanup(ta.closeMirrors)
	tt := mg.NewTester(ta.view, 1600, 900)
	tt.Frame()
	ta.frameUntil(t, tt, "the phones' pictures", func() bool {
		for _, it := range cv.Items {
			if m := ta.mirrors[it.Device]; m == nil || m.bitmap == nil || m.state != "playing" {
				return false
			}
		}
		return true
	})
	sa.mu.Lock()
	opened := len(sa.open)
	sa.mu.Unlock()
	if opened != 3 {
		t.Errorf("%d streams for 3 phones", opened)
	}
	// Covered or hidden, the window lets them all go, and one added
	// meanwhile opens no stream; all are live again once it shows.
	tt.SetWindowHidden(true)
	tt.Frame()
	ta.addToCanvas(cv.ID, "iphone-16e", nil)
	cv = ta.canvas(cv.ID)
	tt.Frame()
	for _, it := range cv.Items {
		if m := ta.mirrors[it.Device]; m != nil && m.state != "still" {
			t.Errorf("hidden, %s is %q", it.Device, m.state)
		}
	}
	tt.SetWindowHidden(false)
	ta.frameUntil(t, tt, "the pictures of a window shown again", func() bool {
		for _, it := range cv.Items {
			if m := ta.mirrors[it.Device]; m == nil || m.bitmap == nil || m.state != "playing" {
				return false
			}
		}
		return len(cv.Items) == 4
	})
	cv.item("pixel-8a").X += 1e5
	tt.Frame()
	if s := ta.mirrors["pixel-8a"].state; s != "playing" {
		t.Errorf("a phone just moved out of the stage is %q", s)
	}
	ta.cv.seen["pixel-8a"] = time.Now().Add(-canvasAway)
	tt.Frame()
	if s := ta.mirrors["pixel-8a"].state; s != "still" {
		t.Errorf("a phone long out of the stage is %q", s)
	}
	ta.page = pageSettings
	tt.Frame()
	for id, m := range ta.mirrors {
		if m.state != "still" {
			t.Errorf("%s is %q off the canvas", id, m.state)
		}
	}
}

// TestCanvasFits: the header, the tools and the keys fit the smallest
// window in every language, clear of each other, and the phones' rows stay
// in the sidebar under many canvases.
func TestCanvasFits(t *testing.T) {
	for _, lang := range testLanguages() {
		t.Run(lang, func(t *testing.T) {
			ta := newTestAppTimeout(t, fakeapi.Takeover, 10*time.Minute)
			inLanguage(t, lang)
			ta.waitFor(t, "the takeover", func() bool {
				return len(ta.devices) > 0 && ta.devices[0].Status == gateway.DeviceInControl
			})
			id := ta.newCanvas()
			for range 5 {
				ta.newCanvas()
			}
			ta.canvas(id).Name = strings.Repeat("A long name ", 8)
			ta.addToCanvas(id, "pixel-9", nil)
			img, _ := fakeCheckout(t, 360, 800, 3, false)
			stillMirror(ta, "pixel-9", img)
			tt := mg.NewTester(ta.view, 960, 620)
			inLanguage(t, lang, tt)
			tt.Frame()
			tt.Frame()
			stage := mg.Rect{X: sidebarWidth, W: 960 - sidebarWidth - rightPanelWidth, H: 620}
			find := func(s string) mg.Rect {
				r, ok := tt.Find(s)
				if !ok || r.W < 10 || r.H < 10 {
					t.Fatalf("no %q: %v", s, r)
				}
				if r.X < stage.X || r.X+r.W > stage.X+stage.W || r.Y < 0 || r.Y+r.H > stage.H {
					t.Errorf("%q at %v is outside %v", s, r, stage)
				}
				return r
			}
			tools := find(locales.CanvasZoomIn())
			arrange := find(locales.CanvasArrange())
			for _, s := range []string{locales.PhoneKeyBack(), locales.PhoneHandBack(), locales.PhoneMoreControls(), locales.CanvasRemove()} {
				r := find(s)
				if r.X+r.W > tools.X && r.Y < arrange.Y+arrange.H && r.Y+r.H > tools.Y {
					t.Errorf("%q at %v is on the tools", s, r)
				}
			}
			if r, ok := tt.Find(locales.CanvasPanelHide()); !ok || r.X+r.W > 960 || r.W < 30 {
				t.Errorf("the panel's button is at %v", r)
			}
			d := ta.devices[0]
			if r, _ := tt.Find(locales.SidebarPhoneRow(d.Info.Name, sidebarLine(d))); r.H < 40 {
				t.Errorf("the phone's row in the sidebar is %v", r)
			}
		})
	}
}

// TestCanvasScreenshots draws a canvas into $PINKY_SCREENSHOTS, for the
// notes, in each of the client's languages, light and dark.
func TestCanvasScreenshots(t *testing.T) {
	dir := os.Getenv("PINKY_SCREENSHOTS")
	if dir == "" {
		t.Skip("set PINKY_SCREENSHOTS to a folder to write the screenshots")
	}
	for _, lang := range testLanguages() {
		inLanguage(t, lang)
		ta := newTestApp(t, fakeapi.ManyPhones)
		ta.sync()
		id := ta.newCanvas()
		tt := mg.NewTester(ta.view, 1280, 820)
		inLanguage(t, lang, tt)
		tt.SetScale(2)
		shot := func(name string) {
			for _, dark := range []bool{false, true} {
				tt.SetDark(dark)
				tt.Frame()
				tt.Frame()
				theme := "light"
				if dark {
					theme = "dark"
				}
				f, err := os.Create(filepath.Join(dir, name+"-"+langShort(lang)+"-"+theme+".png"))
				if err != nil {
					t.Fatal(err)
				}
				if err := png.Encode(f, tt.Image()); err != nil {
					t.Fatal(err)
				}
				if err := f.Close(); err != nil {
					t.Fatal(err)
				}
			}
		}
		ta.openCanvas(id)
		shot("canvas-empty")
		checkout, _ := fakeCheckout(t, 360, 800, 3, lang == "zh-Hans")
		for _, d := range ta.devices[:6] {
			if d.Status != gateway.DeviceOffline {
				stillMirror(ta, d.Info.ID, checkout)
			}
			ta.addToCanvas(id, d.Info.ID, nil)
		}
		tt.Frame()
		_ = tt.Click(locales.CanvasArrange())
		shot("canvas")
	}
}
