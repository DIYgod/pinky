package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/dop251/goja"

	"github.com/DIYgod/pinky/internal/approval"
	"github.com/DIYgod/pinky/internal/screen"
)

const (
	maxScriptSleep       = 10 * time.Second
	maxScriptLogs        = 50
	maxScriptLogLineLen  = 500
	maxScriptResultBytes = 16 << 10
	scriptCallStackLimit = 256
)

type scriptAbort string

const (
	abortNone       scriptAbort = ""
	abortGateway    scriptAbort = "gateway"
	abortTakeOver   scriptAbort = "takeover"
	abortStopped    scriptAbort = "stopped"
	abortTimeout    scriptAbort = "timeout"
	abortCancelled  scriptAbort = "cancelled"
	abortMaxActions scriptAbort = "max_actions"
)

// RunScript implements phone_run_script: runs a short, bounded JavaScript
// program against the active phone session in one call. Every observation and
// action routes through the gateway's own pipeline (observeLease, act,
// waitForLease) under the caller's session, lease and call budget, so policy
// rules, read-only mode, task app allow-lists, approvals, activity history,
// Stop and human takeover work identically to individual tool calls.
func (s *Session) RunScript(ctx context.Context, req RunScriptRequest) *Result {
	if res := req.check(); res != nil {
		return res
	}
	l, res := s.acquireRead(req.Device)
	if res != nil {
		return res
	}
	defer s.done(l)

	g := s.g
	baseCtx, baseCancel := g.callCtx(ctx, l)
	defer baseCancel()

	if res := g.gate(l, "", false); res != nil {
		return g.finish(l, res)
	}
	if res := g.checkPersonTakeOver(l); res != nil {
		return g.finish(l, res)
	}

	prog, err := compileScript(req.Script)
	if err != nil {
		return g.finish(l, errResult(ErrInvalidArgument, "Script syntax error: %v", err))
	}

	start := time.Now()
	timeout := time.Duration(req.TimeoutMS) * time.Millisecond
	deadline := start.Add(timeout)
	if dl, ok := budgetDeadline(baseCtx); ok && dl.Before(deadline) {
		deadline = dl
	}
	runCtx, runCancel := context.WithDeadline(baseCtx, deadline)
	defer runCancel()
	runCtx = context.WithValue(runCtx, budgetKey{}, deadline)

	g.mu.Lock()
	initialScreen := l.baseline
	g.mu.Unlock()

	vm := goja.New()
	vm.SetMaxCallStackSize(scriptCallStackLimit)
	vm.SetFieldNameMapper(goja.TagFieldNameMapper("json", true))
	var jsonStringify goja.Callable
	if jv := vm.Get("JSON"); jv != nil {
		if jo := jv.ToObject(vm); jo != nil {
			jsonStringify, _ = goja.AssertFunction(jo.Get("stringify"))
		}
	}

	r := &scriptRunner{
		g:             g,
		l:             l,
		req:           req,
		ctx:           runCtx,
		deadline:      deadline,
		vm:            vm,
		jsonStringify: jsonStringify,
		maxActions:    req.MaxActions,
		lastScreen:    initialScreen,
		takeOverCh:    make(chan struct{}),
	}
	r.bindGlobals()

	done := make(chan struct{})
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		for {
			g.mu.Lock()
			person := l.dev.person
			wake := l.dev.wake
			g.mu.Unlock()
			if person {
				r.signalTakeOver()
				r.interrupt(abortTakeOver)
				return
			}
			select {
			case <-done:
				return
			case <-runCtx.Done():
				switch {
				case l.ctx.Err() != nil:
					r.interrupt(abortStopped)
				case errors.Is(runCtx.Err(), context.DeadlineExceeded):
					r.interrupt(abortTimeout)
				default:
					r.interrupt(abortCancelled)
				}
				return
			case <-wake:
			}
		}
	}()

	val, runErr := vm.RunProgram(prog)
	var resultJSON string
	var resultOK bool
	var resultErr error
	if runErr == nil && !r.aborted() && val != nil && !goja.IsUndefined(val) {
		resultJSON, resultOK, resultErr = r.stringifyValue(val)
	}
	close(done)
	<-watchDone

	return r.buildResult(start, resultJSON, resultOK, resultErr, runErr)
}

func (req *RunScriptRequest) check() *Result {
	if strings.TrimSpace(req.Script) == "" {
		return errResult(ErrInvalidArgument, "script is required.")
	}
	if len(req.Script) > MaxScriptLen {
		return errResult(ErrInvalidArgument, "script is %d bytes; the limit is %d.", len(req.Script), MaxScriptLen)
	}
	if req.TimeoutMS == 0 {
		req.TimeoutMS = int(DefaultScriptTimeout / time.Millisecond)
	}
	minMS := int(MinScriptTimeout / time.Millisecond)
	maxMS := int(MaxScriptTimeout / time.Millisecond)
	if req.TimeoutMS < minMS || req.TimeoutMS > maxMS {
		return errResult(ErrInvalidArgument, "timeout_ms must be between %d and %d.", minMS, maxMS)
	}
	if req.MaxActions == 0 {
		req.MaxActions = DefaultScriptActions
	}
	if req.MaxActions < 1 || req.MaxActions > MaxScriptActions {
		return errResult(ErrInvalidArgument, "max_actions must be between 1 and %d.", MaxScriptActions)
	}
	return nil
}

