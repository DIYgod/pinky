package ios

import (
	"context"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/DIYgod/pinky/internal/screen"
)

// Apps in a window on an iPad, read through WebDriverAgent (GitHub issue
// #448). Measured on the iPad Pro 11-inch (M5) Simulator, 834x1210 points,
// iPadOS 27.0 and 26.5, WebDriverAgent 16.15.3, on 2026-12-25:
//
//   - The tree's root and the app's windows have the window's size and
//     start at 0,0, while gestures take points of the whole screen. So a tap
//     at an element's own frame landed on what lies there on the screen.
//   - GET /window/size gives the window's size too, its sides swapped for an
//     upright window on a landscape iPad: neither tells the screen's turn.
//     GET /rotation and /wda/screen do.
//   - SpringBoard's tree has a card for each app on the screen,
//     "card:<bundle id>:sceneID:...", with the window's frame. The app's own
//     picture is the card or a view in it of the same shape: an iPhone app
//     is drawn in the middle of a card as large as the screen, or enlarged,
//     and on iPadOS 26.5 enlarged in a window. The card's frames are the
//     panel's, whichever way the iPad is turned, as the window that holds
//     the cards shows.
//   - Alerts, popovers, menus and web pages are in the window's points. The
//     keyboard is in a Window of the tree as large as the screen, in the
//     screen's points: the interface's on 27.0, the panel's on 26.5.
//   - Only the card of the window on top holds "window-controls:<bundle
//     id>" and "resize-grabber". WebDriverAgent takes the app at a fixed
//     point of the screen, a fifth of its shorter side from the top left,
//     for the one in front, which may lie under another window.
//
// So a tree whose root is smaller than an iPad's screen is moved onto the
// screen (placeTree), at the cost of SpringBoard's tree with it. When the
// card does not tell, the labels in the picture do (axwindow.go), and when
// they do not either, elements have no place but where OCR found their
// text: a tap by ref at a wrong place would land on something the rules
// never judged.

// wdaPlace is where the app of a tree is on the screen, in points.
type wdaPlace struct {
	state windowState // windowPlaced or windowUnsure
	win   wdaRect     // the app's own frame, on the screen
	// over are the other windows that may lie over the app's.
	over []wdaRect
}

// wdaCardTree asks for a tree with no more than windowPlace reads of it:
// SpringBoard's took 0.55 s this way and 2.7 s whole, on a busy Mac.
const wdaCardTree = "/source?format=json&excluded_attributes=visible,accessible,nativeAccessibilityElement,enabled,focused,placeholderValue,nativeFrame,frame,traits,minValue,maxValue"

const (
	wdaCardPrefix     = "card:"
	wdaControlsPrefix = "window-controls:"
	wdaResizeGrabber  = "resize-grabber"
	// wdaCardSlack is how far, in points, a side of a card's view may be
	// from the app's shape: frames come rounded outwards.
	wdaCardSlack = 3
)

// wdaCardWait bounds reading SpringBoard's tree for its cards: input waits
// for it, and it counts as time the app's own tree took (wda_tree.go).
const wdaCardWait = 3 * time.Second

// iPad reports whether the device is an iPad.
func (d *WDADevice) iPad() bool { return deviceWord(d.info.Model) == "iPad" }

// panelPoints is the screen's size in points, held upright.
func (d *WDADevice) panelPoints() (w, h float64) {
	if d.scale <= 0 {
		return 0, 0
	}
	pw, ph := d.dims()
	return float64(min(pw, ph)) / d.scale, float64(max(pw, ph)) / d.scale
}

func sizedAs(r wdaRect, w, h float64) bool {
	return math.Abs(r.Width-w) < 0.01*w && math.Abs(r.Height-h) < 0.01*h
}

