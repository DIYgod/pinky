package pilot

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/DIYgod/pinky/internal/gateway"
)

// drop takes the demo phone off the network and waits until the gateway
// has seen it.
func (h *harness) drop(t *testing.T) {
	t.Helper()
	h.dev.SetOffline(true)
	for deadline := time.Now().Add(2 * time.Second); h.g.Devices()[0].Status != gateway.DeviceOffline; time.Sleep(2 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the phone did not go offline")
		}
	}
}

// A phone on Wi-Fi drops off for a moment: Pinky waits for it, and the
// model, which has no way to wait, hears that it is back.
func TestPhoneDropsOffAndComesBack(t *testing.T) {
	h := newHarness(t)
	h.api.turns = []func(string, *http.Request) any{
		func(string, *http.Request) any {
			h.drop(t)
			time.AfterFunc(300*time.Millisecond, func() { h.dev.SetOffline(false) })
			return message("tool_use", 100, use("t1", "phone_observe", nil))
		},
		func(last string, _ *http.Request) any {
			if !strings.HasPrefix(last, "error: device_offline\n") || !strings.Contains(last, "is back") {
				t.Errorf("the call on the phone that dropped: %q", last)
			}
			return message("tool_use", 100, use("t2", "phone_launch", map[string]any{"app": "Dinely"}))
		},
		func(last string, _ *http.Request) any {
			if !strings.HasPrefix(last, "settled") {
				t.Errorf("the call after it: %q", last)
			}
			return message("tool_use", 100, use("t3", finishName, map[string]any{"outcome": "done", "summary": "Done."}))
		},
	}
	if st := h.run(t, Config{}, "Open Dinely"); st.End != Done || st.Waiting != "" {
		t.Fatalf("status: %+v", st)
	}
}

// A phone that stays away: the model hears so once, when the gateway no
// longer keeps the task for it.
func TestPhoneStaysAway(t *testing.T) {
	const grace = 400 * time.Millisecond
	h := newHarness(t, func(o *gateway.Options) { o.ReconnectGrace = grace })
	var off time.Time
	h.api.turns = []func(string, *http.Request) any{
		func(string, *http.Request) any {
			off = time.Now()
			h.drop(t)
			return message("tool_use", 100, use("t1", "phone_observe", nil))
		},
		func(last string, _ *http.Request) any {
			if !strings.HasPrefix(last, "error: device_offline\n") || !strings.Contains(last, "did not come back") {
				t.Errorf("the call on the phone that dropped: %q", last)
			}
			if d := time.Since(off); d < grace {
				t.Errorf("Pinky waited %v of %v", d, grace)
			}
			return message("tool_use", 100, use("t2", finishName, map[string]any{"outcome": "failed", "summary": "The phone went offline."}))
		},
	}
	if st := h.run(t, Config{}, "Open Dinely"); st.End != Failed || st.Summary != "The phone went offline." {
		t.Fatalf("status: %+v", st)
	}
}

// Stop ends the wait at once.
func TestStopWhileThePhoneIsAway(t *testing.T) {
	h := newHarness(t)
	h.api.turns = []func(string, *http.Request) any{
		func(string, *http.Request) any {
			h.drop(t)
			time.AfterFunc(100*time.Millisecond, func() { h.g.Stop("pixel"); h.r.Stop("pixel") })
			return message("tool_use", 100, use("t1", "phone_observe", nil))
		},
	}
	start := time.Now()
	if st := h.run(t, Config{}, "Open Dinely"); st.End != Stopped || time.Since(start) > 5*time.Second {
		t.Fatalf("after %v: %+v", time.Since(start), st)
	}
}
