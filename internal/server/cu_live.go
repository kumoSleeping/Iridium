package server

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kumoSleeping/iridium/internal/access"
	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/cuhost"
	"github.com/kumoSleeping/iridium/internal/fault"
	"github.com/kumoSleeping/iridium/internal/place"
	"github.com/kumoSleeping/iridium/internal/remote"
	"github.com/kumoSleeping/iridium/internal/remote/wire"
	"github.com/kumoSleeping/iridium/internal/store"
)

const (
	cuMaxActionsPerChannel = 24
	cuCapProbeTimeout      = 2 * time.Second
	cuCapCacheTTL          = 15 * time.Second
	cuCapResponseLimit     = 4096
)

type cuCapCacheEntry struct {
	cap api.CUCap
	at  time.Time
}

// cuChannelRecord retains lightweight ICU activity metadata for one channel.
// Live preview frames always come from the real-time capture stream, never from
// cached marked ICU tool screenshots.
type cuChannelRecord struct {
	state api.CULiveState
}

// cuLive manages per-channel ICU activity state, cached Link capability probes,
// and shared relay streams for linked hosts. Live preview capture producers live
// on cuhost.Host so Server and Executor share identical dirty-tile streaming.
type cuLive struct {
	mu       sync.Mutex
	channels map[string]*cuChannelRecord
	capCache map[string]cuCapCacheEntry
	relays   map[cuRelayKey]*cuRelay
}

func (l *cuLive) ensureInitLocked() {
	if l.channels == nil {
		l.channels = map[string]*cuChannelRecord{}
	}
	if l.capCache == nil {
		l.capCache = map[string]cuCapCacheEntry{}
	}
	if l.relays == nil {
		l.relays = map[cuRelayKey]*cuRelay{}
	}
}

func (l *cuLive) cachedLinkCUSupported(nodeID string) (supported bool, known bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	ent, ok := l.capCache[nodeID]
	if !ok || time.Since(ent.at) > cuCapCacheTTL {
		return false, false
	}
	return ent.cap.Supported, true
}

func (l *cuLive) setLinkCUCap(nodeID string, cap api.CUCap) {
	l.mu.Lock()
	l.ensureInitLocked()
	l.capCache[nodeID] = cuCapCacheEntry{cap: cap, at: time.Now()}
	l.mu.Unlock()
}

func (l *cuLive) getLinkCUCap(nodeID string) (api.CUCap, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	ent, ok := l.capCache[nodeID]
	if !ok || time.Since(ent.at) > cuCapCacheTTL {
		return api.CUCap{}, false
	}
	return ent.cap, true
}

func (l *cuLive) dropLinkCUCap(nodeID string) {
	l.mu.Lock()
	delete(l.capCache, nodeID)
	l.mu.Unlock()
}

func (l *cuLive) channelSnapshot(ch string) (api.CULiveState, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	rec := l.channels[ch]
	if rec == nil {
		return api.CULiveState{}, false
	}
	st := rec.state
	st.Actions = slices.Clone(st.Actions)
	return st, true
}

func truncateRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max-1]) + "…"
}

func summarizeCUScript(script string) (op string, summary string) {
	var lines []string
	for _, raw := range strings.Split(script, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		return "cu", "cu"
	}
	picked := lines[len(lines)-1]
	for i := len(lines) - 1; i >= 0; i-- {
		fields := strings.Fields(lines[i])
		if len(fields) == 0 {
			continue
		}
		cmd := strings.ToLower(fields[0])
		if cmd != "wait" && cmd != "status" && cmd != "version" {
			picked = lines[i]
			break
		}
	}
	fields := strings.Fields(picked)
	if len(fields) > 0 {
		op = strings.ToLower(fields[0])
	}
	summary = truncateRunes(picked, 56)
	if len(lines) > 1 {
		summary = fmt.Sprintf("%s (+%d)", truncateRunes(picked, 48), len(lines)-1)
	}
	return op, summary
}

func (s *Server) cuChannelOf(sessionID string) string {
	if sessionID == "" {
		return ""
	}
	if s.route != nil {
		if call, ok := s.route.WorkChannel(sessionID); ok && call.Channel != "" {
			return call.Channel
		}
	}
	if s.ch != nil {
		if chs := s.ch.Of(sessionID); len(chs) > 0 {
			return chs[0]
		}
	}
	return ""
}

