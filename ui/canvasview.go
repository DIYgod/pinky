package ui

import (
	"fmt"
	"math"
	"runtime"
	"time"

	mg "github.com/egoist/mygo/ui"

	"github.com/DIYgod/pinky/cmd/pinky/locales"
	"github.com/DIYgod/pinky/internal/gateway"
)

// The page of a canvas (canvas.go): the stage with the phones, the zoom
// tools at its right, the keys of the selected phone at its bottom, and
// Needs you and Tasks beside it, which fold away.
//
// A phone's screen is the phone's: every press, scroll, pinch and key on it
// goes there, through the same mirror and mirrorInput as on the phone's
// page, and the first press on a phone already does what it does there. So
// the phone is moved by its name or its bezel, and resized by the handle at
// its corner. The canvas takes what happens beside the phones, and Cmd
// (Ctrl) with the wheel anywhere.
//
// Phones are laid out at the size they show, not drawn through a scaling
// transform: the mirror then picks the picture's resolution for that size
// (mirrorLevel), and maps the pointer from it, as on every other surface.

// The parts of the stage: the bezel at 100% and its least; the gap beside a
// new phone; the height of a phone's name and the gap under it, which do
// not zoom; the handle that resizes; the margin around the tools and the
// keys that float over the stage; and the tools' width.
const (
	canvasBezel     = 9
	canvasBezelMin  = 3
	canvasGap       = 56
	canvasNameH     = 24
	canvasNameGap   = 6
	canvasNameMin   = 96
	canvasHandle    = 18
	canvasMargin    = sp3
	canvasTool      = 32
	canvasToolsW    = canvasTool + 2*sp1 + 2
	canvasDot       = 24 // between the background's dots at 100%
	canvasDotMin    = 18 // and the least they come together as it zooms out
	canvasStateText = 150
	canvasHiddenW   = 200 // the least screen with room for a hidden one's words and button
	canvasHiddenH   = 280
)

// canvasStageInsets are what fitting and arranging keep free.
var canvasStageInsets = canvasInsets{
	left: sp6, top: canvasNameH + canvasNameGap + sp4,
	right: canvasToolsW + 2*canvasMargin, bottom: dockHeight + 2*canvasMargin,
}

// canvasPage shows the open canvas.
func (a *app) canvasPage(c *mg.Context) {
	cv := a.canvas(a.cv.id)
	if cv == nil {
		// Deleted: the phones, as the next build shows by themselves.
		a.selectPhone("")
		a.phonesPage(c)
		return
	}
	a.cv.now, a.cv.next = a.cv.next, canvasAsk{}
	a.canvasSelection(cv)
	a.canvasHeader(c, cv)
	mg.Row(c).Grow(1).MinHeight(0).AlignItems(mg.Stretch).Children(func() {
		a.canvasStage(c, cv)
		if !a.settings.CanvasPanelHidden {
			a.rightPanel(c)
		}
	})
}

// canvasSelection keeps the selected phone one of the canvas's, and puts
// the one just selected on top.
func (a *app) canvasSelection(cv *Canvas) {
	if a.device(a.sel) == nil || cv.item(a.sel) == nil {
		for i := len(cv.Items) - 1; i >= 0; i-- {
			if a.device(cv.Items[i].Device) != nil {
				a.sel = cv.Items[i].Device
				break
			}
		}
	}
	if it := cv.item(a.cv.now.raise); it != nil && cv.Items[len(cv.Items)-1].Device != it.Device {
		top := *it
		n := 0
		for _, x := range cv.Items {
			if x.Device != top.Device {
				cv.Items[n] = x
				n++
			}
		}
		cv.Items[n] = top
		a.canvasMoved()
	}
}

