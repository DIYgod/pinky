package ui

import (
	"math"
	"testing"

	mg "github.com/egoist/mygo/ui"

	"github.com/DIYgod/pinky/cmd/pinky/locales"
	"github.com/DIYgod/pinky/ui/fakeapi"
)

// TestRulersButton checks the switch under the mirror: the rulers cover the
// picture, so they are for a look and start off; a click shows them, another
// puts them away.
func TestRulersButton(t *testing.T) {
	ta := newTestApp(t, fakeapi.OnePhone)
	ta.sync()
	tt := mg.NewTester(ta.view, 1280, 820)
	tt.Frame()
	if ta.rulers {
		t.Fatal("the rulers show before the person asks for them")
	}
	click := func(what string) {
		t.Helper()
		if err := tt.Click(locales.PhoneRulers()); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		tt.Frame()
	}
	click("showing the rulers")
	if !ta.rulers {
		t.Fatal("a click on the rulers switch left them off")
	}
	click("putting the rulers away")
	if ta.rulers {
		t.Fatal("a second click left the rulers on")
	}
}

// roundSteps are the spacings the rulers may use, smallest first: 1, 2, 2.5
// and 5 times a power of ten, so that a number on the mirror is one a person
// can read and say to an agent as it stands.
func roundSteps() []float32 {
	var steps []float32
	for k := 0; k < 7; k++ {
		for _, m := range []float32{1, 2, 2.5, 5} {
			steps = append(steps, m*float32(math.Pow(10, float64(k))))
		}
	}
	return steps
}

// TestRulerStep checks the spacing the rulers choose: the smallest round one
// that leaves twelve lines or fewer. A fourth of the screen was what they
// used to be, and it left the bottom of a tall phone — where an agent's taps
// go — with no line near it at all.
func TestRulerStep(t *testing.T) {
	// The screens this has to be right on.
	for _, c := range []struct {
		extent float32
		want   float32
	}{
		{1008, 100}, // a Pixel 9 Pro XL, across
		{2244, 200}, // and down
		{1080, 100},
		{2400, 200},
		{540, 50}, // the demo phone's picture
		{1200, 100},
		{1280, 200},
	} {
		if got := rulerStep(c.extent); got != c.want {
			t.Errorf("rulerStep(%g) = %g, want %g", c.extent, got, c.want)
		}
	}

	// Whatever the picture's size: never more than twelve lines, never a
	// step that isn't round, and never a step smaller than it could be.
	steps := roundSteps()
	for extent := float32(120); extent <= 4000; extent++ {
		step := rulerStep(extent)
		at := -1
		for i, s := range steps {
			if s == step {
				at = i
				break
			}
		}
		if at < 0 {
			t.Fatalf("rulerStep(%g) = %g, which is not a round step", extent, step)
		}
		if n := math.Floor(float64(extent / step)); n > 12 {
			t.Fatalf("rulerStep(%g) = %g leaves %g lines, more than twelve", extent, step, n)
		}
		if at > 0 {
			if n := extent / steps[at-1]; n <= 12 {
				t.Fatalf("rulerStep(%g) = %g, but %g would leave only %g lines", extent, step, steps[at-1], n)
			}
		}
	}
}
