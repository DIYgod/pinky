package ui

import (
	"context"
	"errors"

	mg "github.com/egoist/mygo/ui"

	"github.com/DIYgod/pinky/cmd/pinky/locales"
	"github.com/DIYgod/pinky/internal/pilot"
	"github.com/DIYgod/pinky/internal/traceengine"
)

// traceState is Connect Trace, in Settings › Agents › Ask Pinky: Trace
// Engine asked for a key, until the person approves it there or cancels.
type traceState struct {
	seq    int
	cancel context.CancelFunc // of the request under way; nil when none
	code   string             // what Trace Engine shows too; "" until it answered
	err    string             // why the last request failed
	// open is set while Trace Engine is to be opened: the row does it,
	// since only a view opens links, and says what came of it.
	open chan<- error
}

// connectTrace asks Trace Engine for a key and, once the person approved,
// saves it as one typed, with the address Trace Engine gave.
func (a *app) connectTrace(svc pilot.Service) {
	a.stopTrace()
	st := &a.ask.trace
	st.err = ""
	seq := st.seq
	ctx, cancel := context.WithCancel(a.ctx)
	st.cancel = cancel
	// then runs fn on the main thread, unless the person cancelled or left.
	then := func(fn func()) {
		a.post(func() {
			if st.seq == seq && a.traceShows() {
				fn()
			}
		})
	}
	go func() {
		defer cancel()
		req, err := traceengine.Begin(ctx, func(ctx context.Context) error {
			opened := make(chan error, 1)
			then(func() { st.open = opened })
			select {
			case err := <-opened:
				return err
			case <-ctx.Done():
				return ctx.Err()
			}
		})
		var conn traceengine.Connection
		if err == nil {
			then(func() { st.code = req.Code })
			conn, err = req.Wait(ctx)
		}
		then(func() {
			a.stopTrace()
			if err != nil {
				st.err = traceError(err)
				return
			}
			url := conn.BaseURL
			if url == svc.BaseURL {
				url = "" // the service's own: follow it
			}
			a.settings.setPilotURL(svc.ID, url)
			a.changed()
			a.saveKey(pilot.KeyName(svc.ID, svc.API), conn.Key)
		})
	}()
}

// stopTrace ends a request the person cancelled or walked away from:
// nothing that comes of it is saved.
func (a *app) stopTrace() {
	st := &a.ask.trace
	if st.cancel != nil {
		st.cancel()
	}
	st.seq++
	st.cancel, st.open, st.code = nil, nil, ""
}

// traceShows reports whether the row with Connect Trace is on screen.
func (a *app) traceShows() bool {
	svc, _ := pilot.ServiceByID(a.settings.PilotConfig().Service)
	return a.page == pageSettings && a.set.sec == secAgents && svc.Connect
}

// traceError says why Trace Engine gave no key, in the language shown.
func traceError(err error) string {
	switch {
	case errors.Is(err, traceengine.ErrNotRunning):
		return locales.SettingsAskTraceErrNotRunning()
	case errors.Is(err, traceengine.ErrDenied):
		return locales.SettingsAskTraceErrDenied()
	case errors.Is(err, traceengine.ErrExpired):
		return locales.SettingsAskTraceErrExpired()
	}
	return locales.SettingsAskTraceErr()
}

// askTraceRow is the API key's row for Trace Engine, which gives the key
// itself: Connect Trace, then the code to compare, then the key saved.
func (a *app) askTraceRow(c *mg.Context, name string) {
	p := pal(c)
	st := &a.ask
	tr := &st.trace
	if tr.open != nil {
		opened := tr.open
		tr.open = nil
		openURL(c, traceengine.OpenURL, func(err error) { opened <- err })
	}
	has, known := a.askKey(name)
	desc := locales.SettingsAskTraceDesc(keyKeep())
	if tr.code != "" {
		desc = locales.SettingsAskTraceCodeDesc()
	}
	settingRow(c, locales.SettingsAskKey(), desc, false, func() {
		if !known {
			return
		}
		mg.Row(c).Gap(sp2).AlignItems(mg.Center).Shrink(0).Children(func() {
			if tr.cancel != nil {
				if tr.code != "" {
					mg.Text(c, tr.code).FontSize(fsTitle3).FontWeight(fwSemibold).Selectable().
						Label(locales.SettingsAskTraceCode(tr.code)).Role(mg.RoleStatus).Margin(0, sp1, 0, 0)
				} else {
					spinner(c)
					mg.Text(c, locales.SettingsAskTraceAsking()).FontSize(fsSmall).TextColor(p.ink2).Role(mg.RoleStatus)
				}
				if button(c, locales.SettingsCancel(), btnOpt{small: true}).Clicked() {
					a.stopTrace()
				}
				return
			}
			kind := btnPrimary
			if has {
				kind = btnDefault
				keySaved(c)
			}
			if button(c, locales.SettingsAskTraceConnect(), btnOpt{small: true, kind: kind}).Disabled(st.busy).Clicked() {
				st.verr = ""
				svc, _ := pilot.ServiceByID(name)
				a.connectTrace(svc)
			}
			if has {
				a.keyRemove(c, name)
			}
		})
	})
	if msg := nonEmpty(tr.err, st.verr); msg != "" && st.editing == "" {
		mg.Text(c, msg).FontSize(fsSmall).TextColor(p.red).Role(mg.RoleStatus).Margin(0, sp4, sp2, sp4)
	}
}
