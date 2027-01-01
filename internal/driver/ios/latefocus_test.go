package ios

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DIYgod/pinky/internal/demo"
	"github.com/DIYgod/pinky/internal/driver"
	"github.com/DIYgod/pinky/internal/gateway"
	"github.com/DIYgod/pinky/internal/policy"
	"github.com/DIYgod/pinky/internal/screen"
)

// latePhone is an iPhone whose app shows one field, and where a prompt of
// another process opens late, takes the focus and everything typed then
// (GitHub issue #490). Type is the driver's own, whole, on sessions and a
// pasteboard that answer in the phone's place; the gateway's reads and taps
// are made up from the same state.
type latePhone struct {
	*demo.Device
	d   *Device
	log *bytes.Buffer

	mu      sync.Mutex
	app     lateField // what is in front, with its focused field
	prompt  lateField
	open    bool   // the prompt is up
	opensAt string // what opens it: "set" (the pasteboard's SET), "keys <n>" (the nth key stroke went in), "checked" (Type has read the text back),
	// "walk 1" (the app was walked once)
	silent  string      // whose field reports no focus: "all", "prompt"
	also    []lateField // the app's other fields, which never have the focus
	walks   int
	noTree  bool // walks fail
	crowded bool // the app has more elements than a walk takes
	// blink is for how long nothing has the focus after the SET, instead of
	// the prompt opening.
	blink    time.Duration
	blinkEnd time.Time
	ignores  bool // the app's field ignores Command-V
	mute     bool // the phone does not say what has the focus
	keys     int
	// readBack counts the reads of the field that had the text.
	readBack int
	// The on-screen keyboard is back kbBack after the last key; 0: there is
	// none. leaves: Return takes the focus from the field.
	kbBack  time.Duration
	pressed time.Time
	leaves  bool
	turns   bool // and shows another page
	gone    bool
	clip    string
}

// lateField is a field of a process.
type lateField struct {
	pid, fieldPID int // the app in front, and the field's process
	id            string
	name          string
	label         string
	secure        bool
	covered       bool // the agent's screen leaves it out
	value         string
	selected      bool
	strokes       []keyStroke // what went to it
}

const (
	lateApp  = "com.example.notes"
	lateText = "zebra crossing"
)

func newLatePhone(t *testing.T) *latePhone {
	p := &latePhone{Device: demo.NewDevice("iphone", "iPhone", driver.IOS), log: &bytes.Buffer{},
		app:    lateField{pid: 300, fieldPID: 300, id: lateApp, name: "Notes", label: "Name"},
		prompt: lateField{pid: 500, fieldPID: 500, label: "Passcode", secure: true},
	}
	p.d = &Device{
		info:       driver.Info{ID: "iphone", Connection: "usb"},
		log:        slog.New(slog.NewTextHandler(p.log, nil)),
		done:       make(chan struct{}),
		l:          &link{},
		foreground: func(context.Context) []axApp { return nil },
		procsFn:    func(context.Context) (map[uint64]string, error) { return nil, nil },
		pidApps:    map[uint64]driver.App{300: {ID: lateApp, Name: "Notes"}, 301: {ID: "com.example.mail", Name: "Mail"}},
		pidMiss:    map[uint64]time.Time{500: time.Now()}, // listed, and no app
		pressFn:    p.press,
		pbFn:       func() pasteboard { return p },
	}
	p.d.rax = idleRAX()
	p.d.rax.answer = p.answer
	return p
}

func (p *latePhone) front() *lateField {
	if p.open {
		return &p.prompt
	}
	return &p.app
}

// keyboardUp reports whether the on-screen keyboard shows.
func (p *latePhone) keyboardUp() bool { return p.kbBack > 0 && time.Since(p.pressed) >= p.kbBack }

