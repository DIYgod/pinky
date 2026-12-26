package ui

import "testing"

func TestCanvasZoomKeepsThePoint(t *testing.T) {
	v := canvasView{zoom: 0.5, cx: 40, cy: -30, w: 900, h: 600}
	x, y := v.toCanvas(200, 450)
	for _, f := range []float32{1.25, 0.4, 100, 0.0001} {
		n := v.zoomed(f, 200, 450)
		if n.zoom < canvasMinZoom || n.zoom > canvasMaxZoom {
			t.Errorf("zoomed by %v to %v, past the limits", f, n.zoom)
		}
		if sx, sy := n.toStage(x, y); !near(sx, 200) || !near(sy, 450) {
			t.Errorf("zoomed by %v, the point under the pointer moved to %v, %v", f, sx, sy)
		}
	}
}

func TestCanvasFitAndReveal(t *testing.T) {
	in := canvasStageInsets
	boxes := []canvasBox{{x: 0, y: 0, w: 300, h: 660}, {x: 900, y: 200, w: 480, h: 680}, {x: -700, y: 900, w: 680, h: 480}}
	for _, size := range [][2]float32{{420, 568}, {740, 768}, {2000, 1200}} {
		v := canvasView{zoom: 1, w: size[0], h: size[1]}.fitted(boxes, in)
		for _, b := range boxes {
			x0, y0 := v.toStage(b.x-b.w/2, b.y-b.h/2)
			x1, y1 := v.toStage(b.x+b.w/2, b.y+b.h/2)
			if x0 < in.left-0.5 || y0 < in.top-0.5 || x1 > v.w-in.right+0.5 || y1 > v.h-in.bottom+0.5 {
				t.Errorf("in %v, %v shows at %v, %v to %v, %v, outside the room", size, b, x0, y0, x1, y1)
			}
		}
	}
	if v := (canvasView{zoom: 0.3, w: 900, h: 600}).fitted(boxes[:1], canvasInsets{}); v.zoom > 1 {
		t.Errorf("one phone fits at %v, more than 100%%", v.zoom)
	}
	v := canvasView{zoom: 0.5, w: 900, h: 700}
	if n := v.revealed(boxes[0], in); n != v {
		t.Errorf("a phone in view moved the canvas: %v", n)
	}
	n := v.revealed(boxes[2], in)
	if x, y := n.toStage(boxes[2].x-boxes[2].w/2, boxes[2].y+boxes[2].h/2); !near(x, in.left) || y > v.h-in.bottom+0.5 {
		t.Errorf("a phone out of view shows at %v, %v", x, y)
	}
}

func TestArrangeCanvas(t *testing.T) {
	const w, h, gapX, gapY = 760, 640, 24, 46
	for n := 1; n <= 12; n++ {
		boxes := make([]canvasBox, n)
		for i := range boxes {
			boxes[i] = canvasBox{x: 5, y: 5, w: 306, h: 658}
			if i%3 == 2 {
				boxes[i] = canvasBox{x: 5, y: 5, w: 658, h: 465} // a tablet turned
			}
		}
		arrangeCanvas(boxes, w, h, gapX, gapY)
		zoom := canvasView{w: w, h: h}.fitted(boxes, canvasInsets{}).zoom
		for i, a := range boxes {
			for _, b := range boxes[i+1:] {
				dx := (max(a.x, b.x) - min(a.x, b.x)) - (a.w+b.w)/2
				dy := (max(a.y, b.y) - min(a.y, b.y)) - (a.h+b.h)/2
				if dx*zoom < gapX-1 && dy*zoom < gapY-1 {
					t.Errorf("%d phones: %v and %v come closer than the gaps at %v", n, a, b, zoom)
				}
			}
		}
		if b := canvasBounds(boxes); max(b.x, -b.x) > 1 || max(b.y, -b.y) > 1 {
			t.Errorf("%d phones are centered at %v, %v", n, b.x, b.y)
		}
	}
}

func TestPlaceAndResizeOnCanvas(t *testing.T) {
	x, y := placeOnCanvas([]canvasBox{{x: 100, y: 40, w: 300, h: 600}, {x: -400, y: 0, w: 300, h: 600}}, 200, canvasGap)
	if x != 250+canvasGap+100 || y != 40 {
		t.Errorf("a new phone goes at %v, %v", x, y)
	}
	if l := resizedLong(640, 144, 320, 14.4, 32); !near(l, 704) {
		t.Errorf("dragged a tenth out, the long side is %v, want 704", l)
	}
	for _, d := range []float32{-1e4, 1e4} {
		if l := resizedLong(640, 144, 320, d, d); l < canvasMinLong || l > canvasMaxLong {
			t.Errorf("dragged by %v, the long side is %v", d, l)
		}
	}
	for _, aspect := range []float32{0.45, 2.2} {
		if w, h := screenSize(640, aspect); max(w, h) != 640 || !near(w/h*100, aspect*100) {
			t.Errorf("a screen of aspect %v is %v × %v", aspect, w, h)
		}
	}
}
