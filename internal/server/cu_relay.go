package server

import (
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/cuhost"
	"github.com/kumoSleeping/iridium/internal/fault"
	serverlink "github.com/kumoSleeping/iridium/internal/link"
)

const (
	cuRelayMaxHeaderBytes = 1 << 20
	cuRelayMaxBodyBytes   = 16 << 20
	cuRelayMaxDeltas      = 16
	cuRelayMaxDeltaBytes  = 512 << 10
	cuRelaySubQueueMax    = 16
	cuRelayResyncMin      = 500 * time.Millisecond
	cuRelayErrorBodyLimit = 64 << 10
)

type cuRelayKey struct {
	nodeID    string
	loginKey  string
	computer  string
	channel   string
	windowID  uint32
	displayID uint32
	tier      string
}

type cuRelayPacket struct {
	kind string
	wire []byte
}

type cuRelaySub struct {
	mu       sync.Mutex
	queue    [][]byte
	needFull bool
	closed   bool
	notify   chan struct{}
}

func newCURelaySub() *cuRelaySub {
	return &cuRelaySub{notify: make(chan struct{}, 1)}
}

func (sub *cuRelaySub) signal() {
	select {
	case sub.notify <- struct{}{}:
	default:
	}
}

// push enqueues one complete binary frame without splitting packets.
// Returns true if a non-full frame had to be dropped so the relay can resync.
func (sub *cuRelaySub) push(pkt cuRelayPacket) (dropped bool) {
	sub.mu.Lock()
	if sub.closed {
		sub.mu.Unlock()
		return false
	}
	if pkt.kind == "full" {
		sub.queue = append(sub.queue[:0], pkt.wire)
		sub.needFull = false
		sub.mu.Unlock()
		sub.signal()
		return false
	}
	if sub.needFull && pkt.kind == "patch" {
		sub.mu.Unlock()
		return false
	}
	if len(sub.queue) >= cuRelaySubQueueMax {
		sub.queue = sub.queue[:0]
		sub.needFull = true
		sub.mu.Unlock()
		return true
	}
	sub.queue = append(sub.queue, pkt.wire)
	sub.mu.Unlock()
	sub.signal()
	return false
}

func (sub *cuRelaySub) take() [][]byte {
	sub.mu.Lock()
	if len(sub.queue) == 0 {
		sub.mu.Unlock()
		return nil
	}
	out := make([][]byte, len(sub.queue))
	copy(out, sub.queue)
	sub.queue = sub.queue[:0]
	sub.mu.Unlock()
	return out
}

func (sub *cuRelaySub) close() {
	sub.mu.Lock()
	sub.closed = true
	sub.mu.Unlock()
	sub.signal()
}

type cuRelay struct {
	key    cuRelayKey
	owner  *cuLive
	srv    *Server
	linkID string
	as     serverlink.Login
	query  url.Values

	readyOnce sync.Once
	ready     chan struct{}
	errStatus int
	errType   string
	errBody   []byte
	errKind   *fault.Kind
	errMsg    string

	mu            sync.Mutex
	subs          map[*cuRelaySub]struct{}
	baseFull      []byte
	deltas        [][]byte
	deltaBytes    int
	deltaOverflow bool
	stopped       bool
	stopFn        context.CancelFunc
	attemptCancel context.CancelFunc
	resyncFlag    bool
	lastResync    time.Time
	resyncCh      chan struct{}
}

func (r *cuRelay) markReadyOK() {
	r.readyOnce.Do(func() { close(r.ready) })
}

func (r *cuRelay) markReadyErr(status int, contentType string, body []byte) {
	r.readyOnce.Do(func() {
		r.errStatus = status
		r.errType = contentType
		r.errBody = body
		close(r.ready)
	})
}

// markReadyFault: it does not start, for cause kind.
func (r *cuRelay) markReadyFault(kind *fault.Kind, msg string) {
	r.readyOnce.Do(func() {
		r.errKind, r.errMsg, r.errStatus = kind, msg, kind.Status
		close(r.ready)
	})
}

func (r *cuRelay) requestResyncLocked() {
	if r.stopped {
		return
	}
	now := time.Now()
	if !r.lastResync.IsZero() && now.Sub(r.lastResync) < cuRelayResyncMin {
		return
	}
	r.lastResync = now
	r.resyncFlag = true
	if r.attemptCancel != nil {
		r.attemptCancel()
	}
	select {
	case r.resyncCh <- struct{}{}:
	default:
	}
}

func (r *cuRelay) requestResync() {
	r.mu.Lock()
	r.requestResyncLocked()
	r.mu.Unlock()
}

