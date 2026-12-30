package ui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	mg "github.com/egoist/mygo/ui"

	"github.com/DIYgod/pinky/internal/secret"
)

// traceEngine is a Trace Engine of the test's: it gives the code TULIP-42,
// and a key once approved.
type traceEngine struct {
	url      string
	approved atomic.Bool
	denied   atomic.Bool
	asked    atomic.Int32 // requests for the key
}

// newTraceEngine starts one, with its port in a home folder of the test's
// when running.
func newTraceEngine(t *testing.T, running bool) *traceEngine {
	t.Helper()
	e := &traceEngine{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth/device_authorization" {
			io.WriteString(w, `{"device_code":"dev-1","user_code":"TULIP-42","expires_in":300,"interval":1}`)
			return
		}
		e.asked.Add(1)
		switch {
		case e.approved.Load():
			fmt.Fprintf(w, `{"access_token":"sk-local-1","token_type":"Bearer","base_url":"%s/v1"}`, e.url)
		case e.denied.Load():
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, `{"error":"access_denied"}`)
		default:
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, `{"error":"authorization_pending"}`)
		}
	}))
	t.Cleanup(srv.Close)
	e.url = srv.URL
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("APPDATA", home)
	if running {
		dir, err := os.UserConfigDir()
		if err != nil {
			t.Fatal(err)
		}
		u, _ := url.Parse(srv.URL)
		dir = filepath.Join(dir, "TraceEngine")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "gateway.json"), []byte(`{"port":`+u.Port()+`}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return e
}

// newTraceApp is newAskApp on Trace Engine's row of Settings, with a Pilot
// that checks models.
func newTraceApp(t *testing.T) (*testApp, *checkingPilot, *mg.Tester) {
	t.Helper()
	ta, fp, tt := newAskApp(t, true, false)
	cp := &checkingPilot{fakePilot: fp}
	ta.app.opt.Pilot = cp
	ta.settings.PilotService = "trace-engine"
	ta.openAskSettings()
	// The button, once the keychain answered: the address mentions it too.
	ta.waitFor(t, "Connect Trace", func() bool {
		tt.Frame()
		_, ok := tt.Access("Connect Trace")
		return ok
	})
	return ta, cp, tt
}

func traceKey(ta *testApp) (string, error) {
	return secret.Get(context.Background(), ta.secrets(), secret.ModelKeyAccount("trace-engine"))
}

func TestConnectTrace(t *testing.T) {
	e := newTraceEngine(t, true)
	ta, cp, tt := newTraceApp(t)
	if ta.settings.PilotConfig().KeyOptional() {
		t.Error("Trace Engine needs no key")
	}
	if err := tt.Click("Connect Trace"); err != nil {
		t.Fatal(err)
	}
	frameUntil(t, ta, tt, "TULIP-42")
	if !hasText(tt, "Check that Trace Engine shows this code, then approve it there.") {
		t.Errorf("nothing says what to do with the code: %q", tt.Texts())
	}
	e.approved.Store(true)
	frameUntil(t, ta, tt, "The model answered and used a tool, in 1.2 s.")
	if key, err := traceKey(ta); err != nil || key != "sk-local-1" {
		t.Errorf("keychain has %q, %v", key, err)
	}
	if c := cp.checks(); len(c) != 1 || c[0].BaseURL != e.url+"/v1" || c[0].Model != "default" || c[0].KeyName() != "trace-engine" {
		t.Errorf("checked %+v", c)
	}
	if hasText(tt, "TULIP-42") || strings.Contains(strings.Join(tt.Texts(), "\n"), "sk-local-1") {
		t.Errorf("the code or the key shows: %q", tt.Texts())
	}
	if len(tt.OpenedURLs()) != 0 {
		t.Errorf("opened %q while Trace Engine runs", tt.OpenedURLs())
	}
	if ready, _ := ta.askReady(); !ready {
		t.Error("connected, but Ask Pinky is not ready")
	}
}

// TestConnectTraceCancelled: cancelled, or left, a request saves nothing,
// even when the person approves it afterwards.
func TestConnectTraceCancelled(t *testing.T) {
	for name, leave := range map[string]func(*testing.T, *testApp, *mg.Tester){
		"Cancel": func(t *testing.T, _ *testApp, tt *mg.Tester) {
			if err := tt.Click("Cancel"); err != nil {
				t.Fatal(err)
			}
		},
		// Closing only hides the window, which then builds no more.
		"the window closed": func(_ *testing.T, ta *testApp, _ *mg.Tester) { ta.closeMain() },
		"Cmd+W":             func(_ *testing.T, _ *testApp, tt *mg.Tester) { tt.Key(mg.Cmd, mg.KeyW) },
		"another page":      func(_ *testing.T, ta *testApp, _ *mg.Tester) { ta.page = pagePhones },
		"another section":   func(_ *testing.T, ta *testApp, _ *mg.Tester) { ta.set.sec = secPhones },
		"another service":   func(_ *testing.T, ta *testApp, _ *mg.Tester) { ta.settings.PilotService = "ollama" },
	} {
		t.Run(name, func(t *testing.T) {
			e := newTraceEngine(t, true)
			ta, cp, tt := newTraceApp(t)
			if err := tt.Click("Connect Trace"); err != nil {
				t.Fatal(err)
			}
			frameUntil(t, ta, tt, "TULIP-42")
			leave(t, ta, tt)
			tt.Frame()
			tt.Frame()
			if ta.ask.trace.cancel != nil || ta.ask.trace.code != "" {
				t.Fatalf("still asking: %+v", ta.ask.trace)
			}
			e.approved.Store(true)
			for range 75 { // longer than Pinky waits between two requests
				ta.sync()
				tt.Frame()
				time.Sleep(20 * time.Millisecond)
			}
			if key, err := traceKey(ta); !errors.Is(err, secret.ErrNotFound) {
				t.Errorf("saved %q, %v", key, err)
			}
			if len(ta.settings.PilotURLs) != 0 || len(cp.checks()) != 0 {
				t.Errorf("settings %v, checks %v", ta.settings.PilotURLs, cp.checks())
			}
		})
	}
}

// TestConnectTraceAgainAfterClosing: the request of a window that closed
// neither answers for the next one nor ends it.
func TestConnectTraceAgainAfterClosing(t *testing.T) {
	e := newTraceEngine(t, true)
	ta, _, tt := newTraceApp(t)
	for i := range 2 {
		if err := tt.Click("Connect Trace"); err != nil {
			t.Fatal(err)
		}
		frameUntil(t, ta, tt, "TULIP-42")
		if i == 0 {
			ta.closeMain()
			tt.Frame()
		}
	}
	e.approved.Store(true)
	frameUntil(t, ta, tt, "Saved")
	if key, err := traceKey(ta); err != nil || key != "sk-local-1" {
		t.Errorf("keychain has %q, %v", key, err)
	}
}

// TestConnectTraceLateAnswer: an answer that was already on its way to the
// main thread when the person cancelled is dropped.
func TestConnectTraceLateAnswer(t *testing.T) {
	e := newTraceEngine(t, true)
	ta, _, tt := newTraceApp(t)
	e.approved.Store(true)
	if err := tt.Click("Connect Trace"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for i := 0; i < 500 && e.asked.Load() == 0; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond) // the answer waits in the queue
	ta.stopTrace()
	for range 10 {
		ta.sync()
		tt.Frame()
		time.Sleep(10 * time.Millisecond)
	}
	if key, err := traceKey(ta); !errors.Is(err, secret.ErrNotFound) {
		t.Errorf("saved %q, %v", key, err)
	}
}

func TestConnectTraceErrors(t *testing.T) {
	e := newTraceEngine(t, true)
	ta, _, tt := newTraceApp(t)
	e.denied.Store(true)
	if err := tt.Click("Connect Trace"); err != nil {
		t.Fatal(err)
	}
	frameUntil(t, ta, tt, "The request was denied in Trace Engine.")
	if _, ok := tt.Access("Connect Trace"); !ok {
		t.Errorf("no way to try again: %q", tt.Texts())
	}

	// Not running: Pinky opens it, and says so when nothing does.
	newTraceEngine(t, false)
	tt.FailOpenURL(errors.New("no app"))
	if err := tt.Click("Connect Trace"); err != nil {
		t.Fatal(err)
	}
	frameUntil(t, ta, tt, "Trace Engine isn't running. Install it from yourtraceapp.com/engine and open it, then try again.")
	if got := tt.OpenedURLs(); !slices.Equal(got, []string{"traceengine://connect"}) {
		t.Errorf("opened %q", got)
	}
}
