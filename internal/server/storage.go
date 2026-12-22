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
	"github.com/kumoSleeping/iridium/internal/fault"
	"github.com/kumoSleeping/iridium/internal/installer"
	"github.com/kumoSleeping/iridium/internal/session"
	"github.com/kumoSleeping/iridium/internal/storage"
	"github.com/kumoSleeping/iridium/internal/store"
)

const (
	queueBackupsLegacy     = "disk:backups_legacy"
	queueBackupsExcess     = "disk:backups_excess"
	queueReleased          = "disk:released"
	queueThumbs            = "disk:thumbs"
	queueLogsStacks        = "disk:logs_stacks"
	queueTransientLegacyDB = "db:transient_and_legacy"
	queueHoldOutLogs       = "disk:hold_outlog"
	queueLinksUnreferenced = "disk:links_unreferenced"
	queueInjectionsDB      = "db:injections_archived"
	queueFTSArchivedDB     = "db:fts_archived"
	queueRemoteDSH         = "disk:remote_dsh"
)

type CleanupQueueItem struct {
	ID          string   `json:"id"`
	Tier        string   `json:"tier"`  // "safe" | "caution"
	Scope       string   `json:"scope"` // "disk" | "db_file" | "db_rows"
	Count       int64    `json:"count"`
	Bytes       int64    `json:"bytes"`
	NeedsVacuum bool     `json:"needsVacuum,omitempty"`
	Samples     []string `json:"samples,omitempty"`
}

type spaceRequest struct {
	Scratch     *string   `json:"scratch"`
	Cache       *string   `json:"cache"`
	GoCache     *string   `json:"goCache"`
	Action      string    `json:"action"`
	Plan        string    `json:"plan"`
	Agent       api.Agent `json:"agent"`
	Days        *int      `json:"days"`
	Keep        int       `json:"keep"`
	Confirm     string    `json:"confirm"`
	ItemIDs     []string  `json:"itemIds"`
	VacuumAfter bool      `json:"vacuumAfter"`
}
type spaceReport struct {
	Locations storageLocations `json:"locations"`
	storage.Inventory
	session.ArchiveSpace
	Plan             string             `json:"plan,omitempty"`
	Agent            api.Agent          `json:"agent"`
	Days             int                `json:"days"`
	Keep             int                `json:"keep"`
	At               int64              `json:"at"`
	Running          string             `json:"running,omitempty"`
	Progress         string             `json:"progress,omitempty"`
	Done             string             `json:"done,omitempty"`
	Error            string             `json:"error,omitempty"`
	Residual         []string           `json:"residual"`
	DatabaseFreelist int64              `json:"freelist"`
	TotalReclaimable int64              `json:"totalReclaimable"`
	Queue            []CleanupQueueItem `json:"queue"`
	owner            string
	beforeMs         int64
	dbScan           store.MaintenanceScan
	applyIDs         []string
	vacuumAfter      bool
}
type spaceJob struct {
	mu    sync.Mutex
	state spaceReport
}