func (p *latePhone) answer(r axpRequest) (*axpResponse, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	f := p.front()
	app, el := &axpObject{PID: f.pid, ID: 1, IsApp: true}, &axpObject{PID: f.fieldPID, ID: 2}
	ok := func(v any) (*axpResponse, error) { return &axpResponse{RequestType: r.Type, Result: v}, nil }
	whole := axpDict{axpAttrLabel: f.label, axpAttrValue: f.value, axpAttrIsElement: true, axpAttrIsFocused: true,
		axpAttrAutomationType: uint64(xcTextField), axpAttrFrame: axpRect{X: 20, Y: 100, W: 300, H: 40}}
	if f.secure {
		whole[axpAttrTraits], whole[axpAttrValue] = uint64(traitSecureText), strings.Repeat("•", len(f.value))
	}
	switch {
	case r.Type == axpReqFrontmostApp:
		return ok(app)
	case r.Type == axpReqAttribute && r.Attribute == axpAttrFocusedElement:
		if p.mute {
			return nil, fmt.Errorf("test: no focus told")
		}
		if time.Now().Before(p.blinkEnd) {
			return ok(nil)
		}
		if p.gone || p.silent == "all" || p.silent == "prompt" && p.open {
			return ok(nil)
		}
		return ok(el)
	case r.Type == axpReqAttribute && r.Attribute == axpAttrValue:
		if f.value == lateText {
			// Once as the paste shows, once for the check.
			if p.readBack++; p.readBack == 2 && p.opensAt == "checked" {
				p.open = true
			}
		}
		return ok(whole[axpAttrValue])
	case r.Type == axpReqAttributes && r.Object.ID == 1:
		if p.crowded {
			kids := []any{el}
			for i := range raxLimits.MaxElements {
				kids = append(kids, &axpObject{PID: f.pid, ID: uint64(1000 + i)})
			}
			return ok(axpDict{axpAttrChildren: kids})
		}
		if p.noTree {
			return nil, fmt.Errorf("test: no tree")
		}
		kids := []any{el}
		if p.gone && p.turns {
			kids = nil
		}
		if !p.open {
			for i := range p.also {
				kids = append(kids, &axpObject{PID: f.pid, ID: uint64(10 + i)})
			}
		}
		if p.walks++; p.opensAt == fmt.Sprintf("walk %d", p.walks) {
			defer func() { p.open = true }()
		}
		if p.keyboardUp() {
			kids = append(kids, &axpObject{PID: f.pid, ID: 3})
		}
		return ok(axpDict{axpAttrChildren: kids})
	case r.Type == axpReqAttributes && r.Object.ID == 3:
		return ok(axpDict{axpAttrAutomationType: uint64(xcKeyboard)})
	case r.Type == axpReqAttributes && r.Object.ID >= 1000:
		return ok(axpDict{})
	case r.Type == axpReqAttributes && r.Object.ID >= 10:
		return ok(axpDict{axpAttrLabel: p.also[r.Object.ID-10].label, axpAttrIsElement: true, axpAttrTraits: uint64(traitSecureText)})
	case r.Type == axpReqAttributes:
		return ok(whole)
	}
	return nil, fmt.Errorf("test: no answer to request %d", r.Type)
}

func (p *latePhone) press(strokes []keyStroke) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pressed = time.Now()
	for _, s := range strokes {
		p.gone = p.gone || p.leaves && s.usage == keyEnter
		f := p.front()
		f.strokes = append(f.strokes, s)
		put := func(text string) {
			if f.selected {
				f.value, f.selected = "", false
			}
			f.value += text
		}
		switch {
		case s.mod == keyLeftGUI && s.usage == keyA:
			f.selected = true
		case s.mod == keyLeftGUI && s.usage == keyV:
			if !p.ignores {
				put(p.clip)
			}
		case s.usage == keyBackspace:
			if f.selected || f.value == "" {
				put("")
			} else {
				f.value = f.value[:len(f.value)-1]
			}
		default:
			for _, c := range lateText + ";" {
				if u, shift, _ := asciiUsage(c); u == s.usage && !shift {
					put(string(c))
					break
				}
			}
		}
		if p.keys++; p.opensAt == fmt.Sprintf("keys %d", p.keys) {
			p.open = true
		}
	}
	return nil
}

