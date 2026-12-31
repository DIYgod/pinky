package ios

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DIYgod/pinky/internal/driver"
	"github.com/DIYgod/pinky/internal/screen"
)

// noteTree is a tree WebDriverAgent 16.15.3 gave on a Simulator on
// 2026-12-31, cut down to the nodes with a name (docs/notes/ios.md,
// "Notifications over an app, through WebDriverAgent"). Dinely, Northbank and
// Chatter are test apps; what they say is made up.
func noteTree(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "wda-notes", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

const (
	dinelyFront = `{"bundleId":"test.nc.dinely","name":"","pid":9}`
	northbankID = "test.nc.northbank"
)

// notePhone is a phone of one of those states, unlocked as lockdown says it.
func notePhone(t *testing.T, model, os, front, source, board string) *windowPad {
	t.Helper()
	w, h, scale := 1206, 2622, 3.0
	switch {
	case strings.HasPrefix(model, "iPad Pro 13"):
		w, h, scale = 2064, 2752, 2
	case strings.HasPrefix(model, "iPad"):
		w, h, scale = 1668, 2420, 2
	case model == "iPhone 16e":
		w, h = 1170, 2532
	}
	var pic bytes.Buffer
	png.Encode(&pic, image.NewGray(image.Rect(0, 0, 8, 12)))
	f := &fakeWDA{app: front, source: source, cards: board, png: pic.Bytes(), turn: "0"}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	d := &WDADevice{c: newWDAURL(srv.URL, ""), scale: scale, width: w, height: h, info: driver.Info{Model: model, OSVersion: os},
		appsFn: func(context.Context) ([]driver.App, error) {
			return []driver.App{{ID: "test.nc.dinely", Name: "Dinely"}, {ID: northbankID, Name: "Northbank"}, {ID: "test.nc.chatter", Name: "Chatter"}}, nil
		},
		recognize: func([]byte) ([]ocrLine, error) {
			return []ocrLine{{Text: "Card charged €12.00", Confidence: 1, X: 0.3, Y: 0.83, W: 0.4, H: 0.01}, {Text: "Elsewhere", Confidence: 1, X: 0.3, Y: 0.5, W: 0.4, H: 0.01}}, nil
		}}
	t.Cleanup(d.trees.close)
	return &windowPad{f, d}
}

// Notification Center over an app, an app that WebDriverAgent names or not:
// the read is of SpringBoard, lists the cells, says NotificationList, as a
// cell may be missing from the tree, and takes no picture.
func TestWDANotificationCenter(t *testing.T) {
	for _, c := range []struct {
		name, model, os, front, source, board string
		cells                                 []string
	}{
		{"iPhone, 18.5, the app named", "iPhone 16e", "18.5", dinelyFront, "iphone-18.5-app", "iphone-18.5-center",
			[]string{"NORTHBANK, Grouped, now, Card charged, €12.00 at Café Lumen", "CHATTER, now, Sam, Saturday?"}},
		{"iPad, 18.5, the app named and its card there", "iPad Pro 11-inch (M4)", "18.5", dinelyFront, "ipad-18.5-app", "ipad-18.5-center",
			[]string{"NORTHBANK, Grouped, now, Card charged, €12.00 at Café Lumen", "CHATTER, now, Sam, Saturday?"}},
		{"iPhone, 27.0, a cell behind the first", "iPhone 17", "27.0", frontBoard, "iphone-27.0-stack", "", []string{"CHATTER, now, Sam, Saturday?"}},
		{"iPad, 27.0, a cell behind the first", "iPad Pro 13-inch (M5)", "27.0", frontBoard, "ipad-27.0-stack", "", []string{"CHATTER, now, Sam, Saturday?"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			board := ""
			if c.board != "" {
				board = noteTree(t, c.board)
			}
			p := notePhone(t, c.model, c.os, c.front, noteTree(t, c.source), board)
			s, at := p.read(t, true, mayCapture)
			if s.App != (screen.App{ID: springBoard, Name: "Home Screen"}) || !s.NotificationList || s.Locked || s.Partial {
				t.Errorf("app %+v, NotificationList %v, locked %v, partial %v", s.App, s.NotificationList, s.Locked, s.Partial)
			}
			for _, l := range c.cells {
				if at[l].Bounds.Empty() {
					t.Errorf("no %q in\n%s", l, s.Render())
				}
			}
			if text := s.Render(); strings.Contains(text, "ocr ") || strings.Contains(text, "Order lunch") {
				t.Errorf("text of a picture, or of the app under it:\n%s", text)
			}
			if n := p.asked("GET /screenshot"); n != 0 {
				t.Errorf("%d pictures", n)
			}
		})
	}
}

// With no word from the caller on what may be captured, the picture's text is
// left out too.
func TestWDANotificationCenterAnyCapture(t *testing.T) {
	p := notePhone(t, "iPhone 16e", "18.5", dinelyFront, noteTree(t, "iphone-18.5-app"), noteTree(t, "iphone-18.5-center"))
	if s, _ := p.read(t, true, nil); !s.NotificationList || strings.Contains(s.Render(), "ocr ") {
		t.Errorf("NotificationList %v:\n%s", s.NotificationList, s.Render())
	}
}

// A banner over the app is an element with its app's id at its place, and the
// read stays of the app, with its picture's text.
func TestWDABanner(t *testing.T) {
	const label = "NORTHBANK, now, Card charged, €12.00 at Café Lumen"
	for _, c := range []struct {
		name, model, os, turn, source, board string
		at                                   screen.Rect
	}{
		{"iPhone on its side, 27.0", "iPhone 17", "27.0", "270", "iphone-27.0-app-landscape", "iphone-27.0-banner-landscape", screen.Rect{X: 477, Y: 24, W: 1668, H: 198}},
		{"iPad, 27.0", "iPad Pro 11-inch (M5)", "27.0", "0", "ipad-27.0-app", "ipad-27.0-banner", screen.Rect{X: 278, Y: 16, W: 1112, H: 132}},
		{"iPad, 18.5", "iPad Pro 11-inch (M4)", "18.5", "0", "ipad-18.5-app", "ipad-18.5-banner", screen.Rect{X: 278, Y: 16, W: 1112, H: 132}},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := notePhone(t, c.model, c.os, dinelyFront, noteTree(t, c.source), noteTree(t, c.board))
			p.turn = c.turn
			if c.turn != "0" { // a picture as wide as the tree
				var pic bytes.Buffer
				png.Encode(&pic, image.NewGray(image.Rect(0, 0, 12, 8)))
				p.png = pic.Bytes()
			}
			s, at := p.read(t, true, mayCapture)
			e := at[label]
			if s.App.ID != "test.nc.dinely" || s.NotificationList || e.ID != screen.NotificationID(northbankID) || e.Bounds != c.at {
				t.Errorf("app %q, NotificationList %v, banner %+v, want it at %+v", s.App.ID, s.NotificationList, e, c.at)
			}
			if _, ok := at["Order lunch"]; !ok || !strings.Contains(s.Render(), `ocr "Elsewhere"`) {
				t.Errorf("the app is missing:\n%s", s.Render())
			}
			// Without the screen's turn nothing tells where it is.
			if c.turn != "0" {
				p.now(func() { p.turn = "" })
				before := p.asked("GET /screenshot")
				if s, _ := p.read(t, true, mayCapture); !s.Unchecked || p.asked("GET /screenshot") != before {
					t.Errorf("without a place: Unchecked %v, %d pictures", s.Unchecked, p.asked("GET /screenshot")-before)
				}
			}
		})
	}
}

