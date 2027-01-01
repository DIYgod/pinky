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
	"time"

	"github.com/DIYgod/pinky/internal/driver"
	"github.com/DIYgod/pinky/internal/screen"
)

// lateWDA answers as WebDriverAgent about what has the focus: an app's
// field, and after opensAt requests of the kind named there, a secure one.
type lateWDA struct {
	mu      sync.Mutex
	opensAt string // "clear", "keys", or "" for never
	open    bool
	app     string        // the app in front once open
	typ     string        // the later field's type
	label   string        // both fields' label
	first   string        // the first field's type
	silent  bool          // no element has the focus
	page    string        // the secure field's label in the tree; "" for "Late" once open, and none before
	hushes  bool          // after the clear no element has the focus
	hold    chan struct{} // /source answers once this is closed, and nothing else does before
	trees   int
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
		f.silent = f.silent || f.hushes && what == "clear"
		fmt.Fprint(w, `{"value":null}`)
	}
	switch {
	case path == "/session":
		fmt.Fprint(w, `{"value":{"sessionId":"s1"},"sessionId":"s1"}`)
	case path == "/element/active" && f.silent:
		w.WriteHeader(404)
		fmt.Fprint(w, `{"value":{"error":"no such element","message":"none"}}`)
	case path == "/source":
		f.trees++
		if f.hold != nil {
			<-f.hold
		}
		label := f.page
		if f.open && label == "" {
			label = "Late"
		}
		kid := ""
		if label != "" {
			kid = fmt.Sprintf(`{"type":"SecureTextField","label":%q,"isVisible":"1","isAccessible":"1","rect":{"x":10,"y":200,"width":300,"height":40}}`, label)
		}
		fmt.Fprintf(w, `{"value":{"type":"Application","isVisible":"1","rect":{"x":0,"y":0,"width":393,"height":852},"children":[%s]}}`, kid)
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
		{"another app before the clear", &lateWDA{open: true, app: "com.example.mail", typ: "TextField"}, ordinary, false, nil, driver.FocusOtherApp, false, false},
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

// When WebDriverAgent finds no focus, the tree read then tells a secure field
// that is new; not where the app's trees are slow. While one is being built
// nothing is typed.
func TestWDATypeUnknownFocus(t *testing.T) {
	notes := screen.App{ID: "com.example.notes"}
	known := []screen.Element{{Role: screen.RoleInput, Label: "Passphrase", States: []string{screen.StatePassword}}}
	defer func(w time.Duration) { wdaBusyWait = w }(wdaBusyWait)
	wdaBusyWait = 50 * time.Millisecond
	for _, tc := range []struct {
		name  string
		f     *lateWDA
		set   func(d *WDADevice)
		taken bool
		trees int
		busy  bool
	}{
		{"none", &lateWDA{silent: true}, nil, false, 1, false},
		{"a known one", &lateWDA{silent: true, page: "Passphrase"}, nil, false, 1, false},
		{"a new one", &lateWDA{silent: true, open: true, app: notes.ID}, nil, true, 1, false},
		{"a known name in another app", &lateWDA{silent: true, open: true, page: "Passphrase", app: springBoard}, nil, true, 1, false},
		{"a slow app", &lateWDA{silent: true, open: true, app: notes.ID}, func(d *WDADevice) {
			d.trees.sawApp(wdaApp{BundleID: notes.ID})
			d.trees.slower(notes.ID, treeFull, time.Now())
		}, false, 0, false},
		{"a tree asked for before", &lateWDA{silent: true, open: true, app: notes.ID}, func(d *WDADevice) {
			d.trees.inflight = &treeCall{depth: wdaDepth, done: make(chan struct{})}
		}, false, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(tc.f)
			defer srv.Close()
			d := &WDADevice{c: newWDAURL(srv.URL, ""), scale: 3}
			d.width, d.height = 1179, 2556
			if tc.set != nil {
				tc.set(d)
			}
			err := d.Type(t.Context(), "hi", driver.TypeOptions{Append: true, Submit: true, Judged: &driver.TypeJudged{App: notes, Secure: known}})
			var taken *driver.FocusTakenError
			if errors.As(err, &taken) != tc.taken || errors.Is(err, driver.ErrUnsupported) != tc.busy || !tc.taken && !tc.busy && err != nil {
				t.Errorf("error %v", err)
			}
			if typed := len(tc.f.did) > 0; typed == (tc.taken || tc.busy) || tc.f.trees != tc.trees {
				t.Errorf("did %q after %d trees", tc.f.did, tc.f.trees)
			}
		})
	}
}

// A tree that takes longer than the look waits stops the typing: the text
// would wait behind it and go into whatever has the focus by then. The
// request stays the one in flight, and the app counts as slow.
func TestWDATypeSlowLook(t *testing.T) {
	defer func(w time.Duration) { wdaLookWait = w }(wdaLookWait)
	wdaLookWait = 50 * time.Millisecond
	notes := screen.App{ID: "com.example.notes"}
	for _, tc := range []struct {
		name string
		f    *lateWDA
		app  bool // Append
		did  []string
	}{
		{"nothing done", &lateWDA{silent: true}, true, nil},
		{"emptied before", &lateWDA{first: "TextField", hushes: true}, false, []string{"clear E1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.f.hold = make(chan struct{})
			release := sync.OnceFunc(func() { close(tc.f.hold) })
			srv := httptest.NewServer(tc.f)
			defer srv.Close()
			defer release()
			d := &WDADevice{c: newWDAURL(srv.URL, ""), scale: 3}
			d.width, d.height = 1179, 2556
			judged := &driver.TypeJudged{App: notes}
			err := d.Type(t.Context(), "hi", driver.TypeOptions{Append: tc.app, Judged: judged})
			var building *treeBuildingError
			if !errors.As(err, &building) || building.cleared == tc.app || errors.Is(err, driver.ErrUnsupported) != tc.app {
				t.Fatalf("error %v", err)
			}
			d.trees.mu.Lock()
			c := d.trees.inflight
			d.trees.mu.Unlock()
			if c == nil || !d.trees.wasSlow(notes.ID) {
				t.Fatalf("in flight %v, slow %v", c != nil, d.trees.wasSlow(notes.ID))
			}
			release()
			<-c.done
			tc.f.mu.Lock()
			did := slices.Clone(tc.f.did)
			tc.f.mu.Unlock()
			if !slices.Equal(did, tc.did) {
				t.Errorf("did %q, want %q", did, tc.did)
			}
			// The next typing does not look again.
			if err := d.Type(t.Context(), "hi", driver.TypeOptions{Append: true, Judged: judged}); err != nil {
				t.Errorf("again: %v", err)
			}
			if d.trees.inflight != nil || tc.f.trees != 1 || len(tc.f.did) != len(tc.did)+1 {
				t.Errorf("again: %d trees, did %q", tc.f.trees, tc.f.did)
			}
		})
	}
}
