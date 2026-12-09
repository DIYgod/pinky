//go:build darwin

package ios

import (
	"context"
	"fmt"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"

	"github.com/DIYgod/pinky/internal/driver"
)

// Muting an iOS Simulator on macOS 14.2+ using CoreAudio's process tap API
// (AudioHardwareCreateProcessTap + CATapMuteBehaviorMutedWhenTapped) via
// purego, so Pinky builds with CGO_ENABLED=0 and needs no third-party
// virtual audio driver.
//
// CoreSimulator launches every process inside a Simulator (both system
// apps like SpringBoard/Music/Safari and third-party apps) as a descendant
// of `launchd_sim .../CoreSimulator/Devices/<UDID>/...`. Walking the
// parent PID chain from each CoreAudio audio process object identifies the
// exact processes belonging to one Simulator UDID, leaving the Mac's own
// audio and every other Simulator untouched.

const (
	caSystemObject          uint32  = 1
	caMuteWhenTapped        uintptr = 2 // CATapMuteBehaviorMutedWhenTapped
	simMutePollInterval             = 2 * time.Second
)

type caPropertyAddress struct {
	Selector uint32
	Scope    uint32
	Element  uint32
}

func caFourCC(s string) uint32 {
	return uint32(s[0])<<24 | uint32(s[1])<<16 | uint32(s[2])<<8 | uint32(s[3])
}

type coreAudioAPI struct {
	once          sync.Once
	ok            bool
	getPropSize   func(objID uint32, addr *caPropertyAddress, qualSize uint32, qual unsafe.Pointer, outSize *uint32) int32
	getPropData   func(objID uint32, addr *caPropertyAddress, qualSize uint32, qual unsafe.Pointer, ioSize *uint32, outData unsafe.Pointer) int32
	createTap     func(desc uintptr, outTapID *uint32) int32
	destroyTap    func(tapID uint32) int32
	createAgg     func(desc uintptr, outDevID *uint32) int32
	destroyAgg    func(devID uint32) int32
	deviceStart   func(devID uint32, procID uintptr) int32
	deviceStop    func(devID uint32, procID uintptr) int32
	clsTap        objc.Class
	clsArray      objc.Class
	clsDict       objc.Class
	clsNumber     objc.Class
	clsString     objc.Class
	selAlloc      objc.SEL
	selArray      objc.SEL
	selAddObject  objc.SEL
	selDict       objc.SEL
	selSetObjKey  objc.SEL
	selNumUint    objc.SEL
	selNumBool    objc.SEL
	selStrUTF8    objc.SEL
	selInitMix    objc.SEL
	selSetMute    objc.SEL
	selSetPrivate objc.SEL
	selUUID       objc.SEL
	selUUIDStr    objc.SEL
}

var ca coreAudioAPI

func (a *coreAudioAPI) init() bool {
	a.once.Do(func() {
		caLib, err := purego.Dlopen("/System/Library/Frameworks/CoreAudio.framework/CoreAudio", purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			return
		}
		if _, err := purego.Dlopen("/System/Library/Frameworks/Foundation.framework/Foundation", purego.RTLD_NOW|purego.RTLD_GLOBAL); err != nil {
			return
		}
		if _, err := purego.Dlsym(caLib, "AudioHardwareCreateProcessTap"); err != nil {
			return // macOS < 14.2
		}
		a.clsTap = objc.GetClass("CATapDescription")
		if a.clsTap == 0 {
			return
		}
		a.clsArray = objc.GetClass("NSMutableArray")
		a.clsDict = objc.GetClass("NSMutableDictionary")
		a.clsNumber = objc.GetClass("NSNumber")
		a.clsString = objc.GetClass("NSString")

		purego.RegisterLibFunc(&a.getPropSize, caLib, "AudioObjectGetPropertyDataSize")
		purego.RegisterLibFunc(&a.getPropData, caLib, "AudioObjectGetPropertyData")
		purego.RegisterLibFunc(&a.createTap, caLib, "AudioHardwareCreateProcessTap")
		purego.RegisterLibFunc(&a.destroyTap, caLib, "AudioHardwareDestroyProcessTap")
		purego.RegisterLibFunc(&a.createAgg, caLib, "AudioHardwareCreateAggregateDevice")
		purego.RegisterLibFunc(&a.destroyAgg, caLib, "AudioHardwareDestroyAggregateDevice")
		purego.RegisterLibFunc(&a.deviceStart, caLib, "AudioDeviceStart")
		purego.RegisterLibFunc(&a.deviceStop, caLib, "AudioDeviceStop")

		a.selAlloc = objc.RegisterName("alloc")
		a.selArray = objc.RegisterName("array")
		a.selAddObject = objc.RegisterName("addObject:")
		a.selDict = objc.RegisterName("dictionary")
		a.selSetObjKey = objc.RegisterName("setObject:forKey:")
		a.selNumUint = objc.RegisterName("numberWithUnsignedInt:")
		a.selNumBool = objc.RegisterName("numberWithBool:")
		a.selStrUTF8 = objc.RegisterName("stringWithUTF8String:")
		a.selInitMix = objc.RegisterName("initStereoMixdownOfProcesses:")
		a.selSetMute = objc.RegisterName("setMuteBehavior:")
		a.selSetPrivate = objc.RegisterName("setPrivate:")
		a.selUUID = objc.RegisterName("UUID")
		a.selUUIDStr = objc.RegisterName("UUIDString")
		a.ok = true
	})
	return a.ok
}

