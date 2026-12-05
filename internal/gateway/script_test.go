package gateway

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/DIYgod/pinky/internal/demo"
	"github.com/DIYgod/pinky/internal/driver"
	"github.com/DIYgod/pinky/internal/screen"
)

// scriptSettingsDevice wraps demo.Device with a 3-page scrollable Settings
// screen containing a "Developer Mode" switch on page 2, plus optional delays
// to test separate observe vs action timing.
type scriptSettingsDevice struct {
	*demo.Device
	mu         sync.Mutex
	page       int
	devMode    bool
	swipes     int
	taps       int
	observeLag time.Duration
	tapLag     time.Duration
}

func (d *scriptSettingsDevice) Observe(ctx context.Context, opt driver.ObserveOptions) (*screen.Screen, error) {
	d.mu.Lock()
	lag := d.observeLag
	d.mu.Unlock()
	if lag > 0 {
		select {
		case <-time.After(lag):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	s, err := d.Device.Observe(ctx, opt)
	if err != nil {
		return nil, err
	}
	if s.App.Name != "Settings" || s.Locked {
		return s, nil
	}
	d.mu.Lock()
	page, devMode := d.page, d.devMode
	d.mu.Unlock()

	out := &screen.Screen{
		Width:       s.Width,
		Height:      s.Height,
		App:         s.App,
		Orientation: s.Orientation,
		CapturedAt:  time.Now(),
	}
	addRow := func(y int, role, label, id string, states ...string) {
		out.Elements = append(out.Elements, screen.Element{
			Role:   role,
			Label:  label,
			ID:     id,
			Path:   "settings/list",
			Bounds: screen.Rect{X: 40, Y: y, W: s.Width - 80, H: 140},
			States: states,
			Source: screen.SourceTree,
		})
	}
	addRow(180, screen.RoleText, "Settings", "settings:title")
	switch page {
	case 0:
		addRow(360, screen.RoleSwitch, "Wi-Fi", "settings:wifi", screen.StateChecked)
		addRow(540, screen.RoleSwitch, "Bluetooth", "settings:bt")
		addRow(720, screen.RoleButton, "Display", "settings:display")
	case 1:
		addRow(360, screen.RoleButton, "Sound", "settings:sound")
		addRow(540, screen.RoleButton, "Notifications", "settings:notif")
		addRow(720, screen.RoleButton, "Privacy", "settings:privacy")
	default:
		addRow(360, screen.RoleButton, "Location", "settings:loc")
		var st []string
		if devMode {
			st = []string{screen.StateChecked}
		}
		addRow(540, screen.RoleSwitch, "Developer Mode", "settings:devmode", st...)
		addRow(720, screen.RoleButton, "About phone", "settings:about")
	}
	return out, nil
}

func (d *scriptSettingsDevice) Tap(ctx context.Context, p screen.Point, opt driver.TapOptions) error {
	if lag := d.tapLag; lag > 0 {
		select {
		case <-time.After(lag):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	cur, err := d.Observe(ctx, driver.ObserveOptions{})
	if err == nil && cur.App.Name == "Settings" {
		d.mu.Lock()
		d.taps++
		if d.page >= 2 && p.Y >= 540 && p.Y < 680 {
			d.devMode = !d.devMode
			d.mu.Unlock()
			return nil
		}
		d.mu.Unlock()
	}
	return d.Device.Tap(ctx, p, opt)
}

func (d *scriptSettingsDevice) Swipe(ctx context.Context, from, to screen.Point, dur time.Duration) error {
	d.mu.Lock()
	d.swipes++
	if to.Y < from.Y && d.page < 2 {
		d.page++
	} else if to.Y > from.Y && d.page > 0 {
		d.page--
	}
	d.mu.Unlock()
	return d.Device.Swipe(ctx, from, to, dur)
}

func (d *scriptSettingsDevice) Launch(ctx context.Context, app string) error {
	d.mu.Lock()
	d.page = 0
	d.mu.Unlock()
	return d.Device.Launch(ctx, app)
}

func TestRunScriptSettingsWorkflow(t *testing.T) {
	base := demo.NewDevice("pixel", "Pixel 9", driver.Android)
	dev := &scriptSettingsDevice{Device: base}
	g := newDevGateway(t, base, dev)
	s, _ := connect(t, g, "Enable Developer Mode")

	workflow := `
launch("Settings");
let sw = null;
let scrolls = 0;
for (let i = 0; i < 6; i++) {
  sw = find({ text: "Developer Mode", role: "switch" });
  if (sw) break;
  swipe("up");
  scrolls++;
}
if (!sw) return { found: false, scrolls };
const wasOn = sw.checked;
if (!wasOn) {
  log("tapping Developer Mode");
  tap(sw);
  const w = waitFor({ text: "Developer Mode", role: "switch", checked: true, timeout_ms: 2000 });
  if (!w.matched) return { found: true, toggled: true, on: false, scrolls };
}
const after = find({ text: "Developer Mode", role: "switch" });
return { found: true, toggled: !wasOn, on: Boolean(after && after.checked), scrolls };
`

	// First run: switch is off -> launches Settings, scrolls twice, taps, verifies on.
	res := s.RunScript(context.Background(), RunScriptRequest{
		Call:   Call{Intent: "Enable Developer Mode"},
		Script: workflow,
	})
	mustStatus(t, res, StatusSettled)
	if res.Script == nil {
		t.Fatal("missing Script summary")
	}
	if res.Script.Status != "ok" {
		t.Fatalf("script status = %q, want ok", res.Script.Status)
	}
	if res.Script.ActionsUsed != 4 {
		t.Fatalf("actions_used = %d, want 4 (launch + 2 swipes + tap)", res.Script.ActionsUsed)
	}
	if res.Script.MaxActions != DefaultScriptActions {
		t.Fatalf("max_actions = %d, want %d", res.Script.MaxActions, DefaultScriptActions)
	}
	var got struct {
		Found   bool `json:"found"`
		Toggled bool `json:"toggled"`
		On      bool `json:"on"`
		Scrolls int  `json:"scrolls"`
	}
	if err := json.Unmarshal([]byte(res.Script.ResultJSON), &got); err != nil {
		t.Fatalf("unmarshal result %q: %v", res.Script.ResultJSON, err)
	}
	if !got.Found || !got.Toggled || !got.On || got.Scrolls != 2 {
		t.Fatalf("result = %+v, want found=true toggled=true on=true scrolls=2", got)
	}
	if len(res.Script.Logs) != 1 || res.Script.Logs[0] != "tapping Developer Mode" {
		t.Fatalf("logs = %v", res.Script.Logs)
	}
	if res.Screen == nil || !res.Full {
		t.Fatalf("want full latest screen, got screen=%v full=%v", res.Screen != nil, res.Full)
	}
	// Verify every action was recorded in Activity history.
	tasks := g.Tasks()
	if len(tasks) != 1 {
		t.Fatalf("tasks = %d, want 1", len(tasks))
	}
	var tools []string
	for _, st := range tasks[0].Steps {
		tools = append(tools, st.Tool)
	}
	if strings.Join(tools, ",") != "phone_connect,phone_launch,phone_swipe,phone_swipe,phone_tap" {
		t.Fatalf("history tools = %v", tools)
	}

	// Second run: switch is already on -> should NOT tap it!
	res2 := s.RunScript(context.Background(), RunScriptRequest{Script: workflow})
	mustStatus(t, res2, StatusSettled)
	if res2.Script.ActionsUsed != 3 {
		t.Fatalf("second run actions_used = %d, want 3 (no tap)", res2.Script.ActionsUsed)
	}
	if err := json.Unmarshal([]byte(res2.Script.ResultJSON), &got); err != nil {
		t.Fatalf("unmarshal result2: %v", err)
	}
	if !got.Found || got.Toggled || !got.On || got.Scrolls != 2 {
		t.Fatalf("result2 = %+v, want found=true toggled=false on=true scrolls=2", got)
	}
	dev.mu.Lock()
	devMode := dev.devMode
	dev.mu.Unlock()
	if !devMode {
		t.Fatal("Developer Mode switch should still be on")
	}
}

func TestRunScriptTimingsSplit(t *testing.T) {
	base := demo.NewDevice("pixel", "Pixel 9", driver.Android)
	dev := &scriptSettingsDevice{Device: base, observeLag: 25 * time.Millisecond, tapLag: 30 * time.Millisecond}
	g := newDevGateway(t, base, dev)
	s, _ := connect(t, g, "Measure timings")

	res := s.RunScript(context.Background(), RunScriptRequest{
		Script: `
const s = observe();
launch("Settings");
return { app: screen().app.name, elems: s.elements.length };
`,
	})
	mustStatus(t, res, StatusSettled)
	if res.Script == nil {
		t.Fatal("missing Script view")
	}
	tm := res.Script.Timings
	if tm.ObserveMS < 20 {
		t.Fatalf("observe_ms = %d, want >= 20", tm.ObserveMS)
	}
	if tm.ActionMS < 20 {
		t.Fatalf("action_ms = %d, want >= 20", tm.ActionMS)
	}
	if tm.TotalMS < tm.ObserveMS || tm.TotalMS < tm.ActionMS {
		t.Fatalf("total_ms = %d smaller than observe_ms=%d or action_ms=%d", tm.TotalMS, tm.ObserveMS, tm.ActionMS)
	}
}

func TestRunScriptInfiniteLoopTimeout(t *testing.T) {
	g, _ := newTestGateway(t)
	s, _ := connect(t, g, "Timeout test")

	start := time.Now()
	res := s.RunScript(context.Background(), RunScriptRequest{
		Script:    `while (true) {}`,
		TimeoutMS: 150,
	})
	elapsed := time.Since(start)
	if elapsed > 2*time.Second {
		t.Fatalf("infinite loop took %v to interrupt", elapsed)
	}
	if res.Error != ErrInternal {
		t.Fatalf("want ErrInternal timeout, got status=%q err=%q msg=%q", res.Status, res.Error, res.Message)
	}
	if res.Script == nil || res.Script.Status != "timeout" {
		t.Fatalf("want script timeout status, got %+v", res.Script)
	}

	// Infinite loop inside custom toJSON() during return serialization must also time out.
	start = time.Now()
	res2 := s.RunScript(context.Background(), RunScriptRequest{
		Script:    `return { toJSON() { while (true) {} } };`,
		TimeoutMS: 150,
	})
	if time.Since(start) > 2*time.Second {
		t.Fatalf("toJSON infinite loop took too long to interrupt")
	}
	if res2.Error != ErrInternal || res2.Script == nil || res2.Script.Status != "timeout" {
		t.Fatalf("want timeout for toJSON loop, got status=%q err=%q script=%+v", res2.Status, res2.Error, res2.Script)
	}
}

func TestRunScriptMaxActions(t *testing.T) {
	base := demo.NewDevice("pixel", "Pixel 9", driver.Android)
	dev := &scriptSettingsDevice{Device: base}
	g := newDevGateway(t, base, dev)
	s, _ := connect(t, g, "Max actions test")

	res := s.RunScript(context.Background(), RunScriptRequest{
		MaxActions: 2,
		Script: `
swipe("up");
swipe("up");
try {
  swipe("up");
} catch (e) {
  return "bypassed";
}
return "finished";
`,
	})
	if res.Error != ErrInvalidArgument {
		t.Fatalf("want ErrInvalidArgument, got status=%q err=%q msg=%q", res.Status, res.Error, res.Message)
	}
	if res.Script == nil || res.Script.Status != "max_actions" || res.Script.ActionsUsed != 2 || res.Script.MaxActions != 2 {
		t.Fatalf("unexpected script view: %+v", res.Script)
	}
	if res.Script.ResultJSON != "" {
		t.Fatalf("try/catch must not bypass max_actions, got result=%q", res.Script.ResultJSON)
	}
	dev.mu.Lock()
	swipes := dev.swipes
	dev.mu.Unlock()
	if swipes != 2 {
		t.Fatalf("device swipes = %d, want 2", swipes)
	}
}

func TestRunScriptApprovalPendingAndGrant(t *testing.T) {
	g, _ := newTestGateway(t, func(o *Options) { o.MaxBlock = 50 * time.Millisecond })
	s, _ := connect(t, g, "Order lunch")
	toCart(t, s)

	// Approval pending must abort immediately and be uncatchable by try/catch.
	res := s.RunScript(context.Background(), RunScriptRequest{
		Call: Call{Intent: "Place lunch order"},
		Script: `
const pay = find("Place order");
try {
  tap(pay.ref);
} catch (e) {
  return { bypassed: true };
}
return { done: true };
`,
	})
	mustStatus(t, res, StatusPending)
	if res.ApprovalID == "" || res.Rule != "Payments" {
		t.Fatalf("want approval_id and Payments rule, got %+v", res)
	}
	if res.Script == nil || res.Script.Status != "approval_pending" || res.Script.ResultJSON != "" {
		t.Fatalf("unexpected script view on approval_pending: %+v", res.Script)
	}

	// Now allow the pending approval in the background while a new script runs with approval_id.
	done := make(chan struct{})
	go func() {
		defer close(done)
		need := waitNeed(t, g)
		if err := g.Decide(need.ID, AllowOnce, "enjoy"); err != nil {
			t.Errorf("decide: %v", err)
		}
	}()
	res2 := s.RunScript(context.Background(), RunScriptRequest{
		Call: Call{Intent: "Place lunch order"},
		Script: `
const pay = find("Place order");
tap(pay.ref, { approval_id: ` + jsonString(res.ApprovalID) + ` });
const w = waitFor("Order placed", { timeout_ms: 2000 });
return { placed: w.matched };
`,
	})
	<-done
	mustStatus(t, res2, StatusSettled)
	if res2.Script == nil || res2.Script.ResultJSON != `{"placed":true}` {
		t.Fatalf("unexpected result after approval: %+v", res2.Script)
	}
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func TestRunScriptReadOnlyAndAppsScope(t *testing.T) {
	t.Run("read_only blocks ask actions", func(t *testing.T) {
		g, _ := newTestGateway(t)
		s := g.OpenSession(agent)
		t.Cleanup(s.Close)
		res := s.Connect(context.Background(), ConnectRequest{Task: "Browse only", ReadOnly: true})
		mustStatus(t, res, StatusSettled)
		toCart(t, s)

		sr := s.RunScript(context.Background(), RunScriptRequest{
			Script: `
try {
  tap(find("Place order").ref);
} catch (e) {
  return "bypassed";
}
return "done";
`,
		})
		mustStatus(t, sr, StatusBlocked)
		if sr.Rule != "Read-only" {
			t.Fatalf("rule = %q, want Read-only", sr.Rule)
		}
		if sr.Script == nil || sr.Script.ResultJSON != "" {
			t.Fatalf("read-only must abort script, got %+v", sr.Script)
		}
	})

	t.Run("task apps allow-list enforced", func(t *testing.T) {
		g, _ := newTestGateway(t)
		s := g.OpenSession(agent)
		t.Cleanup(s.Close)
		res := s.Connect(context.Background(), ConnectRequest{Task: "Settings only", Apps: []string{"Settings"}})
		mustStatus(t, res, StatusSettled)

		sr := s.RunScript(context.Background(), RunScriptRequest{
			Script: `
launch("Settings");
try {
  launch("Chatter");
} catch (e) {
  return "bypassed";
}
return "done";
`,
		})
		if sr.Error != ErrScopeDenied {
			t.Fatalf("want ErrScopeDenied, got status=%q err=%q msg=%q", sr.Status, sr.Error, sr.Message)
		}
		if sr.Script == nil || sr.Script.ActionsUsed != 2 || sr.Script.ResultJSON != "" {
			t.Fatalf("unexpected script view: %+v", sr.Script)
		}
	})

	t.Run("watch_only allows observe and refuses actions", func(t *testing.T) {
		g, _ := newTestGateway(t)
		g.SetAgentScope(agent.Name, Scope{Mode: ScopeWatchOnly})
		s, _ := connect(t, g, "Watch only")

		okRes := s.RunScript(context.Background(), RunScriptRequest{
			Script: `return { app: observe().app.name };`,
		})
		mustStatus(t, okRes, StatusSettled)

		denyRes := s.RunScript(context.Background(), RunScriptRequest{
			Script: `launch("Settings");`,
		})
		if denyRes.Error != ErrScopeDenied {
			t.Fatalf("want ErrScopeDenied, got status=%q err=%q", denyRes.Status, denyRes.Error)
		}
	})
}

func TestRunScriptStopAndTakeOver(t *testing.T) {
	t.Run("stop interrupts infinite loop", func(t *testing.T) {
		g, _ := newTestGateway(t)
		s, _ := connect(t, g, "Stop loop")
		go func() {
			time.Sleep(40 * time.Millisecond)
			_ = g.Stop("pixel")
		}()
		start := time.Now()
		res := s.RunScript(context.Background(), RunScriptRequest{
			Script:    `while (true) {}`,
			TimeoutMS: 5000,
		})
		if time.Since(start) > 2*time.Second {
			t.Fatalf("stop took too long to interrupt loop")
		}
		mustStatus(t, res, StatusStopped)
		if res.Screen != nil {
			t.Fatal("stopped script must not return screen")
		}
		if res.Script == nil || res.Script.Status != string(StatusStopped) {
			t.Fatalf("unexpected script view: %+v", res.Script)
		}
	})

	t.Run("stop interrupts sleep", func(t *testing.T) {
		g, _ := newTestGateway(t)
		s, _ := connect(t, g, "Stop sleep")
		go func() {
			time.Sleep(40 * time.Millisecond)
			_ = g.Stop("pixel")
		}()
		start := time.Now()
		res := s.RunScript(context.Background(), RunScriptRequest{
			Script:    `sleep(5000); return "late";`,
			TimeoutMS: 10000,
		})
		if time.Since(start) > 2*time.Second {
			t.Fatalf("stop took too long to wake sleep")
		}
		mustStatus(t, res, StatusStopped)
	})

	t.Run("takeover interrupts loop and blocks next script until handback", func(t *testing.T) {
		g, _ := newTestGateway(t)
		s, _ := connect(t, g, "Takeover loop")
		go func() {
			time.Sleep(40 * time.Millisecond)
			_ = g.TakeOver("pixel")
		}()
		start := time.Now()
		res := s.RunScript(context.Background(), RunScriptRequest{
			Script:    `while (true) {}`,
			TimeoutMS: 5000,
		})
		if time.Since(start) > 2*time.Second {
			t.Fatalf("takeover took too long to interrupt loop")
		}
		mustStatus(t, res, StatusTookOver)
		if res.Script == nil || res.Script.Status != string(StatusTookOver) {
			t.Fatalf("unexpected script view: %+v", res.Script)
		}

		// Calling again while person is in control returns paused immediately without starting the VM.
		res2 := s.RunScript(context.Background(), RunScriptRequest{
			Script: `return "ran";`,
		})
		mustStatus(t, res2, StatusPaused)
		if res2.Script != nil {
			t.Fatalf("paused script should not start VM, got %+v", res2.Script)
		}

		if err := g.HandBack("pixel", "back to you"); err != nil {
			t.Fatal(err)
		}
		res3 := s.RunScript(context.Background(), RunScriptRequest{
			Script: `launch("Settings"); return { app: screen().app.name };`,
		})
		mustStatus(t, res3, StatusSettled)
		if res3.Script.ResultJSON != `{"app":"Settings"}` {
			t.Fatalf("after handback result = %q", res3.Script.ResultJSON)
		}
	})

	t.Run("takeover interrupts sleep", func(t *testing.T) {
		g, _ := newTestGateway(t)
		s, _ := connect(t, g, "Takeover sleep")
		go func() {
			time.Sleep(40 * time.Millisecond)
			_ = g.TakeOver("pixel")
		}()
		start := time.Now()
		res := s.RunScript(context.Background(), RunScriptRequest{
			Script:    `sleep(5000); return "late";`,
			TimeoutMS: 10000,
		})
		if time.Since(start) > 2*time.Second {
			t.Fatalf("takeover took too long to wake sleep")
		}
		mustStatus(t, res, StatusTookOver)
	})
}

func TestRunScriptStaleAppSwitch(t *testing.T) {
	g, dev := newTestGateway(t, noSwitchGrace)
	s, _ := connect(t, g, "Stale check")
	res := s.Act(context.Background(), Call{}, Action{Tool: "launch", App: "Settings"})
	mustStatus(t, res, StatusSettled)

	// Person opens another app directly on the phone (without gateway input).
	dev.Show("chats")

	sr := s.RunScript(context.Background(), RunScriptRequest{
		Script: `
const wifi = find("Wi-Fi");
try {
  tap(wifi.ref);
} catch (e) {
  return "bypassed";
}
return "done";
`,
	})
	mustStatus(t, sr, StatusStale)
	if sr.Script == nil || sr.Script.ResultJSON != "" {
		t.Fatalf("stale must abort script, got %+v", sr.Script)
	}
}

func TestRunScriptHostAPIValidationAndErrors(t *testing.T) {
	g, _ := newTestGateway(t)
	s, _ := connect(t, g, "Host API & errors")

	t.Run("expression completion, sandbox, findAll, type, key, predicate waitFor", func(t *testing.T) {
		res := s.RunScript(context.Background(), RunScriptRequest{
			Script: `
launch("Dinely");
const search = find({ text: "Search dishes", role: "input", editable: true });
type("ramen", { ref: search.ref });
const allBtns = findAll({ role: "button" });
const waited = waitFor((sc) => sc.elements.some((e) => e.label === "ramen"), { timeout_ms: 1000 });
key("home");
console.log("done", allBtns.length);
({
  sandboxed: typeof require === "undefined" && typeof process === "undefined" && typeof fetch === "undefined",
  matched: waited.matched,
  buttons: allBtns.length,
  endApp: screen().app.name
})
`,
		})
		mustStatus(t, res, StatusSettled)
		var out struct {
			Sandboxed bool   `json:"sandboxed"`
			Matched   bool   `json:"matched"`
			Buttons   int    `json:"buttons"`
			EndApp    string `json:"endApp"`
		}
		if err := json.Unmarshal([]byte(res.Script.ResultJSON), &out); err != nil {
			t.Fatalf("unmarshal %q: %v", res.Script.ResultJSON, err)
		}
		if !out.Sandboxed || !out.Matched || out.Buttons == 0 {
			t.Fatalf("unexpected output: %+v", out)
		}
		if len(res.Script.Logs) != 1 || !strings.HasPrefix(res.Script.Logs[0], "done ") {
			t.Fatalf("logs = %v", res.Script.Logs)
		}
	})

	t.Run("validation errors", func(t *testing.T) {
		cases := []struct {
			name string
			req  RunScriptRequest
			want string
		}{
			{"empty", RunScriptRequest{Script: "   "}, "required"},
			{"too long", RunScriptRequest{Script: "return 1; //" + strings.Repeat("a", MaxScriptLen)}, "limit"},
			{"timeout too small", RunScriptRequest{Script: "1", TimeoutMS: 50}, "timeout_ms"},
			{"timeout too large", RunScriptRequest{Script: "1", TimeoutMS: 45001}, "timeout_ms"},
			{"max actions negative", RunScriptRequest{Script: "1", MaxActions: -1}, "max_actions"},
			{"max actions too large", RunScriptRequest{Script: "1", MaxActions: MaxScriptActions + 1}, "max_actions"},
			{"syntax error", RunScriptRequest{Script: "const = ;"}, "syntax"},
		}
		for _, tc := range cases {
			res := s.RunScript(context.Background(), tc.req)
			if res.Error != ErrInvalidArgument {
				t.Errorf("%s: want ErrInvalidArgument, got status=%q err=%q", tc.name, res.Status, res.Error)
				continue
			}
			if !strings.Contains(res.Message, tc.want) {
				t.Errorf("%s: msg %q missing %q", tc.name, res.Message, tc.want)
			}
		}
	})

	t.Run("runtime, sleep, serialization, and size errors", func(t *testing.T) {
		cases := []struct {
			name   string
			script string
			want   string
		}{
			{"reference error", `notDefinedVar + 1`, "ReferenceError"},
			{"thrown error", `throw new Error("boom")`, "boom"},
			{"negative sleep", `sleep(-1)`, "sleep"},
			{"oversized sleep", `sleep(20000)`, "sleep"},
			{"bad tap args", `tap()`, "tap"},
			{"circular return", `const a = {}; a.self = a; return a;`, "JSON"},
			{"oversized return", `return "x".repeat(20000);`, "limit"},
		}
		for _, tc := range cases {
			res := s.RunScript(context.Background(), RunScriptRequest{Script: tc.script})
			if res.Error != ErrInvalidArgument {
				t.Errorf("%s: want ErrInvalidArgument, got status=%q err=%q msg=%q", tc.name, res.Status, res.Error, res.Message)
				continue
			}
			if !strings.Contains(res.Message, tc.want) {
				t.Errorf("%s: msg %q missing %q", tc.name, res.Message, tc.want)
			}
		}
	})

	t.Run("exact find, point tap, swipe from/to, waitFor timeout/gone, log cap", func(t *testing.T) {
		res := s.RunScript(context.Background(), RunScriptRequest{
			Script: `
launch("Settings");
const exactHit = find({ text: "Wi-Fi", exact: true });
const exactMiss = find({ text: "Wi", exact: true });
const wMiss = waitFor({ text: "Never Appears", role: "button", timeout_ms: 40 });
const wGone = waitFor({ text: "Never Appears", role: "button", gone: true, timeout_ms: 40 });
swipe({ from: { x: 500, y: 1200 }, to: { x: 500, y: 600 }, duration_ms: 150 });
launch("Calculator");
const seven = find({ text: "7", exact: true });
tap(seven.x, seven.y);
for (let i = 0; i < 60; i++) log("line-" + i + "-" + "x".repeat(600));
return {
  exactHit: Boolean(exactHit),
  exactMiss: Boolean(exactMiss),
  wMiss: wMiss.matched,
  wGone: wGone.matched
};
`,
		})
		mustStatus(t, res, StatusSettled)
		if res.Script.ResultJSON != `{"exactHit":true,"exactMiss":false,"wMiss":false,"wGone":true}` {
			t.Fatalf("result = %q", res.Script.ResultJSON)
		}
		if len(res.Script.Logs) != maxScriptLogs {
			t.Fatalf("logs len = %d, want %d", len(res.Script.Logs), maxScriptLogs)
		}
		if len(res.Script.Logs[0]) > maxScriptLogLineLen+len("…") {
			t.Fatalf("log line not truncated: len=%d", len(res.Script.Logs[0]))
		}
	})

	t.Run("CallBudget caps script timeout_ms", func(t *testing.T) {
		gb, _ := newTestGateway(t, func(o *Options) { o.CallBudget = 150 * time.Millisecond })
		sb, _ := connect(t, gb, "Budget clamp")
		start := time.Now()
		res := sb.RunScript(context.Background(), RunScriptRequest{
			Script:    `while (true) {}`,
			TimeoutMS: 30000,
		})
		if time.Since(start) > 2*time.Second {
			t.Fatalf("CallBudget did not cap timeout_ms")
		}
		if res.Error != ErrInternal || res.Script == nil || res.Script.Status != "timeout" {
			t.Fatalf("want timeout capped by CallBudget, got %+v", res)
		}
	})

	t.Run("no phone connected returns invalid_argument", func(t *testing.T) {
		s2 := g.OpenSession(agent)
		t.Cleanup(s2.Close)
		res := s2.RunScript(context.Background(), RunScriptRequest{Script: `return 1;`})
		if res.Error != ErrInvalidArgument {
			t.Fatalf("want ErrInvalidArgument without phone_connect, got %+v", res)
		}
	})
}

type scriptTransitionDevice struct {
	*demo.Device
	mu     sync.Mutex
	stage  int
	tapped []screen.Point
}

func (d *scriptTransitionDevice) Observe(ctx context.Context, opt driver.ObserveOptions) (*screen.Screen, error) {
	s, err := d.Device.Observe(ctx, opt)
	if err != nil {
		return nil, err
	}
	d.mu.Lock()
	stage := d.stage
	d.mu.Unlock()
	if stage == 0 {
		return s, nil
	}
	out := &screen.Screen{
		Width: 1080, Height: 2400,
		App:        screen.App{ID: "com.demo.dinely", Name: "Dinely"},
		CapturedAt: time.Now(),
	}
	if stage == 1 {
		out.Elements = []screen.Element{
			{Role: screen.RoleText, Label: "Review", ID: "title", Path: "root", Bounds: screen.Rect{X: 40, Y: 200, W: 1000, H: 100}, Source: screen.SourceTree},
			{Role: screen.RoleButton, Label: "Continue", ID: "btn_continue", Path: "root", Bounds: screen.Rect{X: 100, Y: 500, W: 880, H: 200}, Source: screen.SourceTree},
		}
	} else {
		out.Elements = []screen.Element{
			{Role: screen.RoleText, Label: "Checkout", ID: "title", Path: "root", Bounds: screen.Rect{X: 40, Y: 200, W: 1000, H: 100}, Source: screen.SourceTree},
			{Role: screen.RoleButton, Label: "Place order", ID: "btn_pay", Path: "root", Bounds: screen.Rect{X: 100, Y: 500, W: 880, H: 200}, Source: screen.SourceTree},
			{Role: screen.RoleButton, Label: "Confirm Details", ID: "btn_confirm", Path: "root", Bounds: screen.Rect{X: 100, Y: 800, W: 880, H: 200}, Source: screen.SourceTree},
		}
	}
	return out, nil
}

func (d *scriptTransitionDevice) Tap(ctx context.Context, p screen.Point, opt driver.TapOptions) error {
	d.mu.Lock()
	d.tapped = append(d.tapped, p)
	d.mu.Unlock()
	return nil
}

func TestRunScriptObserveAndWaitForInvalidateReuse(t *testing.T) {
	t.Run("blocked app after observe is enforced", func(t *testing.T) {
		g, dev := newTestGateway(t)
		s, _ := connect(t, g, "Blocked app after observe")

		go func() {
			time.Sleep(40 * time.Millisecond)
			dev.Show("wallet")
		}()

		res := s.RunScript(context.Background(), RunScriptRequest{
			Script: `
launch("Dinely");
observe({ wait_ms: 500 });
tap(540, 600);
return "bypassed";
`,
		})
		mustStatus(t, res, StatusBlocked)
	})

	t.Run("blocked app after sleep is enforced", func(t *testing.T) {
		g, dev := newTestGateway(t)
		s, _ := connect(t, g, "Blocked app after sleep")

		go func() {
			time.Sleep(30 * time.Millisecond)
			dev.Show("wallet")
		}()

		res := s.RunScript(context.Background(), RunScriptRequest{
			Script: `
launch("Dinely");
sleep(120);
tap(540, 600);
return "bypassed";
`,
		})
		mustStatus(t, res, StatusBlocked)
		if res.Script == nil || res.Script.ResultJSON != "" {
			t.Fatalf("want aborted script with empty ResultJSON, got %+v", res.Script)
		}
	})

	t.Run("payment and read_only policy enforced after observe", func(t *testing.T) {
		base := demo.NewDevice("pixel", "Pixel 9", driver.Android)
		dev := &scriptTransitionDevice{Device: base, stage: 1}
		g := newDevGateway(t, base, dev, func(o *Options) { o.MaxBlock = 50 * time.Millisecond })
		s := g.OpenSession(agent)
		t.Cleanup(s.Close)
		mustStatus(t, s.Connect(context.Background(), ConnectRequest{Task: "Browse only", ReadOnly: true}), StatusSettled)

		go func() {
			time.Sleep(50 * time.Millisecond)
			dev.mu.Lock()
			dev.stage = 2
			dev.mu.Unlock()
		}()

		res := s.RunScript(context.Background(), RunScriptRequest{
			Script: `
swipe("up");
observe({ wait_ms: 500 });
const pay = find("Place order");
tap(pay.x, pay.y);
return "bypassed";
`,
		})
		dev.mu.Lock()
		tapped := append([]screen.Point(nil), dev.tapped...)
		dev.mu.Unlock()
		mustStatus(t, res, StatusBlocked)
		if res.Rule != "Read-only" || len(tapped) != 0 {
			t.Fatalf("want Read-only block with 0 taps, got rule=%q tapped=%v", res.Rule, tapped)
		}
	})

	t.Run("tap new element after waitFor text succeeds", func(t *testing.T) {
		base := demo.NewDevice("pixel", "Pixel 9", driver.Android)
		dev := &scriptTransitionDevice{Device: base, stage: 1}
		g := newDevGateway(t, base, dev)
		s, _ := connect(t, g, "Wait text then tap")

		go func() {
			time.Sleep(50 * time.Millisecond)
			dev.mu.Lock()
			dev.stage = 2
			dev.mu.Unlock()
		}()

		res := s.RunScript(context.Background(), RunScriptRequest{
			Script: `
swipe("up");
waitFor("Confirm Details", { timeout_ms: 2000 });
tap(find("Confirm Details"));
return { ok: true };
`,
		})
		mustStatus(t, res, StatusSettled)
		dev.mu.Lock()
		nTaps := len(dev.tapped)
		dev.mu.Unlock()
		if nTaps != 1 {
			t.Fatalf("taps = %d, want 1", nTaps)
		}
	})

	t.Run("tap new element after waitFor element succeeds", func(t *testing.T) {
		base := demo.NewDevice("pixel", "Pixel 9", driver.Android)
		dev := &scriptTransitionDevice{Device: base, stage: 1}
		g := newDevGateway(t, base, dev)
		s, _ := connect(t, g, "Wait element then tap")

		go func() {
			time.Sleep(50 * time.Millisecond)
			dev.mu.Lock()
			dev.stage = 2
			dev.mu.Unlock()
		}()

		res := s.RunScript(context.Background(), RunScriptRequest{
			Script: `
swipe("up");
const w = waitFor({ text: "Confirm Details", role: "button", timeout_ms: 2000 });
tap(w.element);
return { matched: w.matched };
`,
		})
		mustStatus(t, res, StatusSettled)
		if res.Script.ResultJSON != `{"matched":true}` {
			t.Fatalf("result = %q, want {\"matched\":true}", res.Script.ResultJSON)
		}
	})
}

func TestRunScriptWaitPredicateCircularValue(t *testing.T) {
	g, _ := newTestGateway(t)
	s, _ := connect(t, g, "Circular waitPredicate")

	t.Run("cyclic value fails serialization cleanly without hanging", func(t *testing.T) {
		done := make(chan *Result, 1)
		go func() {
			done <- s.RunScript(context.Background(), RunScriptRequest{
				Script:    `return waitFor((sc) => { const o = {}; o.self = o; return o; });`,
				TimeoutMS: 500,
			})
		}()

		select {
		case res := <-done:
			if res.Error != ErrInvalidArgument || res.Script == nil || res.Script.Status != "script_error" {
				t.Fatalf("want ErrInvalidArgument/script_error for cyclic value, got status=%q err=%q script=%+v",
					res.Status, res.Error, res.Script)
			}
			if !strings.Contains(res.Message, "JSON") {
				t.Fatalf("want JSON serialization error, got %q", res.Message)
			}
		case <-time.After(1500 * time.Millisecond):
			t.Fatal("RunScript hung on cyclic value returned by waitFor(predicate)")
		}
	})

	t.Run("normal object value is preserved", func(t *testing.T) {
		res := s.RunScript(context.Background(), RunScriptRequest{
			Script: `
launch("Settings");
const w = waitFor((sc) => ({ app: sc.app.name, count: sc.elements.length }));
return { matched: w.matched, app: w.value.app, hasCount: w.value.count > 0 };
`,
		})
		mustStatus(t, res, StatusSettled)
		if res.Script.ResultJSON != `{"app":"Settings","hasCount":true,"matched":true}` &&
			res.Script.ResultJSON != `{"matched":true,"app":"Settings","hasCount":true}` {
			t.Fatalf("unexpected predicate result: %q", res.Script.ResultJSON)
		}
	})
}

func TestRunScriptTakeOverAndTimeoutDuringWaitAndObserve(t *testing.T) {
	t.Run("takeover interrupts waitFor text immediately", func(t *testing.T) {
		g, _ := newTestGateway(t)
		s, _ := connect(t, g, "TakeOver during waitFor")

		go func() {
			time.Sleep(50 * time.Millisecond)
			_ = g.TakeOver("pixel")
		}()

		start := time.Now()
		res := s.RunScript(context.Background(), RunScriptRequest{
			Script:    `waitFor("Never Appears", { timeout_ms: 3000 }); return "done";`,
			TimeoutMS: 5000,
		})
		elapsed := time.Since(start)
		if elapsed > 500*time.Millisecond {
			t.Fatalf("TakeOver failed to interrupt waitFor(text): blocked for %v (status=%q)", elapsed, res.Status)
		}
		mustStatus(t, res, StatusTookOver)
		if res.Script == nil || res.Script.Status != string(StatusTookOver) {
			t.Fatalf("want Script.Status=%q, got %+v", StatusTookOver, res.Script)
		}
	})

	t.Run("takeover interrupts observe wait_ms immediately", func(t *testing.T) {
		g, _ := newTestGateway(t)
		s, _ := connect(t, g, "TakeOver during observe")

		go func() {
			time.Sleep(50 * time.Millisecond)
			_ = g.TakeOver("pixel")
		}()

		start := time.Now()
		res := s.RunScript(context.Background(), RunScriptRequest{
			Script:    `observe({ wait_ms: 3000 }); return "done";`,
			TimeoutMS: 5000,
		})
		elapsed := time.Since(start)
		if elapsed > 500*time.Millisecond {
			t.Fatalf("TakeOver failed to interrupt observe(wait_ms): blocked for %v (status=%q)", elapsed, res.Status)
		}
		mustStatus(t, res, StatusTookOver)
		if res.Script == nil || res.Script.Status != string(StatusTookOver) {
			t.Fatalf("want Script.Status=%q, got %+v", StatusTookOver, res.Script)
		}
	})

	t.Run("takeover interrupts slow observe immediately", func(t *testing.T) {
		base := demo.NewDevice("pixel", "Pixel 9", driver.Android)
		dev := &scriptSettingsDevice{Device: base}
		g := newDevGateway(t, base, dev)
		s := g.OpenSession(agent)
		t.Cleanup(s.Close)
		mustStatus(t, s.Connect(context.Background(), ConnectRequest{Task: "Slow observe takeover"}), StatusSettled)
		dev.mu.Lock()
		dev.observeLag = 800 * time.Millisecond
		dev.mu.Unlock()

		go func() {
			time.Sleep(50 * time.Millisecond)
			_ = g.TakeOver("pixel")
		}()

		res := s.RunScript(context.Background(), RunScriptRequest{
			Script:    `observe(); return "done";`,
			TimeoutMS: 5000,
		})
		mustStatus(t, res, StatusTookOver)
		if res.Script == nil || res.Script.Status != string(StatusTookOver) {
			t.Fatalf("want Script.Status=%q, got %+v", StatusTookOver, res.Script)
		}
		if res.Script.Timings.ObserveMS > 400 {
			t.Fatalf("TakeOver failed to cancel in-flight observe(): observe_ms=%d (want <= 400)", res.Script.Timings.ObserveMS)
		}
	})

	t.Run("script timeout during waitFor text reports timeout", func(t *testing.T) {
		g, _ := newTestGateway(t)
		s, _ := connect(t, g, "Timeout during waitFor text")

		res := s.RunScript(context.Background(), RunScriptRequest{
			Script:    `waitFor("Never Appears", { timeout_ms: 5000 }); return "done";`,
			TimeoutMS: 200,
		})
		if res.Error != ErrInternal || res.Script == nil || res.Script.Status != "timeout" || !strings.Contains(res.Message, "timed out") {
			t.Fatalf("want timeout status and message, got err=%q msg=%q script=%+v", res.Error, res.Message, res.Script)
		}
	})

	t.Run("script timeout during observe wait_ms reports timeout", func(t *testing.T) {
		g, _ := newTestGateway(t)
		s, _ := connect(t, g, "Timeout during observe")

		res := s.RunScript(context.Background(), RunScriptRequest{
			Script:    `observe({ wait_ms: 5000 }); return "done";`,
			TimeoutMS: 200,
		})
		if res.Error != ErrInternal || res.Script == nil || res.Script.Status != "timeout" || !strings.Contains(res.Message, "timed out") {
			t.Fatalf("want timeout status and message, got err=%q msg=%q script=%+v", res.Error, res.Message, res.Script)
		}
	})

	t.Run("script timeout during waitFor element reports timeout", func(t *testing.T) {
		g, _ := newTestGateway(t)
		s, _ := connect(t, g, "Timeout during waitFor element")

		res := s.RunScript(context.Background(), RunScriptRequest{
			Script:    `waitFor({ text: "Never Appears", role: "button", timeout_ms: 5000 }); return "done";`,
			TimeoutMS: 200,
		})
		if res.Error != ErrInternal || res.Script == nil || res.Script.Status != "timeout" || !strings.Contains(res.Message, "timed out") {
			t.Fatalf("want timeout status and message, got err=%q msg=%q script=%+v", res.Error, res.Message, res.Script)
		}
	})
}

func TestRunScriptWaitForAnyAndAreaWithElementFilters(t *testing.T) {
	g, _ := newTestGateway(t)
	s, _ := connect(t, g, "waitFor any/area filters")

	t.Run("any with exact misses nonexistent texts and matches exact hit", func(t *testing.T) {
		res := s.RunScript(context.Background(), RunScriptRequest{
			Script: `
launch("Settings");
const miss = waitFor({ any: ["NeverA", "NeverB"], exact: true, timeout_ms: 60 });
const subMiss = waitFor({ any: ["Wi", "Blue"], exact: true, timeout_ms: 60 });
const hit = waitFor({ any: ["NeverA", "Wi-Fi"], exact: true, timeout_ms: 500 });
return {
  miss: miss.matched,
  subMiss: subMiss.matched,
  hit: hit.matched,
  hitLabel: hit.element ? hit.element.label : null
};
`,
		})
		mustStatus(t, res, StatusSettled)
		var out struct {
			Miss     bool   `json:"miss"`
			SubMiss  bool   `json:"subMiss"`
			Hit      bool   `json:"hit"`
			HitLabel string `json:"hitLabel"`
		}
		if err := json.Unmarshal([]byte(res.Script.ResultJSON), &out); err != nil {
			t.Fatalf("unmarshal %q: %v", res.Script.ResultJSON, err)
		}
		if out.Miss || out.SubMiss || !out.Hit || out.HitLabel != "Wi-Fi" {
			t.Fatalf("unexpected any+exact result: %+v", out)
		}
	})

	t.Run("empty any with exact is rejected", func(t *testing.T) {
		res := s.RunScript(context.Background(), RunScriptRequest{
			Script: `waitFor({ any: [], exact: true, timeout_ms: 60 });`,
		})
		if res.Error != ErrInvalidArgument {
			t.Fatalf("want ErrInvalidArgument for empty any, got status=%q err=%q msg=%q", res.Status, res.Error, res.Message)
		}
	})

	t.Run("area with role filters element coordinates", func(t *testing.T) {
		res := s.RunScript(context.Background(), RunScriptRequest{
			Script: `
launch("Settings");
const miss = waitFor({ text: "Wi-Fi", role: "switch", area: { x: 0, y: 0, width: 1, height: 1 }, timeout_ms: 60 });
const hit = waitFor({ text: "Wi-Fi", role: "switch", area: { x: 0, y: 0, width: 1080, height: 2400 }, timeout_ms: 500 });
const findMiss = find({ text: "Wi-Fi", role: "switch", area: { x: 0, y: 0, width: 1, height: 1 } });
const findHit = find({ any: ["NeverA", "Wi-Fi"], exact: true, area: { x: 0, y: 0, width: 1080, height: 2400 } });
return {
  miss: miss.matched,
  hit: hit.matched,
  findMiss: Boolean(findMiss),
  findHit: findHit ? findHit.label : null
};
`,
		})
		mustStatus(t, res, StatusSettled)
		var out struct {
			Miss     bool   `json:"miss"`
			Hit      bool   `json:"hit"`
			FindMiss bool   `json:"findMiss"`
			FindHit  string `json:"findHit"`
		}
		if err := json.Unmarshal([]byte(res.Script.ResultJSON), &out); err != nil {
			t.Fatalf("unmarshal %q: %v", res.Script.ResultJSON, err)
		}
		if out.Miss || !out.Hit || out.FindMiss || out.FindHit != "Wi-Fi" {
			t.Fatalf("unexpected area+role result: %+v", out)
		}
	})
}

func TestRunScriptLogTruncatesValidUTF8(t *testing.T) {
	g, _ := newTestGateway(t)
	s, _ := connect(t, g, "UTF-8 log")

	res := s.RunScript(context.Background(), RunScriptRequest{
		Script: `
log("你".repeat(250));
log("😀".repeat(200));
return "ok";
`,
	})
	mustStatus(t, res, StatusSettled)
	if len(res.Script.Logs) != 2 {
		t.Fatalf("logs len = %d, want 2", len(res.Script.Logs))
	}
	for i, line := range res.Script.Logs {
		if !utf8.ValidString(line) {
			t.Fatalf("log[%d] is invalid UTF-8 (len=%d)", i, len(line))
		}
		if len(line) > maxScriptLogLineLen+len("…") {
			t.Fatalf("log[%d] exceeds limit: len=%d", i, len(line))
		}
		if !strings.HasSuffix(line, "…") {
			t.Fatalf("log[%d] missing ellipsis suffix", i)
		}
	}
}

func TestRunScriptDurationOverflowBounds(t *testing.T) {
	g, _ := newTestGateway(t)
	s, _ := connect(t, g, "Overflow bounds")

	cases := []struct {
		name   string
		script string
	}{
		{"sleep_int64_overflow", `sleep(18446744073710); return "ok";`},
		{"sleep_float_overflow", `sleep(1e20); return "ok";`},
		{"observe_wait_ms_overflow", `observe({ wait_ms: 18446744073710 }); return "ok";`},
		{"waitFor_timeout_ms_overflow", `waitFor("9:41", { timeout_ms: 18446744073710 }); return "ok";`},
		{"settle_ms_overflow", `tap(2, { settle_ms: 18446744073710 }); return "ok";`},
		{"unsafe_js_float_integer", `find({ ref: 1e16 }); return "ok";`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := s.RunScript(context.Background(), RunScriptRequest{Script: tc.script})
			if res.Error != ErrInvalidArgument {
				t.Fatalf("want ErrInvalidArgument for overflow duration, got status=%q err=%q msg=%q",
					res.Status, res.Error, res.Message)
			}
		})
	}
}

func TestRunScriptPauseDeviceStatus(t *testing.T) {
	g, _ := newTestGateway(t)
	s, _ := connect(t, g, "Pause device")
	go func() {
		time.Sleep(40 * time.Millisecond)
		_ = g.PauseDevice("pixel")
	}()
	res := s.RunScript(context.Background(), RunScriptRequest{
		Script:    `while (true) {}`,
		TimeoutMS: 5000,
	})
	if res.Error != ErrDevicePaused || res.Script == nil || res.Script.Status != string(ErrDevicePaused) || res.Screen != nil {
		t.Fatalf("want error=device_paused, Script.Status=%q and nil screen, got status=%q err=%q screen=%v script=%+v",
			ErrDevicePaused, res.Status, res.Error, res.Screen != nil, res.Script)
	}
}

func TestRunScriptObserveAndWaitTextAbort(t *testing.T) {
	t.Run("observe aborts on locked device", func(t *testing.T) {
		g, dev := newTestGateway(t)
		s, _ := connect(t, g, "Observe locked device")
		dev.SetLocked(true)

		res := s.RunScript(context.Background(), RunScriptRequest{
			Script: `observe(); return "kept-going";`,
		})
		mustStatus(t, res, StatusLocked)
		if res.Script == nil || res.Script.Status != string(StatusLocked) || res.Script.ResultJSON != "" {
			t.Fatalf("want StatusLocked with empty ResultJSON, got status=%q script=%+v", res.Status, res.Script)
		}
	})

	t.Run("waitFor text aborts on out-of-bounds area", func(t *testing.T) {
		g, _ := newTestGateway(t)
		s, _ := connect(t, g, "waitFor out-of-bounds area")

		res := s.RunScript(context.Background(), RunScriptRequest{
			Script: `const w = waitFor("Settings", { area: { x: 5000, y: 5000, width: 100, height: 100 }, timeout_ms: 500 }); return { kept: true, matched: Boolean(w && w.matched) };`,
		})
		if res.Error != ErrInvalidArgument {
			t.Fatalf("want ErrInvalidArgument for out-of-bounds area, got status=%q err=%q msg=%q", res.Status, res.Error, res.Message)
		}
		if !strings.Contains(res.Message, "outside the screen") {
			t.Fatalf("want outside-the-screen message, got %q", res.Message)
		}
		if res.Script == nil || res.Script.ResultJSON != "" {
			t.Fatalf("want aborted script with empty ResultJSON, got %+v", res.Script)
		}
	})
}

func TestRunScriptCallStackLimit(t *testing.T) {
	g, _ := newTestGateway(t)
	s, _ := connect(t, g, "Call stack limit")

	t.Run("infinite recursion fails cleanly with script_error", func(t *testing.T) {
		res := s.RunScript(context.Background(), RunScriptRequest{
			Script:    `function f(){ return f(); } f();`,
			TimeoutMS: 1000,
		})
		if res.Error != ErrInvalidArgument || res.Script == nil || res.Script.Status != "script_error" {
			t.Fatalf("want ErrInvalidArgument/script_error for infinite recursion, got status=%q err=%q msg=%q script=%+v",
				res.Status, res.Error, res.Message, res.Script)
		}
	})

	t.Run("recursion beyond scriptCallStackLimit is rejected", func(t *testing.T) {
		res := s.RunScript(context.Background(), RunScriptRequest{
			Script:    `function f(n){ return n <= 0 ? "ok" : f(n - 1); } return f(300);`,
			TimeoutMS: 1000,
		})
		if res.Error != ErrInvalidArgument || res.Script == nil || res.Script.Status != "script_error" {
			t.Fatalf("want ErrInvalidArgument/script_error for depth > %d, got status=%q err=%q msg=%q script=%+v",
				scriptCallStackLimit, res.Status, res.Error, res.Message, res.Script)
		}
	})
}
