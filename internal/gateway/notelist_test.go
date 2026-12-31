package gateway

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/DIYgod/pinky/internal/demo"
	"github.com/DIYgod/pinky/internal/recording"
	"github.com/DIYgod/pinky/internal/screen"
)

// The phone's list of notifications in front (screen.Screen.NotificationList).

// openList makes the phone's reads show the list of notifications while on
// is set: Google Wallet's, which is blocked, and Chatter's, at a line's size.
// With unchecked, the driver could not check instead (screen.Screen.Unchecked).
func openList(hd *hookDev, on *atomic.Bool, unchecked bool) {
	hd.setObserve(func(s *screen.Screen) {
		if !on.Load() {
			return
		}
		s.NotificationList, s.Unchecked = !unchecked, unchecked
		s.Elements = []screen.Element{
			{Role: screen.RoleButton, Label: "Google Wallet, now, Card charged, €12.00", Source: screen.SourceTree, Bounds: screen.Rect{X: 30, Y: 600, W: 420, H: 44}},
			{Role: screen.RoleButton, Label: "Chatter, now, Sam, Saturday?", Source: screen.SourceTree, Bounds: screen.Rect{X: 30, Y: 850, W: 420, H: 44}},
		}
	})
}

// With the list in front, over an app the read names, the agent reads what
// may be read of it and gets no screenshot, and history keeps none.
func TestNotificationListNoPicture(t *testing.T) {
	for _, unchecked := range []bool{false, true} {
		noPictureOf(t, unchecked, noShotMessage(unchecked))
	}
}

// noShotMessage is what the agent is told instead of a screenshot.
func noShotMessage(unchecked bool) string {
	if unchecked {
		return "No screenshot: Pinky could not check yet"
	}
	return "No screenshot: the phone's notifications are open"
}

func noPictureOf(t *testing.T, unchecked bool, message string) {
	t.Helper()
	g, hd, dir := shotGateway(t)
	var on atomic.Bool
	var shots atomic.Int32
	openList(hd, &on, unchecked)
	ctx := context.Background()
	s, _ := connect(t, g, "Order lunch")
	mustStatus(t, s.Act(ctx, Call{}, Action{Tool: "launch", App: "Dinely"}), StatusSettled)
	g.Flush()
	mustStatus(t, s.Observe(ctx, ObserveRequest{}), StatusSettled)
	g.Flush()
	files := len(mediaFiles(dir))
	hd.setShot(func() { shots.Add(1) })
	on.Store(true)
	for _, req := range []ObserveRequest{{Screenshot: true}, {}, {OCR: true}} {
		res := s.Observe(ctx, req)
		g.Flush()
		text := res.Screen.Render()
		if strings.Contains(text, "charged") || !strings.Contains(text, "Hidden by Pinky") || !strings.Contains(text, "Saturday?") {
			t.Fatalf("as the agent reads it:\n%s", text)
		}
		if res.Screenshot != nil || req.Screenshot != strings.Contains(res.Message, message) {
			t.Fatalf("screenshot %v, message %q", res.Screenshot != nil, res.Message)
		}
	}
	if n := shots.Load(); n != 0 || len(mediaFiles(dir)) != files {
		t.Fatalf("%d pictures taken, %d kept", n, len(mediaFiles(dir))-files)
	}
	on.Store(false)
	if res := s.Observe(ctx, ObserveRequest{Screenshot: true}); res.Screenshot == nil {
		t.Fatalf("closed again: %s", res.Message)
	}
}

// A screenshot during which the list opened is dropped.
func TestNotificationListOpensDuringScreenshot(t *testing.T) {
	for _, unchecked := range []bool{false, true} {
		g, hd := newHookGateway(t)
		var on atomic.Bool
		openList(hd, &on, unchecked)
		s, _ := connect(t, g, "Order lunch")
		hd.setShot(func() { on.Store(true) })
		res := s.Observe(context.Background(), ObserveRequest{Screenshot: true})
		if res.Screenshot != nil || !strings.Contains(res.Message, noShotMessage(unchecked)) {
			t.Fatalf("screenshot %v, message %q", res.Screenshot != nil, res.Message)
		}
	}
}

