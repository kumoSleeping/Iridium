//go:build darwin

package icu

import (
	"context"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

type cgSize struct {
	W, H float64
}

const (
	axValueCGPointType     = 1
	axValueCGSizeType      = 2
	cgConfigureForSession  = 1
	cgConfigurePermanently = 2
)

type displayIdentity struct {
	Vendor uint32
	Model  uint32
	Serial uint32
}

type darwinVDispAPI struct {
	dispatchQueueCreate   func(label string, attr uintptr) uintptr
	getOnlineDisplayList  func(maxDisplays uint32, onlineDisplays *uint32, displayCount *uint32) int32
	displayIsInMirrorSet  func(display uint32) bool
	displayVendorNumber   func(display uint32) uint32
	displayModelNumber    func(display uint32) uint32
	displaySerialNumber   func(display uint32) uint32
	displayScreenSize     func(display uint32) cgSize
	displayModeWidth      func(mode uintptr) uintptr
	displayModeHeight     func(mode uintptr) uintptr
	displayModeRefresh    func(mode uintptr) float64
	beginDisplayConfig    func(cfg *uintptr) int32
	configDisplayMirror   func(cfg uintptr, display uint32, master uint32) int32
	configDisplayOrigin   func(cfg uintptr, display uint32, x, y int32) int32
	completeDisplayConfig func(cfg uintptr, option uint32) int32
	cancelDisplayConfig   func(cfg uintptr) int32
	axCreateApplication   func(pid int32) uintptr
	axCopyAttr            func(el uintptr, attr uintptr, val *uintptr) int32
	axSetAttr             func(el uintptr, attr uintptr, val uintptr) int32
	axValueCreate         func(theType uint32, valuePtr unsafe.Pointer) uintptr
	axGetWindow           func(el uintptr, outWID *uint32) int32
}

var (
	vdispOnce sync.Once
	vdispAPI  *darwinVDispAPI
	vdispErr  error
)

func loadVDispAPI() (*darwinVDispAPI, error) {
	vdispOnce.Do(func() {
		cg, err := purego.Dlopen("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics", purego.RTLD_LAZY|purego.RTLD_LOCAL)
		if err != nil {
			vdispErr = err
			return
		}
		// Ensure Foundation & AppKit ObjC classes are loaded into the runtime.
		if _, err := purego.Dlopen("/System/Library/Frameworks/Foundation.framework/Foundation", purego.RTLD_LAZY|purego.RTLD_GLOBAL); err != nil {
			vdispErr = err
			return
		}
		_, _ = purego.Dlopen("/System/Library/Frameworks/AppKit.framework/AppKit", purego.RTLD_LAZY|purego.RTLD_GLOBAL)
		// Set Accessory activation policy as soon as AppKit loads so non-GUI invocations running
		// out of Iridium.app/Contents/MacOS/iridium (e.g. `iridium serve`, `iridium cu _vdisplay`)
		// never register with LaunchServices as a bouncing Foreground Dock icon.
		ensureAccessoryApp()
		as, err := purego.Dlopen("/System/Library/Frameworks/ApplicationServices.framework/ApplicationServices", purego.RTLD_LAZY|purego.RTLD_LOCAL)
		if err != nil {
			vdispErr = err
			return
		}
		api := &darwinVDispAPI{}
		purego.RegisterLibFunc(&api.dispatchQueueCreate, purego.RTLD_DEFAULT, "dispatch_queue_create")
		if sym, err := purego.Dlsym(cg, "CGGetOnlineDisplayList"); err == nil && sym != 0 {
			purego.RegisterFunc(&api.getOnlineDisplayList, sym)
		}
		purego.RegisterLibFunc(&api.displayIsInMirrorSet, cg, "CGDisplayIsInMirrorSet")
		purego.RegisterLibFunc(&api.displayVendorNumber, cg, "CGDisplayVendorNumber")
		purego.RegisterLibFunc(&api.displayModelNumber, cg, "CGDisplayModelNumber")
		purego.RegisterLibFunc(&api.displaySerialNumber, cg, "CGDisplaySerialNumber")
		purego.RegisterLibFunc(&api.displayScreenSize, cg, "CGDisplayScreenSize")
		purego.RegisterLibFunc(&api.displayModeWidth, cg, "CGDisplayModeGetWidth")
		purego.RegisterLibFunc(&api.displayModeHeight, cg, "CGDisplayModeGetHeight")
		purego.RegisterLibFunc(&api.displayModeRefresh, cg, "CGDisplayModeGetRefreshRate")
		purego.RegisterLibFunc(&api.beginDisplayConfig, cg, "CGBeginDisplayConfiguration")
		purego.RegisterLibFunc(&api.configDisplayMirror, cg, "CGConfigureDisplayMirrorOfDisplay")
		purego.RegisterLibFunc(&api.configDisplayOrigin, cg, "CGConfigureDisplayOrigin")
		purego.RegisterLibFunc(&api.completeDisplayConfig, cg, "CGCompleteDisplayConfiguration")
		purego.RegisterLibFunc(&api.cancelDisplayConfig, cg, "CGCancelDisplayConfiguration")
		purego.RegisterLibFunc(&api.axCreateApplication, as, "AXUIElementCreateApplication")
		purego.RegisterLibFunc(&api.axCopyAttr, as, "AXUIElementCopyAttributeValue")
		purego.RegisterLibFunc(&api.axSetAttr, as, "AXUIElementSetAttributeValue")
		purego.RegisterLibFunc(&api.axValueCreate, as, "AXValueCreate")
		if sym, err := purego.Dlsym(as, "_AXUIElementGetWindow"); err == nil {
			purego.RegisterFunc(&api.axGetWindow, sym)
		}
		vdispAPI = api
	})
	return vdispAPI, vdispErr
}

// RunVirtualDisplayDaemon instantiates a macOS CGVirtualDisplay and keeps it alive until ctx
// is cancelled or the user closes the optional floating PiP monitor window.
func RunVirtualDisplayDaemon(ctx context.Context, width, height int, hiDPI, pip bool, metaPath string) error {
	api, err := loadVDispAPI()
	if err != nil {
		return err
	}
	cg, err := loadCG()
	if err != nil {
		return err
	}
	origMainID := cg.mainDisplayID()
	origMainBounds := cg.displayBounds(origMainID)
	spec := resolveVirtualDisplaySpec(width, height, hiDPI, queryMainDisplayMode(cg, api, origMainID))

	clsDesc := objc.GetClass("CGVirtualDisplayDescriptor")
	clsMode := objc.GetClass("CGVirtualDisplayMode")
	clsSettings := objc.GetClass("CGVirtualDisplaySettings")
	clsDisplay := objc.GetClass("CGVirtualDisplay")
	clsNSString := objc.GetClass("NSString")
	clsNSArray := objc.GetClass("NSArray")
	if clsDesc == 0 || clsMode == 0 || clsSettings == 0 || clsDisplay == 0 {
		return fmt.Errorf("CGVirtualDisplay classes unavailable on this macOS version")
	}

	selAlloc := objc.RegisterName("alloc")
	selInit := objc.RegisterName("init")
	selRelease := objc.RegisterName("release")

	nameStr := objc.Send[objc.ID](objc.ID(clsNSString), objc.RegisterName("stringWithUTF8String:"), "ir-cu")

	desc := objc.Send[objc.ID](objc.Send[objc.ID](objc.ID(clsDesc), selAlloc), selInit)
	if desc == 0 {
		return fmt.Errorf("failed to allocate CGVirtualDisplayDescriptor")
	}
	defer desc.Send(selRelease)

	objc.Send[uintptr](desc, objc.RegisterName("setName:"), nameStr)
	objc.Send[uintptr](desc, objc.RegisterName("setMaxPixelsWide:"), uint32(spec.MaxPixelW))
	objc.Send[uintptr](desc, objc.RegisterName("setMaxPixelsHigh:"), uint32(spec.MaxPixelH))
	objc.Send[uintptr](desc, objc.RegisterName("setSizeInMillimeters:"), cgSize{W: spec.SizeMMW, H: spec.SizeMMH})
	// Key productID by resolved mode so switching between default Retina matching and explicit
	// sizes never hits a stale WindowServer layout cached under the old 1x product ID, and pick
	// the lowest unused serial slot among online displays of that product ID.
	productID := virtualDisplayProductIDForSpec(spec)
	serial := pickVirtualDisplaySerial(onlineDisplayIdentities(cg, api), productID)
	objc.Send[uintptr](desc, objc.RegisterName("setProductID:"), productID)
	objc.Send[uintptr](desc, objc.RegisterName("setVendorID:"), virtualDisplayVendorID)
	objc.Send[uintptr](desc, objc.RegisterName("setSerialNum:"), serial)
	if q := api.dispatchQueueCreate("ltd.kumo.ir-cu.vdisplay", 0); q != 0 {
		objc.Send[uintptr](desc, objc.RegisterName("setQueue:"), q)
	}

	hiDPIFlag := uint32(0)
	if spec.HiDPI {
		hiDPIFlag = 1
	}
	mode := objc.Send[objc.ID](
		objc.Send[objc.ID](objc.ID(clsMode), selAlloc),
		objc.RegisterName("initWithWidth:height:refreshRate:"),
		uint64(spec.ModeW), uint64(spec.ModeH), spec.RefreshRate,
	)
	if mode == 0 {
		return fmt.Errorf("failed to create CGVirtualDisplayMode")
	}
	defer mode.Send(selRelease)

	modesArr := objc.Send[objc.ID](objc.ID(clsNSArray), objc.RegisterName("arrayWithObject:"), mode)

	settings := objc.Send[objc.ID](objc.Send[objc.ID](objc.ID(clsSettings), selAlloc), selInit)
	if settings == 0 {
		return fmt.Errorf("failed to allocate CGVirtualDisplaySettings")
	}
	defer settings.Send(selRelease)

	objc.Send[uintptr](settings, objc.RegisterName("setHiDPI:"), hiDPIFlag)
	objc.Send[uintptr](settings, objc.RegisterName("setModes:"), modesArr)

	vd := objc.Send[objc.ID](
		objc.Send[objc.ID](objc.ID(clsDisplay), selAlloc),
		objc.RegisterName("initWithDescriptor:"),
		desc,
	)
	if vd == 0 {
		return fmt.Errorf("CGVirtualDisplay initWithDescriptor returned nil")
	}
	defer vd.Send(selRelease)

	ok := objc.Send[bool](vd, objc.RegisterName("applySettings:"), settings)
	if !ok {
		return fmt.Errorf("CGVirtualDisplay applySettings failed")
	}
	dispID := objc.Send[uint32](vd, objc.RegisterName("displayID"))
	if dispID == 0 {
		return fmt.Errorf("CGVirtualDisplay returned displayID=0")
	}

	// On macOS 26+/27+ with only a built-in screen, WindowServer brings a newly seen virtual
	// display online as the mirror master (displacing origMainID as main and mirroring origMainID
	// onto dispID). Unmirror both displays, pin origMainID back to its original origin so it
	// remains primary, and extend dispID to the right of all existing screens. Try permanent
	// persistence first so reboots remember the extended slot, falling back to session scope if
	// CoreGraphics rejects permanent persistence for a virtual display.
	if origMainID != 0 && origMainID != dispID {
		waitDisplayOnline(cg, api, dispID, time.Second)
		vdMirrored := api.displayIsInMirrorSet != nil && api.displayIsInMirrorSet(dispID)
		mainMirrored := api.displayIsInMirrorSet != nil && api.displayIsInMirrorSet(origMainID)
		mirrored := vdMirrored || mainMirrored
		mainDisplaced := cg.mainDisplayID() != origMainID
		curBounds := cg.displayBounds(dispID)
		if vdisplayNeedsConfig(mirrored || mainDisplaced, curBounds, origMainBounds) {
			targetX := extendedDisplayOriginX(origMainBounds.X, origMainBounds.W, nonMirroredPeerSpans(cg, api, dispID))
			targetY := int32(math.Round(origMainBounds.Y))
			origX := int32(math.Round(origMainBounds.X))
			origY := int32(math.Round(origMainBounds.Y))
			applyExtended := func(option uint32) bool {
				var cfg uintptr
				if api.beginDisplayConfig(&cfg) != 0 || cfg == 0 {
					return false
				}
				if mirrored {
					api.configDisplayMirror(cfg, dispID, 0)
					api.configDisplayMirror(cfg, origMainID, 0)
				}
				if mirrored || mainDisplaced {
					api.configDisplayOrigin(cfg, origMainID, origX, origY)
				}
				api.configDisplayOrigin(cfg, dispID, targetX, targetY)
				return api.completeDisplayConfig(cfg, option) == 0
			}
			if !applyExtended(cgConfigurePermanently) {
				_ = applyExtended(cgConfigureForSession)
			}
		}
	}

	// Persist PID and displayID so the parent command and future CLI invocations can discover it.
	info := &VirtualDisplayInfo{
		Active:    true,
		PID:       os.Getpid(),
		DisplayID: dispID,
	}
	if err := SaveVirtualDisplayMeta(filepath.Dir(metaPath), info); err != nil {
		return err
	}

	sessionDir := filepath.Dir(metaPath)
	if pip {
		runPiPLoop(ctx, sessionDir, dispID, origMainBounds)
	} else {
		<-ctx.Done()
	}

	// Always evacuate any windows left on the virtual display before unplugging (especially when
	// the user closes the PiP window directly instead of running `ir-cu display down`).
	evacuateVirtualDisplay(sessionDir, dispID)
	_ = os.Remove(metaPath)
	return nil
}

// ensureAccessoryApp reuses NSApplication's Accessory activation policy (matching pip_darwin.go
// and pointer_darwin.go) so background/CLI invocations running out of Iridium.app never show a
// bouncing Dock icon.
func ensureAccessoryApp() objc.ID {
	clsApp := objc.GetClass("NSApplication")
	if clsApp == 0 {
		return 0
	}
	if clsPool := objc.GetClass("NSAutoreleasePool"); clsPool != 0 {
		pool := objc.ID(clsPool).Send(objc.RegisterName("new"))
		defer pool.Send(objc.RegisterName("drain"))
	}
	app := objc.Send[objc.ID](objc.ID(clsApp), objc.RegisterName("sharedApplication"))
	if app != 0 {
		// NSApplicationActivationPolicyAccessory (1): no Dock icon, never steals foreground focus.
		objc.Send[bool](app, objc.RegisterName("setActivationPolicy:"), int64(1))
	}
	return app
}

// pickVirtualDisplaySerial returns the lowest unused serial slot (starting at
// virtualDisplaySerialBase) among currently online displays matching our virtual
// display vendor and the resolved product/model ID.
func pickVirtualDisplaySerial(active []displayIdentity, model uint32) uint32 {
	used := make(map[uint32]struct{}, len(active))
	for _, d := range active {
		if d.Vendor == virtualDisplayVendorID && d.Model == model {
			used[d.Serial] = struct{}{}
		}
	}
	for s := virtualDisplaySerialBase; ; s++ {
		if _, taken := used[s]; !taken {
			return s
		}
	}
}

func queryMainDisplayMode(cg *darwinCG, api *darwinVDispAPI, mainID uint32) mainDisplayMode {
	if mainID == 0 || cg == nil || api == nil {
		return mainDisplayMode{}
	}
	var out mainDisplayMode
	if m := cg.displayCopyMode(mainID); m != 0 {
		defer cg.displayModeRelease(m)
		out.LogicalW = int(api.displayModeWidth(m))
		out.LogicalH = int(api.displayModeHeight(m))
		out.PixelW = int(cg.displayModePixelW(m))
		out.PixelH = int(cg.displayModePixelH(m))
		out.RefreshRate = api.displayModeRefresh(m)
	}
	mm := api.displayScreenSize(mainID)
	out.SizeMMW = mm.W
	out.SizeMMH = mm.H
	return out
}

func onlineDisplayIDs(cg *darwinCG, api *darwinVDispAPI) []uint32 {
	var ids [32]uint32
	var count uint32
	if api != nil && api.getOnlineDisplayList != nil {
		if api.getOnlineDisplayList(uint32(len(ids)), &ids[0], &count) == 0 && count > 0 {
			return append([]uint32(nil), ids[:count]...)
		}
	}
	if cg.getActiveDisplayList(uint32(len(ids)), &ids[0], &count) == 0 && count > 0 {
		return append([]uint32(nil), ids[:count]...)
	}
	return nil
}

func onlineDisplayIdentities(cg *darwinCG, api *darwinVDispAPI) []displayIdentity {
	ids := onlineDisplayIDs(cg, api)
	out := make([]displayIdentity, 0, len(ids))
	for _, id := range ids {
		out = append(out, displayIdentity{
			Vendor: api.displayVendorNumber(id),
			Model:  api.displayModelNumber(id),
			Serial: api.displaySerialNumber(id),
		})
	}
	return out
}

func nonMirroredPeerSpans(cg *darwinCG, api *darwinVDispAPI, skipID uint32) [][2]float64 {
	ids := onlineDisplayIDs(cg, api)
	var spans [][2]float64
	for _, id := range ids {
		if id == 0 || id == skipID {
			continue
		}
		if api.displayIsInMirrorSet != nil && api.displayIsInMirrorSet(id) {
			continue
		}
		b := cg.displayBounds(id)
		if b.W > 0 {
			spans = append(spans, [2]float64{b.X, b.W})
		}
	}
	return spans
}

// vdisplayNeedsConfig reports whether a newly online virtual display needs display reconfiguration
// (either mirroring/primary displacement occurred or its bounds overlap/fail to sit outside main).
func vdisplayNeedsConfig(mirrored bool, cur, main cgRect) bool {
	if mirrored {
		return true
	}
	if cur.W <= 0 || cur.H <= 0 || main.W <= 0 || main.H <= 0 {
		return true
	}
	return cur.X < main.X+main.W && cur.X+cur.W > main.X && cur.Y < main.Y+main.H && cur.Y+cur.H > main.Y
}

func waitDisplayOnline(cg *darwinCG, api *darwinVDispAPI, dispID uint32, timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		for _, id := range onlineDisplayIDs(cg, api) {
			if id == dispID {
				return
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func evacuateVirtualDisplay(sessionDir string, dispID uint32) {
	nb, err := NewNativeBackend()
	if err != nil {
		return
	}
	b, ok := nb.(*darwinBackend)
	if !ok {
		return
	}
	displays, err := b.Displays()
	if err != nil || len(displays) == 0 {
		return
	}
	var vdisp, mainDisp *Display
	for i := range displays {
		if displays[i].Main && mainDisp == nil {
			mainDisp = &displays[i]
		}
		if displays[i].ID == dispID {
			vdisp = &displays[i]
		}
	}
	if mainDisp == nil {
		mainDisp = &displays[0]
	}
	if vdisp == nil {
		return
	}
	meta, _ := LoadVirtualDisplayMeta(sessionDir)
	wins, err := b.Windows()
	if err != nil {
		return
	}
	for _, w := range wins {
		if windowOnDisplay(w, *vdisp) {
			tx, ty, tw, th := mainDisp.OriginX+100, mainDisp.OriginY+80, w.LogicalW, w.LogicalH
			if meta != nil && meta.SavedWindows != nil {
				if orig, ok := meta.SavedWindows[w.ID]; ok {
					tx, ty, tw, th = orig.OriginX, orig.OriginY, orig.LogicalW, orig.LogicalH
				}
			}
			_ = b.MoveWindow(w, tx, ty, tw, th)
		}
	}
}

// StartVirtualDisplay launches a detached virtual-display holder process and waits until
// macOS registers the new display in CGGetActiveDisplayList.
func (b *darwinBackend) StartVirtualDisplay(sessionDir string, width, height int, hiDPI, pip bool) (VirtualDisplayInfo, error) {
	if existing, err := b.VirtualDisplayStatus(sessionDir); err == nil && existing.Active {
		return existing, nil
	}
	exe, err := os.Executable()
	if err != nil {
		return VirtualDisplayInfo{}, err
	}
	metaPath := vdisplayMetaPath(sessionDir)
	_ = os.Remove(metaPath)

	args := []string{
		"_vdisplay",
		"--width", fmt.Sprintf("%d", width),
		"--height", fmt.Sprintf("%d", height),
		"--meta", metaPath,
	}
	if hiDPI {
		args = append(args, "--hidpi")
	}
	if !pip {
		args = append(args, "--no-pip")
	}
	base := strings.TrimSuffix(strings.ToLower(filepath.Base(exe)), ".exe")
	if base == "iridium" || base == "ir" {
		args = append([]string{"cu"}, args...)
	}
	cmd := exec.Command(exe, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	devNull, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err == nil {
		cmd.Stdin = devNull
		cmd.Stdout = devNull
		cmd.Stderr = devNull
		defer devNull.Close()
	}
	if err := cmd.Start(); err != nil {
		return VirtualDisplayInfo{}, fmt.Errorf("start virtual display daemon: %w", err)
	}
	// The holder publishes metadata only after WindowServer finishes
	// configuring the display. Do not abandon a late holder on timeout.
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	ready := func() (VirtualDisplayInfo, bool) {
		st, err := b.VirtualDisplayStatus(sessionDir)
		return st, err == nil && st.Active && st.PID == cmd.Process.Pid
	}
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	timeout := time.NewTimer(15 * time.Second)
	defer timeout.Stop()
	for {
		select {
		case err := <-exited:
			if err != nil {
				return VirtualDisplayInfo{}, fmt.Errorf("virtual display exited before startup: %w", err)
			}
			return VirtualDisplayInfo{}, fmt.Errorf("virtual display closed during startup")
		case <-tick.C:
			if st, ok := ready(); ok {
				return st, nil
			}
		case <-timeout.C:
			if st, ok := ready(); ok {
				return st, nil
			}
			_ = cmd.Process.Signal(syscall.SIGTERM)
			return VirtualDisplayInfo{}, fmt.Errorf("timed out waiting for CGVirtualDisplay after 15s")
		}
	}
}

// VirtualDisplayStatus returns live status of the session's virtual display.
func (b *darwinBackend) VirtualDisplayStatus(sessionDir string) (VirtualDisplayInfo, error) {
	meta, err := LoadVirtualDisplayMeta(sessionDir)
	if err != nil || meta == nil || meta.PID <= 0 || meta.DisplayID == 0 {
		return VirtualDisplayInfo{Active: false}, nil
	}
	// Check daemon process is still alive.
	if err := syscall.Kill(meta.PID, 0); err != nil {
		return VirtualDisplayInfo{Active: false}, nil
	}
	displays, err := b.Displays()
	if err != nil {
		return VirtualDisplayInfo{}, err
	}
	for _, d := range displays {
		if d.ID == meta.DisplayID {
			dc := d
			return VirtualDisplayInfo{
				Active:       true,
				PID:          meta.PID,
				DisplayID:    meta.DisplayID,
				DisplayIndex: d.Index,
				Display:      &dc,
				SavedWindows: meta.SavedWindows,
			}, nil
		}
	}
	return VirtualDisplayInfo{Active: false}, nil
}

// StopVirtualDisplay terminates the virtual-display daemon so macOS unplugs the monitor
// and returns all windows to the main screen.
func (b *darwinBackend) StopVirtualDisplay(sessionDir string) error {
	meta, err := LoadVirtualDisplayMeta(sessionDir)
	if err != nil {
		return err
	}
	if meta != nil && meta.PID > 0 {
		_ = syscall.Kill(meta.PID, syscall.SIGTERM)
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if err := syscall.Kill(meta.PID, 0); err != nil {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	_ = os.Remove(vdisplayMetaPath(sessionDir))
	return nil
}

// MoveWindow repositions (and optionally resizes) a top-level window by CGWindowID/PID.
// Uses only top-level window geometry (AXPosition/AXSize), never inspecting app UI trees.
func (b *darwinBackend) MoveWindow(win Window, x, y, w, h float64) error {
	if err := b.requireAccessibility(); err != nil {
		return err
	}
	vapi, err := loadVDispAPI()
	if err != nil {
		return err
	}
	wapi, err := loadWinAPI()
	if err != nil {
		return err
	}
	app := vapi.axCreateApplication(win.PID)
	if app == 0 {
		return fmt.Errorf("AXUIElementCreateApplication(%d) failed", win.PID)
	}
	defer b.cg.cfRelease(app)

	attrWindows := b.cfStr(wapi, "AXWindows")
	attrPos := b.cfStr(wapi, "AXPosition")
	attrSize := b.cfStr(wapi, "AXSize")
	defer func() {
		b.cg.cfRelease(attrWindows)
		b.cg.cfRelease(attrPos)
		b.cg.cfRelease(attrSize)
	}()

	var arr uintptr
	if rc := vapi.axCopyAttr(app, attrWindows, &arr); rc != 0 || arr == 0 {
		return fmt.Errorf("AXWindows query failed for pid %d (code %d)", win.PID, rc)
	}
	defer b.cg.cfRelease(arr)

	n := wapi.cfArrayGetCount(arr)
	var target uintptr
	for i := int64(0); i < n; i++ {
		el := wapi.cfArrayGetValueAtIndex(arr, i)
		if el == 0 {
			continue
		}
		if vapi.axGetWindow != nil {
			var wid uint32
			if vapi.axGetWindow(el, &wid) == 0 && wid == win.ID {
				target = el
				break
			}
		}
	}
	if target == 0 {
		return fmt.Errorf("window %d not found in pid %d", win.ID, win.PID)
	}

	// Shrink before moving across displays so macOS does not bounce a taller window back to the main screen.
	if w > 0 && h > 0 {
		sz := cgSize{W: w, H: h}
		if val := vapi.axValueCreate(axValueCGSizeType, unsafe.Pointer(&sz)); val != 0 {
			_ = vapi.axSetAttr(target, attrSize, val)
			b.cg.cfRelease(val)
		}
	}
	pt := cgPoint{X: x, Y: y}
	if val := vapi.axValueCreate(axValueCGPointType, unsafe.Pointer(&pt)); val != 0 {
		rc := vapi.axSetAttr(target, attrPos, val)
		b.cg.cfRelease(val)
		if rc != 0 {
			return fmt.Errorf("set window position failed (AXError %d)", rc)
		}
	}
	if w > 0 && h > 0 {
		sz := cgSize{W: w, H: h}
		if val := vapi.axValueCreate(axValueCGSizeType, unsafe.Pointer(&sz)); val != 0 {
			_ = vapi.axSetAttr(target, attrSize, val)
			b.cg.cfRelease(val)
		}
	}
	if val := vapi.axValueCreate(axValueCGPointType, unsafe.Pointer(&pt)); val != 0 {
		_ = vapi.axSetAttr(target, attrPos, val)
		b.cg.cfRelease(val)
	}
	return nil
}