// canvasHeader is the page's header: the canvas's name, how many phones it
// has, the menu that adds one, and the button that folds away Needs you and
// Tasks.
func (a *app) canvasHeader(c *mg.Context, cv *Canvas) {
	p := pal(c)
	pageHeader(c, func() {
		mg.Row(c).Grow(1).MinWidth(0).AlignItems(mg.Baseline).Gap(10).Children(func() {
			pageTitle(c, cv.Name).SingleLine().MinWidth(0)
			mg.Text(c, locales.CanvasPhones(a.canvasPhones(cv))).FontSize(fsSmall).TextColor(p.ink2).NoWrap().Shrink(0)
		})
		a.canvasAddButton(c, cv, "header", btnOpt{icon: icPlus, small: true})
		hidden := a.settings.CanvasPanelHidden
		label, ic := locales.CanvasPanelHide(), icPanelHide
		if hidden {
			label, ic = locales.CanvasPanelShow(), icPanelShow
		}
		b := canvasButton(c, "canvas-panel", ic, label)
		if hidden && len(a.needs) > 0 {
			// The panel they fold away has something for them.
			b.DrawOver(func(pt *mg.Painter, r mg.Rect) {
				pt.Fill(mg.Rect{X: r.X + r.W - 9, Y: r.Y + 3, W: 7, H: 7}, p.amberDot, 3.5)
			})
		}
		if b.Clicked() {
			a.settings.CanvasPanelHidden = !hidden
			a.canvasesChanged()
			if a.main != nil {
				a.main.Update(a.syncPanel) // approvals go to the floating panel, or back
			}
		}
	})
}

// canvasButton is an icon button of the canvas's header, tools and keys,
// with label as its tooltip.
func canvasButton(c *mg.Context, key string, ic *mg.SVG, label string) mg.Element {
	p := pal(c)
	b := mg.ButtonBase(c.Key(key)).Size(canvasTool, canvasTool-4).Radius(rControl).Center().Shrink(0).Label(label).Tooltip(label)
	col := p.ink2
	if b.Hovered() {
		b.Background(p.bg3)
		col = p.ink
	}
	return b.TextColor(col).Children(func() { mg.Icon(c, ic).FontSize(iconBody) })
}

// canvasAddButton is Add to canvas with its menu: the phones that are not
// on the canvas, and Add phone, which connects a new one. where tells the
// header's from the empty canvas's.
func (a *app) canvasAddButton(c *mg.Context, cv *Canvas, where string, o btnOpt) {
	p := pal(c)
	open := a.cv.add == where
	b := button(c.Key("canvas-add-"+where), locales.CanvasAdd(), o)
	if b.Clicked() {
		open = !open
	}
	add := ""
	mg.PopoverBase(c, b, &open, func(panel mg.Element) {
		menuPanel(c, panel).Width(260).Margin(sp2, 0, 0, 0)
		var rest []gateway.DeviceView
		for _, d := range a.devices {
			if cv.item(d.Info.ID) == nil {
				rest = append(rest, d)
			}
		}
		if len(rest) > 0 {
			mg.Scroll(c).MaxHeight(280).Children(func() {
				for _, d := range rest {
					row := ringInside(c, menuItemBase(c.Key("add-"+d.Info.ID), d.Info.Name))
					if row.Clicked() {
						add, open = d.Info.ID, false
					}
					row.Children(func() {
						statusDot(c, d)
						mg.Text(c, d.Info.Name).FontSize(fsBody).Grow(1).MinWidth(0).SingleLine()
					})
				}
			})
		} else if len(a.devices) > 0 {
			mg.Text(c, locales.CanvasAllAdded()).FontSize(fsSmall).LineHeight(1.4).TextColor(p.ink2).Padding(sp2, 10)
		}
		mg.Box(c).Height(1).Background(p.line).Margin(6, 4)
		if menuItem(c, icPlus, locales.SidebarAddPhone(), mg.Color{}).Clicked() {
			open = false
			a.page = pageAddPhone
			a.add.reset(a)
		}
	})
	switch {
	case open:
		a.cv.add = where
	case a.cv.add == where:
		a.cv.add = ""
	}
	if add != "" {
		a.addToCanvas(cv.ID, add, nil)
	}
}

