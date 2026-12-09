package android

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"sync"

	"github.com/DIYgod/pinky/internal/driver"
)

// Muting an Android emulator through adb: sets the audible streams
// (music, ring, alarm, notification) to 0 and remembers their previous
// levels so unmuting puts them back. Real Android phones are untouched.

var emulatorAudioStreams = []struct {
	id       int
	fallback int
}{
	{id: 3, fallback: 8}, // STREAM_MUSIC
	{id: 2, fallback: 5}, // STREAM_RING
	{id: 5, fallback: 5}, // STREAM_NOTIFICATION
	{id: 4, fallback: 5}, // STREAM_ALARM
}

var mediaVolumeRe = regexp.MustCompile(`volume is (\d+)`)

func parseMediaVolume(out string) (int, bool) {
	m := mediaVolumeRe.FindStringSubmatch(out)
	if len(m) != 2 {
		return 0, false
	}
	v, err := strconv.Atoi(m[1])
	if err != nil {
		return 0, false
	}
	return v, true
}

type avdMuter struct {
	mu      sync.Mutex
	saved   map[string]map[int]int
	shellFn func(ctx context.Context, serial, cmd string) ([]byte, error)
}

func (p *Provider) runShell(ctx context.Context, serial, cmd string) ([]byte, error) {
	if p.muter.shellFn != nil {
		return p.muter.shellFn(ctx, serial, cmd)
	}
	return p.cfg.Client.Shell(ctx, serial, cmd)
}

// MuteSupported implements driver.Muter: true for Android emulators only.
func (p *Provider) MuteSupported(info driver.Info) bool {
	return info.Virtual && emulatorSerial(info.ID)
}

// SetMuted implements driver.Muter: silences or restores an Android
// emulator's media, ring, notification and alarm streams via adb.
func (p *Provider) SetMuted(ctx context.Context, deviceID string, muted bool) error {
	if !emulatorSerial(deviceID) {
		return fmt.Errorf("android mute %s: %w", deviceID, driver.ErrUnsupported)
	}
	if muted {
		prev := map[int]int{}
		for _, s := range emulatorAudioStreams {
			if out, err := p.runShell(ctx, deviceID, fmt.Sprintf("cmd media_session volume --stream %d --get", s.id)); err == nil {
				if v, ok := parseMediaVolume(string(out)); ok && v > 0 {
					prev[s.id] = v
				}
			}
			if _, err := p.runShell(ctx, deviceID, fmt.Sprintf("cmd media_session volume --stream %d --set 0", s.id)); err != nil {
				return fmt.Errorf("mute %s stream %d: %w", deviceID, s.id, err)
			}
		}
		p.muter.mu.Lock()
		if p.muter.saved == nil {
			p.muter.saved = map[string]map[int]int{}
		}
		if _, exists := p.muter.saved[deviceID]; !exists && len(prev) > 0 {
			p.muter.saved[deviceID] = prev
		}
		p.muter.mu.Unlock()
		return nil
	}

	p.muter.mu.Lock()
	prev := p.muter.saved[deviceID]
	delete(p.muter.saved, deviceID)
	p.muter.mu.Unlock()

	for _, s := range emulatorAudioStreams {
		vol := s.fallback
		if prev != nil {
			if saved, ok := prev[s.id]; ok && saved > 0 {
				vol = saved
			}
		}
		if _, err := p.runShell(ctx, deviceID, fmt.Sprintf("cmd media_session volume --stream %d --set %d", s.id, vol)); err != nil {
			return fmt.Errorf("unmute %s stream %d: %w", deviceID, s.id, err)
		}
	}
	return nil
}

var _ driver.Muter = (*Provider)(nil)