// When SpringBoard's short tree does not come, an iPhone's read keeps the
// app's elements, takes no picture, and says that it could not check.
func TestWDANotificationsUnknown(t *testing.T) {
	p := notePhone(t, "iPhone 16e", "18.5", dinelyFront, noteTree(t, "iphone-18.5-app"), noteTree(t, "iphone-18.5-board"))
	p.cardsFail = true
	s, at := p.read(t, true, mayCapture)
	if s.App.ID != "test.nc.dinely" || !s.Unchecked || s.NotificationList || at["Order lunch"].Bounds.Empty() || p.asked("GET /screenshot") != 0 || strings.Contains(s.Render(), "ocr ") {
		t.Errorf("NotificationList %v, %d pictures:\n%s", s.NotificationList, p.asked("GET /screenshot"), s.Render())
	}
	// It comes again.
	p.now(func() { p.cardsFail = false })
	s, _ = p.read(t, true, mayCapture)
	if s.NoPicture() || p.asked("GET /screenshot") != 1 || !strings.Contains(s.Render(), `ocr "Elsewhere"`) {
		t.Errorf("nothing over the app: NotificationList %v, %d pictures:\n%s", s.NotificationList, p.asked("GET /screenshot"), s.Render())
	}
}

// Under Notification Center, SpringBoard's whole tree may not come: the read
// is of SpringBoard and lists nothing of the app.
func TestWDANotificationCenterBare(t *testing.T) {
	defer func(w time.Duration) { wdaPinnedWait = w }(wdaPinnedWait)
	wdaPinnedWait = 300 * time.Millisecond
	p := notePhone(t, "iPhone 16e", "18.5", dinelyFront, noteTree(t, "iphone-18.5-app"), noteTree(t, "iphone-18.5-center"))
	p.wholeDelay = time.Second
	s, err := p.d.Observe(context.Background(), driver.ObserveOptions{OCR: true, MayCapture: mayCapture})
	if err != nil || s.App.ID != springBoard || !s.NotificationList || !s.Partial || len(s.Elements) != 0 || p.asked("GET /screenshot") != 0 {
		t.Errorf("%v, NotificationList %v:\n%s", err, s.NotificationList, s.Render())
	}
}

// An app whose tree is too slow to be read is checked for notifications too.
func TestWDANotificationsWithoutTree(t *testing.T) {
	for _, c := range []struct {
		board        string
		list         bool
		shots, notes int
	}{
		{"iphone-18.5-board", false, 1, 0},
		{"iphone-18.5-center", true, 0, 0},
		{"iphone-27.0-banner-landscape", false, 1, 1},
	} {
		p := notePhone(t, "iPhone 16e", "18.5", dinelyFront, noteTree(t, "iphone-18.5-app"), noteTree(t, c.board))
		p.d.trees.slower("test.nc.dinely", treeShallow, time.Now())
		s, _ := p.read(t, true, mayCapture)
		notes := 0
		for _, e := range s.Elements {
			if _, ok := screen.NotificationApp(e.ID); ok {
				notes++
			}
		}
		if !s.TreeTooSlow || s.NotificationList != c.list || p.asked("GET /screenshot") != c.shots || notes != c.notes {
			t.Errorf("%s: NotificationList %v, %d pictures, %d banners:\n%s", c.board, s.NotificationList, p.asked("GET /screenshot"), notes, s.Render())
		}
	}
}

// The app a banner names first, in capitals and with any language's comma.
func TestWDABannerApp(t *testing.T) {
	d := &WDADevice{appsFn: func(context.Context) ([]driver.App, error) {
		return []driver.App{{ID: "a", Name: "Foo"}, {ID: "b", Name: "Foo, Inc"}, {ID: "c", Name: "Twin"}, {ID: "d", Name: "Twin"},
			{ID: "e", Name: "微信", Aliases: []string{"WeChat"}}, {ID: "f", Name: "Café"}}, nil
	}}
	for label, want := range map[string]string{
		"FOO, now, Hi": "a", "FOO, INC, now, Hi": "b", "TWIN, now, Hi": "", "微信，现在，你好": "e", "WECHAT، Hi": "e",
		"CAFÉ, now": "f", "Food, now": "", "Foo": "", "": "", "Bar, now": "",
	} {
		if got := d.bannerApp(context.Background(), label); got != want {
			t.Errorf("%q: %q, want %q", label, got, want)
		}
	}
}