// canvasStage is the canvas itself, with the phones, the tools and the keys
// of the selected phone.
func (a *app) canvasStage(c *mg.Context, cv *Canvas) {
	p := pal(c)
	w, h := c.Size()
	w -= sidebarWidth
	if !a.settings.CanvasPanelHidden {
		w -= rightPanelWidth
	}
	v := canvasView{zoom: cv.Zoom, cx: cv.CenterX, cy: cv.CenterY, w: max(w, 1), h: max(h-headerHeight, 1)}
	if a.learnShapes(cv) {
		a.arrange(cv, v)
	}
	held := a.canvasHeld(cv)
	keep := func(next canvasView) {
		if next != v && (!held || v.zoom <= 0) {
			v = next
			cv.Zoom, cv.CenterX, cv.CenterY = v.zoom, v.cx, v.cy
			a.canvasMoved()
		}
	}
	if a.cv.fit && !held || v.zoom <= 0 {
		a.cv.fit = false
		keep(v.fitted(a.canvasBoxes(cv), canvasStageInsets))
	}

	stage := mg.Box(c.Key("stage")).Grow(1).MinWidth(0).Clip().Label(cv.Name)
	if p.dark {
		stage.Background(p.bg)
	} else {
		stage.Background(p.bg2)
	}
	id := cv.ID
	stage.HandleInput(func(ev mg.InputEvent) bool {
		// Between builds: the canvas as it is now, not as this build had it.
		cv := a.canvas(id)
		if cv == nil || (ev.Kind != mg.InputScroll && ev.Kind != mg.InputZoom) {
			return false
		}
		if a.canvasHeld(cv) {
			// Still the canvas's gesture: the rest of it must not become a
			// swipe on the phone either (canvasLatch).
			a.cv.movedAt = time.Now()
			return true
		}
		now := canvasView{zoom: cv.Zoom, cx: cv.CenterX, cy: cv.CenterY, w: v.w, h: v.h}
		switch {
		case ev.Kind == mg.InputZoom:
			now = now.zoomed(ev.Scale, ev.X, ev.Y)
		case ev.Mods&(mg.Cmd|mg.Ctrl) != 0:
			now = now.zoomed(wheelZoom(ev, runtime.GOOS), ev.X, ev.Y)
		default:
			dx, dy := ev.DX, ev.DY
			if ev.Mods&mg.Shift != 0 && dx == 0 {
				dx, dy = dy, 0 // Shift turns the wheel sideways
			}
			now.cx, now.cy = now.cx+dx/now.zoom, now.cy+dy/now.zoom
		}
		cv.Zoom, cv.CenterX, cv.CenterY = now.zoom, now.cx, now.cy
		a.cv.movedAt = time.Now()
		a.canvasMoved()
		return true
	})
	if dx, dy, ok := stage.Dragged(); ok {
		stage.Cursor(mg.CursorGrabbing)
		if dx != 0 || dy != 0 {
			next := v
			next.cx, next.cy = v.cx-dx/v.zoom, v.cy-dy/v.zoom
			keep(next)
		}
	}
	a.canvasShortcuts(c, cv, &v, keep)
	if _, over := mg.DragOver[canvasDrag](stage); over {
		stage.DrawOver(func(pt *mg.Painter, r mg.Rect) { pt.Stroke(r, p.accent, 0, 2) })
	}
	drop, dropped := mg.Drop[canvasDrag](stage)
	if dropped {
		sx, sy, _ := stage.PointerPosition()
		x, y := v.toCanvas(sx, sy)
		a.addToCanvas(cv.ID, drop.device, &[2]float32{x, y})
	}
	if it := cv.item(a.cv.now.show); it != nil {
		if d := a.device(it.Device); d != nil {
			keep(v.revealed(a.canvasBox(*it, *d), canvasStageInsets))
		}
	}

	stage.Draw(func(pt *mg.Painter, r mg.Rect) { drawCanvasDots(pt, r, v, p) })
	stage.Children(func() {
		// The keys act on what this build shows of the selected phone.
		var selected *mirror
		for i := range cv.Items {
			d := a.device(cv.Items[i].Device)
			if d == nil {
				continue // not listed for now: it keeps its place
			}
			m := a.canvasPhone(c, cv, i, *d, v)
			if d.Info.ID == a.sel {
				selected = m
			}
		}
		if a.canvasPhones(cv) == 0 {
			a.canvasEmpty(c, cv)
			return
		}
		a.canvasTools(c, cv, v, keep)
		if d := a.device(a.sel); d != nil && cv.item(a.sel) != nil {
			a.canvasKeys(c, cv, *d, selected)
		}
	})
}

// canvasHeld reports whether the person's finger is down on a phone of the
// canvas. The canvas then neither moves nor zooms: the phone would move under
// the finger, and a tap turn into a swipe.
func (a *app) canvasHeld(cv *Canvas) bool {
	for _, it := range cv.Items {
		if m := a.mirrors[it.Device]; m != nil && (m.down || m.pinch != nil && m.pinch.drag) {
			return true
		}
	}
	return false
}

// wheelZoom is what a wheel's or a touchpad's scroll with Cmd held zooms by:
// up the wheel is larger.
func wheelZoom(ev mg.InputEvent, goos string) float32 {
	if ev.Precise {
		return float32(math.Exp(-float64(ev.DY) * 0.01))
	}
	return float32(math.Pow(1.15, -wheelNotches(ev.DY, goos)))
}

