package android

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// swipePhone is a phone on its lock screen Swipe. `wm dismiss-keyguard`
// opens it, but Android takes most of a second for it: the lock shows until
// the phone has been asked about it looks times.
type swipePhone struct {
	mu        sync.Mutex
	looks     int
	dismissed bool
	dumps     int
}

func (p *swipePhone) device(t *testing.T) *Device {
	f := startFakeADB(t)
	f.props = map[string]string{"pixel": pixelProps}
	f.run = func(_, service string) (string, bool) {
		p.mu.Lock()
		defer p.mu.Unlock()
		switch cmd := strings.TrimPrefix(service, "shell:"); {
		case strings.HasPrefix(service, "exec:uiautomator dump"):
			// The read takes longer than the lock screen needs to go.
			p.dumps++
			p.looks = 0
			return `<hierarchy rotation="0"><node package="com.android.systemui" text="16:30" enabled="true" bounds="[0,0][1080,2400]" /></hierarchy>`, true
		case cmd == "wm dismiss-keyguard":
			p.dismissed = true
			return "", true
		case cmd == keyguardCmd:
			if !p.dismissed || p.looks > 0 {
				if p.dismissed {
					p.looks--
				}
				return "      showing=true\n      secure=false\n", true
			}
			return "      showing=false\n      secure=false\n", true
		}
		return "", true
	}
	d := &Device{client: f.config().Client, cfg: Config{Logf: t.Logf}}
	d.info.ID = "pixel"
	// No companion: the screen is read with uiautomator.
	d.comp.retryAt = time.Now().Add(time.Hour)
	return d
}

// A lock that asks for nothing goes away by itself once dismissed: Pinky
// waits for that and does not read the screen, which takes seconds.
func TestDismissOpenLock(t *testing.T) {
	p := &swipePhone{looks: 3}
	d := p.device(t)
	ctx := context.Background()
	if locked, open, err := d.LockState(ctx); err != nil || !locked || !open {
		t.Fatalf("locked %v, open %v, %v", locked, open, err)
	}
	gone, err := d.dismissOpenLock(ctx)
	if err != nil || !gone {
		t.Fatalf("gone %v, %v", gone, err)
	}
	if p.dumps != 0 {
		t.Errorf("read the screen %d times", p.dumps)
	}
}

// A lock screen that goes away while Pinky reads the screen for a PIN pad
// is gone: a swipe up for the pad would land in the app in front.
func TestWaitBouncerSeesTheLockGo(t *testing.T) {
	p := &swipePhone{looks: 100, dismissed: true}
	d := p.device(t)
	b, err := d.waitBouncer(context.Background(), 0)
	if err != nil || b.kind != bouncerGone {
		t.Fatalf("bouncer %v, %v; want gone", b.kind, err)
	}
	if p.dumps != 1 {
		t.Errorf("read the screen %d times", p.dumps)
	}
}

// LockState can identify Swipe without trying to open the phone. Only a
// missing secure= warrants a second query, and visibility alone never does.
func TestLockStateCredentialFallback(t *testing.T) {
	const none = "10\n  User State:\n    User 0\n      CredentialType: PIN\n    User 10\n      CredentialType: NONE\n10\n"
	for name, tc := range map[string]struct {
		policy, credentials string
		open                bool
	}{
		"current user":   {"showing=true\n", none, true},
		"while unlocked": {"showing=false\n", none, true},
		"Android 13":     {"showing=true\n", "0\nUser 0\nCredentialType: None\n0\n", true},
		"Android 13 PIN": {"showing=true\n", "0\nUser 0\nCredentialType: Pin\n0\n", false},
		"other user":     {"showing=true\n", "0\nUser 0\nCredentialType: PIN\nUser 10\nCredentialType: NONE\n0\n", false},
		"PIN":            {"showing=true\n", "0\nUser 0\nCredentialType: PIN\n0\n", false},
		"pattern":        {"showing=true\n", "0\nUser 0\nCredentialType: PATTERN\n0\n", false},
		"password":       {"showing=true\n", "0\nUser 0\nCredentialType: PASSWORD\n0\n", false},
		"missing type":   {"showing=true\n", "0\nUser 0\nUser 10\nCredentialType: NONE\n0\n", false},
		"unknown type":   {"showing=true\n", "0\nUser 0\nCredentialType: NONE_UNKNOWN\n0\n", false},
		"conflict":       {"showing=true\n", "0\nUser 0\nCredentialType: NONE\nCredentialType: PIN\n0\n", false},
		"missing user":   {"showing=true\n", "User 0\nCredentialType: NONE\n0\n", false},
		"user changed":   {"showing=true\n", "0\nUser 0\nCredentialType: NONE\n10\n", false},
		"unsupported":    {"showing=true\n", "", false},
		"secure":         {"showing=true\nsecure=true\n", none, false},
		"swipe":          {"showing=true\nsecure=false\n", "", true},
		"disagreement":   {"showing=true\nsecure=true\nsecure=false\n", none, false},
		"invalid secure": {"showing=true\nsecure=unknown\n", none, false},
	} {
		t.Run(name, func(t *testing.T) {
			f := startFakeADB(t)
			f.props = map[string]string{"pixel": pixelProps}
			var queries atomic.Int32
			f.run = func(_, service string) (string, bool) {
				switch service {
				case "shell:" + keyguardCmd:
					return tc.policy, true
				case "shell:" + credentialCmd:
					queries.Add(1)
					return tc.credentials, tc.credentials != ""
				}
				t.Errorf("unexpected command %q", service)
				return "", false
			}
			d := &Device{client: f.config().Client, cfg: Config{Logf: t.Logf}}
			d.info.ID = "pixel"
			wantLocked := strings.Contains(tc.policy, "showing=true")
			if locked, err := d.Locked(t.Context()); err != nil || locked != wantLocked || queries.Load() != 0 {
				t.Fatalf("Locked: %v, %v, credential queries %d", locked, err, queries.Load())
			}
			locked, open, err := d.LockState(t.Context())
			if err != nil || locked != wantLocked || open != tc.open {
				t.Fatalf("LockState: %v, %v, %v, want %v, %v, nil", locked, open, err, wantLocked, tc.open)
			}
			var want int32
			if !strings.Contains(tc.policy, "secure=") {
				want = 1
			}
			if n := queries.Load(); n != want {
				t.Errorf("credential queries: got %d, want %d", n, want)
			}
		})
	}
}
