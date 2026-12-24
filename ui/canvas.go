package ui

import (
	"crypto/rand"
	"slices"
	"strings"
	"time"

	mg "github.com/egoist/mygo/ui"

	"github.com/DIYgod/pinky/cmd/pinky/locales"
	"github.com/DIYgod/pinky/internal/gateway"
)

// A canvas shows several phones at once, each live and each taking the
// person's input, laid out as they like: the sidebar lists the canvases
// above the phones. This file keeps the canvases, which the settings hold;
// canvasview.go shows one, and canvaslayout.go has its arithmetic.
//
// While a canvas is open, app.sel is the phone selected on it, so that
// Needs you, Tasks and Ask Pinky beside it are about that phone as they
// are on the phone's page.

// Canvas is one of the person's canvases.
type Canvas struct {
	ID    string
	Name  string
	Items []CanvasItem // in the order they are drawn: the last is on top
	// Zoom is how large the canvas shows, 0 to fit it in the window as it
	// opens, and CenterX and CenterY its point in the middle of the stage.
	Zoom             float32
	CenterX, CenterY float32
}

// CanvasItem is a phone on a canvas, by its device id: the middle of its
// screen and the screen's long side, in DIPs at 100%. A phone that turns
// keeps both. Aspect is its screen's last width over height, 0 until its
// first picture.
type CanvasItem struct {
	Device string
	X, Y   float32
	Long   float32
	Aspect float32 `json:",omitempty"`
}

// The long side of a phone's screen on a canvas at 100%: a new phone's, and
// its limits.
const (
	canvasLong    = 640
	canvasMinLong = 160
	canvasMaxLong = 1600
)

// canvasFar is how far from its origin a canvas loaded from the settings
// may reach, in DIPs at 100%.
const canvasFar = 1e6

// checkCanvases makes canvases read from the settings file, which somebody
// may have edited, safe to show: each has an id of its own and each phone
// once, and all numbers are within their limits.
func checkCanvases(canvases []Canvas) {
	far := func(v float32) float32 { return max(-canvasFar, min(v, canvasFar)) }
	ids := map[string]bool{}
	for i := range canvases {
		cv := &canvases[i]
		if cv.ID == "" || ids[cv.ID] {
			cv.ID = rand.Text()
		}
		ids[cv.ID] = true
		if cv.Zoom > 0 {
			cv.Zoom = clampZoom(cv.Zoom)
		} else {
			cv.Zoom = 0
		}
		cv.CenterX, cv.CenterY = far(cv.CenterX), far(cv.CenterY)
		phones := map[string]bool{}
		cv.Items = slices.DeleteFunc(cv.Items, func(it CanvasItem) bool {
			drop := it.Device == "" || phones[it.Device]
			phones[it.Device] = true
			return drop
		})
		for j := range cv.Items {
			it := &cv.Items[j]
			it.X, it.Y = far(it.X), far(it.Y)
			if it.Long <= 0 {
				it.Long = canvasLong
			}
			it.Long = max(canvasMinLong, min(it.Long, canvasMaxLong))
			if it.Aspect < 0.1 || it.Aspect > 10 {
				it.Aspect = 0 // its next picture tells
			}
		}
	}
}

// canvasSaveAfter is how long after the last move, resize or zoom a canvas
// is saved.
const canvasSaveAfter = 500 * time.Millisecond

// canvasLatch is how long after the canvas last scrolled or zoomed it keeps
// what the pointer scrolls: a phone that comes under the pointer meanwhile
// must not take the rest of the gesture as a finger on its screen.
const canvasLatch = 250 * time.Millisecond

// canvasAway is how long a phone moved out of the stage keeps its stream.
const canvasAway = 5 * time.Second

// canvasState is the open canvas's part of the client.
type canvasState struct {
	id  string // the canvas the page shows
	fit bool   // the next build fits the canvas in the stage
	// next is what the next build does with a phone just selected, now what
	// this one does: a selection may come between builds, from an input, or
	// while one is under way, from a button.
	next, now canvasAsk

	// guessed are the phones Pinky placed before it knew the shape of their
	// screens (learnShapes): true when Arrange did.
	guessed map[string]bool

	movedAt time.Time            // when the canvas last scrolled or zoomed (canvasLatch)
	seen    map[string]time.Time // when each phone was last on the stage (canvasAway)
	awayDue bool                 // a build is asked for once a phone may be let go

	unsaved bool // moves and zooms the settings have not reported yet
	saveSeq int

	add    string // where the menu that adds phones is open: "header", "empty" or ""
	rename canvasRename
	del    canvasDelete
}