// canvasShortcuts are the zoom's keys, as browsers and drawing apps have
// them.
func (a *app) canvasShortcuts(c *mg.Context, cv *Canvas, v *canvasView, keep func(canvasView)) {
	switch {
	case c.Shortcut(mg.Cmd, mg.KeyEqual), c.Shortcut(mg.Cmd|mg.Shift, mg.KeyEqual):
		keep(v.zoomed(canvasZoomStep, v.w/2, v.h/2))
	case c.Shortcut(mg.Cmd, mg.KeyMinus):
		keep(v.zoomed(1/float32(canvasZoomStep), v.w/2, v.h/2))
	case c.Shortcut(mg.Cmd, mg.Key0):
		keep(v.zoomed(1/v.zoom, v.w/2, v.h/2))
	case c.Shortcut(mg.Cmd, mg.Key9):
		keep(v.fitted(a.canvasBoxes(cv), canvasStageInsets))
	}
}

// canvasInput takes the person's input on a phone's screen on the canvas
// before the phone does, and reports whether it is the canvas's: the wheel
// with Cmd (Ctrl) zooms, and a scroll or a pinch that began beside the phone
// goes on moving the canvas as the phone comes under the pointer. A press
// selects the phone and goes on to it.
func (a *app) canvasInput(device string, ev mg.InputEvent) bool {
	switch ev.Kind {
	case mg.InputPointerDown:
		if a.sel != device {
			a.selectOnCanvas(device)
		}
		a.cv.next.raise = device
	case mg.InputScroll:
		return ev.Mods&(mg.Cmd|mg.Ctrl) != 0 || time.Since(a.cv.movedAt) < canvasLatch
	case mg.InputZoom:
		return time.Since(a.cv.movedAt) < canvasLatch
	}
	return false
}

// drawCanvasDots draws the canvas's background, a grid of dots that moves
// and zooms with it.
func drawCanvasDots(pt *mg.Painter, r mg.Rect, v canvasView, p *palette) {
	step := canvasDot * v.zoom
	if step <= 0 {
		return
	}
	for step < canvasDotMin {
		step *= 2
	}
	ox, oy := v.toStage(0, 0)
	// The first dot inside: the stage does not clip what it draws itself.
	start := func(o float32) float32 {
		first := float32(math.Mod(float64(o), float64(step)))
		if first < 0 {
			first += step
		}
		return first
	}
	for y := start(oy); y < r.H; y += step {
		for x := start(ox); x < r.W; x += step {
			pt.Fill(mg.Rect{X: r.X + x - 0.75, Y: r.Y + y - 0.75, W: 1.5, H: 1.5}, p.line2, 0.75)
		}
	}
}

