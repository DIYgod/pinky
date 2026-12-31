package ios

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/DIYgod/pinky/internal/driver"
	"github.com/DIYgod/pinky/internal/screen"
)

// Notifications on the screen, read through WebDriverAgent.
//
// Notification Center and a notification's banner are SpringBoard's, over the
// app in front. Whether WebDriverAgent then names SpringBoard or the app, and
// so whose tree it gives, depends on the system and on where the banner is.
// On Simulators (iPhone and iPad, WebDriverAgent 16.15.3, 2026-12-31,
// docs/notes/ios.md):
//
//   - Under Notification Center it named SpringBoard on 27.0 and the app on
//     18.5; on 26.5 both happened.
//   - Under a banner it named SpringBoard on an iPhone held upright, where the
//     banner lies over the point it looks at (wda_front.go), and the app on
//     an iPhone on its side and on iPads.
//   - SpringBoard's own tree had the window SBCoverSheetWindow in every one of
//     these states with Notification Center or the lock screen, and in no
//     other; a banner is NotificationShortLookView in a window of its own.
//   - A stack's second notification was not always in the tree, though its
//     text showed.
//
// So a read whose tree is an app's asks for SpringBoard's short tree too
// (wdaCardTree). With the cover sheet there, the read is of SpringBoard, with
// its tree, and says NotificationList, as no tree lists all that shows. A
// banner becomes an element with screen.NotificationID, as on the CoreDevice
// path.
//
// The same tree tells an iPhone's app in front (phoneFront), which
// WebDriverAgent does not name under a banner, an alert or Control Center:
//
//   - With an app in front, whatever of SpringBoard's lies over it, there is
//     one card on the screen, as large as it.
//   - On the home screen, in a folder, the App Library, the Today View and
//     under an alert or Control Center there, there is no card, but icons or
//     the alert.
//   - In the app switcher no card is as large as the screen, and for a second
//     or so after an app was left its card is an icon's size, beside the home
//     screen's icons.
//
// Where that does not tell, or the short tree does not come, the read says
// Unchecked, and nothing is pictured. A picture's text is used only when the
// short tree says the same after the picture as before (frontPrint).

// noteView is the identifier of a notification in SpringBoard's tree.
const noteView = "NotificationShortLookView"

// coverSheet reports whether SpringBoard's tree sb has the window of
// Notification Center and the lock screen.
func coverSheet(sb *wdaNode) bool {
	for i := range sb.Children {
		if strOr(sb.Children[i].Identifier) == "SBCoverSheetWindow" {
			return true
		}
	}
	return false
}

// wdaBanner is a notification's banner in SpringBoard's tree.
type wdaBanner struct {
	label string // its app's name first
	r     wdaRect
	// turned: r is in the panel's points, not the interface's.
	turned bool
}

// bannersIn lists the banners in SpringBoard's tree sb, one without the cover
// sheet.
func bannersIn(sb *wdaNode) []wdaBanner {
	var out []wdaBanner
	for i := range sb.Children {
		w := &sb.Children[i]
		eachNode(w, func(n *wdaNode) bool {
			if strOr(n.Identifier) != noteView {
				return true
			}
			out = append(out, wdaBanner{label: strings.TrimSpace(strOr(n.Label)), r: n.Rect, turned: w.Rect.Width <= w.Rect.Height})
			return false
		})
	}
	return out
}

// shownCards lists the cards in window w that lie on the screen, in part at
// least. After another app was opened, the last one's stayed a while, all of it
// beside the screen (iPhone, 27.0). It does not tell what is in front, but while
// iOS slides from one app to the other the frames may be the last ones already:
// the app may still show (wdaTop.beside).
func shownCards(w *wdaNode) []*wdaNode {
	return slices.DeleteFunc(windowCards(w), func(c *wdaNode) bool { return !overlap(c.Rect, w.Rect) })
}

// fillsWindow reports whether a card covers its window w.
func fillsWindow(c, w wdaRect) bool {
	return sizedAs(c, w.Width, w.Height) && math.Abs(c.X-w.X) <= wdaCardSlack && math.Abs(c.Y-w.Y) <= wdaCardSlack
}

