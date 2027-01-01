package ios

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/DIYgod/pinky/internal/driver"
	"github.com/DIYgod/pinky/internal/screen"
)

// lateWDA answers as WebDriverAgent about what has the focus: an app's
// field, and after opensAt requests of the kind named there, a secure one.
type lateWDA struct {
	mu      sync.Mutex
	opensAt string // "clear", "keys", or "" for never
	open    bool
	app     string // the app in front once open
	typ     string // the later field's type
	label   string // both fields' label
	first   string // the first field's type
	did     []string
	asked   []string
}

func (f *lateWDA) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, _ := io.ReadAll(r.Body)
	path := r.URL.Path
	if rest, ok := strings.CutPrefix(path, "/session/s1"); ok {
		path = rest
	}
	f.asked = append(f.asked, path)
	id, app, typ := "E1", "com.example.notes", f.first
	if f.open {
		id, app, typ = "E2", f.app, f.typ
	}
	did := func(what string) {
		f.did = append(f.did, what+" "+id)
		f.open = f.open || f.opensAt == what
		fmt.Fprint(w, `{"value":null}`)
	}
	switch {
	case path == "/session":
		fmt.Fprint(w, `{"value":{"sessionId":"s1"},"sessionId":"s1"}`)
	case path == "/element/active":
		fmt.Fprintf(w, `{"value":{"ELEMENT":%q}}`, id)
	case path == "/wda/activeAppInfo":
		fmt.Fprintf(w, `{"value":{"bundleId":%q,"name":"","pid":8}}`, app)
	case strings.HasSuffix(path, "/name"):
		fmt.Fprintf(w, `{"value":"XCUIElementType%s"}`, typ)
	case strings.HasSuffix(path, "/attribute/label"):
		label := f.label
		if f.open {
			label = "Late"
		}
		fmt.Fprintf(w, `{"value":%q}`, label)
	case strings.HasSuffix(path, "/clear"):
		did("clear")
	case path == "/wda/keys":
		if strings.Contains(string(b), `\n`) {
			did("return")
		} else {
			did("keys")
		}
	default:
		fmt.Fprint(w, `{"value":null}`)
	}
}

// The same through WebDriverAgent: a field that took the focus since the
// read gets neither the text nor Return.
func TestWDATypeLateField(t *testing.T) {
	notes := screen.App{ID: "com.example.notes"}
	ordinary := &driver.TypeJudged{App: notes, Field: &screen.Element{Label: "Name"}}
	secret := &driver.TypeJudged{App: notes, Credential: true, Field: &screen.Element{Label: "Passphrase, •••"}}
	for _, tc := range []struct {
		name    string
		f       *lateWDA
		judged  *driver.TypeJudged
		submit  bool
		did     []string
		taken   driver.FocusTaken
		cleared bool
		typed   bool
	}{
		{"nothing opens", &lateWDA{first: "TextField"}, ordinary, true, []string{"clear E1", "keys E1", "return E1"}, "", false, false},
		{"open already", &lateWDA{open: true, app: "com.apple.springboard", typ: "SecureTextField"}, ordinary, false, nil, driver.FocusSecure, false, false},
		{"opens at the clear", &lateWDA{first: "TextField", opensAt: "clear", app: "com.apple.springboard", typ: "SecureTextField"}, ordinary, false,
			[]string{"clear E1"}, driver.FocusSecure, true, false},
		{"opens at the keys", &lateWDA{first: "TextField", opensAt: "keys", app: "com.apple.springboard", typ: "SecureTextField"}, ordinary, true,
			[]string{"clear E1", "keys E1"}, driver.FocusSecure, true, true},
		{"another app", &lateWDA{first: "TextField", opensAt: "clear", app: "com.example.mail", typ: "TextField"}, ordinary, false,
			[]string{"clear E1"}, driver.FocusOtherApp, true, false},
		{"under a notification", &lateWDA{first: "TextField", opensAt: "clear", app: springBoard, typ: "TextField"}, ordinary, false,
			[]string{"clear E1", "keys E2"}, "", false, false},
		{"an allowed credential", &lateWDA{first: "SecureTextField", label: "Passphrase"}, secret, false, []string{"clear E1", "keys E1"}, "", false, false},
		{"another credential field", &lateWDA{first: "SecureTextField", label: "Passphrase", opensAt: "clear", app: notes.ID, typ: "SecureTextField"}, secret, false,
			[]string{"clear E1"}, driver.FocusOtherSecure, true, false},
		{"the person's typing", &lateWDA{open: true, typ: "SecureTextField"}, nil, false, []string{"clear E2", "keys E2"}, "", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(tc.f)
			defer srv.Close()
			d := &WDADevice{c: newWDAURL(srv.URL, ""), scale: 3}
			err := d.Type(t.Context(), "hi", driver.TypeOptions{Submit: tc.submit, Judged: tc.judged})
			var taken *driver.FocusTakenError
			if errors.As(err, &taken) != (tc.taken != "") || taken == nil && err != nil {
				t.Fatalf("error %v", err)
			}
			if taken != nil && *taken != (driver.FocusTakenError{Taken: tc.taken, Cleared: tc.cleared, Typed: tc.typed}) {
				t.Errorf("error %+v", *taken)
			}
			if !slices.Equal(tc.f.did, tc.did) {
				t.Errorf("did %q, want %q", tc.f.did, tc.did)
			}
			if tc.judged == nil && slices.ContainsFunc(tc.f.asked, func(p string) bool { return strings.HasSuffix(p, "/name") }) {
				t.Errorf("asked %q", tc.f.asked)
			}
		})
	}
}
