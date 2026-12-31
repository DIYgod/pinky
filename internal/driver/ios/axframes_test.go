package ios

import (
	"context"
	"errors"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/DIYgod/pinky/internal/driver"
	"github.com/DIYgod/pinky/internal/screen"
)

func raxApp(w, h float64) raxElement {
	return raxElement{Frame: axpRect{W: w, H: h}, HasFrame: true}
}

// The scale of a walk's frames. A one-screen phone or iPad keeps the scale
// read from the app's width, as before raxScale; the iPhone Duo's inner
// display (measured 2026-11-11: displayId 2, bounds 2007x2853, rot90,
// pointScale 3) takes it from the display when the app's frame comes in the
// display's own frame, not turned.
func TestRaxScale(t *testing.T) {
	// The screens the right way up, as observeRAX gets them (upright).
	mini := screenInfo{Width: 1125, Height: 2436, Scale: 3, Orientation: "rot0"}      // iPhone 13 mini
	miniLand := screenInfo{Width: 2436, Height: 1125, Scale: 3, Orientation: "rot90"} // turned to landscape
	ipad := screenInfo{Width: 2048, Height: 2732, Scale: 2, Orientation: "rot0", DisplayID: 1}
	duo := screenInfo{Width: 2853, Height: 2007, Scale: 3, Orientation: "rot90", DisplayID: 2}
	for _, c := range []struct {
		name string
		app  raxElement
		si   screenInfo
		want float64
	}{
		{"iPhone upright", raxApp(375, 812), mini, 1125.0 / 375},
		{"iPhone upright, displayId 1", raxApp(375, 812), withID(mini, 1), 1125.0 / 375},
		{"iPhone landscape", raxApp(812, 375), miniLand, 2436.0 / 812},
		{"iPhone landscape, displayId 1", raxApp(812, 375), withID(miniLand, 1), 2436.0 / 812},
		// An iPhone app on an iPad: its frame is the iPhone's, smaller than the screen.
		{"iPhone app on an iPad", raxApp(375, 667), ipad, 2048.0 / 375},
		{"iPhone app on an iPad, landscape", raxApp(667, 375), screenInfo{Width: 2732, Height: 2048, Scale: 2, Orientation: "rot90"}, 2732.0 / 667},
		// A frame turned from the screen on one display is still read by its width, as before.
		{"one screen, frame not turned", raxApp(375, 812), miniLand, 2436.0 / 375},
		{"no app frame", raxElement{}, mini, 3},
		{"Duo inner, frame in the display's frame", raxApp(669, 951), duo, 3},
		{"Duo inner, frame the right way up", raxApp(951, 669), duo, 3},
		{"Duo inner, no app frame", raxElement{}, duo, 3},
	} {
		if got := raxScale(c.app, c.si); math.Abs(got-c.want) > 1e-9 {
			t.Errorf("%s: scale %v, want %v", c.name, got, c.want)
		}
	}
}

func withID(si screenInfo, id int) screenInfo {
	si.DisplayID = id
	return si
}

func rect(x, y, w, h float64) raxElement {
	return raxElement{Frame: axpRect{X: x, Y: y, W: w, H: h}, HasFrame: true}
}

// An app's frames are never turned: not on a one-screen phone or an iPad,
// and not on the iPhone Duo's inner display, where a list in the left part
// that runs past the bottom edge fits the display's own frame too and was
// turned until 2026-12-31.
func TestPlaceAppFrames(t *testing.T) {
	split := []raxElement{
		rect(0, 0, 812, 375),   // the app: 812x375 points in landscape
		rect(0, 20, 320, 44),   // the list's rows, in its left part
		rect(0, 300, 320, 44),  //
		rect(0, 620, 320, 44),  // scrolled past the bottom edge
		rect(0, -200, 320, 44), // and past the top
	}
	list := []raxElement{rect(0, 0, 669, 951), rect(20, 300, 280, 52), rect(20, 680, 280, 52)}
	for _, c := range []struct {
		els []raxElement
		si  screenInfo
	}{
		{split, screenInfo{Width: 2436, Height: 1125, Scale: 3, Orientation: "rot90"}},
		{split, screenInfo{Width: 2436, Height: 1125, Scale: 3, Orientation: "rot270", DisplayID: 1}},
		{split, screenInfo{Width: 2048, Height: 2732, Scale: 2, Orientation: "rot0", DisplayID: 1}},
		{split, screenInfo{Width: 2732, Height: 2048, Scale: 2, Orientation: "rot90"}},
		{list, duoInner("rot90")},
		{list, duoInner("rot270")},
		{list, duoInner("rot180")},
	} {
		got, _, turned := placeFrames(c.els, c.si, ownerApp, false)
		for i := range c.els {
			if turned || got[i].Frame != c.els[i].Frame {
				t.Errorf("%s display %d: element %d moved to %+v from %+v", c.si.Orientation, c.si.DisplayID, i, got[i].Frame, c.els[i].Frame)
			}
		}
	}
}

