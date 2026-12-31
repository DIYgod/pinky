package ios

import (
	"context"
	"math"
	"os"
	"strconv"
	"strings"

	"github.com/DIYgod/pinky/internal/screen"
)

// Frames on a foldable. An iPhone Duo (iPhone19,4) unfolded, its inner
// display in use (displayId 2 on the phone, 7 on vphone's virtual one),
// measured on 2026-11-11 on the phone in landscape and on 2026-12-31 on
// vphone (iOS 27.2) in portrait, landscape and upside down. Which frame an
// element's comes in goes by its process, not by where it lies:
//
//   - An app's elements are in the interface's frame, 951x669 points in
//     landscape. Its application element's own frame is the display's, not
//     turned (669x951): scaling by its width (2853/669) put every element
//     1.42 times too far from the top left corner (raxScale).
//   - SpringBoard's elements are in the display's own frame, 669x951 points
//     whatever way the interface is turned: the home screen, the App
//     Library, its menus and alerts, the status bar's items. Its application
//     element's frame is the outer display's (466x678), which says nothing
//     about the inner one, though its proportions are within 3% of it.
//
// The phone's records have SpringBoard's icons and an app in landscape only;
// the other orientations, the App Library and alerts are vphone's.
//
// So on a second display (displayId 2 or more, as touchSurface) Pinky takes
// it that SpringBoard's frames are always to be turned, at the display's
// scale (sbTurn, sbScale), and an app's never. Until 2026-12-31 Pinky turned
// them only when they reached past the interface's bottom edge, which a
// home screen page or an App Library on the right half of the screen, or an
// alert in the middle, does not: refs opened the wrong icon.

// near reports whether a is within 3% of b.
func near(a, b float64) bool { return b != 0 && math.Abs(a-b)/math.Abs(b) < 0.03 }

// raxScale returns the pixels per point of a walk's frames on the screen si
// describes the right way up.
func raxScale(app raxElement, si screenInfo) float64 {
	if si.DisplayID < 2 {
		if app.HasFrame && app.Frame.W > 0 {
			return float64(si.Width) / app.Frame.W
		}
		return si.Scale
	}
	points := si.Scale
	w, h := float64(si.Width), float64(si.Height)
	if !app.HasFrame || app.Frame.W <= 0 || app.Frame.H <= 0 || w <= 0 || h <= 0 {
		return points
	}
	ratio := app.Frame.W / app.Frame.H
	upright := w / app.Frame.W
	switch {
	case near(ratio, w/h) && (points <= 0 || near(upright, points) || !near(h/app.Frame.W, points)):
		// The app's frame is the interface's, as on every one-screen phone
		// (and an iPhone app on an iPad, whose frame is smaller than the
		// screen: that is why the frame, not the point scale, decides).
		return upright
	case near(ratio, h/w) && (points <= 0 || near(h/app.Frame.W, points)):
		return h / app.Frame.W // the frame is the display's, not turned
	case points > 0:
		return points
	}
	return upright
}

// frameOwner says whose elements a walk has, which on a second display
// tells the frame they come in.
type frameOwner int

const (
	ownerApp frameOwner = iota
	ownerSpringBoard
	ownerUnknown // the process could not be looked up
)

// frameOwner tells whose elements a walk of the process pid has on screen
// si. A process the app list does not name counts as an app on one display,
// as ever; on a second one its executable is looked at too, since taking
// SpringBoard for an app there misplaces everything: the app list may fail
// to load where the process list came, on a session's first read for one.
func (d *Device) frameOwner(ctx context.Context, pid int, si screenInfo) frameOwner {
	app, ok := d.appForPID(ctx, uint64(pid))
	switch {
	case app.ID == springBoard:
		return ownerSpringBoard
	case ok || si.DisplayID < 2:
		return ownerApp
	}
	d.sb.mu.Lock()
	sb := d.sb.pid
	d.sb.mu.Unlock()
	if sb != 0 && sb == pid {
		return ownerSpringBoard
	}
	d.svcMu.Lock()
	_, noApp := d.pidMiss[uint64(pid)] // listed, and no app of the list's
	d.svcMu.Unlock()
	if noApp {
		return ownerApp
	}
	procs, err := d.processPaths(ctx)
	if exe, listed := procs[uint64(pid)]; err == nil && listed {
		if strings.HasPrefix(exe, springBoardPath) {
			return ownerSpringBoard
		}
		return ownerApp
	}
	return ownerUnknown
}

