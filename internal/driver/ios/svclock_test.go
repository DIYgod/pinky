package ios

import (
	"context"
	"errors"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/DIYgod/pinky/internal/driver"
	goios "github.com/danielpaulus/go-ios/ios"
	dtx "github.com/danielpaulus/go-ios/ios/dtx_codec"
	"github.com/danielpaulus/go-ios/ios/xpc"
)

// What waits behind which of the device's locks (device.go, at shotMu): a
// screenshot holds shotMu for as long as the phone takes to send it, and
// the steps that need none of its services go on meanwhile (GitHub issue
// #291; docs/notes/ios.md, "What still waits behind svcMu").

// stuckShot has a screenshot on d hold shotMu until the returned func lets
// it go: the capture service it asks dials through a fake that waits. The
// func waits for the screenshot to end. It cancels the screenshot's
// context first, so that no other service is asked after the failed dial.
func stuckShot(t *testing.T, d *Device) (release func()) {
	t.Helper()
	dialing, answer := make(chan struct{}), make(chan struct{})
	d.shot = &cdService{name: screenCaptureService, dial: func(goios.DeviceEntry, string) (*xpc.Connection, error) {
		close(dialing)
		<-answer
		return nil, errors.New("no answer")
	}}
	d.preferCapture = true
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := d.ScreenshotPNG(ctx)
		done <- err
	}()
	receive(t, dialing, "the screenshot's dial")
	var once sync.Once
	release = func() {
		once.Do(func() {
			cancel()
			close(answer)
			receive(t, done, "the end of the screenshot")
		})
	}
	t.Cleanup(release)
	return release
}

// idleRAX is a live remoteAXService session that never reaches a phone:
// its Close has nothing to say goodbye to.
func idleRAX() *raxSession {
	s := &raxSession{conn: &dtx.Connection{}, done: make(chan struct{})}
	s.once.Do(func() {})
	return s
}

// idleAX is a live inspector session that never reaches a phone.
func idleAX() *axSession {
	a := &axSession{conn: &dtx.Connection{}, done: make(chan struct{})}
	a.once.Do(func() {})
	return a
}

// quickDevice is a Device with what the short steps look at in place: a
// link that lists the pasteboard service, the display info service, the
// inspector's and remoteAXService's sessions, a process known to be an
// app's and one known to be web content, and a fresh app list.
func quickDevice() *Device {
	d := &Device{
		info:    driver.Info{ID: "phone"},
		l:       &link{rsd: goios.RsdHandshakeResponse{Services: map[string]goios.RsdServiceEntry{pasteboardService: {Port: 1}}}},
		info2:   &cdService{name: deviceInfoService},
		hasInfo: true,
		ax:      idleAX(),
		rax:     idleRAX(),
		pidApps: map[uint64]driver.App{77: oldApp},
		apps:    &appCatalog{},
	}
	d.web.m = map[int]webEntry{952: {web: true, at: time.Now()}}
	d.apps.set(listOf(oldApp))
	return d
}

// shortSteps runs, one by one, the steps of reads, launches, settling and
// typing that need none of the screenshot services and do not wait for the
// phone, and fails when one of them does not answer at once. They run in
// an order that leaves each one something to look at.
func shortSteps(t *testing.T, d *Device) {
	t.Helper()
	ctx := context.Background()
	steps := []struct {
		name string
		run  func()
	}{
		{"noteReadWeb", func() { d.noteReadWeb(true, oldApp.ID, time.Now()) }},
		{"launchedApp", func() { d.launchedApp(newApp.ID) }},
		{"walkNamed", func() { d.walkNamed(oldApp.ID, time.Now()) }},
		{"pressedHome", d.pressedHome},
		{"stoppedApp", func() { d.stoppedApp(oldApp.ID) }},
		{"mayWalk", func() {
			if !d.mayWalk(nil) {
				t.Error("mayWalk: no walk after the app's page went with the app")
			}
		}},
		{"appForPID", func() {
			if app, ok := d.appForPID(ctx, 77); !ok || app.ID != oldApp.ID {
				t.Errorf("appForPID: %v, %v; want the app known for the process", app, ok)
			}
		}},
		{"markWebContent", func() {
			if els := d.markWebContent(ctx, pageWalk(952)); !els[1].Web {
				t.Error("markWebContent: the page's element is not marked web content")
			}
		}},
		{"webProcess", func() {
			if !d.webProcess(ctx, 952) {
				t.Error("webProcess: the page's process is not web content")
			}
		}},
		{"hasDisplayInfo", func() {
			if !d.hasDisplayInfo() {
				t.Error("hasDisplayInfo: false")
			}
		}},
		{"infoService", func() {
			if svc, err := d.infoService(); svc == nil {
				t.Errorf("infoService: %v", err)
			}
		}},
		{"pasteboard", func() {
			if d.pasteboard() == nil {
				t.Error("pasteboard: none")
			}
		}},
		{"settleView", func() { d.settleView(&media{}, time.Now(), time.Now()) }},
		{"pictureMoved", func() { d.pictureMoved(&media{}, time.Now()) }},
		{"raxNow", func() {
			if s, err := d.raxNow(); s == nil {
				t.Errorf("raxNow: %v", err)
			}
		}},
		{"raxReady", func() {
			if s, err := d.raxReady(ctx); s == nil {
				t.Errorf("raxReady: %v", err)
			}
		}},
		{"axReady", func() {
			if a, err := d.axReady(ctx); a == nil {
				t.Errorf("axReady: %v", err)
			}
		}},
		{"freshAX", devicePower{d}.freshAX},
		{"catalogNow", func() {
			if _, err := d.catalogNow(ctx); err != nil {
				t.Errorf("catalogNow: %v", err)
			}
		}},
	}
	for _, s := range steps {
		soon(t, s.name, func() bool { s.run(); return true })
	}
}