func (p *latePhone) pull(context.Context, string) (*pbSnapshot, error) { return &pbSnapshot{}, nil }

func (p *latePhone) set(_ context.Context, items []any) (*pbSnapshot, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.clip = ""
	if len(items) > 0 {
		data := items[0].(map[string]any)["data"].(map[string]any)["public.utf8-plain-text"]
		p.clip = string(data.(map[string]any)["data"].([]byte))
		if p.opensAt == "set" {
			p.open = p.blink == 0
			p.blinkEnd = time.Now().Add(p.blink)
		}
	}
	return &pbSnapshot{}, nil
}

// Observe is the screen as a read by remoteAXService has it.
func (p *latePhone) Observe(context.Context, driver.ObserveOptions) (*screen.Screen, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	f := p.front()
	e := screen.Element{Role: screen.RoleInput, Label: f.label, Bounds: screen.Rect{X: 60, Y: 300, W: 900, H: 120},
		Source: screen.SourceTree, States: []string{screen.StateEditable, screen.StateFocused}}
	if f.secure {
		e.States = append(e.States, screen.StatePassword)
	} else if f.value != "" {
		e.Label, e.Content = f.label+", "+f.value, f.value
	}
	s := &screen.Screen{App: screen.App{ID: f.id, Name: f.name}, Width: 1125, Height: 2436, Orientation: "portrait",
		CapturedAt: time.Now(), Elements: []screen.Element{e}}
	if p.silent == "all" || p.silent == "prompt" && p.open || p.opensAt == "tap" && !p.open {
		s.Elements[0].States = slices.DeleteFunc(s.Elements[0].States, func(x string) bool { return x == screen.StateFocused })
	}
	var secure []raxElement
	for i, a := range p.also {
		secure = append(secure, raxElement{Object: &axpObject{PID: f.pid, ID: uint64(10 + i)}, Label: a.label, Traits: traitSecureText})
		if !a.covered {
			s.Elements = append(s.Elements, screen.Element{Role: screen.RoleInput, Label: a.label, Bounds: screen.Rect{X: 60, Y: 600 + 200*i, W: 900, H: 120},
				Source: screen.SourceTree, States: []string{screen.StateEditable, screen.StatePassword}})
		}
	}
	p.d.noteReadFront(s.CapturedAt, f.pid, secureFields(secure, false))
	return s, nil
}

func (p *latePhone) Tap(context.Context, screen.Point, driver.TapOptions) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.open = p.open || p.opensAt == "tap"
	return nil
}

func (p *latePhone) Type(ctx context.Context, text string, opt driver.TypeOptions) error {
	return p.d.Type(ctx, text, opt)
}

func (p *latePhone) TakeInputNote() string { return p.d.TakeInputNote() }

type lateProvider struct {
	*demo.Provider
	p *latePhone
}

func (l lateProvider) Open(context.Context, string) (driver.Device, error) { return l.p, nil }

