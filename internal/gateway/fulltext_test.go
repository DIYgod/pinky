package gateway

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/DIYgod/pinky/internal/demo"
	"github.com/DIYgod/pinky/internal/driver"
	"github.com/DIYgod/pinky/internal/screen"
)

var textBox = screen.Rect{X: 40, Y: 900, W: 1000, H: 400}

// cutElement is a text element with its label cut to 1,000 runes, as the
// companion app's reads have it.
func cutElement(text string) screen.Element {
	e := screen.Element{Role: screen.RoleText, Label: text, Source: screen.SourceTree, Path: "article", Bounds: textBox}
	if rs := []rune(text); len(rs) > 1000 {
		e.Label = string(rs[:999]) + "…"
		e.SetFull(text)
	}
	return e
}

// clippedRef is the ref of the only clipped element of a result's screen.
func clippedRef(t *testing.T, res *Result) int {
	t.Helper()
	n := 0
	for _, e := range res.Screen.Elements {
		if e.Full != "" {
			t.Fatalf("a screen for the agent holds text past the cut: %+v", e)
		}
		if e.Clipped {
			if n != 0 || !strings.HasSuffix(e.Line(), " clipped") {
				t.Fatalf("clipped elements:\n%s", res.Screen.Render())
			}
			n = e.Ref
		}
	}
	if n == 0 {
		t.Fatalf("nothing is clipped:\n%s", res.Screen.Render())
	}
	return n
}

// readAll reads the text of ref in parts of limit runes.
func readAll(t *testing.T, s *Session, ref, limit int) (string, *TextPart) {
	t.Helper()
	var b strings.Builder
	var last *TextPart
	for off := 0; ; off = last.Next {
		res := s.Observe(context.Background(), ObserveRequest{Ref: ref, Offset: off, Limit: limit})
		mustStatus(t, res, StatusSettled)
		if res.Text == nil || res.Screen != nil || res.Text.Offset != off || (last != nil && res.Text.Version != last.Version) {
			t.Fatalf("part at %d: %+v", off, res)
		}
		last = res.Text
		b.WriteString(last.Text)
		if last.Next == 0 {
			return b.String(), last
		}
	}
}

func TestObserveReadsAClippedTextInParts(t *testing.T) {
	g, dev := newTestGateway(t)
	s, _ := connect(t, g, "Read an article")
	dev.Show("dinely")
	long := strings.Repeat("文", 1200) + "END"
	dev.SetOverlay([]screen.Element{cutElement(long)})
	r := clippedRef(t, s.Observe(context.Background(), ObserveRequest{}))
	got, last := readAll(t, s, r, 500)
	if got != long || last.Total != 1203 || last.Offset != 1000 || last.Cut || last.Ref != r {
		t.Fatalf("read %d runes, last %+v", len([]rune(got)), last)
	}
	// By default one part holds it all.
	res := s.Observe(context.Background(), ObserveRequest{Ref: r})
	if res.Text == nil || res.Text.Text != long || res.Text.Next != 0 {
		t.Fatalf("whole: %+v", res)
	}
	// The text changed past the cut: same ref, another version.
	dev.SetOverlay([]screen.Element{cutElement(strings.Repeat("文", 1200) + "FIN")})
	res = s.Observe(context.Background(), ObserveRequest{Ref: r, Offset: 1000, Limit: 500})
	if res.Text == nil || res.Text.Version == last.Version || !strings.HasSuffix(res.Text.Text, "FIN") {
		t.Fatalf("changed: %+v", res)
	}
	// It got shorter than where the agent is.
	dev.SetOverlay([]screen.Element{cutElement(strings.Repeat("文", 1100))})
	res = s.Observe(context.Background(), ObserveRequest{Ref: r, Offset: 1150})
	if res.Error != ErrInvalidArgument || !strings.Contains(res.Message, "1100 characters now") {
		t.Fatalf("past the end: %+v", res)
	}
	// Without whole texts on it, the next screen is compared with the one
	// before the parts, not with something the agent never got.
	dev.SetOverlay(nil)
	res = s.Observe(context.Background(), ObserveRequest{Ref: r})
	if res.Error != ErrNotFound || res.Screen == nil || res.Text != nil {
		t.Fatalf("a ref that is gone: %+v", res)
	}
}

