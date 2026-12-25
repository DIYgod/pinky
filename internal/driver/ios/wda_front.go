package ios

import (
	"context"
	"math"
	"slices"
	"strings"

	"github.com/DIYgod/pinky/internal/driver"
	"github.com/DIYgod/pinky/internal/screen"
)

// Which app is on top of an iPad's screen, read through WebDriverAgent.
//
// WebDriverAgent takes for the app in front the one at one point of the
// screen (wda_window.go), or, when that is no app's, the last one active.
// On iPad Pro 11-inch (M5) Simulators (iPadOS 27.0 and 26.5, WebDriverAgent
// 16.15.3, 2026-12-26) it named SpringBoard, or a service of the Dock's,
// not only on the home screen but with an app's window anywhere else, and
// on 26.5 with an app that filled the screen. It also named an app under
// another's window, and on the home screen an app whose window waits at the
// screen's edge.
//
// SpringBoard's tree tells (topOf):
//
//   - It has a card for each app that shows, on iPadOS 18.5 too, 7 deep.
//   - Where apps are in windows, from iPadOS 26 and in Stage Manager before,
//     the card of the app on top holds resize-grabber (15 deep), and from
//     iPadOS 26 in a window window-controls:<bundle id> (22 deep), also
//     under an alert of SpringBoard's, while all of them count as not
//     visible.
//   - On the home screen, with a folder open, in the App Library and the
//     Today View, icons are in the tree (5 to 8 deep) beside the Dock's,
//     which they are not under a window; the cards of the windows that were
//     open lie at the screen's edges, a strip of each showing, with neither
//     mark.
//   - The app switcher has a card for each app, none over another, and no
//     mark. Unlike where apps show without a mark, no card is as long as a
//     side of the screen. So nothing is on top there, and the read names no
//     app: MayCapture refuses such a screen.
//   - The lock screen has no cards, but the cover sheet's window.
//   - Split View and Slide Over before iPadOS 26 have two cards and no mark:
//     side by side in Split View, where WebDriverAgent's word is taken for
//     which of the two to read, and one over the other in Slide Over, where
//     nothing is taken to be on top.
//
// So on an iPad an answer of SpringBoard's or of a system service is no
// app's name yet: no picture starts on it (systemFront), nor on an app's
// after a read that showed windows or had no tree, and the tree's read finds
// the app on top and brings its elements (topTree). What a service shows in
// an app (a web page, the share sheet, the photo picker) is in the app's own
// tree. When nothing tells what is on top, the read names no app and lists
// none's elements.

// topState is what topOf makes of SpringBoard's tree.
type topState int

const (
	topNone    topState = iota // WebDriverAgent's app in front, as it says
	topHome                    // SpringBoard's own screens, perhaps with windows at the edges
	topApp                     // an app
	topUnknown                 // nothing tells what is on top
)

// wdaTop is the app on top, on the root of the tree a read got.
type wdaTop struct {
	state topState
	app   wdaApp // topApp
	// bare: the tree is not of what is on top, which did not come. The read
	// lists nothing, and nothing of a picture's text but on the home screen.
	bare bool
	// beside are the apps a strip of whose windows shows on the home
	// screen: it may be captured only when each of them may.
	beside []wdaApp
}

// springBoardWindow begins the names of SpringBoard's own windows.
const springBoardWindow = "SB"

// systemFront reports whether WebDriverAgent's app in front is SpringBoard,
// a system service, or none: on an iPad, any app may show then.
func systemFront(a wdaApp) bool {
	return a.BundleID == "" || a.BundleID == springBoard || homeScreenService(a, nil) || systemService(a.BundleID)
}

// systemService reports whether a bundle id is a system service's, such as
// com.apple.DockFolderViewService: not every app that is called so.
func systemService(id string) bool {
	return strings.HasPrefix(id, "com.apple.") && strings.HasSuffix(id, "Service")
}

// boardRoot reports whether root is SpringBoard's own tree, whose root has
// no label.
func boardRoot(root *wdaNode) bool {
	if strings.TrimSpace(strOr(root.Label)) != "" {
		return false
	}
	for i := range root.Children {
		if strings.HasPrefix(strOr(root.Children[i].Identifier), springBoardWindow) || hasNode(&root.Children[i], isIcon) {
			return true
		}
	}
	return false
}

func isIcon(n *wdaNode) bool { return n.Type == "Icon" }

func isStatusBar(n *wdaNode) bool { return n.Type == "StatusBar" }

func isAlert(n *wdaNode) bool { return n.Type == "Alert" }

// inDock reports whether a node is the Dock's list of icons.
func inDock(n *wdaNode) bool { return strOr(n.Identifier) == "user icon list view" }

func hasNode(n *wdaNode, is func(*wdaNode) bool) bool {
	found := false
	eachNode(n, func(n *wdaNode) bool {
		found = found || is(n)
		return !found
	})
	return found
}

// onTopMark reports whether a node is one only the card on top holds.
func onTopMark(n *wdaNode) bool {
	id := strOr(n.Identifier)
	return strings.HasPrefix(id, wdaControlsPrefix) || id == wdaResizeGrabber
}

