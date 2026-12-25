// Package cuhost runs Iridium Computer Use (icu) on demand on the local host:
// lazy backend opening, per-caller screenshot/mark session cache with automatic
// idle release (10 minutes by default), and single-producer dirty-tile delta
// live preview streaming shared by both Server (Link/local) and Executor (CapCU).
package cuhost

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"io"
	"net/http"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	cu "github.com/kumoSleeping/iridium/icu"
	cucli "github.com/kumoSleeping/iridium/icu/cli"
	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/fault"
	"github.com/kumoSleeping/iridium/internal/macright"
)

const (
	DefaultIdleTimeout = 10 * time.Minute
	StreamKeepalive    = 15 * time.Second
	idleBackoffTicks   = 4
)

// ErrBusy reports that a cu script is at work where another action is wanted: in the same app,
// or for the same session.
var ErrBusy = fault.New(fault.CUBusy, "another cu script is at work there")

// ErrDisabled reports that Computer Use is turned off on this host.
var ErrDisabled = fault.New(fault.CUDenied, "computer use is turned off on this host")

// TierSpec configures live preview dimensions, JPEG quality, and frame intervals.
type TierSpec struct {
	Name           string
	MaxWidth       int
	Quality        int
	ActiveInterval time.Duration
	IdleInterval   time.Duration
}

// Tier returns the preview tier configuration ("high", "large", or default "mini").
func Tier(raw string) TierSpec {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "high", "control":
		// Low-bandwidth RDP-grade interactive tier (~5.5 fps dirty-tile delta while changing,
		// zero patch bytes while static, auto-backing off after 4 idle ticks).
		return TierSpec{
			Name:           "high",
			MaxWidth:       1280,
			Quality:        72,
			ActiveInterval: 180 * time.Millisecond,
			IdleInterval:   1400 * time.Millisecond,
		}
	case "large":
		return TierSpec{
			Name:           "large",
			MaxWidth:       1280,
			Quality:        76,
			ActiveInterval: 650 * time.Millisecond,
			IdleInterval:   1800 * time.Millisecond,
		}
	default:
		return TierSpec{
			Name:           "mini",
			MaxWidth:       480,
			Quality:        62,
			ActiveInterval: 950 * time.Millisecond,
			IdleInterval:   2200 * time.Millisecond,
		}
	}
}

type sessionEntry struct {
	key   [sha256.Size]byte
	mem   cu.MemorySession
	bytes uint64 // counted in Host.activeBytes
}

type streamKey struct {
	windowID  uint32
	displayID uint32
	tier      string
}

// EncodedPacket is one binary live-stream frame ([uint32 headerLen][JSON header][patch bytes]).
type EncodedPacket struct {
	Seq      int64
	Full     bool
	Wire     []byte
	DeltaErr bool
}

// StreamSub receives encoded preview frames for one live viewer.
type StreamSub struct {
	mu       sync.Mutex
	pending  *EncodedPacket
	needFull bool
	lastSeq  int64
	notify   chan struct{}
}

// Notify returns the channel signaled when a frame is ready to Take.
func (sub *StreamSub) Notify() <-chan struct{} { return sub.notify }

func (sub *StreamSub) deliver(pkt *EncodedPacket) {
	sub.mu.Lock()
	if sub.pending != nil && !pkt.Full {
		sub.needFull = true
		sub.mu.Unlock()
		return
	}
	sub.pending = pkt
	sub.lastSeq = pkt.Seq
	if pkt.Full {
		sub.needFull = false
	}
	sub.mu.Unlock()
	select {
	case sub.notify <- struct{}{}:
	default:
	}
}

// Take dequeues the latest pending frame, or nil if none.
func (sub *StreamSub) Take() *EncodedPacket {
	sub.mu.Lock()
	pkt := sub.pending
	sub.pending = nil
	sub.mu.Unlock()
	return pkt
}

type streamProducer struct {
	key        streamKey
	spec       TierSpec
	host       string
	by         *api.CUBy // who opened it
	mu         sync.Mutex
	subs       map[*StreamSub]struct{}
	wake       chan struct{}
	stop       chan struct{}
	stopped    bool
	last       *EncodedPacket
	frameBytes atomic.Uint64
}