// The log of a slow read says what SpringBoard's tree took of it.
func TestWDASlowReadSaysBoard(t *testing.T) {
	var log bytes.Buffer
	d := &WDADevice{log: slog.New(slog.NewTextHandler(&log, nil))}
	d.noteSlowRead(time.Now().Add(-2*slowRead), wdaTimes{}, &wdaNode{board: 1500 * time.Millisecond}, false)
	if !strings.Contains(log.String(), "board=1.5s") {
		t.Error(log.String())
	}
}

const dinelyID = "test.nc.dinely"

// asks refuses the app id and keeps which apps it was asked about.
func asks(refused string, asked *[]string) func(*screen.Screen) bool {
	return func(s *screen.Screen) bool {
		*asked = append(*asked, s.App.ID)
		return s.App.ID != refused && s.App.ID != "" && !s.Locked && !s.NoPicture()
	}
}

// With something of SpringBoard's over an app on an iPhone held upright,
// WebDriverAgent names SpringBoard, but the read is of the app: a blocked one
// is not pictured, whoever's notification is over it. A banner comes with the
// app's elements; under an alert or Control Center SpringBoard's stay.
func TestWDAAppBeneath(t *testing.T) {
	for _, c := range []struct {
		name, model, os, board, app string
		banner                      bool
		lists                       string
	}{
		{"a banner, 27.0", "iPhone 17", "27.0", "iphone-27.0-banner", "iphone-27.0-app", true, "Order lunch"},
		{"a banner, 18.5", "iPhone 16e", "18.5", "iphone-18.5-banner", "iphone-18.5-app", true, "Order lunch"},
		{"an alert, 27.0", "iPhone 17", "27.0", "iphone-27.0-alert", "iphone-27.0-app", false, "Allow"},
		{"an alert, 18.5", "iPhone 16e", "18.5", "iphone-18.5-alert", "iphone-18.5-app", false, "Allow"},
		{"Control Center, 27.0", "iPhone 17", "27.0", "iphone-27.0-control", "iphone-27.0-app", false, "Add Controls"},
	} {
		t.Run(c.name, func(t *testing.T) {
			phone := func() *windowPad {
				p := notePhone(t, c.model, c.os, frontBoard, noteTree(t, c.board), noteTree(t, c.board))
				p.trees = map[string]string{dinelyID: noteTree(t, c.app)}
				return p
			}
			p := phone()
			var asked []string
			s, _ := p.read(t, true, asks(dinelyID, &asked))
			if s.App.ID != dinelyID || s.App.Name != "Dinely" || p.asked("GET /screenshot") != 0 || strings.Contains(s.Render(), "ocr ") {
				t.Errorf("blocked: %+v, %d pictures:\n%s", s.App, p.asked("GET /screenshot"), s.Render())
			}
			if len(asked) == 0 || slices.ContainsFunc(asked, func(id string) bool { return id != dinelyID }) {
				t.Errorf("asked about %q", asked)
			}
			// Without a tree too.
			p = phone()
			p.d.trees.slower(springBoard, treeShallow, time.Now())
			asked = nil
			if s, _ = p.read(t, true, asks(dinelyID, &asked)); s.App.ID != dinelyID || p.asked("GET /screenshot") != 0 || len(asked) == 0 || asked[0] != dinelyID {
				t.Errorf("without a tree: %+v, asked about %q, %d pictures", s.App, asked, p.asked("GET /screenshot"))
			}

			p = phone()
			s, at := p.read(t, true, asks("", &asked))
			if at[c.lists].Bounds.Empty() || s.NoPicture() || s.SystemInFront == c.banner || p.asked("GET /screenshot") != 1 || !strings.Contains(s.Render(), `ocr "Elsewhere"`) {
				t.Errorf("allowed: SystemInFront %v, NoPicture %v, %d pictures:\n%s", s.SystemInFront, s.NoPicture(), p.asked("GET /screenshot"), s.Render())
			}
			notes := 0
			for _, e := range s.Elements {
				if app, ok := screen.NotificationApp(e.ID); ok && app == "test.nc.chatter" && !e.Bounds.Empty() {
					notes++
				}
			}
			if notes == 1 != c.banner {
				t.Errorf("%d banners:\n%s", notes, s.Render())
			}
		})
	}
}

// The app under a banner is known when its tree does not come: the read names
// it and lists the banner alone.
func TestWDAAppBeneathBare(t *testing.T) {
	p := notePhone(t, "iPhone 17", "27.0", frontBoard, noteTree(t, "iphone-27.0-banner"), noteTree(t, "iphone-27.0-banner"))
	p.trees, p.notInFront = map[string]string{dinelyID: noteTree(t, "iphone-27.0-app")}, true
	s, _ := p.read(t, true, mayCapture)
	if s.App.ID != dinelyID || !s.Partial || len(s.Elements) != 1 || p.asked("GET /screenshot") != 0 {
		t.Errorf("%d pictures:\n%s", p.asked("GET /screenshot"), s.Render())
	}
}

// The home screen, with a banner or an alert over it too, is pictured.
func TestWDAHomeInFront(t *testing.T) {
	for _, c := range []struct{ model, os, board string }{
		{"iPhone 17", "27.0", "iphone-27.0-home"},
		{"iPhone 16e", "18.5", "iphone-18.5-home"},
		{"iPhone 17", "27.0", "iphone-27.0-banner-home"},
		{"iPhone 17", "27.0", "iphone-27.0-alert-home"},
		{"iPhone 16e", "18.5", "iphone-18.5-alert-home"},
	} {
		p := notePhone(t, c.model, c.os, frontBoard, noteTree(t, c.board), noteTree(t, c.board))
		s, _ := p.read(t, true, mayCapture)
		if s.App != (screen.App{ID: springBoard, Name: "Home Screen"}) || s.NoPicture() || s.SystemInFront || p.asked("GET /screenshot") != 1 || !strings.Contains(s.Render(), `ocr "Elsewhere"`) {
			t.Errorf("%s: NoPicture %v, %d pictures:\n%s", c.board, s.NoPicture(), p.asked("GET /screenshot"), s.Render())
		}
	}
}