// duoInner is an iPhone Duo's inner display, the right way up, with the
// interface turned rot from the display's own frame. Its displayId is 2 on
// the phone and 7 on vphone's virtual one.
func duoInner(rot string) screenInfo {
	return screenInfo{Width: 2007, Height: 2853, Scale: 3, Orientation: rot, Native: "rot0", DisplayID: 7}.upright()
}

// duoBoard is SpringBoard's tree on the inner display: its application
// element, with the outer display's frame, and els.
func duoBoard(els ...raxElement) []raxElement {
	return append([]raxElement{at(37, 233, 339, 466, 678)}, els...)
}

func frameOf(label string, pid int, x, y, w, h float64) raxElement {
	e := at(pid, x+w/2, y+h/2, w, h)
	e.Label = label
	return e
}

// SpringBoard on an iPhone Duo's inner display, frames as remoteAXService
// gave them on vphone's virtual one (iOS 27.2, 2026-12-31): always in the
// display's own frame, whatever of the screen they cover.
func TestPlaceDuoSpringBoard(t *testing.T) {
	type place struct {
		label string
		x, y  float64 // its middle on the screen, in pixels
	}
	for _, c := range []struct {
		name string
		rot  string
		els  []raxElement
		want []place
	}{
		{"home screen, icons on the right half only", "rot90", duoBoard(
			// A widget on the left half: another process's elements, from
			// the widget's own corner, which tell nothing.
			frameOf("Map", 235, 0, 0, 334, 158),
			frameOf("No Stories", 235, 130, 520, 75, 18),
			frameOf("Calendar", 37, 248, 327, 87, 72),
			frameOf("Settings", 37, 542, 241, 87, 68),
			frameOf("Phone", 37, 252, 16, 64, 64),
		), []place{{"Map", 501, 237}, {"Calendar", 1764, 874.5}, {"Settings", 2028, 1756.5}, {"Phone", 2709, 852}}},
		{"home screen, icons on both halves", "rot90", duoBoard(
			frameOf("Settings", 37, 542, 638, 87, 68),
			frameOf("Freeform", 37, 346, 151, 87, 73),
		), []place{{"Settings", 837, 1756.5}, {"Freeform", 2290.5, 1168.5}}},
		{"App Library", "rot90", duoBoard(
			frameOf("Camera", 37, 144, 363, 64, 64),
			frameOf("News", 37, 414, 187, 64, 64),
		), []place{{"Camera", 1668, 528}, {"News", 2196, 1338}}},
		{"an alert, without an element of an alert's type", "rot90", duoBoard(
			frameOf("Remove “Games”?", 37, 197, 345, 20, 260),
			frameOf("Delete App", 37, 340, 331, 48, 288),
			frameOf("Cancel", 37, 396, 331, 48, 288),
		), []place{{"Delete App", 1428, 1092}, {"Cancel", 1428, 1260}}},
		{"home screen, the other way round (made up)", "rot270", duoBoard(
			frameOf("Settings", 37, 542, 241, 87, 68),
		), []place{{"Settings", 825, 250.5}}},
		{"home screen in portrait", "rot0", duoBoard(
			frameOf("FaceTime", 37, 138, 316, 74, 93),
			frameOf("Settings", 37, 353, 670, 68, 93),
			frameOf("Phone", 37, 189, 865, 64, 64),
		), []place{{"FaceTime", 525, 1087.5}, {"Settings", 1161, 2149.5}, {"Phone", 663, 2691}}},
		{"home screen upside down", "rot180", duoBoard(
			frameOf("FaceTime", 37, 456, 542, 74, 93),
			frameOf("Phone", 37, 416, 22, 64, 64),
		), []place{{"FaceTime", 528, 1087.5}, {"Phone", 663, 2691}}},
	} {
		si := duoInner(c.rot)
		before := append([]raxElement(nil), c.els...)
		got, scale, turned := placeFrames(c.els, si, ownerSpringBoard, false)
		if scale != 3 || turned != (c.rot != "rot0") {
			t.Errorf("%s: scale %v, turned %v", c.name, scale, turned)
		}
		shown, _, _ := raxScreenElements(got, scale, si.Width, si.Height, springBoard)
		for _, w := range c.want {
			i := slices.IndexFunc(got, func(e raxElement) bool { return e.Label == w.label })
			if i < 0 {
				t.Errorf("%s: %s is gone", c.name, w.label)
				continue
			}
			if p := centerPx(got[i], scale); math.Abs(p[0]-w.x) > 0.5 || math.Abs(p[1]-w.y) > 0.5 {
				t.Errorf("%s: %s at %v, want %v,%v", c.name, w.label, p, w.x, w.y)
			}
			if c.els[i].Frame != before[i].Frame {
				t.Errorf("%s: the walk's own %s changed", c.name, w.label)
			}
			// As the read lists it, once: another process's not at all, as
			// nothing says where on the screen its widget is.
			n := 0
			for _, e := range shown {
				if e.Label != w.label {
					continue
				}
				n++
				if p := e.Bounds.Center(); math.Abs(float64(p.X)-w.x) > 1.5 || math.Abs(float64(p.Y)-w.y) > 1.5 {
					t.Errorf("%s: %s listed at %v, want %v,%v", c.name, w.label, p, w.x, w.y)
				}
			}
			want := 1
			if c.els[i].Object.PID != 37 {
				want = 0
			}
			if n != want {
				t.Errorf("%s: %s listed %d times, want %d", c.name, w.label, n, want)
			}
		}
	}
}

