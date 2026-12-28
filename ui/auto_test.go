package ui

import (
	"strings"
	"testing"
	"time"

	mg "github.com/egoist/mygo/ui"

	"github.com/DIYgod/pinky/cmd/pinky/locales"
	"github.com/DIYgod/pinky/internal/gateway"
	"github.com/DIYgod/pinky/ui/fakeapi"
)

// The automatic timeout settings default off, with 30 s and Allow for each
// delay and action, and a positive custom delay from settings.json stays.
func TestAutoTimeoutSettingsDefaults(t *testing.T) {
	s := DefaultSettings()
	if s.AutoHandback || s.AutoHandbackAfterSeconds != 30 || s.AutoHandbackAction != gateway.TimeoutAllow ||
		s.AutoHandbackHandoffAfterSeconds != 30 || s.AutoHandbackHandoffAction != gateway.TimeoutAllow ||
		s.ApprovalAutoTimeout || s.ApprovalAutoTimeoutAfterSeconds != 30 || s.ApprovalAutoTimeoutAction != gateway.TimeoutAllow {
		t.Fatalf("defaults %+v", s)
	}
	if got := s.AutoTimeouts(); got != gateway.DefaultAutoTimeouts() {
		t.Fatalf("gateway defaults %+v, want %+v", got, gateway.DefaultAutoTimeouts())
	}

	custom := s
	custom.AutoHandback = true
	custom.AutoHandbackAfterSeconds = 45
	custom.AutoHandbackAction = gateway.TimeoutDeny
	custom.AutoHandbackHandoffAfterSeconds = 0 // breaks fall back to 30 s
	custom.AutoHandbackHandoffAction = ""
	custom.ApprovalAutoTimeout = true
	custom.ApprovalAutoTimeoutAfterSeconds = 90
	custom.ApprovalAutoTimeoutAction = "unknown"
	got := custom.AutoTimeouts()
	if !got.AutoHandback || got.AutoHandbackAfter != 45*time.Second || got.AutoHandbackAction != gateway.TimeoutDeny ||
		got.HandoffAfter != 30*time.Second || got.HandoffAction != gateway.TimeoutAllow ||
		!got.ApprovalAutoTimeout || got.ApprovalAutoTimeoutAfter != 90*time.Second || got.ApprovalAutoTimeoutAction != gateway.TimeoutAllow {
		t.Fatalf("converted %+v", got)
	}

	for seconds, want := range map[int]string{
		10: "10 seconds", 30: "30 seconds", 60: "1 minute", 120: "2 minutes", 300: "5 minutes",
		45: "45 seconds", 90: elapsed(90 * time.Second), 0: "30 seconds", -5: "30 seconds",
	} {
		if label := autoTimeoutLabel(seconds); label != want {
			t.Errorf("autoTimeoutLabel(%d) = %q, want %q", seconds, label, want)
		}
	}
}

