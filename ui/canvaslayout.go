package ui

import "math"

// The arithmetic of a canvas, without the view: where its phones are on
// the stage, zooming, and arranging them. A canvas has coordinates of its
// own, in DIPs at 100%, y down; the stage is the part of the window that
// shows it.

// The zoom's limits, and the step of the zoom buttons.
const (
	canvasMinZoom  = 0.1
	canvasMaxZoom  = 2
	canvasZoomStep = 1.25
)

// canvasView is how a stage w × h DIPs shows a canvas: the point cx, cy of
// the canvas in its middle, zoom times its size.
type canvasView struct {
	zoom, cx, cy, w, h float32
}

// toStage returns where the canvas's point x, y is on the stage.
func (v canvasView) toStage(x, y float32) (sx, sy float32) {
	return v.w/2 + (x-v.cx)*v.zoom, v.h/2 + (y-v.cy)*v.zoom
}

// toCanvas returns the canvas's point at sx, sy of the stage.
func (v canvasView) toCanvas(sx, sy float32) (x, y float32) {
	return v.cx + (sx-v.w/2)/v.zoom, v.cy + (sy-v.h/2)/v.zoom
}

// zoomed zooms by factor, within the limits, keeping the canvas's point at
// sx, sy of the stage where it is.
func (v canvasView) zoomed(factor, sx, sy float32) canvasView {
	x, y := v.toCanvas(sx, sy)
	v.zoom = clampZoom(v.zoom * factor)
	v.cx, v.cy = x-(sx-v.w/2)/v.zoom, y-(sy-v.h/2)/v.zoom
	return v
}

func clampZoom(z float32) float32 { return max(canvasMinZoom, min(z, canvasMaxZoom)) }

// canvasBox is a phone on a canvas: its middle and its size.
type canvasBox struct{ x, y, w, h float32 }

// canvasInsets are what the stage keeps free at its edges when phones are
// fitted into it: the room for the names above the phones, and the tools
// and the keys that float over the canvas.
type canvasInsets struct{ left, top, right, bottom float32 }

// canvasBounds returns the smallest box around all of boxes.
func canvasBounds(boxes []canvasBox) canvasBox {
	if len(boxes) == 0 {
		return canvasBox{}
	}
	inf := float32(math.Inf(1))
	x0, y0, x1, y1 := inf, inf, -inf, -inf
	for _, b := range boxes {
		x0, y0 = min(x0, b.x-b.w/2), min(y0, b.y-b.h/2)
		x1, y1 = max(x1, b.x+b.w/2), max(y1, b.y+b.h/2)
	}
	return canvasBox{x: (x0 + x1) / 2, y: (y0 + y1) / 2, w: x1 - x0, h: y1 - y0}
}

// fitted shows all of boxes inside the insets, at 100% at most.
func (v canvasView) fitted(boxes []canvasBox, in canvasInsets) canvasView {
	if len(boxes) == 0 {
		v.zoom, v.cx, v.cy = 1, 0, 0
		return v
	}
	b := canvasBounds(boxes)
	w, h := max(v.w-in.left-in.right, 1), max(v.h-in.top-in.bottom, 1)
	v.zoom = clampZoom(min(w/max(b.w, 1), h/max(b.h, 1), 1))
	return v.centered(b, in)
}

// centered moves b to the middle of what the insets leave of the stage.
func (v canvasView) centered(b canvasBox, in canvasInsets) canvasView {
	v.cx = b.x - (in.left-in.right)/2/v.zoom
	v.cy = b.y - (in.top-in.bottom)/2/v.zoom
	return v
}

// revealed moves the stage as little as shows b inside the insets; a phone
// larger than that shows its top left corner.
func (v canvasView) revealed(b canvasBox, in canvasInsets) canvasView {
	shift := func(lo, hi, from, to float32) float32 {
		switch {
		case lo < from || hi-lo > to-from:
			return lo - from
		case hi > to:
			return hi - to
		}
		return 0
	}
	x0, y0 := v.toStage(b.x-b.w/2, b.y-b.h/2)
	x1, y1 := v.toStage(b.x+b.w/2, b.y+b.h/2)
	v.cx += shift(x0, x1, in.left, v.w-in.right) / v.zoom
	v.cy += shift(y0, y1, in.top, v.h-in.bottom) / v.zoom
	return v
}

// shows reports whether any of b is on the stage.
func (v canvasView) shows(b canvasBox) bool {
	x0, y0 := v.toStage(b.x-b.w/2, b.y-b.h/2)
	x1, y1 := v.toStage(b.x+b.w/2, b.y+b.h/2)
	return x1 > 0 && y1 > 0 && x0 < v.w && y0 < v.h
}

// arrangeCanvas puts boxes in rows, in their order, around the canvas's
// origin: in the number of columns that lets a w × h stage show them
// largest, with gapX DIPs of the stage between two in a row and gapY, the
// room of a name, between rows. Each row is centered, and its phones on it.
func arrangeCanvas(boxes []canvasBox, w, h, gapX, gapY float32) {
	if len(boxes) == 0 {
		return
	}
	// row returns the size of the row that starts at box i.
	row := func(i, cols int) (rw, rh float32, n int) {
		for ; n < cols && i+n < len(boxes); n++ {
			rw += boxes[i+n].w
			rh = max(rh, boxes[i+n].h)
		}
		return rw, rh, n
	}
	best, zoom := 1, float32(0)
	for cols := 1; cols <= len(boxes); cols++ {
		fit, tall, rows := float32(1), float32(0), 0
		for i := 0; i < len(boxes); i += cols {
			rw, rh, n := row(i, cols)
			fit = min(fit, (w-float32(n-1)*gapX)/rw)
			tall += rh
			rows++
		}
		fit = min(fit, (h-float32(rows-1)*gapY)/tall)
		if fit > zoom {
			best, zoom = cols, fit
		}
	}
	zoom = max(zoom, canvasMinZoom)
	gapX, gapY = gapX/zoom, gapY/zoom
	y := float32(0)
	for i := 0; i < len(boxes); {
		rw, rh, n := row(i, best)
		x := -(rw + float32(n-1)*gapX) / 2
		for k := range n {
			b := &boxes[i+k]
			b.x, b.y = x+b.w/2, y+rh/2
			x += b.w + gapX
		}
		y += rh + gapY
		i += n
	}
	mid := (y - gapY) / 2
	for i := range boxes {
		boxes[i].y -= mid
	}
}

// placeOnCanvas returns where a new phone w wide goes: gap to the right of
// all the others, level with the rightmost.
func placeOnCanvas(boxes []canvasBox, w, gap float32) (x, y float32) {
	if len(boxes) == 0 {
		return 0, 0
	}
	last := boxes[0]
	for _, b := range boxes {
		if b.x+b.w/2 > last.x+last.w/2 {
			last = b
		}
	}
	return last.x + last.w/2 + gap + w/2, last.y
}

// resizedLong returns the long side of a screen w × h DIPs on the stage,
// long on its canvas, whose bottom right corner is dragged by dx, dy: the
// screen keeps its shape and follows the drag along its diagonal.
func resizedLong(long, w, h, dx, dy float32) float32 {
	s := 1 + (dx*w+dy*h)/max(w*w+h*h, 1)
	return max(canvasMinLong, min(long*s, canvasMaxLong))
}