func (s *Server) spaceStatus(w http.ResponseWriter, r *http.Request) {
	s.space.mu.Lock()
	row := s.space.state
	row.Locations = s.storageLocations()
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
	if !slices.Contains([]string{"locations", "scan", "apply", "thumbs", "links", "backups", "logs", "purge", "vacuum", "repair"}, req.Action) {
		refuse(w, fault.BadRequest, "invalid maintenance action")
		return
	}
	c := callerOf(r)
	j := &s.space
	j.mu.Lock()
	defer j.mu.Unlock()
	row := j.state
	if row.Running != "" {
		refuse(w, fault.Busy, "operation in progress")
		return
	}
	if req.Action == "locations" {
		s.saveLocations(w, req)
		return
	}
	var applyIDs []string
	if req.Action == "scan" {
		days := 30
		if req.Days != nil {
			days = *req.Days
		}
		if req.Keep == 0 {
			req.Keep = 3
		}
		if days < 0 || days > 36500 || req.Keep < 1 || req.Keep > 100 || req.Agent != "" && !installer.Valid(req.Agent) {
			refuse(w, fault.BadRequest, "invalid scan filter")
			return
		}
		row = spaceReport{owner: c.ID(), Agent: req.Agent, Days: days, Keep: req.Keep}
	} else {
		if req.Plan == "" || req.Plan != row.Plan || row.owner != c.ID() || time.Since(time.UnixMilli(row.At)) > 15*time.Minute {
			refuse(w, fault.PreviewExpired, "preview expired; rescan required")
			return
		}
		if req.Action == "purge" && row.Eligible.Count == 0 {
			refuse(w, fault.BadRequest, "no eligible archived sessions to purge")
			return
		}
		if req.Action == "apply" {
			known := make(map[string]CleanupQueueItem, len(row.Queue))
			for _, it := range row.Queue {
				known[it.ID] = it
			}
			seen := map[string]bool{}
			for _, id := range req.ItemIDs {
				if seen[id] {
					continue
				}
				it, ok := known[id]
				if !ok {
					refuse(w, fault.BadRequest, "unknown cleanup queue item: "+id)
					return
				}
				seen[id] = true
				if it.Count > 0 {
					applyIDs = append(applyIDs, id)
				}
			}
			if len(applyIDs) == 0 {
				refuse(w, fault.BadRequest, "no non-empty cleanup items selected")
				return
			}
		}
	}
	row.Plan = ""
	row.Running = req.Action
	row.Progress = ""
	row.Error = ""
	row.Done = ""
	row.applyIDs = applyIDs
	row.vacuumAfter = req.Action == "apply" && req.VacuumAfter
	j.state = row
	s.listWG.Go(func() { s.runSpace(c, row) })
	reply(w, 202, map[string]bool{"ok": true})
}