// checkPersonTakeOver returns StatusTookOver (first time) or StatusPaused when
// the person is currently in control of the device.
func (g *Gateway) checkPersonTakeOver(l *lease) *Result {
	g.mu.Lock()
	if !l.dev.person {
		g.mu.Unlock()
		return nil
	}
	first := !l.tookOverSeen
	l.tookOverSeen = true
	g.mu.Unlock()
	if first {
		return g.withCurrentScreen(l, statusResult(StatusTookOver,
			"The person took over the phone. Nothing was done. Call phone_handoff to wait for control and their note."))
	}
	return g.withCurrentScreen(l, statusResult(StatusPaused,
		"The person is in control and the agent is paused. Call phone_handoff to wait for control."))
}

// compileScript compiles JS either as a top-level program (so final
// expressions produce a return value) or, when top-level return statements are
// used, wrapped in an IIFE so both styles work seamlessly.
func compileScript(src string) (*goja.Program, error) {
	prog, err := goja.Compile("script.js", src, false)
	if err == nil {
		return prog, nil
	}
	wrapped, werr := goja.Compile("script.js", "(function() {"+src+"\n})()", false)
	if werr == nil {
		return wrapped, nil
	}
	return nil, err
}

type scriptRunner struct {
	g        *Gateway
	l        *lease
	req      RunScriptRequest
	ctx           context.Context
	deadline      time.Time
	vm            *goja.Runtime
	jsonStringify goja.Callable

	maxActions  int
	actionsUsed int
	observes    int
	observeDur  time.Duration
	actionDur   time.Duration
	lastScreen  *screen.Screen
	canReuse    bool
	logs        []string

	mu           sync.Mutex
	abort        scriptAbort
	stoppedRes   *Result
	takeOverCh   chan struct{}
	takeOverOnce sync.Once
}

func (r *scriptRunner) signalTakeOver() {
	r.takeOverOnce.Do(func() {
		close(r.takeOverCh)
	})
}

func (r *scriptRunner) interrupt(reason scriptAbort) {
	r.mu.Lock()
	if r.abort == abortNone {
		r.abort = reason
	}
	r.mu.Unlock()
	r.vm.Interrupt(reason)
}

func (r *scriptRunner) abortGateway(res *Result) {
	r.mu.Lock()
	if r.stoppedRes == nil {
		r.stoppedRes = res
	}
	if r.abort == abortNone {
		r.abort = abortGateway
	}
	r.mu.Unlock()
	r.vm.Interrupt(abortGateway)
}

func (r *scriptRunner) aborted() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.abort != abortNone
}

func (r *scriptRunner) checkInterrupted() bool {
	if r.aborted() {
		return true
	}
	r.g.mu.Lock()
	person := r.l.dev.person
	r.g.mu.Unlock()
	if person {
		r.signalTakeOver()
		r.interrupt(abortTakeOver)
		return true
	}
	if r.ctx.Err() != nil {
		switch {
		case r.l.ctx.Err() != nil:
			r.interrupt(abortStopped)
		case errors.Is(r.ctx.Err(), context.DeadlineExceeded):
			r.interrupt(abortTimeout)
		default:
			r.interrupt(abortCancelled)
		}
		return true
	}
	return false
}

func (r *scriptRunner) bindGlobals() {
	_ = r.vm.Set("observe", r.jsObserve)
	_ = r.vm.Set("screen", r.jsScreen)
	_ = r.vm.Set("find", r.jsFind)
	_ = r.vm.Set("findAll", r.jsFindAll)
	_ = r.vm.Set("tap", r.jsTap)
	_ = r.vm.Set("swipe", r.jsSwipe)
	_ = r.vm.Set("type", r.jsType)
	_ = r.vm.Set("key", r.jsKey)
	_ = r.vm.Set("launch", r.jsLaunch)
	_ = r.vm.Set("waitFor", r.jsWaitFor)
	_ = r.vm.Set("sleep", r.jsSleep)
	_ = r.vm.Set("log", r.jsLog)
	_ = r.vm.Set("console", map[string]any{"log": r.jsLog})
}

func (r *scriptRunner) jsObserve(call goja.FunctionCall) goja.Value {
	if r.checkInterrupted() {
		return goja.Undefined()
	}
	req := ObserveRequest{Call: Call{Device: r.l.dev.id, Progress: r.req.Progress}}
	if opts := optMap(r.vm, call.Argument(0), "observe"); opts != nil {
		if v, ok := optInt(r.vm, opts, "wait_ms"); ok {
			if v < 0 || time.Duration(v)*time.Millisecond > MaxObserveWait {
				r.throwType("observe: wait_ms must be between 0 and 30000")
			}
			req.WaitMS = v
		}
		if v, ok := optBool(r.vm, opts, "ocr"); ok {
			req.OCR = v
		}
	}
	s := r.observe(req)
	if s == nil {
		return goja.Undefined()
	}
	return r.vm.ToValue(toJSScreen(s))
}

func (r *scriptRunner) observe(req ObserveRequest) *screen.Screen {
	if r.checkInterrupted() {
		return nil
	}
	t0 := time.Now()
	res := r.g.observeLease(r.ctx, r.l, req, "")
	r.observeDur += time.Since(t0)
	r.observes++
	if res.Screen != nil {
		r.lastScreen = res.Screen
	}
	if res.IsError() || res.Status != StatusSettled {
		r.abortGateway(res)
		return nil
	}
	return res.Screen
}

func (r *scriptRunner) ensureScreen() *screen.Screen {
	if r.lastScreen != nil {
		return r.lastScreen
	}
	return r.observe(ObserveRequest{Call: Call{Device: r.l.dev.id, Progress: r.req.Progress}})
}

