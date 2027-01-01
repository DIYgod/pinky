package android

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DIYgod/pinky/internal/driver"
	"github.com/DIYgod/pinky/internal/driver/android/companion"
	"github.com/DIYgod/pinky/internal/screen"
)

// guardTree is a companion tree with one focused field, of app.
func guardTree(app string, node int, secure bool) map[string]any {
	root := map[string]any{"node": node, "id": "x:id/field", "bounds": []int{0, 200, 1080, 300}, "editable": true, "focused": true, "hint": "Name"}
	if secure {
		root["password"] = true
	}
	return map[string]any{"display": map[string]any{"id": 0, "width": 1080, "height": 2400}, "time": time.Now().UnixMilli(),
		"windows": []any{map[string]any{"id": 4, "type": "application", "layer": 1, "focused": true, "package": app,
			"bounds": []int{0, 0, 1080, 2400}, "root": root}}}
}

// With the companion the field with the focus is looked at right before
// set_text, whatever the text, and the text goes into that very node; a
// secure field that was not judged, or another app's field, gets no request
// at all. Enter looks again.
func TestTypeCompanionLateField(t *testing.T) {
	notes := screen.App{ID: "com.example.notes"}
	field := &screen.Element{ID: "x:id/field", Label: "Name", Bounds: screen.Rect{Y: 200, W: 1080, H: 100}}
	other := *field
	other.ID = "x:id/old"
	for _, tc := range []struct {
		name   string
		app    string
		secure bool
		judged *driver.TypeJudged
		taken  driver.FocusTaken
		target string
	}{
		{"the judged field", notes.ID, false, &driver.TypeJudged{App: notes, Field: field}, "", "map[node:7 window:4]"},
		{"a secure field", notes.ID, true, &driver.TypeJudged{App: notes, Field: field}, driver.FocusSecure, ""},
		{"a secure field of a prompt", "com.android.systemui", true, &driver.TypeJudged{App: notes}, driver.FocusSecure, ""},
		{"another app's field", "com.example.mail", false, &driver.TypeJudged{App: notes}, driver.FocusOtherApp, ""},
		{"an allowed credential", notes.ID, true, &driver.TypeJudged{App: notes, Credential: true, Field: field}, "", "map[node:7 window:4]"},
		{"a credential, in another field", notes.ID, true, &driver.TypeJudged{App: notes, Credential: true, Field: &other}, driver.FocusOtherSecure, ""},
		{"a credential, in another app", "com.example.mail", true, &driver.TypeJudged{App: notes, Credential: true, Field: field}, driver.FocusOtherSecure, ""},
		{"the person's typing", notes.ID, true, nil, "", "map[focused:true]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, d, _ := newTextPhone(t, companion.FeatureSetTextFallback)
			target := ""
			p.quietPhone.mu.Lock()
			p.reply = func(req map[string]any) (any, *companion.Error) {
				switch req["cmd"] {
				case "tree":
					return guardTree(tc.app, 7, tc.secure), nil
				case "set_text":
					target = fmt.Sprint(req["target"])
					return map[string]any{"window": 4, "node": 7, "text": "hi", "verified": true, "submitted": true}, nil
				}
				return nil, nil
			}
			p.quietPhone.mu.Unlock()
			ctx := context.Background()
			c := d.companionClient(ctx)
			done, _, err := d.typeCompanion(ctx, c, "hi", false, true, 0, tc.judged, &driver.FocusLook{}, noTap, nil)
			var taken *driver.FocusTakenError
			errors.As(err, &taken)
			if !done || (taken == nil) != (tc.taken == "") || taken != nil && taken.Taken != tc.taken || taken == nil && err != nil {
				t.Fatalf("done %v, error %v, want %q", done, err, tc.taken)
			}
			if target != tc.target {
				t.Errorf("set_text went to %q, want %q", target, tc.target)
			}
			err = d.checkTyping(ctx, c, 0, tc.judged, &driver.FocusLook{}, true)
			if taken = nil; errors.As(err, &taken) != (tc.taken != "") || taken != nil && !taken.Typed {
				t.Errorf("before Enter: %v", err)
			}
		})
	}
}