// frontPrint is what SpringBoard's tree sb says of what is on the screen: the
// cover sheet, banners, alerts, apps' cards and whether the home screen shows.
func frontPrint(sb *wdaNode) string {
	var out []string
	if coverSheet(sb) {
		out = append(out, "cover")
	}
	for _, b := range bannersIn(sb) {
		out = append(out, "banner "+b.label)
	}
	for i := range sb.Children {
		w := &sb.Children[i]
		cards := windowCards(w) // one beside the screen too: it may still show
		for _, c := range cards {
			r := c.Rect
			out = append(out, fmt.Sprintf("card %s %.0f,%.0f %.0fx%.0f %v", cardApp(c).BundleID, r.X, r.Y, r.Width, r.Height, hasNode(c, onTopMark)))
		}
		if len(cards) == 0 && hasNode(w, isIcon) {
			out = append(out, "icons")
		}
		eachNode(w, func(n *wdaNode) bool {
			if isAlert(n) {
				out = append(out, "alert "+strings.TrimSpace(strOr(n.Label)))
			}
			return true
		})
	}
	if len(out) == 0 {
		return "nothing"
	}
	slices.Sort(out)
	return strings.Join(slices.Compact(out), "\n")
}

// phoneFront is what is in front on an iPhone by SpringBoard's tree sb: an
// app (topApp), SpringBoard (topHome), or topUnknown where that does not tell.
func phoneFront(sb *wdaNode) wdaTop {
	if coverSheet(sb) {
		return wdaTop{state: topHome, list: true}
	}
	top := wdaTop{state: topUnknown, banners: bannersIn(sb), seen: frontPrint(sb)}
	var app wdaApp
	apps, whole, home := 0, false, false
	for i := range sb.Children {
		w := &sb.Children[i]
		cards := shownCards(w)
		home = home || len(windowCards(w)) == 0 && hasNode(w, isIcon) || hasNode(w, isAlert)
		for _, c := range cards {
			if a := cardApp(c); apps == 0 || a.BundleID != app.BundleID {
				app = a
				apps++
			}
			whole = whole || fillsWindow(c.Rect, w.Rect)
		}
		for _, c := range windowCards(w) {
			if !overlap(c.Rect, w.Rect) {
				top.beside = append(top.beside, cardApp(c))
			}
		}
	}
	top.beside = slices.DeleteFunc(top.beside, func(a wdaApp) bool { return a.BundleID == app.BundleID })
	switch {
	case apps == 0 && home:
		top.state = topHome
	case apps == 1 && whole && app.BundleID != "":
		top.state, top.app = topApp, app
	}
	return top
}

// leaving reports whether sb is of an iPhone whose app is going, or coming:
// its card beside the home screen's icons, which soon tells.
func leaving(sb *wdaNode) bool {
	cards, icons := false, false
	for i := range sb.Children {
		c := len(windowCards(&sb.Children[i])) > 0
		cards, icons = cards || len(shownCards(&sb.Children[i])) > 0, icons || !c && hasNode(&sb.Children[i], isIcon)
	}
	return cards && icons
}

// boardShows reports whether SpringBoard shows something of its own over the
// app beside a banner: an alert, or anything with a name in a window without
// cards. There was nothing of the kind over an app alone.
func boardShows(sb *wdaNode) bool {
	for i := range sb.Children {
		w := &sb.Children[i]
		if len(windowCards(w)) > 0 {
			continue
		}
		banner, named := false, false
		eachNode(w, func(n *wdaNode) bool {
			if isAlert(n) {
				named, banner = true, false
				return false
			}
			banner = banner || strOr(n.Identifier) == noteView
			named = named || n.Type == "Button" || strings.TrimSpace(strOr(n.Label)) != ""
			return true
		})
		if named && !banner {
			return true
		}
	}
	return false
}

// phoneTop is what an iPhone's read without a tree makes of SpringBoard's
// tree sb; said is WebDriverAgent's app in front.
func phoneTop(sb *wdaNode, said string) wdaTop {
	top := phoneFront(sb)
	switch {
	case top.list:
	case said == spotlight && top.state == topHome:
		// An app of its own over the home screen.
		return wdaTop{banners: top.banners, seen: top.seen, beside: top.beside}
	case top.state == topUnknown || said == spotlight:
		return wdaTop{blind: true, banners: top.banners}
	}
	return top
}

const (
	// phoneAgain and phoneAgainWait are how often, and after what pause, an
	// iPhone's read asks for the short tree again while an app is going.
	phoneAgain     = 3
	phoneAgainWait = 300 * time.Millisecond
)