// canvasAsk names a phone to put on top, to give the keyboard to, and to
// bring into view.
type canvasAsk struct{ raise, focus, show string }

// canvasRename and canvasDelete are the dialogs of a canvas's menu.
type canvasRename struct {
	open     bool
	id, name string
}

type canvasDelete struct {
	open     bool
	id, name string
}

// canvasDrag is a phone dragged from the sidebar to a canvas.
type canvasDrag struct{ device string }

// canvas returns the canvas with that id, nil when there is none. The
// pointer is good until canvases are added or deleted.
func (a *app) canvas(id string) *Canvas {
	for i := range a.settings.Canvases {
		if a.settings.Canvases[i].ID == id {
			return &a.settings.Canvases[i]
		}
	}
	return nil
}

// item returns the phone's place on the canvas, nil when it is not on it.
func (cv *Canvas) item(device string) *CanvasItem {
	for i := range cv.Items {
		if cv.Items[i].Device == device {
			return &cv.Items[i]
		}
	}
	return nil
}

// newCanvas adds an empty canvas and returns its id.
func (a *app) newCanvas() string {
	taken := func(name string) bool {
		return slices.ContainsFunc(a.settings.Canvases, func(cv Canvas) bool { return cv.Name == name })
	}
	name := locales.CanvasName()
	for n := 2; taken(name); n++ {
		name = locales.CanvasNameNumber(n)
	}
	cv := Canvas{ID: rand.Text(), Name: name}
	a.settings.Canvases = append(a.settings.Canvases, cv)
	a.canvasesChanged()
	return cv.ID
}

// openCanvas shows a canvas.
func (a *app) openCanvas(id string) {
	cv := a.canvas(id)
	if cv == nil {
		return
	}
	if a.page != pageCanvas || a.cv.id != id {
		a.cv.seen, a.cv.add, a.cv.guessed = nil, "", nil
		a.cv.next = canvasAsk{}
		a.cv.fit = cv.Zoom <= 0
	}
	a.page, a.cv.id = pageCanvas, id
}

// onOpenCanvas reports whether the page is a canvas with the phone on it.
func (a *app) onOpenCanvas(device string) bool {
	if a.page != pageCanvas {
		return false
	}
	cv := a.canvas(a.cv.id)
	return cv != nil && cv.item(device) != nil
}

// showPhone shows a phone where the person is: selected and in view on the
// open canvas when it is there, with Needs you beside it, else on its page.
func (a *app) showPhone(id string) {
	if a.page == pageCanvas && !a.settings.CanvasPanelHidden && (id == "" || a.onOpenCanvas(id)) {
		if id != "" {
			a.selectOnCanvas(id)
			a.cv.next.show = id
		}
		return
	}
	a.selectPhone(id)
}

// selectOnCanvas selects a phone on the open canvas: it goes on top and
// takes the keyboard, which must not stay with the phone selected before.
// That counts as using it (pageStill).
func (a *app) selectOnCanvas(id string) {
	a.sel = id
	if m := a.mirrors[id]; m != nil {
		m.usedAt, m.gaveUp = time.Now(), time.Time{}
	}
	a.cv.next.raise, a.cv.next.focus = id, id
}

// addToCanvas puts a phone on a canvas, in the middle at x, y when at is
// set, else beside the others, and shows the canvas. A phone already on it
// stays where it is, or moves to at.
func (a *app) addToCanvas(id, device string, at *[2]float32) {
	cv, d := a.canvas(id), a.device(device)
	if cv == nil || d == nil {
		return
	}
	a.openCanvas(id)
	switch it := cv.item(device); {
	case it == nil:
		it := CanvasItem{Device: device, Long: canvasLong, Aspect: a.pictureAspect(*d)}
		if at != nil {
			it.X, it.Y = at[0], at[1]
		} else {
			it.X, it.Y = placeOnCanvas(a.canvasBoxes(cv), a.canvasBox(it, *d).w, canvasGap)
			a.guess(it, false)
			a.cv.fit = true // the new one comes into view, with the others
		}
		cv.Items = append(cv.Items, it)
	case at != nil:
		it.X, it.Y = at[0], at[1]
	}
	a.selectOnCanvas(device)
	a.canvasesChanged()
}