func TestObserveReadsATextThatIsNotClipped(t *testing.T) {
	g, dev := newTestGateway(t)
	s, _ := connect(t, g, "Read an article")
	dev.Show("dinely")
	own := strings.Repeat("x", 999) + "…" // the app's own ellipsis
	dev.SetOverlay([]screen.Element{cutElement(own)})
	res := s.Observe(context.Background(), ObserveRequest{})
	if strings.Contains(res.Screen.Render(), " clipped") {
		t.Fatal("the app's own ellipsis is marked")
	}
	res = s.Observe(context.Background(), ObserveRequest{Ref: ref(t, res, own)})
	if res.Text == nil || res.Text.Text != own || res.Text.Cut || res.Text.Total != 1000 || res.Message != "" {
		t.Fatalf("%+v", res)
	}
}

func TestObserveTextArguments(t *testing.T) {
	g, _ := newTestGateway(t)
	s, _ := connect(t, g, "Read an article")
	for _, req := range []ObserveRequest{
		{Ref: -1}, {Offset: 5}, {Limit: 5}, {Ref: 1, Offset: -1}, {Ref: 1, Limit: -1}, {Ref: 1, Limit: MaxTextPart + 1},
		{Ref: 1, Screenshot: true}, {Ref: 1, Save: "a.png"}, {Ref: 1, OCR: true}, {Ref: 1, WaitMS: 100},
	} {
		if res := s.Observe(context.Background(), req); res.Error != ErrInvalidArgument || res.Text != nil || res.Screen != nil {
			t.Errorf("%+v accepted: %+v", req, res)
		}
	}
	if res := s.Observe(context.Background(), ObserveRequest{Ref: 99999}); res.Error != ErrNotFound || res.Screen == nil {
		t.Errorf("unknown ref: %+v", res)
	}
}

// Codes past the cut are masked before the text is split, and pictures
// cover the element.
func TestClippedTextHidesCodes(t *testing.T) {
	g, dev := newTestGateway(t)
	s, _ := connect(t, g, "Read my messages")
	dev.Show("dinely")
	fill := strings.Repeat("词", 1100)
	for name, text := range map[string]string{
		"past the cut":             fill + "Your code is 482913.",
		"across the cut":           strings.Repeat("词", 983) + "Your code is 482913." + fill,
		"words before, code after": "Your code: " + fill + " 482913",
		"code before, words after": "482913 " + fill + " is your verification code",
	} {
		dev.SetOverlay([]screen.Element{cutElement(text)})
		res := s.Observe(context.Background(), ObserveRequest{Screenshot: true})
		r := clippedRef(t, res)
		if res.Screenshot == nil || !covered(res.Screenshot.At(540, 1100)) {
			t.Errorf("%s: the picture shows it: %s", name, res.Message)
		}
		for _, limit := range []int{0, 1113} {
			got, _ := readAll(t, s, r, limit)
			if strings.Contains(got, "482") || strings.Contains(got, "913") || !strings.Contains(got, "••••••") {
				t.Errorf("%s: read %q", name, strings.ReplaceAll(got, "词", ""))
			}
		}
	}
	// A part never ends inside a code that shows.
	dev.SetOverlay([]screen.Element{cutElement(fill + "Your code is 482913.")})
	r := clippedRef(t, s.Observe(context.Background(), ObserveRequest{}))
	res := s.Observe(context.Background(), ObserveRequest{Ref: r, Offset: 1116, Limit: 2})
	if res.Text == nil || res.Text.Text != "••" {
		t.Fatalf("inside the code: %+v", res.Text)
	}
}