// Where SpringBoard's tree does not tell what is in front, nothing is pictured:
// in the app switcher, and while an app goes. That is asked again: the home
// screen a moment later is pictured.
func TestWDAFrontUnclear(t *testing.T) {
	for _, c := range []struct{ model, os, board, then string }{
		{"iPhone 17", "27.0", "iphone-27.0-switcher", ""},
		{"iPhone 16e", "18.5", "iphone-18.5-switcher", ""},
		{"iPhone 17", "27.0", "iphone-27.0-leaving", ""},
		{"iPhone 17", "27.0", "iphone-27.0-leaving", "iphone-27.0-home"},
		{"iPhone 16e", "18.5", "iphone-18.5-leaving", "iphone-18.5-home"},
	} {
		p := notePhone(t, c.model, c.os, frontBoard, noteTree(t, c.board), noteTree(t, c.board))
		if c.then != "" {
			p.cards = noteTree(t, c.then)
		}
		var asked []string
		s, _ := p.read(t, true, asks("", &asked))
		want := 0
		if c.then != "" {
			want = 1
		}
		if s.App.ID != springBoard || s.Unchecked == (c.then != "") || p.asked("GET /screenshot") != want || strings.Contains(s.Render(), "ocr ") != (want > 0) {
			t.Errorf("%s, then %q: Unchecked %v, %d pictures:\n%s", c.board, c.then, s.Unchecked, p.asked("GET /screenshot"), s.Render())
		}
	}
}

// The card of the app before stays a while beside the screen: the one on it
// tells. Two that show in part, as while one app gives way to the other, do
// not, nor does one that fills the screen's size but not the screen.
func TestWDACardBeside(t *testing.T) {
	beside := noteTree(t, "iphone-27.0-card-beside")
	for _, c := range []struct {
		name, board string
		unchecked   bool
	}{
		{"beside", beside, false},
		{"both in part", boardTree(card(northbankID, "Northbank", wdaRect{-500, 0, 834, 1210}, false), card(dinelyID, "Dinely", wdaRect{358, 0, 834, 1210}, false)), true},
		{"half way off", boardTree(card(dinelyID, "Dinely", wdaRect{400, 0, 834, 1210}, false)), true},
	} {
		p := notePhone(t, "iPhone 17", "27.0", dinelyFront, noteTree(t, "iphone-27.0-app"), c.board)
		s, _ := p.read(t, true, mayCapture)
		if s.App.ID != dinelyID || s.Unchecked != c.unchecked || (p.asked("GET /screenshot") == 1) == c.unchecked {
			t.Errorf("%s: Unchecked %v, %d pictures:\n%s", c.name, s.Unchecked, p.asked("GET /screenshot"), s.Render())
		}
	}
	// It goes, or comes, while the picture is taken: the screen may have been
	// sliding.
	board := noteTree(t, "iphone-27.0-board")
	for _, c := range [][2]string{{beside, board}, {board, beside}} {
		p := notePhone(t, "iPhone 17", "27.0", dinelyFront, noteTree(t, "iphone-27.0-app"), c[0])
		p.onShot = func() { p.cards = c[1] }
		if s, _ := p.read(t, true, mayCapture); strings.Contains(s.Render(), "ocr ") {
			t.Errorf("the card came or went with the picture:\n%s", s.Render())
		}
	}
}

// An app whose card lies beside the screen may still be sliding off it: one that
// may not be captured leaves the read Unchecked, so that nothing pictures the
// screen, without a tree and before a slow one too.
func TestWDACardBesideBlocked(t *testing.T) {
	treeTimes(t, 400*time.Millisecond, 5*time.Second)
	beside := noteTree(t, "iphone-27.0-card-beside")
	home := treeJSON(treeNode("Application", "", "", 0, 0, 834, 1210,
		treeNode("Window", "", "", 0, 0, 834, 1210, treeNode("Icon", "Maps", "Maps", 100, 200, 68, 90)),
		treeNode("Window", "SBSwitcherWindow:Main", "", 0, 0, 834, 1210, card(northbankID, "Northbank", wdaRect{-900, 0, 834, 1210}, false))))
	for _, c := range []struct {
		name, front, source, board, app string
		way                             string
	}{
		{"with a tree", dinelyFront, noteTree(t, "iphone-27.0-app"), beside, dinelyID, ""},
		{"no OCR asked for", dinelyFront, noteTree(t, "iphone-27.0-app"), beside, dinelyID, "plain"},
		{"without a tree", dinelyFront, noteTree(t, "iphone-27.0-app"), beside, dinelyID, "none"},
		{"before a slow tree", dinelyFront, noteTree(t, "iphone-27.0-app"), beside, dinelyID, "slow"},
		{"the home screen", frontBoard, home, home, springBoard, ""},
	} {
		for _, refused := range []string{northbankID, ""} {
			p := notePhone(t, "iPhone 17", "27.0", c.front, c.source, c.board)
			hold := make(chan struct{})
			switch c.way {
			case "none":
				p.d.trees.slower(dinelyID, treeShallow, time.Now())
			case "slow":
				p.d.trees.slower(dinelyID, treeFull, time.Now())
				p.treeHold = hold
			}
			var asked []string
			s, _ := p.read(t, c.way != "plain", asks(refused, &asked))
			close(hold)
			pictures, text, unchecked := 1, true, false
			if refused != "" {
				pictures, text, unchecked = 0, false, true
			}
			switch c.way {
			case "plain":
				pictures, text = 0, false
			case "slow":
				unchecked = true // the tree did not come
			}
			if s.App.ID != c.app || s.Unchecked != unchecked || p.asked("GET /screenshot") != pictures || strings.Contains(s.Render(), "ocr ") != text || !slices.Contains(asked, northbankID) {
				t.Errorf("%s, refused %q: Unchecked %v, %d pictures, asked about %q:\n%s", c.name, refused, s.Unchecked, p.asked("GET /screenshot"), asked, s.Render())
			}
		}
	}
	// With no word on what may be captured: as ever.
	p := notePhone(t, "iPhone 17", "27.0", dinelyFront, noteTree(t, "iphone-27.0-app"), beside)
	if s, _ := p.read(t, true, nil); s.Unchecked || !strings.Contains(s.Render(), "ocr ") {
		t.Errorf("any capture: Unchecked %v:\n%s", s.Unchecked, s.Render())
	}
}