// ownerByFrame tells whose elements a walk has from its application
// element's frame on a second display: an app's is that display's, either
// way up, and SpringBoard's is the smaller, outer one's, on the phone and on
// vphone's virtual one alike. An app on half of the inner display would have
// nearly the outer one's size (669x475 points); whether an app ever reports
// such a frame is not known.
func ownerByFrame(app raxElement, si screenInfo) frameOwner {
	if !app.HasFrame || app.Frame.W <= 0 || app.Frame.H <= 0 || si.Scale <= 0 {
		return ownerUnknown
	}
	long, short := max(app.Frame.W, app.Frame.H), min(app.Frame.W, app.Frame.H)
	l := float64(max(si.Width, si.Height)) / si.Scale
	s := float64(min(si.Width, si.Height)) / si.Scale
	switch {
	case near(long, l) && near(short, s):
		return ownerApp
	case long < 0.9*l && near(short/long, s/l): // the outer one is smaller, of the same shape
		return ownerSpringBoard
	}
	return ownerUnknown
}

// placeFrames returns the elements of a walk, whose they are, with their
// frames in the interface's, and the pixels per point of those, on the
// screen si describes the right way up. doubt says that which way the
// interface is turned is in doubt. turned says whether any frame was turned.
//
// For an unknown process on a second display its application element tells
// (ownerByFrame); when that does not either, elements are turned a quarter
// if they say themselves that they are in the display's own frame, as the
// iPad's SpringBoard's are. All keep a place, as the gateway's rules go by
// where elements are.
func placeFrames(els []raxElement, si screenInfo, who frameOwner, doubt bool) (out []raxElement, scale float64, turned bool) {
	if who == ownerUnknown {
		who = ownerByFrame(els[0], si)
	}
	var f sbFrames
	switch who {
	case ownerSpringBoard:
		scale, f = sbScale(els[0], si), sbTurn(si, doubt)
	case ownerUnknown:
		scale, f = raxScale(els[0], si), sbFrames{turn: si.turn()}
	default:
		return els, raxScale(els[0], si), false
	}
	out, turned = turnSpringBoard(els, els[0].Object.PID, f, scale, si.Width, si.Height, true, false)
	return out, scale, turned
}

// SpringBoard's frames on a turned iPad. Reported on an iPad Pro 13-inch
// (M4) with iPadOS 27.2 over CoreDevice in landscape (GitHub issue #345; not
// measured by us): apps' frames are the interface's, 1600x1200 points at 2
// pixels a point, but SpringBoard's are in the device's own frame, upright
// when the iPad is held the usual way (1200x1600 points), on the home
// screen, the Dock, folders, the App Library and the Today View, and in its
// alerts over an app (Delete App over Settings) while the app's elements
// under them are right: the Dock's icons came along the left edge, x 61
// points, y 494 to 1106; the page indicator at 172,800; the Edit button at
// 1171,46. The turn from that frame into the interface's is the touch
// panel's (touchTurn: an iPad's display may be mounted landscape, and the
// display's own frame is then not that one), three quarters there. Since
// the scale those reads used was right, SpringBoard's application element
// had the interface's frame, or none.
//
// SpringBoard's frames are turned only when they say so themselves
// (turnSpringBoard); a screen whose frames fit both ways, such as a home
// screen page with nothing but the Dock, stays as it comes. Other
// processes' elements in its tree (widgets, the keyboard) keep their
// frames: those are placed from the frame of the element hosting them
// (raxScreenElements), which turns with SpringBoard's.

// sbFrames says how SpringBoard's frames lie on the screen.
type sbFrames struct {
	turn quarter // takes them from the device's or display's own frame into the interface's; 0 for none
	// sure is set on a second display, where they are always in the
	// display's own frame. Elsewhere the frames themselves tell.
	sure bool
}

// sbTurn is how SpringBoard's frames lie on screen si, the right way up. On
// one display there is no turn to make when the interface is not a quarter
// turn from the device's own frame, or which way it is turned is in doubt
// (turndoubt.go).
func sbTurn(si screenInfo, doubt bool) sbFrames {
	if si.DisplayID >= 2 {
		return sbFrames{turn: si.turn(), sure: true}
	}
	q := si.touchTurn()
	if doubt || !q.swaps() {
		return sbFrames{}
	}
	return sbFrames{turn: q}
}