// Host manages on-demand ICU execution and live preview streaming on one machine.
type Host struct {
	open        func() (cu.Backend, error)
	ready       func() bool
	IdleTimeout time.Duration

	// Missing are the rights macOS has not given Iridium here; Ask asks this computer's person for
	// rights, for by, and reports whether one was there to be asked. Both set before use.
	Missing func() []macright.Key
	Ask     func(by *api.CUBy, rights []macright.Key) bool
	asked   asked

	enabled atomic.Bool
	inputMu sync.Mutex // people's live actions, one at a time (Input); direct and lastDirect
	turns   cu.Turns   // scripts and people's actions, one at a time in each app; previews need none

	stateMu     sync.Mutex
	recent      []sessionEntry
	activeBytes uint64
	producers   map[streamKey]*streamProducer
	winPixels   map[uint32]cu.Size
	running     map[[sha256.Size]byte]bool // the sessions with a script at work
	lastTarget  string
	idleTimer   *time.Timer

	direct     *directHeld
	lastDirect directFocus
}

// New creates a Host backed by the current OS's native ICU backend (enabled by default).
func New() *Host {
	switch runtime.GOOS {
	case "darwin", "windows", "linux":
		return NewWith(cu.NewNativeBackend, cu.Supported)
	default:
		return NewWith(nil, nil)
	}
}

// NewWith creates a Host with custom backend factory and readiness check (used by tests).
func NewWith(open func() (cu.Backend, error), ready func() bool) *Host {
	h := &Host{
		open:        open,
		ready:       ready,
		IdleTimeout: DefaultIdleTimeout,
		Missing:     macright.Missing,
	}
	h.enabled.Store(true)
	return h
}

// SetEnabled turns local Computer Use on or off; turning it off immediately releases cached frames
// and stops active preview streams.
func (h *Host) SetEnabled(on bool) {
	if h == nil {
		return
	}
	prev := h.enabled.Swap(on)
	if prev && !on {
		h.Sleep()
	}
}

// Enabled reports whether Computer Use is enabled on this Host.
func (h *Host) Enabled() bool { return h != nil && h.enabled.Load() }

// Usable reports whether this Host is enabled and has a controllable native screen right now.
func (h *Host) Usable() bool {
	return h != nil && h.enabled.Load() && h.open != nil && (h.ready == nil || h.ready())
}

// Sleep immediately drops cached screenshots and stops idle timers (or active streams when disabled).
func (h *Host) Sleep() {
	if h == nil {
		return
	}
	if h.inputMu.TryLock() {
		h.releaseDirectLocked()
		h.inputMu.Unlock()
	}
	h.stateMu.Lock()
	if h.idleTimer != nil {
		h.idleTimer.Stop()
		h.idleTimer = nil
	}
	h.dropLocked()
	h.winPixels = nil
	if len(h.running) == 0 {
		h.lastTarget = ""
	}
	if !h.enabled.Load() {
		for k, p := range h.producers {
			p.mu.Lock()
			if !p.stopped {
				p.stopped = true
				close(p.stop)
			}
			p.mu.Unlock()
			delete(h.producers, k)
		}
	}
	h.stateMu.Unlock()
}

// State reports ("off"|"sleeping"|"running", activeTarget) for the Console telemetry view.
func (h *Host) State() (string, string) {
	if h == nil || !h.enabled.Load() {
		return "off", ""
	}
	h.stateMu.Lock()
	defer h.stateMu.Unlock()
	if len(h.running) > 0 || len(h.producers) > 0 || h.recordingLocked() {
		return "running", h.lastTarget
	}
	return "sleeping", ""
}

// ProducerCount returns the number of active live-stream capture producers.
func (h *Host) ProducerCount() int {
	if h == nil {
		return 0
	}
	h.stateMu.Lock()
	defer h.stateMu.Unlock()
	return len(h.producers)
}

// MemoryBytes reports the in-memory frame buffer bytes currently retained by this Host
// (cached screenshot sessions, any active script session, and live preview stream buffers).
func (h *Host) MemoryBytes() uint64 {
	if h == nil || !h.enabled.Load() {
		return 0
	}
	h.stateMu.Lock()
	defer h.stateMu.Unlock()
	total := h.activeBytes
	for i := range h.recent {
		if b := h.recent[i].mem.ImageBytes(); b > 0 {
			total += uint64(b)
		}
	}
	for _, p := range h.producers {
		total += p.frameBytes.Load()
		p.mu.Lock()
		if p.last != nil {
			total += uint64(len(p.last.Wire))
		}
		p.mu.Unlock()
	}
	return total
}