// canvasPhone shows the canvas's phone at index i of its items: its name,
// which moves it, its screen in its bezel, and, while it is selected, the
// handle that resizes it. It returns the mirror it shows, nil while the
// phone has no live screen or the person has it hidden (screenHidden).
func (a *app) canvasPhone(c *mg.Context, cv *Canvas, i int, d gateway.DeviceView, v canvasView) *mirror {
	p := pal(c)
	it := &cv.Items[i]
	id := d.Info.ID
	live := a.windowLive(d)
	t := a.taskOf(id)
	var m *mirror
	hidden := false
	shown := t
	aspect := canvasAspect(*it, d)
	if live && a.canvasWatched(id, v.shows(a.canvasBox(*it, d))) {
		// As on the phone's page: an iPhone nobody uses shows its last
		// picture, and an agent working in the background its display.
		bg := false
		a.pageOpened(id)
		if a.pageStill(d, t) {
			m = a.stillFor(id)
		} else {
			m, bg = a.screenFor(d, t, onCanvas)
		}
		hidden = m == nil
		if bg && !hidden && !m.agent {
			shown = nil
		}
		if !hidden {
			aspect = m.aspect(d)
		}
	}
	_, inControl := a.controlFor(d, t)

	key := "canvas-" + cv.ID + "-" + id
	fig := mg.Box(c.Key(key + "-phone")).Absolute().Cursor(mg.CursorMove)
	name := mg.ButtonBase(c.Key(key + "-name")).Absolute().Cursor(mg.CursorMove).Label(locales.CanvasMovePhone(d.Info.Name))
	for _, e := range []mg.Element{fig, name} {
		if dx, dy, ok := e.Dragged(); ok {
			if a.sel != id {
				a.selectOnCanvas(id)
			}
			a.cv.next.raise = id
			if dx != 0 || dy != 0 {
				it.X, it.Y = it.X+dx/v.zoom, it.Y+dy/v.zoom
				a.cv.guessed = nil // the person's layout now
				a.canvasMoved()
			}
		}
	}
	// A press on the screen is the phone's (canvasInput); one on the bezel,
	// or on a phone with no screen now, only selects.
	if name.Clicked() || fig.Clicked() {
		a.selectOnCanvas(id)
	}
	on := a.sel == id
	sw, sh := screenSize(it.Long, aspect)
	sw, sh = sw*v.zoom, sh*v.zoom
	bezel := max(canvasBezelMin, canvasBezel*v.zoom)
	var handle mg.Element
	if on {
		label := locales.CanvasResizePhone(d.Info.Name)
		handle = mg.Box(c.Key(key+"-size")).Absolute().Size(canvasHandle, canvasHandle).Cursor(mg.CursorResizeNWSE).Label(label)
		if dx, dy, ok := handle.Dragged(); ok && (dx != 0 || dy != 0) {
			long := resizedLong(it.Long, sw, sh, dx, dy)
			// The top left corner stays where it is.
			nw, nh := screenSize(long, aspect)
			it.X, it.Y = it.X+(nw-sw/v.zoom)/2, it.Y+(nh-sh/v.zoom)/2
			it.Long = long
			sw, sh = nw*v.zoom, nh*v.zoom
			a.canvasMoved()
		}
	}

	cx, cy := v.toStage(it.X, it.Y)
	pw, ph := sw+2*bezel, sh+2*bezel
	x, y := cx-pw/2, cy-ph/2
	outer, inner := bezelRadius(bezelOf(d), sw, sh, bezel)
	fig.Left(x).Top(y).Size(pw, ph).Radius(outer).Padding(bezel).Background(p.phone).
		Shadow(0, 2, 6, 0, p.shadowLo).Shadow(0, 14, 34, 0, p.shadowHi)
	switch {
	case on:
		fig.Shadow(0, 0, 0, 2.5, p.accent)
	case inControl:
		fig.Shadow(0, 0, 0, 2, p.ink2)
	case d.Status == gateway.DeviceNeedsYou || d.Status == gateway.DeviceNeedsSetup:
		fig.Shadow(0, 0, 0, 2.5, p.amberEdge)
	default:
		fig.Shadow(0, 0, 0, 1, p.rim)
	}
	menu := func(m *mg.Menu) {
		if m.Item(locales.CanvasOpenPage()).ID("page").Chosen() {
			a.selectPhone(id)
		}
		if m.Item(locales.CanvasRemove()).ID("remove").Chosen() {
			a.post(func() { a.removeFromCanvas(cv.ID, id) }) // not while the canvas is drawn
		}
		m.Separator()
		a.phoneMenu(m, d)
	}
	fig.ContextMenu(menu).Label(locales.PhoneScreenLabel(d.Info.Name)).Children(func() {
		switch {
		case m != nil:
			// Known before it is drawn: the words on it must fit at once.
			m.boxes[onCanvas] = [2]float32{sw, sh}
			a.mirrorView(c, m, d, shown, inner, onCanvas)
		case hidden:
			where := onCanvas
			if sw < canvasHiddenW || sh < canvasHiddenH {
				where = onTile // short, without Show once
			}
			a.hiddenScreen(c, d, t, inner, where)
		case live:
			// Out of the stage for a while: only its place.
			mg.Box(c).Fill().Radius(inner).Background(hex("#000000"))
		default:
			a.canvasNotLive(c, d, sw, inner)
		}
	})

	nw := max(pw, canvasNameMin)
	bg, ink := mg.Transparent, p.ink2
	switch {
	case on:
		bg, ink = p.accentBtn, p.white
	case name.Hovered():
		bg, ink = p.bg3, p.ink
	}
	name.Left(cx-nw/2).Top(y-canvasNameH-canvasNameGap).Size(nw, canvasNameH).Center().ContextMenu(menu).Children(func() {
		mg.Row(c).MaxWidth(nw).Height(canvasNameH).Padding(0, 9).Radius(canvasNameH / 2).Gap(6).AlignItems(mg.Center).Background(bg).Children(func() {
			statusDot(c, d)
			mg.Text(c, d.Info.Name).FontSize(fsCaption).FontWeight(fwSemibold).TextColor(ink).SingleLine().MinWidth(0)
		})
	})
	if a.cv.now.focus == id && m == nil {
		// Nothing of it takes keys, and the phone selected before must not.
		name.Focus()
	}
	if on {
		// Over the keys and the tools, which the corner may be under.
		handle.ZIndex(1).Left(x + pw - 5).Top(y + ph - 5).Draw(func(pt *mg.Painter, r mg.Rect) {
			k := mg.Rect{X: r.X + 2, Y: r.Y + 2, W: 11, H: 11}
			pt.Fill(k, p.white, 5.5)
			pt.Stroke(k, p.accent, 5.5, 2)
		})
	}
	return m
}