// cardApp is the app a card in SpringBoard's tree is of.
func cardApp(card *wdaNode) wdaApp {
	id, _, _ := strings.Cut(strings.TrimPrefix(strOr(card.Identifier), wdaCardPrefix), ":")
	return wdaApp{BundleID: id, Name: strings.TrimSpace(strOr(card.Label))}
}

// cardOf reports whether a card's label is of the app a tree calls label: a
// window's title may follow the name.
func cardOf(card, label string) bool {
	return label != "" && (card == label || strings.HasPrefix(card, label+", "))
}

// shownCard is an app's card in the middle of the screen.
type shownCard struct {
	app wdaApp
	r   wdaRect
}

// topOf finds the app on top in SpringBoard's tree. marks says that the
// iPadOS marks the card on top wherever it shows several; before, of two
// cards side by side WebDriverAgent's word, said, is taken.
func topOf(sb *wdaNode, marks bool, said string) wdaTop {
	var marked, strips []wdaApp
	var middle []shownCard
	home, cover, shows := false, false, false
	add := func(to *[]wdaApp, app wdaApp) {
		if !slices.ContainsFunc(*to, func(a wdaApp) bool { return a.BundleID == app.BundleID }) {
			*to = append(*to, app)
		}
	}
	for i := range sb.Children {
		w := &sb.Children[i]
		cover = cover || strOr(w.Identifier) == "SBCoverSheetWindow"
		home = home || hasNode(w, isIcon) && !hasNode(w, inDock)
		for _, c := range windowCards(w) {
			r, app := c.Rect, cardApp(c)
			x, y := r.X+r.Width/2, r.Y+r.Height/2
			switch {
			case hasNode(c, onTopMark):
				add(&marked, app)
			case x >= w.Rect.X && x < w.Rect.X+w.Rect.Width && y >= w.Rect.Y && y < w.Rect.Y+w.Rect.Height:
				middle = append(middle, shownCard{app, r})
				if math.Abs(r.Width-w.Rect.Width) <= wdaCardSlack || math.Abs(r.Height-w.Rect.Height) <= wdaCardSlack {
					shows = true // not the app switcher
				}
			case r.X < w.Rect.X+w.Rect.Width && r.X+r.Width > w.Rect.X && r.Y < w.Rect.Y+w.Rect.Height && r.Y+r.Height > w.Rect.Y:
				add(&strips, app)
			}
		}
	}
	switch {
	case len(marked) == 1 && marked[0].BundleID != "":
		return wdaTop{state: topApp, app: marked[0]}
	case len(marked) > 0 || len(middle) > 0 && (home || !shows):
		return wdaTop{state: topUnknown}
	case len(middle) > 0:
		if app, ok := oneOf(middle, marks, said); ok {
			return wdaTop{state: topApp, app: app}
		}
		return wdaTop{state: topUnknown}
	case home || cover:
		return wdaTop{state: topHome, beside: strips}
	}
	return wdaTop{state: topUnknown} // perhaps a tree cut short
}

// oneOf is the app of cards without marks to read: the only one, as in the
// mode "Full Screen Apps", or said, when marks are not to be expected and no
// two apps' cards overlap.
func oneOf(cards []shownCard, marks bool, said string) (wdaApp, bool) {
	app, single := cards[0].app, true
	for i, a := range cards {
		if a.app.BundleID == said {
			app = a.app
		}
		for _, b := range cards[:i] {
			if a.app.BundleID == b.app.BundleID {
				continue
			}
			single = false
			if marks || overlap(a.r, b.r) {
				return wdaApp{}, false
			}
		}
	}
	return app, app.BundleID != "" && (single || app.BundleID == said)
}

// overlap reports whether two frames share more than wdaCardSlack both ways.
func overlap(a, b wdaRect) bool {
	return min(a.X+a.Width, b.X+b.Width)-max(a.X, b.X) > wdaCardSlack && min(a.Y+a.Height, b.Y+b.Height)-max(a.Y, b.Y) > wdaCardSlack
}

// marksTop reports whether the iPadOS marks the card on top: 26 and later,
// and one Pinky does not know.
func (d *WDADevice) marksTop() bool {
	v := parseVersion(d.info.OSVersion).Major
	return v == 0 || v >= 26
}

// frontTree finds the app on top when WebDriverAgent gave the tree of
// SpringBoard or of a system service, and returns the tree to read, with
// what is on top on its root. The tree of an app stays as it is; ok is
// false for it.
func (d *WDADevice) frontTree(ctx context.Context, root *wdaNode) (tree *wdaNode, ok bool) {
	label := strings.TrimSpace(strOr(root.Label))
	switch {
	case boardRoot(root):
		return d.topTree(ctx, root, root, topOf(root, d.marksTop(), ""), true), true
	case label == "" || homeScreenServices[label] || strings.HasSuffix(label, "Service"):
		// The system's, or an app of that name: its card tells. The app in
		// front may be another by now.
	default:
		return nil, false
	}
	sb, err := d.treeOf(ctx, springBoard, wdaCardTree)
	if err != nil {
		return unknownTree(root), true
	}
	top := topOf(sb, d.marksTop(), "")
	if top.state == topApp && !cardOf(top.app.Name, label) && hasNode(root, showsLabel) {
		// A service that shows something itself, over the app.
		root.top = &top
		return root, true
	}
	return d.topTree(ctx, root, sb, top, false), true
}

