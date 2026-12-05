package mcp

import (
	"context"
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

type mcpScrollSettingsDevice struct {
	*demo.Device
	mu      sync.Mutex
	page    int
	enabled bool
}

func (d *mcpScrollSettingsDevice) Observe(ctx context.Context, opt driver.ObserveOptions) (*screen.Screen, error) {
	s, err := d.Device.Observe(ctx, opt)
	if err != nil || s.App.Name != "Settings" || s.Locked {
		return s, err
	}
	d.mu.Lock()
	page, enabled := d.page, d.enabled
	d.mu.Unlock()
	out := &screen.Screen{
		Width: s.Width, Height: s.Height, App: s.App, Orientation: s.Orientation, CapturedAt: time.Now(),
	}
	addRow := func(y int, role, label, id string, states ...string) {
		out.Elements = append(out.Elements, screen.Element{
			Role: role, Label: label, ID: id, Path: "settings/list",
			Bounds: screen.Rect{X: 40, Y: y, W: s.Width - 80, H: 140}, States: states, Source: screen.SourceTree,
		})
	}
	addRow(180, screen.RoleText, "Settings", "settings:title")
	if page == 0 {
		addRow(360, screen.RoleSwitch, "Wi-Fi", "settings:wifi", screen.StateChecked)
		addRow(540, screen.RoleButton, "Display", "settings:display")
	} else {
		var st []string
		if enabled {
			st = []string{screen.StateChecked}
		}
		addRow(360, screen.RoleSwitch, "Dark Mode", "settings:dark", st...)
		addRow(540, screen.RoleButton, "About", "settings:about")
	}
	return out, nil
}

func (d *mcpScrollSettingsDevice) Tap(ctx context.Context, p screen.Point, opt driver.TapOptions) error {
	cur, err := d.Observe(ctx, driver.ObserveOptions{})
	if err == nil && cur.App.Name == "Settings" {
		d.mu.Lock()
		if d.page >= 1 && p.Y >= 360 && p.Y < 500 {
			d.enabled = !d.enabled
			d.mu.Unlock()
			return nil
		}
		d.mu.Unlock()
	}
	return d.Device.Tap(ctx, p, opt)
}

func (d *mcpScrollSettingsDevice) Swipe(ctx context.Context, from, to screen.Point, dur time.Duration) error {
	d.mu.Lock()
	if to.Y < from.Y && d.page < 1 {
		d.page++
	} else if to.Y > from.Y && d.page > 0 {
		d.page--
	}
	d.mu.Unlock()
	return d.Device.Swipe(ctx, from, to, dur)
}

func (d *mcpScrollSettingsDevice) Launch(ctx context.Context, app string) error {
	d.mu.Lock()
	d.page = 0
	d.mu.Unlock()
	return d.Device.Launch(ctx, app)
}

type customProvider struct {
	base *demo.Device
	dev  driver.Device
}

func (p *customProvider) Name() string              { return "fake" }
func (p *customProvider) Platform() driver.Platform { return driver.Android }
func (p *customProvider) List(context.Context) ([]driver.Info, error) {
	return []driver.Info{p.base.Info()}, nil
}
func (p *customProvider) Open(context.Context, string) (driver.Device, error) {
	return p.dev, nil
}

func TestPhoneRunScriptMCPWorkflow(t *testing.T) {
	base := demo.NewDevice("pixel", "Pixel 9", driver.Android)
	dev := &mcpScrollSettingsDevice{Device: base}
	pol := policy.Default()
	for cat, e := range demo.PolicyApps() {
		pol.AddApps(cat, e)
	}
	g, err := gateway.New(gateway.Options{
		Providers:      []driver.Provider{&customProvider{base: base, dev: dev}},
		Policy:         pol,
		TrustNewAgents: true,
		NoScreenshots:  true,
		SettleMax:      200 * time.Millisecond,
		PollInterval:   5 * time.Millisecond,
		MaxBlock:       60 * time.Millisecond,
		DiscoverEvery:  20 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { g.Close() })
	h := &harness{g: g, dev: base, srv: New(g, "test")}
	c := h.connect(t, "codex")

	text, isErr := c.call(t, "phone_connect", map[string]any{"task": "Enable Dark Mode"})
	if isErr || !strings.HasPrefix(text, "settled") {
		t.Fatalf("connect: %s", text)
	}

	script := `
launch("Settings");
let sw = null;
for (let i = 0; i < 4; i++) {
  sw = find({ text: "Dark Mode", role: "switch" });
  if (sw) break;
  swipe("up");
}
if (!sw) return { found: false };
const wasOn = sw.checked;
if (!wasOn) {
  log("toggling Dark Mode");
  tap(sw);
  waitFor({ text: "Dark Mode", role: "switch", checked: true, timeout_ms: 2000 });
}
const after = find({ text: "Dark Mode", role: "switch" });
return { found: true, toggled: !wasOn, on: Boolean(after && after.checked) };
`

	// Single MCP call completes the whole Settings scroll-find-toggle-verify workflow!
	text, isErr = c.call(t, "phone_run_script", map[string]any{
		"script": script,
		"intent": "Enable Dark Mode in Settings",
	})
	if isErr {
		t.Fatalf("phone_run_script failed:\n%s", text)
	}
	header := firstLine(text)
	for _, want := range []string{"settled", "Pixel 9", "actions: 3/20", "observe_ms:", "action_ms:", "total_ms:"} {
		if !strings.Contains(header, want) {
			t.Fatalf("header missing %q: %s", want, header)
		}
	}
	for _, want := range []string{
		`result: {"found":true,"toggled":true,"on":true}`,
		"logs:\n- toggling Dark Mode",
		`switch "Dark Mode"`,
		"checked",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("output missing %q:\n%s", want, text)
		}
	}

	// Infinite loop times out cleanly over MCP with isError=true.
	text, isErr = c.call(t, "phone_run_script", map[string]any{
		"device":     "pixel",
		"script":     "while (true) {}",
		"timeout_ms": 150,
	})
	if !isErr || !strings.Contains(text, "error: internal") || !strings.Contains(text, "timed out") {
		t.Fatalf("timeout output:\n%s (isErr=%v)", text, isErr)
	}

	// max_actions is passed through MCP and enforced.
	text, isErr = c.call(t, "phone_run_script", map[string]any{
		"device":      "pixel",
		"script":      `swipe("up"); swipe("down");`,
		"max_actions": 1,
	})
	if !isErr || !strings.Contains(text, "max_actions") || !strings.Contains(firstLine(text), "actions: 1/1") {
		t.Fatalf("max_actions output:\n%s (isErr=%v)", text, isErr)
	}
}

func TestPhoneRunScriptMCPApprovalAndReadOnly(t *testing.T) {
	t.Run("approval_pending surfaces approval_id and rule", func(t *testing.T) {
		h := newHarness(t, func(o *gateway.Options) { o.MaxBlock = 50 * time.Millisecond })
		c := h.connect(t, "codex")
		c.call(t, "phone_connect", map[string]any{"task": "Order lunch"})

		text, isErr := c.call(t, "phone_run_script", map[string]any{
			"intent": "Buy chicken rice bowl",
			"script": `
launch("Dinely");
tap(find("Orders"));
tap(find("Reorder"));
tap(find("Cart"));
tap(find("Place order"));
return { ok: true };
`,
		})
		if isErr {
			t.Fatalf("approval_pending should not be isError:\n%s", text)
		}
		header := firstLine(text)
		for _, want := range []string{"approval_pending", "approval_id:", "rule: Payments", "actions: 5/20"} {
			if !strings.Contains(header, want) {
				t.Fatalf("header missing %q: %s", want, header)
			}
		}
		if strings.Contains(text, "result:") {
			t.Fatalf("script should have halted before return:\n%s", text)
		}
		needs := h.g.Needs()
		if len(needs) != 1 || !strings.Contains(needs[0].Detail, "Buy chicken rice bowl") {
			t.Fatalf("approval need should include script intent, got %+v", needs)
		}
	})

	t.Run("read_only blocks pay tap", func(t *testing.T) {
		h := newHarness(t)
		c := h.connect(t, "codex")
		c.call(t, "phone_connect", map[string]any{"task": "Check cart", "read_only": true})

		text, isErr := c.call(t, "phone_run_script", map[string]any{
			"script": `
launch("Dinely");
tap(find("Orders"));
tap(find("Reorder"));
tap(find("Cart"));
tap(find("Place order"));
return { ok: true };
`,
		})
		if isErr {
			t.Fatalf("blocked_by_policy should not be isError:\n%s", text)
		}
		header := firstLine(text)
		if !strings.Contains(header, "blocked_by_policy") || !strings.Contains(header, "rule: Read-only") {
			t.Fatalf("unexpected header: %s\n%s", header, text)
		}
	})
}

func TestPhoneRunScriptMCPDevicePassthrough(t *testing.T) {
	t.Run("explicit unknown device is rejected", func(t *testing.T) {
		h := newHarness(t)
		c := h.connect(t, "codex")
		text, isErr := c.call(t, "phone_connect", map[string]any{"task": "Check device routing"})
		if isErr || !strings.HasPrefix(text, "settled") {
			t.Fatalf("connect: %s", text)
		}

		text, isErr = c.call(t, "phone_run_script", map[string]any{
			"device": "unknown-phone",
			"script": `return "should-not-run";`,
		})
		if !isErr || !strings.Contains(text, "No phone matches") {
			t.Fatalf("want error for unknown device, got isErr=%v:\n%s", isErr, text)
		}
	})

	t.Run("targets explicit device when two phones are connected", func(t *testing.T) {
		pixel := demo.NewDevice("pixel", "Pixel 9", driver.Android)
		iphone := demo.NewDevice("iphone", "iPhone 16", driver.IOS)
		iphone.Show("cart")
		pol := policy.Default()
		for cat, e := range demo.PolicyApps() {
			pol.AddApps(cat, e)
		}
		g, err := gateway.New(gateway.Options{
			Providers:      []driver.Provider{demo.NewProvider(driver.Android, pixel), demo.NewProvider(driver.IOS, iphone)},
			Policy:         pol,
			TrustNewAgents: true,
			NoScreenshots:  true,
			SettleMax:      200 * time.Millisecond,
			PollInterval:   5 * time.Millisecond,
			MaxBlock:       60 * time.Millisecond,
			DiscoverEvery:  20 * time.Millisecond,
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { g.Close() })
		h := &harness{g: g, dev: pixel, srv: New(g, "test")}
		c := h.connect(t, "codex")

		if text, isErr := c.call(t, "phone_connect", map[string]any{"device": "pixel", "task": "Check pixel"}); isErr {
			t.Fatalf("connect pixel: %s", text)
		}
		if text, isErr := c.call(t, "phone_connect", map[string]any{"device": "iphone", "task": "Check iphone"}); isErr {
			t.Fatalf("connect iphone: %s", text)
		}

		text, isErr := c.call(t, "phone_run_script", map[string]any{
			"device": "  iphone  ",
			"script": `return screen().app.name;`,
		})
		if isErr {
			t.Fatalf("phone_run_script on iphone failed:\n%s", text)
		}
		if !strings.Contains(firstLine(text), "iPhone 16") || !strings.Contains(text, `result: "Dinely"`) {
			t.Fatalf("want iPhone 16 Dinely result, got:\n%s", text)
		}
	})
}