func (r *cuRelay) consumeResync() bool {
	r.mu.Lock()
	v := r.resyncFlag
	r.resyncFlag = false
	r.mu.Unlock()
	return v
}

func (r *cuRelay) attach(sub *cuRelaySub) bool {
	var replay []cuRelayPacket
	needResync := false

	r.mu.Lock()
	if r.stopped {
		r.mu.Unlock()
		return false
	}
	r.subs[sub] = struct{}{}
	if len(r.baseFull) > 0 {
		if !r.deltaOverflow {
			replay = make([]cuRelayPacket, 0, 1+len(r.deltas))
			replay = append(replay, cuRelayPacket{kind: "full", wire: r.baseFull})
			for _, d := range r.deltas {
				replay = append(replay, cuRelayPacket{kind: "patch", wire: d})
			}
		} else {
			sub.mu.Lock()
			sub.needFull = true
			sub.mu.Unlock()
			needResync = true
		}
	}
	r.mu.Unlock()

	for _, pkt := range replay {
		sub.push(pkt)
	}
	if needResync {
		r.requestResync()
	}
	return true
}

func (r *cuRelay) detach(sub *cuRelaySub) {
	r.owner.mu.Lock()
	r.mu.Lock()
	delete(r.subs, sub)
	empty := len(r.subs) == 0 && !r.stopped
	var stopFn, attemptCancel context.CancelFunc
	if empty {
		r.stopped = true
		stopFn = r.stopFn
		attemptCancel = r.attemptCancel
		if r.owner.relays[r.key] == r {
			delete(r.owner.relays, r.key)
		}
	}
	r.mu.Unlock()
	r.owner.mu.Unlock()

	sub.close()
	if attemptCancel != nil {
		attemptCancel()
	}
	if stopFn != nil {
		stopFn()
	}
}

func (r *cuRelay) broadcast(pkt cuRelayPacket) {
	if pkt.kind == "keepalive" {
		return
	}
	r.mu.Lock()
	switch pkt.kind {
	case "full":
		r.baseFull = pkt.wire
		r.deltas = nil
		r.deltaBytes = 0
		r.deltaOverflow = false
	case "patch":
		if len(r.baseFull) > 0 && !r.deltaOverflow {
			if len(r.deltas) < cuRelayMaxDeltas && r.deltaBytes+len(pkt.wire) <= cuRelayMaxDeltaBytes {
				r.deltas = append(r.deltas, pkt.wire)
				r.deltaBytes += len(pkt.wire)
			} else {
				r.deltaOverflow = true
				r.deltas = nil
				r.deltaBytes = 0
			}
		}
	}
	subs := make([]*cuRelaySub, 0, len(r.subs))
	for sub := range r.subs {
		subs = append(subs, sub)
	}
	r.mu.Unlock()

	needResync := false
	for _, sub := range subs {
		if sub.push(pkt) {
			needResync = true
		}
	}
	if needResync {
		r.requestResync()
	}
}

func (r *cuRelay) closeAll(errMsg string) {
	if errMsg != "" {
		if wireBytes, err := cuhost.EncodePacket(api.CUStreamHeader{
			Kind:  "error",
			Error: errMsg,
		}); err == nil {
			r.broadcast(cuRelayPacket{kind: "error", wire: wireBytes})
		}
	}
	r.owner.mu.Lock()
	r.mu.Lock()
	r.stopped = true
	if r.owner.relays[r.key] == r {
		delete(r.owner.relays, r.key)
	}
	subs := make([]*cuRelaySub, 0, len(r.subs))
	for sub := range r.subs {
		subs = append(subs, sub)
	}
	clear(r.subs)
	r.mu.Unlock()
	r.owner.mu.Unlock()

	for _, sub := range subs {
		sub.close()
	}
}

func (l *cuLive) relayCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.relays)
}

func (l *cuLive) subscribeRelay(s *Server, key cuRelayKey, linkID string, as serverlink.Login, query url.Values) (*cuRelay, *cuRelaySub) {
	for {
		sub := newCURelaySub()
		l.mu.Lock()
		l.ensureInitLocked()
		r := l.relays[key]
		if r == nil {
			ctx, cancel := context.WithCancel(context.Background())
			r = &cuRelay{
				key:      key,
				owner:    l,
				srv:      s,
				linkID:   linkID,
				as:       as,
				query:    query,
				ready:    make(chan struct{}),
				subs:     map[*cuRelaySub]struct{}{},
				stopFn:   cancel,
				resyncCh: make(chan struct{}, 1),
			}
			l.relays[key] = r
			go r.run(ctx)
		}
		l.mu.Unlock()

		if r.attach(sub) {
			return r, sub
		}
		// Relay closed between lookup and attach; retry with a fresh relay.
	}
}