// A walk whose process could not be looked up, on the inner display: the
// frames themselves tell, as before 2026-12-31. The second page of the home
// screen says it is in the display's own frame; an app that fills the
// interface does not.
func TestPlaceUnknownDuoFrames(t *testing.T) {
	si := duoInner("rot90")
	page := duoBoard(
		frameOf("FaceTime", 37, 248, 811, 87, 74),
		frameOf("Settings", 37, 542, 638, 87, 68),
		frameOf("Utilities folder", 37, 248, 155, 87, 64),
		frameOf("Phone", 37, 252, 16, 64, 64),
	)
	got, scale, turned := placeFrames(page, si, ownerUnknown, false)
	if p := centerPx(got[2], scale); !turned || scale != 3 || p != [2]float64{837, 1756.5} {
		t.Errorf("Settings at %v, scale %v, turned %v; want 837,1756.5 at 3", p, scale, turned)
	}
	app := []raxElement{at(395, 334.5, 475.5, 669, 951),
		frameOf("Wi-Fi", 395, 20, 244, 280, 52), frameOf("About", 395, 340, 304, 527, 52), frameOf("AirDrop", 395, 340, 582, 527, 52)}
	if got, scale, turned := placeFrames(app, si, ownerUnknown, false); turned || scale != 3 || got[2].Frame != app[2].Frame {
		t.Errorf("an app: turned %v, scale %v, About at %+v", turned, scale, got[2].Frame)
	}
}