// Where a label cannot tell whether the rest of it may be read, the rest is
// not given, and the result says so.
func TestClippedTextWithheld(t *testing.T) {
	const secret = "SECRET-TAIL"
	long := strings.Repeat("词", 1100) + secret
	with := func(change func(*screen.Element)) screen.Element {
		e := cutElement(long)
		change(&e)
		return e
	}
	for _, c := range []struct {
		name, show string
		e          screen.Element
	}{
		{"a notification row", "dinely", with(func(e *screen.Element) { e.ID = "com.android.systemui:id/expandableNotificationRow" })},
		{"inside a notification row", "dinely", with(func(e *screen.Element) {
			e.Path = "system:com.android.systemui>FrameLayout#expandableNotificationRow"
		})},
		{"an iPhone's banner", "dinely", with(func(e *screen.Element) { e.ID = screen.NotificationID("com.example") })},
		{"the home screen", "home", with(func(*screen.Element) {})},
		{"a secure field", "dinely", with(func(e *screen.Element) {
			e.Role, e.States = screen.RoleInput, []string{screen.StatePassword}
		})},
		{"a code field", "dinely", with(func(e *screen.Element) {
			e.Role, e.Hint, e.Content = screen.RoleInput, "Verification code", e.Label
		})},
	} {
		g, dev := newTestGateway(t)
		s, _ := connect(t, g, "Read "+c.name)
		dev.Show(c.show)
		dev.SetOverlay([]screen.Element{c.e})
		r := clippedRef(t, s.Observe(context.Background(), ObserveRequest{}))
		res := s.Observe(context.Background(), ObserveRequest{Ref: r})
		mustStatus(t, res, StatusSettled)
		if res.Text == nil || res.Text.Text != c.e.Label || !res.Text.Cut || res.Text.Next != 0 ||
			!strings.Contains(res.Message, "cannot give the rest") {
			t.Errorf("%s: %+v %+v", c.name, res, res.Text)
		}
	}
}

// guardFull on the screens that may show other apps' content.
func TestGuardFull(t *testing.T) {
	g, _ := newTestGateway(t)
	for name, c := range map[string]struct {
		s    screen.Screen
		kept bool
	}{
		"an app":                {screen.Screen{}, true},
		"locked":                {screen.Screen{Locked: true}, false},
		"the system in front":   {screen.Screen{SystemInFront: true}, false},
		"list of notifications": {screen.Screen{NotificationList: true}, false},
		"unchecked":             {screen.Screen{Unchecked: true}, false},
	} {
		s := c.s
		s.App = screen.App{ID: demo.Dinely, Name: "Dinely"}
		s.Elements = []screen.Element{cutElement(strings.Repeat("x", 1200))}
		g.guardFull(&s)
		if e := s.Elements[0]; (e.Full != "") != c.kept || !e.Clipped {
			t.Errorf("%s: kept %v", name, e.Full != "")
		}
	}
}

// A blocked app's row gives way to the hidden element; its ref reads that
// and nothing else. A blocked app's own screen and a locked phone give no
// text.
func TestClippedTextOfABlockedApp(t *testing.T) {
	g, dev := newTestGateway(t)
	s, first := connect(t, g, "Order lunch")
	dev.Show("dinely")
	row := cutElement("Google Wallet, •, now, " + strings.Repeat("词", 1100) + "€12.00")
	row.ID = "com.android.systemui:id/expandableNotificationRow"
	dev.SetOverlay([]screen.Element{row})
	res := s.Observe(context.Background(), ObserveRequest{})
	res = s.Observe(context.Background(), ObserveRequest{Ref: ref(t, res, hiddenNotification)})
	if res.Text == nil || res.Text.Text != hiddenNotification || res.Text.Cut {
		t.Fatalf("hidden row: %+v %+v", res, res.Text)
	}

	dev.SetOverlay([]screen.Element{cutElement(strings.Repeat("词", 1100) + "€12.00")})
	r := clippedRef(t, s.Observe(context.Background(), ObserveRequest{}))
	dev.Show("wallet")
	res = s.Observe(context.Background(), ObserveRequest{Ref: r})
	if res.Status != StatusBlocked || res.Rule == "" || res.Text != nil || res.Screen != nil {
		t.Fatalf("blocked app: %+v", res)
	}
	dev.Show("dinely")
	dev.SetLocked(true)
	res = s.Observe(context.Background(), ObserveRequest{Ref: r})
	if res.Status != StatusLocked || res.Text != nil {
		t.Fatalf("locked: %+v", res)
	}
	_ = first
}