// The app whose tree came went meanwhile: the read is of what is in front. An
// app WebDriverAgent goes on naming, though it has no card, is not pictured.
func TestWDAFrontGone(t *testing.T) {
	home := noteTree(t, "iphone-27.0-home")
	for _, c := range []struct {
		name, then, board, app string
		unchecked              bool
	}{
		{"the home screen", frontBoard, home, springBoard, false},
		{"still named", dinelyFront, home, dinelyID, true},
		{"another app", `{"bundleId":"com.bank.app","name":"","pid":3}`, boardTree(card(bankID, "Bank", wdaRect{0, 0, 834, 1210}, false)), bankID, false},
	} {
		p := notePhone(t, "iPhone 17", "27.0", dinelyFront, noteTree(t, "iphone-27.0-app"), c.board)
		p.appThen, p.trees = c.then, map[string]string{bankID: appTree("Bank", 402, 874)}
		var asked []string
		s, _ := p.read(t, true, asks(bankID, &asked))
		pictures := 0
		if c.app == springBoard {
			pictures = 1
		}
		if s.App.ID != c.app || s.Unchecked != c.unchecked || p.asked("GET /screenshot") != pictures {
			t.Errorf("%s: Unchecked %v, %d pictures:\n%s", c.name, s.Unchecked, p.asked("GET /screenshot"), s.Render())
		}
	}
}

// What changes on the screen while OCR's picture is taken may be in it: its
// text is left out, on iPhones and iPads.
func TestWDAPictureChecked(t *testing.T) {
	for _, dev := range []struct{ model, os, app, board, banner, center string }{
		{"iPhone 16e", "18.5", "iphone-18.5-app", "iphone-18.5-board", "iphone-18.5-banner", "iphone-18.5-center"},
		{"iPad Pro 11-inch (M4)", "18.5", "ipad-18.5-app", "", "ipad-18.5-banner", "ipad-18.5-center"},
	} {
		board := boardTree(card(dinelyID, "Dinely", wdaRect{0, 0, 834, 1210}, false))
		if dev.board != "" {
			board = noteTree(t, dev.board)
		}
		for _, c := range []struct {
			name, after string
			text        bool
		}{
			{"nothing", board, true},
			{"a banner", noteTree(t, dev.banner), false},
			{"Notification Center", noteTree(t, dev.center), false},
			{"Notification Center, empty", strings.Replace(board, `"children":[`, `"children":[{"type":"Window","rawIdentifier":"SBCoverSheetWindow","rect":{"x":0,"y":0,"width":390,"height":844}},`, 1), false},
			{"another app", boardTree(card(bankID, "Bank", wdaRect{0, 0, 834, 1210}, false)), false},
			{"no answer", "{", false},
		} {
			p := notePhone(t, dev.model, dev.os, dinelyFront, noteTree(t, dev.app), board)
			p.onShot = func() { p.cards = c.after }
			s, at := p.read(t, true, mayCapture)
			if p.asked("GET /screenshot") != 1 || strings.Contains(s.Render(), "ocr ") != c.text || at["Order lunch"].Bounds.Empty() {
				t.Errorf("%s, %s: %d pictures:\n%s", dev.model, c.name, p.asked("GET /screenshot"), s.Render())
			}
			// With no word on what may be captured, too.
			p.now(func() { p.cards = board })
			if s, _ = p.read(t, true, nil); strings.Contains(s.Render(), "ocr ") != c.text {
				t.Errorf("%s, %s, any capture:\n%s", dev.model, c.name, s.Render())
			}
		}
		// A banner that went.
		p := notePhone(t, dev.model, dev.os, dinelyFront, noteTree(t, dev.app), noteTree(t, dev.banner))
		p.trees = map[string]string{dinelyID: noteTree(t, dev.app)}
		p.onShot = func() { p.cards = board }
		if s, _ := p.read(t, true, mayCapture); strings.Contains(s.Render(), "ocr ") {
			t.Errorf("%s, a banner that went:\n%s", dev.model, s.Render())
		}
	}
}

// While the phone builds a tree a read gave up on, it answers nothing: the
// read asks for nothing more, holds up no input and answers at once.
func TestWDABusyPhoneNotAsked(t *testing.T) {
	treeTimes(t, 200*time.Millisecond, 5*time.Second)
	p := notePhone(t, "iPhone 17", "27.0", dinelyFront, noteTree(t, "iphone-27.0-app"), noteTree(t, "iphone-27.0-board"))
	hold := make(chan struct{})
	p.sourceHold = hold
	defer close(hold)
	start := time.Now()
	s, _ := p.read(t, true, mayCapture)
	took := time.Since(start)
	if !s.TreeTooSlow || !s.Unchecked || p.asked("GET /screenshot") != 0 || took > 900*time.Millisecond {
		t.Errorf("the read took %v, Unchecked %v, %d pictures", took, s.Unchecked, p.asked("GET /screenshot"))
	}
	if n := p.asked("POST /appium/settings"); n != 1 {
		t.Errorf("%d settings, want the session's own", n)
	}
	// Nor does a read of the app without a tree wait long.
	p.d.trees.slower(dinelyID, treeShallow, time.Now())
	start = time.Now()
	s, _ = p.read(t, true, mayCapture)
	if took := time.Since(start); !s.Unchecked || took > wdaBusyWait+500*time.Millisecond || p.asked("POST /appium/settings") != 1 {
		t.Errorf("without a tree: the read took %v, Unchecked %v", took, s.Unchecked)
	}
}