// A history picture being taken when a read shows the list is not kept,
// though the list is closed by the read after it, and one that is taken while
// a read hides a banner has it covered.
func TestHistoryShotDuringARead(t *testing.T) {
	banner := screen.Rect{X: 42, Y: 60, W: 996, H: 220}
	for _, c := range []struct {
		name string
		show func(*screen.Screen)
		kept bool
	}{
		{"the list", func(s *screen.Screen) { s.NotificationList = true }, false},
		{"what could not be checked", func(s *screen.Screen) { s.Unchecked = true }, false},
		{"a banner", func(s *screen.Screen) {
			s.Elements = append(s.Elements, screen.Element{Role: screen.RoleButton, Label: "Google Wallet, now, Card charged", Source: screen.SourceTree,
				ID: screen.NotificationID(""), Bounds: banner})
		}, true},
	} {
		g, hd, _ := shotGateway(t)
		ctx := context.Background()
		s, _ := connect(t, g, "Order lunch")
		g.Flush()
		hook, entered, release := blockOnce()
		hd.setShot(hook)
		mustStatus(t, s.Act(ctx, Call{}, Action{Tool: "launch", App: "Dinely"}), StatusSettled)
		<-entered
		hd.setObserve(c.show)
		s.Observe(ctx, ObserveRequest{})
		hd.setObserve(nil)
		release()
		g.Flush()
		mustStatus(t, s.Observe(ctx, ObserveRequest{}), StatusSettled)
		steps := toolSteps(t, g, "Order lunch", "phone_launch")
		if len(steps) != 1 || (steps[0].After != "") != c.kept {
			t.Fatalf("%s: steps %+v", c.name, steps)
		}
		if c.kept {
			img := mediaImage(t, g, steps[0].After)
			if x, y := at(img, banner.Center()); !covered(img.At(x, y)) {
				t.Fatalf("%s is not covered in history", c.name)
			}
		}
	}
}

// The driver may take no picture of the list to read its text, of a blocked
// app the person allowed for the task either.
func TestNotificationListMayNotCapture(t *testing.T) {
	g, _ := newHookGateway(t)
	s, _ := connect(t, g, "Order lunch")
	g.mu.Lock()
	var l *lease
	for _, x := range s.leases {
		l = x
	}
	d := l.dev
	g.mu.Unlock()
	wallet := screen.App{ID: "com.google.android.apps.walletnfcrel", Name: "Google Wallet"}
	g.mu.Lock()
	l.unblocked = append(l.unblocked, wallet)
	g.mu.Unlock()
	for _, app := range []screen.App{wallet, {ID: demo.Dinely, Name: "Dinely"}} {
		sc := &screen.Screen{App: app, Width: 1080, Height: 2400}
		if !g.mayCapture(d, sc) {
			t.Fatalf("%s may not be captured", app.Name)
		}
		for _, list := range []bool{true, false} {
			sc.NotificationList, sc.Unchecked = list, !list
			if g.mayCapture(d, sc) || recordableScreen(g.policy, sc) {
				t.Fatalf("%s may be captured, the list %v", app.Name, list)
			}
		}
	}
}