// unknownTree is root for a read that cannot tell what is on top: it lists
// nothing, unless root is SpringBoard's.
func unknownTree(root *wdaNode) *wdaNode {
	root.top = &wdaTop{state: topUnknown, bare: !boardRoot(root)}
	return root
}

// showsLabel reports whether a node is an element an agent sees, with a label.
func showsLabel(n *wdaNode) bool {
	e := raxFromWDA(n)
	return e.Label != "" && e.Type != xcTypes["Application"] && wdaIsElement(wdaAccessible(n, e.Type), e)
}

// boardCovers lists where SpringBoard may show something over an app but an
// alert, such as a notification's banner, on a screen turned by q: elements
// with a label, and buttons, in a window that has neither the cards, the
// status bar nor the Dock. None was in such a window with nothing over the
// app. The short tree does not say what is visible, which would take ten
// times as long (0.14 s and 1.4 s).
func (d *WDADevice) boardCovers(sb *wdaNode, q quarter) []wdaRect {
	pw, ph := d.panelPoints()
	var out []wdaRect
	for i := range sb.Children {
		w := &sb.Children[i]
		if len(windowCards(w)) > 0 || hasNode(w, inDock) || hasNode(w, isStatusBar) {
			continue
		}
		turn := q
		if w.Rect.Width > w.Rect.Height {
			turn = 0 // the interface's frames
		}
		eachNode(w, func(n *wdaNode) bool {
			if (n.Type == "Button" || strings.TrimSpace(strOr(n.Label)) != "") && n.Rect.Width > 0 && n.Rect.Height > 0 {
				at := wdaNode{Rect: n.Rect}
				turnTree(&at, pw, ph, turn)
				out = append(out, at.Rect)
			}
			return true
		})
	}
	return out
}

// topTree is the tree a read lists when top is on top of the screen: the
// app's own, or root, the one WebDriverAgent gave, when that is no app. sb
// is SpringBoard's tree; whole says it has every attribute.
//
// While SpringBoard shows an alert over the app, its tree stays, for the
// alert's buttons, and the read is still of the app: the rules judge that.
// Under anything else of its, the app's elements have no place (boardCovers).
func (d *WDADevice) topTree(ctx context.Context, root, sb *wdaNode, top wdaTop, whole bool) *wdaNode {
	keep := func(n *wdaNode) *wdaNode {
		n.top = &top
		return n
	}
	switch {
	case top.state == topUnknown:
		return unknownTree(root)
	case top.state != topApp:
		return keep(root)
	case hasNode(sb, isAlert):
		if !whole {
			full, err := d.treeOf(ctx, springBoard, wdaTree)
			if err != nil {
				top.bare = true
				return keep(root)
			}
			sb = full
		}
		return keep(sb)
	}
	app, err := d.treeOf(ctx, top.app.BundleID, wdaTree)
	if err != nil || app.Rect.Width <= 0 || app.Rect.Height <= 0 {
		top.bare = true
		return keep(root)
	}
	if l := strings.TrimSpace(strOr(app.Label)); l != "" {
		top.app.Name = l // a card's label ends with its window's title
	}
	d.placeApp(ctx, app, top.app, "", sb)
	if app.place == nil && len(d.boardCovers(sb, 0)) > 0 {
		q, _ := d.turnNow(ctx)
		app.over = d.boardCovers(sb, q)
	}
	return keep(app)
}

// topNow finds the app on top for a read without a tree. The time the read
// had for the tree may be over, so it takes some of its own. said is
// WebDriverAgent's app in front.
func (d *WDADevice) topNow(ctx context.Context, said string) wdaTop {
	ctx, cancel := context.WithTimeout(ctx, wdaCardWait)
	defer cancel()
	sb, err := d.treeOf(ctx, springBoard, wdaCardTree)
	if err != nil {
		return wdaTop{state: topUnknown}
	}
	return topOf(sb, d.marksTop(), said)
}

// noteTop keeps what the last read found on top, for typing (clearField).
func (d *WDADevice) noteTop(top wdaTop) {
	d.topApp.Store(top.app.BundleID)
	d.topLost.Store(top.state == topUnknown)
}

// mayWith is opt.MayCapture for a read of the home screen that shows a
// strip of other apps' windows: each must be one it may capture.
func (t *wdaTop) mayWith(opt driver.ObserveOptions, s *screen.Screen) bool {
	if t == nil || opt.MayCapture == nil {
		return true
	}
	for _, a := range t.beside {
		with := *s
		with.App = screen.App{ID: a.BundleID, Name: a.Name}
		if !opt.MayCapture(&with) {
			return false
		}
	}
	return true
}