func (r *scriptRunner) jsScreen(call goja.FunctionCall) goja.Value {
	if r.checkInterrupted() {
		return goja.Undefined()
	}
	s := r.ensureScreen()
	if s == nil {
		return goja.Undefined()
	}
	return r.vm.ToValue(toJSScreen(s))
}

func (r *scriptRunner) jsFind(call goja.FunctionCall) goja.Value {
	if r.checkInterrupted() {
		return goja.Undefined()
	}
	q := r.parseQuery(call.Argument(0), "find")
	s := r.ensureScreen()
	if s == nil {
		return goja.Undefined()
	}
	for _, e := range s.Elements {
		if q.matches(e) {
			return r.vm.ToValue(toJSElement(e))
		}
	}
	return goja.Null()
}

func (r *scriptRunner) jsFindAll(call goja.FunctionCall) goja.Value {
	if r.checkInterrupted() {
		return goja.Undefined()
	}
	q := r.parseQuery(call.Argument(0), "findAll")
	s := r.ensureScreen()
	if s == nil {
		return goja.Undefined()
	}
	out := make([]map[string]any, 0)
	for _, e := range s.Elements {
		if q.matches(e) {
			out = append(out, toJSElement(e))
		}
	}
	return r.vm.ToValue(out)
}

func (r *scriptRunner) jsTap(call goja.FunctionCall) goja.Value {
	if r.checkInterrupted() {
		return goja.Undefined()
	}
	if len(call.Arguments) == 0 || isNilVal(call.Argument(0)) {
		r.throwType("tap requires a ref, element, (x, y), or options object")
	}
	a := Action{Tool: "tap"}
	var opts map[string]any

	arg0 := call.Argument(0)
	arg1 := call.Argument(1)
	switch {
	case isNumber(arg0) && isNumber(arg1):
		x := mustInt(r.vm, arg0, "tap: x")
		y := mustInt(r.vm, arg1, "tap: y")
		a.Point = &screen.Point{X: x, Y: y}
		opts = optMap(r.vm, call.Argument(2), "tap")
	case isNumber(arg0):
		a.Ref = mustInt(r.vm, arg0, "tap: ref")
		opts = optMap(r.vm, arg1, "tap")
	case isObject(arg0):
		m := optMap(r.vm, arg0, "tap")
		if _, isElem := m["source"]; isElem {
			// Element returned by find()/observe(): use ref when present, else x,y (OCR).
			if ref, ok := optInt(r.vm, m, "ref"); ok && ref > 0 {
				a.Ref = ref
			} else if x, okX := optInt(r.vm, m, "x"); okX {
				if y, okY := optInt(r.vm, m, "y"); okY {
					a.Point = &screen.Point{X: x, Y: y}
				}
			}
			opts = optMap(r.vm, arg1, "tap")
		} else {
			if ref, ok := optInt(r.vm, m, "ref"); ok {
				a.Ref = ref
			}
			x, okX := optInt(r.vm, m, "x")
			y, okY := optInt(r.vm, m, "y")
			if okX != okY {
				r.throwType("tap: pass both x and y")
			}
			if okX && okY {
				a.Point = &screen.Point{X: x, Y: y}
			}
			opts = m
		}
	default:
		r.throwType("tap requires a ref, element, (x, y), or options object")
	}

	c := r.baseCall(opts)
	if opts != nil {
		if v, ok := optBool(r.vm, opts, "long_press"); ok {
			a.LongPress = v
		}
		a.Settle = r.parseSettle(opts, "tap")
	}
	return r.runAction(c, a)
}

func (r *scriptRunner) jsSwipe(call goja.FunctionCall) goja.Value {
	if r.checkInterrupted() {
		return goja.Undefined()
	}
	if len(call.Arguments) == 0 || isNilVal(call.Argument(0)) {
		r.throwType("swipe requires a direction or options object")
	}
	a := Action{Tool: "swipe"}
	var opts map[string]any
	arg0 := call.Argument(0)
	if isString(arg0) {
		a.Direction = strings.ToLower(strings.TrimSpace(arg0.String()))
		opts = optMap(r.vm, call.Argument(1), "swipe")
	} else if isObject(arg0) {
		opts = optMap(r.vm, arg0, "swipe")
		if dir, ok := optString(r.vm, opts, "direction"); ok {
			a.Direction = strings.ToLower(strings.TrimSpace(dir))
		}
	} else {
		r.throwType("swipe requires a direction or options object")
	}

	c := r.baseCall(opts)
	if opts != nil {
		if v, ok := optInt(r.vm, opts, "ref"); ok {
			a.Ref = v
		}
		if pt := r.parsePoint(opts, "from", "swipe"); pt != nil {
			a.From = pt
		}
		if pt := r.parsePoint(opts, "to", "swipe"); pt != nil {
			a.To = pt
		}
		if v, ok := optInt(r.vm, opts, "duration_ms"); ok {
			a.DurationMS = v
		}
		a.Settle = r.parseSettle(opts, "swipe")
	}
	return r.runAction(c, a)
}