// removeFromCanvas takes a phone off a canvas; it stays in Pinky.
func (a *app) removeFromCanvas(id, device string) {
	cv := a.canvas(id)
	if cv == nil {
		return
	}
	cv.Items = slices.DeleteFunc(cv.Items, func(it CanvasItem) bool { return it.Device == device })
	a.canvasesChanged()
}

// dropFromCanvases takes a phone the person removed from Pinky off every
// canvas. One that is only offline, or not listed for now, keeps its place.
func (a *app) dropFromCanvases(device string) {
	changed := false
	for i := range a.settings.Canvases {
		cv := &a.settings.Canvases[i]
		if cv.item(device) != nil {
			cv.Items = slices.DeleteFunc(cv.Items, func(it CanvasItem) bool { return it.Device == device })
			changed = true
		}
	}
	if changed {
		a.canvasesChanged()
	}
}

// deleteCanvas deletes a canvas and leaves its page.
func (a *app) deleteCanvas(id string) {
	a.settings.Canvases = slices.DeleteFunc(a.settings.Canvases, func(cv Canvas) bool { return cv.ID == id })
	if a.page == pageCanvas && a.cv.id == id {
		a.selectPhone("")
	}
	a.canvasesChanged()
}

// canvasesChanged reports the canvases to be saved, with the moves not
// saved yet.
func (a *app) canvasesChanged() {
	a.cv.unsaved = false
	a.changed()
}

// canvasMoved has the canvases saved a moment after the last move, resize
// or zoom.
func (a *app) canvasMoved() {
	a.cv.unsaved = true
	a.cv.saveSeq++
	seq := a.cv.saveSeq
	time.AfterFunc(canvasSaveAfter, func() {
		a.post(func() {
			if a.cv.saveSeq == seq {
				a.saveCanvases()
			}
		})
	})
}

// saveCanvases saves the moves that wait to be.
func (a *app) saveCanvases() {
	if a.cv.unsaved {
		a.canvasesChanged()
	}
}

// canvasMenu is Add to canvas in a phone's right-click menu: the canvases,
// and a new one.
func (a *app) canvasMenu(m *mg.Menu, device string) {
	m.Submenu(locales.CanvasAdd(), func(m *mg.Menu) {
		to := ""
		for _, cv := range a.settings.Canvases {
			on := cv.item(device) != nil
			if m.Item(cv.Name).ID(cv.ID).Checked(on).Disabled(on).Chosen() {
				to = cv.ID
			}
		}
		if len(a.settings.Canvases) > 0 {
			m.Separator()
		}
		if m.Item(locales.SidebarNewCanvas()).ID("new").Chosen() {
			to = a.newCanvas()
		}
		if to != "" {
			a.addToCanvas(to, device, nil)
		}
	})
}

// canvasPhones counts the canvas's phones that Pinky lists.
func (a *app) canvasPhones(cv *Canvas) int {
	n := 0
	for _, it := range cv.Items {
		if a.device(it.Device) != nil {
			n++
		}
	}
	return n
}

// sidebarCanvasesHeight is as much of the sidebar as the canvases take
// before they scroll: three rows and the start of a fourth, which shows
// there are more.
const sidebarCanvasesHeight = 156

