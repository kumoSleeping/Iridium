package server

import (
	"cmp"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/kumoSleeping/iridium/internal/access"
	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/fault"
	"github.com/kumoSleeping/iridium/internal/hold"
	"github.com/kumoSleeping/iridium/internal/prochost"
	"github.com/kumoSleeping/iridium/internal/procmon"
	"github.com/kumoSleeping/iridium/internal/session"
	"github.com/kumoSleeping/iridium/internal/store"
	"github.com/kumoSleeping/iridium/internal/version"
)

// wireProcSources connects read-only external process sources (live hosted agents
// and the Cloudflare tunnel) to s.Procs without coupling session or public to prochost.
func (s *Server) wireProcSources() {
	if s.Procs == nil {
		return
	}
	selfPID := os.Getpid()
	selfStarted := time.Now().UnixMilli()
	s.Procs.AddSource("self", prochost.SourceFunc(func() []prochost.External {
		return []prochost.External{{
			ID:        "iridium",
			Name:      cmp.Or(s.ownName(), "Iridium"),
			Kind:      prochost.KindSelf,
			Version:   version.Version,
			StartedAt: selfStarted,
			SelfOnly:  true,
			PIDs:      func() []int { return []int{selfPID} },
			StateFn:   func() string { return "running" },
		}}
	}))
	s.Procs.AddSource("agents", prochost.SourceFunc(func() []prochost.External {
		live := s.m.LiveAgents()
		out := make([]prochost.External, 0, len(live))
		for _, a := range live {
			dir := a.Dir
			starting := a.Starting
			out = append(out, prochost.External{
				ID:        "agent:" + a.ID,
				Name:      a.Name,
				Kind:      prochost.KindAgent,
				Unit:      a.Unit,
				Dir:       dir,
				Session:   a.ID,
				Agent:     a.Agent,
				StartedAt: a.StartedAt,
				PIDs: func() []int {
					if pid := hold.ReadPID(dir); pid > 0 {
						return []int{pid}
					}
					return nil
				},
				StateFn: func() string {
					if starting {
						return "starting"
					}
					return "running"
				},
			})
		}
		return out
	}))
	s.Procs.AddSource("tunnel", prochost.SourceFunc(func() []prochost.External {
		if s.Tunnel == nil {
			return nil
		}
		running, pid, unit, dir := s.Tunnel.Info()
		if !running {
			return nil
		}
		p := pid
		return []prochost.External{{
			ID:   "tunnel",
			Name: "Cloudflared",
			Kind: prochost.KindTunnel,
			Unit: unit,
			Dir:  dir,
			PIDs: func() []int {
				if p > 0 {
					return []int{p}
				}
				return nil
			},
			StateFn: func() string { return "running" },
		}}
	}))
	s.ss.Watch(func(n session.Notice) {
		switch n.Kind {
		case session.NoticeStarted, session.NoticeStatus, session.NoticeEnded, session.NoticeError:
			s.SyncProcs()
		}
	})
}

// SyncProcs refreshes external process sources in s.Procs (agents, tunnel).
func (s *Server) SyncProcs() {
	if s.Procs != nil {
		s.Procs.SyncSources()
	}
}

func (s *Server) procRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/internal/procs", s.procsAccess(s.procsList))
	mux.HandleFunc("POST /v1/internal/procs", s.procsAccess(s.procsCreate))
	mux.HandleFunc("POST /v1/internal/procs/clear-agents", s.procsAccess(s.procsClearAgents))
	mux.HandleFunc("POST /v1/internal/procs/detect", s.procsAccess(s.procsDetect))
	mux.HandleFunc("PATCH /v1/internal/procs/{id}", s.procsAccess(s.procsPatch))
	mux.HandleFunc("POST /v1/internal/procs/{id}/start", s.procsAccess(s.procsStart))
	mux.HandleFunc("POST /v1/internal/procs/{id}/stop", s.procsAccess(s.procsStop))
	mux.HandleFunc("POST /v1/internal/procs/{id}/restart", s.procsAccess(s.procsRestart))
	mux.HandleFunc("POST /v1/internal/procs/{id}/stdin", s.procsAccess(s.procsStdin))
	mux.HandleFunc("GET /v1/internal/procs/{id}/logs", s.procsAccess(s.procsLogs))
	mux.HandleFunc("GET /v1/internal/procs/{id}/logs/stream", s.procsAccess(s.procsLogsStream))
	mux.HandleFunc("DELETE /v1/internal/procs/{id}", s.procsAccess(s.procsDelete))
}