// Settings › Safety › Protections shows the new switches, applies them to
// the gateway as they change, reports them through OnSettings, and keeps a
// custom positive delay from settings.json.
func TestAutoTimeoutSettingsUI(t *testing.T) {
	ta := newTestApp(t, fakeapi.OnePhone)
	var reported []Settings
	ta.opt.OnSettings = func(_, s Settings) { reported = append(reported, s) }
	ta.page, ta.set.sec = pageSettings, secSafety
	tt := mg.NewTester(ta.view, 1280, 2400)
	tt.Frame()
	if !hasText(tt, locales.SettingsSafetyAutoHandback()) {
		t.Fatalf("no automatic hand-back switch: %q", tt.Texts())
	}
	if hasText(tt, locales.SettingsSafetyAutoHandbackAfter()) {
		t.Fatal("the delay showed before automatic hand-back was on")
	}

	if err := tt.Click(locales.SettingsSafetyAutoHandback()); err != nil {
		t.Fatal(err)
	}
	if !ta.settings.AutoHandback || len(reported) == 0 || !reported[len(reported)-1].AutoHandback {
		t.Fatalf("switch did not turn on or report: %+v", ta.settings)
	}
	ta.waitFor(t, "automatic hand-back on the gateway", func() bool { return ta.api.AutoTimeouts().AutoHandback })
	tt.Frame()
	for _, want := range []string{locales.SettingsSafetyAutoHandbackAfter(), locales.SettingsSafetyAutoHandbackAction(),
		locales.SettingsSafetyAutoHandbackHandoffAfter(), locales.SettingsSafetyAutoHandbackHandoffAction(), "30 seconds"} {
		if !hasText(tt, want) {
			t.Errorf("no %q: %q", want, tt.Texts())
		}
	}

	// Change the delay and the action select.
	if err := tt.Click(locales.SettingsSafetySeconds(30)); err != nil {
		t.Fatalf("open delay select: %v", err)
	}
	tt.Frame()
	if !hasText(tt, locales.SettingsSafetyMinutes(1)) {
		t.Fatalf("delay choices not open: %q", tt.Texts())
	}
	if err := tt.Click(locales.SettingsSafetyMinutes(1)); err != nil {
		t.Fatalf("choose 1 minute: %v", err)
	}
	tt.Frame()
	if ta.settings.AutoHandbackAfterSeconds != 60 {
		t.Fatalf("delay = %d, want 60", ta.settings.AutoHandbackAfterSeconds)
	}
	if last := reported[len(reported)-1]; last.AutoHandbackAfterSeconds != 60 {
		t.Fatalf("reported delay %d", last.AutoHandbackAfterSeconds)
	}
	ta.waitFor(t, "the new delay on the gateway", func() bool { return ta.api.AutoTimeouts().AutoHandbackAfter == time.Minute })
	// The handoff delay is now the only "30 seconds" choice open.
	if err := tt.Click(locales.SettingsSafetySeconds(30)); err != nil {
		t.Fatalf("open handoff delay select: %v", err)
	}
	tt.Frame()
	if err := tt.Click(locales.SettingsSafetyMinutes(2)); err != nil {
		t.Fatalf("choose 2 minutes: %v", err)
	}
	tt.Frame()
	if ta.settings.AutoHandbackHandoffAfterSeconds != 120 {
		t.Fatalf("handoff delay = %d, want 120", ta.settings.AutoHandbackHandoffAfterSeconds)
	}

	if err := tt.Click(locales.SettingsSafetyAutoActionHandBack()); err != nil {
		t.Fatalf("open action select: %v", err)
	}
	tt.Frame()
	if err := tt.Click(locales.SettingsSafetyAutoActionDeclineHandoff()); err != nil {
		t.Fatalf("choose decline: %v", err)
	}
	tt.Frame()
	if ta.settings.AutoHandbackAction != gateway.TimeoutDeny {
		t.Fatalf("action = %q", ta.settings.AutoHandbackAction)
	}
	ta.waitFor(t, "the deny action on the gateway", func() bool { return ta.api.AutoTimeouts().AutoHandbackAction == gateway.TimeoutDeny })
	// The handoff action is now the only "Hand control back" choice open.
	if err := tt.Click(locales.SettingsSafetyAutoActionHandBack()); err != nil {
		t.Fatalf("open handoff action select: %v", err)
	}
	tt.Frame()
	if err := tt.Click(locales.NeedsDecline()); err != nil {
		t.Fatalf("choose decline handoff: %v", err)
	}
	tt.Frame()
	if ta.settings.AutoHandbackHandoffAction != gateway.TimeoutDeny {
		t.Fatalf("handoff action = %q", ta.settings.AutoHandbackHandoffAction)
	}

	// Automatic approval handling is independent and shows its own options.
	if err := tt.Click(locales.SettingsSafetyApprovalAuto()); err != nil {
		t.Fatal(err)
	}
	if !ta.settings.ApprovalAutoTimeout || reported[len(reported)-1].ApprovalAutoTimeout != true {
		t.Fatalf("approval auto switch: %+v", ta.settings)
	}
	ta.waitFor(t, "automatic approvals on the gateway", func() bool { return ta.api.AutoTimeouts().ApprovalAutoTimeout })
	tt.Frame()
	if !hasText(tt, locales.SettingsSafetyApprovalAutoAfter()) || !hasText(tt, locales.SettingsSafetyApprovalAutoAction()) {
		t.Errorf("approval options missing: %q", tt.Texts())
	}
	if err := tt.Click(locales.SettingsSafetySeconds(30)); err != nil {
		t.Fatalf("open approval delay select: %v", err)
	}
	tt.Frame()
	if err := tt.Click(locales.SettingsSafetySeconds(10)); err != nil {
		t.Fatalf("choose 10 seconds: %v", err)
	}
	tt.Frame()
	if ta.settings.ApprovalAutoTimeoutAfterSeconds != 10 {
		t.Fatalf("approval delay = %d, want 10", ta.settings.ApprovalAutoTimeoutAfterSeconds)
	}
	if err := tt.Click(locales.SettingsSafetyApprovalActionAllowOnce()); err != nil {
		t.Fatalf("open approval action select: %v", err)
	}
	tt.Frame()
	if err := tt.Click(locales.SettingsSafetyApprovalActionDeny()); err != nil {
		t.Fatalf("choose deny approval: %v", err)
	}
	tt.Frame()
	if ta.settings.ApprovalAutoTimeoutAction != gateway.TimeoutDeny {
		t.Fatalf("approval action = %q", ta.settings.ApprovalAutoTimeoutAction)
	}
	ta.waitFor(t, "all automatic settings on the gateway", func() bool {
		at := ta.api.AutoTimeouts()
		return at.AutoHandbackAfter == time.Minute && at.AutoHandbackAction == gateway.TimeoutDeny &&
			at.HandoffAfter == 2*time.Minute && at.HandoffAction == gateway.TimeoutDeny &&
			at.ApprovalAutoTimeoutAfter == 10*time.Second && at.ApprovalAutoTimeoutAction == gateway.TimeoutDeny
	})
	if last := reported[len(reported)-1]; last.AutoHandbackHandoffAfterSeconds != 120 ||
		last.AutoHandbackHandoffAction != gateway.TimeoutDeny || last.ApprovalAutoTimeoutAfterSeconds != 10 ||
		last.ApprovalAutoTimeoutAction != gateway.TimeoutDeny {
		t.Fatalf("OnSettings reported %+v", last)
	}

	// Turning both switches off reports it and reaches the gateway.
	if err := tt.Click(locales.SettingsSafetyAutoHandback()); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click(locales.SettingsSafetyApprovalAuto()); err != nil {
		t.Fatal(err)
	}
	if ta.settings.AutoHandback || ta.settings.ApprovalAutoTimeout {
		t.Fatalf("switches stayed on: %+v", ta.settings)
	}
	ta.waitFor(t, "both switches off on the gateway", func() bool {
		at := ta.api.AutoTimeouts()
		return !at.AutoHandback && !at.ApprovalAutoTimeout
	})

	// A custom positive delay from settings.json is offered and kept.
	ta.settings.AutoHandback = true
	ta.settings.AutoHandbackAfterSeconds = 45
	ta.reported.AutoHandback = true
	ta.reported.AutoHandbackAfterSeconds = 45
	tt.Frame()
	if !hasText(tt, autoTimeoutLabel(45)) {
		t.Errorf("custom delay 45 s not shown: %q", tt.Texts())
	}
	if ta.settings.AutoHandbackAfterSeconds != 45 {
		t.Fatalf("custom delay not kept: %d", ta.settings.AutoHandbackAfterSeconds)
	}
}