// phoneTree is the tree an iPhone's read lists when WebDriverAgent gave root:
// of the app in front, or SpringBoard's, with what SpringBoard says of the
// screen on its root (wdaTop).
func (d *WDADevice) phoneTree(ctx context.Context, root *wdaNode) *wdaNode {
	ctx, cancel := context.WithTimeout(ctx, wdaPinnedWait)
	defer cancel()
	keep := func(top wdaTop) *wdaNode {
		root.top = &top
		return root
	}
	own := boardRoot(root)
	sb, err := root, error(nil)
	if !own {
		sb, err = d.cardTree(ctx)
	}
	for i := 0; err == nil && i < phoneAgain && leaving(sb) && phoneFront(sb).state == topUnknown; i++ {
		if err = sleepCtx(ctx, phoneAgainWait); err == nil {
			sb, err = d.cardTree(ctx)
		}
	}
	if err != nil {
		return keep(wdaTop{blind: true})
	}
	top := phoneFront(sb)
	label := strings.TrimSpace(strOr(root.Label))
	search := !own && hasNode(root, isSearch)
	switch {
	case top.list:
		return d.boardWhole(ctx, root, sb, top)
	case top.state == topUnknown, search && top.state != topHome:
		d.noteUnclear(sb, !own)
		return keep(wdaTop{blind: true, banners: top.banners})
	case search:
		return keep(wdaTop{banners: top.banners, seen: top.seen, beside: top.beside})
	case top.state == topHome && !own:
		if app, err := d.c.activeApp(ctx); !homeScreenServices[label] && (err != nil || namesApp(app)) {
			d.noteUnclear(sb, true)
			return keep(wdaTop{blind: true, banners: top.banners}) // an app without a card
		}
		return d.boardWhole(ctx, root, sb, top) // the app went meanwhile
	case top.state == topHome:
		return keep(top)
	case !own && strings.HasSuffix(label, "Service"):
		return keep(top) // what a service shows in the app
	case !own && (sameApp(top.app.Name, label) || d.labels.is(top.app.BundleID, label)):
		top.state, top.app.Name = topNone, label // as WebDriverAgent has it
		root.over = d.bannersOver(ctx, &top)
		return keep(top)
	case own && boardShows(sb):
		top.over = true
		return keep(top)
	}
	app, err := d.treeOf(ctx, top.app.BundleID, wdaTree)
	if err != nil || app.Rect.Width <= 0 || app.Rect.Height <= 0 {
		top.bare = true
		return keep(top)
	}
	if l := strings.TrimSpace(strOr(app.Label)); l != "" {
		if !sameApp(top.app.Name, l) {
			d.learnLabel(ctx, top.app.BundleID, l)
		}
		top.app.Name = l
	}
	app.over = d.bannersOver(ctx, &top)
	app.top = &top
	return app
}

// unclearEvery is how often a device logs reads that noteUnclear counts.
const unclearEvery = time.Minute

// noteUnclear logs that SpringBoard's tree sb did not tell what is in front of
// an iPhone, for systems Pinky's rule was not measured on: shapes alone, no
// app's name or id nor any label, as people send their log with feedback. named
// says that WebDriverAgent named an app.
func (d *WDADevice) noteUnclear(sb *wdaNode, named bool) {
	if d.log == nil {
		return
	}
	n := d.unclear.note(time.Now(), unclearEvery)
	if n == 0 {
		return
	}
	const most = 8
	var sizes []string
	cards, icons, alert := 0, false, false
	for i := range sb.Children {
		w := &sb.Children[i]
		in := windowCards(w)
		for _, c := range in {
			if cards++; cards <= most {
				sizes = append(sizes, fmt.Sprintf("%.0fx%.0f at %.0f,%.0f of %.0fx%.0f", c.Rect.Width, c.Rect.Height, c.Rect.X, c.Rect.Y, w.Rect.Width, w.Rect.Height))
			}
		}
		icons = icons || len(in) == 0 && hasNode(w, isIcon)
		alert = alert || hasNode(w, isAlert)
	}
	d.log.Info("iphone: SpringBoard's cards do not tell what is in front, so the read has no picture",
		"device", d.info.ID, "ios", d.info.OSVersion, "times", n, "cards", cards, "sizes", strings.Join(sizes, "; "),
		"icons", icons, "alert", alert, "banners", len(bannersIn(sb)), "windows", len(sb.Children), "app_named", named)
}

// bannersOver is where top's banners lie over an app, in its points: a touch
// there is theirs.
func (d *WDADevice) bannersOver(ctx context.Context, top *wdaTop) []wdaRect {
	if len(top.banners) == 0 {
		return nil
	}
	q, _ := d.turnNow(ctx)
	pw, ph := d.panelPoints()
	var out []wdaRect
	for _, b := range top.banners {
		at := wdaNode{Rect: b.r}
		if b.turned {
			turnTree(&at, pw, ph, q)
		}
		out = append(out, at.Rect)
	}
	return out
}