func (s *Server) procsAccess(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c := callerOf(r)
		if err := s.may(c, store.Host, access.NeedBash); err != nil {
			s.forbid(w, r, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		next(w, r)
	}
}

func (s *Server) requireProcs(w http.ResponseWriter) *prochost.Manager {
	if s.Procs == nil {
		refuse(w, fault.NoProcHost, "managed process host unavailable")
		return nil
	}
	return s.Procs
}

func convertProcSample(ps procmon.Sample) api.ProcSample {
	return api.ProcSample{
		At:           ps.At,
		CPUPercent:   ps.CPUPercent,
		MemBytes:     ps.MemBytes,
		ReadBPS:      ps.ReadBPS,
		WriteBPS:     ps.WriteBPS,
		PhysReadBPS:  ps.PhysReadBPS,
		PhysWriteBPS: ps.PhysWriteBPS,
		Procs:        ps.Procs,
	}
}

func convertProcHistory(in []procmon.Sample) []api.ProcSample {
	if len(in) == 0 {
		return nil
	}
	out := make([]api.ProcSample, len(in))
	for i, ps := range in {
		out[i] = convertProcSample(ps)
	}
	return out
}

func convertProcEntry(e prochost.Entry) api.ManagedProc {
	return api.ManagedProc{
		ID:              e.ID,
		Name:            e.Name,
		Kind:            string(e.Kind),
		State:           e.State,
		Unit:            e.Unit,
		Dir:             e.Dir,
		Version:         e.Version,
		Argv:            e.Argv,
		Cwd:             e.Cwd,
		Env:             e.Env,
		Secrets:         e.Secrets,
		Mode:            e.Mode,
		Health:          e.Health,
		HealthState:     e.HealthState,
		StopCmd:         e.StopCmd,
		Restart:         string(e.Restart),
		Port:            e.Port,
		RestartRequired: e.RestartRequired,
		PID:             e.PID,
		ExitCode:        e.ExitCode,
		Signal:          e.Signal,
		StartedAt:       e.StartedAt,
		UpdatedAt:       e.UpdatedAt,
		Session:         e.Session,
		Agent:           e.Agent,
		Latest:          convertProcSample(e.Latest),
		History:         convertProcHistory(e.History),
	}
}

func (s *Server) procsList(w http.ResponseWriter, r *http.Request) {
	ph := s.requireProcs(w)
	if ph == nil {
		return
	}
	withHistory := r.URL.Query().Get("history") == "1" || r.URL.Query().Get("history") == "true"
	if withHistory {
		ph.TouchActive(10 * time.Second)
	}
	snap := ph.Snapshot(r.Context(), withHistory)

	// Build reverse-lookup maps for live agents (busy state + channel names/archive state).
	busyBySession := map[string]bool{}
	for _, a := range s.m.LiveAgents() {
		busyBySession[a.ID] = a.Busy
	}
	vis, _ := s.st.Visibility()

	procs := make([]api.ManagedProc, len(snap.Procs))
	for i, e := range snap.Procs {
		mp := convertProcEntry(e)
		if e.Kind == prochost.KindAgent && e.Session != "" {
			if name := s.ch.Name(e.Session); name != "" {
				mp.Name = name
			}
			mp.Busy = busyBySession[e.Session]
			for _, chID := range s.ch.Of(e.Session) {
				chName := chID
				if ch, ok := s.ch.Channel(chID); ok && ch.Name != "" {
					chName = ch.Name
				}
				archived := false
				if row, ok := vis.Row("", chID); ok && !row.Shown {
					archived = true
				}
				mp.Channels = append(mp.Channels, api.ProcChannel{
					ID:       chID,
					Name:     chName,
					Archived: archived,
				})
			}
		}
		procs[i] = mp
	}

	reply(w, http.StatusOK, api.ProcsSnapshot{
		At:      snap.At,
		Total:   convertProcSample(snap.Total),
		History: convertProcHistory(snap.History),
		Procs:   procs,
	})
}

func (s *Server) procsCreate(w http.ResponseWriter, r *http.Request) {
	ph := s.requireProcs(w)
	if ph == nil {
		return
	}
	var req api.ProcSpec
	if !readJSON(w, r, &req) {
		return
	}
	c := callerOf(r)

	// Pre-validate mount options before starting the process so invalid mount input never leaves
	// a half-created service behind.
	if req.Mount != nil {
		if req.Port < 1 || req.Port > 65535 {
			refuse(w, fault.BadRequest, "mount requires service port 1..65535")
			return
		}
		if _, err := validateWebPageAccess(req.Mount.Access); err != nil {
			refuse(w, fault.BadRequest, err.Error())
			return
		}
		if g := strings.TrimSpace(req.Mount.Guild); g != "" {
			if gid, err := strconv.ParseInt(g, 10, 64); err != nil || gid <= 0 {
				refuse(w, fault.BadRequest, "invalid guild id")
				return
			}
		} else if strings.TrimSpace(req.Mount.Channel) == "" && c.session == "" {
			refuse(w, fault.BadRequest, "channel or guild is required for mount")
			return
		}
	}

	// Enforce canonical credential policy (scope, roster, always-confirm approval cards) at create time.
	var secretsList []string
	if len(req.Secrets) > 0 {
		cmdLine := strings.Join(req.Argv, " ")
		if cmdLine == "" {
			cmdLine = cmp.Or(req.Name, req.ID, "managed service")
		}
		names, ok := s.authorizeSecrets(w, r, c, req.Secrets, c.session, "proc: "+cmdLine, req.Confirm, true)
		if !ok {
			return
		}
		secretsList = names
	}

	existed := false
	if id := strings.TrimSpace(req.ID); id != "" {
		if _, gerr := ph.Get(r.Context(), id, false); gerr == nil {
			existed = true
		}
	}

	e, err := ph.UpsertService(r.Context(), prochost.ServiceSpec{
		ID:      req.ID,
		Name:    req.Name,
		Argv:    req.Argv,
		Cwd:     req.Cwd,
		Env:     req.Env,
		Secrets: secretsList,
		Mode:    req.Mode,
		Health:  req.Health,
		StopCmd: req.StopCmd,
		Restart: prochost.RestartPolicy(req.Restart),
		Port:    req.Port,
		Start:   req.Start,
	})
	if err != nil {
		s.error(w, r, err)
		return
	}
	mp := convertProcEntry(e)
	if req.WaitReady && (req.Start == nil || *req.Start) {
		ready, logs, werr := ph.WaitReady(r.Context(), e.ID, 12*time.Second)
		if werr == nil {
			mp.Ready = &ready
			mp.StartupLogs = logs
			if refreshed, gerr := ph.Get(r.Context(), e.ID, false); gerr == nil {
				mp = convertProcEntry(refreshed)
				mp.Ready = &ready
				mp.StartupLogs = logs
			}
		}
	}
	if req.Mount != nil {
		if merr := s.mountProcWebPage(r, c, e, req.Mount); merr != nil {
			if !existed {
				_ = ph.DeleteService(r.Context(), e.ID)
			}
			s.error(w, r, merr)
			return
		}
	}
	reply(w, http.StatusOK, mp)
}

func (s *Server) mountProcWebPage(r *http.Request, c caller, e prochost.Entry, m *api.ProcMount) error {
	scope, target := "channel", strings.TrimSpace(m.Channel)
	if g := strings.TrimSpace(m.Guild); g != "" {
		scope, target = "guild", g
	} else if target == "" && c.session != "" {
		target = cmp.Or(s.firstChannelOfSession(c.session), c.session)
	}
	// Reuse existing webpage ID only when the same scope+target already mounts this exact ProcID,
	// never clobbering an unrelated webpage by a fixed ID collision.
	var existingID string
	if target != "" {
		if pages, err := s.st.WebPagesByScope(scope, target); err == nil {
			for _, p := range pages {
				if p.ProcID == e.ID {
					existingID = p.ID
					break
				}
			}
		}
	}
	_, err := s.upsertWebPage(r.Context(), c, api.WebPageUpsert{
		ID:      existingID,
		Channel: m.Channel,
		Guild:   m.Guild,
		Title:   cmp.Or(strings.TrimSpace(m.Title), e.Name, e.ID),
		Kind:    "service",
		ProcID:  e.ID,
		Port:    e.Port,
		Access:  m.Access,
	})
	return err
}

func (s *Server) procsPatch(w http.ResponseWriter, r *http.Request) {
	ph := s.requireProcs(w)
	if ph == nil {
		return
	}
	var req api.ProcPatch
	if !readJSON(w, r, &req) {
		return
	}
	c := callerOf(r)
	id := r.PathValue("id")

	// Authorize secrets whenever secrets are changed OR runtime execution context (argv, cwd, env)
	// is changed on a service that already references secrets (prevents swapping ./run.sh via cwd
	// or PATH via env after an earlier approval).
	var existingSecrets []string
	var existingArgv []string
	if cur, err := ph.Get(r.Context(), id, false); err == nil {
		existingSecrets = cur.Secrets
		existingArgv = cur.Argv
	}
	var effectiveSecrets []string
	if req.Secrets != nil {
		effectiveSecrets = *req.Secrets
	} else if (req.Argv != nil || req.Cwd != nil || req.Env != nil) && len(existingSecrets) > 0 {
		effectiveSecrets = existingSecrets
	}
	if len(effectiveSecrets) > 0 {
		argv := existingArgv
		if req.Argv != nil {
			argv = *req.Argv
		}
		cmdLine := strings.Join(argv, " ")
		if cmdLine == "" {
			cmdLine = id
		}
		names, ok := s.authorizeSecrets(w, r, c, effectiveSecrets, c.session, "proc: "+cmdLine, req.Confirm, true)
		if !ok {
			return
		}
		if req.Secrets != nil {
			req.Secrets = &names
		}
	}

	var rp *prochost.RestartPolicy
	if req.Restart != nil {
		v := prochost.RestartPolicy(*req.Restart)
		rp = &v
	}
	e, err := ph.PatchService(r.Context(), id, prochost.ServicePatch{
		Name:    req.Name,
		Argv:    req.Argv,
		Cwd:     req.Cwd,
		Env:     req.Env,
		Secrets: req.Secrets,
		Mode:    req.Mode,
		Health:  req.Health,
		StopCmd: req.StopCmd,
		Restart: rp,
		Port:    req.Port,
	})
	if err != nil {
		s.error(w, r, err)
		return
	}
	reply(w, http.StatusOK, convertProcEntry(e))
}

func (s *Server) procsStart(w http.ResponseWriter, r *http.Request) {
	ph := s.requireProcs(w)
	if ph == nil {
		return
	}
	e, err := ph.StartService(r.Context(), r.PathValue("id"))
	if err != nil {
		s.error(w, r, err)
		return
	}
	reply(w, http.StatusOK, convertProcEntry(e))
}

func (s *Server) procsStop(w http.ResponseWriter, r *http.Request) {
	ph := s.requireProcs(w)
	if ph == nil {
		return
	}
	id := r.PathValue("id")
	if sessID, ok := strings.CutPrefix(id, "agent:"); ok && sessID != "" {
		if err := s.stopSession(r.Context(), callerOf(r), sessID); err != nil {
			s.error(w, r, err)
			return
		}
		reply(w, http.StatusOK, api.ManagedProc{
			ID:      id,
			Name:    cmp.Or(s.ch.Name(sessID), sessID),
			Kind:    string(prochost.KindAgent),
			State:   "stopped",
			Session: sessID,
		})
		return
	}
	e, err := ph.StopService(r.Context(), id)
	if err != nil {
		s.error(w, r, err)
		return
	}
	reply(w, http.StatusOK, convertProcEntry(e))
}

func (s *Server) procsRestart(w http.ResponseWriter, r *http.Request) {
	ph := s.requireProcs(w)
	if ph == nil {
		return
	}
	e, err := ph.RestartService(r.Context(), r.PathValue("id"))
	if err != nil {
		s.error(w, r, err)
		return
	}
	reply(w, http.StatusOK, convertProcEntry(e))
}

func (s *Server) procsDetect(w http.ResponseWriter, r *http.Request) {
	var req api.ProcDetectReq
	if !readJSON(w, r, &req) {
		return
	}
	cwd := strings.TrimSpace(req.Cwd)
	if cwd == "" {
		refuse(w, fault.BadRequest, "cwd is required")
		return
	}
	hp, err := s.hostPath(callerOf(r), cwd)
	if err != nil {
		refuse(w, fault.BadRequest, err.Error())
		return
	}
	items, err := prochost.Detect(hp)
	if err != nil {
		s.error(w, r, err)
		return
	}
	out := make([]api.ProcDetectedStart, len(items))
	for i, it := range items {
		out[i] = api.ProcDetectedStart{
			Name:    it.Name,
			Label:   it.Label,
			Argv:    it.Argv,
			Mode:    it.Mode,
			Port:    it.Port,
			Health:  it.Health,
			StopCmd: it.StopCmd,
			Source:  it.Source,
		}
	}
	reply(w, http.StatusOK, api.ProcDetectReply{Items: out})
}

func (s *Server) procsStdin(w http.ResponseWriter, r *http.Request) {
	ph := s.requireProcs(w)
	if ph == nil {
		return
	}
	var req api.ProcStdin
	if !readJSON(w, r, &req) {
		return
	}
	if err := ph.SendStdin(r.Context(), r.PathValue("id"), req.Text); err != nil {
		s.error(w, r, err)
		return
	}
	reply(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) procsLogsStream(w http.ResponseWriter, r *http.Request) {
	ph := s.requireProcs(w)
	if ph == nil {
		return
	}
	tail := 200
	if raw := r.URL.Query().Get("tail"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			tail = n
		}
	}
	id := r.PathValue("id")
	isSelf := id == "iridium"
	if !isSelf {
		if _, _, _, err := ph.Logs(id, 1, "all"); err != nil {
			s.error(w, r, err)
			return
		}
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		refuse(w, fault.Internal, "streaming unsupported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache, no-store")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	emit := func(chunk prochost.LogChunk) bool {
		b, err := json.Marshal(chunk)
		if err != nil {
			return true
		}
		if _, err := fmt.Fprintf(w, "data: %s\n\n", b); err != nil {
			return false
		}
		flusher.Flush()
		return true
	}
	if isSelf {
		_ = prochost.SelfLog.Follow(r.Context(), tail, emit)
		return
	}
	_ = ph.FollowLogs(r.Context(), id, tail, emit)
}

func (s *Server) procsLogs(w http.ResponseWriter, r *http.Request) {
	ph := s.requireProcs(w)
	if ph == nil {
		return
	}
	tail := 200
	if raw := r.URL.Query().Get("tail"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			refuse(w, fault.BadRequest, "invalid tail parameter")
			return
		}
		tail = n
	}
	stream := r.URL.Query().Get("stream")
	id := r.PathValue("id")
	if id == "iridium" {
		out := ""
		if strings.ToLower(strings.TrimSpace(stream)) != "err" && strings.ToLower(strings.TrimSpace(stream)) != "stderr" {
			out = prochost.SelfLog.Tail(tail)
		}
		reply(w, http.StatusOK, api.ProcLogs{Out: out})
		return
	}
	out, errLog, dir, err := ph.Logs(id, tail, stream)
	if err != nil {
		s.error(w, r, err)
		return
	}
	reply(w, http.StatusOK, api.ProcLogs{Out: out, Err: errLog, Dir: dir})
}

func (s *Server) procsDelete(w http.ResponseWriter, r *http.Request) {
	ph := s.requireProcs(w)
	if ph == nil {
		return
	}
	if err := ph.DeleteService(r.Context(), r.PathValue("id")); err != nil {
		s.error(w, r, err)
		return
	}
	reply(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) procsClearAgents(w http.ResponseWriter, r *http.Request) {
	var req api.ClearAgentsRequest
	if r.Body != nil && r.ContentLength != 0 {
		if !readJSON(w, r, &req) {
			return
		}
	}
	c := callerOf(r)
	live := s.m.LiveAgents()
	stopped := 0
	for _, a := range live {
		if !req.All && a.Busy {
			continue
		}
		if err := s.stopSession(r.Context(), c, a.ID); err == nil {
			stopped++
		}
	}
	reply(w, http.StatusOK, api.ClearAgentsReply{OK: true, Stopped: stopped})
}