func (a *coreAudioAPI) nsString(s string) objc.ID {
	b := append([]byte(s), 0)
	return objc.ID(a.clsString).Send(a.selStrUTF8, &b[0])
}

// audioProcesses returns CoreAudio process object IDs keyed by OS PID.
func (a *coreAudioAPI) audioProcesses() map[int32]uint32 {
	out := map[int32]uint32{}
	addr := caPropertyAddress{Selector: caFourCC("prs#"), Scope: caFourCC("glob")}
	var size uint32
	if a.getPropSize(caSystemObject, &addr, 0, nil, &size) != 0 || size < 4 {
		return out
	}
	objs := make([]uint32, size/4)
	if a.getPropData(caSystemObject, &addr, 0, nil, &size, unsafe.Pointer(&objs[0])) != 0 {
		return out
	}
	pidAddr := caPropertyAddress{Selector: caFourCC("ppid"), Scope: caFourCC("glob")}
	for _, oid := range objs {
		var pid int32
		ps := uint32(4)
		if a.getPropData(oid, &pidAddr, 0, nil, &ps, unsafe.Pointer(&pid)) == 0 && pid > 0 {
			out[pid] = oid
		}
	}
	return out
}

type simAudioTap struct {
	tapID   uint32
	aggID   uint32
	objects []uint32
}

func (a *coreAudioAPI) startMuteTap(udid string, objs []uint32) (*simAudioTap, error) {
	if len(objs) == 0 {
		return nil, nil
	}
	arr := objc.ID(a.clsArray).Send(a.selArray)
	for _, oid := range objs {
		arr.Send(a.selAddObject, objc.ID(a.clsNumber).Send(a.selNumUint, oid))
	}
	desc := objc.ID(a.clsTap).Send(a.selAlloc).Send(a.selInitMix, arr)
	desc.Send(a.selSetMute, caMuteWhenTapped)
	desc.Send(a.selSetPrivate, true)

	var tapID uint32
	if st := a.createTap(uintptr(desc), &tapID); st != 0 || tapID == 0 {
		return nil, fmt.Errorf("create CoreAudio mute tap: OSStatus %d", st)
	}
	tapUUID := desc.Send(a.selUUID).Send(a.selUUIDStr)

	tapEntry := objc.ID(a.clsDict).Send(a.selDict)
	tapEntry.Send(a.selSetObjKey, tapUUID, a.nsString("uid"))
	tapEntry.Send(a.selSetObjKey, objc.ID(a.clsNumber).Send(a.selNumBool, true), a.nsString("drift"))

	tapList := objc.ID(a.clsArray).Send(a.selArray)
	tapList.Send(a.selAddObject, tapEntry)

	aggDesc := objc.ID(a.clsDict).Send(a.selDict)
	aggDesc.Send(a.selSetObjKey, a.nsString("Pinky Mute "+udid), a.nsString("name"))
	aggDesc.Send(a.selSetObjKey, a.nsString("app.pinky.sim-mute."+udid), a.nsString("uid"))
	aggDesc.Send(a.selSetObjKey, objc.ID(a.clsNumber).Send(a.selNumBool, true), a.nsString("private"))
	aggDesc.Send(a.selSetObjKey, objc.ID(a.clsNumber).Send(a.selNumBool, false), a.nsString("stacked"))
	aggDesc.Send(a.selSetObjKey, objc.ID(a.clsNumber).Send(a.selNumBool, true), a.nsString("tapautostart"))
	aggDesc.Send(a.selSetObjKey, tapList, a.nsString("taps"))

	var aggID uint32
	if st := a.createAgg(uintptr(aggDesc), &aggID); st != 0 || aggID == 0 {
		a.destroyTap(tapID)
		return nil, fmt.Errorf("create CoreAudio aggregate device: OSStatus %d", st)
	}
	if st := a.deviceStart(aggID, 0); st != 0 {
		a.destroyAgg(aggID)
		a.destroyTap(tapID)
		return nil, fmt.Errorf("start CoreAudio mute device: OSStatus %d", st)
	}
	return &simAudioTap{tapID: tapID, aggID: aggID, objects: slices.Clone(objs)}, nil
}