// lateGateway runs the phone under a gateway that keeps a history.
func lateGateway(t *testing.T, p *latePhone, phoneCredentials bool) (*gateway.Gateway, *gateway.Session) {
	t.Helper()
	dir := t.TempDir()
	pol, err := policy.Load(filepath.Join(dir, "rules.yaml"), filepath.Join(dir, "apps.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := pol.SetPhoneCredentials(phoneCredentials); err != nil {
		t.Fatal(err)
	}
	g, err := gateway.New(gateway.Options{
		Providers: []driver.Provider{lateProvider{demo.NewProvider(driver.IOS, p.Device), p}}, Policy: pol,
		TrustNewAgents: true, ApprovalTimeout: 20 * time.Second, MaxBlock: 20 * time.Second, SettleMax: 50 * time.Millisecond,
		PollInterval: 5 * time.Millisecond, DiscoverEvery: time.Hour, NoScreenshots: true, DataDir: dir,
		Logger: slog.New(slog.NewTextHandler(p.log, &slog.HandlerOptions{Level: slog.LevelDebug})),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { g.Close() })
	s := g.OpenSession(gateway.AgentInfo{Name: "Claude Code", Client: "claude-code 2.1"})
	t.Cleanup(s.Close)
	if res := s.Connect(t.Context(), gateway.ConnectRequest{Task: "Write a name down"}); res.IsError() {
		t.Fatalf("connect: %+v", res)
	}
	return g, s
}

// entered writes down the keys that went to the field.
func (f *lateField) entered() string { return strokesText(f.strokes) }

// A prompt's secure field that takes the focus between the gateway's read
// and the keys gets nothing, by paste, by keys and by the keys after a paste
// that did not show; the call says so, and the text is kept nowhere.
func TestLateSecureFieldGetsNothing(t *testing.T) {
	for _, tc := range []struct {
		name    string
		opensAt string
		byKeys  bool
		ignores bool
		submit  bool
		reused  bool   // the app turns its own field into a secure one
		gets    string // what the app's own field got
		says    string
	}{
		{name: "before the clear", opensAt: "read", says: "Nothing was typed."},
		{name: "before the paste", opensAt: "set", gets: "⌘A ⌫ ", says: "may have been emptied"},
		{name: "the app's one field, reused", opensAt: "set", reused: true, gets: "⌘A ⌫ ", says: "may have been emptied"},
		{name: "before the keys", opensAt: "read", byKeys: true, says: "Nothing was typed."},
		{name: "between the probes and the keys", opensAt: "keys 4", byKeys: true, gets: "a⌫ <0x33> ⌫ ", says: "Nothing was typed."},
		{name: "before the keys fallback", opensAt: "keys 3", ignores: true, gets: "⌘A ⌫ ⌘V ", says: "may be in the field that had the focus before"},
		{name: "before Return", opensAt: "checked", submit: true, gets: "⌘A ⌫ ⌘V ", says: "Enter was not pressed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newLatePhone(t)
			p.d.TypeByKeys(tc.byKeys)
			p.opensAt, p.ignores = tc.opensAt, tc.ignores
			if tc.reused {
				p.prompt.pid, p.prompt.fieldPID, p.prompt.id, p.prompt.name = p.app.pid, p.app.fieldPID, p.app.id, p.app.name
			}
			g, s := lateGateway(t, p, false)
			ctx := t.Context()
			// The batch's second step is judged by the read that ended the
			// first, before the prompt.
			if tc.opensAt == "read" {
				p.openAtFirstLook()
			}
			res := s.Batch(ctx, gateway.BatchRequest{Call: gateway.Call{Intent: "Write " + lateText + " down"}, Steps: []gateway.Action{
				{Tool: "tap", Point: &screen.Point{X: 500, Y: 1500}},
				{Tool: "type", Text: lateText, Submit: tc.submit},
			}})
			status := gateway.StatusBlocked
			if strings.Contains(tc.gets, "⌘A") {
				status = gateway.StatusUncertain // something was done
			}
			if res.Status != status || res.Rule != policy.RuleCredentials || len(res.Steps) != 2 {
				t.Fatalf("result %+v, want %s", res, status)
			}
			if msg := res.Steps[1].Message; !strings.Contains(msg, tc.says) || !strings.Contains(msg, "phone_handoff") {
				t.Errorf("message %q does not say %q", msg, tc.says)
			}
			p.mu.Lock()
			prompt, app, value := p.prompt.entered(), p.app.entered(), p.prompt.value
			p.mu.Unlock()
			if prompt != "" || value != "" {
				t.Errorf("the prompt got %q and holds %q", prompt, value)
			}
			if app != tc.gets {
				t.Errorf("the app's field got %q, want %q", app, tc.gets)
			}
			notKept(t, g, s, p)
		})
	}
}

// openAtFirstLook opens the prompt once Type began, as it first asks the
// phone anything.
func (p *latePhone) openAtFirstLook() {
	p.d.rax.answer = func(r axpRequest) (*axpResponse, error) {
		p.mu.Lock()
		p.open = true
		p.mu.Unlock()
		return p.answer(r)
	}
}

// notKept fails when the text is in the live steps, an export of the history
// or the log.
func notKept(t *testing.T, g *gateway.Gateway, s *gateway.Session, p *latePhone) {
	t.Helper()
	masked := false
	for _, task := range g.Tasks() {
		for _, st := range task.Steps {
			if strings.Contains(st.Text+st.Args, lateText) {
				t.Errorf("live step %q · %s", st.Text, st.Args)
			}
			masked = masked || st.Tool == "phone_type" && strings.Contains(st.Text, "••••••")
		}
	}
	if !masked {
		t.Errorf("no step with the mask: %+v", g.Tasks())
	}
	s.Release(context.Background(), gateway.ReleaseRequest{})
	g.Flush()
	tasks, err := g.History(context.Background(), gateway.HistoryQuery{})
	if err != nil || len(tasks) == 0 {
		t.Fatalf("history: %v %v", tasks, err)
	}
	dir, err := g.ExportHistory(context.Background(), []string{tasks[0].ID}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	files := 0
	filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		files++
		if b, _ := os.ReadFile(path); bytes.Contains(b, []byte(lateText)) {
			t.Errorf("the export's %s holds the text", filepath.Base(path))
		}
		return nil
	})
	if files == 0 {
		t.Errorf("an empty export in %s", dir)
	}
	if strings.Contains(p.log.String(), lateText) {
		t.Error("the log holds the text")
	}
}