// Whose elements a walk has is known without the app list, which may fail
// on a session's first read: by SpringBoard's process, or by its executable.
func TestFrameOwner(t *testing.T) {
	inner, outer := duoInner("rot90"), screenInfo{Width: 1398, Height: 2034, Scale: 3, DisplayID: 1}
	procs := map[uint64]string{37: "/System/Library/CoreServices/SpringBoard.app/SpringBoard", 395: "/private/preboot/Applications/Preferences.app/Preferences"}
	device := func(list map[uint64]string, sbPID int) *Device {
		d := appDevice(nil, nil)
		d.apps = nil
		d.browseFn = func() (appList, error) { return appList{}, errors.New("the app list does not load") }
		d.procsFn = func(context.Context) (map[uint64]string, error) {
			if list == nil {
				return nil, errors.New("no process list")
			}
			return list, nil
		}
		d.sb.pid = sbPID
		return d
	}
	named := appDevice(map[uint64]driver.App{37: {ID: springBoard}, 395: {ID: "com.apple.Preferences"}}, []uint64{700})
	for _, c := range []struct {
		name string
		d    *Device
		pid  int
		si   screenInfo
		want frameOwner
	}{
		{"SpringBoard, named", named, 37, inner, ownerSpringBoard},
		{"an app, named", named, 395, inner, ownerApp},
		{"a process of no app", named, 700, inner, ownerApp},
		{"SpringBoard by its executable", device(procs, 0), 37, inner, ownerSpringBoard},
		{"an app by its executable", device(procs, 0), 395, inner, ownerApp},
		{"SpringBoard by its known process", device(nil, 37), 37, inner, ownerSpringBoard},
		{"nothing tells", device(nil, 0), 37, inner, ownerUnknown},
		{"not in the list", device(procs, 0), 999, inner, ownerUnknown},
		{"one display: an app, as ever", device(procs, 37), 37, outer, ownerApp},
		{"one display, named", named, 37, outer, ownerSpringBoard},
	} {
		if got := c.d.frameOwner(t.Context(), c.pid, c.si); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// What SpringBoard shows over an app on the inner display is in the
// display's own frame too, down to one small item that fits both frames.
func TestTurnDuoOverlays(t *testing.T) {
	si := duoInner("rot90")
	bars := sbOverlay{key: [2]uint64{37, 600}, els: []raxElement{
		sbEl(600, -1, 0, traitButton, "Messages, Anna, Lunch?", axpRect{X: 71, Y: 40, W: 10, H: 16})}}
	want := screen.Rect{X: 2685, Y: 213, W: 48, H: 30}
	f := sbTurn(si, false)
	if r := overlayRect(turnOverlay(bars, f, 3, si.Width, si.Height), 3, si.Width, si.Height); r != want {
		t.Errorf("the item at %+v, want %+v", r, want)
	}
	if r, _ := newOverlayRects(&sbProbe{overlays: []sbOverlay{bars}, at: time.Now()}, nil, 3, f, si.Width, si.Height); len(r) != 1 || r[0] != want {
		t.Errorf("before a tap: %+v, want %+v", r, want)
	}
	// Upside down it is turned as well.
	si = duoInner("rot180")
	want = screen.Rect{X: 1764, Y: 2685, W: 30, H: 48}
	if got := turnOverlays([]sbOverlay{bars}, sbTurn(si, false), 3, si.Width, si.Height); overlayRect(got[0], 3, si.Width, si.Height) != want {
		t.Errorf("upside down: %+v, want %+v", overlayRect(got[0], 3, si.Width, si.Height), want)
	}
}

// A 13-inch iPad Pro (M4) in landscape, as reported in GitHub issue #345
// (iPadOS 27.2): a 3200x2400 interface at 2 pixels a point, three quarters
// from the device's own frame (1200x1600 points). Whether its display is
// mounted upright or sideways (as the iPad Pro 11-inch's), the touch
// panel's turn is the same.
func ipadPro13() []screenInfo {
	return []screenInfo{
		{Width: 3200, Height: 2400, Scale: 2, Orientation: "rot270", Native: "rot0", DisplayID: 1},
		{Width: 3200, Height: 2400, Scale: 2, Orientation: "rot0", Native: "rot270", DisplayID: 1},
	}
}

// at returns an element of process pid whose frame is w×h points around
// x,y.
func at(pid int, x, y, w, h float64) raxElement {
	return raxElement{Object: &axpObject{PID: pid}, Frame: axpRect{X: x - w/2, Y: y - h/2, W: w, H: h},
		HasFrame: true, IsElement: true, Visible: true}
}

// centerPx is the middle of e's frame in pixels at scale.
func centerPx(e raxElement, scale float64) [2]float64 {
	return [2]float64{(e.Frame.X + e.Frame.W/2) * scale, (e.Frame.Y + e.Frame.H/2) * scale}
}

// SpringBoard's elements as the issue lists them, in the device's own
// frame: the Dock's icons along the left edge (@123,988 to @123,2213), the
// page indicator (@345,1600), the Edit button (@2342,92), and an icon on
// the right half of the screen.
func sbHomeSideways() []raxElement {
	els := []raxElement{at(37, 800, 600, 1600, 1200)} // SpringBoard: the interface's frame (its scale was right)
	for _, y := range []float64{494, 581.5, 1106.5} {
		els = append(els, at(37, 61.5, y, 60, 60)) // the Dock
	}
	return append(els,
		at(37, 172.5, 800, 20, 100), // the page indicator
		at(37, 1171, 46, 30, 60),    // Edit
		at(37, 900, 1450, 60, 60),   // an icon at 1450,300 points
		at(90, 600, 300, 300, 300),  // a widget, another process's
	)
}

func TestTurnSpringBoard(t *testing.T) {
	for _, si := range ipadPro13() {
		name := si.Orientation + "/" + si.Native
		f := sbTurn(si, false)
		if f != (sbFrames{turn: 3}) {
			t.Fatalf("%s: turn %+v, want 3", name, f)
		}
		els := sbHomeSideways()
		scale := sbScale(els[0], si)
		if scale != 2 {
			t.Fatalf("%s: scale %v, want 2", name, scale)
		}
		got, turned := turnSpringBoard(els, 37, f, scale, si.Width, si.Height, true, false)
		if !turned {
			t.Fatalf("%s: SpringBoard's frames were not turned", name)
		}
		for i, want := range [][2]float64{
			{1600, 1200}, // the application element keeps its frame
			{988, 2277}, {1163, 2277}, {2213, 2277},
			{1600, 2055},
			{92, 58},
			{2900, 600},
			{1200, 600}, // the widget keeps its frame, placed from its host's
		} {
			if c := centerPx(got[i], scale); math.Abs(c[0]-want[0]) > 0.5 || math.Abs(c[1]-want[1]) > 0.5 {
				t.Errorf("%s: element %d at %v, want %v", name, i, c, want)
			}
		}
		if els[1].Frame.X != 31.5 {
			t.Errorf("%s: the walk's own elements changed: %+v", name, els[1].Frame)
		}
		// The read places them on the screen the right way up, all inside it.
		out, _, _ := raxScreenElements(got, scale, si.Width, si.Height, springBoard)
		for _, e := range out {
			if b := e.Bounds; b.X < 0 || b.Y < 0 || b.X+b.W > si.Width || b.Y+b.H > si.Height {
				t.Errorf("%s: %+v outside the screen", name, b)
			}
		}

		// A window of the device's own frame says so on its own.
		win := []raxElement{at(37, 800, 600, 1600, 1200), at(37, 600, 800, 1200, 1600), at(37, 1171, 46, 30, 60)}
		if got, turned := turnSpringBoard(win, 37, f, scale, si.Width, si.Height, true, false); !turned || centerPx(got[2], 2) != [2]float64{92, 58} {
			t.Errorf("%s: a sideways window: turned %v, Edit at %v", name, turned, centerPx(got[2], 2))
		}

		// An application element in the device's own frame: its width is
		// the screen's height (raxScale would say 3200/1200).
		if s := sbScale(at(37, 600, 800, 1200, 1600), si); s != 2 {
			t.Errorf("%s: scale %v from a sideways SpringBoard, want 2", name, s)
		}
	}

	si := ipadPro13()[0]
	// Frames that fit both ways stay: the Dock and the page indicator alone.
	dock := sbHomeSideways()[:5]
	if _, turned := turnSpringBoard(dock, 37, sbFrames{turn: 3}, 2, si.Width, si.Height, true, false); turned {
		t.Error("a screen that fits both frames was turned")
	}
	// SpringBoard in the interface's frame stays: an icon at 1450,300.
	upright := []raxElement{at(37, 800, 600, 1600, 1200), at(37, 1450, 300, 60, 60), at(37, 988/2, 2277/2, 60, 60), at(37, 900, 1210, 60, 60)}
	if _, turned := turnSpringBoard(upright, 37, sbFrames{turn: 3}, 2, si.Width, si.Height, true, false); turned {
		t.Error("SpringBoard in the interface's frame was turned")
	}
	// Another process's elements say nothing: a keyboard's keys across the
	// interface's width do not keep SpringBoard's frames from turning.
	kb := append(sbHomeSideways(), at(91, 1500, 1100, 120, 80))
	got, _ := turnSpringBoard(kb, 37, sbFrames{turn: 3}, 2, si.Width, si.Height, true, false)
	if got[len(kb)-1].Frame != kb[len(kb)-1].Frame || centerPx(got[5], 2) != [2]float64{92, 58} {
		t.Errorf("the key at %+v, Edit at %v", got[len(kb)-1].Frame, centerPx(got[5], 2))
	}
	// Nothing turns when the interface is not a quarter turn from the
	// device's frame, or which way it is turned is in doubt.
	if f := sbTurn(screenInfo{Width: 2400, Height: 3200, Scale: 2, Orientation: "rot0", DisplayID: 1}, false); f != (sbFrames{}) {
		t.Errorf("upright iPad: turn %+v", f)
	}
	if f := sbTurn(screenInfo{Width: 2400, Height: 3200, Scale: 2, Orientation: "rot90", Native: "rot270", DisplayID: 1}, false); f != (sbFrames{}) {
		t.Errorf("an iPad mounted sideways, held upright: turn %+v", f)
	}
	if f := sbTurn(si, true); f != (sbFrames{}) {
		t.Errorf("in doubt: turn %+v", f)
	}
	if _, turned := turnSpringBoard(sbHomeSideways(), 37, sbFrames{}, 2, si.Width, si.Height, true, false); turned {
		t.Error("turned with no turn to make")
	}
}

// SpringBoard's alert over Settings in landscape (issue #345): Settings'
// own Delete App button is right, at 1920,925, and the alert's Delete
// came at 1113,1748 where OCR read it at 1743,1290.
func deleteAlert(top raxElement) sbOverlay {
	top.Type, top.IsElement = xcAlert, false
	els := []raxElement{
		top,
		sbEl(501, 0, xcStaticText, traitStaticText, "Delete “Calculator”?", axpRect{X: 680, Y: 600, W: 40, H: 400}),
		sbEl(502, 0, xcButton, traitButton, "Delete", axpRect{X: 534.5, Y: 809, W: 44, H: 130}),
		sbEl(503, 0, xcButton, traitButton, "Cancel", axpRect{X: 534.5, Y: 661, W: 44, H: 130}),
	}
	els[0].Object = &axpObject{PID: 37, ID: 500}
	els[0].Parent = -1
	return sbOverlay{key: [2]uint64{37, 500}, els: els}
}

func TestTurnSpringBoardAlert(t *testing.T) {
	for _, si := range ipadPro13() {
		name := si.Orientation + "/" + si.Native
		settings := []raxElement{at(120, 800, 600, 1600, 1200), at(120, 960, 462.5, 400, 44)}
		got, scale, _ := placeFrames(settings, si, ownerApp, false)
		if centerPx(got[1], scale) != [2]float64{1920, 925} {
			t.Errorf("%s: Settings' button moved to %v", name, centerPx(got[1], scale))
		}
		f := sbTurn(si, false)
		for _, top := range []struct {
			what string
			el   raxElement
		}{
			{"a window of the device's frame", at(37, 600, 800, 1200, 1600)},
			{"the alert's box, centered in the device's frame", at(37, 600, 800, 300, 540)},
		} {
			over := []sbOverlay{deleteAlert(top.el)}
			got := turnOverlays(over, f, scale, si.Width, si.Height)
			if c := centerPx(got[0].els[2], scale); math.Abs(c[0]-1748) > 0.5 || math.Abs(c[1]-1287) > 0.5 {
				t.Errorf("%s, %s: Delete at %v, want 1748,1287", name, top.what, c)
			}
			if over[0].els[2].Frame.X != 534.5 {
				t.Errorf("%s, %s: the probe's overlay changed", name, top.what)
			}
			// As a tap's check places it.
			p := &sbProbe{overlays: over, at: time.Now()}
			r, _ := newOverlayRects(p, nil, scale, f, si.Width, si.Height)
			if len(r) != 1 || r[0].X+r[0].W > si.Width || r[0].Y+r[0].H > si.Height || r[0].W < r[0].H {
				t.Errorf("%s, %s: the alert's place %v", name, top.what, r)
			}
		}
	}

	si := ipadPro13()[0]
	// An alert in the interface's frame stays: its window, or its box
	// centered in the interface.
	for _, top := range []raxElement{at(37, 800, 600, 1600, 1200), at(37, 800, 600, 540, 300)} {
		o := deleteAlert(top)
		o.els[1].Frame = axpRect{X: 600, Y: 480, W: 400, H: 40}
		o.els[2].Frame = axpRect{X: 807, Y: 623, W: 130, H: 44}
		o.els[3].Frame = axpRect{X: 663, Y: 623, W: 130, H: 44}
		if got := turnOverlay(o, sbFrames{turn: 3}, 2, si.Width, si.Height); got.els[2].Frame != o.els[2].Frame {
			t.Errorf("an alert in the interface's frame (%+v) moved: %+v", top.Frame, got.els[2].Frame)
		}
	}
	// A banner at the top fits both frames, and stays.
	b := sbOverlay{key: [2]uint64{37, 600}, els: []raxElement{
		sbEl(600, -1, 0, traitButton, "Messages, Anna, Lunch?", axpRect{X: 600, Y: 10, W: 400, H: 80})}}
	if got := turnOverlay(b, sbFrames{turn: 3}, 2, si.Width, si.Height); got.els[0].Frame != b.els[0].Frame {
		t.Errorf("a banner moved: %+v", got.els[0].Frame)
	}
	// An iPhone's alert over an app in landscape, in the interface's
	// frame, stays.
	phone := screenInfo{Width: 2436, Height: 1125, Scale: 3, Orientation: "rot90", Native: "rot0"}
	o := sbOverlay{key: [2]uint64{37, 500}, els: []raxElement{
		sbEl(500, -1, xcAlert, 0, "", axpRect{X: 271, Y: 87.5, W: 270, H: 200}),
		sbEl(501, 0, xcButton, traitButton, "Stop", axpRect{X: 281, Y: 230, W: 120, H: 44}),
		sbEl(502, 0, xcButton, traitButton, "Repeat", axpRect{X: 411, Y: 230, W: 120, H: 44}),
	}}
	if got := turnOverlay(o, sbTurn(phone, false), 3, phone.Width, phone.Height); got.els[1].Frame != o.els[1].Frame {
		t.Errorf("an iPhone's alert in landscape moved: %+v", got.els[1].Frame)
	}
	o.els[0].Frame = axpRect{W: 812, H: 375}
	if got := turnOverlay(o, sbTurn(phone, false), 3, phone.Width, phone.Height); got.els[1].Frame != o.els[1].Frame {
		t.Errorf("an iPhone's alert window in landscape moved: %+v", got.els[1].Frame)
	}
}

// An app's own frames on the iPad in landscape are never turned, not even
// a list scrolled past the bottom edge in the left part of a split view,
// which fits the device's own frame.
func TestPlaceFramesIPadSplit(t *testing.T) {
	split := []raxElement{at(120, 800, 600, 1600, 1200)}
	for y := -100.0; y < 1600; y += 100 {
		split = append(split, at(120, 250, y, 500, 60))
	}
	for _, si := range ipadPro13() {
		got, _, _ := placeFrames(split, si, ownerApp, false)
		for i := range split {
			if got[i].Frame != split[i].Frame {
				t.Errorf("%s: element %d moved to %+v", si.Orientation, i, got[i].Frame)
			}
		}
	}
}
