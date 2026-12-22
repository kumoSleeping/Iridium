package server

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/kumoSleeping/iridium/changelog"
	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/fault"
	"github.com/kumoSleeping/iridium/internal/update"
	"github.com/kumoSleeping/iridium/internal/version"
)

// updateRoutes are the update's (docs/api.md "更新"): the state, looking now, installing.
func (s *Server) updateRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/internal/update", func(w http.ResponseWriter, r *http.Request) { reply(w, http.StatusOK, s.updateState()) })
	// What each release changed, as built in (changelog/; docs/changelog.md): the home page's 更新日志.
	mux.HandleFunc("GET /v1/internal/changelog", func(w http.ResponseWriter, r *http.Request) {
		all, err := changelog.All()
		if err != nil {
			s.error(w, r, err)
			return
		}
		reply(w, http.StatusOK, all)
	})
	mux.HandleFunc("POST /v1/internal/update/check", s.bashPerson(func(w http.ResponseWriter, r *http.Request) {
		if s.Updater == nil {
			refuse(w, fault.NoUpdater, "no updater")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		st, err := s.Updater.Check(ctx)
		if err != nil {
			refuse(w, fault.UpdateFailed, err.Error())
			return
		}
		reply(w, http.StatusOK, st)
	}))
	mux.HandleFunc("POST /v1/internal/update", s.adminBashOnly(func(w http.ResponseWriter, r *http.Request) {
		var req api.ApplyUpdate
		if r.ContentLength != 0 && !readJSON(w, r, &req) {
			return
		}
		if s.Updater == nil {
			refuse(w, fault.NoUpdater, "no updater")
			return
		}
		st, err := s.Updater.ApplyWithTarget(r.Context(), req.Force, s.notifySyncUpdate)
		switch {
		case fault.Of(err) != nil:
			s.error(w, r, err) // the latest already, or one under way
		case err != nil:
			refuse(w, fault.UpdateFailed, err.Error())
		default:
			s.logf("server: %s installed %s; restarting", callerOf(r).Name, st.Latest)
			reply(w, http.StatusOK, st)
		}
	}))
}

// runtimeUpdate is a request over the local socket from the runtime after
// re-exec. The PID pins the request to the server it inherited. With prepare=1
// it prepares Link peers for an imminent daemon restart (notifying them and
// rejecting redials with 503 starting) without invoking RestartOnDisk.
func (s *Server) runtimeUpdate(w http.ResponseWriter, r *http.Request) {
	c := callerOf(r)
	if !c.machine() || !c.bare() {
		refuse(w, fault.NoPermission, "local runtime only")
		return
	}
	q := r.URL.Query()
	if q.Get("pid") != strconv.Itoa(os.Getpid()) {
		refuse(w, fault.Conflict, "not the inherited server")
		return
	}
	if q.Get("prepare") == "1" {
		s.PrepareLinkRestart()
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if s.Updater == nil {
		refuse(w, fault.Conflict, "not the inherited server")
		return
	}
	err := s.Updater.RestartOnDisk(r.Context(), q.Get("version"))
	switch {
	case errors.Is(err, update.ErrBusy):
		refuse(w, fault.Busy.At(http.StatusServiceUnavailable), err.Error())
	case err != nil:
		refuse(w, fault.UpdateFailed.At(http.StatusConflict), err.Error())
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) updateState() api.UpdateState {
	if s.Updater == nil {
		return api.UpdateState{Current: version.Version, Phase: "idle"}
	}
	return s.Updater.State()
}