// sbScale is raxScale for a walk of SpringBoard: when its application
// element's frame is the screen's turned a quarter, its width is the
// screen's height. On a second display that frame is another display's, so
// the scale is the display's own.
func sbScale(app raxElement, si screenInfo) float64 {
	if si.DisplayID >= 2 {
		if si.Scale > 0 {
			return si.Scale
		}
		return raxScale(app, si)
	}
	w, h := float64(si.Width), float64(si.Height)
	if app.HasFrame && app.Frame.W > 0 && app.Frame.H > 0 && w > 0 && h > 0 {
		if ratio := app.Frame.W / app.Frame.H; near(ratio, h/w) && !near(ratio, w/h) {
			return h / app.Frame.W
		}
	}
	return raxScale(app, si)
}

// overlayScale is the pixels per point of SpringBoard's overlays over an app
// whose frames are read at scale: on a second display the display's own, as
// in sbScale, whatever frame the app reports for itself.
func overlayScale(si screenInfo, scale float64) float64 {
	if si.DisplayID >= 2 && si.Scale > 0 {
		return si.Scale
	}
	return scale
}

// sbEvidence counts what frames say about the frame they are in: sideways
// for the device's own (h wide and w tall, in points), upright for the
// interface's (w by h).
type sbEvidence struct{ sideways, upright int }

func (v sbEvidence) turned() bool { return v.sideways > 0 && v.upright == 0 }

// fillsFrame reports whether r is a whole w×h frame, as a window is.
func fillsFrame(r axpRect, w, h float64) bool {
	return math.Abs(r.X) <= 0.03*w && math.Abs(r.Y) <= 0.03*h && near(r.W, w) && near(r.H, h)
}

// inFrame reports whether point x,y lies in a w×h frame, give or take 4%.
func inFrame(x, y, w, h float64) bool {
	return x >= -0.04*w && x <= 1.04*w && y >= -0.04*h && y <= 1.04*h
}

// sbWeigh adds what frame r of an element says to v, for an interface of
// w×h points: a frame that fills one of the two frames, or the middle of a
// visible element that lies in one of them only.
func sbWeigh(v *sbEvidence, r axpRect, visible bool, w, h float64) {
	switch {
	case fillsFrame(r, h, w):
		v.sideways++
	case fillsFrame(r, w, h):
		v.upright++
	case visible:
		x, y := r.X+r.W/2, r.Y+r.H/2
		inside, inOwn := inFrame(x, y, w, h), inFrame(x, y, h, w)
		if inOwn && !inside {
			v.sideways++
		} else if inside && !inOwn {
			v.upright++
		}
	}
}

// turnSpringBoard returns SpringBoard's elements els with their frames
// turned as f says into the interface's, a w×h pixel screen at scale pixels
// a point, when SpringBoard's own (those of process pid) are in the device's
// or display's own frame: always when f is sure, else when the frames say so
// themselves; otherwise els as they are. app says els[0] is
// the application element, which keeps its frame and says nothing (its
// frame was the interface's where the others' were not). dialog says els
// are an alert's, which iOS centers: their frames' middle at the middle of
// one frame and not the other's tells which, where a small alert fits
// both. Other processes' elements keep their frames, which are placed
// from their host's. turned says whether any frame was turned.
func turnSpringBoard(els []raxElement, pid int, f sbFrames, scale float64, w, h int, app, dialog bool) (out []raxElement, turned bool) {
	if f.turn&3 == 0 || (!f.sure && !f.turn.swaps()) || scale <= 0 || w <= 0 || h <= 0 || len(els) == 0 {
		return els, false
	}
	iw, ih := float64(w)/scale, float64(h)/scale // the interface, in points
	fw, fh := iw, ih                             // the frame the elements are in
	if f.turn.swaps() {
		fw, fh = ih, iw
	}
	own := func(e raxElement) bool { return e.Object == nil || e.Object.PID == pid }
	first := 0
	if app {
		first = 1
	}
	var sb sbEvidence
	var box axpRect
	boxed := false
	for _, e := range els[first:] {
		if !own(e) || !e.HasFrame || e.Frame.W <= 0 || e.Frame.H <= 0 {
			continue
		}
		sbWeigh(&sb, e.Frame, e.Visible, iw, ih)
		if boxed {
			box = unionPoints(box, e.Frame)
		} else {
			box, boxed = e.Frame, true
		}
	}
	if dialog && boxed {
		x, y := box.X+box.W/2, box.Y+box.H/2
		centered := func(w, h float64) bool {
			return math.Abs(x-w/2) <= 0.05*w && math.Abs(y-h/2) <= 0.05*h
		}
		if own, inside := centered(ih, iw), centered(iw, ih); own && !inside {
			sb.sideways++
		} else if inside && !own {
			sb.upright++
		}
	}
	if !f.sure && !sb.turned() {
		return els, false
	}
	out = make([]raxElement, len(els))
	copy(out, els)
	for i := range out {
		if e := &out[i]; i >= first && e.HasFrame && own(*e) {
			e.Frame = turnRect(e.Frame, fw, fh, f.turn)
		}
	}
	return out, true
}

