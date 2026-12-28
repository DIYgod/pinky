package policy

import (
	"testing"

	"github.com/DIYgod/pinky/internal/screen"
)

func passwordType(app screen.App, label string, locked bool) Input {
	target := &screen.Element{Role: screen.RoleInput, Label: label, States: []string{screen.StatePassword}}
	return Input{Op: OpType, App: app, Target: target, Text: "s3cret", Screen: &screen.Screen{App: app, Locked: locked}}
}

// Full trust lets ordinary risky actions and blocked apps through, while
// Pinky's own screen, the phone's passcode fields and unsafe links stay
// refused. Turning it off restores every policy decision.
func TestFullTrustEvaluate(t *testing.T) {
	e := commitsEngine(t)
	if e.FullTrust() {
		t.Fatal("Full trust is on by default")
	}
	payment := tap(dinely, "Place order · $12.80")
	if v := e.Evaluate(payment); v.Decision != Ask || v.Rule != "Payments" {
		t.Fatalf("before Full trust: %+v", v)
	}
	readOnly := Input{Op: OpTap, App: chase, Target: button("Accounts"), ReadOnly: true, ReadOnlyAccess: true,
		TaskApps: []string{"com.dinely.app"}, Scoped: true, ScopeApps: []string{"com.dinely.app"}}
	if v := e.Evaluate(readOnly); v.Decision != Deny {
		t.Fatalf("before Full trust, read-only/scope/blocked: %+v", v)
	}
	password := passwordType(whatsapp, "Password", false)
	if v := e.Evaluate(password); v.Decision != Deny || v.Rule != RuleCredentials {
		t.Fatalf("before Full trust, password: %+v", v)
	}

	e.SetFullTrust(true)
	if !e.FullTrust() {
		t.Fatal("Full trust did not turn on")
	}
	for name, in := range map[string]Input{
		"payment":        payment,
		"delete":         tap(dinely, "Delete"),
		"send message":   {Op: OpType, App: whatsapp, Text: "hi", Submit: true, Target: &screen.Element{Role: screen.RoleInput, Label: "Message"}},
		"blocked app":    tap(chase, "Accounts"),
		"launch blocked": {Op: OpLaunch, Launch: chase},
		"read-only":      readOnly,
		"password":       password,
		"otp":            passwordType(whatsapp, "Verification code", false),
		"virtual password": func() Input {
			in := passwordType(whatsapp, "Password", false)
			in.Virtual = true
			return in
		}(),
	} {
		if v := e.Evaluate(in); v.Decision != Allow {
			t.Errorf("Full trust %s: %+v, want Allow", name, v)
		}
	}

	for _, app := range []screen.App{chase, settings, {ID: "com.example.blocked", Name: "Blocked"}} {
		for _, op := range []Op{OpInstall, OpUninstall, OpStop} {
			if v := e.Evaluate(appIn3(op, app)); v.Decision != Allow {
				t.Errorf("Full trust %s %s: %+v, want Allow", op, app.Name, v)
			}
		}
	}

	// Hard invariants remain.
	pinky := screen.App{ID: "app.pinky.companion", Name: "Pinky"}
	if v := e.Evaluate(tap(pinky, "Approve")); v.Decision != Deny || v.Rule != RulePinkyApps {
		t.Errorf("Pinky screen: %+v", v)
	}
	if v := e.Evaluate(appIn3(OpUninstall, pinky)); v.Decision != Deny || v.Rule != RulePinkyApps {
		t.Errorf("Pinky uninstall: %+v", v)
	}
	if v := e.Evaluate(appIn3(OpStop, screen.App{ID: "com.example.xctrunner"})); v.Decision != Deny || v.Rule != RulePinkyApps {
		t.Errorf("Pinky helper: %+v", v)
	}
	for name, in := range map[string]Input{
		"locked screen":        passwordType(dinely, "Password", true),
		"settings passcode":    passwordType(settings, "Enter Password", false),
		"phone passcode words": passwordType(dinely, "Enter your PIN", false),
	} {
		if v := e.Evaluate(in); v.Decision != Deny || v.Rule != RuleCredentials {
			t.Errorf("Full trust %s: %+v, want credentials Deny", name, v)
		}
	}
	for name, in := range map[string]Input{
		"javascript": {Op: OpLaunch, Launch: screen.App{Name: "Browser"}, LaunchURL: true, Link: "javascript:alert(1)"},
		"file":       {Op: OpLaunch, Launch: screen.App{Name: "Browser"}, LaunchURL: true, Link: "file:///etc/passwd"},
		"shortcuts":  {Op: OpLaunch, Launch: screen.App{Name: "Shortcuts", ID: "com.apple.shortcuts"}, LaunchURL: true, Link: "shortcuts://run-shortcut?name=x"},
	} {
		if v := e.Evaluate(in); v.Decision != Deny || v.Rule != RuleUnsafeLinks {
			t.Errorf("Full trust %s link: %+v, want unsafe link Deny", name, v)
		}
	}

	// Turning it off restores the old decisions and leaves the saved
	// settings alone.
	if err := e.SetReadOnly("", true); err != nil {
		t.Fatal(err)
	}
	if !e.ReadOnly("") {
		t.Fatal("SetReadOnly with empty device did not apply")
	}
	e.SetFullTrust(false)
	if e.FullTrust() {
		t.Fatal("Full trust stayed on")
	}
	if !e.ReadOnly("") {
		t.Fatal("turning Full trust off lost read-only mode")
	}
	if v := e.Evaluate(readOnly); v.Decision != Deny {
		t.Errorf("after Full trust: read-only/scope input %+v, want Deny", v)
	}
	if err := e.SetReadOnly("", false); err != nil {
		t.Fatal(err)
	}
	if v := e.Evaluate(payment); v.Decision != Ask || v.Rule != "Payments" {
		t.Errorf("after Full trust: payment %+v, want Ask", v)
	}
	if v := e.Evaluate(tap(chase, "Accounts")); v.Decision != Deny || v.Rule != "Finance apps" {
		t.Errorf("after Full trust: blocked app %+v, want Deny", v)
	}
	if v := e.Evaluate(password); v.Decision != Deny || v.Rule != RuleCredentials {
		t.Errorf("after Full trust: password %+v, want Deny", v)
	}
}