// The field at the last tap, tried when the focused one refused the text, is
// looked at too.
func TestTypeCompanionLateFieldAtTap(t *testing.T) {
	p, d, _ := newTextPhone(t, companion.FeatureSetTextFallback)
	sets := 0
	p.quietPhone.mu.Lock()
	p.reply = func(req map[string]any) (any, *companion.Error) {
		switch req["cmd"] {
		case "tree":
			return guardTree("com.example.notes", 7, sets > 0), nil
		case "set_text":
			sets++
			return nil, &companion.Error{Code: "action_failed", Message: "no"}
		}
		return nil, nil
	}
	p.quietPhone.mu.Unlock()
	ctx := context.Background()
	tap := func() (screen.Point, bool) { return screen.Point{X: 540, Y: 250}, true }
	_, _, err := d.typeCompanion(ctx, d.companionClient(ctx), "hi", false, false, 0, &driver.TypeJudged{}, &driver.FocusLook{}, tap, nil)
	var taken *driver.FocusTakenError
	if !errors.As(err, &taken) || sets != 1 {
		t.Errorf("error %v after %d set_text requests", err, sets)
	}
}

// Without the companion, uiautomator looks again only when another window
// has the focus or Pinky tapped since the read, and then tells a secure
// field.
func TestCheckTypingWithoutCompanion(t *testing.T) {
	const dump = `<?xml version='1.0' encoding='UTF-8'?><hierarchy rotation="0"><node text="" resource-id="x:id/f" class="android.widget.EditText" package="%s" content-desc="" checkable="false" checked="false" clickable="true" enabled="true" focusable="true" focused="true" scrollable="false" long-clickable="false" password="%v" selected="false" bounds="[0,200][1080,300]" /></hierarchy>`
	var mu sync.Mutex
	win, app, secure, dumps := "Window{1 u0 notes}", "notes", false, 0
	f := &restlessPhone{}
	d := restlessDevice(t, f)
	adbPhone := startFakeADB(t)
	adbPhone.set(func(a *fakeADB) {
		a.props = map[string]string{"phone": pixelProps}
		a.run = func(serial, svc string) (string, bool) {
			mu.Lock()
			defer mu.Unlock()
			switch {
			case strings.HasPrefix(svc, "exec:uiautomator dump"):
				dumps++
				return fmt.Sprintf(dump, app, secure), true
			case svc == "shell:"+focusWindowCmd:
				return "  mCurrentFocus=" + win + "\n", true
			case strings.HasPrefix(svc, "shell:"+keyguardCmd):
				return "showing=false\n--ime--\n--window--\n  mCurrentFocus=" + win + "\n", true
			}
			return f.run(serial, svc)
		}
	})
	d.client.Addr = adbPhone.ln.Addr().String()
	ctx := context.Background()
	s, err := d.Observe(ctx, driver.ObserveOptions{})
	if err != nil {
		t.Fatal(err)
	}
	field, ok := s.Focused()
	if !ok {
		t.Fatalf("no focus in %+v", s.Elements)
	}
	j := &driver.TypeJudged{App: s.App, ReadAt: s.CapturedAt, Field: &field}
	check := func(what string, wantDumps int, want driver.FocusTaken) {
		t.Helper()
		err := d.checkTyping(ctx, nil, 0, j, &driver.FocusLook{}, false)
		var taken *driver.FocusTakenError
		if errors.As(err, &taken); (taken == nil) != (want == "") || taken != nil && taken.Taken != want {
			t.Errorf("%s: %v, want %q", what, err, want)
		}
		mu.Lock()
		defer mu.Unlock()
		if dumps != wantDumps {
			t.Errorf("%s: %d dumps, want %d", what, dumps, wantDumps)
		}
	}
	check("nothing changed", 1, "")
	unknown := *j
	unknown.Field = nil
	if err := d.checkTyping(ctx, nil, 0, &unknown, &driver.FocusLook{}, false); err != nil || dumps != 2 {
		t.Errorf("no focus on the judged read: %v, %d dumps", err, dumps)
	}
	mu.Lock()
	win, secure = "Window{2 u0 notes}", true
	mu.Unlock()
	check("a prompt's window", 3, driver.FocusSecure)
	mu.Lock()
	secure, app = false, "mail"
	mu.Unlock()
	d.stateMu.Lock()
	d.tapAt = time.Now()
	d.stateMu.Unlock()
	check("another app after a tap", 4, driver.FocusOtherApp)
}