// TestShortStepsNotBehindScreenshot: while a screenshot waits for the
// phone, which over Wi-Fi takes up to 30 s a service, the steps that need
// none of its services answer at once: a read's bookkeeping and session
// checks, a launch's and Home's notes, the checks of settling after an
// action, and typing's pasteboard and remoteAXService session.
func TestShortStepsNotBehindScreenshot(t *testing.T) {
	d := quickDevice()
	stuckShot(t, d)
	shortSteps(t, d)
}

// TestScreenshotKeepsPhoneAwake: a phone does not rest while a screenshot
// waits for it, however long since its last use: restIfIdle finds shotMu
// held and leaves the services alone. It rests once the screenshot ended.
func TestScreenshotKeepsPhoneAwake(t *testing.T) {
	d := restDevice(t, func(context.Context) (*link, error) { return restLink(), nil })
	release := stuckShot(t, d)
	later := time.Now().Add(2 * restIdle)
	if soon(t, "restIfIdle", func() bool { return d.restIfIdle(later) }) || d.Resting() {
		t.Fatal("rested during a screenshot")
	}
	release()
	if !d.restIfIdle(later) || !d.Resting() {
		t.Fatal("did not rest after the screenshot")
	}
}

// TestCloseWaitsForScreenshot: Close closes the screenshot services only
// after a screenshot under way, here one that waits for the phone to wake,
// and the tunnel after them.
func TestCloseWaitsForScreenshot(t *testing.T) {
	waking, woken := make(chan struct{}), make(chan struct{})
	d := &Device{info: driver.Info{ID: "phone"}, l: restLink(), openedAt: time.Now(), resting: true, preferCapture: true}
	d.redial = func(context.Context) (*link, error) {
		close(waking)
		<-woken
		return nil, errors.New("the phone is gone")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	shot := make(chan error, 1)
	go func() {
		_, err := d.ScreenshotPNG(ctx)
		shot <- err
	}()
	receive(t, waking, "the screenshot's wake")
	closed := make(chan error, 1)
	go func() { closed <- d.Close() }()
	waits(t, closed, "Close")
	if tunnelClosed(d.cur()) {
		t.Fatal("Close closed the tunnel under the screenshot")
	}
	cancel() // so that the screenshot asks no other service
	close(woken)
	receive(t, shot, "the end of the screenshot")
	receive(t, closed, "Close")
	if !tunnelClosed(d.cur()) {
		t.Error("the tunnel stayed open")
	}
}

// restHolding starts restIfIdle on d and returns its result once the rest
// holds the service locks, held up in procs.take, whose lock the caller
// then holds; nil when a TryLock of the test's came first, so that the
// rest gave up.
func restHolding(t *testing.T, d *Device, now time.Time) <-chan bool {
	t.Helper()
	d.procs.mu.Lock()
	rested := make(chan bool, 1)
	go func() { rested <- d.restIfIdle(now) }()
	for deadline := time.Now().Add(5 * time.Second); ; runtime.Gosched() {
		select {
		case <-rested:
			d.procs.mu.Unlock()
			return nil
		default:
		}
		// shotMu is the last lock the rest takes before procs.take.
		if !d.shotMu.TryLock() {
			return rested
		}
		d.shotMu.Unlock()
		if time.Now().After(deadline) {
			d.procs.mu.Unlock()
			t.Fatal("the rest never took shotMu")
		}
	}
}

// TestRestHoldsLocksUntilResting: restIfIdle lets go of the service locks
// only once the device is marked resting, so that a call that takes one
// next and needs a service wakes the phone instead of dialing through the
// tunnel the rest is about to close. The rest is held up with the locks,
// then at lmu, where it marks the device resting.
func TestRestHoldsLocksUntilResting(t *testing.T) {
	later := time.Now().Add(2 * restIdle)
	var d *Device
	var rested <-chan bool
	for rested == nil {
		d = restDevice(t, func(context.Context) (*link, error) { return restLink(), nil })
		rested = restHolding(t, d, later)
	}
	d.lmu.Lock()
	d.procs.mu.Unlock()
	locks := []struct {
		name string
		mu   *sync.Mutex
	}{{"svcMu", &d.svcMu}, {"shotMu", &d.shotMu}}
	for end := time.Now().Add(50 * time.Millisecond); time.Now().Before(end); runtime.Gosched() {
		for _, l := range locks {
			if l.mu.TryLock() {
				l.mu.Unlock()
				d.lmu.Unlock()
				t.Fatalf("restIfIdle let go of %s before it marked the device resting", l.name)
			}
		}
	}
	d.lmu.Unlock()
	if !receive(t, rested, "the rest") || !d.Resting() {
		t.Fatal("did not rest")
	}
}
