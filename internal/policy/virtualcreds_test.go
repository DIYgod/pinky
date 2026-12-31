package policy

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DIYgod/pinky/internal/screen"
)

// TestVirtualCredentials: the credentials rule is lifted only for a
// virtual phone while VirtualCredentials is on, off by default; the switch
// is saved in the rules file and survives a restart.
func TestVirtualCredentials(t *testing.T) {
	dir := t.TempDir()
	rules, apps := filepath.Join(dir, "rules.yaml"), filepath.Join(dir, "apps.yaml")
	e, err := Load(rules, apps)
	if err != nil {
		t.Fatal(err)
	}
	app := screen.App{ID: "com.example.shop", Name: "Shop"}
	pw := Input{Op: OpType, App: app, Text: "hunter2", Target: &screen.Element{Role: screen.RoleInput, States: []string{screen.StatePassword}}}
	otp := Input{Op: OpType, App: app, Text: "123456", Target: &screen.Element{Role: screen.RoleInput, Label: "Verification code"}}
	refused := func(in Input) bool { return e.Evaluate(in).Rule == RuleCredentials }
	virtual := func(in Input) Input { in.Virtual = true; return in }

	if e.VirtualCredentials() || e.CredentialTypingAllowed(virtual(pw)) {
		t.Fatal("on by default")
	}
	if !refused(pw) || !refused(virtual(pw)) || !refused(virtual(otp)) {
		t.Fatal("credentials typed with the switch off")
	}
	if v := e.Evaluate(virtual(pw)); !strings.Contains(v.Reason, "Settings › Safety") {
		t.Errorf("a virtual phone's refusal does not say where to allow it: %q", v.Reason)
	}
	if v := e.Evaluate(pw); strings.Contains(v.Reason, "virtual phone") {
		t.Errorf("a phone's refusal names virtual phones: %q", v.Reason)
	}

	if err := e.SetVirtualCredentials(true); err != nil {
		t.Fatal(err)
	}
	if refused(virtual(pw)) || refused(virtual(otp)) || !e.CredentialTypingAllowed(virtual(pw)) {
		t.Fatal("a virtual phone still refused with the switch on")
	}
	if !refused(pw) || !refused(otp) || e.CredentialTypingAllowed(pw) {
		t.Fatal("a phone allowed credentials")
	}

	b, err := os.ReadFile(rules)
	if err != nil || !strings.Contains(string(b), "virtual_credentials: true") {
		t.Fatalf("not saved: %v\n%s", err, b)
	}
	e2, err := Load(rules, apps)
	if err != nil {
		t.Fatal(err)
	}
	if !e2.VirtualCredentials() {
		t.Fatal("lost after a restart")
	}
	if err := e2.SetVirtualCredentials(false); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(rules); strings.Contains(string(b), "\nvirtual_credentials:") {
		t.Errorf("off is written out:\n%s", b)
	}
}

// TestVirtualMachineCredentials: an iPhone in a virtual machine (vphone)
// goes by either switch. VirtualCredentials lets agents type there without
// asking, PhoneCredentials asks as on any phone, and its own passcode is
// refused whichever is on.
func TestVirtualMachineCredentials(t *testing.T) {
	app := screen.App{ID: "com.example.shop", Name: "Shop"}
	pw := Input{Op: OpType, App: app, Text: "hunter2", VirtualMachine: true,
		Target: &screen.Element{Role: screen.RoleInput, Label: "Password", States: []string{screen.StatePassword}}}
	locked, prompt, settings, unnamed := pw, pw, pw, pw
	locked.Screen = &screen.Screen{App: app, Locked: true}
	prompt.Screen = &screen.Screen{App: app, Elements: []screen.Element{{Role: screen.RoleText, Label: "Enter iPhone Passcode"}}}
	settings.App = screen.App{ID: "com.apple.Preferences", Name: "Settings"}
	unnamed.App = screen.App{}
	covered := pw
	covered.Screen = &screen.Screen{App: app, SystemInFront: true}
	own := map[string]Input{"covered": covered, "locked": locked, "prompt": prompt, "settings": settings, "no app": unnamed}

	for _, c := range []struct {
		name           string
		virtual, phone bool
		want           Decision
		lifted         bool
	}{
		{"both off", false, false, Deny, false},
		{"virtual phones", true, false, Allow, true},
		{"phones", false, true, Ask, false},
		{"both on", true, true, Allow, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			e, err := Load(filepath.Join(dir, "rules.yaml"), filepath.Join(dir, "apps.yaml"))
			if err != nil {
				t.Fatal(err)
			}
			if err := e.SetVirtualCredentials(c.virtual); err != nil {
				t.Fatal(err)
			}
			if err := e.SetPhoneCredentials(c.phone); err != nil {
				t.Fatal(err)
			}
			v := e.Evaluate(pw)
			if v.Decision != c.want || c.want != Allow && v.Rule != RuleCredentials {
				t.Errorf("in an app: %+v, want %v", v, c.want)
			}
			if c.want == Deny && !strings.Contains(v.Reason, "virtual phones") {
				t.Errorf("the refusal does not name the switch for virtual phones: %q", v.Reason)
			}
			if got := e.CredentialTypingAllowed(pw); got != c.lifted {
				t.Errorf("CredentialTypingAllowed = %v, want %v", got, c.lifted)
			}
			for name, in := range own {
				v := e.Evaluate(in)
				if v.Decision != Deny || v.Rule != RuleCredentials {
					t.Errorf("%s: its own passcode: %+v", name, v)
				}
				if (c.virtual || c.phone) && !strings.Contains(v.Reason, "own passcode") {
					t.Errorf("%s: the refusal does not say why: %q", name, v.Reason)
				}
				if e.CredentialTypingAllowed(in) {
					t.Errorf("%s: hidden keypads and unknown focus are lifted for its own passcode", name)
				}
			}
		})
	}
}