// allow answers the next approval with Allow once.
func allow(t *testing.T, g *gateway.Gateway) {
	go func() {
		for range 1000 {
			if n := g.Needs(); len(n) > 0 {
				if err := g.Decide(n[0].ID, gateway.AllowOnce, ""); err != nil {
					t.Error(err)
				}
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Error("nothing asked")
	}()
}

// A credential the person allowed goes into the field they allowed it for,
// and into no other app's that took the focus.
func TestLateFieldForACredential(t *testing.T) {
	for _, late := range []bool{false, true} {
		t.Run(fmt.Sprintf("another prompt %v", late), func(t *testing.T) {
			p := newLatePhone(t)
			p.app.secure, p.app.label = true, "Passphrase"
			p.prompt.label = "Passphrase"
			if late {
				p.opensAt = "set"
			}
			g, s := lateGateway(t, p, true)
			allow(t, g)
			res := s.Act(t.Context(), gateway.Call{}, gateway.Action{Tool: "type", Text: lateText})
			if late {
				if res.Status != gateway.StatusUncertain || res.Rule != policy.RuleCredentials || p.prompt.value != "" {
					t.Errorf("result %+v, the prompt holds %q", res, p.prompt.value)
				}
				return
			}
			if res.Status != gateway.StatusSettled || p.app.value != lateText {
				t.Errorf("result %+v, the field holds %q", res, p.app.value)
			}
		})
	}
}

// An ordinary field: of another app it stops the typing, of WebKit's process
// with the same app in front (Safari) it does not, and neither does a focus
// that cannot be read.
func TestLateOrdinaryField(t *testing.T) {
	for _, tc := range []struct {
		name   string
		set    func(p *latePhone)
		status gateway.Status
		value  string
		guard  string
	}{
		{"another app", func(p *latePhone) {
			p.prompt = lateField{pid: 301, fieldPID: 301, id: "com.example.mail", name: "Mail", label: "Subject"}
			p.opensAt = "set"
		}, gateway.StatusUncertain, "", "ok+refused"},
		{"a process that is no app", func(p *latePhone) {
			p.prompt = lateField{pid: 500, fieldPID: 500, label: "Code"}
			p.opensAt = "set"
		}, gateway.StatusUncertain, "", "ok+refused"},
		{"a web page's field", func(p *latePhone) { p.app.fieldPID = 400 }, gateway.StatusSettled, lateText, "ok"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newLatePhone(t)
			tc.set(p)
			_, s := lateGateway(t, p, false)
			res := s.Act(t.Context(), gateway.Call{}, gateway.Action{Tool: "type", Text: lateText})
			if res.Status != tc.status || p.app.value != tc.value || p.prompt.value != "" {
				t.Errorf("result %+v, the fields hold %q and %q", res, p.app.value, p.prompt.value)
			}
			if got := p.d.LastTypeStats().Guard; got != tc.guard {
				t.Errorf("guard %q, want %q", got, tc.guard)
			}
		})
	}
}

// Without a judged field, as for the person's own typing, nothing is
// checked, and a focus that cannot be read stops nothing.
func TestTypeFocusUnchecked(t *testing.T) {
	p := newLatePhone(t)
	p.open = true
	if err := p.d.Type(t.Context(), lateText, driver.TypeOptions{}); err != nil || p.prompt.value != lateText {
		t.Errorf("the person's typing: %v, %q", err, p.prompt.value)
	}
	p = newLatePhone(t)
	p.mute, p.noTree = true, true
	p.d.typing = &typeCall{typeGuard: typeGuard{judged: &driver.TypeJudged{}}}
	if err := p.d.checkFocus(t.Context()); err != nil || p.d.typing.guardStat() != "blind" {
		t.Errorf("unreadable: %v, %q", err, p.d.typing.guardStat())
	}
}

// judgedField tells the approved field from another of the same app.
func TestJudgedField(t *testing.T) {
	si := screenInfo{Width: 1125, Height: 2436, Scale: 3}
	e := raxElement{Label: "New", Ident: "new", Traits: traitSecureText, Frame: axpRect{X: 20, Y: 100, W: 300, H: 40}, HasFrame: true}
	at := screen.Rect{X: 60, Y: 300, W: 900, H: 120}
	for _, tc := range []struct {
		name  string
		f     screen.Element
		alike bool
		e     raxElement
		want  bool
	}{
		{"the same", screen.Element{ID: "new", Label: "New, •••"}, false, e, true},
		{"another name", screen.Element{ID: "new", Label: "Old"}, false, e, false},
		{"another identifier", screen.Element{ID: "old", Label: "New"}, false, e, false},
		{"alike, in place", screen.Element{ID: "new", Label: "New", Bounds: at}, true, e, true},
		{"alike, elsewhere", screen.Element{ID: "new", Label: "New", Bounds: screen.Rect{X: 60, Y: 600, W: 900, H: 120}}, true, e, false},
		{"nameless, elsewhere", screen.Element{Label: "•••", Bounds: screen.Rect{X: 60, Y: 600, W: 900, H: 120}}, false,
			raxElement{Frame: e.Frame, HasFrame: true}, false},
	} {
		if got := judgedField(&driver.TypeJudged{Field: &tc.f, Alike: tc.alike}, tc.e, si); got != tc.want {
			t.Errorf("%s: %v", tc.name, got)
		}
	}
}

// The process that a read found in front is the judged app's, whatever that
// app was called; one it did not find is told by its name.
func TestOtherFront(t *testing.T) {
	p := newLatePhone(t)
	now := time.Now()
	for i := range keptFronts + 3 {
		p.d.noteReadFront(now.Add(time.Duration(i)), 1000+i, nil)
	}
	if len(p.d.fronts) != keptFronts {
		t.Errorf("%d reads kept", len(p.d.fronts))
	}
	at := now.Add(keptFronts + 2)
	p.d.pidMiss[998] = time.Now() // listed, and no app
	for _, tc := range []struct {
		j    driver.TypeJudged
		pid  int
		want frontIs
	}{
		{driver.TypeJudged{ReadAt: at, App: screen.App{ID: lateApp}}, 1000 + keptFronts + 2, frontSame}, // a sheet over the app
		{driver.TypeJudged{ReadAt: at, App: screen.App{ID: lateApp}}, 300, frontSame},
		{driver.TypeJudged{ReadAt: at, App: screen.App{ID: lateApp}}, 301, frontOther},
		{driver.TypeJudged{ReadAt: at, App: screen.App{ID: lateApp}}, 998, frontOther},
		{driver.TypeJudged{ReadAt: at, App: screen.App{ID: lateApp}}, 999, frontUnknown}, // the list does not have it
		{driver.TypeJudged{ReadAt: at, App: screen.App{Name: "Notes"}}, 301, frontUnknown},
		{driver.TypeJudged{ReadAt: now.Add(-time.Hour), App: screen.App{ID: lateApp}}, 301, frontOther},
	} {
		if got := p.d.otherFront(t.Context(), &tc.j, tc.pid); got != tc.want {
			t.Errorf("%+v in front of %d: %v, want %v", tc.j, tc.pid, got, tc.want)
		}
	}
	if !slices.ContainsFunc(p.d.fronts, func(f readFront) bool { return f.at.Equal(at) }) {
		t.Error("the last read is gone")
	}
}

// A prompt whose field reports no focus, opened after Type's first walk of
// the app: only a walk made right before the keys has it, not the read that
// ended the batch's step before nor the walk Type began with.
func TestLateFieldWithoutFocus(t *testing.T) {
	p := newLatePhone(t)
	p.silent, p.opensAt = "all", "walk 1"
	g, s := lateGateway(t, p, false)
	res := s.Batch(t.Context(), gateway.BatchRequest{Steps: []gateway.Action{
		{Tool: "tap", Point: &screen.Point{X: 500, Y: 1500}},
		{Tool: "type", Text: lateText},
	}})
	if res.Status != gateway.StatusBlocked || res.Rule != policy.RuleCredentials || len(res.Steps) != 2 ||
		!strings.Contains(res.Steps[1].Message, "does not say which field has the focus") {
		t.Errorf("result %+v", res)
	}
	if p.prompt.entered() != "" || p.app.entered() != "" {
		t.Errorf("the prompt got %q, the app %q", p.prompt.entered(), p.app.entered())
	}
	if p.walks != 2 {
		t.Errorf("%d walks, want Type's own and the one before the keys", p.walks)
	}
	notKept(t, g, s, p)
}

// Where the phone does not tell the focus, only a secure field that is new
// stops the typing.
func TestTypeUnknownFocus(t *testing.T) {
	secret := lateField{label: "Passphrase"}
	for _, tc := range []struct {
		name    string
		set     func(p *latePhone)
		opt     driver.TypeOptions
		refused bool
		guard   string
		text    string // what the app's field holds
	}{
		{"no secure field", func(p *latePhone) { p.silent = "all" }, driver.TypeOptions{}, false, "looked+none", lateText},
		{"a sign-in page", func(p *latePhone) { p.silent = "all"; p.also = []lateField{secret} }, driver.TypeOptions{}, false, "looked+none", lateText},
		{"one the keyboard covered", func(p *latePhone) { c := secret; c.covered = true; p.silent = "all"; p.also = []lateField{c} },
			driver.TypeOptions{}, false, "looked+none", lateText},
		{"a prompt's, called the same", func(p *latePhone) {
			p.silent, p.also, p.opensAt, p.prompt.label = "all", []lateField{secret}, "walk 1", secret.label
		}, driver.TypeOptions{}, true, "refused", ""},
		{"a tree cut short", func(p *latePhone) { p.silent, p.crowded = "all", true }, driver.TypeOptions{}, false, "partial+none", lateText},
		{"the focus gone for a moment", func(p *latePhone) { p.opensAt, p.blink = "set", 200*time.Millisecond }, driver.TypeOptions{}, false, "ok", lateText},
		{"no tree either", func(p *latePhone) { p.silent, p.noTree = "all", true }, driver.TypeOptions{}, false, "blind", lateText},
		{"the focus lost to a prompt", func(p *latePhone) { p.silent, p.opensAt = "prompt", "set" }, driver.TypeOptions{}, true, "ok+refused", ""},
		{"added to the text, the prompt open at the paste", func(p *latePhone) { p.silent, p.opensAt = "all", "set" },
			driver.TypeOptions{Append: true}, true, "refused", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newLatePhone(t)
			tc.set(p)
			s, _ := p.Observe(t.Context(), driver.ObserveOptions{})
			j := &driver.TypeJudged{App: s.App, ReadAt: s.CapturedAt}
			for _, e := range s.Elements {
				if e.Has(screen.StatePassword) {
					j.Secure = append(j.Secure, e)
				}
			}
			tc.opt.Judged = j
			err := p.d.Type(t.Context(), lateText, tc.opt)
			var taken *driver.FocusTakenError
			if errors.As(err, &taken) != tc.refused || taken != nil && (taken.Taken != driver.FocusSecure || !taken.Unsure) {
				t.Errorf("error %v", err)
			}
			if got := p.d.LastTypeStats().Guard; got != tc.guard {
				t.Errorf("guard %q, want %q", got, tc.guard)
			}
			if p.app.value != tc.text || p.prompt.entered() != "" {
				t.Errorf("the app's field holds %q, the prompt got %q", p.app.value, p.prompt.entered())
			}
		})
	}
}