// recordCUActivity records the latest model ICU step metadata on the channel,
// broadcasting lightweight metadata via hub key "cu:<channel>".
func (s *Server) recordCUActivity(c caller, req api.CURun, targetHost string, res api.CUResult) {
	ch := s.cuChannelOf(c.session)
	if ch == "" {
		if s.cu.host != nil {
			s.cu.host.NotifyProducers()
		}
		return
	}
	op, summary := summarizeCUScript(req.Script)
	if res.ActionOp != "" {
		op = res.ActionOp
	}
	summary = s.MaskText(summary)
	errMsg := s.MaskText(res.Error)
	agentLabel := ""
	if c.session != "" {
		if s.ch != nil {
			agentLabel = s.ch.Shown(c.session)
		}
		if agentLabel == "" {
			agentLabel = s.agentName(c.session)
		}
	}
	host := cmp.Or(strings.TrimSpace(targetHost), place.At(place.Host, s.ownName()))
	now := time.Now().UnixMilli()

	s.cu.live.mu.Lock()
	s.cu.live.ensureInitLocked()
	rec := s.cu.live.channels[ch]
	if rec == nil {
		rec = &cuChannelRecord{state: api.CULiveState{Channel: ch}}
		s.cu.live.channels[ch] = rec
	}
	rec.state.Seq++
	rec.state.Active = true
	rec.state.Host = host
	if res.HostOS != "" {
		rec.state.OS = res.HostOS
	}
	rec.state.LiveCap = true
	if res.Target != "" {
		rec.state.Target = res.Target
	}
	if res.WindowID != 0 || res.Target != "" {
		rec.state.WindowID = res.WindowID
	}
	if res.DisplayID != 0 {
		rec.state.DisplayID = res.DisplayID
	}
	if res.OutW > 0 && res.OutH > 0 {
		rec.state.OutW, rec.state.OutH = res.OutW, res.OutH
	}
	rec.state.UpdatedAt = now
	act := api.CUAction{
		Seq:     rec.state.Seq,
		At:      now,
		Agent:   agentLabel,
		Session: c.session,
		Op:      op,
		Summary: summary,
		OK:      res.OK,
		Error:   errMsg,
		Host:    host,
		Target:  cmp.Or(res.Target, rec.state.Target),
		X:       res.ActionX,
		Y:       res.ActionY,
		HasPt:   res.ActionHasPt,
	}
	rec.state.Actions = append(rec.state.Actions, act)
	if len(rec.state.Actions) > cuMaxActionsPerChannel {
		rec.state.Actions = rec.state.Actions[len(rec.state.Actions)-cuMaxActionsPerChannel:]
	}
	pub := rec.state
	pub.Actions = slices.Clone(pub.Actions)
	s.cu.live.mu.Unlock()

	if s.hub != nil {
		s.hub.Set("cu:"+ch, pub)
	}
	if s.cu.host != nil {
		s.cu.host.NotifyProducers()
	}
}

