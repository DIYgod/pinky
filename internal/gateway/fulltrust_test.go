package gateway

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DIYgod/pinky/internal/approval"
	"github.com/DIYgod/pinky/internal/demo"
	"github.com/DIYgod/pinky/internal/driver"
	"github.com/DIYgod/pinky/internal/driver/fake"
	"github.com/DIYgod/pinky/internal/policy"
	"github.com/DIYgod/pinky/internal/screen"
)

// Payments, messages and other commits run without a card under Full
// trust, and a blocked app opens and is shown to the agent.
func TestFullTrustActionAndBlockedApps(t *testing.T) {
	ctx := context.Background()
	g, dev := newTestGateway(t, func(o *Options) {
		o.DataDir = t.TempDir()
		o.NoScreenshots = false
	})
	g.SetFullTrust(true)
	if !g.FullTrust() || !g.Policy().FullTrust() {
		t.Fatal("Full trust did not reach policy and gateway")
	}
	s, _ := connect(t, g, "Full trust")
	cart := toCart(t, s)
	res := tap(s, ref(t, cart, "Place order · $12.80"))
	mustStatus(t, res, StatusSettled)
	if dev.Current() != "done" || len(g.Needs()) != 0 {
		t.Fatalf("payment: screen %s needs %+v", dev.Current(), g.Needs())
	}

	dev.Show("chats")
	obs := s.Observe(ctx, ObserveRequest{})
	res = tap(s, ref(t, obs, "Sam"))
	mustStatus(t, res, StatusSettled)
	res = s.Act(ctx, Call{}, Action{Tool: "type", Ref: ref(t, res, "Message"), Text: "Saturday at 3 works", Submit: true})
	mustStatus(t, res, StatusSettled)
	if chat := dev.Chat(); len(chat) == 0 || chat[len(chat)-1] != "Me: Saturday at 3 works" || len(g.Needs()) != 0 {
		t.Fatalf("message: chat %v needs %+v", chat, g.Needs())
	}

	dev.Show("home")
	res = s.Act(ctx, Call{}, Action{Tool: "launch", App: "Google Wallet"})
	mustStatus(t, res, StatusSettled)
	if dev.Current() != "wallet" || !strings.Contains(res.Screen.Render(), "Visa •••• 4242") || len(g.Needs()) != 0 {
		t.Fatalf("blocked app: screen %s needs %+v\n%s", dev.Current(), g.Needs(), res.Screen.Render())
	}
	obs = s.Observe(ctx, ObserveRequest{Screenshot: true})
	mustStatus(t, obs, StatusSettled)
	if obs.Screenshot == nil || strings.Contains(obs.Message, "no pictures") {
		t.Fatalf("blocked app screenshot: %v %q", obs.Screenshot != nil, obs.Message)
	}
	if res := s.Act(ctx, Call{}, Action{Tool: "launch", App: "javascript:alert(1)"}); res.Status != StatusBlocked || res.Rule != policy.RuleUnsafeLinks {
		t.Fatalf("unsafe link under Full trust: %+v", res)
	}
}