// Blocked, events, code masking, app categories and logs all follow Full
// trust, and the saved settings come back when it turns off.
func TestFullTrustPolicySurfaces(t *testing.T) {
	e := commitsEngine(t)
	if rule, blocked := e.Blocked(chase); !blocked || rule == "" {
		t.Fatalf("Chase not blocked before Full trust: %q %v", rule, blocked)
	}
	if !e.HideCodes() || !e.MaskCodesOn() {
		t.Fatal("codes not masked before Full trust")
	}
	events := []screen.Event{
		{Kind: screen.EventNotification, App: chase.ID, Text: "Chase, Payment received"},
		{Kind: screen.EventToast, Text: "Your Dinely code is 482913"},
	}
	if got := e.FilterEventsNamed(events, func(string) string { return "Chase" }); len(got) != 1 || got[0].Text != "Your Dinely code is ••••••" {
		t.Fatalf("events before Full trust: %+v", got)
	}
	s := &screen.Screen{Elements: []screen.Element{{Role: screen.RoleText, Label: "Your Dinely code is 482913"}}}
	if n := e.MaskScreen(s); n != 1 || s.Elements[0].Label != "Your Dinely code is ••••••" {
		t.Fatalf("screen before Full trust: %d %+v", n, s.Elements)
	}
	if rule, refused := e.LogsRefused(chase); !refused || rule == "" {
		t.Fatalf("Chase logs before Full trust: %q %v", rule, refused)
	}
	if _, refused := e.LogsRefused(settings); !refused {
		t.Fatal("Settings logs before Full trust were allowed")
	}

	e.SetFullTrust(true)
	if _, blocked := e.Blocked(chase); blocked {
		t.Fatal("blocked app stayed blocked under Full trust")
	}
	if rule, blocked := e.Blocked(screen.App{ID: "app.pinky.companion", Name: "Pinky"}); !blocked || rule != RulePinkyApps {
		t.Fatalf("Pinky app not blocked under Full trust: %q %v", rule, blocked)
	}
	if got := e.FilterEventsNamed(events, func(string) string { return "Chase" }); len(got) != 2 || got[1].Text != "Your Dinely code is 482913" {
		t.Fatalf("events under Full trust: %+v", got)
	}
	if e.NotificationBlocked(events[0], func(string) string { return "Chase" }) {
		t.Fatal("blocked app's notification stayed blocked under Full trust")
	}
	s2 := &screen.Screen{Elements: []screen.Element{{Role: screen.RoleText, Label: "Your Dinely code is 482913"}}}
	if n := e.MaskScreen(s2); n != 0 || s2.Elements[0].Label != "Your Dinely code is 482913" {
		t.Fatalf("screen under Full trust: %d %+v", n, s2.Elements)
	}
	if !e.HideCodes() || e.MaskCodesOn() {
		t.Fatalf("HideCodes setting changed or masking still on: HideCodes %v MaskCodesOn %v", e.HideCodes(), e.MaskCodesOn())
	}
	if rule, refused := e.LogsRefused(chase); refused {
		t.Fatalf("Chase logs refused under Full trust: %q", rule)
	}
	if rule, refused := e.LogsRefused(settings); refused {
		t.Fatalf("Settings logs refused under Full trust: %q", rule)
	}
	if rule, refused := e.LogsRefused(screen.App{ID: "app.pinky.companion", Name: "Pinky"}); !refused || rule != RulePinkyApps {
		t.Fatalf("Pinky logs under Full trust: %q %v", rule, refused)
	}
	if list := e.BlockedApps([]screen.App{chase}); len(list) == 0 {
		t.Fatal("BlockedApps lost the saved blocked app under Full trust")
	}

	e.SetFullTrust(false)
	if !e.MaskCodesOn() {
		t.Fatal("code masking did not come back")
	}
	if got := e.FilterEventsNamed(events, func(string) string { return "Chase" }); len(got) != 1 || got[0].Text != "Your Dinely code is ••••••" {
		t.Fatalf("events after Full trust: %+v", got)
	}
	if _, blocked := e.Blocked(chase); !blocked {
		t.Fatal("blocked app stayed open after Full trust")
	}
}