// printNow is what SpringBoard's tree says of the screen now (frontPrint), ""
// when it does not come.
func (d *WDADevice) printNow(ctx context.Context) string {
	ctx, cancel := context.WithTimeout(ctx, wdaCardWait)
	defer cancel()
	sb, err := d.cardTreeAlone(ctx)
	if err != nil {
		return ""
	}
	return frontPrint(sb)
}

// textFirst is a picture's text read before the tree is asked for.
type textFirst struct {
	top         wdaTop // what was in front
	lines       []ocrLine
	wide, sized bool // the picture's shape (pictureWide)
}

// readTextFirst reads the text of an app whose tree is slow before its tree is
// asked for: once the phone builds that, nothing can be checked, and a picture
// is not used unchecked. It is nil unless the picture might be taken and came,
// its text was read, and SpringBoard said the same before and after it.
func (d *WDADevice) readTextFirst(ctx context.Context, opt driver.ObserveOptions, app wdaApp) *textFirst {
	t := &textFirst{top: d.topNow(ctx, app.BundleID)}
	if t.top.seen == "" || t.top.state == topUnknown {
		return nil
	}
	locked, err := d.lockState(ctx)
	w, h := d.size()
	s := &screen.Screen{Width: w, Height: h, Orientation: orientationOf(w, h), App: d.appInfo(ctx, t.top.names(app), nil), Locked: locked}
	if err != nil || locked || !t.top.mayWith(opt, s) || opt.MayCapture != nil && !opt.MayCapture(s) {
		return nil
	}
	start := time.Now()
	pic, from, err := d.ocrPicture(ctx)
	if err != nil {
		d.noteUnread(ctx, "the picture", from, time.Since(start), 0, err)
		return nil
	}
	after := make(chan string, 1)
	go func() { after <- d.printNow(ctx) }()
	t.wide, t.sized = pictureWide(pic)
	start = time.Now()
	if t.lines, err = d.readText(pic); err != nil || len(t.lines) == 0 {
		d.noteUnread(ctx, "its text", from, time.Since(start), len(pic), err)
	}
	if same := <-after == t.top.seen; !same || err != nil {
		return nil
	}
	return t
}

// lockAgainWait bounds asking for the lock state after a read waited for its
// tree.
const lockAgainWait = 2 * time.Second

// unreadEvery is how often a device logs what noteUnread counts.
const unreadEvery = time.Minute

// noteUnread logs that a picture for OCR did not come, or that no text was read
// from one: what, how long it took and how large the picture was, nothing of
// what it shows. err is nil when the recognizer found none, which an empty
// screen gives too.
func (d *WDADevice) noteUnread(ctx context.Context, what, from string, took time.Duration, size int, err error) {
	if errors.Is(err, driver.ErrUnsupported) {
		d.noTextHere.Store(true) // this computer reads no text: it never will
		return
	}
	if d.log == nil || err != nil && ctx.Err() != nil {
		return // given up on, not failed
	}
	if n := d.unread.note(time.Now(), unreadEvery); n > 0 {
		d.log.Warn("iphone: a picture for OCR gave no text", "device", d.info.ID, "failed", what, "from", from,
			"took", took.Round(time.Millisecond), "bytes", size, "times", n, "err", err)
	}
}

// appLabels are the labels of apps' own trees, by bundle id, where a card calls
// the app something else: an app set to a language of its own may be named in
// the phone's by one and in its own by the other. Bundle ids alone do not tell
// that a tree is the app's: another app may have come to the front since the
// phone built it.
//
// A tree can be another app's even so, as an app may leave between SpringBoard's
// tree and its own: a label counts once two reads in a row learnt it, and the
// name of another app never does.
type appLabels struct {
	mu sync.Mutex
	of map[string]appLabel
}

// appLabel is what the last trees of an app were called.
type appLabel struct {
	label string
	read  int64 // the read that learnt it last
	sure  bool  // another read had learnt it before
}

// learnLabel notes that the tree of the app id has this label.
func (d *WDADevice) learnLabel(ctx context.Context, id, label string) {
	if id == "" || label == "" || d.otherAppName(ctx, id, label) {
		return
	}
	l, read := &d.labels, d.reads.Load()
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.of == nil {
		l.of = map[string]appLabel{}
	}
	was := l.of[id]
	switch {
	case was.label != label:
		l.of[id] = appLabel{label: label, read: read}
	case was.read != read:
		l.of[id] = appLabel{label: label, read: read, sure: true}
	}
}

