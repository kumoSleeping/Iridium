package session

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/hold"
	"github.com/kumoSleeping/iridium/internal/storage"
)

type ArchivePreview struct {
	ID     string    `json:"id"`
	Agent  api.Agent `json:"agent"`
	At     int64     `json:"at"`
	Bytes  int64     `json:"bytes"`
	Native bool      `json:"native"`
}

type ArchiveSpace struct {
	Output        int64            `json:"output"` // out.log bytes included in Active and Archived
	Candidates    []ArchivePreview `json:"candidates,omitempty"`
	Active        storage.Volume   `json:"active"`
	Archived      storage.Volume   `json:"archived"`
	Eligible      storage.Volume   `json:"eligible"`
	OutLogs       storage.Volume   `json:"outLogs"`
	OutLogSamples []string         `json:"outLogSamples,omitempty"`
	HoldOnly      int              `json:"holdOnly"`
	Incomplete    bool             `json:"holdIncomplete,omitempty"`
	entries       []archiveEntry
	outLogEntries []outLogEntry
}
type archiveEntry struct {
	h      *Hosted
	as     string
	stamps map[string]int64
	files  []storage.Entry
}
type outLogEntry struct {
	id       string
	h        *Hosted
	orphan   bool
	cleanOut bool
	files    []storage.Entry
	bytes    int64
	sample   string
}