// turnOverlay returns overlay o with its frames turned as turnSpringBoard
// says.
func turnOverlay(o sbOverlay, f sbFrames, scale float64, w, h int) sbOverlay {
	o.els, _ = turnSpringBoard(o.els, int(o.key[0]), f, scale, w, h, false, overlayKind(o.els) == screen.EventDialog)
	return o
}

// turnOverlays returns overlays over with their frames turned as
// turnOverlay says, leaving over as it is.
func turnOverlays(over []sbOverlay, f sbFrames, scale float64, w, h int) []sbOverlay {
	if f.turn == 0 || len(over) == 0 {
		return over
	}
	out := make([]sbOverlay, len(over))
	for i, o := range over {
		out[i] = turnOverlay(o, f, scale, w, h)
	}
	return out
}

// turnRect returns where rectangle r of a w×h frame lands when the frame
// turns q clockwise.
func turnRect(r axpRect, w, h float64, q quarter) axpRect {
	x0, y0 := turnPointF(r.X, r.Y, w, h, q)
	x1, y1 := turnPointF(r.X+r.W, r.Y+r.H, w, h, q)
	return axpRect{X: math.Min(x0, x1), Y: math.Min(y0, y1), W: math.Abs(x1 - x0), H: math.Abs(y1 - y0)}
}

func turnPointF(x, y, w, h float64, q quarter) (float64, float64) {
	switch q & 3 {
	case 1:
		return h - y, x
	case 2:
		return w - x, h - y
	case 3:
		return y, w - x
	}
	return x, y
}

// touchTurnOverride is PINKY_IOS_TOUCH_TURN, a quarter turn 0 to 3 that
// replaces the touch mapping's own, for measuring a phone whose touches land
// wrong. Unset in normal use.
func touchTurnOverride() (quarter, bool) {
	v, err := strconv.Atoi(os.Getenv("PINKY_IOS_TOUCH_TURN"))
	if err != nil || v < 0 || v > 3 {
		return 0, false
	}
	return quarter(v), true
}

// touchService is the HID service touches go to: surface (0 for the
// built-in touchscreen), or PINKY_IOS_TOUCH_SERVICE when set, for measuring
// a phone with more than one touchscreen.
func touchService(surface uint64) uint64 {
	if v, err := strconv.ParseUint(os.Getenv("PINKY_IOS_TOUCH_SERVICE"), 0, 64); err == nil && v != 0 {
		return v
	}
	if surface != 0 {
		return surface
	}
	return surfaceTouchscreen
}

// touchSurface is the touchscreen over the display in use. Each display of
// a phone with two (iPhone Duo) has its own, at service 256 plus the
// display's id: measured on 2026-11-11 on an iPhone Duo, iOS 27, unfolded
// in landscape, its inner display (displayId 2) takes touches at 258 and
// its outer one (displayId 1) at 257, the built-in id. Touches sent to 257
// while the inner display is in use reach no app. The inner panel's
// 0..65535 range is in that display's own frame turned as touchTurn says,
// like any other, so only the service differs. Phones with one display name
// no displayId (0) and keep 257; the display in use is always one of the
// phone's own (chooseDisplay), so an id of 2 or more means a second screen.
func touchSurface(si screenInfo) uint64 {
	if si.DisplayID >= 2 {
		return 256 + uint64(si.DisplayID)
	}
	return 0
}