// Blocked apps' notifications, cards and one-time codes are visible under
// Full trust, and come back hidden and masked when it is turned off.
func TestFullTrustNotificationsAndCodes(t *testing.T) {
	ctx := context.Background()
	g, dev := newTestGateway(t)
	g.SetFullTrust(true)
	s, _ := connect(t, g, "Read my messages")
	dev.Show("messages")
	res := s.Observe(ctx, ObserveRequest{Screenshot: true})
	mustStatus(t, res, StatusSettled)
	if text := res.Screen.Render(); !strings.Contains(text, "482913") || strings.Contains(text, "••••••") {
		t.Fatalf("code masked under Full trust:\n%s", text)
	}
	if res.Screenshot == nil || covered(res.Screenshot.At(codeRow.X, codeRow.Y)) {
		t.Fatalf("code covered in screenshot under Full trust: %v", res.Screenshot != nil)
	}

	stack := "system:com.android.systemui>FrameLayout#legacy_window_root>ScrollView#notification_stack_scroller"
	rowID := "com.android.systemui:id/expandableNotificationRow"
	dev.Show("home")
	dev.SetOverlay([]screen.Element{
		{Role: screen.RoleButton, Label: "Google Wallet, •, now, Card charged, €12.00 at Café Lumen", ID: rowID, Path: stack,
			Bounds: screen.Rect{X: 42, Y: 570, W: 996, H: 307}},
	})
	dev.Notify("com.google.android.apps.walletnfcrel", "Card charged: €48.20 at Bäckerei Sonne")
	res = s.Observe(ctx, ObserveRequest{Screenshot: true})
	mustStatus(t, res, StatusSettled)
	text := res.Screen.Render()
	if !strings.Contains(text, "Café Lumen") || strings.Contains(text, hiddenNotification) {
		t.Fatalf("blocked notification hidden under Full trust:\n%s", text)
	}
	if res.Screenshot == nil || covered(res.Screenshot.At(540, 723)) {
		t.Fatal("blocked notification covered under Full trust")
	}
	if !eventsContain(res.Screen.Events, "Bäckerei") {
		t.Fatalf("blocked notification event missing: %+v", res.Screen.Events)
	}

	g.SetFullTrust(false)
	dev.SetOverlay(nil)
	dev.Show("messages")
	res = s.Observe(ctx, ObserveRequest{Screenshot: true})
	mustStatus(t, res, StatusSettled)
	if text := res.Screen.Render(); strings.Contains(text, "482913") || !strings.Contains(text, "••••••") {
		t.Fatalf("code not masked after Full trust:\n%s", text)
	}
	if res.Screenshot == nil || !covered(res.Screenshot.At(codeRow.X, codeRow.Y)) {
		t.Fatal("code screenshot not covered after Full trust")
	}
	dev.Show("home")
	dev.SetOverlay([]screen.Element{
		{Role: screen.RoleButton, Label: "Google Wallet, •, now, Card charged, €12.00 at Café Lumen", ID: rowID, Path: stack,
			Bounds: screen.Rect{X: 42, Y: 570, W: 996, H: 307}},
	})
	res = s.Observe(ctx, ObserveRequest{})
	mustStatus(t, res, StatusSettled)
	if text := res.Screen.Render(); strings.Contains(text, "Café Lumen") || !strings.Contains(text, hiddenNotification) {
		t.Fatalf("blocked notification visible after Full trust:\n%s", text)
	}
}

func eventsContain(evs []screen.Event, s string) bool {
	for _, ev := range evs {
		if strings.Contains(ev.Text, s) {
			return true
		}
	}
	return false
}

