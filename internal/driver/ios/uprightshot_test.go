package ios

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"testing"
)

// A screenshot of an iPhone Duo's inner display that comes in the display's
// own frame (vphone's virtual one) is turned upright; one that comes upright
// already (the phone) stays. The display as it is now decides, not as Pinky
// last read it.
func TestUprightShot(t *testing.T) {
	const pw, ph = 20, 30 // the display's own frame
	picture := func(w, h int) []byte {
		img := image.NewRGBA(image.Rect(0, 0, w, h))
		for i := range img.Pix {
			img.Pix[i] = 0xff
		}
		img.Set(2, 5, color.RGBA{R: 0xff, A: 0xff})
		var b bytes.Buffer
		if err := png.Encode(&b, img); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	info := func(rot string) screenInfo {
		return screenInfo{Width: pw, Height: ph, Scale: 1, Orientation: rot, Native: "rot0", DisplayID: 7, Key: "inner"}
	}
	for _, c := range []struct {
		name     string
		w, h     int
		had, now string // the display's orientation as last read, and read again
		err      error  // of that read
		red      image.Point
		turned   bool
	}{
		{name: "sideways", w: pw, h: ph, had: "rot90", now: "rot90", red: image.Pt(ph-1-5, 2), turned: true},
		{name: "sideways, the other way", w: pw, h: ph, had: "rot270", now: "rot270", red: image.Pt(5, pw-1-2), turned: true},
		{name: "upright already", w: ph, h: pw, had: "rot90", now: "rot90", red: image.Pt(2, 5)},
		{name: "portrait", w: pw, h: ph, had: "rot0", now: "rot0", red: image.Pt(2, 5)},
		{name: "upside down", w: pw, h: ph, had: "rot180", now: "rot180", red: image.Pt(2, 5)},
		{name: "turned back to portrait since", w: pw, h: ph, had: "rot90", now: "rot0", red: image.Pt(2, 5)},
		{name: "turned to landscape since", w: pw, h: ph, had: "rot0", now: "rot90", red: image.Pt(ph-1-5, 2), turned: true},
		{name: "turned to landscape since, upright", w: ph, h: pw, had: "rot0", now: "rot90", red: image.Pt(2, 5)},
		{name: "turned to the other landscape since", w: pw, h: ph, had: "rot90", now: "rot270", red: image.Pt(5, pw-1-2), turned: true},
		{name: "the display cannot be read again", w: pw, h: ph, had: "rot90", now: "rot0", err: errors.New("no answer"), red: image.Pt(ph-1-5, 2), turned: true},
		{name: "another size", w: pw + 1, h: ph, had: "rot90", now: "rot90", red: image.Pt(2, 5)},
	} {
		p := newTurnPhone(t, "iPhone Duo")
		p.d.mu.Lock()
		p.d.scr = info(c.had)
		p.d.mu.Unlock()
		p.d.readInfo = func(context.Context, string) (displayInfo, error) {
			return displayInfo{Screen: info(c.now)}, c.err
		}
		in := picture(c.w, c.h)
		out := p.d.uprightShot(t.Context(), in)
		if same := bytes.Equal(in, out); same == c.turned {
			t.Errorf("%s: turned %v, want %v", c.name, !same, c.turned)
		}
		img, err := png.Decode(bytes.NewReader(out))
		if err != nil {
			t.Fatal(err)
		}
		if r, g, _, _ := img.At(c.red.X, c.red.Y).RGBA(); r != 0xffff || g != 0 {
			t.Errorf("%s: %v picture, no mark at %v", c.name, img.Bounds().Size(), c.red)
		}
	}
	p := newTurnPhone(t, "iPhone Duo")
	p.d.mu.Lock()
	p.d.scr = info("rot90")
	p.d.mu.Unlock()
	p.d.readInfo = func(context.Context, string) (displayInfo, error) { return displayInfo{Screen: info("rot90")}, nil }
	ended, end := context.WithCancel(t.Context())
	end()
	if in := picture(pw, ph); !bytes.Equal(p.d.uprightShot(ended, in), in) {
		t.Error("turned for a caller that is gone")
	}
	if got := p.d.uprightShot(t.Context(), []byte("no picture")); string(got) != "no picture" {
		t.Errorf("what is no picture became %q", got)
	}
}
