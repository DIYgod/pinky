package ios

import (
	"context"
	"net/http"
	"strings"

	"github.com/DIYgod/pinky/internal/driver"
	"github.com/DIYgod/pinky/internal/screen"
)

// wdaTypeGuard looks at the focus again during one Type through
// WebDriverAgent, as typeguard.go does on the other path: before the field
// is cleared, before the text and before Return. WebDriverAgent types the
// text in one request, which a prompt may still come into the middle of.
//
// A look asks for the focused element, and for its type when it is another
// than the look before found; the one before the text asks which app is in
// front as well. What WebDriverAgent does not answer stops nothing.
type wdaTypeGuard struct {
	d              *WDADevice
	judged         *driver.TypeJudged // nil: nothing is checked
	id             string             // the element last looked at
	secure         bool               // it is a secure field
	cleared, typed bool
}

// element judges the element id, which has the focus and is about to be
// cleared.
func (g *wdaTypeGuard) element(ctx context.Context, id string) error {
	if g.judged == nil {
		return nil
	}
	if err := g.judge(ctx, id, false); err != nil {
		return err
	}
	g.cleared = true
	return nil
}

// check judges what has the focus now; app asks for the app in front too.
func (g *wdaTypeGuard) check(ctx context.Context, app bool) error {
	if g.judged == nil {
		return nil
	}
	id, err := g.d.c.focused(ctx)
	if err != nil {
		return nil
	}
	other := false
	// On an iPad WebDriverAgent often names another app than the one on top
	// (wda_front.go), and under a notification it names SpringBoard.
	if app && !g.d.iPad() && g.judged.App.ID != "" {
		now, err := g.d.c.activeApp(ctx)
		other = err == nil && now.BundleID != "" && now.BundleID != springBoard && now.BundleID != g.judged.App.ID
	}
	return g.judge(ctx, id, other)
}

func (g *wdaTypeGuard) judge(ctx context.Context, id string, otherApp bool) error {
	if id != g.id {
		var typ string
		if err := g.d.c.do(ctx, g.d.c.hc, http.MethodGet, "/element/"+id+"/name", nil, &typ); err != nil {
			return nil
		}
		g.id, g.secure = id, strings.TrimPrefix(typ, "XCUIElementType") == "SecureTextField"
	}
	f := driver.TypeFocus{Secure: g.secure, OtherApp: otherApp}
	f.OtherField = f.Secure && g.judged.Credential && !g.same(ctx, id)
	if taken := g.judged.Check(f); taken != "" {
		return &driver.FocusTakenError{Taken: taken, Cleared: g.cleared, Typed: g.typed}
	}
	return nil
}

// same reports whether the secure field id is the one that was judged, by
// its label or, without one, its placeholder, and by its place when those do
// not tell it from another.
func (g *wdaTypeGuard) same(ctx context.Context, id string) bool {
	f := g.judged.Field
	if f == nil {
		return true
	}
	attr := func(name string) (string, bool) {
		var v any
		err := g.d.c.do(ctx, g.d.c.hc, http.MethodGet, "/element/"+id+"/attribute/"+name, nil, &v)
		return strings.TrimSpace(wdaValue(v)), err == nil
	}
	name, ok := attr("label")
	if !ok {
		return true
	}
	if name != "" {
		if driver.NameOfField(f.Label) != name {
			return false
		}
	} else if name, ok = attr("placeholderValue"); ok && name != f.Hint {
		return false
	}
	if name != "" && !g.judged.Alike {
		return true
	}
	var r wdaRect
	if err := g.d.c.do(ctx, g.d.c.hc, http.MethodGet, "/element/"+id+"/rect", nil, &r); err != nil {
		return true
	}
	return f.Bounds.Contains(screen.Point{X: int((r.X + r.Width/2) * g.d.scale), Y: int((r.Y + r.Height/2) * g.d.scale)})
}
