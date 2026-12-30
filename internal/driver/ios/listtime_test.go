package ios

import (
	"context"
	"errors"
	"testing"
	"time"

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

// TestListSlowPhone: a phone that takes all of a listing's time hides no
// other, and stays what it was last known to be.
func TestListSlowPhone(t *testing.T) {
	p := sessionProvider(t, &fakeSession{})
	p.listFn = func() (goios.DeviceList, error) {
		return goios.DeviceList{DeviceList: []goios.DeviceEntry{entry("slow", 1, "USB"), entry("quick", 2, "USB")}}, nil
	}
	slow := false
	p.inspectFn = func(ctx context.Context, e goios.DeviceEntry) driver.Info {
		info := driver.Info{ID: e.Properties.SerialNumber, Platform: driver.IOS, State: driver.StateNeedsSetup, Setup: driver.SetupTrust}
		if slow && info.ID == "slow" {
			<-ctx.Done()
			info.State, info.Setup, info.Detail = driver.StateOffline, "", "The iPhone does not answer: "+ctx.Err().Error()
		} else if slow {
			info.State, info.Setup = driver.StateOnline, ""
		}
		return info
	}
	now := time.Now()
	p.now = func() time.Time { return now }
	if _, err := p.List(t.Context()); err != nil {
		t.Fatal(err)
	}
	slow, now = true, now.Add(time.Hour)
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	infos, err := p.List(ctx)
	if err != nil || len(infos) != 2 {
		t.Fatalf("List = %+v, %v; want both phones", infos, err)
	}
	for _, info := range infos {
		if info.ID == "quick" && info.State != driver.StateOnline {
			t.Errorf("the phone that answered = %+v", info)
		}
		if info.ID == "slow" && info.Setup != driver.SetupTrust {
			t.Errorf("the phone that was cut short = %+v; want what it was before", info)
		}
	}
}