func hasWrappedText(tt *mg.Tester, msg string) bool {
	parts := strings.SplitN(msg, "\x00", 2)
	if len(parts) != 2 {
		return hasText(tt, msg)
	}
	for _, s := range tt.Texts() {
		if strings.HasPrefix(s, parts[0]) && strings.HasSuffix(s, parts[1]) {
			return true
		}
	}
	return false
}

// Cards and the floating panel say what an automatic timeout will do and
// how long is left, so an automatic allow or hand-back is never silent.
func TestAutoTimeoutCardAndPanelHints(t *testing.T) {
	ta := newTestApp(t, fakeapi.OnePhone)
	ta.waitFor(t, "the payment approval", func() bool { _, ok := ta.approval(); return ok })
	for i := range ta.needs {
		if ta.needs[i].Kind == gateway.NeedApproval {
			ta.needs[i].AutoTimeout = true
			ta.needs[i].TimeoutDecision = gateway.AllowOnce
			ta.needs[i].Deadline = time.Now().Add(30 * time.Second)
		}
	}
	tt := mg.NewTester(ta.view, 1280, 820)
	tt.Frame()
	if !hasWrappedText(tt, locales.NeedsAutoAllowIn("\x00")) {
		t.Fatalf("approval card lacks the automatic allow note: %q", tt.Texts())
	}
	w, h := ta.panelSize()
	pt := mg.NewTester(ta.panelView, w, h)
	pt.Frame()
	if !hasText(pt, "Allows in") || hasText(pt, "Denies in") {
		t.Fatalf("panel countdown: %q", pt.Texts())
	}

	// A Deny that automatic handling will perform is shown as well.
	for i := range ta.needs {
		if ta.needs[i].Kind == gateway.NeedApproval {
			ta.needs[i].TimeoutDecision = gateway.Deny
		}
	}
	tt = mg.NewTester(ta.view, 1280, 820)
	tt.Frame()
	if !hasWrappedText(tt, locales.NeedsAutoDenyIn("\x00")) {
		t.Fatalf("approval card lacks the automatic deny note: %q", tt.Texts())
	}
}

