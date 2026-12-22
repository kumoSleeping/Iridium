package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/fault"
	"github.com/kumoSleeping/iridium/internal/files"
	"github.com/kumoSleeping/iridium/internal/folder"
)

// copyEnd is one end of a copy: the folder at its place, the path there.
type copyEnd struct {
	fold folder.Folder
	path string
}

// copyOne copies file from (src, its Stat) to to: one copy (folder.Copies), here or at a computer,
// either way, which goes on if its asker goes away, and which the same asked again while it runs
// joins; this computer's part of one cut off is taken up again. to may be a folder there, which
// takes the file's name; nothing is written over; to's folder must be there. A file past what to
// takes (WriteMax: a computer whose executor writes no file in pieces takes one fs.write of at
// most folder.WriteWhole) is refused before anything is written. Its lines: a CopyProgress each,
// four a second; the last with the path and sha256, or the error.
func (s *Server) copyOne(w http.ResponseWriter, r *http.Request, from copyEnd, src api.DirEntry, to copyEnd) {
	ctx := r.Context()
	if most := to.fold.WriteMax(); most > 0 && src.Size > most {
		refuse(w, fault.TooLarge, fmt.Sprintf("%d bytes: to that computer at most %d (its Iridium is older)", src.Size, most))
		return
	}
	// The target: a new file, in a folder that is there (a folder given takes the source's name).
	if st, err := to.fold.Stat(ctx, to.path); err == nil && st.Type == "dir" {
		to.path = to.fold.Join(to.path, src.Name)
	}
	if _, err := to.fold.Stat(ctx, to.path); err == nil {
		refuse(w, fault.Exists, fmt.Sprintf("%v: %s", files.ErrExists, to.path))
		return
	} else if !folder.IsNotExist(err) {
		s.folderError(w, r, err)
		return
	}
	if dir := to.fold.Dir(to.path); dir != "" {
		st, err := to.fold.Stat(ctx, dir)
		if err != nil && !folder.IsNotExist(err) {
			s.folderError(w, r, err)
			return
		}
		if err != nil || st.Type != "dir" {
			refuse(w, fault.BadRequest, "no folder "+dir)
			return
		}
	}
	job := s.copies.Start(ctx, s.copyPrincipal(callerOf(r)), from.fold, from.path, src, to.fold, to.path)
	line := copyLines(w)
	res, err := waitCopy(ctx, job, line)
	if err != nil {
		res = api.CopyProgress{Error: err.Error()}
	}
	line(res)
}

// copyLines begins a copy's answer, its lines of CopyProgress (ndjson), and is what writes one.
func copyLines(w http.ResponseWriter) func(api.CopyProgress) {
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	enc := json.NewEncoder(w)
	return func(p api.CopyProgress) {
		_ = enc.Encode(p)
		_ = rc.Flush()
	}
}

// waitCopy is how job ended, its progress told four times a second meanwhile; ctx's error if
// the asker went away first, the job going on without it.
func waitCopy(ctx context.Context, job *folder.Copy, progress func(api.CopyProgress)) (api.CopyProgress, error) {
	t := time.NewTicker(250 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-job.Done():
			return job.Result()
		case <-ctx.Done():
			return api.CopyProgress{}, ctx.Err()
		case <-t.C:
			progress(job.Progress())
		}
	}
}

// copySeveral is POST /v1/internal/files/copy with Sources: each a place (folderPlace), then
// copyTree, each into To.
func (s *Server) copySeveral(w http.ResponseWriter, r *http.Request, req api.Copy) {
	var froms []copyEnd
	for _, p := range req.Sources {
		fold, path := s.folderPlace(w, r, p)
		if fold == nil {
			return
		}
		froms = append(froms, copyEnd{fold, path})
	}
	fold, path := s.folderPlace(w, r, req.To)
	if fold == nil {
		return
	}
	s.copyTree(w, r, froms, copyEnd{fold, path}, true)
}