// sidebarCanvases are the sidebar's canvases, above the phones: a row each,
// with New canvas beside the heading, or as a row while there is none.
func (a *app) sidebarCanvases(c *mg.Context) {
	p := pal(c)
	create := ""
	mg.Row(c).AlignItems(mg.Center).Shrink(0).Padding(sp1, 6, 2, rowInset).Children(func() {
		mg.Text(c, locales.SidebarCanvases()).FontSize(fsCaption).FontWeight(fwSemibold).TextColor(p.ink3).Grow(1)
		if len(a.settings.Canvases) == 0 {
			return
		}
		label := locales.SidebarNewCanvas()
		b := mg.ButtonBase(c.Key("new-canvas")).Size(22, 20).Radius(rSmall).Center().Label(label).Tooltip(label)
		col := p.ink3
		if b.Hovered() {
			b.Background(p.ink.Alpha(wingSelAlpha))
			col = p.ink
		}
		b.TextColor(col).Children(func() { mg.Icon(c, icPlus).FontSize(iconSmall) })
		if b.Clicked() {
			create = a.newCanvas()
		}
	})
	if len(a.settings.Canvases) == 0 {
		row := phoneRow(c.Key("new-canvas-row"), false).MinHeight(32).Margin(0, 0, sp2, 0).Shrink(0)
		if row.Clicked() {
			create = a.newCanvas()
		}
		row.TextColor(navInk(c, row, false)).Label(locales.SidebarNewCanvas()).Children(func() {
			mg.Icon(c, icCanvas).FontSize(iconBody)
			mg.Text(c, locales.SidebarNewCanvas()).FontSize(fsBody)
		})
		if create != "" {
			a.openCanvas(create)
		}
		return
	}
	// The margins and padding are the phones' list's, for the focus rings.
	ring := float32(3)
	list := mg.Scroll(c.Key("canvases")).MaxHeight(sidebarCanvasesHeight).Shrink(0).Margin(-ring, -8, sp2-ring, -8).Padding(ring, 8).Gap(2).
		Label(locales.SidebarCanvases())
	list.Children(func() {
		for i := range a.settings.Canvases {
			cv := &a.settings.Canvases[i]
			on := a.page == pageCanvas && a.cv.id == cv.ID
			row := phoneRow(c.Key("canvas-"+cv.ID), on)
			if row.Clicked() {
				a.openCanvas(cv.ID)
			}
			row.ContextMenu(func(m *mg.Menu) {
				if m.Item(locales.CanvasRename()).ID("rename").Chosen() {
					a.cv.rename = canvasRename{open: true, id: cv.ID, name: cv.Name}
				}
				m.Separator()
				if m.Item(locales.CanvasDelete()).ID("delete").Chosen() {
					a.cv.del = canvasDelete{open: true, id: cv.ID, name: cv.Name}
				}
			})
			// A phone's row dragged here goes on this canvas.
			if _, over := mg.DragOver[canvasDrag](row); over {
				row.Background(p.accentTint)
			}
			if v, ok := mg.Drop[canvasDrag](row); ok {
				a.addToCanvas(cv.ID, v.device, nil)
			}
			line := locales.CanvasPhones(a.canvasPhones(cv))
			row.MinHeight(44).Label(locales.SidebarPhoneRow(cv.Name, line)).Children(func() {
				mg.Icon(c, pick(on, icCanvasOn, icCanvas)).FontSize(iconBody).TextColor(navInk(c, row, on)).Shrink(0)
				mg.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
					mg.Text(c, cv.Name).FontSize(fsBody).FontWeight(fwMedium).SingleLine()
					mg.Text(c, line).FontSize(fsCaption).TextColor(p.ink2).SingleLine()
				})
			})
		}
	})
	if create != "" {
		a.openCanvas(create)
	}
}

// canvasDialogs are Rename and Delete of a canvas's menu.
func (a *app) canvasDialogs(c *mg.Context) {
	p := pal(c)
	if st := &a.cv.rename; st.open {
		sheet(c.Key("canvas-rename"), &st.open, func() {
			mg.Column(c).Width(360).Gap(14).Label(locales.CanvasRenameTitle()).Children(func() {
				mg.Text(c, locales.CanvasRenameTitle()).FontSize(fsTitle3).FontWeight(fwSemibold).Role(mg.RoleHeading)
				in := mg.TextInput(c.Key("canvas-name"), &st.name).Label(locales.CanvasNameField()).AutoFocus()
				name := strings.TrimSpace(st.name)
				save := a.dialogButtons(c, locales.SettingsSave(), btnPrimary, name == "", &st.open)
				if (save || in.Submitted()) && name != "" {
					if cv := a.canvas(st.id); cv != nil {
						cv.Name = name
						a.canvasesChanged()
					}
					st.open = false
				}
			})
		})
	}
	if st := &a.cv.del; st.open {
		title := locales.CanvasDeleteTitle(st.name)
		sheet(c.Key("canvas-delete"), &st.open, func() {
			mg.Column(c).Width(360).Gap(14).Label(title).Children(func() {
				mg.Text(c, title).FontSize(fsTitle3).FontWeight(fwSemibold).Role(mg.RoleHeading)
				mg.Text(c, locales.CanvasDeleteDetail()).FontSize(fsSmall).LineHeight(1.5).TextColor(p.ink2)
				if a.dialogButtons(c, locales.CanvasDeleteConfirm(), btnRed, false, &st.open) {
					a.deleteCanvas(st.id)
					st.open = false
				}
			})
		})
	}
}