// canvasWatched reports whether a phone on the canvas shows its screen:
// while it is on the stage, and for canvasAway after it left, so that
// panning past it does not open and close its stream. The sweep then lets
// the stream go, and an iPhone may sleep.
func (a *app) canvasWatched(id string, shows bool) bool {
	now := time.Now()
	if a.cv.seen == nil {
		a.cv.seen = map[string]time.Time{}
	}
	if shows {
		a.cv.seen[id] = now
		return true
	}
	left := canvasAway - now.Sub(a.cv.seen[id])
	if left <= 0 {
		return false
	}
	if !a.cv.awayDue {
		a.cv.awayDue = true
		time.AfterFunc(left, func() { a.post(func() { a.cv.awayDue = false }) })
	}
	return true
}

// canvasNotLive stands for the screen of a phone that has none now, w wide:
// why, and the way to its page, which has the steps, where they fit.
func (a *app) canvasNotLive(c *mg.Context, d gateway.DeviceView, w, radius float32) {
	p := pal(c)
	ic, title, connecting := a.noScreen(d)
	mg.Column(c).Fill().Radius(radius).Clip().Background(p.bg2).Center().Gap(sp3).Padding(sp3).Role(mg.RoleStatus).Label(title).Children(func() {
		if connecting {
			spinner(c)
		} else {
			mg.Icon(c, ic).FontSize(iconHero).TextColor(p.ink3)
		}
		if w < canvasStateText {
			return
		}
		mg.Text(c, title).FontSize(fsSmall).FontWeight(fwSemibold).TextAlign(mg.Center).LineHeight(1.4)
		if button(c, locales.CanvasOpenPage(), btnOpt{small: true, shrink: true}).Clicked() {
			a.selectPhone(d.Info.ID)
		}
	})
}

// canvasEmpty is a canvas without phones: what it is for, and how to add
// one.
func (a *app) canvasEmpty(c *mg.Context, cv *Canvas) {
	p := pal(c)
	mg.Column(c).Attach(mg.AnchorCenter, mg.AnchorCenter).Width(340).AlignItems(mg.Center).Gap(sp2).Children(func() {
		mg.Icon(c, icCanvas).FontSize(iconHero).TextColor(p.ink3)
		stateTitle(c, locales.CanvasEmptyTitle())
		stateDetail(c, locales.CanvasEmptyDetail()).Margin(0, 0, sp2, 0)
		a.canvasAddButton(c, cv, "empty", btnOpt{kind: btnPrimary, icon: icPlus})
	})
}

// floats is a card that floats over the stage, as the dock under a phone.
// A press beside its buttons stays its own: it does not pan the canvas.
func floats(c *mg.Context, e mg.Element) mg.Element {
	p := pal(c)
	e.Pressed()
	return shadow(c, e.Padding(sp1).Gap(2).AlignItems(mg.Center).Radius(rCard).Background(p.card).Border(1, p.line))
}