func (r *cuRelay) run(ctx context.Context) {
	defer r.closeAll("")
	path := "/v1/internal/cu/stream"
	if q := r.query.Encode(); q != "" {
		path += "?" + q
	}

	first := true
	backoff := 500 * time.Millisecond

	for {
		if ctx.Err() != nil {
			r.markReadyFault(fault.Ended, errOffline.Error())
			return
		}
		if r.srv.linkc == nil {
			if first {
				r.markReadyFault(fault.NoSuchNode, errNoNode.Error())
				return
			}
			r.closeAll(errNoNode.Error())
			return
		}

		attemptCtx, attemptCancel := context.WithCancel(ctx)
		r.mu.Lock()
		if r.stopped {
			r.mu.Unlock()
			attemptCancel()
			return
		}
		r.attemptCancel = attemptCancel
		r.resyncFlag = false
		r.mu.Unlock()

		req, err := http.NewRequestWithContext(attemptCtx, http.MethodGet, path, http.NoBody)
		if err != nil {
			attemptCancel()
			if first {
				r.markReadyFault(fault.Internal, err.Error())
				return
			}
			r.closeAll(err.Error())
			return
		}

		resp, err := r.srv.linkc.Send(attemptCtx, r.linkID, &r.as, req)
		if err != nil {
			attemptCancel()
			if ctx.Err() != nil {
				r.markReadyFault(fault.Ended, err.Error())
				return
			}
			if r.consumeResync() {
				continue
			}
			if first {
				if errors.Is(err, serverlink.ErrOffline) {
					down := r.srv.nodeDown(r.key.nodeID)
					r.markReadyFault(fault.Of(down), down.Error())
				} else {
					r.markReadyFault(fault.Upstream, err.Error())
				}
				return
			}
			r.broadcastError(err.Error())
			if !waitBackoff(ctx, r.resyncCh, backoff) {
				return
			}
			backoff = min(backoff*2, 4*time.Second)
			continue
		}

		if resp.StatusCode != http.StatusOK {
			status := resp.StatusCode
			if status == http.StatusUnauthorized {
				status = http.StatusForbidden
			}
			ct := cmp.Or(resp.Header.Get("Content-Type"), "application/json")
			body, _ := io.ReadAll(io.LimitReader(resp.Body, cuRelayErrorBodyLimit))
			_ = resp.Body.Close()
			attemptCancel()

			if first {
				r.markReadyErr(status, ct, body)
				return
			}
			msg := strings.TrimSpace(string(body))
			if msg == "" {
				msg = http.StatusText(status)
			}
			if status == http.StatusForbidden || status == http.StatusNotFound || status == http.StatusNotImplemented {
				r.closeAll(msg)
				return
			}
			r.broadcastError(msg)
			if !waitBackoff(ctx, r.resyncCh, backoff) {
				return
			}
			backoff = min(backoff*2, 4*time.Second)
			continue
		}

		first = false
		backoff = 500 * time.Millisecond
		r.markReadyOK()

		var parser cuPacketParser
		buf := make([]byte, 32*1024)
		for {
			n, rerr := resp.Body.Read(buf)
			if n > 0 {
				pkts, perr := parser.push(buf[:n])
				if perr != nil {
					r.broadcastError(perr.Error())
					break
				}
				for _, pkt := range pkts {
					r.broadcast(pkt)
				}
			}
			if rerr != nil {
				break
			}
		}
		_ = resp.Body.Close()
		attemptCancel()

		if ctx.Err() != nil {
			return
		}
		if r.consumeResync() {
			continue
		}
		if !waitBackoff(ctx, r.resyncCh, backoff) {
			return
		}
		backoff = min(backoff*2, 4*time.Second)
	}
}

func (r *cuRelay) broadcastError(msg string) {
	if msg == "" {
		return
	}
	if wireBytes, err := cuhost.EncodePacket(api.CUStreamHeader{
		Kind:  "error",
		Error: msg,
	}); err == nil {
		r.broadcast(cuRelayPacket{kind: "error", wire: wireBytes})
	}
}

func waitBackoff(ctx context.Context, resync <-chan struct{}, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-resync:
		return true
	case <-t.C:
		return true
	}
}

func cuLoginKey(as serverlink.Login) string {
	return strings.Join([]string{
		as.ID,
		as.For,
		fmt.Sprint(as.Limited),
		strings.Join(as.Holders, " "),
		strings.Join(as.Hops, ","),
	}, "\x00")
}

