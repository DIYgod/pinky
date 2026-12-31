package gateway

import (
	"context"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/DIYgod/pinky/internal/demo"
	"github.com/DIYgod/pinky/internal/policy"
	"github.com/DIYgod/pinky/internal/screen"
)

// Typing without ref while a passcode's keypad is on the screen is refused,
// and its text masked, though the phone lists the passcode's field as plain
// text and no field has the focus: in Settings for any keypad, in an app for
// one the screenshot does not show. An app's own keys, such as a
// calculator's, and Settings without a keypad stay as they are.
func TestTypeBesidePasscodeKeypad(t *testing.T) {
	const settings = "com.apple.Preferences"
	for _, c := range []struct {
		name         string
		app          string
		keys, hidden bool
		label        string
		refused      bool
	}{
		{"Settings › Passcode", settings, true, false, "Passcode field, 0 of 4 values entered", true},
		{"in another language", settings, true, false, "암호 필드", true},
		{"an app's hidden keypad", demo.Dinely, true, true, "Entry", true},
		{"an app's own keys", demo.Dinely, true, false, "0", false},
		{"Settings' list", settings, false, false, "Face ID & Passcode", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			var on atomic.Bool
			g, hd := newHookGateway(t, func(o *Options) { o.Policy = loadPolicy(t, t.TempDir()) })
			if err := g.Policy().SetPhoneCredentials(true); err != nil { // allows no passcode
				t.Fatal(err)
			}
			hd.setObserve(func(sc *screen.Screen) {
				if !on.Load() {
					return
				}
				sc.App = screen.App{ID: c.app, Name: "In front"}
				sc.Elements = []screen.Element{{Role: screen.RoleText, Label: c.label, Source: screen.SourceTree, Bounds: screen.Rect{X: 100, Y: 500, W: 800, H: 80}}}
				for d := 0; c.keys && d < 10; d++ {
					k := screen.Element{Role: screen.RoleButton, Label: strconv.Itoa(d), Source: screen.SourceTree,
						Bounds: screen.Rect{X: 60 + d%3*320, Y: 1400 + d/3*180, W: 300, H: 160}}
					if c.hidden {
						k.States = []string{screen.StateNotInScreenshot}
					}
					sc.Elements = append(sc.Elements, k)
				}
			})
			ctx := context.Background()
			s, _ := connect(t, g, "Look at the settings")
			if res := s.Act(ctx, Call{}, Action{Tool: "launch", App: "Dinely"}); res.IsError() {
				t.Fatalf("launch: %+v", res)
			}
			on.Store(true)
			s.Observe(ctx, ObserveRequest{})
			res := s.Act(ctx, Call{}, Action{Tool: "type", Text: "864209"})
			if got := res.Status == StatusBlocked && res.Rule == policy.RuleCredentials; got != c.refused {
				t.Fatalf("refused %v, want %v: %+v", got, c.refused, res)
			}
			if !c.refused {
				return
			}
			tasks := g.Tasks()
			if len(tasks) == 0 {
				t.Fatal("no task")
			}
			for _, st := range tasks[0].Steps {
				if strings.Contains(st.Text, "864209") {
					t.Errorf("the text shows in a step: %+v", st)
				}
			}
		})
	}
}