// A handoff card and the floating panel reflect automatic hand-back: the
// card says who gets control or that the handoff is declined, and the panel
// countdown says Hands back/Declines instead of Ends.
func TestHandoffAutoHints(t *testing.T) {
	ta := newTestAppTimeout(t, fakeapi.Handoff, 10*time.Minute)
	ta.waitFor(t, "the handoff", func() bool { _, ok := ta.handoffFor("pixel-9"); return ok })
	ta.settings.AutoHandback = true
	ta.settings.AutoHandbackHandoffAfterSeconds = 30
	for i := range ta.needs {
		if ta.needs[i].Kind == gateway.NeedHandoff {
			ta.needs[i].AutoTimeout = true
			ta.needs[i].TimeoutDecision = gateway.AllowOnce
			ta.needs[i].Deadline = time.Now().Add(30 * time.Second)
		}
	}
	tt := mg.NewTester(ta.view, 1280, 820)
	tt.Frame()
	if !hasWrappedText(tt, locales.NeedsAutoHandBackIn("\x00", "Claude Code")) {
		t.Fatalf("handoff card lacks the automatic hand-back note: %q", tt.Texts())
	}
	w, h := ta.panelSize()
	pt := mg.NewTester(ta.panelView, w, h)
	pt.Frame()
	if !hasText(pt, "Hands back in") {
		t.Fatalf("handoff panel countdown: %q", pt.Texts())
	}

	for i := range ta.needs {
		if ta.needs[i].Kind == gateway.NeedHandoff {
			ta.needs[i].TimeoutDecision = gateway.Deny
		}
	}
	tt = mg.NewTester(ta.view, 1280, 820)
	tt.Frame()
	if !hasWrappedText(tt, locales.NeedsAutoDeclineIn("\x00")) {
		t.Fatalf("handoff card lacks the automatic decline note: %q", tt.Texts())
	}
	pt = mg.NewTester(ta.panelView, w, h)
	pt.Frame()
	if !hasText(pt, "Declines in") {
		t.Fatalf("handoff panel countdown: %q", pt.Texts())
	}
}

// The control banner above the mirror says when automatic hand-back and a
// handoff timeout will act.
func TestControlBannerAutoHints(t *testing.T) {
	ta := newTestApp(t, fakeapi.Takeover)
	ta.waitFor(t, "the takeover", func() bool {
		return len(ta.devices) > 0 && ta.devices[0].Status == gateway.DeviceInControl
	})
	ta.settings.AutoHandback = true
	ta.settings.AutoHandbackAfterSeconds = 30
	ta.settings.AutoHandbackAction = gateway.TimeoutAllow
	d := ta.devices[0]
	var task *gateway.TaskView
	if tv := ta.taskOf(d.Info.ID); tv != nil {
		task = tv
	}
	want, _ := ta.controlFor(d, task)
	if !strings.Contains(want.rest, locales.PhoneBannerAutoHandBack("30 seconds")) {
		t.Fatalf("banner lacks automatic hand-back hint: %q", want.rest)
	}

	ta.settings.AutoHandbackAction = gateway.TimeoutDeny
	want, _ = ta.controlFor(d, task)
	if !strings.Contains(want.rest, locales.PhoneBannerAutoDeny("30 seconds")) {
		t.Fatalf("banner lacks automatic Deny hint: %q", want.rest)
	}

	ta.settings.AutoHandback = false
	want, _ = ta.controlFor(d, task)
	if strings.Contains(want.rest, "automatically") {
		t.Fatalf("banner mentions automatic hand-back while off: %q", want.rest)
	}

	th := newTestAppTimeout(t, fakeapi.Handoff, 10*time.Minute)
	th.waitFor(t, "the handoff", func() bool { _, ok := th.handoffFor("pixel-9"); return ok })
	th.settings.AutoHandback = true
	th.settings.AutoHandbackHandoffAfterSeconds = 30
	for i := range th.needs {
		if th.needs[i].Kind == gateway.NeedHandoff {
			th.needs[i].AutoTimeout = true
			th.needs[i].TimeoutDecision = gateway.AllowOnce
			th.needs[i].Deadline = time.Now().Add(30 * time.Second)
		}
	}
	hd := th.devices[0]
	var htask *gateway.TaskView
	if tv := th.taskOf(hd.Info.ID); tv != nil {
		htask = tv
	}
	want, _ = th.controlFor(hd, htask)
	if !strings.Contains(want.rest, locales.PhoneBannerHandoffAutoHandBack("30 seconds")) {
		t.Fatalf("handoff banner lacks automatic hand-back hint: %q", want.rest)
	}
	for i := range th.needs {
		if th.needs[i].Kind == gateway.NeedHandoff {
			th.needs[i].TimeoutDecision = gateway.Deny
		}
	}
	want, _ = th.controlFor(hd, htask)
	if !strings.Contains(want.rest, locales.PhoneBannerHandoffAutoDeny("30 seconds")) {
		t.Fatalf("handoff banner lacks automatic decline hint: %q", want.rest)
	}
	for _, lang := range testLanguages() {
		inLanguage(t, lang)
		ta.settings.AutoHandback = true
		ta.settings.AutoHandbackAction = gateway.TimeoutAllow
		want, _ = ta.controlFor(d, task)
		if !strings.Contains(want.rest, locales.PhoneBannerAutoHandBack(autoTimeoutLabel(30))) {
			t.Errorf("%s: banner lacks automatic hand-back hint: %q", lang, want.rest)
		}
	}
}
