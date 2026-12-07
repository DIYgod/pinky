package gateway

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/DIYgod/pinky/internal/demo"
	"github.com/DIYgod/pinky/internal/driver"
	"github.com/DIYgod/pinky/internal/policy"
)

// listsDev is a driver that keeps the app list it read, as the iOS driver
// does (driver.AppsNower): AppsNow gives kept at once, and Apps the list
// read again, all. Only these two are called.
type listsDev struct {
	driver.Device
	kept, all []driver.App
	nowErr    error
	nows      int // calls of AppsNow
	alls      int // calls of Apps
}

func (d *listsDev) AppsNow(context.Context) ([]driver.App, error) {
	d.nows++
	return d.kept, d.nowErr
}

func (d *listsDev) Apps(context.Context) ([]driver.App, error) {
	d.alls++
	return d.all, nil
}

// readsApps is a driver that keeps no app list: Apps alone.
type readsApps struct {
	driver.Device
	all  []driver.App
	alls int
}

func (d *readsApps) Apps(context.Context) ([]driver.App, error) {
	d.alls++
	return d.all, nil
}

// GitHub issue #276: the app an agent names is found in the list the driver
// has at once, and the list is read again (Apps) only for a name it has no
// sure match for, which may be an app installed since it was read.
func TestFindAppNow(t *testing.T) {
	ctx := context.Background()
	notes := driver.App{ID: "com.example.notes", Name: "Notes"}
	maps := driver.App{ID: "com.example.maps", Name: "Maps"}
	for _, c := range []struct {
		name string
		want string // the id found; "" for none
		alls int    // reads of the list again (Apps)
	}{
		{"notes", notes.ID, 0},
		{notes.ID, notes.ID, 0},
		{"Maps", maps.ID, 1}, // installed since the list was read
		{"Weather", "", 1},
	} {
		d := &listsDev{kept: []driver.App{notes}, all: []driver.App{notes, maps}}
		m, err := findAppNow(ctx, d, c.name)
		if err != nil {
			t.Fatalf("%q: %v", c.name, err)
		}
		if m.ok != (c.want != "") || m.app.ID != c.want || d.nows != 1 || d.alls != c.alls {
			t.Errorf("%q: found %q (%v) after %d calls of AppsNow and %d of Apps; want %q after 1 and %d",
				c.name, m.app.ID, m.ok, d.nows, d.alls, c.want, c.alls)
		}
	}

	// A name the kept list has only similar apps for: the list read again
	// may have the app itself.
	plus := driver.App{ID: "com.example.mapsplus", Name: "Maps Plus"}
	d := &listsDev{kept: []driver.App{plus}, all: []driver.App{plus, maps}}
	if m, err := findAppNow(ctx, d, "maps"); err != nil || !m.ok || m.app.ID != maps.ID || d.alls != 1 {
		t.Errorf("a name only part of an app's in the kept list: %+v, %v after %d reads; want Maps after 1", m, err, d.alls)
	}

	// A driver that keeps no list is read once, as before.
	r := &readsApps{all: []driver.App{notes}}
	if m, err := findAppNow(ctx, r, "Weather"); err != nil || m.ok || r.alls != 1 {
		t.Errorf("no kept list: %+v, %v after %d reads; want none after 1", m, err, r.alls)
	}

	// The kept list's error is the answer: the list is not read again.
	broken := errors.New("app list: connection reset")
	d = &listsDev{nowErr: broken}
	if _, err := findAppNow(ctx, d, "Notes"); !errors.Is(err, broken) || d.alls != 0 {
		t.Errorf("AppsNow failed: %v after %d reads; want its error after none", err, d.alls)
	}
	if _, _, err := appsNow(ctx, nil); !errors.Is(err, driver.ErrOffline) {
		t.Errorf("no driver: %v; want ErrOffline", err)
	}
}

// keptDev is a demo phone whose driver keeps the app list it read, as an
// iPhone's (driver.AppsNower): AppsNow gives kept, while Apps gives the
// phone's list as it is now. Launch notes the apps it opens.
type keptDev struct {
	*extraDev
	kept []driver.App

	omu    sync.Mutex
	opened []string
}

func (d *keptDev) AppsNow(context.Context) ([]driver.App, error) {
	return slices.Clone(d.kept), nil
}

func (d *keptDev) Launch(ctx context.Context, app string) error {
	d.omu.Lock()
	d.opened = append(d.opened, app)
	d.omu.Unlock()
	return d.extraDev.Launch(ctx, app)
}

func (d *keptDev) launches() []string {
	d.omu.Lock()
	defer d.omu.Unlock()
	return slices.Clone(d.opened)
}

// GitHub issue #276: phone_launch and phone_app find the app an agent names
// in the list the driver has at once, an iPhone's old one too, and look in
// the list read again (Apps) for an app installed since. The kept list here
// names Dinely by a name it no longer has and lacks Chatter, so which app
// opens tells which list named it.
func TestAppNamesFromKeptList(t *testing.T) {
	ctx := context.Background()
	x := newExtraDev("pixel", "Pixel 9")
	x.pkgs = map[string]driver.Package{"camera": {ID: "com.vendor.camera", Name: "Camera", Version: "2"}}
	dev := &keptDev{extraDev: x, kept: []driver.App{
		{ID: demo.Dinely, Name: "Dinner"},
		{ID: "com.android.settings", Name: "Settings", System: true},
		// A system app the phone's list leaves out: an install over it is
		// refused by the kept list alone.
		{ID: "com.vendor.camera", Name: "Camera", System: true},
	}}
	g := newExtraGateway(t, x, func(o *Options) {
		o.Providers = []driver.Provider{videoProvider{demo.NewProvider(driver.Android, x.Device), dev}}
	})
	s, _ := connect(t, g, "Open apps")

	// Only the kept list names Dinely "Dinner".
	mustStatus(t, s.Act(ctx, Call{}, Action{Tool: "launch", App: "Dinner"}), StatusSettled)
	// Only the phone's list now has Chatter, installed since.
	mustStatus(t, s.Act(ctx, Call{}, Action{Tool: "launch", App: "Chatter"}), StatusSettled)
	if got := dev.launches(); !slices.Equal(got, []string{demo.Dinely, demo.Chatter}) {
		t.Fatalf("launched %v; want Dinely by the kept list, then Chatter by the list read again", got)
	}
	res := s.Act(ctx, Call{}, Action{Tool: "launch", App: "Weather"})
	if res.Error != ErrNotFound || !strings.Contains(res.Message, "No installed app matches") {
		t.Fatalf("an app on neither list: %+v", res)
	}

	// phone_app finds its app the same way.
	mustStatus(t, s.App(ctx, AppRequest{Action: "stop", App: "Dinner"}), StatusSettled)
	putFile(t, g, "camera.apk", "camera")
	res = s.App(ctx, AppRequest{Action: "install", Paths: []string{"camera.apk"}})
	if res.Status != StatusBlocked || res.Rule != policy.RuleSystemApps {
		t.Fatalf("install over a system app of the kept list: %+v", res)
	}
	if len(x.installed) != 0 {
		t.Fatalf("installed %v", x.installed)
	}
}
