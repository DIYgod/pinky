package ui

import (
	"encoding/json"
	"image"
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

// textIn reports whether the words s show inside area.
func textIn(tt *mg.Tester, area mg.Rect, s string) bool {
	for _, a := range tt.AccessAll() {
		if a.Role == mg.RoleText && a.Name == s && a.Bounds.W > 0 && rectWithin(a.Bounds, area, 1) {
			return true
		}
	}
	return false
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
		// On its screen: the card that offers to save its PIN, which comes
		// beside the canvas at some point, has the same words.
		scr := findScreen(t, tt, d.Info.Name)
		if long, short := textIn(tt, scr, locales.MirrorLocked(d.Info.Name)), textIn(tt, scr, locales.MirrorLockedTile()); long == small || short != small {
			t.Errorf("at %v: the long words show: %v, the short ones: %v: %q", cv.Zoom, long, short, tt.Texts())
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

// TestCanvasRests: an unlocked iPhone on a canvas that nobody uses holds its
// picture and lets its stream go, sooner when it is not the selected one,
// also when the window builds nothing; the pointer wakes it, and a click on
// the paused picture does not reach the phone. An Android phone stays live.
func TestCanvasRests(t *testing.T) {
	const rest = 3 * time.Second
	ta := restApp(t, stayLive)
	if err := ta.api.StopAll(); err != nil {
		t.Fatal(err)
	}
	ta.sync()
	id := ta.newCanvas()
	ta.addToCanvas(id, restPhone, nil)
	ta.addToCanvas(id, "pixel-9", nil) // selected
	tt := mg.NewTester(ta.view, 1440, 900)
	both := func() bool { return ta.live(restPhone) && ta.live("pixel-9") }
	ta.frameUntil(t, tt, "both live", both)

	ta.restAfter = rest
	ta.mirrors[restPhone].usedAt = time.Now()
	from := time.Now()
	ta.frameUntil(t, tt, "the iPhone still", func() bool { return ta.resting(restPhone) })
	if d := time.Since(from); d < rest/2 {
		t.Errorf("still after %v, want %v at least", d, rest/2)
	}
	if !ta.live("pixel-9") {
		t.Error("the Android phone rests too")
	}
	scr := findScreen(t, tt, "iPhone 17")
	if !textIn(tt, scr, locales.MirrorPaused()) && !textIn(tt, scr, locales.MirrorNotLiveTile()) {
		t.Errorf("the still does not say so: %q", tt.Texts())
	}

	x, y := center(scr)
	ta.wakes(t, "the pointer coming onto the still", func() { tt.Move(x, y) })
	ta.frameUntil(t, tt, "the iPhone live under the pointer", both)
	if ta.sel != "pixel-9" {
		t.Errorf("pointing selected %q", ta.sel)
	}
	tt.Move(230, 880)
	tt.Frame()
	ta.restAfter = rest
	ta.frameUntil(t, tt, "the iPhone still again", func() bool { return ta.resting(restPhone) })
	n := len(ta.api.Inputs())
	ta.wakes(t, "a click on the still", func() { tt.ClickAt(x, y) })
	ta.frameUntil(t, tt, "the iPhone live after a click", both)
	if got := ta.api.Inputs()[n:]; len(got) > 0 || ta.sel != restPhone {
		t.Errorf("a click on the paused picture sent %+v, and selected %q", got, ta.sel)
	}

	// Covered: no more builds.
	ta.restAfter = rest
	ta.mirrors[restPhone].usedAt = time.Now()
	if ta.pageStill(*ta.device(restPhone), nil) {
		t.Fatal("still right after use")
	}
	for end := time.Now().Add(20 * time.Second); !ta.resting(restPhone); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("a canvas that builds nothing keeps the stream open")
		}
		ta.drain()
	}
}

// TestCanvasRestTime: which phones on a canvas rest after half the time.
func TestCanvasRestTime(t *testing.T) {
	ta, cv := canvasApp(t, "iphone-16e", "pixel-9")
	pic := mg.NewBitmap(image.NewRGBA(image.Rect(0, 0, 2, 4)))
	m := &mirror{a: ta.app, id: "iphone-16e", state: "playing", bitmap: pic}
	ta.mirrors[m.id] = m
	d := *ta.device(m.id)
	d.Status = gateway.DeviceIdle
	still := func(idle time.Duration) bool {
		m.usedAt = time.Now().Add(-idle)
		return ta.pageStill(d, nil)
	}
	if still(25*time.Second) || !still(35*time.Second) {
		t.Error("a phone that is not selected does not rest after 30 seconds")
	}
	ta.phoneWins[m.id] = &phoneWin{mirror: m}
	if still(35*time.Second) || !still(65*time.Second) {
		t.Error("one in its own window too does not rest after a minute")
	}
	delete(ta.phoneWins, m.id)
	m.usedAt = time.Now().Add(-time.Hour)
	ta.selectOnCanvas(m.id)
	if ta.pageStill(d, nil) {
		t.Error("the phone just selected rests")
	}
	if still(35*time.Second) || !still(65*time.Second) {
		t.Error("the selected phone does not rest after a minute")
	}
	ta.sel = "pixel-9"
	ta.selectPhone(cv.Items[0].Device)
	if still(35 * time.Second) {
		t.Error("the phone's page rests after 30 seconds")
	}
}

// TestCanvasHeld: while a finger is down on a phone, neither the wheel, a
// pinch nor the keys zoom or pan the canvas, and a click stays a tap.
func TestCanvasHeld(t *testing.T) {
	ta, cv := canvasApp(t, "pixel-9", "pixel-8a")
	img, _ := fakeCheckout(t, 360, 800, 3, false)
	stillMirror(ta, "pixel-9", img)
	stillMirror(ta, "pixel-8a", img)
	tt := mg.NewTester(ta.view, 1440, 900)
	tt.Frame()
	tt.Frame()
	x, y := center(findScreen(t, tt, "Pixel 9"))
	tt.Move(x, y)
	tt.Press(x, y)
	tt.Frame()
	if !ta.mirrors["pixel-9"].down {
		t.Fatal("no finger is down")
	}
	zoom, cx, cy := cv.Zoom, cv.CenterX, cv.CenterY
	for name, do := range map[string]func(){
		"the wheel with Cmd": func() {
			tt.HoldModifiers(mg.Cmd)
			tt.Scroll(x, y, 0, -20)
			tt.HoldModifiers(0)
		},
		"a pinch beside the phones":  func() { tt.Pinch(230, 880, 1.3) },
		"a scroll beside the phones": func() { tt.Scroll(230, 880, 0, 20) },
		"the keys":                   func() { tt.Key(mg.Cmd, mg.KeyMinus) },
	} {
		do()
		tt.Frame()
		if cv.Zoom != zoom || cv.CenterX != cx || cv.CenterY != cy {
			t.Errorf("%s moved the canvas under the finger", name)
			cv.Zoom, cv.CenterX, cv.CenterY = zoom, cx, cy
		}
	}
	n := len(ta.api.Inputs())
	tt.Release(x, y)
	ta.waitFor(t, "the lift", func() bool { return len(ta.api.Inputs()) > n })
	in := ta.api.Inputs()
	if down, up := in[0], in[len(in)-1]; down.Point != up.Point {
		t.Errorf("a click went from %v to %v", down.Point, up.Point)
	}
	tt.Key(mg.Cmd, mg.KeyMinus)
	tt.Frame()
	if cv.Zoom >= zoom {
		t.Error("the canvas does not zoom after the finger is up")
	}
}

// TestCanvasHeldLatch: a scroll of the canvas that goes on, as a touchpad's
// momentum does, while a finger comes down on a phone stays the canvas's
// for as long as it lasts, past canvasLatch.
func TestCanvasHeldLatch(t *testing.T) {
	ta, _ := canvasApp(t, "pixel-9")
	img, _ := fakeCheckout(t, 360, 800, 3, false)
	stillMirror(ta, "pixel-9", img)
	tt := mg.NewTester(ta.view, 1440, 900)
	tt.Frame()
	tt.Frame()
	tt.Scroll(230, 880, 0, 2)
	tt.Frame()
	x, y := center(findScreen(t, tt, "Pixel 9"))
	tt.Move(x, y)
	tt.Press(x, y)
	for range 8 {
		time.Sleep(canvasLatch / 5)
		tt.Scroll(x, y, 0, 2)
		tt.Frame()
	}
	tt.Release(x, y)
	lifted := func() bool {
		in := ta.api.Inputs()
		return len(in) > 0 && in[len(in)-1].Action == driver.TouchUp
	}
	ta.waitFor(t, "the lift", lifted)
	in := ta.api.Inputs()
	for _, ev := range in {
		if ev.Kind != "touch" || ev.Point != in[0].Point {
			t.Errorf("the canvas's scroll reached the phone: %+v", ev)
		}
	}
}

// TestCanvasHandleOverKeys: the handle of the selected phone works where the
// bar of its keys or the tools cover its corner, and a drag on the bar
// itself pans nothing.
func TestCanvasHandleOverKeys(t *testing.T) {
	ta, cv := canvasApp(t, "pixel-9")
	img, _ := fakeCheckout(t, 360, 800, 3, false)
	stillMirror(ta, "pixel-9", img)
	tt := mg.NewTester(ta.view, 1440, 900)
	tt.Frame()
	tt.Frame()
	for _, over := range []string{locales.PhoneKeyHome(), locales.CanvasArrange()} {
		key, ok := tt.Find(over)
		h, ok2 := tt.Find(locales.CanvasResizePhone("Pixel 9"))
		if !ok || !ok2 {
			t.Fatalf("no %q or no handle: %q", over, tt.Texts())
		}
		kx, ky := center(key)
		hx, hy := center(h)
		cv.CenterX -= (kx - hx) / cv.Zoom
		cv.CenterY -= (ky - hy) / cv.Zoom
		tt.Frame()
		long, cx, cy, inputs := cv.Items[0].Long, cv.CenterX, cv.CenterY, len(ta.api.Inputs())
		drag(tt, kx, ky, -30, -60)
		if got := cv.Items[0].Long; got >= long {
			t.Errorf("over %q, the handle dragged from %v to %v", over, long, got)
		}
		if cv.CenterX != cx || cv.CenterY != cy || len(ta.api.Inputs()) != inputs {
			t.Errorf("over %q, the drag panned the canvas or pressed a key", over)
		}
	}
	// Between the bar's edge and its first key.
	back, _ := tt.Find(locales.PhoneKeyBack())
	cx, cy := cv.CenterX, cv.CenterY
	drag(tt, back.X-2, back.Y+back.H/2, 0, -40)
	if cv.CenterX != cx || cv.CenterY != cy {
		t.Error("a drag on the bar panned the canvas")
	}
}

// TestCanvasesChecked: canvases from an edited settings file load safe to
// show: no id twice, and no number out of bounds.
func TestCanvasesChecked(t *testing.T) {
	s := DefaultSettings()
	if err := json.Unmarshal([]byte(`{"Canvases": [
		{"ID": "a", "Name": "One", "Zoom": 1e9, "CenterX": 1e15, "CenterY": -1e15, "Items": [
			{"Device": "pixel-9", "X": 1e15, "Y": -1e15, "Long": 1e9, "Aspect": 1e9},
			{"Device": "pixel-9", "X": 5},
			{"Device": ""},
			{"Device": "iphone-17", "X": 7, "Y": 8, "Long": 500, "Aspect": 0.5}]},
		{"ID": "a", "Name": "Two", "Zoom": -3},
		{"Name": "Three", "Zoom": 0.5, "Items": [{"Device": "pixel-9", "Long": -4, "Aspect": -1}]}]}`), &s); err != nil {
		t.Fatal(err)
	}
	api := fakeapi.New(fakeapi.Options{Scenario: fakeapi.ThreePhones, Speed: 50, Now: testNow})
	t.Cleanup(api.Close)
	a := newApp(api, Options{NoTray: true, Shortcut: "-", Settings: &s})
	testHooks(t, a)
	t.Cleanup(a.end)
	got := a.settings.Canvases
	if len(got) != 3 || got[0].ID != "a" || got[1].ID == "a" || got[1].ID == "" || got[2].ID == "" || got[1].ID == got[2].ID {
		t.Fatalf("the canvases: %+v", got)
	}
	if cv := got[0]; cv.Zoom != canvasMaxZoom || cv.CenterX != canvasFar || cv.CenterY != -canvasFar {
		t.Errorf("the view: %+v", cv)
	}
	if want := []CanvasItem{
		{Device: "pixel-9", X: canvasFar, Y: -canvasFar, Long: canvasMaxLong},
		{Device: "iphone-17", X: 7, Y: 8, Long: 500, Aspect: 0.5},
	}; !slices.Equal(got[0].Items, want) {
		t.Errorf("the phones: %+v", got[0].Items)
	}
	if got[1].Zoom != 0 || got[2].Zoom != 0.5 || got[2].Items[0].Long != canvasLong || got[2].Items[0].Aspect != 0 {
		t.Errorf("the others: %+v", got[1:])
	}
}

// TestCanvasFarAway: a canvas that shows a place very far out still draws.
func TestCanvasFarAway(t *testing.T) {
	ta, cv := canvasApp(t, "pixel-9")
	tt := mg.NewTester(ta.view, 960, 620)
	for _, at := range []float32{canvasFar, -canvasFar, 1e15, -1e15} {
		cv.CenterX, cv.CenterY = at, at
		done := make(chan struct{})
		timer := time.AfterFunc(30*time.Second, func() {
			select {
			case <-done:
			default:
				panic("drawing a canvas far out does not end")
			}
		})
		tt.Frame()
		tt.Image()
		close(done)
		timer.Stop()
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