// canvasTools are the zoom and Arrange, at the right of the stage.
func (a *app) canvasTools(c *mg.Context, cv *Canvas, v canvasView, keep func(canvasView)) {
	p := pal(c)
	floats(c, mg.Column(c.Key("canvas-tools"))).Attach(mg.AnchorRight, mg.AnchorRight).Right(canvasMargin).Children(func() {
		if canvasButton(c, "zoom-in", icZoomIn, locales.CanvasZoomIn()).Clicked() {
			keep(v.zoomed(canvasZoomStep, v.w/2, v.h/2))
		}
		actual := mg.ButtonBase(c.Key("zoom-actual")).Size(canvasTool, canvasTool-8).Radius(rSmall).Center().
			Label(locales.CanvasActualSize()).Tooltip(locales.CanvasActualSize())
		if actual.Hovered() {
			actual.Background(p.bg3)
		}
		actual.Children(func() {
			mg.Text(c, fmt.Sprintf("%.0f%%", v.zoom*100)).FontSize(11).FontWeight(fwMedium).TextColor(p.ink2).NoWrap()
		})
		if actual.Clicked() {
			keep(v.zoomed(1/v.zoom, v.w/2, v.h/2))
		}
		if canvasButton(c, "zoom-out", icZoomOut, locales.CanvasZoomOut()).Clicked() {
			keep(v.zoomed(1/float32(canvasZoomStep), v.w/2, v.h/2))
		}
		mg.Box(c).Size(18, 1).Background(p.line2).Margin(sp1, 0)
		if canvasButton(c, "zoom-fit", icExpand, locales.CanvasFit()).Clicked() {
			keep(v.fitted(a.canvasBoxes(cv), canvasStageInsets))
		}
		if canvasButton(c, "arrange", icArrange, locales.CanvasArrange()).Clicked() {
			a.arrange(cv, v)
			keep(v.fitted(a.canvasBoxes(cv), canvasStageInsets))
		}
	})
}

// arrange puts the canvas's phones in rows, in the order Pinky lists them.
func (a *app) arrange(cv *Canvas, v canvasView) {
	var items []*CanvasItem
	var boxes []canvasBox
	for _, d := range a.devices {
		if it := cv.item(d.Info.ID); it != nil {
			items = append(items, it)
			boxes = append(boxes, a.canvasBox(*it, d))
			a.guess(*it, true)
		}
	}
	in := canvasStageInsets
	arrangeCanvas(boxes, v.w-in.left-in.right, v.h-in.top-in.bottom, sp6, canvasNameH+canvasNameGap+sp4)
	for i, b := range boxes {
		items[i].X, items[i].Y = b.x, b.y
	}
	a.canvasMoved()
}

// canvasKeys are the selected phone's keys, at the bottom of the stage: as
// under the mirror on its page, with Hand back while the person holds the
// phone, the switch between an agent's display and the phone's screen, the
// way to its page, and Remove from canvas. m is the mirror it shows, nil
// while it is not live or its screen is hidden.
func (a *app) canvasKeys(c *mg.Context, cv *Canvas, d gateway.DeviceView, m *mirror) {
	id := d.Info.ID
	t := a.taskOf(id)
	hidden := m == nil && a.windowLive(d) && a.screenHidden(d, t, onCanvas)
	bar := floats(c, mg.Row(c.Key("canvas-keys-"+id))).Attach(mg.AnchorBottom, mg.AnchorBottom).Bottom(canvasMargin).
		Height(dockHeight).Label(d.Info.Name)
	bar.Children(func() {
		if m != nil || hidden {
			watching := m != nil && m.agent
			if a.backgroundTask(d, t) && (watching || a.phoneChosen(id, t)) {
				label := locales.PhonePhoneScreen()
				if !watching {
					label = locales.PhoneAgentScreen(agentOrTheAgent(t))
				}
				if canvasButton(c, "canvas-screen", icLayer, label).Clicked() {
					a.choosePhone(id, t, watching, onCanvas)
				}
				dockSeparator(c)
			}
			off := ""
			if watching {
				off = locales.PhoneKeysAgentScreen(agentOrTheAgent(t))
			} else if hidden {
				off = locales.PhoneHiddenFirst()
			}
			a.phoneKeys(c, d, dockKey, off)
			if want, _ := a.controlFor(d, t); want != (controlText{}) {
				words := want.bold + want.rest
				mg.Box(c).Role(mg.RoleStatus).Label(words).Margin(0, 0, 0, sp1).Children(func() {
					if button(c.Key("canvas-hand-"+id), locales.PhoneHandBack(), btnOpt{kind: btnPrimary, small: true}).Tooltip(words).Clicked() {
						a.handBack(id)
					}
				})
			}
			dockSeparator(c)
			a.moreControls(c, d, m)
		}
		if canvasButton(c, "canvas-open", icAndroid, locales.CanvasOpenPage()).Clicked() {
			a.selectPhone(id)
		}
		if canvasButton(c, "canvas-remove", icX, locales.CanvasRemove()).Clicked() {
			a.removeFromCanvas(cv.ID, id)
		}
	})
}