// The text of an app whose tree is slow is read before the tree: when that
// does not come, the read has it, and says that nothing is known of the screen
// now.
func TestWDASlowAppTextFirst(t *testing.T) {
	treeTimes(t, 400*time.Millisecond, 5*time.Second)
	board := noteTree(t, "iphone-27.0-board")
	for _, c := range []struct {
		name, before, after string
		refused             string
		shots               int
		text                bool
	}{
		{"nothing over it", board, board, "", 1, true},
		{"a blocked app", board, board, dinelyID, 0, false},
		{"Notification Center", noteTree(t, "iphone-27.0-stack"), "", "", 0, false},
		{"a banner after the picture", board, noteTree(t, "iphone-27.0-banner"), "", 1, false},
	} {
		p := notePhone(t, "iPhone 17", "27.0", dinelyFront, noteTree(t, "iphone-27.0-app"), c.before)
		hold := make(chan struct{})
		p.onShot = func() { p.cards = c.after }
		p.treeHold = hold
		p.d.trees.slower(dinelyID, treeFull, time.Now())
		if c.text {
			// Its time as a slow app is over.
			p.d.trees.slow[dinelyID] = slowTree{level: treeShallow, until: time.Now()}
		}
		var asked []string
		s, _ := p.read(t, true, asks(c.refused, &asked))
		if !s.TreeTooSlow || !s.Unchecked || p.asked("GET /screenshot") != c.shots || strings.Contains(s.Render(), "ocr ") != c.text || s.TextEarlier != c.text {
			t.Errorf("%s: Unchecked %v, %d pictures:\n%s", c.name, s.Unchecked, p.asked("GET /screenshot"), s.Render())
		}
		close(hold)
	}
	// Its trees come again: the read is as ever, and then asks for no text
	// first.
	p := notePhone(t, "iPhone 17", "27.0", dinelyFront, noteTree(t, "iphone-27.0-app"), board)
	p.d.trees.slower(dinelyID, treeFull, time.Now())
	if s, at := p.read(t, true, mayCapture); s.TreeTooSlow || s.NoPicture() || s.TextEarlier || !s.Partial || at["Order lunch"].Bounds.Empty() || !strings.Contains(s.Render(), `ocr "Elsewhere"`) {
		t.Errorf("with its tree:\n%s", s.Render())
	}
	p.d.trees.slow = nil
	p.read(t, true, mayCapture)
	before := p.asked("GET /source")
	if p.read(t, true, mayCapture); p.asked("GET /source") != before+3 || p.d.trees.wasSlow("") {
		t.Errorf("%d trees for a read of an app that is slow no more", p.asked("GET /source")-before)
	}
}

// An app's tree is slow by its own time, not by SpringBoard's beside it.
func TestWDASlowByItsOwnTree(t *testing.T) {
	treeTimes(t, 5*time.Second, 150*time.Millisecond)
	p := notePhone(t, "iPhone 17", "27.0", dinelyFront, noteTree(t, "iphone-27.0-app"), noteTree(t, "iphone-27.0-board"))
	p.cardDelay = 250 * time.Millisecond
	p.read(t, false, mayCapture)
	if l := p.d.trees.level(dinelyID, time.Now()); l != treeFull {
		t.Errorf("SpringBoard's tree took long: level %v", l)
	}
	// Nor when the read gave up on SpringBoard's.
	wdaTreeWait = 100 * time.Millisecond
	s, err := p.d.Observe(context.Background(), driver.ObserveOptions{MayCapture: mayCapture})
	if l := p.d.trees.level(dinelyID, time.Now()); err != nil || l != treeFull || !s.TreeTooSlow {
		t.Errorf("given up on SpringBoard's: level %v: %v", l, err)
	}
	time.Sleep(300 * time.Millisecond)
	wdaTreeWait = 5 * time.Second
	p.now(func() { p.cardDelay = 0 })
	p.sourceDelay = 200 * time.Millisecond
	p.read(t, false, mayCapture)
	if l := p.d.trees.level(dinelyID, time.Now()); l != treeShallow {
		t.Errorf("its own took long: level %v", l)
	}
}

// Text typed in an app under a banner goes in its field.
func TestWDATypeUnderBanner(t *testing.T) {
	p := notePhone(t, "iPhone 17", "27.0", frontBoard, noteTree(t, "iphone-27.0-banner"), noteTree(t, "iphone-27.0-banner"))
	p.trees = map[string]string{dinelyID: noteTree(t, "iphone-27.0-app")}
	p.read(t, false, mayCapture)
	if err := p.d.Type(context.Background(), "hi", driver.TypeOptions{}); err != nil || !slices.Equal(p.focusIn, []string{dinelyID}) {
		t.Errorf("%v, looked in %q", err, p.focusIn)
	}
	p.now(func() { p.source, p.cards = noteTree(t, "iphone-27.0-alert"), noteTree(t, "iphone-27.0-alert") })
	p.read(t, false, mayCapture)
	if err := p.d.Type(context.Background(), "hi", driver.TypeOptions{}); err != nil || p.focusIn[1] == dinelyID {
		t.Errorf("under an alert: %v, looked in %q", err, p.focusIn)
	}
}