// otherAppName reports whether label may be another app's than id: the name of
// one on the phone, or what another's trees were called. When the app list does
// not come, any may be.
func (d *WDADevice) otherAppName(ctx context.Context, id, label string) bool {
	d.labels.mu.Lock()
	for other, l := range d.labels.of {
		if other != id && l.label == label {
			d.labels.mu.Unlock()
			return true
		}
	}
	d.labels.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, bannerAppWait)
	defer cancel()
	apps, err := d.AppsNow(ctx)
	if err != nil {
		return true
	}
	return slices.ContainsFunc(apps, func(a driver.App) bool {
		return a.ID != id && (strings.EqualFold(a.Name, label) || slices.ContainsFunc(a.Aliases, func(n string) bool { return strings.EqualFold(n, label) }))
	})
}

// is reports whether the trees of the app id have this label.
func (l *appLabels) is(id, label string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	was := l.of[id]
	return label != "" && was.sure && was.label == label
}

// boardWhole is SpringBoard's tree with every attribute, for a read of its
// screen: root when that is it, else asked for. sb is the short one.
func (d *WDADevice) boardWhole(ctx context.Context, root, sb *wdaNode, top wdaTop) *wdaNode {
	board := root
	if !boardRoot(root) {
		var err error
		if board, err = d.treeOf(ctx, springBoard, wdaTree); err != nil {
			board, top.bare = sb, true
		}
	}
	board.top = &top
	return board
}

// bannerElements are the elements that stand for top's banners. placed is
// false when one has no place or says nothing: nothing tells then which text
// of a picture is its, or whose it is.
func (d *WDADevice) bannerElements(ctx context.Context, top *wdaTop) (els []screen.Element, placed bool) {
	if len(top.banners) == 0 {
		return nil, true
	}
	w, h := d.size()
	q, turned := d.turnNow(ctx)
	placed = true
	for _, b := range top.banners {
		at := wdaNode{Rect: b.r}
		if b.turned {
			pw, ph := d.panelPoints()
			turnTree(&at, pw, ph, q)
		}
		r := screen.Rect{}
		if turned || !b.turned {
			r = intersect(at.Rect.pixels(d.scale), screen.Rect{W: w, H: h})
		}
		placed = placed && !r.Empty() && b.label != ""
		els = append(els, screen.Element{Role: screen.RoleButton, Label: b.label, Bounds: r, Source: screen.SourceTree,
			Path: springBoard, ID: screen.NotificationID(d.bannerApp(ctx, b.label))})
	}
	return els, placed
}

// withBanners adds the elements of top's banners to those of the tree a read
// lists. SpringBoard's own tree has them already: they are its there.
func (d *WDADevice) withBanners(ctx context.Context, els, banners []screen.Element, top *wdaTop) []screen.Element {
	if len(banners) == 0 {
		return els
	}
	own := false
	for i := range els {
		if els[i].ID == noteView {
			els[i].ID, own = screen.NotificationID(d.bannerApp(ctx, els[i].Label)), true
		}
	}
	if own {
		return els
	}
	return append(els, banners...)
}

// bannerAppWait bounds the app list for a banner's app: without it the
// banner's label still names the app.
const bannerAppWait = 2 * time.Second

// bannerApp finds the app a banner's label names first ("MESSAGES, now, Anna,
// Lunch?"), as postingApp does on the CoreDevice path: "" when no app is
// called so, or two are. SpringBoard writes the name in capitals, and with
// its language's own comma.
func (d *WDADevice) bannerApp(ctx context.Context, label string) string {
	ctx, cancel := context.WithTimeout(ctx, bannerAppWait)
	defer cancel()
	apps, err := d.AppsNow(ctx)
	if err != nil {
		return ""
	}
	id, longest := "", 0
	for _, a := range apps {
		for _, name := range append([]string{a.Name}, a.Aliases...) {
			switch n := len([]rune(name)); {
			case n < longest || n == 0 || !namedFirst(label, name):
			case n > longest:
				id, longest = a.ID, n
			case a.ID != id:
				id = "" // two apps of that name
			}
		}
	}
	return id
}

// namedFirst reports whether label starts with name, in any case, and a comma.
func namedFirst(label, name string) bool {
	l, n := []rune(label), len([]rune(name))
	return len(l) > n && strings.ContainsRune(",，、،", l[n]) && strings.EqualFold(string(l[:n]), name)
}