func (a *coreAudioAPI) stopMuteTap(t *simAudioTap) {
	if t == nil {
		return
	}
	if t.aggID != 0 {
		a.deviceStop(t.aggID, 0)
		a.destroyAgg(t.aggID)
	}
	if t.tapID != 0 {
		a.destroyTap(t.tapID)
	}
}

// procEntry is one row from `ps -eo pid=,ppid=,args=`.
type procEntry struct {
	pid  int32
	ppid int32
	args string
}

func listProcesses(ctx context.Context) ([]procEntry, error) {
	out, err := exec.CommandContext(ctx, "/bin/ps", "-eo", "pid=,ppid=,args=").Output()
	if err != nil {
		return nil, err
	}
	return parseProcessList(string(out)), nil
}

func parseProcessList(raw string) []procEntry {
	var out []procEntry
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		pid, err1 := strconv.ParseInt(fields[0], 10, 32)
		ppid, err2 := strconv.ParseInt(fields[1], 10, 32)
		if err1 != nil || err2 != nil {
			continue
		}
		// Keep the full command line after ppid.
		idx := strings.Index(line, fields[1])
		args := strings.TrimSpace(line[idx+len(fields[1]):])
		out = append(out, procEntry{pid: int32(pid), ppid: int32(ppid), args: args})
	}
	return out
}

// simDescendantPIDs returns the set of PIDs belonging to the iOS Simulator
// with udid: its launchd_sim root and every descendant process, plus any
// process whose command line directly references /CoreSimulator/Devices/<udid>/.
func simDescendantPIDs(procs []procEntry, udid string) map[int32]bool {
	needle := "/CoreSimulator/Devices/" + udid + "/"
	roots := map[int32]bool{}
	parent := map[int32]int32{}
	for _, p := range procs {
		parent[p.pid] = p.ppid
		if strings.Contains(p.args, needle) {
			roots[p.pid] = true
		}
	}
	if len(roots) == 0 {
		return nil
	}
	matched := map[int32]bool{}
	for _, p := range procs {
		cur := p.pid
		for steps := 0; steps < 64 && cur > 1; steps++ {
			if roots[cur] {
				matched[p.pid] = true
				break
			}
			next, ok := parent[cur]
			if !ok || next == cur {
				break
			}
			cur = next
		}
	}
	return matched
}

type simMuteEntry struct {
	cancel context.CancelFunc
	tap    *simAudioTap
}

type simMuter struct {
	mu      sync.Mutex
	entries map[string]*simMuteEntry
	// hooks for tests
	supportedFn func() bool
	procsFn     func(ctx context.Context) ([]procEntry, error)
	audioFn     func() map[int32]uint32
	startTapFn  func(udid string, objs []uint32) (*simAudioTap, error)
	stopTapFn   func(t *simAudioTap)
}

func (m *simMuter) supported() bool {
	if m.supportedFn != nil {
		return m.supportedFn()
	}
	return ca.init()
}