var archiveID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,160}$`)

// ArchiveSpace never materializes transcripts. Only explicitly hidden local
// hosted sessions are deletion candidates; undiscovered history is not consent.
func (m *Manager) ArchiveSpace(ctx context.Context, a api.Agent, before int64, protected map[string]bool) (ArchiveSpace, error) {
	var out ArchiveSpace
	vis, err := m.o.Store.Visibility()
	if err != nil {
		return out, err
	}
	holdBase := m.holdRoot()
	m.mu.Lock()
	list := make([]*Hosted, 0, len(m.hosted))
	known := make(map[string]bool, len(m.hosted))
	for id, h := range m.hosted {
		list = append(list, h)
		known[id] = true
	}
	m.mu.Unlock()
	uses := map[string]int{}
	for _, h := range list {
		for _, k := range h.keys() {
			uses[k]++
		}
	}
	for _, h := range list {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		h.mu.Lock()
		mt, live := h.meta, h.live || h.starting || h.restarting || !h.caught.Load() || len(h.queue) > 0
		h.mu.Unlock()
		if !archiveID.MatchString(h.id) || h.dir != filepath.Join(holdBase, h.id) {
			continue
		}
		dir, err := storage.InspectUnder(ctx, holdBase, h.dir, true)
		if err != nil {
			out.Incomplete = true
			continue
		}
		if info, err := os.Lstat(filepath.Join(h.dir, hold.FileOutLog)); err == nil && info.Mode().IsRegular() {
			out.Output += info.Size()
		}
		// Stopped local sessions (archived or unarchived) may safely drop in.log, and also out.log
		// when their verified native transcript exists on disk.
		if !live && mt.Machine == "" && (a == "" || a == mt.Agent) && !h.removed.Load() {
			cleanOut := false
			if path, perr := h.findTranscript(); perr == nil && storage.Native(mt.Agent, h.discoveredAs(), path) {
				cleanOut = true
			}
			var logFiles []storage.Entry
			var logBytes int64
			var names []string
			if cleanOut {
				if lf, lerr := storage.InspectUnder(ctx, holdBase, filepath.Join(h.dir, hold.FileOutLog), false); lerr == nil && lf.Bytes > 0 {
					logFiles = append(logFiles, lf)
					logBytes += lf.Bytes
					names = append(names, hold.FileOutLog)
				}
			}
			if inf, ierr := storage.InspectUnder(ctx, holdBase, filepath.Join(h.dir, hold.FileInLog), false); ierr == nil && inf.Bytes > 0 {
				logFiles = append(logFiles, inf)
				logBytes += inf.Bytes
				names = append(names, hold.FileInLog)
			}
			if logBytes > 0 {
				out.OutLogs.Add(logBytes)
				out.outLogEntries = append(out.outLogEntries, outLogEntry{
					id:       h.id,
					h:        h,
					cleanOut: cleanOut,
					files:    logFiles,
					bytes:    logBytes,
					sample:   fmt.Sprintf("hold/%s/%s (%.1f MB)", h.id, strings.Join(names, "+"), float64(logBytes)/(1024*1024)),
				})
			}
		}
		if live || h.shownIn(vis) {
			out.Active.Add(dir.Bytes)
			continue
		}
		out.Archived.Add(dir.Bytes)
		if mt.Machine != "" || a != "" && a != mt.Agent || h.removed.Load() {
			continue
		}
		x := archiveEntry{h: h, as: h.discoveredAs(), stamps: map[string]int64{}, files: []storage.Entry{dir}}
		keys := h.keys()
		for _, id := range keys {
			row, ok := vis.Row(string(mt.Agent), id)
			if !ok || row.Shown || row.At <= 0 || row.At > before || row.QuietUntil > time.Now().UnixMilli() || protected[id] || uses[id] != 1 || !archiveID.MatchString(id) {
				break
			}
			x.stamps[id] = row.At
		}
		if len(x.stamps) != len(keys) {
			continue
		}
		path, err := h.findTranscript()
		if err != nil {
			continue
		}
		size := dir.Bytes
		if storage.Native(mt.Agent, x.as, path) {
			file, err := storage.Inspect(ctx, path, false)
			if err != nil {
				continue
			}
			x.files = append(x.files, file)
			size += file.Bytes
		} else {
			out.HoldOnly++
		}
		out.Candidates = append(out.Candidates, ArchivePreview{ID: h.id, Agent: mt.Agent, At: x.stamps[h.id], Bytes: size, Native: len(x.files) == 2})
		out.Eligible.Add(size)
		out.entries = append(out.entries, x)
	}
	// Scan orphaned hold/<dir> directories on disk that are not live and belong to no known session.
	if a == "" && holdBase != "" {
		if ds, rerr := os.ReadDir(holdBase); rerr == nil {
			for _, d := range ds {
				if err := ctx.Err(); err != nil {
					return out, err
				}
				if !d.IsDir() {
					continue
				}
				id := d.Name()
				if known[id] || !archiveID.MatchString(id) {
					continue
				}
				dirPath := filepath.Join(holdBase, id)
				if m.isActiveTransientHold(id, dirPath) || hold.Alive(dirPath) {
					continue
				}
				dx, ierr := storage.InspectUnder(ctx, holdBase, dirPath, true)
				if ierr != nil {
					continue
				}
				out.OutLogs.Add(dx.Bytes)
				out.outLogEntries = append(out.outLogEntries, outLogEntry{
					id:     id,
					orphan: true,
					files:  []storage.Entry{dx},
					bytes:  dx.Bytes,
					sample: fmt.Sprintf("hold/%s/ (orphan, %.1f MB)", id, float64(dx.Bytes)/(1024*1024)),
				})
			}
		}
	}
	if len(out.outLogEntries) > 0 {
		sorted := slices.Clone(out.outLogEntries)
		slices.SortFunc(sorted, func(a, b outLogEntry) int { return cmp.Compare(b.bytes, a.bytes) })
		limit := min(len(sorted), 5)
		out.OutLogSamples = make([]string, 0, limit)
		for _, e := range sorted[:limit] {
			out.OutLogSamples = append(out.OutLogSamples, e.sample)
		}
	}
	return out, nil
}

func (m *Manager) isActiveTransientHold(id, dirPath string) bool {
	transient := false
	for _, prefix := range []string{"models-", "quota-", "once-", "proc-", "sh-"} {
		if strings.HasPrefix(id, prefix) {
			transient = true
			break
		}
	}
	if !transient {
		return false
	}
	unit := m.o.UnitPrefix + id
	m.probeMu.Lock()
	probing := m.probing[unit]
	m.probeMu.Unlock()
	if probing {
		return true
	}
	if strings.HasPrefix(id, "sh-") {
		m.shell.mu.Lock()
		_, tracked := m.shell.runs[id]
		m.shell.mu.Unlock()
		if tracked {
			return true
		}
	}
	if st, err := os.Lstat(dirPath); err == nil && time.Since(st.ModTime()) < time.Hour {
		return true
	}
	return false
}

// CleanOutLogs removes stopped session hold logs (out.log + in.log on native sessions, in.log on
// own-record sessions) and dead orphaned hold/<dir> directories captured in plan.
func (m *Manager) CleanOutLogs(ctx context.Context, plan ArchiveSpace) (int, error) {
	n := 0
	for _, x := range plan.outLogEntries {
		if err := ctx.Err(); err != nil {
			return n, err
		}
		if err := m.cleanOneOutLog(ctx, x); err != nil {
			return n, fmt.Errorf("%s: %w", x.id, err)
		}
		n++
	}
	return n, nil
}

func (m *Manager) cleanOneOutLog(ctx context.Context, x outLogEntry) error {
	if x.orphan {
		if m.Known(x.id) || len(x.files) != 1 || m.isActiveTransientHold(x.id, x.files[0].Path) {
			return errors.New("orphan hold directory became active")
		}
		if !x.files[0].Current(ctx) {
			return errors.New("orphan hold directory changed; rescan required")
		}
		unlock, ok := tryHoldDirLock(x.files[0].Path)
		if !ok {
			return errors.New("holder lock busy")
		}
		// Release open lock FD before removing the directory (required on Windows).
		unlock()
		root, err := os.OpenRoot(m.holdRoot())
		if err != nil {
			return err
		}
		defer root.Close()
		return root.RemoveAll(x.id)
	}
	h := x.h
	if h == nil || h.m != m {
		return ErrNotFound
	}
	if !h.qmu.TryLock() {
		return errors.New("input in progress")
	}
	defer h.qmu.Unlock()
	h.startMu.Lock()
	defer h.startMu.Unlock()
	h.mu.Lock()
	active := h.live || h.starting || h.restarting || !h.caught.Load() || h.meta.Machine != "" || len(h.queue) != 0 || h.removed.Load()
	h.mu.Unlock()
	if active {
		return errors.New("session state changed")
	}
	for _, f := range x.files {
		if !f.Current(ctx) {
			return errors.New("hold log changed; rescan required")
		}
	}
	unlock, ok := tryHoldDirLock(h.dir)
	if !ok {
		return errors.New("holder lock busy")
	}
	defer unlock()
	cleanStoppedHoldFiles(h.dir, x.cleanOut)
	return nil
}

// PurgeArchives uses only the captured plan. New archives cannot join it.
func (m *Manager) PurgeArchives(ctx context.Context, plan ArchiveSpace) (n int, err error) {
	defer func() {
		m.PublishListNow()
	}()
	for _, x := range plan.entries {
		if err = ctx.Err(); err != nil {
			return
		}
		if err = m.purgeOne(ctx, x); err != nil {
			return n, fmt.Errorf("%s: %w", x.h.id, err)
		}
		n++
	}
	return
}

func (m *Manager) purgeOne(ctx context.Context, x archiveEntry) error {
	h := x.h
	if h.m != m {
		return ErrNotFound
	}
	if !h.qmu.TryLock() {
		return errors.New("input in progress")
	}
	defer h.qmu.Unlock()
	h.startMu.Lock()
	defer h.startMu.Unlock()
	h.mu.Lock()
	active := h.live || h.starting || h.meta.Machine != "" || len(h.queue) != 0 || h.removed.Load()
	h.mu.Unlock()
	if active || h.discoveredAs() != x.as {
		return errors.New("session state changed")
	}
	if path, err := h.findTranscript(); err != nil || len(x.files) == 2 && path != x.files[1].Path || len(x.files) == 1 && storage.Native(h.meta.Agent, x.as, path) {
		return errors.New("transcript changed")
	}
	for _, f := range x.files {
		if !f.Current(ctx) {
			return errors.New("files changed; rescan required")
		}
	}
	// A holder may outlive the daemon. Never move its directory while it has the lock.
	unlock, ok := tryHoldDirLock(h.dir)
	if !ok {
		return errors.New("holder lock busy")
	}
	defer unlock()
	h.pubMu.Lock()
	defer h.pubMu.Unlock()
	staged := []string{}
	err := m.o.Store.DropArchive(string(h.meta.Agent), x.stamps, HeldKey, len(x.files) == 1, func() error {
		for _, f := range x.files {
			// Sibling renames stay on the same volume, even for native transcripts.
			tmp := filepath.Join(filepath.Dir(f.Path), ".iridium-delete-"+newUUID())
			if err := os.Rename(f.Path, tmp); err != nil {
				return err
			}
			staged = append(staged, tmp)
		}
		return nil
	})
	if err != nil {
		for i, p := range staged {
			err = errors.Join(err, os.Rename(p, x.files[i].Path))
		}
		return err
	}
	h.retireLocked()
	for _, p := range staged {
		err = errors.Join(err, os.RemoveAll(p))
	}
	return err
}