// Nothing past the cut reaches history, nor what the client shows.
func TestClippedTextStaysOutOfHistory(t *testing.T) {
	g, dev := newTestGateway(t, func(o *Options) { o.DataDir = t.TempDir() })
	s, _ := connect(t, g, "Read an article")
	dev.Show("dinely")
	dev.SetOverlay([]screen.Element{cutElement(strings.Repeat("文", 1100) + "SECRET-TAIL")})
	r := clippedRef(t, s.Observe(context.Background(), ObserveRequest{}))
	mustStatus(t, s.Act(context.Background(), Call{}, Action{Tool: "tap", Ref: r}), StatusSettled)
	res := s.Observe(context.Background(), ObserveRequest{Ref: r})
	if res.Text == nil || !strings.HasSuffix(res.Text.Text, "SECRET-TAIL") {
		t.Fatalf("not read: %+v", res)
	}
	views := fmt.Sprintf("%+v\n%+v\n%+v", taskSteps(g, s), g.Tasks(), g.Devices())
	s.Release(context.Background(), ReleaseRequest{})
	g.Flush()
	tasks, err := g.History(context.Background(), HistoryQuery{})
	if err != nil || len(tasks) != 1 {
		t.Fatalf("history: %v %v", tasks, err)
	}
	steps, err := g.store.Steps(context.Background(), tasks[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored := fmt.Sprintf("%+v", steps); !strings.Contains(stored, " clipped") || strings.Contains(stored, "SECRET-TAIL") {
		t.Errorf("history: %s", stored)
	}
	if strings.Contains(views, "SECRET-TAIL") {
		t.Errorf("the client's views: %s", views)
	}
}

// clipDev gives the lines of a readListDevice's pages longer than 1,000
// runes as the companion app does: cut, and marked.
type clipDev struct{ *readListDevice }

func (d clipDev) Observe(ctx context.Context, opt driver.ObserveOptions) (*screen.Screen, error) {
	s, err := d.readListDevice.Observe(ctx, opt)
	if s != nil {
		for i := range s.Elements {
			e := &s.Elements[i]
			if rs := []rune(e.Label); len(rs) > 1000 {
				e.Label = string(rs[:999]) + "…"
				e.SetFull(string(rs))
			}
		}
	}
	return s, err
}

func TestReadListSaysThatADriverCutALine(t *testing.T) {
	for name, c := range map[string]struct {
		line string
		cut  bool
	}{
		"cut":                    {strings.Repeat("x", 1200), true},
		"the app's own ellipsis": {strings.Repeat("x", 999) + "…", false},
	} {
		base := demo.NewDevice("pixel", "Pixel 9", driver.Android)
		dev := clipDev{&readListDevice{Device: base, pages: [][]string{{"Article title", c.line, "Another line of text", "没有更多了"}}}}
		g := newDevGateway(t, base, dev)
		s, _ := connect(t, g, "Read a list")
		res := s.ReadList(context.Background(), ReadListRequest{MaxScreens: 2, MaxMS: 5000, OCR: "off"})
		if res.Scan == nil || res.Scan.Stop != "end" || res.Scan.Truncated != c.cut || res.Scan.Complete == c.cut ||
			strings.Contains(res.Message, clippedLinesNote) != c.cut {
			t.Errorf("%s: %+v %+v", name, res, res.Scan)
		}
	}
	// A cut line is no end marker, whatever it starts with.
	if endMarker([]viewportLine{{Text: "End of list", Clipped: true}}) || !endMarker([]viewportLine{{Text: "End of list"}}) {
		t.Error("end marker")
	}
}