func (s *Server) setSpaceProgress(msg string) {
	s.space.mu.Lock()
	s.space.state.Progress = msg
	s.space.mu.Unlock()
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
	case "apply":
		err = s.applyQueue(ctx, row)
	default:
		clean := func() error { return row.Clean(ctx, row.Running, s.files.Unlinked) }
		if row.Running == "links" {
			err = s.files.CleanOrphans(func() error {
				cerr := clean()
				s.files.ForgetLinks(row.LinkIDs("links")...)
				return cerr
			})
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
	row.Progress = ""
	row.applyIDs = nil
	row.vacuumAfter = false
	s.space.mu.Lock()
	s.space.state = row
	s.space.mu.Unlock()
}

func (s *Server) applyQueue(ctx context.Context, row spaceReport) error {
	ranDB := false
	total := len(row.applyIDs)
	for i, id := range row.applyIDs {
		if err := ctx.Err(); err != nil {
			return err
		}
		s.setSpaceProgress(fmt.Sprintf("%d/%d %s", i+1, total, id))
		if err := s.applyOneQueueItem(ctx, row, id); err != nil {
			return fmt.Errorf("%s: %w", id, err)
		}
		if id == queueTransientLegacyDB || id == queueInjectionsDB || id == queueFTSArchivedDB {
			ranDB = true
		}
	}
	if row.vacuumAfter && ranDB {
		s.setSpaceProgress("vacuum")
		if err := s.st.Vacuum(ctx); err != nil {
			return fmt.Errorf("vacuum: %w", err)
		}
	}
	return nil
}

func (s *Server) applyOneQueueItem(ctx context.Context, row spaceReport, id string) error {
	switch id {
	case queueBackupsLegacy:
		return row.Clean(ctx, "legacy_backups", s.files.Unlinked)
	case queueBackupsExcess:
		return row.Clean(ctx, "backups", s.files.Unlinked)
	case queueReleased:
		return row.Clean(ctx, "released", s.files.Unlinked)
	case queueThumbs:
		return row.Clean(ctx, "thumbs", s.files.Unlinked)
	case queueLogsStacks:
		if err := row.Clean(ctx, "stacks", s.files.Unlinked); err != nil {
			return err
		}
		return row.Clean(ctx, "logs", s.files.Unlinked)
	case queueTransientLegacyDB:
		_, err := s.st.CleanTransientAndLegacy(ctx, row.beforeMs)
		return err
	case queueHoldOutLogs:
		_, err := s.m.CleanOutLogs(ctx, row.ArchiveSpace)
		return err
	case queueLinksUnreferenced:
		return s.files.CleanOrphans(func() error {
			err1 := row.Clean(ctx, "links", s.files.Unlinked)
			s.files.ForgetLinks(row.LinkIDs("links")...)
			if err1 != nil {
				return err1
			}
			err2 := row.Clean(ctx, "unreferenced_links", s.files.Unlinked)
			s.files.ForgetLinks(row.LinkIDs("unreferenced_links")...)
			return err2
		})
	case queueInjectionsDB:
		_, err := s.st.CleanArchivedInjections(ctx, row.beforeMs)
		return err
	case queueFTSArchivedDB:
		_, err := s.st.CleanArchivedFTS(ctx)
		return err
	case queueRemoteDSH:
		return row.Clean(ctx, "remote_dsh", s.files.Unlinked)
	default:
		return fmt.Errorf("unsupported cleanup item %q", id)
	}
}

func (s *Server) protectedLinkSessionChecker() (func(string) bool, error) {
	vis, err := s.st.Visibility()
	if err != nil {
		return nil, err
	}
	agentSessions := make(map[string]bool, len(vis))
	for k := range vis {
		if k[0] != "" && k[1] != "" {
			agentSessions[k[1]] = true
		}
	}
	return func(sid string) bool {
		if sid == "" {
			return false
		}
		if s.ch != nil {
			if _, isCh := s.ch.Channel(sid); isCh {
				return false
			}
		}
		if agentSessions[sid] {
			return true
		}
		if s.ss != nil {
			if _, err := s.ss.State(sid); err == nil {
				return true
			}
		}
		return false
	}, nil
}

func (s *Server) scanSpace(ctx context.Context, c caller, row *spaceReport) error {
	home, err := s.hostHome()
	if err != nil {
		return err
	}
	refLinks, refErr := s.st.ReferencedLinkIDs(ctx)
	keepSession, visErr := s.protectedLinkSessionChecker()
	var protErr error
	if visErr != nil {
		protErr = visErr
	} else {
		var protLinks map[string]bool
		protLinks, protErr = s.files.ProtectedLinkIDs(keepSession)
		if protErr == nil {
			if refLinks == nil {
				refLinks = map[string]bool{}
			}
			for id := range protLinks {
				refLinks[id] = true
			}
		}
	}
	if refErr != nil || protErr != nil {
		// Fail closed: never queue unreferenced_links if reference gathering was incomplete.
		refLinks = nil
	}
	row.Inventory = storage.ScanWithRefs(ctx, s.cfg.StatePath(), s.thumbsDir(), home, s.cfg.ClaudeDir(), s.m.ShellEnv(), row.Keep, s.files.Unlinked, refLinks)
	ids, protected, err := s.residuals(ctx, c)
	if err != nil {
		return err
	}
	row.Residual = ids
	before := time.Now().AddDate(0, 0, -row.Days).UnixMilli()
	row.beforeMs = before
	row.ArchiveSpace, err = s.m.ArchiveSpace(ctx, row.Agent, before, protected)
	stats, statsErr := s.st.DBStats(ctx)
	if statsErr == nil {
		row.DatabaseFreelist = stats.FreelistBytes
	}
	dbScan, scanErr := s.st.ScanMaintenance(ctx, before)
	if scanErr == nil {
		row.dbScan = dbScan
	}
	row.Queue, row.TotalReclaimable = buildCleanupQueue(row.Inventory, row.ArchiveSpace, row.dbScan, row.DatabaseFreelist)
	return errors.Join(err, refErr, protErr, statsErr, scanErr, ctx.Err())
}

func buildCleanupQueue(inv storage.Inventory, arch session.ArchiveSpace, db store.MaintenanceScan, freelist int64) ([]CleanupQueueItem, int64) {
	logsCount := int64(inv.Cache["logs"].Count + inv.Cache["stacks"].Count)
	logsBytes := inv.Cache["logs"].Bytes + inv.Cache["stacks"].Bytes
	logsSamples := append(inv.Samples("stacks", 3), inv.Samples("logs", 2)...)

	linksCount := int64(inv.Cache["links"].Count + inv.Cache["unreferenced_links"].Count)
	linksBytes := inv.Cache["links"].Bytes + inv.Cache["unreferenced_links"].Bytes
	linksSamples := append(inv.Samples("unreferenced_links", 4), inv.Samples("links", 1)...)

	transientCount := db.OutboxCount + db.SentInputsCount + db.ClosedCallsCount + db.LegacyRowsCount
	transientBytes := db.OutboxBytes + db.SentInputsBytes + db.ClosedCallsBytes
	var transientSamples []string
	if db.OutboxCount > 0 {
		transientSamples = append(transientSamples, fmt.Sprintf("outbox: %d rows (%.1f MB)", db.OutboxCount, float64(db.OutboxBytes)/(1024*1024)))
	}
	if db.SentInputsCount > 0 {
		transientSamples = append(transientSamples, fmt.Sprintf("inputs(sent): %d rows (%.1f MB)", db.SentInputsCount, float64(db.SentInputsBytes)/(1024*1024)))
	}
	if db.ClosedCallsCount > 0 {
		transientSamples = append(transientSamples, fmt.Sprintf("calls(open=0): %d rows (%.1f MB)", db.ClosedCallsCount, float64(db.ClosedCallsBytes)/(1024*1024)))
	}
	if db.LegacyRowsCount > 0 {
		transientSamples = append(transientSamples, fmt.Sprintf("permissions + session_at: %d rows", db.LegacyRowsCount))
	}

	var injSamples []string
	if db.InjectionsCount > 0 {
		injSamples = append(injSamples, fmt.Sprintf("injections: %d rows (%.1f MB)", db.InjectionsCount, float64(db.InjectionsBytes)/(1024*1024)))
	}
	var ftsSamples []string
	if db.ArchivedFTSMessages > 0 {
		ftsSamples = append(ftsSamples, fmt.Sprintf("%d archived channels / %d indexed messages (%.1f MB)", db.ArchivedFTSChannels, db.ArchivedFTSMessages, float64(db.ArchivedFTSBytes)/(1024*1024)))
	}

	items := []CleanupQueueItem{
		// L1 safe
		{ID: queueBackupsLegacy, Tier: "safe", Scope: "db_file", Count: int64(inv.Cache["legacy_backups"].Count), Bytes: inv.Cache["legacy_backups"].Bytes, Samples: inv.Samples("legacy_backups", 5)},
		{ID: queueBackupsExcess, Tier: "safe", Scope: "db_file", Count: int64(inv.Cache["backups"].Count), Bytes: inv.Cache["backups"].Bytes, Samples: inv.Samples("backups", 5)},
		{ID: queueReleased, Tier: "safe", Scope: "disk", Count: int64(inv.Cache["released"].Count), Bytes: inv.Cache["released"].Bytes, Samples: inv.Samples("released", 5)},
		{ID: queueThumbs, Tier: "safe", Scope: "disk", Count: int64(inv.Cache["thumbs"].Count), Bytes: inv.Cache["thumbs"].Bytes, Samples: inv.Samples("thumbs", 5)},
		{ID: queueLogsStacks, Tier: "safe", Scope: "disk", Count: logsCount, Bytes: logsBytes, Samples: logsSamples},
		{ID: queueTransientLegacyDB, Tier: "safe", Scope: "db_rows", Count: transientCount, Bytes: transientBytes, NeedsVacuum: true, Samples: transientSamples},
		// L2 caution
		{ID: queueHoldOutLogs, Tier: "caution", Scope: "disk", Count: int64(arch.OutLogs.Count), Bytes: arch.OutLogs.Bytes, Samples: arch.OutLogSamples},
		{ID: queueLinksUnreferenced, Tier: "caution", Scope: "disk", Count: linksCount, Bytes: linksBytes, Samples: linksSamples},
		{ID: queueInjectionsDB, Tier: "caution", Scope: "db_rows", Count: db.InjectionsCount, Bytes: db.InjectionsBytes, NeedsVacuum: true, Samples: injSamples},
		{ID: queueFTSArchivedDB, Tier: "caution", Scope: "db_rows", Count: db.ArchivedFTSMessages, Bytes: db.ArchivedFTSBytes, NeedsVacuum: true, Samples: ftsSamples},
		{ID: queueRemoteDSH, Tier: "caution", Scope: "disk", Count: int64(inv.Cache["remote_dsh"].Count), Bytes: inv.Cache["remote_dsh"].Bytes, Samples: inv.Samples("remote_dsh", 5)},
	}
	var total int64 = freelist
	for _, it := range items {
		total += it.Bytes
	}
	return items, total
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
