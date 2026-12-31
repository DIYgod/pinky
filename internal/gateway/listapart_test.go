package gateway

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DIYgod/pinky/internal/demo"
	"github.com/DIYgod/pinky/internal/driver"
)

// mutedProvider lists its phones until muted, and then, like an adb server
// that takes connections and says nothing, only gives up as ctx ends.
type mutedProvider struct {
	*demo.Provider
	muted atomic.Bool
	lists atomic.Int32
}

func (p *mutedProvider) List(ctx context.Context) ([]driver.Info, error) {
	p.lists.Add(1)
	if p.muted.Load() {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return p.Provider.List(ctx)
}

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

// TestStuckListingLeavesOthersAlone: while the adb server does not answer,
// the iPhones are found and opened all the same, and Android's keep their
// state; the log says so once, and once more when it works again (GitHub
// issue #479).
func TestStuckListingLeavesOthersAlone(t *testing.T) {
	oldTimeout, oldHold := listTimeout, stuckListHold
	t.Cleanup(func() { listTimeout, stuckListHold = oldTimeout, oldHold })
	listTimeout, stuckListHold = 100*time.Millisecond, time.Hour

	android := &mutedProvider{Provider: demo.NewProvider(driver.Android, demo.NewDevice("pixel", "Pixel 9", driver.Android))}
	ios := &mutedProvider{Provider: demo.NewProvider(driver.IOS, demo.NewDevice("iphone", "iPhone", driver.IOS))}
	android.muted.Store(true)
	log := &lockedBuffer{}
	g, _ := newTestGateway(t, func(o *Options) {
		o.Providers = []driver.Provider{android, ios}
		o.DiscoverEvery = time.Hour
		o.Logger = slog.New(slog.NewTextHandler(log, nil))
	})
	online := func(id string) bool { v, ok := viewOf(g, id); return ok && v.Status != DeviceOffline }
	if !online("iphone") {
		t.Fatal("the iPhone is not online while Android's listing is stuck")
	}

	// The loop leaves the stuck one out, and goes on with the other.
	a, i := android.lists.Load(), ios.lists.Load()
	g.look(t.Context(), true)
	if android.lists.Load() != a || ios.lists.Load() != i+1 {
		t.Fatalf("a pass of the loop asked Android %d times and iOS %d times; want 0 and 1", android.lists.Load()-a, ios.lists.Load()-i)
	}
	// A pass that was asked for tries it.
	g.Refresh(t.Context())
	if android.lists.Load() != a+1 {
		t.Fatal("Refresh did not ask Android")
	}
	if n := strings.Count(log.String(), `msg="list devices" platform=android`); n != 1 {
		t.Fatalf("%d warnings; want 1:\n%s", n, log)
	}

	android.muted.Store(false)
	g.Refresh(t.Context())
	if !online("pixel") || !online("iphone") {
		t.Fatal("not both online once Android answers")
	}
	if n := strings.Count(log.String(), "works again"); n != 1 {
		t.Fatalf("%d lines that it works again; want 1", n)
	}

	// Stuck again: the phone it listed before does not go offline.
	android.muted.Store(true)
	g.Refresh(t.Context())
	if !online("pixel") || !online("iphone") {
		t.Fatal("a listing without an answer took a phone offline")
	}
}

// TestPassOutOfTimeHoldsNothing: a pass that ran out of time itself, as
// the short first one may, does not make the loop leave the provider out.
func TestPassOutOfTimeHoldsNothing(t *testing.T) {
	p := &mutedProvider{Provider: demo.NewProvider(driver.Android, demo.NewDevice("pixel", "Pixel 9", driver.Android))}
	g, _ := newTestGateway(t, func(o *Options) { o.Providers = []driver.Provider{p}; o.DiscoverEvery = time.Hour })
	p.muted.Store(true)
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	g.look(ctx, true)
	n := p.lists.Load()
	p.muted.Store(false)
	g.look(t.Context(), true)
	if p.lists.Load() != n+1 {
		t.Fatal("the loop left the provider out after a pass that ran out of time")
	}
}