func (r *scriptRunner) jsType(call goja.FunctionCall) goja.Value {
	if r.checkInterrupted() {
		return goja.Undefined()
	}
	if len(call.Arguments) == 0 || isNilVal(call.Argument(0)) {
		r.throwType("type requires text or an options object")
	}
	a := Action{Tool: "type"}
	var opts map[string]any
	arg0 := call.Argument(0)
	if isString(arg0) {
		a.Text = arg0.String()
		opts = optMap(r.vm, call.Argument(1), "type")
	} else if isObject(arg0) {
		opts = optMap(r.vm, arg0, "type")
		if v, ok := optString(r.vm, opts, "text"); ok {
			a.Text = v
		}
	} else {
		r.throwType("type requires text or an options object")
	}

	c := r.baseCall(opts)
	if opts != nil {
		if v, ok := optInt(r.vm, opts, "ref"); ok {
			a.Ref = v
		}
		if v, ok := optBool(r.vm, opts, "append"); ok {
			a.Append = v
		}
		if v, ok := optBool(r.vm, opts, "submit"); ok {
			a.Submit = v
		}
		a.Settle = r.parseSettle(opts, "type")
	}
	return r.runAction(c, a)
}

func (r *scriptRunner) jsKey(call goja.FunctionCall) goja.Value {
	if r.checkInterrupted() {
		return goja.Undefined()
	}
	if len(call.Arguments) == 0 || isNilVal(call.Argument(0)) {
		r.throwType("key requires a key name or options object")
	}
	a := Action{Tool: "key"}
	var opts map[string]any
	arg0 := call.Argument(0)
	if isString(arg0) {
		a.Key = strings.ToLower(strings.TrimSpace(arg0.String()))
		opts = optMap(r.vm, call.Argument(1), "key")
	} else if isObject(arg0) {
		opts = optMap(r.vm, arg0, "key")
		if v, ok := optString(r.vm, opts, "key"); ok {
			a.Key = strings.ToLower(strings.TrimSpace(v))
		}
	} else {
		r.throwType("key requires a key name or options object")
	}

	c := r.baseCall(opts)
	if opts != nil {
		a.Settle = r.parseSettle(opts, "key")
	}
	return r.runAction(c, a)
}

func (r *scriptRunner) jsLaunch(call goja.FunctionCall) goja.Value {
	if r.checkInterrupted() {
		return goja.Undefined()
	}
	if len(call.Arguments) == 0 || isNilVal(call.Argument(0)) {
		r.throwType("launch requires an app name or options object")
	}
	a := Action{Tool: "launch"}
	var opts map[string]any
	arg0 := call.Argument(0)
	if isString(arg0) {
		a.App = strings.TrimSpace(arg0.String())
		opts = optMap(r.vm, call.Argument(1), "launch")
	} else if isObject(arg0) {
		opts = optMap(r.vm, arg0, "launch")
		if v, ok := optString(r.vm, opts, "app"); ok {
			a.App = strings.TrimSpace(v)
		}
	} else {
		r.throwType("launch requires an app name or options object")
	}

	c := r.baseCall(opts)
	if opts != nil {
		if v, ok := optString(r.vm, opts, "language"); ok {
			a.Language = strings.TrimSpace(v)
		}
		if v, ok := optString(r.vm, opts, "region"); ok {
			a.Region = strings.TrimSpace(v)
		}
		a.Settle = r.parseSettle(opts, "launch")
	}
	return r.runAction(c, a)
}

func (r *scriptRunner) runAction(c Call, a Action) goja.Value {
	if r.checkInterrupted() {
		return goja.Undefined()
	}
	if res := a.check(); res != nil {
		r.throwType("%s", res.Message)
	}
	if r.actionsUsed >= r.maxActions {
		r.interrupt(abortMaxActions)
		return goja.Undefined()
	}
	r.g.mu.Lock()
	r.l.calls++
	r.g.mu.Unlock()

	a.seen = r.lastScreen
	c.reuse = r.canReuse
	r.actionsUsed++

	t0 := time.Now()
	res := r.g.finish(r.l, r.g.act(r.ctx, r.l, c, a))
	r.actionDur += time.Since(t0)

	if res.Screen != nil {
		r.lastScreen = res.Screen
	}
	if res.IsError() || res.Status != StatusSettled {
		r.canReuse = false
		r.abortGateway(res)
		return goja.Undefined()
	}
	r.canReuse = true
	changed := !res.unchanged && (res.Full || len(res.Diff) > 0)
	out := map[string]any{
		"status":    string(res.Status),
		"settle":    res.Settle,
		"changed":   changed,
		"unchanged": res.unchanged,
		"message":   res.Message,
	}
	if res.Screen != nil {
		out["screen"] = toJSScreen(res.Screen)
	}
	return r.vm.ToValue(out)
}

func (r *scriptRunner) jsWaitFor(call goja.FunctionCall) goja.Value {
	if r.checkInterrupted() {
		return goja.Undefined()
	}
	if len(call.Arguments) == 0 || isNilVal(call.Argument(0)) {
		r.throwType("waitFor requires text, a query object, or a predicate function")
	}
	arg0 := call.Argument(0)
	if fn, ok := goja.AssertFunction(arg0); ok {
		opts := optMap(r.vm, call.Argument(1), "waitFor")
		timeout := r.parseWaitTimeout(opts)
		return r.waitPredicate(fn, timeout)
	}

	var opts map[string]any
	if isString(arg0) {
		opts = map[string]any{"text": arg0.String()}
		if extra := optMap(r.vm, call.Argument(1), "waitFor"); extra != nil {
			for k, v := range extra {
				opts[k] = v
			}
		}
	} else if isObject(arg0) {
		opts = optMap(r.vm, arg0, "waitFor")
	} else {
		r.throwType("waitFor requires text, a query object, or a predicate function")
	}

	timeout := r.parseWaitTimeout(opts)
	if hasElementFilters(opts) {
		return r.waitElement(opts, timeout)
	}
	return r.waitText(opts, timeout)
}