// A read whose cards do not tell says so in the log once a minute, by shapes
// alone: the log goes into people's feedback.
func TestWDAUnclearLogged(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, nil))
	p := notePhone(t, "iPhone 17", "26.5", frontBoard, noteTree(t, "iphone-27.0-switcher"), noteTree(t, "iphone-27.0-switcher"))
	p.d.log = log
	lines := func() int { return strings.Count(buf.String(), "do not tell") }
	p.read(t, true, mayCapture)
	p.read(t, true, mayCapture)
	out := buf.String()
	if lines() != 1 || !strings.Contains(out, "ios=26.5") || !strings.Contains(out, "cards=4") || !strings.Contains(out, "269x584 at -4,136 of 402x874") ||
		!strings.Contains(out, "icons=false") || !strings.Contains(out, "alert=false") || !strings.Contains(out, "banners=0") {
		t.Errorf("%d lines: %s", lines(), out)
	}
	p.d.unclear.logged = time.Now().Add(-unclearEvery)
	p.d.trees.slower(springBoard, treeShallow, time.Now()) // without a tree too
	p.read(t, true, mayCapture)
	if out = buf.String(); lines() != 2 || !strings.Contains(out, "times=2") {
		t.Errorf("a minute later: %s", out)
	}
	// An app named that has no card.
	p = notePhone(t, "iPhone 17", "26.5", dinelyFront, noteTree(t, "iphone-27.0-app"), noteTree(t, "iphone-27.0-alert-home"))
	p.d.log = log
	p.read(t, true, mayCapture)
	if out = buf.String(); lines() != 3 || !strings.Contains(out, "app_named=true") || !strings.Contains(out, "alert=true") {
		t.Errorf("an app without a card: %s", out)
	}
	for _, name := range []string{"dinely", "northbank", "chatter", "slowly", "test.nc", "photo", "delete"} {
		if strings.Contains(strings.ToLower(out), name) {
			t.Errorf("the log says %q: %s", name, out)
		}
	}
	// What the cards tell is not logged.
	buf.Reset()
	p = notePhone(t, "iPhone 17", "26.5", frontBoard, noteTree(t, "iphone-27.0-banner"), noteTree(t, "iphone-27.0-banner"))
	p.trees, p.d.log = map[string]string{dinelyID: noteTree(t, "iphone-27.0-app")}, log
	if p.read(t, true, mayCapture); lines() != 0 {
		t.Errorf("logged: %s", buf.String())
	}
}

// Text read before the tree is of the unlocked phone: once the phone has
// locked, at any time while the read waited, or lockdown does not say, none of
// it is listed.
func TestWDAEarlyTextNotOnceLocked(t *testing.T) {
	treeTimes(t, 400*time.Millisecond, 5*time.Second)
	for _, c := range []struct {
		name, after  string
		from         time.Duration // when the phone locks, after the picture; < 0: never
		fails        bool          // lockdown does not answer from then on
		locked, text bool
	}{
		{"unlocked", "iphone-27.0-board", -1, false, false, true},
		{"locked at once", "iphone-27.0-board", 0, false, true, false},
		{"locked at once, the text not checked", "iphone-27.0-banner", 0, false, true, false},
		{"locked while it waited", "iphone-27.0-board", 200 * time.Millisecond, false, true, false},
		{"lockdown does not say", "iphone-27.0-board", 200 * time.Millisecond, true, false, false},
	} {
		p := notePhone(t, "iPhone 17", "27.0", dinelyFront, noteTree(t, "iphone-27.0-app"), noteTree(t, "iphone-27.0-board"))
		hold := make(chan struct{})
		p.treeHold = hold
		var shot atomic.Int64
		p.onShot = func() { p.cards = noteTree(t, c.after); shot.Store(time.Now().UnixNano()) }
		p.d.entry.DeviceID = 1
		p.d.lockdownFn = func(ctx context.Context) (bool, error) {
			at := shot.Load()
			if at == 0 || c.from < 0 || time.Since(time.Unix(0, at)) < c.from {
				return false, nil
			}
			if c.fails {
				<-ctx.Done()
				return false, ctx.Err()
			}
			return true, nil
		}
		p.d.trees.slower(dinelyID, treeFull, time.Now())
		s, err := p.d.Observe(context.Background(), driver.ObserveOptions{OCR: true, MayCapture: mayCapture})
		close(hold)
		if err != nil {
			t.Fatal(err)
		}
		if text := strings.Contains(s.Render(), "ocr "); s.Locked != c.locked || text != c.text || s.TextEarlier != c.text {
			t.Errorf("%s: locked %v, TextEarlier %v:\n%s", c.name, s.Locked, s.TextEarlier, s.Render())
		}
	}
}

// An app whose own tree calls it something else than its card, in its own
// language for one: its tree is asked for once more in two reads, to make sure
// it is its, and not again. A tree of another name is not taken for it.
func TestWDAOtherLabel(t *testing.T) {
	for _, dev := range []struct{ model, os, app string }{{"iPhone 16e", "18.5", "iphone-18.5-app"}, {"iPad Pro 11-inch (M4)", "18.5", "ipad-18.5-app"}} {
		named := func(name string) string {
			return strings.Replace(noteTree(t, dev.app), `"label":"Dinely"`, `"label":"`+name+`"`, 1)
		}
		p := notePhone(t, dev.model, dev.os, dinelyFront, named("Dîner"), boardTree(card(dinelyID, "Dinely", wdaRect{0, 0, 834, 1210}, false)))
		p.trees = map[string]string{dinelyID: named("Dîner")}
		for i, want := range []int{3, 3, 2, 2} {
			before := p.asked("GET /source")
			s, at := p.read(t, false, mayCapture)
			if n := p.asked("GET /source") - before; n != want || s.App.ID != dinelyID || s.NoPicture() || at["Order lunch"].Bounds.Empty() {
				t.Errorf("%s, read %d: %d trees, want %d:\n%s", dev.model, i, n, want, s.Render())
			}
		}
		// The phone built another app's tree just before this one came.
		p.now(func() {
			p.source = strings.ReplaceAll(named("Northbank"), "Order lunch", "Balance")
		})
		if s, at := p.read(t, false, mayCapture); s.App.ID != dinelyID || at["Balance"].Label != "" || at["Order lunch"].Bounds.Empty() {
			t.Errorf("%s, another app's tree:\n%s", dev.model, s.Render())
		}
	}
}

