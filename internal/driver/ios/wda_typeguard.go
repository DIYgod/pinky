package ios

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/DIYgod/pinky/internal/driver"
	"github.com/DIYgod/pinky/internal/screen"
)

// wdaTypeGuard looks at the focus again during one Type through
// WebDriverAgent, as typeguard.go does on the other path: before the field
// is cleared, before the text and before Return. WebDriverAgent types the
// text in one request, which a prompt may still come into the middle of.
//
// A look asks for the focused element, and for its type when it is another
// than the look before found; those before the clear and the text ask which
// app is in front as well. When it finds no focused element, or fails, the tree is read
// once more (lookSecure), unless the app's trees are known to be slow. A tree
// that takes too long stops the typing; an error that comes back does not.
type wdaTypeGuard struct {
	d              *WDADevice
	judged         *driver.TypeJudged // nil: nothing is checked
	id             string             // the element last looked at
	secure         bool               // it is a secure field
	cleared, typed bool
	look           driver.FocusLook
}

// element judges the element id, which has the focus and is about to be
// cleared.
func (g *wdaTypeGuard) element(ctx context.Context, id string) error {
	if g.judged == nil {
		return nil
	}
	if err := g.judge(ctx, id, g.otherApp(ctx)); err != nil {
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
		return g.lookSecure(ctx)
	}
	return g.judge(ctx, id, app && g.otherApp(ctx))
}

// otherApp asks whether another app is in front than on the judged read. On an
// iPad WebDriverAgent often names another than the one on top (wda_front.go),
// and under a notification it names SpringBoard.
func (g *wdaTypeGuard) otherApp(ctx context.Context) bool {
	if g.d.iPad() || g.judged.App.ID == "" {
		return false
	}
	now, err := g.d.c.activeApp(ctx)
	return err == nil && now.BundleID != "" && now.BundleID != springBoard && now.BundleID != g.judged.App.ID
}

func (g *wdaTypeGuard) judge(ctx context.Context, id string, otherApp bool) error {
	if id != g.id {
		var typ string
		if err := g.d.c.do(ctx, g.d.c.hc, http.MethodGet, "/element/"+id+"/name", nil, &typ); err != nil {
			return g.lookSecure(ctx)
		}
		g.id, g.secure = id, strings.TrimPrefix(typ, "XCUIElementType") == "SecureTextField"
	}
	g.look.Known()
	f := driver.TypeFocus{Secure: g.secure, OtherApp: otherApp}
	f.OtherField = f.Secure && g.judged.Credential && !g.same(ctx, id)
	if taken := g.judged.Check(f); taken != "" {
		return &driver.FocusTakenError{Taken: taken, Cleared: g.cleared, Typed: g.typed}
	}
	return nil
}

// lookSecure refuses typing when the focus is unknown and the tree, read now,
// has a secure field that the judged read did not, or while the phone is still
// building a tree. The caller holds inputMu.
func (g *wdaTypeGuard) lookSecure(ctx context.Context) error {
	if g.judged.Credential || !g.look.Due() {
		return nil
	}
	d := g.d
	root, err := d.freshTree(ctx, g.judged.App.ID)
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.Is(err, errTreeLate), errors.Is(err, errTreeBusy):
		if d.log != nil {
			d.log.Info("iphone: type", "device", d.info.ID, "guard", "building", "err", err)
		}
		return &treeBuildingError{cleared: g.cleared, typed: g.typed}
	case err != nil:
		if d.log != nil {
			d.log.Info("iphone: type", "device", d.info.ID, "guard", "blind", "err", err)
		}
		return nil
	}
	now, err := d.c.activeApp(ctx)
	other := err == nil && !d.iPad() && now.BundleID != "" && g.judged.App.ID != "" && now.BundleID != g.judged.App.ID
	w, h := d.size()
	els, _, _ := wdaScreenElements(root, d.scale, w, h, "")
	if g.judged.NewSecure(els, other) {
		return &driver.FocusTakenError{Taken: driver.FocusSecure, Cleared: g.cleared, Typed: g.typed, Unsure: true}
	}
	if d.log != nil {
		d.log.Info("iphone: type", "device", d.info.ID, "guard", "looked")
	}
	return nil
}

// wdaLookWait is how long freshTree waits for its tree.
var wdaLookWait = 5 * time.Second

// errTreeSlow: the app's trees take too long to read one before typing.
var errTreeSlow = errors.New("the app's tree is known to be slow")

// errTreeLate: the tree did not come within wdaLookWait.
var errTreeLate = errors.New("the phone is still building the tree")

// treeBuildingError refuses typing while the phone builds a tree: it runs
// WebDriverAgent's requests one at a time, so the text would wait behind the
// tree and go into whatever has the focus by then. Nothing was sent after the
// look. With nothing sent before it either, it is a driver.ErrUnsupported, as
// topLostError is.
type treeBuildingError struct{ cleared, typed bool }

func (e *treeBuildingError) Error() string {
	const why = "the phone is still building its screen for Pinky, which could not tell what has the focus, "
	switch {
	case e.typed:
		return why + "so Enter was not pressed; the text was typed before. Observe again"
	case e.cleared:
		return why + "so nothing was typed; the field may have been emptied. Observe again, then type again"
	}
	return why + "so it typed nothing; observe again, then type again"
}

func (e *treeBuildingError) Is(target error) bool {
	return target == driver.ErrUnsupported && !e.cleared && !e.typed
}

// freshTree asks for the whole tree of the app in front, now: it takes no
// answer to a request made before. It waits wdaBusyWait for one in flight to
// end (errTreeBusy), and wdaLookWait for its own (errTreeLate), which then
// stays the one in flight until the phone answers. It does not go through
// tree, which may ask for inputMu (treeOf). The caller holds that.
func (d *WDADevice) freshTree(ctx context.Context, app string) (*wdaNode, error) {
	t := &d.trees
	if last := t.last(); last != "" {
		app = last
	}
	busy := time.NewTimer(wdaBusyWait)
	defer busy.Stop()
	t.mu.Lock()
	for t.inflight != nil {
		c := t.inflight
		t.mu.Unlock()
		select {
		case <-c.done:
		case <-busy.C:
			return nil, errTreeBusy
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		t.mu.Lock()
	}
	if s, ok := t.slow[app]; t.was[app] || ok && time.Now().Before(s.until) {
		t.mu.Unlock()
		return nil, errTreeSlow
	}
	c := &treeCall{depth: aloneDepth, started: time.Now(), done: make(chan struct{})}
	t.inflight = c
	go d.runLook(t.bg(), c)
	t.mu.Unlock()
	late := time.NewTimer(wdaLookWait)
	defer late.Stop()
	select {
	case <-c.done:
		return c.root, c.err
	case <-late.C:
		t.slower(app, treeFull, time.Now())
		return nil, errTreeLate
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// runLook performs freshTree's request, as runTree does a read's.
func (d *WDADevice) runLook(ctx context.Context, c *treeCall) {
	ctx, cancel := context.WithTimeout(ctx, wdaTreeMax)
	defer cancel()
	if c.err = d.c.setDepth(ctx, wdaDepth); c.err == nil {
		c.root, c.err = d.c.source(ctx)
	}
	d.trees.mu.Lock()
	if d.trees.inflight == c {
		d.trees.inflight = nil
	}
	d.trees.mu.Unlock()
	close(c.done)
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