func hasElementFilters(opts map[string]any) bool {
	for _, k := range []string{"label", "exact", "role", "state", "checked", "selected", "focused", "disabled", "scrollable", "editable", "source", "ref"} {
		if _, ok := opts[k]; ok {
			return true
		}
	}
	return false
}

func (r *scriptRunner) parseWaitTimeout(opts map[string]any) time.Duration {
	timeout := 10 * time.Second
	if opts != nil {
		if v, ok := optInt(r.vm, opts, "timeout_ms"); ok {
			if v < 0 || time.Duration(v)*time.Millisecond > MaxWaitFor {
				r.throwType("waitFor: timeout_ms must be between 0 and 45000")
			}
			if v > 0 {
				timeout = time.Duration(v) * time.Millisecond
			}
		}
	}
	if left := time.Until(r.deadline); left < timeout {
		timeout = max(left, 0)
	}
	return timeout
}

func (r *scriptRunner) waitText(opts map[string]any, timeout time.Duration) goja.Value {
	wreq := WaitForRequest{
		Call:      Call{Device: r.l.dev.id, Progress: r.req.Progress},
		TimeoutMS: int(timeout / time.Millisecond),
	}
	if v, ok := optString(r.vm, opts, "text"); ok {
		wreq.Text = v
	}
	if rawAny, ok := opts["any"]; ok && rawAny != nil {
		slice, ok := rawAny.([]any)
		if !ok {
			r.throwType("waitFor: any must be an array of strings")
		}
		for _, item := range slice {
			s, ok := item.(string)
			if !ok {
				r.throwType("waitFor: any entries must be strings")
			}
			wreq.Any = append(wreq.Any, s)
		}
	}
	if v, ok := optBool(r.vm, opts, "gone"); ok {
		wreq.Gone = v
	}
	if rawArea, ok := opts["area"]; ok && rawArea != nil {
		am, ok := rawArea.(map[string]any)
		if !ok {
			r.throwType("waitFor: area must be an object with x, y, width, height")
		}
		x, okX := optInt(r.vm, am, "x")
		y, okY := optInt(r.vm, am, "y")
		w, okW := optInt(r.vm, am, "width")
		h, okH := optInt(r.vm, am, "height")
		if !okX || !okY || !okW || !okH || x < 0 || y < 0 || w <= 0 || h <= 0 {
			r.throwType("waitFor: area needs x and y of 0 or more, and width and height above 0")
		}
		wreq.Area = &screen.Rect{X: x, Y: y, W: w, H: h}
	}
	texts := waitTexts(wreq)
	if len(texts) == 0 {
		r.throwType("waitFor: text or any is required")
	}
	if len(texts) > MaxWaitTexts {
		r.throwType("waitFor takes at most %d texts", MaxWaitTexts)
	}

	t0 := time.Now()
	res := r.g.waitForLease(r.ctx, r.l, wreq, texts, timeout)
	r.observeDur += time.Since(t0)
	r.observes++
	if res.Screen != nil {
		r.lastScreen = res.Screen
	}
	if res.IsError() || res.Status != StatusSettled {
		r.abortGateway(res)
		return goja.Undefined()
	}
	matched := res.Matched != nil && *res.Matched
	out := map[string]any{
		"matched": matched,
		"message": res.Message,
	}
	if res.Screen != nil {
		out["screen"] = toJSScreen(res.Screen)
	}
	return r.vm.ToValue(out)
}

func (r *scriptRunner) waitElement(opts map[string]any, timeout time.Duration) goja.Value {
	q := r.parseQueryMap(opts, "waitFor")
	gone, _ := optBool(r.vm, opts, "gone")
	deadline := time.Now().Add(timeout)
	if r.deadline.Before(deadline) {
		deadline = r.deadline
	}
	var last *screen.Screen
	for {
		cur := r.observe(ObserveRequest{Call: Call{Device: r.l.dev.id, Progress: r.req.Progress}})
		if cur == nil {
			return goja.Undefined()
		}
		last = cur
		var found *screen.Element
		for i := range cur.Elements {
			if q.matches(cur.Elements[i]) {
				e := cur.Elements[i]
				found = &e
				break
			}
		}
		if (found != nil) != gone {
			out := map[string]any{
				"matched": true,
				"screen":  toJSScreen(cur),
				"message": "Condition matched.",
			}
			if found != nil {
				out["element"] = toJSElement(*found)
			} else {
				out["element"] = nil
			}
			return r.vm.ToValue(out)
		}
		if !time.Now().Before(deadline) {
			out := map[string]any{
				"matched": false,
				"screen":  toJSScreen(last),
				"message": "Condition did not match before timeout.",
			}
			if found != nil {
				out["element"] = toJSElement(*found)
			} else {
				out["element"] = nil
			}
			return r.vm.ToValue(out)
		}
		if !r.sleepDuration(r.g.opt.PollInterval) {
			return goja.Undefined()
		}
	}
}