// A picture for OCR that fails, or whose text does, is logged once a minute,
// with nothing it shows, and is no change of the screen. The read says that the
// text is missing.
func TestWDAUnreadLogged(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, nil))
	board := noteTree(t, "iphone-27.0-board")
	for _, c := range []struct {
		name    string
		breaks  func(*windowPad)
		says    string
		missing bool
	}{
		{"the picture", func(p *windowPad) { p.png = nil }, `failed="the picture"`, true},
		{"its text", func(p *windowPad) {
			p.d.recognize = func([]byte) ([]ocrLine, error) { return nil, errors.New("the recognizer is gone") }
		}, `failed="its text"`, true},
		{"none found", func(p *windowPad) { p.d.recognize = func([]byte) ([]ocrLine, error) { return nil, nil } }, `failed="its text"`, false},
		{"no recognizer", func(p *windowPad) {
			p.d.recognize = func([]byte) ([]ocrLine, error) { return nil, fmt.Errorf("none: %w", driver.ErrUnsupported) }
		}, "", false},
	} {
		for _, slow := range []bool{false, true} { // without a tree too
			buf.Reset()
			p := notePhone(t, "iPhone 17", "27.0", dinelyFront, noteTree(t, "iphone-27.0-app"), board)
			p.d.log = log
			c.breaks(p)
			if slow {
				p.d.trees.slower(dinelyID, treeShallow, time.Now())
			}
			s, _ := p.read(t, true, mayCapture)
			p.read(t, true, mayCapture)
			out := buf.String()
			if n := strings.Count(out, "gave no text"); n > 1 || (n == 1) != (c.says != "") || !strings.Contains(out, c.says) || strings.Contains(out, "screen changed") {
				t.Errorf("%s, slow %v: %d lines: %s", c.name, slow, n, out)
			}
			if s.TextMissing != c.missing || s.NoPicture() || slow && strings.Contains(s.Header(), "OCR text only") == c.missing {
				t.Errorf("%s, slow %v: TextMissing %v, NoPicture %v, %s", c.name, slow, s.TextMissing, s.NoPicture(), s.Header())
			}
			if strings.Contains(out, "Dinely") || strings.Contains(out, "lunch") {
				t.Errorf("%s: the log says what shows: %s", c.name, out)
			}
		}
	}
	// The screen changed around the picture: missing too, and not a failure.
	buf.Reset()
	p := notePhone(t, "iPhone 17", "27.0", dinelyFront, noteTree(t, "iphone-27.0-app"), board)
	p.d.log = log
	p.onShot = func() { p.cards = noteTree(t, "iphone-27.0-banner") }
	if s, _ := p.read(t, true, mayCapture); !s.TextMissing || strings.Contains(buf.String(), "gave no text") || !strings.Contains(buf.String(), "screen changed") {
		t.Errorf("changed: TextMissing %v: %s", s.TextMissing, buf.String())
	}
	// Not where no picture may be taken.
	if s, _ := p.read(t, true, refuse); s.TextMissing {
		t.Error("a refused picture's text is said to be missing")
	}
	// Before a slow tree.
	treeTimes(t, 300*time.Millisecond, 5*time.Second)
	buf.Reset()
	p = notePhone(t, "iPhone 17", "27.0", dinelyFront, noteTree(t, "iphone-27.0-app"), board)
	p.d.log, p.png = log, nil
	p.d.trees.slower(dinelyID, treeFull, time.Now())
	if p.read(t, true, mayCapture); !strings.Contains(buf.String(), `failed="the picture"`) {
		t.Errorf("before a slow tree: %s", buf.String())
	}
}

// Once, another app's tree came for this one, as it left just then. Its label
// is not taken for this app's: a tree of that app is never listed under it.
func TestWDALabelNotLearntFromAnother(t *testing.T) {
	for _, dev := range []struct{ model, os, app string }{{"iPhone 16e", "18.5", "iphone-18.5-app"}, {"iPad Pro 11-inch (M4)", "18.5", "ipad-18.5-app"}} {
		named := func(name string) string {
			return strings.Replace(noteTree(t, dev.app), `"label":"Dinely"`, `"label":"`+name+`"`, 1)
		}
		for _, c := range []struct {
			name, other string
			times       int
		}{
			{"an app not known, once", "Banque", 1},
			{"a known app, again and again", "Northbank", 3},
			{"in another case", "NORTHBANK", 3},
		} {
			bank := strings.ReplaceAll(named(c.other), "Order lunch", "Balance")
			p := notePhone(t, dev.model, dev.os, dinelyFront, bank, boardTree(card(dinelyID, "Dinely", wdaRect{0, 0, 834, 1210}, false)))
			p.trees = map[string]string{dinelyID: bank}
			for range c.times {
				p.read(t, false, mayCapture)
			}
			// Dinely's own tree again, under another name than its card's, and
			// the other app's between.
			for i, own := range []string{"Dinely", "Dîner", "Dîner", "Dinely"} {
				p.now(func() { p.trees = map[string]string{dinelyID: named(own)} })
				if s, at := p.read(t, false, mayCapture); s.App.ID != dinelyID || at["Balance"].Label != "" || at["Order lunch"].Bounds.Empty() {
					t.Errorf("%s, %s, read %d lists the other app:\n%s", dev.model, c.name, i, s.Render())
				}
			}
		}
	}
}

// A label counts from the second read that learnt it, and another starts over.
func TestWDALabelLearnt(t *testing.T) {
	ctx := context.Background()
	d := &WDADevice{appsFn: func(context.Context) ([]driver.App, error) {
		return []driver.App{{ID: "a", Name: "Dinely"}, {ID: "b", Name: "Northbank", Aliases: []string{"Banque"}}}, nil
	}}
	learn := func(id, label string, want bool) {
		t.Helper()
		if d.learnLabel(ctx, id, label); d.labels.is(id, label) != want {
			t.Errorf("%s as %q: %v, want %v", id, label, !want, want)
		}
	}
	d.reads.Add(1)
	learn("a", "Dîner", false)
	learn("a", "Dîner", false) // the same read
	d.reads.Add(1)
	learn("a", "Dîner", true)
	learn("a", "Souper", false)
	if d.labels.is("a", "Dîner") {
		t.Error("the label before is still taken")
	}
	d.reads.Add(1)
	learn("a", "Souper", true)
	for range 3 { // another app's name, alias or label
		d.reads.Add(1)
		learn("a", "banque", false)
		learn("b", "Souper", false)
	}
	if !d.labels.is("a", "Souper") {
		t.Error("another app's name took the label away")
	}
	d.appsFn = func(context.Context) ([]driver.App, error) { return nil, errors.New("no list") }
	for range 3 {
		d.reads.Add(1)
		learn("c", "Autre", false)
	}
}