func (s *Server) probeLinkCUCap(ctx context.Context, c caller, nodeID string) (api.CUCap, bool) {
	if !s.nodeOnline(nodeID) {
		s.cu.live.dropLinkCUCap(nodeID)
		return api.CUCap{}, false
	}
	if cached, ok := s.cu.live.getLinkCUCap(nodeID); ok {
		return cached, cached.Supported
	}
	if s.linkc == nil {
		return api.CUCap{}, false
	}
	linkID, linked := s.linkc.Of(nodeID)
	if !linked {
		return api.CUCap{}, false
	}
	pctx, cancel := context.WithTimeout(ctx, cuCapProbeTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(pctx, http.MethodGet, "/v1/internal/cu/cap", http.NoBody)
	if err != nil {
		return api.CUCap{}, false
	}
	as := s.linkLogin(c, nodeID)
	resp, err := s.linkc.Send(pctx, linkID, &as, req)
	if err != nil {
		return api.CUCap{}, false
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK:
		var got api.CUCap
		if err := json.NewDecoder(io.LimitReader(resp.Body, cuCapResponseLimit)).Decode(&got); err != nil {
			return api.CUCap{}, false
		}
		s.cu.live.setLinkCUCap(nodeID, got)
		return got, got.Supported
	case http.StatusNotFound, http.StatusNotImplemented:
		var none api.CUCap
		s.cu.live.setLinkCUCap(nodeID, none)
		return none, false
	default:
		// Do not cache transient failures or caller-specific auth denials.
		return api.CUCap{}, false
	}
}

func (s *Server) cuHosts(w http.ResponseWriter, r *http.Request) {
	c := callerOf(r)
	out := []api.CUHostInfo{}
	if s.usesWhole(c, store.Host) && s.cu.usable() {
		out = append(out, api.CUHostInfo{
			Host:      place.At(place.Host, s.ownName()),
			Name:      s.ownName(),
			OS:        runtime.GOOS,
			Supported: true,
			Local:     true,
		})
	}
	if s.Remote != nil {
		var comps []api.CUHostInfo
		for _, id := range s.Remote.Online() {
			mc := s.Remote.Find(id)
			if mc == nil || !mc.Has(wire.CapCU) || s.termsAt(c, id) != nil {
				continue
			}
			hi, _ := mc.Hello()
			osName := ""
			if hi != nil {
				osName = hi.OS
			}
			name := s.placeName(id)
			if name == "" {
				continue
			}
			comps = append(comps, api.CUHostInfo{
				Host:      place.At(name, s.ownName()),
				Name:      name,
				OS:        osName,
				Supported: true,
			})
		}
		slices.SortFunc(comps, func(a, b api.CUHostInfo) int { return strings.Compare(a.Name, b.Name) })
		out = append(out, comps...)
	}
	type linkCand struct {
		id   string
		name string
	}
	var cands []linkCand
	for _, e := range s.gate().Access().Endpoints {
		if !isNode(e) || !s.nodeOnline(e.ID) {
			continue
		}
		if err := s.receivedNodeAdmin(c, e.ID); err != nil {
			continue
		}
		cands = append(cands, linkCand{id: e.ID, name: e.Name})
	}
	if len(cands) > 0 {
		results := make([]api.CUHostInfo, len(cands))
		keep := make([]bool, len(cands))
		var wg sync.WaitGroup
		for i, cand := range cands {
			wg.Add(1)
			go func(i int, cand linkCand) {
				defer wg.Done()
				cap, ok := s.probeLinkCUCap(r.Context(), c, cand.id)
				if !ok {
					return
				}
				results[i] = api.CUHostInfo{
					Host:      place.At(place.Host, cand.name),
					Name:      cand.name,
					OS:        cap.OS,
					Supported: true,
				}
				keep[i] = true
			}(i, cand)
		}
		wg.Wait()
		var links []api.CUHostInfo
		for i, ok := range keep {
			if ok {
				links = append(links, results[i])
			}
		}
		slices.SortFunc(links, func(a, b api.CUHostInfo) int { return strings.Compare(a.Name, b.Name) })
		out = append(out, links...)
	}
	reply(w, http.StatusOK, out)
}

func (s *Server) cuHostMatchesTarget(c caller, cachedHost string, at placeAt) bool {
	if cachedHost == "" {
		return false
	}
	cat, err := s.placeID(c, cachedHost)
	if err != nil {
		return false
	}
	return cat.Kind == at.Kind && cat.ID == at.ID && cat.Computer == at.Computer
}

func (s *Server) cuStream(w http.ResponseWriter, r *http.Request) {
	c := callerOf(r)
	q := r.URL.Query()
	channelID := strings.TrimSpace(q.Get("channel"))
	ref := strings.TrimSpace(q.Get("computer"))
	explicitRef := ref != ""
	tier := cuhost.Tier(q.Get("tier"))
	var windowID uint32
	if rawWin := strings.TrimSpace(q.Get("window")); rawWin != "" {
		if n, err := strconv.ParseUint(rawWin, 10, 32); err == nil {
			windowID = uint32(n)
		}
	}
	explicitWin := windowID != 0
	var displayID uint32
	if rawDisp := strings.TrimSpace(q.Get("display")); rawDisp != "" {
		if n, err := strconv.ParseUint(rawDisp, 10, 32); err == nil {
			displayID = uint32(n)
		}
	}
	explicitDisp := displayID != 0

	var (
		cachedState api.CULiveState
		hasCached   bool
		farApp      string
		farCh       string
		isFarCh     bool
	)
	if channelID != "" {
		canReadChannel := s.nonGuest(c) || s.seesID(c, channelID)
		if !canReadChannel && !(s.isLinkCaller(c) && s.usesWhole(c, store.Host)) {
			s.forbid(w, r, &access.Denied{What: "live screen of " + channelID, Rule: "access to the channel is required"})
			return
		}
		if app, rest, ok := strings.Cut(channelID, "/"); ok && s.isNodeApp(app) {
			isFarCh = true
			farApp = app
			farCh = rest
		} else if canReadChannel {
			cachedState, hasCached = s.cu.live.channelSnapshot(channelID)
			if !explicitRef && hasCached && cachedState.Host != "" {
				ref = cachedState.Host
			}
		}
	}

	var at placeAt
	var err error
	if isFarCh && !explicitRef {
		at = placeAt{Kind: placeNode, ID: farApp}
	} else {
		at, err = s.placeID(c, ref)
	}
	if errors.Is(err, errNoComputer) {
		s.cuUnsupportedComputer(w, c)
		return
	}
	if placeError(w, err) {
		return
	}
	if err != nil {
		s.error(w, r, err)
		return
	}

	hostMatchesChannel := hasCached && s.cuHostMatchesTarget(c, cachedState.Host, at)
	if !explicitWin && hasCached && cachedState.WindowID != 0 && (!explicitRef || hostMatchesChannel) {
		windowID = cachedState.WindowID
	}
	if !explicitDisp && hasCached && cachedState.DisplayID != 0 && (!explicitRef || hostMatchesChannel) {
		displayID = cachedState.DisplayID
	}

	switch at.Kind {
	case placeNode:
		if err := s.mayReachNode(c, at.ID); err != nil {
			s.forbid(w, r, err)
			return
		}
		fq := make(url.Values)
		if at.Computer != "" {
			if p, ok := s.pairPlace(c, at.ID, at.Computer); ok {
				fq.Set("computer", p)
			} else {
				fq.Set("computer", place.At(at.Computer, at.ID))
			}
		}
		if isFarCh && !explicitRef && farApp == at.ID && at.Computer == "" && farCh != "" {
			fq.Set("channel", farCh)
		}
		fq.Set("tier", tier.Name)
		if windowID != 0 {
			fq.Set("window", strconv.FormatUint(uint64(windowID), 10))
		}
		if displayID != 0 {
			fq.Set("display", strconv.FormatUint(uint64(displayID), 10))
		}
		s.serveLinkedCUStream(w, r, c, at.ID, fq)

	case placeComputer:
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		release, err := s.admit(c, at.ID, access.NeedBash, cancel)
		if err != nil {
			s.forbid(w, r, err)
			return
		}
		defer release()
		r = r.WithContext(ctx)
		var mc *remote.Machine
		if s.Remote != nil {
			mc = s.Remote.Find(at.ID)
		}
		if mc == nil || !mc.Has(wire.CapCU) {
			s.cuUnsupportedComputer(w, c)
			return
		}
		s.beginCUStreamHeaders(w)
		s.serveRemoteCUStream(w, r, mc, windowID, displayID, tier.Name)

	case placeHere:
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		release, err := s.admit(c, store.Host, access.NeedBash, cancel)
		if err != nil {
			s.forbid(w, r, err)
			return
		}
		defer release()
		r = r.WithContext(ctx)
		if !s.cu.usable() {
			msg := "native cu live stream requires macOS, Windows, or Linux with an X11/VNC or Wayland session (this host runs " + runtime.GOOS + "). " + s.cuHostsHint(c)
			refuse(w, fault.CUNotSupported, msg)
			return
		}
		s.beginCUStreamHeaders(w)
		s.serveLocalCUStream(w, r, place.At(place.Host, s.ownName()), windowID, displayID, tier)

	default:
		s.cuUnsupportedComputer(w, c)
	}
}

func (s *Server) beginCUStreamHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	if fl, ok := w.(http.Flusher); ok {
		fl.Flush()
	}
}