func (r *scriptRunner) waitPredicate(fn goja.Callable, timeout time.Duration) goja.Value {
	deadline := time.Now().Add(timeout)
	if r.deadline.Before(deadline) {
		deadline = r.deadline
	}
	var last *screen.Screen
	for {
		cur := r.observe(ObserveRequest{Call: Call{Device: r.l.dev.id, Progress: r.req.Progress}})
		if cur == nil {
			return goja.Undefined()
		}
		last = cur
		val, err := fn(goja.Undefined(), r.vm.ToValue(toJSScreen(cur)))
		if err != nil {
			panic(err)
		}
		if val != nil && val.ToBoolean() {
			return r.vm.ToValue(map[string]any{
				"matched": true,
				"value":   val.Export(),
				"screen":  toJSScreen(cur),
				"message": "Predicate matched.",
			})
		}
		if !time.Now().Before(deadline) {
			return r.vm.ToValue(map[string]any{
				"matched": false,
				"screen":  toJSScreen(last),
				"message": "Predicate did not match before timeout.",
			})
		}
		if !r.sleepDuration(r.g.opt.PollInterval) {
			return goja.Undefined()
		}
	}
}

func (r *scriptRunner) jsSleep(call goja.FunctionCall) goja.Value {
	if r.checkInterrupted() {
		return goja.Undefined()
	}
	if len(call.Arguments) == 0 || !isNumber(call.Argument(0)) {
		r.throwType("sleep requires milliseconds (0 to %d)", maxScriptSleep.Milliseconds())
	}
	ms := mustInt(r.vm, call.Argument(0), "sleep: ms")
	if ms < 0 || time.Duration(ms)*time.Millisecond > maxScriptSleep {
		r.throwType("sleep must be between 0 and %d ms", maxScriptSleep.Milliseconds())
	}
	r.canReuse = false
	r.sleepDuration(time.Duration(ms) * time.Millisecond)
	return goja.Undefined()
}

func (r *scriptRunner) sleepDuration(d time.Duration) bool {
	if d <= 0 {
		return !r.checkInterrupted()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return !r.checkInterrupted()
	case <-r.takeOverCh:
		r.interrupt(abortTakeOver)
		return false
	case <-r.ctx.Done():
		r.checkInterrupted()
		return false
	}
}

func (r *scriptRunner) jsLog(call goja.FunctionCall) goja.Value {
	if r.checkInterrupted() {
		return goja.Undefined()
	}
	if len(r.logs) >= maxScriptLogs {
		return goja.Undefined()
	}
	parts := make([]string, 0, len(call.Arguments))
	for _, arg := range call.Arguments {
		parts = append(parts, r.formatLogArg(arg))
	}
	line := strings.Join(parts, " ")
	if len(line) > maxScriptLogLineLen {
		line = line[:maxScriptLogLineLen] + "…"
	}
	r.logs = append(r.logs, line)
	return goja.Undefined()
}

func (r *scriptRunner) stringifyValue(v goja.Value) (string, bool, error) {
	if v == nil || goja.IsUndefined(v) {
		return "", false, nil
	}
	if r.jsonStringify != nil {
		res, err := r.jsonStringify(goja.Undefined(), v)
		if err != nil {
			return "", false, err
		}
		if res == nil || goja.IsUndefined(res) {
			return "", false, nil
		}
		return res.String(), true, nil
	}
	b, err := json.Marshal(v.Export())
	if err != nil {
		return "", false, err
	}
	return string(b), true, nil
}

func (r *scriptRunner) formatLogArg(v goja.Value) string {
	if v == nil || goja.IsUndefined(v) {
		return "undefined"
	}
	if goja.IsNull(v) {
		return "null"
	}
	if isString(v) {
		return v.String()
	}
	if s, ok, err := r.stringifyValue(v); err == nil && ok {
		return s
	}
	return v.String()
}

func (r *scriptRunner) baseCall(opts map[string]any) Call {
	c := Call{Device: r.l.dev.id, Intent: r.req.Intent, Progress: r.req.Progress}
	if opts != nil {
		if v, ok := optString(r.vm, opts, "intent"); ok && strings.TrimSpace(v) != "" {
			c.Intent = strings.TrimSpace(v)
		}
		if v, ok := optString(r.vm, opts, "approval_id"); ok && strings.TrimSpace(v) != "" {
			c.ApprovalID = strings.TrimSpace(v)
		}
	}
	return c
}

func (r *scriptRunner) parseSettle(opts map[string]any, fn string) *time.Duration {
	v, ok := optInt(r.vm, opts, "settle_ms")
	if !ok {
		return nil
	}
	d := time.Duration(v) * time.Millisecond
	if d < 0 || d > MaxSettle {
		r.throwType("%s: settle_ms must be between 0 and %d", fn, MaxSettle.Milliseconds())
	}
	return &d
}

func (r *scriptRunner) parsePoint(opts map[string]any, key, fn string) *screen.Point {
	raw, ok := opts[key]
	if !ok || raw == nil {
		return nil
	}
	m, ok := raw.(map[string]any)
	if !ok {
		r.throwType("%s: %s must be an object with x and y", fn, key)
	}
	x, okX := optInt(r.vm, m, "x")
	y, okY := optInt(r.vm, m, "y")
	if !okX || !okY {
		r.throwType("%s: %s needs integer x and y", fn, key)
	}
	return &screen.Point{X: x, Y: y}
}

func (r *scriptRunner) throwType(format string, args ...any) {
	panic(r.vm.NewTypeError(fmt.Sprintf(format, args...)))
}

type elemQuery struct {
	text       string
	exact      bool
	role       string
	state      string
	source     string
	ref        *int
	checked    *bool
	selected   *bool
	focused    *bool
	disabled   *bool
	scrollable *bool
	editable   *bool
}

func (r *scriptRunner) parseQuery(v goja.Value, fn string) elemQuery {
	if isNilVal(v) {
		return elemQuery{}
	}
	if isString(v) {
		return elemQuery{text: v.String()}
	}
	m := optMap(r.vm, v, fn)
	return r.parseQueryMap(m, fn)
}

