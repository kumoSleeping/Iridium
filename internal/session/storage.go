package session

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/hold"
	"github.com/kumoSleeping/iridium/internal/platform"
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
	Candidates []ArchivePreview `json:"candidates,omitempty"`
	Active     storage.Volume   `json:"active"`
	Archived   storage.Volume   `json:"archived"`
	Eligible   storage.Volume   `json:"eligible"`
	HoldOnly   int              `json:"holdOnly"`
	Incomplete bool             `json:"holdIncomplete,omitempty"`
	entries    []archiveEntry
}
type archiveEntry struct {
	h      *Hosted
	as     string
	stamps map[string]int64
	files  []storage.Entry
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
	m.mu.Lock()
	list := make([]*Hosted, 0, len(m.hosted))
	for _, h := range m.hosted {
		list = append(list, h)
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
		mt, live := h.meta, h.live || h.starting || len(h.queue) > 0
		h.mu.Unlock()
		if !archiveID.MatchString(h.id) || h.dir != filepath.Join(m.holdRoot(), h.id) {
			continue
		}
		dir, err := storage.Inspect(ctx, h.dir, true)
		if err != nil {
			out.Incomplete = true
			continue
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
	return out, nil
}

// PurgeArchives uses only the captured plan. New archives cannot join it.
// On partial failure stop, rediscover the committed subset and require a rescan.
func (m *Manager) PurgeArchives(ctx context.Context, plan ArchiveSpace) (n int, err error) {
	defer func() {
		if sc, ok := m.o.Discovery.(scanner); ok {
			sc.Scan()
		}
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
	h.shownMu.Lock()
	defer h.shownMu.Unlock()
	h.mu.Lock()
	active := h.live || h.starting || h.meta.Machine != "" || len(h.queue) != 0 || h.removed.Load()
	h.mu.Unlock()
	if active || h.discoveredAs() != x.as {
		return errors.New("session state changed")
	}
	if f := m.finder(); f != nil {
		if err := f.Free(x.as); err != nil {
			return err
		}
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
	lock := filepath.Join(h.dir, hold.FileLock)
	if st, err := os.Lstat(lock); err == nil {
		if !st.Mode().IsRegular() {
			return errors.New("invalid holder lock")
		}
		unlock, err := platform.TryLock(lock)
		if err != nil {
			return err
		}
		defer unlock()
	} else if !os.IsNotExist(err) {
		return err
	}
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
	h.removed.Store(true)
	h.hidSeq.Add(1)
	m.mu.Lock()
	delete(m.hosted, h.id)
	m.mu.Unlock()
	for id := range x.stamps {
		m.o.Hub.Delete("session:" + id)
		m.o.Hub.Delete("context:" + id)
	}
	for _, p := range staged {
		err = errors.Join(err, os.RemoveAll(p))
	}
	return err
}