func (h *Host) armIdleLocked() {
	if h.idleTimer != nil {
		h.idleTimer.Stop()
		h.idleTimer = nil
	}
	if len(h.running) > 0 || len(h.producers) > 0 || len(h.recent) == 0 {
		return
	}
	dur := h.IdleTimeout
	if dur <= 0 {
		dur = DefaultIdleTimeout
	}
	h.idleTimer = time.AfterFunc(dur, func() {
		h.stateMu.Lock()
		h.idleTimer = nil
		if h.recordingLocked() {
			h.armIdleLocked()
		} else if len(h.running) == 0 && len(h.producers) == 0 {
			h.dropLocked()
			h.lastTarget = ""
		}
		h.stateMu.Unlock()
	})
}

// dropLocked forgets the sessions kept, and ends their recordings.
func (h *Host) dropLocked() {
	for i := range h.recent {
		h.recent[i].mem.Close()
	}
	h.recent = nil
}

// recordingLocked reports whether a session between two scripts is being recorded.
func (h *Host) recordingLocked() bool {
	return slices.ContainsFunc(h.recent, func(s sessionEntry) bool { return s.mem.Recording() })
}

func (h *Host) takeSession(key [sha256.Size]byte) sessionEntry {
	h.stateMu.Lock()
	defer h.stateMu.Unlock()
	if h.idleTimer != nil {
		h.idleTimer.Stop()
		h.idleTimer = nil
	}
	s := sessionEntry{key: key}
	for i, prev := range h.recent {
		if prev.key == key {
			s = prev
			h.recent = slices.Delete(h.recent, i, i+1)
			break
		}
	}
	s.bytes = uint64(max(s.mem.ImageBytes(), 0))
	h.activeBytes += s.bytes
	return s
}

func (h *Host) finishSession(session sessionEntry, target string) {
	const maxBytes = 128 << 20
	const maxSessions = 8
	h.stateMu.Lock()
	defer h.stateMu.Unlock()
	h.activeBytes -= session.bytes
	if target != "" {
		h.lastTarget = target
	}
	if h.enabled.Load() {
		if size := session.mem.ImageBytes(); size > 0 {
			h.recent = slices.Insert(h.recent, 0, session)
			// The latest stay, and those being recorded.
			n := 1
			older := slices.DeleteFunc(h.recent[1:], func(s sessionEntry) bool {
				b := s.mem.ImageBytes()
				if s.mem.Recording() || n < maxSessions && size+b <= maxBytes {
					n, size = n+1, size+b
					return false
				}
				s.mem.Close()
				return true
			})
			h.recent = h.recent[:1+len(older)]
		}
	} else {
		session.mem.Close()
		h.dropLocked()
	}
	h.armIdleLocked()
}

// NotifyProducers wakes any sleeping live-stream producers after a script mutates the screen.
func (h *Host) NotifyProducers() {
	if h == nil {
		return
	}
	h.stateMu.Lock()
	defer h.stateMu.Unlock()
	for _, p := range h.producers {
		select {
		case p.wake <- struct{}{}:
		default:
		}
	}
}