// Password and OTP typing, an app's hidden keypad and typing without a ref
// work under Full trust, except the phone's own passcode. Turning Full
// trust off refuses them again.
func TestFullTrustCredentials(t *testing.T) {
	ctx := context.Background()
	var lockWords, authUI atomic.Bool
	g, hd := newHookGateway(t, func(o *Options) { o.Policy = loadPolicy(t, t.TempDir()) })
	hd.setObserve(func(sc *screen.Screen) {
		if sc.App.ID != demo.Dinely {
			return
		}
		if authUI.Load() {
			sc.App = screen.App{ID: "com.apple.CoreAuthUI", Name: "Face ID"}
		}
		for i, l := range []string{"1", "2", "3", "4", "5", "6", "7", "8", "9", "FaceID", "0", "Delete"} {
			sc.Elements = append(sc.Elements, screen.Element{Role: screen.RoleButton, Label: l, Source: screen.SourceTree,
				States: []string{screen.StateNotInScreenshot}, Bounds: screen.Rect{X: 100 + i%3*250, Y: 1500 + i/3*100, W: 250, H: 100}})
		}
		sc.Elements = append(sc.Elements, screen.Element{Role: screen.RoleInput, Label: "Password", Source: screen.SourceTree,
			States: []string{screen.StatePassword}, Bounds: screen.Rect{X: 100, Y: 1300, W: 800, H: 120}})
		if lockWords.Load() {
			sc.Elements = append(sc.Elements, screen.Element{Role: screen.RoleText, Label: "Enter iPhone Passcode", Source: screen.SourceTree,
				Bounds: screen.Rect{X: 100, Y: 1200, W: 800, H: 80}})
		}
	})
	g.SetFullTrust(true)
	s, _ := connect(t, g, "Sign in to the test account")
	if res := s.Act(ctx, Call{}, Action{Tool: "launch", App: "Dinely"}); res.IsError() {
		t.Fatalf("launch: %+v", res)
	}
	refused := func(res *Result) bool { return res.Status == StatusBlocked && res.Rule == policy.RuleCredentials }
	typePassword := func() *Result {
		obs := s.Observe(ctx, ObserveRequest{})
		return s.Act(ctx, Call{}, Action{Tool: "type", Ref: ref(t, obs, "Password"), Text: "hunter2"})
	}
	went := func(res *Result) bool {
		return !res.IsError() && (res.Status == StatusSettled || res.Status == StatusUncertain)
	}

	if res := typePassword(); !went(res) {
		t.Fatalf("password under Full trust: %+v", res)
	}
	if len(g.Needs()) != 0 {
		t.Fatalf("asked for a password under Full trust: %+v", g.Needs())
	}
	if res := s.Act(ctx, Call{}, Action{Tool: "type", Text: "hunter2"}); !went(res) {
		t.Fatalf("password without ref under Full trust: %+v", res)
	}
	obs := s.Observe(ctx, ObserveRequest{})
	if res := tap(s, ref(t, obs, "5")); !went(res) {
		t.Fatalf("hidden keypad under Full trust: %+v", res)
	}

	// The phone's own passcode is never typed.
	lockWords.Store(true)
	if res := typePassword(); !refused(res) || !strings.Contains(res.Message, "phone's own passcode") {
		t.Fatalf("phone passcode words under Full trust: %+v", res)
	}
	lockWords.Store(false)
	authUI.Store(true)
	if res := typePassword(); !refused(res) {
		t.Fatalf("system passcode prompt under Full trust: %+v", res)
	}
	authUI.Store(false)

	g.SetFullTrust(false)
	if res := typePassword(); !refused(res) {
		t.Fatalf("password after Full trust: %+v", res)
	}
	obs = s.Observe(ctx, ObserveRequest{})
	if res := tap(s, ref(t, obs, "5")); !refused(res) {
		t.Fatalf("hidden keypad after Full trust: %+v", res)
	}
	s.Observe(ctx, ObserveRequest{})
	if res := s.Act(ctx, Call{}, Action{Tool: "type", Text: "hunter2"}); !refused(res) {
		t.Fatalf("password without ref after Full trust: %+v", res)
	}
}

// Read-only mode, agent scopes and watch-only access do not block actions,
// switches, language launches or file pushes under Full trust.
func TestFullTrustScopeAndReadOnly(t *testing.T) {
	ctx := context.Background()
	x := newExtraDev("pixel", "Pixel 9")
	g := newExtraGateway(t, x)
	g.SetAgentScope(agent.Name, Scope{Mode: ScopeWatchOnly})
	if err := g.SetReadOnly("pixel", true); err != nil {
		t.Fatal(err)
	}
	g.SetFullTrust(true)
	s, _ := connect(t, g, "Watch and change")
	mustStatus(t, launch(s, "", "Dinely"), StatusSettled)
	cart := toCart(t, s)
	mustStatus(t, tap(s, ref(t, cart, "Place order · $12.80")), StatusSettled)
	if x.Current() != "done" {
		t.Fatalf("payment under watch-only/read-only Full trust: screen %s", x.Current())
	}
	res := s.Device(ctx, DeviceRequest{Appearance: "dark"})
	mustStatus(t, res, StatusSettled)
	if v := x.SwitchValue(driver.SwitchAppearance); v != "dark" {
		t.Fatalf("appearance %q", v)
	}
	res = s.Act(ctx, Call{}, Action{Tool: "launch", App: "Settings", Language: "ja"})
	mustStatus(t, res, StatusSettled)
	if got := x.AppLocale("com.android.settings"); got == "" {
		t.Fatalf("language %q", got)
	}
	putFile(t, g, "note.txt", "hello")
	res = s.Files(ctx, FilesRequest{Action: "push", Paths: []string{"note.txt"}})
	mustStatus(t, res, StatusSettled)
	x.mu.Lock()
	pushes := x.pushes
	x.mu.Unlock()
	if pushes == 0 || len(g.Needs()) != 0 {
		t.Fatalf("pushes %d needs %+v", pushes, g.Needs())
	}
	g.SetFullTrust(false)
	if res := s.Act(ctx, Call{}, Action{Tool: "key", Key: "back"}); res.Error != ErrScopeDenied {
		t.Fatalf("watch-only scope after Full trust: %+v", res)
	}
}

