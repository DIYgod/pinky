package traceengine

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
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const (
	deviceAnswer  = `{"device_code":"dev-1","user_code":"TULIP-42","expires_in":300,"interval":1}`
	pendingAnswer = `{"error":"authorization_pending"}`
	tokenAnswer   = `{"access_token":"sk-local-1","token_type":"Bearer","base_url":"http://127.0.0.1:47631/v1"}`
)

// fakeEngine answers as Trace Engine does: device to the request for a
// code, then each of tokens in turn, the last one again and again. It
// writes the port down in a state folder of the test's, unless hidden.
type fakeEngine struct {
	*httptest.Server
	asked atomic.Int32
}

func newFakeEngine(t *testing.T, device string, tokens ...string) *fakeEngine {
	t.Helper()
	f := &fakeEngine{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" || r.Header.Get("Origin") != "" {
			t.Errorf("request: %s %s %v", r.Method, r.URL, r.Header)
		}
		answer := device
		switch r.URL.Path {
		case "/oauth/device_authorization":
			if string(body) != `{"client_name":"Pinky"}` {
				t.Errorf("asked with %s", body)
			}
		case "/oauth/token":
			if !strings.Contains(string(body), `"device_code":"dev-1"`) || !strings.Contains(string(body), deviceGrant) {
				t.Errorf("asked for the key with %s", body)
			}
			answer = tokens[min(int(f.asked.Add(1)), len(tokens))-1]
		default:
			t.Errorf("request to %s", r.URL.Path)
		}
		if strings.Contains(answer, `"error"`) {
			w.WriteHeader(http.StatusBadRequest)
		}
		io.WriteString(w, answer)
	}))
	t.Cleanup(f.Close)
	return f
}

// run writes the engine's port down, as it does while it runs.
func (f *fakeEngine) run(t *testing.T) {
	t.Helper()
	u, _ := url.Parse(f.URL)
	writeState(t, fmt.Sprintf(`{"port":%s,"pid":1,"version":"0.4.2"}`, u.Port()))
}

func writeState(t *testing.T, s string) {
	t.Helper()
	dir, err := stateDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "gateway.json"), []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}

// ownHome keeps a test off the real Trace Engine's folder, and shortens
// the wait for it to start.
func ownHome(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "config"))
	t.Setenv("APPDATA", filepath.Join(dir, "appdata"))
	wait, every := startWait, startEvery
	startWait, startEvery = 500*time.Millisecond, 5*time.Millisecond
	t.Cleanup(func() { startWait, startEvery = wait, every })
}

func noOpen(t *testing.T) func(context.Context) error {
	return func(context.Context) error {
		t.Error("opened Trace Engine, which runs")
		return nil
	}
}

func TestConnect(t *testing.T) {
	ownHome(t)
	f := newFakeEngine(t, deviceAnswer, pendingAnswer, tokenAnswer)
	f.run(t)
	r, err := Begin(t.Context(), noOpen(t))
	if err != nil || r.Code != "TULIP-42" {
		t.Fatalf("%+v, %v", r, err)
	}
	r.interval = time.Millisecond
	conn, err := r.Wait(t.Context())
	if err != nil || conn != (Connection{BaseURL: "http://127.0.0.1:47631/v1", Key: "sk-local-1"}) {
		t.Fatalf("%+v, %v", conn, err)
	}
}

func TestConnectAnswers(t *testing.T) {
	ownHome(t)
	for _, c := range []struct {
		answer string
		want   error // nil: any other error
	}{
		{`{"error":"access_denied"}`, ErrDenied},
		{`{"error":"expired_token"}`, ErrExpired},
		{`{"error":"invalid_grant"}`, nil},
		{`not JSON`, nil},
		// A key goes nowhere but to this computer.
		{strings.Replace(tokenAnswer, "127.0.0.1", "example.com", 1), nil},
		{strings.Replace(tokenAnswer, "127.0.0.1", "127.0.0.1@example.com", 1), nil},
		{strings.Replace(tokenAnswer, "http:", "https:", 1), nil},
		{strings.Replace(tokenAnswer, "sk-local-1", `sk\nlocal`, 1), nil},
		{strings.Replace(tokenAnswer, "sk-local-1", "", 1), nil},
	} {
		f := newFakeEngine(t, deviceAnswer, c.answer)
		f.run(t)
		r, err := Begin(t.Context(), noOpen(t))
		if err != nil {
			t.Fatal(err)
		}
		conn, err := r.Wait(t.Context())
		if err == nil || conn != (Connection{}) || c.want != nil && !errors.Is(err, c.want) {
			t.Errorf("%s: %+v, %v", c.answer, conn, err)
		}
		if err != nil && strings.Contains(err.Error(), "sk-local") {
			t.Errorf("the key in the error: %v", err)
		}
	}
	for _, device := range []string{`{}`, `<html>`, `{"error":"invalid_request"}`} {
		newFakeEngine(t, device).run(t)
		if r, err := Begin(t.Context(), noOpen(t)); err == nil {
			t.Errorf("%s: %+v", device, r)
		}
	}
	r := &Request{expires: time.Now().Add(-time.Second)}
	if _, err := r.Wait(t.Context()); !errors.Is(err, ErrExpired) {
		t.Errorf("after its time: %v", err)
	}
}

func TestConnectFollowsNoRedirect(t *testing.T) {
	ownHome(t)
	elsewhere := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("followed the redirect")
	}))
	defer elsewhere.Close()
	f := &fakeEngine{Server: httptest.NewServer(http.RedirectHandler(elsewhere.URL, http.StatusTemporaryRedirect))}
	defer f.Close()
	f.run(t)
	if r, err := Begin(t.Context(), noOpen(t)); err == nil {
		t.Errorf("%+v", r)
	}
}

func TestBeginOpensTraceEngine(t *testing.T) {
	ownHome(t)
	f := newFakeEngine(t, deviceAnswer)
	// Nothing opens the link: it is not installed.
	if _, err := Begin(t.Context(), func(context.Context) error { return errors.New("no app") }); !errors.Is(err, ErrNotRunning) {
		t.Errorf("not installed: %v", err)
	}
	// Opened, but it never runs; what it left behind says no port.
	writeState(t, `{"port":0}`)
	if _, err := Begin(t.Context(), func(context.Context) error { return nil }); !errors.Is(err, ErrNotRunning) {
		t.Errorf("never started: %v", err)
	}
	r, err := Begin(t.Context(), func(context.Context) error { f.run(t); return nil })
	if err != nil || r.Code != "TULIP-42" {
		t.Errorf("started: %+v, %v", r, err)
	}
}

func TestCancel(t *testing.T) {
	ownHome(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	// Before anything: it is not even opened.
	if _, err := Begin(ctx, noOpen(t)); !errors.Is(err, context.Canceled) {
		t.Errorf("before: %v", err)
	}
	// While it starts.
	ctx, cancel = context.WithCancel(t.Context())
	if _, err := Begin(ctx, func(context.Context) error { cancel(); return nil }); !errors.Is(err, context.Canceled) {
		t.Errorf("starting: %v", err)
	}
	// While the person decides.
	f := newFakeEngine(t, deviceAnswer, pendingAnswer)
	f.run(t)
	ctx, cancel = context.WithCancel(t.Context())
	r, err := Begin(ctx, noOpen(t))
	if err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(20*time.Millisecond, cancel)
	if _, err := r.Wait(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("waiting: %v", err)
	}
}