// begin marks the session as having a script at work, one at a time. It waits out briefly the
// end of the one before, whose caller may have gone already; false: it is still at work.
func (h *Host) begin(ctx context.Context, key [sha256.Size]byte, grace time.Duration) bool {
	for deadline := time.Now().Add(grace); ; {
		h.stateMu.Lock()
		if !h.running[key] {
			if h.running == nil {
				h.running = map[[sha256.Size]byte]bool{}
			}
			h.running[key] = true
			h.stateMu.Unlock()
			return true
		}
		h.stateMu.Unlock()
		if time.Now().After(deadline) || ctx.Err() != nil {
			return false
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (h *Host) end(key [sha256.Size]byte) {
	h.stateMu.Lock()
	defer h.stateMu.Unlock()
	delete(h.running, key)
	h.armIdleLocked()
}

// cursor is how the session's pointer looks: its caller's name and color.
func cursor(key [sha256.Size]byte, by *api.CUBy) cu.Cursor {
	c := cu.Cursor{ID: hex.EncodeToString(key[:8])}
	if by == nil {
		return c
	}
	c.Name = by.Name
	// The page's --tag-* by day (web/src/styles.css).
	c.Color = map[api.Color]uint32{
		api.ColorRed: 0xE94646, api.ColorOrange: 0xEC7C0E, api.ColorYellow: 0xE3B831,
		api.ColorGreen: 0x33AC5A, api.ColorBlue: 0x2389E2, api.ColorPurple: 0x9860D0,
	}[by.Color]
	if v, err := strconv.ParseUint(strings.TrimPrefix(string(by.Color), "#"), 16, 24); err == nil && len(by.Color) == 7 {
		c.Color = uint32(v)
	}
	return c
}

// Run executes one CU script. Those of different sessions run side by side, an app taking one
// of them at a time (cu.Turns).
func (h *Host) Run(ctx context.Context, key [sha256.Size]byte, dir string, req api.CURun) (api.CUResult, error) {
	if !h.Enabled() {
		return api.CUResult{}, ErrDisabled
	}
	if h.open == nil {
		return api.CUResult{Error: "native cu unavailable on " + runtime.GOOS}, nil
	}
	if !h.begin(ctx, key, 350*time.Millisecond) {
		return api.CUResult{}, ErrBusy
	}
	defer h.end(key)

	backend, err := h.open()
	if err != nil {
		return api.CUResult{Error: h.reason(req.By, err.Error())}, nil
	}
	if closer, ok := backend.(io.Closer); ok {
		defer closer.Close()
	}
	session := h.takeSession(key)
	var target string
	defer func() { h.finishSession(session, target) }()

	eng, err := cu.NewEngine(backend, cu.Options{
		Memory: &session.mem, SessionDir: dir, Format: req.Format,
		MaxWidth: req.MaxWidth, Quality: req.Quality, KeepRaw: req.Raw,
		NoZones: req.NoZones, NoOverlay: req.NoOverlay, Force: req.Force,
		Cursor: cursor(key, req.By), Turns: &h.turns, Open: h.open,
	})
	if err != nil {
		return api.CUResult{}, err
	}
	run, err := cucli.RunScript(ctx, eng, strings.NewReader(req.Script), false, false)
	if err != nil {
		return api.CUResult{}, err
	}
	if run.Total == 0 {
		return api.CUResult{}, errors.New("empty cu script")
	}
	out := api.CUResult{OK: run.StoppedReason == "", Text: run.Text(), Error: run.StoppedReason, HostOS: runtime.GOOS}
	for _, step := range run.Steps {
		if step.Error != "" {
			out.Error = h.reason(req.By, step.Error)
		}
		if step.Changed != nil && (out.Changed == nil || *step.Changed) {
			out.Changed = step.Changed
		}
	}
	if snap, ok := session.mem.Snapshot(); ok {
		target = TargetLabel(snap.Window, snap.Display)
		out.Target = target
		if snap.Window != nil {
			out.WindowID = snap.Window.ID
			if snap.Window.PixelW > 0 && snap.Window.PixelH > 0 {
				h.recordWinPixels(snap.Window.ID, snap.Window.PixelW, snap.Window.PixelH)
			}
		}
		out.DisplayID = snap.Display.ID
		if snap.LastAction != nil {
			out.ActionOp = snap.LastAction.Op
			if snap.LastAction.OutPt != nil && snap.OutSize.W > 0 && snap.OutSize.H > 0 {
				out.ActionX = float64(snap.LastAction.OutPt.X) / float64(snap.OutSize.W)
				out.ActionY = float64(snap.LastAction.OutPt.Y) / float64(snap.OutSize.H)
				out.ActionHasPt = true
			}
		}
	}
	if film := eng.Recording(); film != nil {
		out.VideoBase64 = base64.StdEncoding.EncodeToString(film.Video)
	}
	frame := eng.Frame()
	if len(frame.Marked) != 0 {
		out.MIME = http.DetectContentType(frame.Marked)
		out.MarkedBase64 = base64.StdEncoding.EncodeToString(frame.Marked)
		out.RawBase64 = base64.StdEncoding.EncodeToString(frame.Raw)
		out.OutW, out.OutH = frame.Size.W, frame.Size.H
		out.Marks = make([]api.CUMark, len(frame.Marks))
		for i, mark := range frame.Marks {
			out.Marks[i] = api.CUMark{
				ID: mark.ID, Label: mark.Label, Zone: mark.Zone,
				Box: api.CUBox(mark.Box), Center: api.CUPoint(mark.Center),
			}
		}
	}
	return out, nil
}

// EncodePacket serializes one CUStreamHeader and its raw patch slices into the
// binary wire format: [uint32 big-endian headerLen][JSON header][raw patch bytes...].
func EncodePacket(hdr api.CUStreamHeader, patches ...cu.DeltaPatch) ([]byte, error) {
	if len(patches) > 0 {
		hdr.Patches = make([]api.CUStreamPatch, len(patches))
		total := 0
		for i, p := range patches {
			hdr.Patches[i] = api.CUStreamPatch{X: p.X, Y: p.Y, W: p.W, H: p.H, Len: len(p.Data)}
			total += len(p.Data)
		}
		hdr.Bytes = total
	}
	meta, err := json.Marshal(hdr)
	if err != nil {
		return nil, err
	}
	totalLen := 4 + len(meta) + hdr.Bytes
	buf := make([]byte, totalLen)
	binary.BigEndian.PutUint32(buf[:4], uint32(len(meta)))
	copy(buf[4:4+len(meta)], meta)
	off := 4 + len(meta)
	for _, p := range patches {
		copy(buf[off:off+len(p.Data)], p.Data)
		off += len(p.Data)
	}
	return buf, nil
}

// Subscribe attaches a live preview viewer to windowID and/or displayID (0 = primary display).
func (h *Host) Subscribe(hostName string, windowID, displayID uint32, spec TierSpec, by *api.CUBy) (*StreamSub, func()) {
	sub := &StreamSub{
		needFull: true,
		notify:   make(chan struct{}, 1),
	}
	key := streamKey{windowID: windowID, displayID: displayID, tier: spec.Name}

	h.stateMu.Lock()
	if h.idleTimer != nil {
		h.idleTimer.Stop()
		h.idleTimer = nil
	}
	if h.producers == nil {
		h.producers = map[streamKey]*streamProducer{}
	}
	prod := h.producers[key]
	if prod == nil {
		prod = &streamProducer{
			key:  key,
			spec: spec,
			host: hostName,
			by:   by,
			subs: map[*StreamSub]struct{}{},
			wake: make(chan struct{}, 1),
			stop: make(chan struct{}),
		}
		h.producers[key] = prod
		go h.runStreamProducer(prod)
	}
	prod.mu.Lock()
	prod.subs[sub] = struct{}{}
	cachedFull := prod.last
	prod.mu.Unlock()
	h.stateMu.Unlock()

	if cachedFull != nil {
		sub.deliver(cachedFull)
	}
	select {
	case prod.wake <- struct{}{}:
	default:
	}

	unsub := func() {
		h.stateMu.Lock()
		prod.mu.Lock()
		delete(prod.subs, sub)
		empty := len(prod.subs) == 0 && !prod.stopped
		if empty {
			prod.stopped = true
			close(prod.stop)
			if h.producers[key] == prod {
				delete(h.producers, key)
			}
		}
		prod.mu.Unlock()
		h.armIdleLocked()
		h.stateMu.Unlock()
	}
	return sub, unsub
}

func (h *Host) runStreamProducer(prod *streamProducer) {
	open := h.open
	if open == nil {
		return
	}
	defer prod.frameBytes.Store(0)
	var backend cu.Backend
	closeBackend := func() {
		if closer, ok := backend.(io.Closer); ok {
			_ = closer.Close()
		}
		backend = nil
	}
	defer closeBackend()

	var (
		prevRGBA   *image.RGBA
		prevWinID  uint32
		prevDispID uint32
		seq        int64
		idleTicks  int
		lastEmit   time.Time
		interval   = prod.spec.ActiveInterval
	)
	timer := time.NewTimer(0)
	defer timer.Stop()

	for {
		select {
		case <-prod.stop:
			return
		case <-prod.wake:
			idleTicks = 0
			interval = prod.spec.ActiveInterval
		case <-timer.C:
		}

		if !h.Enabled() {
			return
		}

		if backend == nil {
			b, err := open()
			if err != nil {
				h.broadcastError(prod, &seq, h.reason(prod.by, err.Error()))
				timer.Reset(2 * time.Second)
				continue
			}
			backend = b
		}

		capCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		rawImg, targetName, actualWinID, actualDispID, capErr := captureLiveTarget(capCtx, backend, prod.key.windowID, prod.key.displayID)
		cancel()

		if capErr != nil {
			closeBackend()
			h.broadcastError(prod, &seq, h.reason(prod.by, capErr.Error()))
			timer.Reset(2 * time.Second)
			continue
		}

		if targetName != "" {
			h.stateMu.Lock()
			h.lastTarget = targetName
			if actualWinID != 0 && rawImg != nil {
				b := rawImg.Bounds()
				if b.Dx() > 0 && b.Dy() > 0 {
					if h.winPixels == nil {
						h.winPixels = map[uint32]cu.Size{}
					}
					h.winPixels[actualWinID] = cu.Size{W: b.Dx(), H: b.Dy()}
				}
			}
			h.stateMu.Unlock()
		}

		currRGBA := cu.EncodePreviewRGBA(rawImg, prod.spec.MaxWidth)
		anyNeedFull := prod.anySubscriberNeedsFull()
		forceFull := prevRGBA == nil || actualWinID != prevWinID || actualDispID != prevDispID
		delta, err := cu.EncodeDeltaFrame(prevRGBA, currRGBA, prod.spec.Quality, forceFull)
		if err != nil {
			timer.Reset(interval)
			continue
		}

		now := time.Now()
		if !delta.Changed {
			if anyNeedFull {
				full, ferr := cu.EncodeDeltaFrame(nil, currRGBA, prod.spec.Quality, true)
				if ferr == nil && full.Changed {
					seq++
					pkt, perr := buildStreamPacket(seq, full, prod.host, targetName, actualWinID, actualDispID, 0)
					if perr == nil {
						prod.deliverToNeedFull(pkt)
					}
				}
			}
			idleTicks++
			if idleTicks >= idleBackoffTicks {
				interval = prod.spec.IdleInterval
			}
			timer.Reset(interval)
			continue
		}

		idleTicks = 0
		interval = prod.spec.ActiveInterval
		fps := 0.0
		if !lastEmit.IsZero() {
			if dt := now.Sub(lastEmit).Seconds(); dt > 0.05 {
				fps = 1.0 / dt
			}
		}
		lastEmit = now
		seq++

		deltaPkt, err := buildStreamPacket(seq, delta, prod.host, targetName, actualWinID, actualDispID, fps)
		if err != nil {
			timer.Reset(interval)
			continue
		}

		var fullPkt *EncodedPacket
		if delta.Full {
			fullPkt = deltaPkt
		} else if anyNeedFull {
			if full, ferr := cu.EncodeDeltaFrame(nil, currRGBA, prod.spec.Quality, true); ferr == nil && full.Changed {
				fullPkt, _ = buildStreamPacket(seq, full, prod.host, targetName, actualWinID, actualDispID, fps)
			}
		}

		prod.broadcast(deltaPkt, fullPkt)
		prevRGBA = currRGBA
		if currRGBA != nil {
			prod.frameBytes.Store(uint64(len(currRGBA.Pix)))
		}
		prevWinID = actualWinID
		prevDispID = actualDispID
		timer.Reset(interval)
	}
}

func buildStreamPacket(seq int64, f cu.DeltaFrame, host, target string, winID, dispID uint32, fps float64) (*EncodedPacket, error) {
	kind := "patch"
	if f.Full {
		kind = "full"
	}
	wire, err := EncodePacket(api.CUStreamHeader{
		Seq:       seq,
		Kind:      kind,
		MIME:      f.MIME,
		W:         f.W,
		H:         f.H,
		Host:      host,
		OS:        runtime.GOOS,
		Target:    target,
		WindowID:  winID,
		DisplayID: dispID,
		FPS:       fps,
	}, f.Patches...)
	if err != nil {
		return nil, err
	}
	return &EncodedPacket{Seq: seq, Full: f.Full, Wire: wire}, nil
}

func (p *streamProducer) anySubscriberNeedsFull() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for sub := range p.subs {
		sub.mu.Lock()
		need := sub.needFull
		sub.mu.Unlock()
		if need {
			return true
		}
	}
	return false
}

func (p *streamProducer) deliverToNeedFull(fullPkt *EncodedPacket) {
	p.mu.Lock()
	p.last = fullPkt
	for sub := range p.subs {
		sub.mu.Lock()
		need := sub.needFull
		sub.mu.Unlock()
		if need {
			sub.deliver(fullPkt)
		}
	}
	p.mu.Unlock()
}

func (p *streamProducer) broadcast(deltaPkt, fullPkt *EncodedPacket) {
	p.mu.Lock()
	if fullPkt != nil {
		p.last = fullPkt
	} else {
		// Invalidate the cached full frame once a delta patch advances the screen
		// past it; late-joining subscribers keep needFull=true and receive an
		// up-to-date full frame on the woken next tick.
		p.last = nil
	}
	for sub := range p.subs {
		sub.mu.Lock()
		need := sub.needFull
		sub.mu.Unlock()
		if need && fullPkt != nil {
			sub.deliver(fullPkt)
		} else if !need {
			sub.deliver(deltaPkt)
		}
	}
	p.mu.Unlock()
}

func (h *Host) broadcastError(prod *streamProducer, seq *int64, msg string) {
	*seq++
	wire, err := EncodePacket(api.CUStreamHeader{
		Seq:   *seq,
		Kind:  "error",
		Host:  prod.host,
		OS:    runtime.GOOS,
		Error: msg,
	})
	if err != nil {
		return
	}
	pkt := &EncodedPacket{Seq: *seq, Full: true, Wire: wire, DeltaErr: true}
	prod.mu.Lock()
	for sub := range prod.subs {
		sub.deliver(pkt)
	}
	prod.mu.Unlock()
}

func findWindowByID(wins []cu.Window, id uint32) *cu.Window {
	for i := range wins {
		if wins[i].ID == id {
			w := wins[i]
			return &w
		}
	}
	return nil
}

// resolveTarget resolves windowID (checking onscreen Windows first, then AllWindows for windows on
// other Spaces/desktops) and displayID. When a window is found, its actual containing display
// takes precedence over any cached displayID so moved windows keep accurate coordinates; displayID
// applies when no window is found (falling back to the main display).
// Shared by live preview capture and interactive direct input so both resolve identical targets.
func resolveTarget(backend cu.Backend, windowID, displayID uint32) (*cu.Window, cu.Display, error) {
	displays, err := backend.Displays()
	if err != nil {
		return nil, cu.Display{}, err
	}
	if len(displays) == 0 {
		return nil, cu.Display{}, errors.New("no display available")
	}
	disp := displays[0]
	for _, d := range displays {
		if d.Main {
			disp = d
			break
		}
	}
	if displayID != 0 {
		for _, d := range displays {
			if d.ID == displayID {
				disp = d
				break
			}
		}
	}
	if windowID != 0 {
		if wb, ok := backend.(cu.WindowBackend); ok {
			var found *cu.Window
			if wins, werr := wb.Windows(); werr == nil {
				found = findWindowByID(wins, windowID)
			}
			if found == nil {
				if awb, ok := backend.(interface{ AllWindows() ([]cu.Window, error) }); ok {
					if all, aerr := awb.AllWindows(); aerr == nil {
						found = findWindowByID(all, windowID)
					}
				}
			}
			if found != nil {
				cx := found.OriginX + found.LogicalW/2
				cy := found.OriginY + found.LogicalH/2
				for _, d := range displays {
					if cx >= d.OriginX && cx < d.OriginX+d.LogicalW && cy >= d.OriginY && cy < d.OriginY+d.LogicalH {
						disp = d
						break
					}
				}
				return found, disp, nil
			}
		}
	}
	return nil, disp, nil
}

func captureLiveTarget(ctx context.Context, backend cu.Backend, windowID, displayID uint32) (image.Image, string, uint32, uint32, error) {
	win, disp, err := resolveTarget(backend, windowID, displayID)
	if err != nil {
		return nil, "", 0, 0, err
	}
	if win != nil {
		if wb, ok := backend.(cu.WindowBackend); ok {
			if img, cerr := wb.CaptureWindow(ctx, *win); cerr == nil && img != nil {
				return img, TargetLabel(win, disp), win.ID, disp.ID, nil
			}
		}
	}
	img, err := backend.Capture(ctx, disp)
	if err != nil {
		return nil, "", 0, 0, err
	}
	return img, TargetLabel(nil, disp), 0, disp.ID, nil
}

// TargetLabel formats a short human-readable window or display name.
func TargetLabel(w *cu.Window, d cu.Display) string {
	if w != nil {
		app := strings.TrimSpace(w.App)
		title := strings.TrimSpace(w.Title)
		if app != "" && title != "" && !strings.EqualFold(app, title) {
			return truncateRunes(app+" "+title, 48)
		}
		if title != "" {
			return truncateRunes(title, 48)
		}
		if app != "" {
			return truncateRunes(app, 48)
		}
	}
	if d.Index > 0 {
		return fmt.Sprintf("Display %d", d.Index+1)
	}
	return "Desktop"
}

func truncateRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max-1]) + "…"
}
