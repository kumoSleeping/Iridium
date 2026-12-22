package server

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/kumoSleeping/iridium/internal/agents"
	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/fault"
	"github.com/kumoSleeping/iridium/internal/harness"
)

// putAgentConfig is PUT /v1/internal/computers/local/{agent}/config: updates an agent's
// configuration on Iridium's own computer (the "sync new sessions" toggle, the manual app path
// fallback). No other computer has agents of Iridium's.
func (s *Server) putAgentConfig(w http.ResponseWriter, r *http.Request) {
	ag := api.Agent(r.PathValue("agent"))
	if _, ok := agents.Get(ag); !ok {
		refuse(w, fault.NoSuchAgent, "no agent "+string(ag))
		return
	}
	var req api.ComputerAgentConfig
	if !readJSON(w, r, &req) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	st, err := s.m.SetAgentComputerConfig(ctx, ag, harness.ComputerConfig{Sync: req.Sync, Path: req.Path})
	if err != nil {
		if errors.Is(err, harness.ErrBadRequest) {
			refuse(w, fault.BadRequest, err.Error())
			return
		}
		s.error(w, r, err)
		return
	}
	s.terminalsChanged()
	reply(w, http.StatusOK, api.ComputerAgentState{Sync: st.Sync, PathNeeded: st.PathNeeded, Path: st.Path})
}

// searchExternal is GET /v1/internal/external/sessions?q&limit: searches unsynced sessions in
// external host apps on demand.
func (s *Server) searchExternal(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	limit := 30
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 100 {
			limit = n
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	items, err := s.m.SearchExternal(ctx, q, limit)
	if err != nil {
		s.error(w, r, err)
		return
	}
	if items == nil {
		items = []api.ExternalSession{}
	}
	reply(w, http.StatusOK, items)
}

// adoptExternal is POST /v1/internal/external/adopt: brings an unsynced external session picked in
// search into Iridium's session list.
func (s *Server) adoptExternal(w http.ResponseWriter, r *http.Request) {
	var req api.ExternalSession
	if !readJSON(w, r, &req) {
		return
	}
	if req.ID == "" || req.Agent == "" {
		refuse(w, fault.BadRequest, "id and agent required")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	if err := s.m.AdoptExternal(ctx, req); err != nil {
		switch {
		case errors.Is(err, harness.ErrBadRequest):
			refuse(w, fault.BadRequest, err.Error())
		case errors.Is(err, os.ErrNotExist):
			refuse(w, fault.NoSuchSession, err.Error())
		default:
			s.error(w, r, err)
		}
		return
	}
	reply(w, http.StatusOK, map[string]any{"id": req.ID, "ok": true})
}