func (r *scriptRunner) parseQueryMap(m map[string]any, fn string) elemQuery {
	var q elemQuery
	if m == nil {
		return q
	}
	if v, ok := optString(r.vm, m, "text"); ok {
		q.text = v
	}
	if v, ok := optString(r.vm, m, "label"); ok && q.text == "" {
		q.text = v
	}
	if v, ok := optBool(r.vm, m, "exact"); ok {
		q.exact = v
	}
	if v, ok := optString(r.vm, m, "role"); ok {
		q.role = strings.ToLower(strings.TrimSpace(v))
	}
	if v, ok := optString(r.vm, m, "state"); ok {
		q.state = strings.ToLower(strings.TrimSpace(v))
	}
	if v, ok := optString(r.vm, m, "source"); ok {
		q.source = strings.ToLower(strings.TrimSpace(v))
	}
	if v, ok := optInt(r.vm, m, "ref"); ok {
		q.ref = &v
	}
	if v, ok := optBool(r.vm, m, "checked"); ok {
		q.checked = &v
	}
	if v, ok := optBool(r.vm, m, "selected"); ok {
		q.selected = &v
	}
	if v, ok := optBool(r.vm, m, "focused"); ok {
		q.focused = &v
	}
	if v, ok := optBool(r.vm, m, "disabled"); ok {
		q.disabled = &v
	}
	if v, ok := optBool(r.vm, m, "scrollable"); ok {
		q.scrollable = &v
	}
	if v, ok := optBool(r.vm, m, "editable"); ok {
		q.editable = &v
	}
	return q
}

func (q elemQuery) matches(e screen.Element) bool {
	if q.ref != nil && e.Ref != *q.ref {
		return false
	}
	if q.role != "" && !strings.EqualFold(e.Role, q.role) {
		return false
	}
	if q.source != "" && !strings.EqualFold(string(e.Source), q.source) {
		return false
	}
	if q.text != "" {
		if q.exact {
			if !strings.EqualFold(e.Label, q.text) {
				return false
			}
		} else if !strings.Contains(strings.ToLower(e.Label), strings.ToLower(q.text)) {
			return false
		}
	}
	if q.state != "" && !e.Has(q.state) {
		return false
	}
	if q.checked != nil && e.Has(screen.StateChecked) != *q.checked {
		return false
	}
	if q.selected != nil && e.Has(screen.StateSelected) != *q.selected {
		return false
	}
	if q.focused != nil && e.Has(screen.StateFocused) != *q.focused {
		return false
	}
	if q.disabled != nil && e.Has(screen.StateDisabled) != *q.disabled {
		return false
	}
	if q.scrollable != nil && e.Has(screen.StateScrollable) != *q.scrollable {
		return false
	}
	if q.editable != nil && e.Has(screen.StateEditable) != *q.editable {
		return false
	}
	return true
}

func (r *scriptRunner) buildResult(start time.Time, resultJSON string, resultOK bool, resultErr, runErr error) *Result {
	view := &ScriptView{
		ActionsUsed: r.actionsUsed,
		MaxActions:  r.maxActions,
		Observes:    r.observes,
		Timings: ScriptTimings{
			ObserveMS: r.observeDur.Milliseconds(),
			ActionMS:  r.actionDur.Milliseconds(),
			TotalMS:   time.Since(start).Milliseconds(),
		},
		Logs: r.logs,
	}

	r.mu.Lock()
	abort := r.abort
	stoppedRes := r.stoppedRes
	r.mu.Unlock()

	var out *Result
	switch {
	case r.l.ctx.Err() != nil:
		out = r.g.finish(r.l, statusResult(StatusStopped, "The person pressed Stop; the lease is gone. End the task."))
		view.Status = string(out.Status)
		out.Screen = nil
		out.Script = view
		return out

	case stoppedRes != nil:
		out = stoppedRes
		if out.IsError() {
			view.Status = string(out.Error)
		} else {
			view.Status = string(out.Status)
		}
		if out.Screen == nil && r.lastScreen != nil &&
			out.Status != StatusStopped && out.Status != StatusPaused && out.Error != ErrDevicePaused {
			out.Screen = r.lastScreen
		}
		if out.Screen != nil {
			out.Full = true
		}

	case abort == abortTakeOver:
		out = r.g.checkPersonTakeOver(r.l)
		if out == nil {
			out = statusResult(StatusPaused, "The person is in control and the agent is paused. Call phone_handoff to wait for control.")
		}
		view.Status = string(out.Status)

	case abort == abortMaxActions:
		out = errResult(ErrInvalidArgument, "Script reached max_actions limit (%d); stopped before running the next action.", r.maxActions)
		view.Status = "max_actions"
		if r.lastScreen != nil {
			out.Screen, out.Full = r.lastScreen, true
		}

	case abort == abortTimeout || errors.Is(r.ctx.Err(), context.DeadlineExceeded) || budgetSpent(r.ctx):
		out = errResult(ErrInternal, "Script timed out after %s.", approval.Human(time.Since(start)))
		view.Status = "timeout"
		if r.lastScreen != nil {
			out.Screen, out.Full = r.lastScreen, true
		}

	case abort == abortCancelled || errors.Is(r.ctx.Err(), context.Canceled):
		out = errResult(ErrInternal, "The call was cancelled.")
		view.Status = "cancelled"

	case runErr != nil:
		msg := formatJSError(runErr)
		out = errResult(ErrInvalidArgument, "Script error: %s", msg)
		view.Status = "script_error"
		view.Error = msg
		if r.lastScreen != nil {
			out.Screen, out.Full = r.lastScreen, true
		}

	default:
		out = &Result{Status: StatusSettled, Screen: r.lastScreen, Full: r.lastScreen != nil}
		view.Status = "ok"
		switch {
		case resultErr != nil:
			out = errResult(ErrInvalidArgument, "Script return value could not be serialized to JSON: %s", formatJSError(resultErr))
			view.Status = "script_error"
			view.Error = out.Message
			if r.lastScreen != nil {
				out.Screen, out.Full = r.lastScreen, true
			}
		case len(resultJSON) > maxScriptResultBytes:
			out = errResult(ErrInvalidArgument, "Script return value is %d bytes; the limit is %d. Return a smaller summary.", len(resultJSON), maxScriptResultBytes)
			view.Status = "script_error"
			view.Error = out.Message
			if r.lastScreen != nil {
				out.Screen, out.Full = r.lastScreen, true
			}
		case resultOK:
			view.ResultJSON = resultJSON
		}
	}

	out = r.g.finish(r.l, out)
	if out.Status == StatusStopped || out.Error == ErrDevicePaused {
		view.Status = string(out.Status)
		if out.IsError() {
			view.Status = string(out.Error)
		}
		out.Screen = nil
	}
	out.Script = view
	return out
}