// A new agent connects without a card under Full trust, without being
// remembered as allowed; turning Full trust off asks the person again.
func TestFullTrustFirstConnection(t *testing.T) {
	ctx := context.Background()
	g, _ := newTestGateway(t, func(o *Options) {
		o.TrustNewAgents = false
		o.DataDir = t.TempDir()
	})
	s := g.OpenSession(agent)
	done := make(chan *Result, 1)
	go func() { done <- s.Connect(ctx, ConnectRequest{Task: "Book a table"}) }()
	n := waitNeedKind(t, g, NeedApproval)
	if n.Rule != "New agent" {
		t.Fatalf("first card: %+v", n)
	}
	g.SetFullTrust(true)
	select {
	case res := <-done:
		mustStatus(t, res, StatusSettled)
	case <-time.After(2 * time.Second):
		t.Fatal("the open first-connection card stayed stuck under Full trust")
	}
	if g.agentApproved(ctx, agent) {
		t.Fatal("Full trust remembered the agent as approved")
	}
	mustStatus(t, s.Release(ctx, ReleaseRequest{}), StatusSettled)
	other := AgentInfo{Name: "Other Agent", Client: "test 1"}
	so := g.OpenSession(other)
	mustStatus(t, so.Connect(ctx, ConnectRequest{Task: "Second task"}), StatusSettled)
	if g.agentApproved(ctx, other) || len(g.Needs()) != 0 {
		t.Fatalf("other agent approved %v needs %+v", g.agentApproved(ctx, other), g.Needs())
	}

	g.SetFullTrust(false)
	if g.agentApproved(ctx, agent) || g.agentApproved(ctx, other) {
		t.Fatal("Full trust approval stuck after turning it off")
	}
	s2 := g.OpenSession(agent)
	done2 := make(chan *Result, 1)
	go func() { done2 <- s2.Connect(ctx, ConnectRequest{Task: "After full trust"}) }()
	n = waitNeedKind(t, g, NeedApproval)
	if n.Rule != "New agent" {
		t.Fatalf("card after Full trust: %+v", n)
	}
	if err := g.Decide(n.ID, Deny, ""); err != nil {
		t.Fatal(err)
	}
	mustStatus(t, <-done2, StatusDenied)

	// An agent approved before Full trust stays approved.
	g2, _ := newTestGateway(t, func(o *Options) { o.TrustNewAgents = false })
	g2.allowAgent(agent)
	g2.SetFullTrust(true)
	g2.SetFullTrust(false)
	if !g2.agentApproved(ctx, agent) {
		t.Fatal("an already approved agent lost its approval")
	}
}