// dialogButtons are Cancel, which closes the dialog, and the button that
// does what it asks about; it reports whether that was clicked.
func (a *app) dialogButtons(c *mg.Context, label string, kind btnKind, off bool, open *bool) (clicked bool) {
	mg.Row(c).Gap(sp2).Justify(mg.End).Children(func() {
		if button(c, locales.SettingsCancel(), btnOpt{}).Clicked() {
			*open = false
		}
		clicked = button(c, label, btnOpt{kind: kind}).Disabled(off).Clicked() && !off
	})
	return clicked
}

// screenSize is the size of a screen of aspect (width over height) whose
// long side is long.
func screenSize(long, aspect float32) (w, h float32) {
	if aspect <= 0 {
		aspect = 9.0 / 20
	}
	if aspect > 1 {
		return long, long / aspect
	}
	return long * aspect, long
}

// pictureAspect is the aspect of the phone's screen as its picture shows
// it, 0 without one.
func (a *app) pictureAspect(d gateway.DeviceView) float32 {
	if m := a.mirrors[d.Info.ID]; m != nil && m.picW > 0 {
		return m.aspect(d)
	}
	return 0
}

// canvasAspect is the aspect of a phone's screen on a canvas: the one it
// last had, else what such phones have.
func canvasAspect(it CanvasItem, d gateway.DeviceView) float32 {
	if it.Aspect > 0 {
		return it.Aspect
	}
	return bezelOf(d).defaultAspect()
}

// guess notes that Pinky placed a phone whose screen's shape it does not
// know yet.
func (a *app) guess(it CanvasItem, arranged bool) {
	if it.Aspect > 0 {
		return
	}
	if a.cv.guessed == nil {
		a.cv.guessed = map[string]bool{}
	}
	a.cv.guessed[it.Device] = arranged
}

// learnShapes takes the shapes of the screens from their pictures. A
// tablet on its side turns out wider than the place Pinky gave it before
// its first picture: the phones right of it make room, or Arrange runs
// again. One the person placed stays, and so does one that turns later.
// Nothing moves under a finger. It reports whether Arrange is due.
func (a *app) learnShapes(cv *Canvas) (arrange bool) {
	for _, it := range cv.Items {
		if m := a.mirrors[it.Device]; m != nil && m.down {
			return false
		}
	}
	for i := range cv.Items {
		it := &cv.Items[i]
		d := a.device(it.Device)
		if d == nil {
			continue
		}
		aspect := a.pictureAspect(*d)
		if diff := aspect - it.Aspect; aspect <= 0 || (diff < 0.01 && diff > -0.01) {
			continue
		}
		before := a.canvasBox(*it, *d)
		it.Aspect = aspect
		a.canvasMoved()
		arranged, guessed := a.cv.guessed[it.Device]
		if !guessed {
			continue
		}
		delete(a.cv.guessed, it.Device)
		a.cv.fit = true
		if arranged {
			arrange = true
			continue
		}
		wider := a.canvasBox(*it, *d).w - before.w
		for j := range cv.Items {
			if cv.Items[j].X > before.x {
				cv.Items[j].X += wider
			}
		}
		it.X += wider / 2
	}
	return arrange
}

// canvasBox is where a phone is on its canvas, with its bezel.
func (a *app) canvasBox(it CanvasItem, d gateway.DeviceView) canvasBox {
	w, h := screenSize(it.Long, canvasAspect(it, d))
	return canvasBox{x: it.X, y: it.Y, w: w + 2*canvasBezel, h: h + 2*canvasBezel}
}

// canvasBoxes are the boxes of the canvas's phones that Pinky lists.
func (a *app) canvasBoxes(cv *Canvas) []canvasBox {
	var out []canvasBox
	for _, it := range cv.Items {
		if d := a.device(it.Device); d != nil {
			out = append(out, a.canvasBox(it, *d))
		}
	}
	return out
}