// With nothing to tell whose the process in front is, an ordinary field is
// typed into, and a secure one is not, allowed or not.
func TestTypeUnknownFront(t *testing.T) {
	for _, tc := range []struct {
		name               string
		app                screen.App
		secure, credential bool
		taken              driver.FocusTaken
	}{
		{"ordinary, not in the list", screen.App{ID: lateApp}, false, false, ""},
		{"ordinary, the judged app has no id", screen.App{Name: "Notes"}, false, false, ""},
		{"secure", screen.App{ID: lateApp}, true, false, driver.FocusSecure},
		{"secure, a credential", screen.App{ID: lateApp}, true, true, driver.FocusOtherSecure},
	} {
		p := newLatePhone(t)
		p.app.pid, p.app.fieldPID, p.app.secure = 777, 777, tc.secure
		err := p.d.Type(t.Context(), lateText, driver.TypeOptions{Judged: &driver.TypeJudged{App: tc.app, Credential: tc.credential}})
		var taken *driver.FocusTakenError
		if errors.As(err, &taken); tc.taken == "" && (err != nil || p.app.value != lateText) ||
			tc.taken != "" && (taken == nil || taken.Taken != tc.taken || p.app.entered() != "") {
			t.Errorf("%s: %v, the field got %q", tc.name, err, p.app.entered())
		}
	}
}

// A search box that opens in an app of its own takes the text, once the
// gateway judged it there.
func TestTypeIntoTheAppTheTapOpened(t *testing.T) {
	p := newLatePhone(t)
	p.prompt = lateField{pid: 301, fieldPID: 301, id: "com.example.mail", name: "Mail", label: "Search"}
	p.opensAt = "tap"
	_, s := lateGateway(t, p, false)
	obs := s.Observe(t.Context(), gateway.ObserveRequest{})
	res := s.Act(t.Context(), gateway.Call{}, gateway.Action{Tool: "type", Ref: obs.Screen.Elements[0].Ref, Text: "zebra"})
	if res.Status != gateway.StatusSettled || p.prompt.value != "zebra" || p.app.entered() != "" {
		t.Errorf("result %+v, the new app's field holds %q, the old got %q", res, p.prompt.value, p.app.entered())
	}
}