// placeTree moves the tree of an app that does not fill an iPad's screen
// onto it, and records the screen's turn. It reports false, having asked
// the phone nothing, for every other tree but SpringBoard's when windows
// are on the screen, whose frames may be the panel's.
func (d *WDADevice) placeTree(ctx context.Context, root *wdaNode) bool {
	pw, ph := d.panelPoints()
	r := root.Rect
	if !d.iPad() || pw <= 0 || r.Width <= 0 || r.Height <= 0 {
		return false
	}
	if sizedAs(r, pw, ph) || sizedAs(r, ph, pw) {
		if r.Width > r.Height || strings.TrimSpace(strOr(root.Label)) != "" || len(windowCards(root)) == 0 {
			return false
		}
		// With windows on a landscape screen, SpringBoard's whole tree is
		// the panel's.
		if q, ok := d.turnNow(ctx); ok && q.swaps() {
			turnTree(root, r.Width, r.Height, q)
			d.seeOrientation(root.Rect.Width, root.Rect.Height)
			return true
		}
		return false
	}
	if min(r.Width, r.Height) > pw*1.03 || max(r.Width, r.Height) > ph*1.03 {
		return false
	}
	q, turned := d.turnNow(ctx)
	if turned {
		if q.swaps() {
			d.seeOrientation(ph, pw)
		} else {
			d.seeOrientation(pw, ph)
		}
	}
	place := wdaPlace{state: windowUnsure}
	if turned {
		if app, err := d.c.activeApp(ctx); err == nil && app.BundleID != "" {
			if sb, err := d.springBoardTree(ctx); err == nil {
				place = cardPlace(sb, app.BundleID, strOr(root.Label), r, pw, ph, q)
			}
		}
	}
	d.moveTree(root, place, q)
	return true
}

// springBoardTree reads SpringBoard's tree with an app in front. The
// session takes SpringBoard for the active app meanwhile, so no input goes
// out until it is done: text would be typed into SpringBoard. GET
// /wda/activeAppInfo and /rotation go without the session and still answer
// for the app.
func (d *WDADevice) springBoardTree(ctx context.Context) (*wdaNode, error) {
	d.inputMu.Lock()
	defer d.inputMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, wdaCardWait)
	defer cancel()
	d.onSpringBoard.Store(true)
	defer d.leaveSpringBoard(ctx)
	if err := d.activeAppSetting(ctx, springBoard); err != nil {
		return nil, err
	}
	var root wdaNode
	if err := d.c.do(ctx, d.c.long, http.MethodGet, wdaCardTree, nil, &root); err != nil {
		return nil, err
	}
	return &root, nil
}

