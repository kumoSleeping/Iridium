package server

import (
	"math/rand/v2"
	"net/http"
	"strings"

	"github.com/kumoSleeping/iridium/internal/access"
	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/channel"
	"github.com/kumoSleeping/iridium/internal/ctx/assemble"
	"github.com/kumoSleeping/iridium/internal/deliver"
	"github.com/kumoSleeping/iridium/internal/fault"
	"github.com/kumoSleeping/iridium/internal/gate"
	"github.com/kumoSleeping/iridium/internal/store"
)

// namePoolLowWater triggers a one-shot low-pool notice on a newly created agent's next turn.
const namePoolLowWater = 5

func (s *Server) namePoolRoutes(mux *http.ServeMux) {
	poolPath := func(*http.Request) string { return "/v1/internal/utils/names" }
	canRead := func(c caller) bool {
		return s.may(c, store.Host, access.NeedUser) == nil || s.hasOfferedLinkAgent(c)
	}
	mux.HandleFunc("GET /v1/internal/utils/names", s.nodeGuard(poolPath, nil, canRead, s.getNamePool))
	mux.HandleFunc("POST /v1/internal/utils/names", s.nodeGuard(poolPath, nil, s.canAdmin, s.addNamePool))
	mux.HandleFunc("DELETE /v1/internal/utils/names", s.nodeGuard(poolPath, nil, s.canAdmin, s.removeNamePool))
}

// namePoolView marks occupied names. Only the full view identifies their holders.
func (s *Server) namePoolView(full bool) (api.NamePool, error) {
	entries, err := s.st.NamePool()
	if err != nil {
		return api.NamePool{}, err
	}
	active, err := s.st.ActiveNames()
	if err != nil {
		return api.NamePool{}, err
	}
	holders := map[string]string{}
	for _, a := range active {
		holders[gate.NameKey(a.Name)] = a.Member
	}
	out := api.NamePool{Node: s.ownName(), Entries: entries, Total: len(entries)}
	for i := range out.Entries {
		e := &out.Entries[i]
		member, ok := holders[gate.NameKey(e.Name)]
		if !ok {
			if e.Reserved == "" {
				out.Free++
			}
			continue
		}
		e.Active = true
		out.Active++
		if !full {
			continue
		}
		if id, ok := s.sessionOf(member); ok {
			e.Session = id
			e.Role = s.st.Profile(store.ChannelProfileKey(id)).Role
			if st, err := s.ss.State(id); err == nil {
				e.Agent, e.Model, e.ActiveColor = st.Agent, st.Model, st.Color
			}
		}
	}
	return out, nil
}

func (s *Server) getNamePool(w http.ResponseWriter, r *http.Request) {
	full := s.may(callerOf(r), store.Host, access.NeedUser) == nil
	view, err := s.namePoolView(full)
	if err != nil {
		s.error(w, r, err)
		return
	}
	reply(w, http.StatusOK, view)
}

func (s *Server) addNamePool(w http.ResponseWriter, r *http.Request) {
	var req api.NamePoolAdd
	if !readJSON(w, r, &req) {
		return
	}
	var names, invalid []string
	for _, name := range req.Names {
		name = strings.TrimSpace(name)
		switch {
		case name == "":
		case deliver.ValidNick(name):
			names = append(names, name)
		default:
			invalid = append(invalid, name)
		}
	}
	if len(names) == 0 && len(invalid) == 0 {
		refuse(w, fault.BadRequest, "names required")
		return
	}
	added, err := s.st.AddNamePool(names)
	if err != nil {
		s.error(w, r, err)
		return
	}
	view, err := s.namePoolView(true)
	if err != nil {
		s.error(w, r, err)
		return
	}
	reply(w, http.StatusOK, api.NamePoolAddResult{Node: view.Node, Added: added, Invalid: invalid, Total: view.Total, Free: view.Free})
}

func (s *Server) removeNamePool(w http.ResponseWriter, r *http.Request) {
	var req api.NamePoolRemove
	if !readJSON(w, r, &req) {
		return
	}
	if len(req.Names) == 0 {
		refuse(w, fault.BadRequest, "names required")
		return
	}
	removed, builtin, err := s.st.RemoveNamePool(req.Names)
	if err != nil {
		s.error(w, r, err)
		return
	}
	view, err := s.namePoolView(true)
	if err != nil {
		s.error(w, r, err)
		return
	}
	reply(w, http.StatusOK, api.NamePoolRemoveResult{Node: view.Node, Removed: removed, Builtin: builtin, Total: view.Total, Free: view.Free})
}

// assignPoolNameAndColor gives session id req's nick, else its role's agentName (preferred), else a
// name drawn from the pool; and req's colour, else one of those not used. Only a draw can bring a
// low-pool reminder.
func (s *Server) assignPoolNameAndColor(id string, req api.NewSession, preferred string, suffixOnTaken bool) error {
	if req.Nick != "" && !deliver.NickSyntax(req.Nick) {
		return channel.ErrNick
	}
	if !req.Color.Normalize() {
		return errColor
	}
	draw, err := s.st.AssignPoolName(store.NameRequest{Session: id, Nick: req.Nick, Preferred: preferred, SuffixOnTaken: suffixOnTaken})
	if err != nil {
		return err
	}
	color := req.Color
	if color == "" {
		color = pickFreeColor(req.UsedColors)
	}
	if err := s.st.SetColor(id, string(color)); err != nil {
		return err
	}
	if draw.Auto && draw.Remaining <= namePoolLowWater && s.relay != nil {
		s.relay.Note(id, assemble.NamePoolLow(s.ownName(), draw.Remaining, draw.Name == ""))
	}
	return nil
}

func pickFreeColor(used map[api.Color]bool) api.Color {
	var free []api.Color
	for _, c := range api.Colors {
		if !used[c] {
			free = append(free, c)
		}
	}
	if len(free) == 0 {
		free = api.Colors
	}
	return free[rand.IntN(len(free))]
}