// Stop, After Stop, takeover, locked phones, offline phones, handoffs,
// agent questions and their own timeouts all remain under Full trust.
func TestFullTrustKeepsHardBrakes(t *testing.T) {
	ctx := context.Background()

	t.Run("stop and after stop", func(t *testing.T) {
		g, _ := newTestGateway(t, func(o *Options) { o.MaxBlock = 2 * time.Second })
		g.SetFullTrust(true)
		s, _ := connect(t, g, "Lunch")
		mustStatus(t, launch(s, "", "Dinely"), StatusSettled)
		if err := g.Stop("pixel"); err != nil {
			t.Fatal(err)
		}
		done := make(chan *Result, 1)
		go func() { done <- s.Connect(ctx, ConnectRequest{Task: "Again"}) }()
		n := waitNeedKind(t, g, NeedApproval)
		if n.Rule != afterStopRule {
			t.Fatalf("After Stop card: %+v", n)
		}
		if err := g.Decide(n.ID, Deny, ""); err != nil {
			t.Fatal(err)
		}
		res := <-done
		mustStatus(t, res, StatusDenied)
		if res.Rule != afterStopRule {
			t.Fatalf("After Stop result: %+v", res)
		}
	})

	t.Run("takeover", func(t *testing.T) {
		g, _ := newTestGateway(t)
		g.SetFullTrust(true)
		s, _ := connect(t, g, "Lunch")
		mustStatus(t, launch(s, "", "Dinely"), StatusSettled)
		if err := g.TakeOver("pixel"); err != nil {
			t.Fatal(err)
		}
		mustStatus(t, s.Act(ctx, Call{}, Action{Tool: "key", Key: "back"}), StatusTookOver)
		if err := g.HandBack("pixel", ""); err != nil {
			t.Fatal(err)
		}
		mustStatus(t, s.Act(ctx, Call{}, Action{Tool: "key", Key: "back"}), StatusSettled)
	})

	t.Run("locked phone", func(t *testing.T) {
		g, dev := newTestGateway(t)
		g.SetFullTrust(true)
		s, first := connect(t, g, "Lunch")
		dev.SetLocked(true)
		mustStatus(t, tap(s, ref(t, first, "Dinely")), StatusLocked)
	})

	t.Run("offline phone", func(t *testing.T) {
		g, dev := newTestGateway(t, func(o *Options) { o.ReconnectGrace = time.Second })
		g.SetFullTrust(true)
		s, _ := connect(t, g, "Lunch")
		dev.SetOffline(true)
		waitUntil(t, "the phone to go offline", func() bool { return g.Devices()[0].Status == DeviceOffline })
		if res := s.Observe(ctx, ObserveRequest{}); res.Error != ErrDeviceOffline {
			t.Fatalf("offline observe: %+v", res)
		}
	})

	t.Run("handoff and request still wait", func(t *testing.T) {
		g, _ := newTestGateway(t, func(o *Options) { o.MaxBlock = 2 * time.Second })
		g.SetFullTrust(true)
		s, _ := connect(t, g, "Lunch")
		mustStatus(t, launch(s, "", "Dinely"), StatusSettled)
		done := make(chan *Result, 1)
		go func() { done <- s.Handoff(ctx, HandoffRequest{Reason: "Sign in"}) }()
		n := waitNeedKind(t, g, NeedHandoff)
		if n.Rule != "Handoff" {
			t.Fatalf("handoff card: %+v", n)
		}
		if err := g.Decide(n.ID, AllowOnce, "done"); err != nil {
			t.Fatal(err)
		}
		res := <-done
		mustStatus(t, res, StatusSettled)
		if res.Note != "done" {
			t.Fatalf("handoff note %q", res.Note)
		}

		go func() { done <- s.RequestApproval(ctx, ApprovalRequest{Summary: "May I order lunch?"}) }()
		n = waitNeedKind(t, g, NeedApproval)
		if n.Rule != "Agent request" {
			t.Fatalf("request card: %+v", n)
		}
		if err := g.Decide(n.ID, AllowOnce, "yes"); err != nil {
			t.Fatal(err)
		}
		res = <-done
		mustStatus(t, res, StatusSettled)
		if res.Decision != "allow" || res.Note != "yes" {
			t.Fatalf("request result: %+v", res)
		}
	})

	t.Run("handoff timeout still works", func(t *testing.T) {
		g, _ := newTestGateway(t, func(o *Options) {
			o.MaxBlock = 2 * time.Second
			o.AutoTimeouts = AutoTimeouts{AutoHandback: true, AutoHandbackAfter: 5 * time.Second, AutoHandbackAction: TimeoutAllow,
				HandoffAfter: 50 * time.Millisecond, HandoffAction: TimeoutAllow}
		})
		g.SetFullTrust(true)
		s, _ := connect(t, g, "Lunch")
		mustStatus(t, launch(s, "", "Dinely"), StatusSettled)
		res := s.Handoff(ctx, HandoffRequest{Reason: "Sign in"})
		mustStatus(t, res, StatusSettled)
		if !strings.Contains(res.Note, "handed control back automatically") {
			t.Fatalf("handoff timeout result: %+v", res)
		}
	})
}