func (s *Server) serveLinkedCUStream(
	w http.ResponseWriter,
	r *http.Request,
	c caller,
	appID string,
	query url.Values,
) {
	if s.linkc == nil {
		placeError(w, errNoNode)
		return
	}
	linkID, linked := s.linkc.Of(appID)
	if !linked {
		placeError(w, errNoNode)
		return
	}
	as := s.linkLogin(c, appID)
	var winID uint32
	if raw := query.Get("window"); raw != "" {
		var parsed uint64
		_, _ = fmt.Sscanf(raw, "%d", &parsed)
		winID = uint32(parsed)
	}
	var dispID uint32
	if raw := query.Get("display"); raw != "" {
		var parsed uint64
		_, _ = fmt.Sscanf(raw, "%d", &parsed)
		dispID = uint32(parsed)
	}
	key := cuRelayKey{
		nodeID:    appID,
		loginKey:  cuLoginKey(as),
		computer:  query.Get("computer"),
		channel:   query.Get("channel"),
		windowID:  winID,
		displayID: dispID,
		tier:      query.Get("tier"),
	}

	relay, sub := s.cu.live.subscribeRelay(s, key, linkID, as, query)
	defer relay.detach(sub)

	select {
	case <-r.Context().Done():
		return
	case <-relay.ready:
	}

	if relay.errStatus != 0 {
		if relay.errKind != nil {
			refuse(w, relay.errKind, relay.errMsg)
			return
		}
		w.Header().Set("Content-Type", cmp.Or(relay.errType, "application/json"))
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(relay.errStatus)
		_, _ = w.Write(relay.errBody)
		return
	}

	s.beginCUStreamHeaders(w)

	fl, _ := w.(http.Flusher)
	keepalive := time.NewTicker(cuhost.StreamKeepalive)
	defer keepalive.Stop()
	keepaliveWire, _ := cuhost.EncodePacket(api.CUStreamHeader{Kind: "keepalive"})

	for {
		select {
		case <-r.Context().Done():
			return
		case <-sub.notify:
			pkts := sub.take()
			for _, raw := range pkts {
				if _, err := w.Write(raw); err != nil {
					return
				}
				if fl != nil {
					fl.Flush()
				}
			}
			sub.mu.Lock()
			closed := sub.closed
			sub.mu.Unlock()
			if closed {
				return
			}
		case <-keepalive.C:
			if len(keepaliveWire) > 0 {
				if _, err := w.Write(keepaliveWire); err != nil {
					return
				}
				if fl != nil {
					fl.Flush()
				}
			}
		}
	}
}

type cuPacketParser struct {
	buf []byte
}

func (p *cuPacketParser) push(chunk []byte) ([]cuRelayPacket, error) {
	if len(chunk) == 0 {
		return nil, nil
	}
	p.buf = append(p.buf, chunk...)
	var out []cuRelayPacket
	off := 0
	for len(p.buf)-off >= 4 {
		hdrLen := int(binary.BigEndian.Uint32(p.buf[off : off+4]))
		if hdrLen <= 0 || hdrLen > cuRelayMaxHeaderBytes {
			return nil, fmt.Errorf("invalid cu stream header length: %d", hdrLen)
		}
		if len(p.buf)-off < 4+hdrLen {
			break
		}
		var meta struct {
			Kind    string `json:"kind"`
			Patches []struct {
				Len int `json:"len"`
			} `json:"patches"`
		}
		if err := json.Unmarshal(p.buf[off+4:off+4+hdrLen], &meta); err != nil {
			return nil, fmt.Errorf("invalid cu stream header: %w", err)
		}
		var payloadLen int64
		for _, patch := range meta.Patches {
			if patch.Len < 0 || patch.Len > cuRelayMaxBodyBytes {
				return nil, fmt.Errorf("invalid cu patch length: %d", patch.Len)
			}
			payloadLen += int64(patch.Len)
			if payloadLen > cuRelayMaxBodyBytes {
				return nil, fmt.Errorf("cu packet payload too large: %d", payloadLen)
			}
		}
		packetLen := 4 + hdrLen + int(payloadLen)
		if len(p.buf)-off < packetLen {
			break
		}
		wireBytes := bytes.Clone(p.buf[off : off+packetLen])
		out = append(out, cuRelayPacket{kind: meta.Kind, wire: wireBytes})
		off += packetLen
	}
	if off > 0 {
		rem := copy(p.buf, p.buf[off:])
		p.buf = p.buf[:rem]
	}
	return out, nil
}