func (m *simMuter) audioObjectsFor(ctx context.Context, udid string) ([]uint32, error) {
	listFn := m.procsFn
	if listFn == nil {
		listFn = listProcesses
	}
	procs, err := listFn(ctx)
	if err != nil {
		return nil, err
	}
	pids := simDescendantPIDs(procs, udid)
	if len(pids) == 0 {
		return nil, nil
	}
	audioFn := m.audioFn
	if audioFn == nil {
		audioFn = ca.audioProcesses
	}
	audio := audioFn()
	var objs []uint32
	for pid := range pids {
		if oid, ok := audio[pid]; ok {
			objs = append(objs, oid)
		}
	}
	slices.Sort(objs)
	return objs, nil
}

func (m *simMuter) startTap(udid string, objs []uint32) (*simAudioTap, error) {
	if m.startTapFn != nil {
		return m.startTapFn(udid, objs)
	}
	return ca.startMuteTap(udid, objs)
}

func (m *simMuter) stopTap(t *simAudioTap) {
	if m.stopTapFn != nil {
		m.stopTapFn(t)
		return
	}
	ca.stopMuteTap(t)
}

func (m *simMuter) setMuted(ctx context.Context, udid string, muted bool) error {
	if !m.supported() {
		return fmt.Errorf("ios simulator mute: %w", driver.ErrUnsupported)
	}
	m.mu.Lock()
	if !muted {
		e := m.entries[udid]
		delete(m.entries, udid)
		m.mu.Unlock()
		if e != nil {
			e.cancel()
			m.stopTap(e.tap)
		}
		return nil
	}
	if m.entries != nil && m.entries[udid] != nil {
		m.mu.Unlock()
		return nil
	}
	m.mu.Unlock()

	objs, err := m.audioObjectsFor(ctx, udid)
	if err != nil {
		return err
	}
	var tap *simAudioTap
	if len(objs) > 0 {
		tap, err = m.startTap(udid, objs)
		if err != nil {
			return err
		}
	}
	watchCtx, cancel := context.WithCancel(context.Background())
	entry := &simMuteEntry{cancel: cancel, tap: tap}

	m.mu.Lock()
	if m.entries == nil {
		m.entries = map[string]*simMuteEntry{}
	}
	if prev := m.entries[udid]; prev != nil {
		m.mu.Unlock()
		cancel()
		m.stopTap(tap)
		return nil
	}
	m.entries[udid] = entry
	m.mu.Unlock()

	go m.watch(watchCtx, udid, entry)
	return nil
}

// watch keeps the process tap in sync as apps inside the Simulator start
// or stop playing audio while muted.
func (m *simMuter) watch(ctx context.Context, udid string, entry *simMuteEntry) {
	tk := time.NewTicker(simMutePollInterval)
	defer tk.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tk.C:
			pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			objs, err := m.audioObjectsFor(pctx, udid)
			cancel()
			if err != nil || ctx.Err() != nil {
				continue
			}
			m.mu.Lock()
			if m.entries[udid] != entry {
				m.mu.Unlock()
				return
			}
			var cur []uint32
			if entry.tap != nil {
				cur = entry.tap.objects
			}
			if slices.Equal(cur, objs) {
				m.mu.Unlock()
				continue
			}
			oldTap := entry.tap
			m.mu.Unlock()

			var newTap *simAudioTap
			if len(objs) > 0 {
				var serr error
				newTap, serr = m.startTap(udid, objs)
				if serr != nil {
					continue
				}
			}
			m.mu.Lock()
			if m.entries[udid] != entry {
				m.mu.Unlock()
				m.stopTap(newTap)
				return
			}
			entry.tap = newTap
			m.mu.Unlock()
			m.stopTap(oldTap)
		}
	}
}

func (m *simMuter) stopAll() {
	m.mu.Lock()
	entries := m.entries
	m.entries = nil
	m.mu.Unlock()
	for _, e := range entries {
		if e != nil {
			e.cancel()
			m.stopTap(e.tap)
		}
	}
}

// MuteSupported implements driver.Muter: true for iOS Simulators on macOS 14.2+.
func (p *SimProvider) MuteSupported(info driver.Info) bool {
	return info.Virtual && p.muter.supported()
}

// SetMuted implements driver.Muter: mutes or unmutes an iOS Simulator's
// audio through CoreAudio process tapping.
func (p *SimProvider) SetMuted(ctx context.Context, deviceID string, muted bool) error {
	return p.muter.setMuted(ctx, deviceID, muted)
}

var _ driver.Muter = (*SimProvider)(nil)