// Ordinary risk cards already open when Full trust turns on are allowed
// through their normal re-check; a Stop/takeover state is not silently
// allowed, and an unused automatic allowance does not survive turning Full
// trust off.
func TestFullTrustOpenApprovalHandling(t *testing.T) {
	ctx := context.Background()

	t.Run("active card is allowed", func(t *testing.T) {
		g, dev := newTestGateway(t, func(o *Options) { o.MaxBlock = 2 * time.Second })
		s, _ := connect(t, g, "Lunch")
		cart := toCart(t, s)
		place := ref(t, cart, "Place order · $12.80")
		done := make(chan *Result, 1)
		go func() { done <- tap(s, place) }()
		if n := waitNeedKind(t, g, NeedApproval); n.Rule != "Payments" {
			t.Fatalf("open card: %+v", n)
		}
		g.SetFullTrust(true)
		res := <-done
		mustStatus(t, res, StatusSettled)
		if dev.Current() != "done" || len(g.Needs()) != 0 {
			t.Fatalf("allowed card: screen %s needs %+v", dev.Current(), g.Needs())
		}
	})

	t.Run("unused allowance is withdrawn when off", func(t *testing.T) {
		g, dev := newTestGateway(t, func(o *Options) { o.MaxBlock = 15 * time.Millisecond })
		s, _ := connect(t, g, "Lunch")
		cart := toCart(t, s)
		place := ref(t, cart, "Place order · $12.80")
		res := tap(s, place)
		mustStatus(t, res, StatusPending)
		id := res.ApprovalID
		waitNeedKind(t, g, NeedApproval)
		g.SetFullTrust(true)
		info, _ := g.approvals.Get(id)
		if info.State != approval.Decided || info.Decision != approval.AllowOnce || info.Note != fullTrustAllowNote {
			t.Fatalf("Full trust decision: %+v", info)
		}
		g.SetFullTrust(false)
		info, _ = g.approvals.Get(id)
		if info.State != approval.Withdrawn || info.Reason != "full trust ended" {
			t.Fatalf("after turning off: %+v", info)
		}
		res = s.Act(ctx, Call{ApprovalID: id}, Action{Tool: "tap", Ref: place})
		mustStatus(t, res, StatusDenied)
		if dev.Current() != "cart" {
			t.Fatalf("withdrawn Full trust allowance acted: %s", dev.Current())
		}
	})

	t.Run("takeover card is withdrawn not allowed", func(t *testing.T) {
		g, _ := newTestGateway(t)
		s, _ := connect(t, g, "Lunch")
		mustStatus(t, launch(s, "", "Dinely"), StatusSettled)
		if err := g.TakeOver("pixel"); err != nil {
			t.Fatal(err)
		}
		g.mu.Lock()
		l := g.devices["pixel"].lease
		g.mu.Unlock()
		b := approval.Binding{Session: s.id, Device: "pixel", Lease: l.id, Tool: "phone_tap", Args: "fulltrust"}
		info := g.approvals.Open(approval.Request{Kind: approval.KindAction, Binding: b, Rule: "Payments", Title: "Pay?"})
		g.SetFullTrust(true)
		got, _ := g.approvals.Get(info.ID)
		if got.State != approval.Withdrawn || got.Reason != reasonTookOver {
			t.Fatalf("card on a taken-over phone: %+v", got)
		}
	})
}