func formatJSError(err error) string {
	var jse *goja.Exception
	if errors.As(err, &jse) {
		return strings.TrimSpace(jse.String())
	}
	return strings.TrimSpace(err.Error())
}

func toJSScreen(s *screen.Screen) map[string]any {
	elems := make([]map[string]any, len(s.Elements))
	for i, e := range s.Elements {
		elems[i] = toJSElement(e)
	}
	evs := make([]map[string]any, len(s.Events))
	for i, ev := range s.Events {
		evs[i] = map[string]any{
			"kind": string(ev.Kind),
			"app":  ev.App,
			"text": ev.Text,
		}
	}
	return map[string]any{
		"width":       s.Width,
		"height":      s.Height,
		"app":         map[string]any{"name": s.App.Name, "id": s.App.ID},
		"orientation": s.Orientation,
		"keyboard":    s.Keyboard,
		"locked":      s.Locked,
		"partial":     s.Partial,
		"elements":    elems,
		"events":      evs,
	}
}

func toJSElement(e screen.Element) map[string]any {
	c := e.Bounds.Center()
	states := append([]string(nil), e.States...)
	if states == nil {
		states = []string{}
	}
	return map[string]any{
		"ref":        e.Ref,
		"role":       e.Role,
		"label":      e.Label,
		"text":       e.Label,
		"x":          c.X,
		"y":          c.Y,
		"bounds":     map[string]any{"x": e.Bounds.X, "y": e.Bounds.Y, "width": e.Bounds.W, "height": e.Bounds.H},
		"states":     states,
		"source":     string(e.Source),
		"checked":    e.Has(screen.StateChecked),
		"selected":   e.Has(screen.StateSelected),
		"focused":    e.Has(screen.StateFocused),
		"disabled":   e.Has(screen.StateDisabled),
		"scrollable": e.Has(screen.StateScrollable),
		"editable":   e.Has(screen.StateEditable),
	}
}

func isNilVal(v goja.Value) bool {
	return v == nil || goja.IsUndefined(v) || goja.IsNull(v)
}

func isNumber(v goja.Value) bool {
	if isNilVal(v) {
		return false
	}
	switch v.Export().(type) {
	case int64, float64, int:
		return true
	}
	return false
}

func isString(v goja.Value) bool {
	if isNilVal(v) {
		return false
	}
	_, ok := v.Export().(string)
	return ok
}

func isObject(v goja.Value) bool {
	if isNilVal(v) {
		return false
	}
	_, ok := v.Export().(map[string]any)
	return ok
}

func mustInt(vm *goja.Runtime, v goja.Value, label string) int {
	n, ok := asInt(v.Export())
	if !ok {
		panic(vm.NewTypeError(label + " must be an integer"))
	}
	return n
}

func asInt(v any) (int, bool) {
	switch x := v.(type) {
	case int64:
		return int(x), true
	case int:
		return x, true
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) || math.Trunc(x) != x {
			return 0, false
		}
		return int(x), true
	}
	return 0, false
}

func optMap(vm *goja.Runtime, v goja.Value, fn string) map[string]any {
	if isNilVal(v) {
		return nil
	}
	m, ok := v.Export().(map[string]any)
	if !ok {
		panic(vm.NewTypeError(fn + ": options must be an object"))
	}
	return m
}

func optString(vm *goja.Runtime, m map[string]any, key string) (string, bool) {
	raw, ok := m[key]
	if !ok || raw == nil {
		return "", false
	}
	s, ok := raw.(string)
	if !ok {
		panic(vm.NewTypeError(key + " must be a string"))
	}
	return s, true
}

func optInt(vm *goja.Runtime, m map[string]any, key string) (int, bool) {
	raw, ok := m[key]
	if !ok || raw == nil {
		return 0, false
	}
	n, ok := asInt(raw)
	if !ok {
		panic(vm.NewTypeError(key + " must be an integer"))
	}
	return n, true
}

func optBool(vm *goja.Runtime, m map[string]any, key string) (bool, bool) {
	raw, ok := m[key]
	if !ok || raw == nil {
		return false, false
	}
	b, ok := raw.(bool)
	if !ok {
		panic(vm.NewTypeError(key + " must be a boolean"))
	}
	return b, true
}