func (s *Server) serveLocalCUStream(w http.ResponseWriter, r *http.Request, hostName string, windowID, displayID uint32, spec cuhost.TierSpec) {
	sub, unsub := s.cu.host.Subscribe(hostName, windowID, displayID, spec)
	defer unsub()

	fl, _ := w.(http.Flusher)
	keepalive := time.NewTicker(cuhost.StreamKeepalive)
	defer keepalive.Stop()

	keepaliveWire, _ := cuhost.EncodePacket(api.CUStreamHeader{Kind: "keepalive"})

	for {
		select {
		case <-r.Context().Done():
			return
		case <-sub.Notify():
			for {
				pkt := sub.Take()
				if pkt == nil {
					break
				}
				if _, err := w.Write(pkt.Wire); err != nil {
					return
				}
				if fl != nil {
					fl.Flush()
				}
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

func (s *Server) serveRemoteCUStream(w http.ResponseWriter, r *http.Request, mc *remote.Machine, windowID, displayID uint32, tier string) {
	fl, _ := w.(http.Flusher)
	var writeMu sync.Mutex
	writePacket := func(pkt []byte) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		if _, err := w.Write(pkt); err != nil {
			return err
		}
		if fl != nil {
			fl.Flush()
		}
		return nil
	}

	keepaliveWire, _ := cuhost.EncodePacket(api.CUStreamHeader{Kind: "keepalive"})
	done := make(chan struct{})
	defer close(done)
	go func() {
		t := time.NewTicker(cuhost.StreamKeepalive)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-r.Context().Done():
				return
			case <-t.C:
				if len(keepaliveWire) > 0 {
					_ = writePacket(keepaliveWire)
				}
			}
		}
	}()

	_ = mc.StreamCU(r.Context(), windowID, displayID, tier, writePacket)
}