// Logs, traffic, recordings, files and app changes also skip their risk
// approvals under Full trust, while Pinky's own apps stay refused.
func TestFullTrustSubsystems(t *testing.T) {
	ctx := context.Background()

	t.Run("logs", func(t *testing.T) {
		g, dev := newLogsGateway(t)
		g.SetFullTrust(true)
		s, _ := connect(t, g, "Read logs")
		dev.AddLogs("com.example.mybank", fake.LogLineAt(time.Now().Add(time.Minute), driver.LevelInfo, "MyBank", "balance 1234"))
		res := s.Logs(ctx, LogsRequest{App: "My Bank"})
		mustStatus(t, res, StatusSettled)
		if !strings.Contains(res.Log, "balance 1234") || len(g.Needs()) != 0 {
			t.Fatalf("finance logs: %+v needs %+v", res, g.Needs())
		}
		mustStatus(t, s.Logs(ctx, LogsRequest{App: crashTest}), StatusSettled)
		if len(g.Needs()) != 0 {
			t.Fatalf("logs asked under Full trust: %+v", g.Needs())
		}
		if res := s.Logs(ctx, LogsRequest{App: "Pinky"}); res.Status != StatusBlocked || res.Rule == "" {
			t.Fatalf("Pinky logs under Full trust: %+v", res)
		}
	})

	t.Run("app changes and files", func(t *testing.T) {
		x := newExtraDev("pixel", "Pixel 9")
		g := newExtraGateway(t, x)
		g.SetFullTrust(true)
		s, _ := connect(t, g, "Try the build")
		putApp(t, g, "build/app-debug.apk", testAPK)
		res := s.App(ctx, AppRequest{Action: "install", Paths: []string{"build/app-debug.apk"}})
		mustStatus(t, res, StatusSettled)
		if !installed(t, x, "app.pinky.testapp") || len(g.Needs()) != 0 {
			t.Fatalf("install: installed %v needs %+v", installed(t, x, "app.pinky.testapp"), g.Needs())
		}
		mustStatus(t, s.App(ctx, AppRequest{Action: "uninstall", App: "app.pinky.testapp"}), StatusSettled)
		if installed(t, x, "app.pinky.testapp") {
			t.Fatal("uninstall left the app installed")
		}
		if err := g.Policy().SetPreset(policy.PresetEvery); err != nil {
			t.Fatal(err)
		}
		mustStatus(t, s.App(ctx, AppRequest{Action: "stop", App: "Chatter"}), StatusSettled)
		putFile(t, g, "note.txt", "hello")
		mustStatus(t, s.Files(ctx, FilesRequest{Action: "push", Paths: []string{"note.txt"}}), StatusSettled)
		x.mu.Lock()
		pushes := x.pushes
		x.mu.Unlock()
		if pushes == 0 || len(g.Needs()) != 0 {
			t.Fatalf("pushes %d needs %+v", pushes, g.Needs())
		}
		x.mu.Lock()
		x.pkgs = map[string]driver.Package{"companion": {ID: "app.pinky.companion", Name: "Pinky", Version: "9"}}
		x.mu.Unlock()
		putFile(t, g, "pinky.apk", "companion")
		res = s.App(ctx, AppRequest{Action: "install", Paths: []string{"pinky.apk"}})
		if res.Status != StatusBlocked || res.Rule != policy.RulePinkyApps {
			t.Fatalf("Pinky install under Full trust: %+v", res)
		}
	})

	t.Run("traffic and recordings", func(t *testing.T) {
		g, _ := newTestGateway(t)
		g.SetFullTrust(true)
		s, _ := connect(t, g, "Listen")
		g.mu.Lock()
		l := g.devices["pixel"].lease
		g.mu.Unlock()
		if res := g.askForTraffic(ctx, l, Call{}, "Pixel 9", "", false); res != nil {
			t.Fatalf("traffic asked under Full trust: %+v", res)
		}
		out, res := g.askRecordings(ctx, s, []*lease{l}, ReleaseRequest{Export: true}, "done")
		if res != nil || out.State != approval.Used || out.Decision != approval.AllowOnce {
			t.Fatalf("recordings under Full trust: %+v %+v", out, res)
		}
		if len(g.Needs()) != 0 {
			t.Fatalf("cards opened under Full trust: %+v", g.Needs())
		}
		view, rule := g.agentView(l, &screen.Screen{App: screen.App{ID: "app.pinky.companion", Name: "Pinky"},
			Elements: []screen.Element{{Role: screen.RoleButton, Label: "Approve"}}})
		if rule != policy.RulePinkyApps || len(view.Elements) != 0 {
			t.Fatalf("Pinky screen under Full trust: rule %q view %+v", rule, view)
		}
	})
}

