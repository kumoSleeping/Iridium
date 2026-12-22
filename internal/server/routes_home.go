package server

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/fault"
	"github.com/kumoSleeping/iridium/internal/sessions"
)

const homeCacheTTL = 8 * time.Second

type homeSnapshot struct {
	usage      api.Usage
	peerQuotas []api.AgentQuota
	err        error
	at         time.Time
}

type homeFlight struct {
	done chan struct{}
	snap homeSnapshot
}

type homeSnapshotCache struct {
	mu      sync.Mutex
	entries map[string]homeSnapshot
	flights map[string]*homeFlight
}

func (s *Server) homeSnapshotKey(offset int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%d:%d:%d", offset, s.st.UsageRevision(), s.terminalsSeq.Load())
	for _, app := range s.linkedNodes(nil) {
		on := false
		if s.far != nil {
			rm := s.far.Remote(app)
			on = rm.Online()
		}
		fmt.Fprintf(&b, "|%s=%t", app, on)
	}
	return b.String()
}

func (s *Server) readHomeSnapshot(ctx context.Context, offset int) (homeSnapshot, error) {
	key := s.homeSnapshotKey(offset)
	now := time.Now()
	s.homeCache.mu.Lock()
	if got, ok := s.homeCache.entries[key]; ok && got.err == nil && now.Sub(got.at) < homeCacheTTL {
		s.homeCache.mu.Unlock()
		return got, nil
	}
	if fl, ok := s.homeCache.flights[key]; ok {
		s.homeCache.mu.Unlock()
		select {
		case <-fl.done:
			return fl.snap, fl.snap.err
		case <-ctx.Done():
			return homeSnapshot{}, ctx.Err()
		}
	}
	if s.homeCache.flights == nil {
		s.homeCache.flights = map[string]*homeFlight{}
	}
	fl := &homeFlight{done: make(chan struct{})}
	s.homeCache.flights[key] = fl
	s.homeCache.mu.Unlock()

	go func() {
		fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		var snap homeSnapshot
		var wg sync.WaitGroup
		wg.Go(func() {
			snap.usage, snap.err = s.usedUsage(fctx, sessions.UsageAsk{Days: 7, Offset: offset})
		})
		apps := s.linkedNodes(nil)
		var peerGot []*api.Quota
		wg.Go(func() {
			peerGot = readPeers(fctx, s, apps, func(rm *sessions.Remote) bool { return rm.Has("PeerQuota") }, func(pctx context.Context, rm *sessions.Remote) (api.Quota, error) {
				return rm.PeerQuota(pctx, offset)
			})
		})
		wg.Wait()
		for i, pq := range peerGot {
			if pq == nil {
				continue
			}
			for _, a := range pq.Agents {
				a.Node = apps[i]
				snap.peerQuotas = append(snap.peerQuotas, a)
			}
		}
		snap.at = time.Now()
		fl.snap = snap
		s.homeCache.mu.Lock()
		delete(s.homeCache.flights, key)
		if snap.err == nil {
			if s.homeCache.entries == nil {
				s.homeCache.entries = map[string]homeSnapshot{}
			}
			for k, old := range s.homeCache.entries {
				if snap.at.Sub(old.at) >= homeCacheTTL {
					delete(s.homeCache.entries, k)
				}
			}
			s.homeCache.entries[key] = snap
		}
		s.homeCache.mu.Unlock()
		close(fl.done)
	}()

	select {
	case <-fl.done:
		return fl.snap, fl.snap.err
	case <-ctx.Done():
		return homeSnapshot{}, ctx.Err()
	}
}

// home is GET /v1/internal/home (api.Home): the home page's numbers for every caller, whatever
// it may see else (kumo, 2026-12-07: 这些东西没什么不能看的): the last 7 days' tokens, the
// quota windows' use, how many computers and logins are online, the version; sums only, as the
// usage, quota, apps and update routes have them. And the logins online, by name and face alone.
func (s *Server) home(w http.ResponseWriter, r *http.Request) {
	offset := localOffset()
	if v := r.URL.Query().Get("offset"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < -maxOffset || n > maxOffset {
			refuse(w, fault.BadRequest, "offset is seconds east of UTC, -50400 to 50400")
			return
		}
		offset = n
	}
	out := api.Home{Days: []api.HomeDay{}, Quota: []api.HomeWindow{}, Version: s.updateState().Current}
	snap, err := s.readHomeSnapshot(r.Context(), offset)
	if err != nil {
		s.error(w, r, err)
		return
	}
	u := snap.usage
	sum := map[string]int64{}
	for _, x := range u.Rows {
		sum[x.Day] += x.Input + x.Output + x.CacheRead + x.CacheWrite
	}
	for _, d := range u.Days {
		out.Days = append(out.Days, api.HomeDay{Day: d, Tokens: sum[d]})
	}
	type agentProv struct {
		agent    api.Agent
		provider string
	}
	peerActive := map[agentProv]bool{}
	for _, pq := range snap.peerQuotas {
		hasUse := pq.Live
		for _, w := range pq.Windows {
			if w.Percent > 0 {
				hasUse = true
				break
			}
		}
		if hasUse {
			peerActive[agentProv{pq.Agent, pq.Provider}] = true
		}
	}
	var q []api.AgentQuota
	for _, a := range s.m.Quota().Agents {
		if !a.Live && peerActive[agentProv{a.Agent, a.Provider}] {
			allZero := true
			for _, w := range a.Windows {
				if w.Percent > 0 {
					allZero = false
					break
				}
			}
			if allZero {
				continue
			}
		}
		q = append(q, a)
	}
	q = append(q, snap.peerQuotas...)
	slices.SortStableFunc(q, func(a, b api.AgentQuota) int { return cmp.Compare(b.At, a.At) })
	for _, a := range q {
		for _, x := range a.Windows {
			out.Quota = append(out.Quota, api.HomeWindow{Agent: a.Agent, Provider: a.Provider, Node: a.Node, Group: x.Group, Model: x.Model, Percent: x.Percent})
		}
	}
	all, err := s.allApps()
	if err != nil {
		s.error(w, r, err)
		return
	}
	for _, a := range all.Apps {
		if a.Computer != nil {
			out.Computers++
			if a.Online || a.Host {
				out.ComputersOnline++
			}
		}
	}
	out.Online = []api.HomeLogin{}
	var on []api.Login
	for _, l := range all.Logins {
		if l.Online && (l.ApprovedAt != 0 || l.App == s.self) {
			out.LoginsOnline++
			on = append(on, l)
		}
	}
	slices.SortStableFunc(on, func(a, b api.Login) int { return cmp.Compare(b.LastSeenAt, a.LastSeenAt) })
	for _, l := range on[:min(len(on), api.HomeOnlineMax)] {
		out.Online = append(out.Online, api.HomeLogin{ID: s.loginID(l.App, l.ID), Name: l.Name, Avatar: l.Avatar})
	}
	reply(w, http.StatusOK, out)
}
