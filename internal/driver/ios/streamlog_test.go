package ios

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/DIYgod/pinky/internal/driver"
	goios "github.com/danielpaulus/go-ios/ios"
)

// The log says when the phone's screen stream started, when it stopped and
// why, as the phone's camera stays black meanwhile (GitHub issue #478).
func TestStreamLog(t *testing.T) {
	var buf bytes.Buffer
	d := &Device{l: &link{}, done: make(chan struct{}), log: slog.New(slog.NewTextHandler(&buf, nil)), info: driver.Info{ID: "phone"}}
	d.startFn = func(context.Context, *link, int) (*media, error) {
		f, _ := probeStream(t, false)
		return f.m, nil
	}
	d.hidFn = func(goios.DeviceEntry) (*hidSession, error) { return &hidSession{}, nil }

	view, err := d.Stream(t.Context(), driver.StreamOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if s := buf.String(); !strings.Contains(s, `msg="iphone: screen stream started" device=phone`) {
		t.Fatalf("log after the start:\n%s", s)
	}
	if d.stopIfIdle(time.Now().Add(2 * streamIdle)) {
		t.Fatal("stopped while a view is open")
	}
	view.Close()
	if s := buf.String(); strings.Contains(s, "stopped") {
		t.Fatalf("the log says it stopped as the view closed:\n%s", s)
	}
	if !d.stopIfIdle(time.Now().Add(2 * streamIdle)) {
		t.Fatal("the idle stream did not stop")
	}
	if s := buf.String(); !strings.Contains(s, `msg="iphone: screen stream stopped" device=phone why=idle`) || !strings.Contains(s, "answered=true") {
		t.Fatalf("log after the idle stop:\n%s", s)
	}
}

// A stop whose connection closed instead of an answer is no failure, as the
// phone often closes it while stopping, but the log says so.
func TestStreamLogUnanswered(t *testing.T) {
	var buf bytes.Buffer
	d := &Device{log: slog.New(slog.NewTextHandler(&buf, nil)), info: driver.Info{ID: "phone"}}
	f, _ := probeStream(t, false)
	f.m.svc = &cdService{name: displayService, closed: true}
	if err := d.stopMedia(f.m, "closed"); err != nil {
		t.Fatalf("stopMedia = %v", err)
	}
	s := buf.String()
	if !strings.Contains(s, "level=INFO") || !strings.Contains(s, "why=closed") || !strings.Contains(s, "answered=false") {
		t.Fatalf("log:\n%s", s)
	}
}
