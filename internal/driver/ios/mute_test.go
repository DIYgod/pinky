//go:build darwin

package ios

import (
	"context"
	"slices"
	"sync"
	"testing"
)

func TestSimDescendantPIDs(t *testing.T) {
	raw := `
  1     0 /sbin/launchd
  100   1 launchd_sim /Users/yuho/Library/Developer/CoreSimulator/Devices/SIM-AAA/data/var/run/launchd_bootstrap.plist
  101 100 /Library/Developer/CoreSimulator/Runtimes/SpringBoard.app/SpringBoard
  102 101 /Users/yuho/Library/Developer/CoreSimulator/Devices/SIM-AAA/data/Containers/Bundle/Application/App1/MusicApp
  200   1 launchd_sim /Users/yuho/Library/Developer/CoreSimulator/Devices/SIM-BBB/data/var/run/launchd_bootstrap.plist
  201 200 /Library/Developer/CoreSimulator/Runtimes/SpringBoard.app/SpringBoard
  300   1 /Applications/Spotify.app/Contents/MacOS/Spotify
`
	procs := parseProcessList(raw)
	got := simDescendantPIDs(procs, "SIM-AAA")
	for _, want := range []int32{100, 101, 102} {
		if !got[want] {
			t.Errorf("expected pid %d in SIM-AAA descendants, got %v", want, got)
		}
	}
	for _, notWant := range []int32{1, 200, 201, 300} {
		if got[notWant] {
			t.Errorf("did not expect pid %d in SIM-AAA descendants, got %v", notWant, got)
		}
	}
}

func TestSimMuterToggle(t *testing.T) {
	var mu sync.Mutex
	var started [][]uint32
	var stopped int

	m := &simMuter{
		supportedFn: func() bool { return true },
		procsFn: func(ctx context.Context) ([]procEntry, error) {
			return []procEntry{
				{pid: 100, ppid: 1, args: "launchd_sim /Users/u/Library/Developer/CoreSimulator/Devices/UDID-1/data/var/run/launchd_bootstrap.plist"},
				{pid: 101, ppid: 100, args: "/System/Library/CoreServices/SpringBoard.app/SpringBoard"},
				{pid: 102, ppid: 101, args: "/Users/u/Library/Developer/CoreSimulator/Devices/UDID-1/data/App"},
				{pid: 999, ppid: 1, args: "/Applications/Music.app/Contents/MacOS/Music"},
			}, nil
		},
		audioFn: func() map[int32]uint32 {
			return map[int32]uint32{101: 42, 102: 77, 999: 88}
		},
		startTapFn: func(udid string, objs []uint32) (*simAudioTap, error) {
			mu.Lock()
			started = append(started, slices.Clone(objs))
			mu.Unlock()
			return &simAudioTap{tapID: 1, aggID: 2, objects: slices.Clone(objs)}, nil
		},
		stopTapFn: func(t *simAudioTap) {
			if t != nil {
				mu.Lock()
				stopped++
				mu.Unlock()
			}
		},
	}

	ctx := context.Background()
	if err := m.setMuted(ctx, "UDID-1", true); err != nil {
		t.Fatalf("mute: %v", err)
	}
	mu.Lock()
	if len(started) != 1 || !slices.Equal(started[0], []uint32{42, 77}) {
		t.Fatalf("started taps = %v, want [[42 77]]", started)
	}
	mu.Unlock()

	// Muting again is idempotent.
	if err := m.setMuted(ctx, "UDID-1", true); err != nil {
		t.Fatalf("mute again: %v", err)
	}
	mu.Lock()
	if len(started) != 1 {
		t.Fatalf("expected idempotent mute, got %d starts", len(started))
	}
	mu.Unlock()

	if err := m.setMuted(ctx, "UDID-1", false); err != nil {
		t.Fatalf("unmute: %v", err)
	}
	mu.Lock()
	if stopped != 1 {
		t.Fatalf("stopped = %d, want 1", stopped)
	}
	mu.Unlock()
}
