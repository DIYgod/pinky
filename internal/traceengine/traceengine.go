// Package traceengine asks Trace Engine, an app that runs AI models on the
// person's own computers, for an API key. The person approves a code in
// Trace Engine's window, and Pinky gets the address of its
// OpenAI-compatible API and a key of its own: the OAuth device flow
// (RFC 8628), on this computer alone.
//
// The flow is Trace Engine's own:
// https://github.com/YourTraceApps/trace-engine/tree/main/kit
package traceengine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// OpenURL opens Trace Engine, to ask it for a key.
const OpenURL = "traceengine://connect"

const (
	appName     = "Pinky"
	deviceGrant = "urn:ietf:params:oauth:grant-type:device_code"
	// requestWait bounds a request: Trace Engine holds each one for the
	// key for up to 10 seconds while the person decides.
	requestWait = 30 * time.Second
	maxBody     = 64 << 10
)

// How long Trace Engine gets to start once opened, and how often Pinky
// looks whether it did; tests shorten both.
var (
	startWait  = 20 * time.Second
	startEvery = 500 * time.Millisecond
)

// What may go wrong, for Settings to say in the person's language.
var (
	ErrNotRunning = errors.New("Trace Engine is not running")
	ErrDenied     = errors.New("the request was denied in Trace Engine")
	ErrExpired    = errors.New("the request was not approved in time")
)

// Connection is what Trace Engine gives once the person approved: the
// address of its API, on this computer, and Pinky's key.
type Connection struct {
	BaseURL string
	Key     string
}

// Request is a request the person has not answered yet.
type Request struct {
	// Code is what Trace Engine shows too, for the person to compare.
	Code string

	port     int
	device   string
	expires  time.Time
	interval time.Duration
}

// client goes straight to this computer, through no proxy, and follows no
// redirect, so that nothing here leaves it.
var client = &http.Client{
	Transport:     &http.Transport{},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// Begin asks Trace Engine for a key. When it is not running, open is called
// to open OpenURL, and Begin waits for it to start.
func Begin(ctx context.Context, open func(context.Context) error) (*Request, error) {
	port, err := findPort(ctx, open)
	if err != nil {
		return nil, err
	}
	var d struct {
		DeviceCode string  `json:"device_code"`
		UserCode   string  `json:"user_code"`
		ExpiresIn  float64 `json:"expires_in"`
		Interval   float64 `json:"interval"`
	}
	status, err := post(ctx, port, "/oauth/device_authorization", map[string]string{"client_name": appName}, &d)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK || d.DeviceCode == "" || d.UserCode == "" || len(d.UserCode) > 64 || d.ExpiresIn <= 0 {
		return nil, fmt.Errorf("Trace Engine did not take the request (HTTP %d)", status)
	}
	return &Request{
		Code: d.UserCode, port: port, device: d.DeviceCode,
		expires:  time.Now().Add(seconds(d.ExpiresIn)),
		interval: max(seconds(d.Interval), time.Second),
	}, nil
}

// Wait waits for the person to approve the request.
func (r *Request) Wait(ctx context.Context) (Connection, error) {
	every := r.interval
	for time.Now().Before(r.expires) {
		var a struct {
			Error   string `json:"error"`
			Token   string `json:"access_token"`
			BaseURL string `json:"base_url"`
		}
		status, err := post(ctx, r.port, "/oauth/token", map[string]string{"grant_type": deviceGrant, "device_code": r.device}, &a)
		if err != nil {
			return Connection{}, err
		}
		if status == http.StatusOK {
			if !validKey(a.Token) || !local(a.BaseURL) {
				return Connection{}, errors.New("Trace Engine sent an answer Pinky can't use")
			}
			return Connection{BaseURL: strings.TrimRight(a.BaseURL, "/"), Key: a.Token}, nil
		}
		switch a.Error {
		case "authorization_pending":
		case "slow_down":
			every += time.Second
		case "access_denied":
			return Connection{}, ErrDenied
		case "expired_token":
			return Connection{}, ErrExpired
		default:
			return Connection{}, fmt.Errorf("Trace Engine refused the request (HTTP %d)", status)
		}
		if err := sleep(ctx, every); err != nil {
			return Connection{}, err
		}
	}
	return Connection{}, ErrExpired
}

// findPort is the port of Trace Engine, opened first when it is not
// running.
func findPort(ctx context.Context, open func(context.Context) error) (int, error) {
	if port, ok := readPort(); ok {
		return port, nil
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if err := open(ctx); err != nil {
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		return 0, ErrNotRunning // nothing opens it: it is not installed
	}
	for end := time.Now().Add(startWait); time.Now().Before(end); {
		if err := sleep(ctx, startEvery); err != nil {
			return 0, err
		}
		if port, ok := readPort(); ok {
			return port, nil
		}
	}
	return 0, ErrNotRunning
}

// readPort is the port Trace Engine writes down while it runs.
func readPort() (int, bool) {
	dir, err := stateDir()
	if err != nil {
		return 0, false
	}
	data, err := os.ReadFile(filepath.Join(dir, "gateway.json"))
	if err != nil {
		return 0, false
	}
	var g struct {
		Port int `json:"port"`
	}
	if json.Unmarshal(data, &g) != nil || g.Port < 1 || g.Port > 65535 {
		return 0, false
	}
	return g.Port, true
}

// stateDir is Trace Engine's own folder: in Application Support on macOS,
// %APPDATA% on Windows and $XDG_CONFIG_HOME or ~/.config on Linux.
func stateDir() (string, error) {
	if runtime.GOOS == "windows" {
		if dir := os.Getenv("APPDATA"); dir != "" {
			return filepath.Join(dir, "TraceEngine"), nil
		}
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "TraceEngine"), nil
}

// post sends one request to Trace Engine and reads its answer into out. An
// answer that is not JSON leaves out empty, for the caller to refuse.
func post(ctx context.Context, port int, path string, body map[string]string, out any) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, requestWait)
	defer cancel()
	data, err := json.Marshal(body)
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("http://127.0.0.1:%d%s", port, path), bytes.NewReader(data))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	answer, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return 0, err
	}
	_ = json.Unmarshal(answer, out)
	return resp.StatusCode, nil
}

// local reports whether an address is on this computer, the only place a
// key for Trace Engine may go.
func local(addr string) bool {
	u, err := url.Parse(addr)
	return err == nil && u.Scheme == "http" && u.Hostname() == "127.0.0.1" && u.User == nil && u.RawQuery == "" && u.Fragment == ""
}

// validKey reports whether a key can go in a header.
func validKey(key string) bool {
	return key != "" && len(key) <= 512 && !strings.ContainsFunc(key, func(r rune) bool { return r <= ' ' || r > '~' })
}

func seconds(s float64) time.Duration { return time.Duration(s * float64(time.Second)) }

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