// A tree without a focused input is looked through for a secure field that is
// new, once before the text goes out.
func TestTypeCompanionUnknownFocus(t *testing.T) {
	app := screen.App{ID: "com.example.notes"}
	known := []screen.Element{{Role: screen.RoleInput, Label: "Name", ID: "x:id/field", States: []string{screen.StatePassword}}}
	for _, tc := range []struct {
		name   string
		secure bool
		judged driver.TypeJudged
		taken  bool
		log    string
	}{
		{"none", false, driver.TypeJudged{App: app}, false, "guard=looked"},
		{"a new one", true, driver.TypeJudged{App: app}, true, ""},
		{"a known one", true, driver.TypeJudged{App: app, Secure: known}, false, "guard=looked"},
		{"a known name in another app", true, driver.TypeJudged{App: screen.App{ID: "other"}, Secure: known}, true, ""},
		{"a credential", true, driver.TypeJudged{App: app, Credential: true}, false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, d, logs := newTextPhone(t, companion.FeatureSetTextFallback)
			sets := 0
			p.quietPhone.mu.Lock()
			p.reply = func(req map[string]any) (any, *companion.Error) {
				switch req["cmd"] {
				case "tree":
					tree := guardTree(app.ID, 7, tc.secure)
					delete(tree["windows"].([]any)[0].(map[string]any)["root"].(map[string]any), "focused")
					return tree, nil
				case "set_text":
					sets++
					return map[string]any{"window": 4, "node": 7, "text": "hi", "verified": true}, nil
				}
				return nil, nil
			}
			p.quietPhone.mu.Unlock()
			ctx := context.Background()
			look := &driver.FocusLook{}
			_, _, err := d.typeCompanion(ctx, d.companionClient(ctx), "hi", false, false, 0, &tc.judged, look, noTap, nil)
			var taken *driver.FocusTakenError
			if errors.As(err, &taken) != tc.taken || tc.taken && (!taken.Unsure || sets != 0) || !tc.taken && sets != 1 {
				t.Errorf("error %v, %d set_text requests", err, sets)
			}
			if got := strings.Join(logs(), "\n"); !strings.Contains(got, tc.log) || tc.log == "" && strings.Contains(got, "guard=") {
				t.Errorf("log %q", got)
			}
		})
	}
}

// uiautomator's tree goes by the same rule.
func TestJudgeDumpUnknownFocus(t *testing.T) {
	tree := &uiTree{Roots: []*uiNode{{Class: "android.widget.EditText", Package: "notes", ResID: "x:id/secret", Password: true}}}
	j := &driver.TypeJudged{App: screen.App{ID: "notes"}}
	look := &driver.FocusLook{}
	if taken, _ := judgeDump(j, look, tree); taken != driver.FocusSecure {
		t.Errorf("a new one: %q", taken)
	}
	if taken, _ := judgeDump(j, look, tree); taken != "" {
		t.Errorf("looked at twice: %q", taken)
	}
	j.Secure = []screen.Element{{Role: screen.RoleInput, Label: "secret", ID: "x:id/secret", States: []string{screen.StatePassword}}}
	if taken, guard := judgeDump(j, &driver.FocusLook{}, tree); taken != "" || guard != "looked" {
		t.Errorf("a known one: %q, %q", taken, guard)
	}
}
