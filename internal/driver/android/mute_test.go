package android

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/DIYgod/pinky/internal/driver"
)

func TestAndroidMuteEmulator(t *testing.T) {
	p := NewProvider(Config{})
	if !p.MuteSupported(driver.Info{ID: "emulator-5554", Virtual: true}) {
		t.Fatal("expected emulator to support mute")
	}
	if p.MuteSupported(driver.Info{ID: "3e8be48e", Virtual: false}) {
		t.Fatal("real phone must not support mute")
	}

	vols := map[int]int{3: 11, 2: 6, 5: 4, 4: 7}
	p.muter.shellFn = func(ctx context.Context, serial, cmd string) ([]byte, error) {
		var stream, val int
		if _, err := fmt.Sscanf(cmd, "cmd media_session volume --stream %d --get", &stream); err == nil && strings.HasSuffix(cmd, "--get") {
			return []byte(fmt.Sprintf("[v] volume is %d in range [0..15]\n", vols[stream])), nil
		}
		if _, err := fmt.Sscanf(cmd, "cmd media_session volume --stream %d --set %d", &stream, &val); err == nil {
			vols[stream] = val
			return nil, nil
		}
		return nil, fmt.Errorf("unexpected cmd %q", cmd)
	}

	ctx := context.Background()
	if err := p.SetMuted(ctx, "3e8be48e", true); !errors.Is(err, driver.ErrUnsupported) {
		t.Fatalf("real phone mute err = %v, want ErrUnsupported", err)
	}
	if err := p.SetMuted(ctx, "emulator-5554", true); err != nil {
		t.Fatalf("mute emulator: %v", err)
	}
	for s, v := range vols {
		if v != 0 {
			t.Errorf("stream %d volume = %d after mute, want 0", s, v)
		}
	}
	if err := p.SetMuted(ctx, "emulator-5554", false); err != nil {
		t.Fatalf("unmute emulator: %v", err)
	}
	want := map[int]int{3: 11, 2: 6, 5: 4, 4: 7}
	for s, w := range want {
		if vols[s] != w {
			t.Errorf("stream %d volume = %d after unmute, want %d", s, vols[s], w)
		}
	}
}
