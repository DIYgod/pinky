package ui

import (
	"fmt"
	"math"

	mg "github.com/egoist/mygo/ui"
)

// The rulers the person reads a screen off with: lines across it and down
// it at round spacings, each with its pixels beside the phone, outside the
// black frame.
//
// An agent taps at pixels (internal/mcp: tap takes x and y in screen
// pixels), so a person who sees where a thing is can read the point off
// and tell the agent, when the agent finds no element for it. The lines are
// as close as reading one off allows: a quarter of the screen apart left
// the bottom of a tall phone, where the agent's taps go, with no line near
// it at all.
//
// Lines over someone's phone are the point, not a nuisance: the rulers show
// while the person asks for them (app.rulers) and go when they are done.
// This is the desktop's drawing alone, so the phone's own picture is never
// touched and the screenshots an agent reads carry no rulers.

// rulerText is how wide a number of size takes, to centre it on a line.
func rulerText(s string, size float32) float32 {
	return float32(len(s)) * size * 0.56
}

// rulerStep is how far apart the lines run along extent pixels: the
// smallest round step that leaves twelve lines or fewer, so the numbers are
// 50, 100 or 200 rather than whichever fourth of the screen it is.
func rulerStep(extent float32) float32 {
	step := float32(1)
	for k := 0; k < 6; k++ {
		for _, m := range []float32{1, 2, 2.5, 5} {
			step = m * float32(math.Pow(10, float64(k)))
			if extent/step <= 12 {
				return step
			}
		}
	}
	return step
}

// drawRulers draws the lines over a picture of m's pixels shown in r, and
// the numbers in the space around it, which is why it must reach past r:
// the caller draws it where it may (mirrorView).
func drawRulers(pt *mg.Painter, r mg.Rect, p *palette, m *mirror) {
	if m.picW <= 0 || m.picH <= 0 || r.W <= 0 || r.H <= 0 {
		return
	}
	pw, ph := float32(m.picW), float32(m.picH)
	sx, sy := r.W/pw, r.H/ph

	// The person asked for these: they read at a glance, on a white app and
	// on a black one, and go when the switch does. The numbers sit on the
	// window around the phone, not on the phone, so they wear the theme's
	// own text colour and need no field under them.
	line := p.accent.Alpha(0.34)
	ink := p.ink
	size := float32(11)

	// How many lines may share a number: on a phone drawn small in a narrow
	// window, every other one, so that no two numbers touch.
	every := func(step, scale float32) int {
		n := 1
		for step*scale*float32(n) < 26 {
			n++
		}
		return n
	}

	// The lines run from the picture's far side to its near one, so that
	// the numbers beside the phone and above it read as its own edges.
	stepX, stepY := rulerStep(pw), rulerStep(ph)
	eachX, eachY := every(stepX, sx), every(stepY, sy)

	i := 0
	for v := stepX; v <= pw; v += stepX {
		i++
		x := r.X + v*sx
		pt.Line(x, r.Y, x, r.Y+r.H, 0.75, line)
		if i%eachX != 0 {
			continue
		}
		s := fmt.Sprint(int(math.Round(float64(v))))
		pt.Text(x-rulerText(s, size)/2, r.Y-size-15, s, size, ink)
	}
	i = 0
	for v := stepY; v <= ph; v += stepY {
		i++
		y := r.Y + v*sy
		pt.Line(r.X, y, r.X+r.W, y, 0.75, line)
		if i%eachY != 0 {
			continue
		}
		s := fmt.Sprint(int(math.Round(float64(v))))
		pt.Text(r.X-rulerText(s, size)-14, y-size/2, s, size, ink)
	}
}
