package gateway

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/DIYgod/pinky/internal/driver"
)

type muteProvider struct {
	*virtProvider
	mu    sync.Mutex
	calls []bool
}

func (p *muteProvider) MuteSupported(info driver.Info) bool { return info.Virtual }

func (p *muteProvider) SetMuted(ctx context.Context, deviceID string, muted bool) error {
	p.mu.Lock()
	p.calls = append(p.calls, muted)
	p.mu.Unlock()
	return nil
}

func TestMuteVirtualPhone(t *testing.T) {
	dir := t.TempDir()
	np, _, _ := newTwoPhones()
	vp := &virtProvider{netProvider: np}
	mp := &muteProvider{virtProvider: vp}
	g := twoPhones(t, dir, mp)
	v := viewUntil(t, g, "pixel", "virtual phone online", func(v DeviceView) bool { return v.Status == DeviceIdle })
	if !v.Features.Mute || v.Muted {
		t.Fatalf("initial view: Features.Mute=%v Muted=%v, want true/false", v.Features.Mute, v.Muted)
	}

	ctx := context.Background()
	if err := g.SetMuted(ctx, "pixel", true); err != nil {
		t.Fatalf("SetMuted(true): %v", err)
	}
	v = viewUntil(t, g, "pixel", "muted", func(v DeviceView) bool { return v.Muted })
	if !g.DeviceMuted("pixel") || !v.Muted {
		t.Fatalf("expected muted state")
	}

	if err := g.SetMuted(ctx, "pixel", false); err != nil {
		t.Fatalf("SetMuted(false): %v", err)
	}
	v = viewUntil(t, g, "pixel", "unmuted", func(v DeviceView) bool { return !v.Muted })
	if g.DeviceMuted("pixel") || v.Muted {
		t.Fatalf("expected unmuted state")
	}

	// Non-virtual phone cannot be muted.
	rv := viewUntil(t, g, "mi", "real phone online", func(v DeviceView) bool { return v.Status == DeviceIdle })
	if rv.Features.Mute {
		t.Fatal("real phone must not advertise Features.Mute")
	}
	if err := g.SetMuted(ctx, "mi", true); !errors.Is(err, driver.ErrUnsupported) {
		t.Fatalf("real phone SetMuted err = %v, want ErrUnsupported", err)
	}
}