// Turning Full trust off restores the gateway's approval cards and blocked
// app questions.
func TestFullTrustOffRestores(t *testing.T) {
	ctx := context.Background()
	g, dev := newTestGateway(t, func(o *Options) { o.MaxBlock = 20 * time.Millisecond })
	s, _ := connect(t, g, "Lunch")
	g.SetFullTrust(true)
	mustStatus(t, launch(s, "", "Dinely"), StatusSettled)
	g.SetFullTrust(false)

	cart := toCart(t, s)
	res := tap(s, ref(t, cart, "Place order · $12.80"))
	mustStatus(t, res, StatusPending)
	n := waitNeedKind(t, g, NeedApproval)
	if n.Rule != "Payments" || n.Unblock {
		t.Fatalf("payment card after Full trust: %+v", n)
	}
	if err := g.Decide(n.ID, Deny, ""); err != nil {
		t.Fatal(err)
	}
	mustStatus(t, s.Act(ctx, Call{ApprovalID: n.ID}, Action{Tool: "tap", Ref: ref(t, cart, "Place order · $12.80")}), StatusDenied)
	if dev.Current() != "cart" {
		t.Fatalf("denied payment still acted: %s", dev.Current())
	}

	res = s.Act(ctx, Call{}, Action{Tool: "launch", App: "Google Wallet"})
	mustStatus(t, res, StatusPending)
	n = waitNeedKind(t, g, NeedApproval)
	if !n.Unblock || n.Rule != "Finance apps" || n.Title != "Open Google Wallet?" {
		t.Fatalf("blocked app card after Full trust: %+v", n)
	}
	if err := g.Decide(n.ID, Deny, ""); err != nil {
		t.Fatal(err)
	}
	if dev.Current() == "wallet" {
		t.Fatal("blocked app opened after Full trust was turned off")
	}
}

func TestFullTrustPendingRetries(t *testing.T) {
	ctx := context.Background()
	t.Run("retry collects an existing log decision", func(t *testing.T) {
		g, _ := newLogsGateway(t)
		g.opt.MaxBlock = 20 * time.Millisecond
		s, _ := connect(t, g, "Debug")
		req := LogsRequest{App: crashTest}
		r := s.Logs(ctx, req)
		mustStatus(t, r, StatusPending)
		g.SetFullTrust(true)
		req.ApprovalID = r.ApprovalID
		mustStatus(t, s.Logs(ctx, req), StatusSettled)
		if info, busy := g.approvals.Busy("pixel"); busy {
			t.Fatalf("retry left %s blocking the phone", info.ID)
		}
	})
	t.Run("temporary unblock does not become a task grant", func(t *testing.T) {
		g, _ := newTestGateway(t, func(o *Options) { o.MaxBlock = 20 * time.Millisecond })
		s, _ := connect(t, g, "Bookkeeping")
		open := Action{Tool: "launch", App: "Google Wallet"}
		first := s.Act(ctx, Call{}, open)
		mustStatus(t, first, StatusPending)
		g.SetFullTrust(true)
		// A change in masking can invalidate the original screen snapshot.
		// Neither a successful launch nor a stale one should grant access.
		r := s.Act(ctx, Call{ApprovalID: first.ApprovalID}, open)
		if r.Status != StatusSettled && r.Status != StatusStale {
			t.Fatalf("unexpected retry: %+v", r)
		}
		g.SetFullTrust(false)
		mustStatus(t, s.Act(ctx, Call{}, Action{Tool: "key", Key: "home"}), StatusSettled)
		mustStatus(t, s.Act(ctx, Call{}, open), StatusPending)
	})
}
