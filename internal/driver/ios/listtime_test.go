package ios

import (
	"context"
	"errors"
	"testing"

	"github.com/DIYgod/pinky/internal/driver"
	goios "github.com/danielpaulus/go-ios/ios"
)

// TestListOutOfTime: a listing whose time ran out before the phone was
// asked is an error, not an iPhone that does not answer, and the next one
// asks the phone (GitHub issue #479).
func TestListOutOfTime(t *testing.T) {
	p := sessionProvider(t, &fakeSession{})
	p.inspectFn = func(ctx context.Context, e goios.DeviceEntry) driver.Info {
		info := driver.Info{ID: e.Properties.SerialNumber, Platform: driver.IOS, State: driver.StateOnline, Backend: backendCoreDevice, OSVersion: "27.2"}
		if err := ctx.Err(); err != nil {
			info.State, info.Detail = driver.StateOffline, "The iPhone does not answer: "+err.Error()
		}
		return info
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if infos, err := p.List(ctx); !errors.Is(err, context.Canceled) || len(infos) != 0 {
		t.Fatalf("out of time: %+v, %v; want the context's error alone", infos, err)
	}
	if info := listOne(t, p); info.State != driver.StateOnline {
		t.Fatalf("the next listing = %+v; want the phone online", info)
	}
}