// leaveSpringBoard makes the session find the active app itself again, if
// springBoardTree changed that, also when ctx has ended. If it failed, it is
// called again before the next tree, text or gesture, which would be
// SpringBoard's.
func (d *WDADevice) leaveSpringBoard(ctx context.Context) error {
	if !d.onSpringBoard.Load() {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	err := d.activeAppSetting(ctx, "auto")
	if err == nil {
		d.onSpringBoard.Store(false)
	}
	return err
}

func (d *WDADevice) activeAppSetting(ctx context.Context, app string) error {
	return d.c.do(ctx, d.c.hc, http.MethodPost, "/appium/settings", map[string]any{"settings": map[string]any{"defaultActiveApplication": app}}, nil)
}

// windowCards lists the cards in SpringBoard's tree.
func windowCards(root *wdaNode) []*wdaNode {
	var out []*wdaNode
	eachNode(root, func(n *wdaNode) bool {
		if strings.HasPrefix(strOr(n.Identifier), wdaCardPrefix) {
			out = append(out, n)
			return false
		}
		return true
	})
	return out
}

// eachNode calls fn for n and all below it, but not below a node fn
// returns false for.
func eachNode(n *wdaNode, fn func(*wdaNode) bool) {
	if !fn(n) {
		return
	}
	for i := range n.Children {
		eachNode(&n.Children[i], fn)
	}
}

// cardPlace finds in SpringBoard's tree where the app named bundle, whose
// own frame is app, is on a screen of pw x ph points, held upright, that is
// turned by q. label is what the app's tree calls it, against an app that
// came to the front in between. The place is unsure when the app has no
// card or several, or views of its shape at different places, or none: an
// app that only runs upright is drawn on its side in a window on a landscape
// iPad with iPadOS 27.0.
func cardPlace(sb *wdaNode, bundle, label string, app wdaRect, pw, ph float64, q quarter) wdaPlace {
	unsure := wdaPlace{state: windowUnsure}
	// The window that holds the cards has the panel's frame, also when the
	// root has the interface's. With another, whose are the cards' frames?
	for i := range sb.Children {
		if w := &sb.Children[i]; w.Rect.Width > w.Rect.Height && len(windowCards(w)) > 0 {
			return unsure
		}
	}
	var card *wdaNode
	var others []wdaRect
	for _, c := range windowCards(sb) {
		turnTree(c, pw, ph, q)
		if !strings.HasPrefix(strOr(c.Identifier), wdaCardPrefix+bundle+":") {
			others = append(others, c.Rect)
			continue
		}
		if card != nil {
			return unsure
		}
		card = c
	}
	if card == nil {
		return unsure
	}
	if a, b := strings.TrimSpace(strOr(card.Label)), strings.TrimSpace(label); a != "" && b != "" && a != b {
		return unsure
	}
	var win wdaRect
	found, agree, top := false, true, false
	eachNode(card, func(n *wdaNode) bool {
		if id := strOr(n.Identifier); strings.HasPrefix(id, wdaControlsPrefix) || id == wdaResizeGrabber {
			top = true
		}
		w, ok := shownIn(app, n.Rect)
		switch {
		case !ok || !liesInCard(n.Rect, card.Rect):
			// A view larger than the card is no picture of the app:
			// Settings' card of 421x627 points held one of 813x1215.
		case !found:
			win, found = w, true
		case math.Abs(w.X-win.X) > wdaCardSlack || math.Abs(w.Y-win.Y) > wdaCardSlack || math.Abs(w.Width-win.Width) > wdaCardSlack:
			agree = false
		}
		return true
	})
	if !found || !agree {
		return unsure
	}
	p := wdaPlace{state: windowPlaced, win: win}
	if !top {
		p.over = others
	}
	return p
}

// liesInCard reports whether a lies in b, give or take wdaCardSlack.
func liesInCard(a, b wdaRect) bool {
	return a.X >= b.X-wdaCardSlack && a.Y >= b.Y-wdaCardSlack &&
		a.X+a.Width <= b.X+b.Width+wdaCardSlack && a.Y+a.Height <= b.Y+b.Height+wdaCardSlack
}

// shownIn is where an app of app's size is when it is drawn in view: in its
// middle, scaled alike both ways. ok is false when view has another shape.
func shownIn(app, view wdaRect) (wdaRect, bool) {
	k := view.Height / app.Height
	if app.Width > app.Height {
		k = view.Width / app.Width
	}
	if k < 0.5 || math.Abs(view.Width-k*app.Width) > wdaCardSlack || math.Abs(view.Height-k*app.Height) > wdaCardSlack {
		return wdaRect{}, false
	}
	w, h := k*app.Width, k*app.Height
	return wdaRect{X: view.X + (view.Width-w)/2, Y: view.Y + (view.Height-h)/2, Width: w, Height: h}, true
}

// moveTree moves the tree of an app into the screen's points, by where p
// says the app is. The root then has the screen's frame. An unsure tree
// keeps the app's points, and loses the frames of the windows that are the
// screen's, which cannot be told against them.
func (d *WDADevice) moveTree(root *wdaNode, p wdaPlace, q quarter) {
	pw, ph := d.panelPoints()
	app := root.Rect
	for i := range root.Children {
		n := &root.Children[i]
		switch {
		case n.Type != "Window" || n.onScreen || n.Rect.Width <= 0 || sizedAs(n.Rect, app.Width, app.Height):
		case sizedAs(n.Rect, pw, ph) || sizedAs(n.Rect, ph, pw):
			n.onScreen = true
			if q.swaps() && n.Rect.Width < n.Rect.Height {
				turnTree(n, pw, ph, q) // the panel's
			}
		case bool(n.Visible):
			// A window of a size not seen yet: its frames may be either's.
			p = wdaPlace{state: windowUnsure}
		}
	}
	if p.state == windowUnsure {
		p.win = wdaRect{Width: app.Width, Height: app.Height}
	}
	k := p.win.Width / app.Width
	for i := range root.Children {
		c := &root.Children[i]
		eachNode(c, func(n *wdaNode) bool {
			switch {
			case !c.onScreen:
				n.Rect = wdaRect{X: p.win.X + k*(n.Rect.X-app.X), Y: p.win.Y + k*(n.Rect.Y-app.Y), Width: k * n.Rect.Width, Height: k * n.Rect.Height}
			case p.state == windowUnsure:
				n.Rect = wdaRect{}
			}
			return true
		})
	}
	w, h := d.size()
	root.Rect = wdaRect{Width: float64(w) / d.scale, Height: float64(h) / d.scale}
	root.place = &p
}

// placeByLabels is root, a tree placeTree is unsure of, moved to where the
// labels in the picture show the app, or nil when they do not tell. root,
// which other reads may share, stays as it is.
func (d *WDADevice) placeByLabels(root *wdaNode, lines []ocrLine) *wdaNode {
	w, h := d.size()
	win := root.place.win
	els := []raxElement{{Object: &axpObject{PID: 1, IsApp: true}, Frame: axpRect{W: win.Width, H: win.Height}, HasFrame: true}}
	// A button and the text in it have one label: the text, whose frame
	// says more, stands for both.
	var walk func(n *wdaNode) map[string]bool
	walk = func(n *wdaNode) map[string]bool {
		below := map[string]bool{}
		for i := range n.Children {
			for l := range walk(&n.Children[i]) {
				below[l] = true
			}
		}
		e := raxFromWDA(n)
		if l := norm(e.Label); l != "" && !below[l] && e.Visible && e.HasFrame {
			e.Object, e.IsElement = &axpObject{PID: 1}, true
			els = append(els, e)
			below[l] = true
		}
		return below
	}
	for i := range root.Children {
		walk(&root.Children[i])
	}
	_, at, state := placeWindow(els, screenInfo{Width: w, Height: h, Scale: d.scale}, lines)
	if state != windowPlaced {
		// Also when a few labels fit the app enlarged to the screen's
		// width: iPadOS enlarges one to the height, in the middle, which
		// differs little near the top and by whole rows further down.
		return nil
	}
	p := wdaPlace{state: windowPlaced, win: wdaRect{X: at.X, Y: at.Y, Width: win.Width, Height: win.Height}}
	out := cloneTree(root)
	out.Rect, out.place = win, nil
	d.moveTree(out, p, 0)
	if out.place.state != windowPlaced {
		return nil
	}
	return out
}

func cloneTree(n *wdaNode) *wdaNode {
	c := *n
	c.Children = make([]wdaNode, len(n.Children))
	for i := range n.Children {
		c.Children[i] = *cloneTree(&n.Children[i])
	}
	return &c
}

// unplaced takes the places of elements off a read of a tree that nothing
// placed, and gives those whose text OCR found the place of that text.
func unplaced(els []screen.Element, lines []ocrLine, w, h int) {
	for i := range els {
		els[i].Bounds = screen.Rect{}
	}
	placeByOCR(els, nil, lines, w, h)
}

// windowIn is the app's part of a w x h screen, in pixels: where p says, or
// all of it.
func (p *wdaPlace) windowIn(scale float64, w, h int) screen.Rect {
	if p == nil {
		return screen.Rect{W: w, H: h}
	}
	return p.win.pixels(scale)
}

func (r wdaRect) pixels(scale float64) screen.Rect {
	x, y := int(math.Round(r.X*scale)), int(math.Round(r.Y*scale))
	return screen.Rect{X: x, Y: y, W: int(math.Round((r.X+r.Width)*scale)) - x, H: int(math.Round((r.Y+r.Height)*scale)) - y}
}

// covered reports whether another window may lie over a point of the
// screen, in pixels: a tap there would be the other app's.
func (p *wdaPlace) covered(at screen.Point, scale float64) bool {
	return p != nil && slices.ContainsFunc(p.over, func(o wdaRect) bool { return o.pixels(scale).Contains(at) })
}