// A recording drops what came while the list was in front.
func TestRecordingDropsTheNotificationList(t *testing.T) {
	ctx := context.Background()
	v := newVideoDev("pixel")
	g := newVideoGateway(t, v)
	g.SetRecording(true)
	s, _ := connect(t, g, "Lunch")
	id := taskID(t, g, s)
	st := newStreamer(t, v.open(t))
	st.config()
	st.pictures(10, true)
	mustStatus(t, s.Observe(ctx, ObserveRequest{}), StatusSettled)
	st.pictures(5, false)
	v.setList(true)
	s.Observe(ctx, ObserveRequest{})
	v.setList(false)
	st.pictures(3, false)
	mustStatus(t, s.Release(ctx, ReleaseRequest{}), StatusSettled)
	g.Flush()
	rec, err := g.Recording(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	info, err := recording.Probe(rec.Path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Frames != 10 {
		t.Fatalf("recorded %d frames, want the 10 before the list", info.Frames)
	}
}

// A read without the tree says what the agent can do: ask for a screenshot
// only where it would get one.
func TestSlowTreeMessages(t *testing.T) {
	g, hd := newHookGateway(t)
	ctx := context.Background()
	s, _ := connect(t, g, "Order lunch")
	for _, c := range []struct {
		slow, unchecked bool
		has, hasNot     string
	}{
		{true, false, "ask for a screenshot", "could not check"},
		{true, true, "could not check for notifications on the screen yet", "ask for a screenshot"},
		{false, true, "Observe again in a few seconds", "ask for a screenshot"},
	} {
		hd.setObserve(func(s *screen.Screen) {
			s.TreeTooSlow, s.Unchecked = c.slow, c.unchecked
			if c.slow {
				s.Elements = nil
			}
		})
		res := s.Observe(ctx, ObserveRequest{})
		if !strings.Contains(res.Message, c.has) || strings.Contains(res.Message, c.hasNot) {
			t.Errorf("slow %v, unchecked %v: %q", c.slow, c.unchecked, res.Message)
		}
		if head := res.Screen.Header(); c.slow && strings.Contains(head, "OCR text only") == c.unchecked {
			t.Errorf("unchecked %v: header %q", c.unchecked, head)
		}
	}
}

// An allowed app's notification over a blocked app, as the driver reads it:
// the agent gets neither the app's elements nor a screenshot, history keeps
// none, and nothing is recorded.
func TestBannerOverABlockedApp(t *testing.T) {
	g, hd, dir := shotGateway(t)
	ctx := context.Background()
	s, _ := connect(t, g, "Order lunch")
	g.Flush()
	files := len(mediaFiles(dir))
	var shots atomic.Int32
	hd.setShot(func() { shots.Add(1) })
	hd.setObserve(func(s *screen.Screen) {
		s.App = screen.App{ID: "com.google.android.apps.walletnfcrel", Name: "Google Wallet"}
		s.Elements = []screen.Element{
			{Role: screen.RoleText, Label: "Balance €1,234.56", Source: screen.SourceTree, Bounds: screen.Rect{X: 40, Y: 600, W: 900, H: 100}},
			{Role: screen.RoleButton, Label: "CHATTER, now, Sam, Saturday?", Source: screen.SourceTree, ID: screen.NotificationID("com.chatter"), Bounds: screen.Rect{X: 40, Y: 60, W: 900, H: 200}},
		}
		if recordableScreen(g.policy, s) || g.policy.IsSystem(s.App) {
			t.Error("may be recorded")
		}
	})
	res := s.Observe(ctx, ObserveRequest{Screenshot: true})
	g.Flush()
	if res.Rule == "" || res.Screenshot != nil || strings.Contains(res.Screen.Render(), "1,234") {
		t.Errorf("rule %q, screenshot %v:\n%s", res.Rule, res.Screenshot != nil, res.Screen.Render())
	}
	if n := shots.Load(); n != 0 || len(mediaFiles(dir)) != files {
		t.Errorf("%d pictures, %d kept", n, len(mediaFiles(dir))-files)
	}
}

// Text from before the read waited, and text that is missing, are said to be.
func TestTextMessages(t *testing.T) {
	g, hd := newHookGateway(t)
	ctx := context.Background()
	s, _ := connect(t, g, "Order lunch")
	for _, c := range []struct {
		name string
		set  func(*screen.Screen)
		has  []string
		no   []string
	}{
		{"as ever", func(*screen.Screen) {}, nil, []string{"observe again before", "could not read text"}},
		{"earlier", func(s *screen.Screen) { s.TreeTooSlow, s.Unchecked, s.TextEarlier = true, true, true },
			[]string{"up to 15 seconds ago", "observe again before you tap", "could not check for notifications"}, []string{"ask for a screenshot"}},
		{"missing", func(s *screen.Screen) { s.TextMissing = true }, []string{"could not read text from a picture"}, []string{"15 seconds"}},
		{"missing, without a tree", func(s *screen.Screen) { s.TreeTooSlow, s.TextMissing = true, true }, []string{"could not read text from a picture", "in time"}, nil},
		{"a blocked app", func(s *screen.Screen) {
			s.App, s.TextEarlier, s.TextMissing = screen.App{ID: "com.google.android.apps.walletnfcrel", Name: "Google Wallet"}, true, true
		}, []string{"blocked by the rule"}, []string{"15 seconds", "could not read text"}},
	} {
		hd.setObserve(c.set)
		res := s.Observe(ctx, ObserveRequest{})
		for _, w := range c.has {
			if !strings.Contains(res.Message, w) {
				t.Errorf("%s: no %q in %q", c.name, w, res.Message)
			}
		}
		for _, w := range c.no {
			if strings.Contains(res.Message, w) {
				t.Errorf("%s: %q in %q", c.name, w, res.Message)
			}
		}
	}
}
