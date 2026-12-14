package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/installer"
	"github.com/kumoSleeping/iridium/internal/session"
	"github.com/kumoSleeping/iridium/internal/storage"
)

type spaceRequest struct {
	Action  string    `json:"action"`
	Plan    string    `json:"plan"`
	Agent   api.Agent `json:"agent"`
	Days    *int      `json:"days"`
	Keep    int       `json:"keep"`
	Confirm string    `json:"confirm"`
}
type spaceReport struct {
	storage.Inventory
	session.ArchiveSpace
	Plan     string    `json:"plan,omitempty"`
	Agent    api.Agent `json:"agent"`
	Days     int       `json:"days"`
	Keep     int       `json:"keep"`
	At       int64     `json:"at"`
	Running  string    `json:"running,omitempty"`
	Done     string    `json:"done,omitempty"`
	Error    string    `json:"error,omitempty"`
	Residual []string  `json:"residual"`
	owner    string
}
type spaceJob struct {
	mu    sync.Mutex
	state spaceReport
}

func (s *Server) spaceStatus(w http.ResponseWriter, r *http.Request) {
	s.space.mu.Lock()
	row := s.space.state
	s.space.mu.Unlock()
	if row.owner != callerOf(r).ID() {
		row.Plan = ""
	}
	reply(w, 200, row)
}

func (s *Server) spaceAction(w http.ResponseWriter, r *http.Request) {
	var req spaceRequest
	if !readJSON(w, r, &req) {
		return
	}
	if !slices.Contains([]string{"scan", "thumbs", "links", "backups", "logs", "purge", "vacuum", "repair"}, req.Action) {
		fail(w, 400, "invalid maintenance action")
		return
	}
	c := callerOf(r)
	j := &s.space
	j.mu.Lock()
	defer j.mu.Unlock()
	row := j.state
	if row.Running != "" {
		fail(w, 409, "operation in progress")
		return
	}
	if req.Action == "scan" {
		days := 30
		if req.Days != nil {
			days = *req.Days
		}
		if req.Keep == 0 {
			req.Keep = 3
		}
		if days < 0 || days > 36500 || req.Keep < 1 || req.Keep > 100 || req.Agent != "" && !installer.Valid(req.Agent) {
			fail(w, 400, "invalid scan filter")
			return
		}
		row = spaceReport{owner: c.ID(), Agent: req.Agent, Days: days, Keep: req.Keep}
	} else {
		if req.Plan == "" || req.Plan != row.Plan || row.owner != c.ID() || time.Since(time.UnixMilli(row.At)) > 15*time.Minute {
			fail(w, 409, "preview expired; rescan required")
			return
		}
		if req.Action == "purge" && (req.Confirm != "DELETE" || row.Eligible.Count == 0) {
			fail(w, 400, "explicit deletion confirmation required")
			return
		}
	}
	row.Plan = ""
	row.Running = req.Action
	row.Error = ""
	row.Done = ""
	j.state = row
	s.listWG.Go(func() { s.runSpace(c, row) })
	reply(w, 202, map[string]bool{"ok": true})
}

func (s *Server) runSpace(c caller, row spaceReport) {
	ctx, cancel := context.WithTimeout(s.lctx, 20*time.Minute)
	defer cancel()
	var err error
	switch row.Running {
	case "scan":
	case "vacuum":
		err = s.st.Vacuum(ctx)
	case "purge":
		var n int
		n, err = s.m.PurgeArchives(ctx, row.ArchiveSpace)
		s.membersChanged()
		if err != nil {
			err = fmt.Errorf("%d deleted: %w", n, err)
		}
	case "repair":
		var ids []string
		ids, _, err = s.residuals(ctx, c)
		if err == nil && !slices.Equal(ids, row.Residual) {
			err = errors.New("archive membership changed; rescan required")
		}
		if err == nil && len(ids) > 0 {
			_, err = s.removeAgents(ctx, c, ids, "", true)
		}
	default:
		clean := func() error { return row.Clean(ctx, row.Running, s.files.Unlinked) }
		if row.Running == "links" {
			err = s.files.CleanOrphans(clean)
		} else {
			err = clean()
		}
	}
	// Even a partially completed operation invalidates the previous plan.
	if scanErr := s.scanSpace(ctx, c, &row); scanErr != nil {
		err = errors.Join(err, scanErr)
	} else {
		row.Plan = session.NewInputID()
		row.At = time.Now().UnixMilli()
	}
	if err != nil {
		row.Error = err.Error()
	} else {
		row.Done = row.Running
	}
	row.Running = ""
	s.space.mu.Lock()
	s.space.state = row
	s.space.mu.Unlock()
}

func (s *Server) scanSpace(ctx context.Context, c caller, row *spaceReport) error {
	home, err := s.hostHome()
	if err != nil {
		return err
	}
	row.Inventory = storage.Scan(ctx, s.cfg.StatePath(), home, s.cfg.ClaudeDir(), s.m.ShellEnv(), row.Keep, s.files.Unlinked)
	ids, protected, err := s.residuals(ctx, c)
	if err != nil {
		return err
	}
	row.Residual = ids
	before := time.Now().AddDate(0, 0, -row.Days).UnixMilli()
	row.ArchiveSpace, err = s.m.ArchiveSpace(ctx, row.Agent, before, protected)
	return errors.Join(err, ctx.Err())
}

// Only sessions still in their original channel, with every subscription
// explicitly archived, qualify. A missing marker is not proof of an archive.
func (s *Server) residuals(ctx context.Context, c caller) ([]string, map[string]bool, error) {
	list, err := s.agentList(ctx, c)
	if err != nil {
		return nil, nil, err
	}
	vis, err := s.st.Visibility()
	if err != nil {
		return nil, nil, err
	}
	holds, err := s.st.KeptUnder(session.HeldKey)
	if err != nil {
		return nil, nil, err
	}
	protect := map[string]bool{}
	for k := range holds {
		if id, _, ok := session.ParseHeldKey(k); ok {
			protect[id] = true
		}
	}
	var ids []string
	for _, row := range list.rows {
		id := row.ID
		chs := s.ch.Of(id)
		if protect[id] || len(chs) == 0 {
			continue
		}
		protect[id] = true
		if row.Live || row.Archived || row.Gone || row.Offline || row.Subagent || row.Status != api.StatusIdle || !list.allowed[id] || !vis.Shown(string(row.Agent), id) {
			continue
		}
		sp := s.spawnedOf(id)
		if sp == nil || !slices.Contains(chs, sp.Channel) {
			continue
		}
		if slices.ContainsFunc(chs, func(ch string) bool {
			v, ok := vis.Row("", ch)
			return !ok || v.Shown || s.managesChannel(c, ch) != nil
		}) {
			continue
		}
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids, protect, nil
}
