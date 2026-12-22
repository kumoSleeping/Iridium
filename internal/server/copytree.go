package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/fault"
	"github.com/kumoSleeping/iridium/internal/folder"
)

// treeMost is the most files and folders one copy of folders takes.
const treeMost = 20000

// treeStep is one thing a copy of folders does: a folder made at dst, or the file at src written
// to dst.
type treeStep struct {
	dir      bool
	from     folder.Folder
	src, dst string
	file     api.DirEntry // a file's, as listed
}

// errTreeTooBig: a copy of folders past treeMost.
var errTreeTooBig = fault.New(fault.TooLarge, fmt.Sprintf("more than %d files and folders: copy fewer at a time", treeMost))

// copyTree is POST /v1/internal/files/copy for a folder, or for several (Copy.Sources; kumo,
// 2026-12-07): each walked where it is, its folders made and its files written where it goes
// (Folder.Write: beside, then put there whole), here or at a computer, either way. Never over
// anything: a target there already is 409 before anything is written. One source goes to to
// (to a folder there: into it, under its own name); several go into to, a folder (made if not
// there). Links and other non-files are left out (skipped). The same lines as copyFile, the last
// with the path, the bytes and the files.
func (s *Server) copyTree(w http.ResponseWriter, r *http.Request, froms []copyEnd, to copyEnd, several bool) {
	ctx := r.Context()
	type source struct {
		end  copyEnd
		name string
		dir  bool
		st   api.DirEntry
	}
	var srcs []source
	for _, f := range froms {
		st, err := f.fold.Stat(ctx, f.path)
		if err != nil {
			s.folderError(w, r, err)
			return
		}
		if st.Type != "file" && st.Type != "dir" {
			refuse(w, fault.BadRequest, "not a file or a folder: "+f.path)
			return
		}
		srcs = append(srcs, source{f, st.Name, st.Type == "dir", st})
	}
	// Where each goes.
	at, err := to.fold.Stat(ctx, to.path)
	there := err == nil
	if err != nil && !folder.IsNotExist(err) {
		s.folderError(w, r, err)
		return
	}
	if there && at.Type != "dir" {
		refuse(w, fault.Exists, "there already, not a folder: "+to.path)
		return
	}
	var steps []treeStep
	if several && !there {
		steps = append(steps, treeStep{dir: true, dst: to.path})
	}
	var total int64
	skipped := 0
	names := map[string]bool{}
	for _, src := range srcs {
		dst := to.path
		if several || there {
			if names[src.name] {
				refuse(w, fault.Exists, "two named "+src.name)
				return
			}
			names[src.name] = true
			dst = to.fold.Join(to.path, src.name)
			if _, err := to.fold.Stat(ctx, dst); err == nil {
				refuse(w, fault.Exists, "there already: "+dst)
				return
			} else if !folder.IsNotExist(err) {
				s.folderError(w, r, err)
				return
			}
		}
		if !src.dir {
			steps = append(steps, treeStep{from: src.end.fold, src: src.end.path, dst: dst, file: src.st})
			total += src.st.Size
			continue
		}
		n, err := walkTree(ctx, src.end.fold, src.end.path, to.fold, dst, &steps, &total)
		skipped += n
		if errors.Is(err, errTreeTooBig) {
			refuse(w, fault.TooLarge, err.Error())
			return
		}
		if err != nil {
			s.folderError(w, r, err)
			return
		}
	}
	files := 0
	for _, st := range steps {
		if !st.dir {
			files++
			if most := to.fold.WriteMax(); most > 0 && st.file.Size > most {
				refuse(w, fault.TooLarge, fmt.Sprintf("%s: %d bytes: to that computer at most %d (its Iridium is older)", st.src, st.file.Size, most))
				return
			}
		}
	}
	line := copyLines(w)
	var done int64
	for _, st := range steps {
		if st.dir {
			if err := to.fold.Mkdir(ctx, st.dst); err != nil {
				line(api.CopyProgress{Done: done, Size: total, Error: st.dst + ": " + err.Error()})
				return
			}
			continue
		}
		// Each file one copy (copyOne's): it goes on if the asker goes away; the rest do not.
		job := s.copies.Start(ctx, s.copyPrincipal(callerOf(r)), st.from, st.src, st.file, to.fold, st.dst)
		res, err := waitCopy(ctx, job, func(p api.CopyProgress) { line(api.CopyProgress{Done: done + p.Done, Size: total}) })
		if err != nil {
			line(api.CopyProgress{Done: done, Size: total, Error: st.src + ": " + err.Error()})
			return
		}
		done += res.Done
	}
	out := to.path
	if !several && there {
		out = to.fold.Join(to.path, srcs[0].name)
	}
	line(api.CopyProgress{Done: done, Size: done, Path: out, Files: files, Skipped: skipped})
}

// walkTree adds to steps the folder at path in fold copied to dst in into: dst made, then each
// file in it and each folder below, in turn; total, their bytes. How many were left out (links,
// others) is its count. More than treeMost steps is an error.
func walkTree(ctx context.Context, fold folder.Folder, path string, into folder.Folder, dst string, steps *[]treeStep, total *int64) (int, error) {
	*steps = append(*steps, treeStep{dir: true, dst: dst})
	l, err := fold.List(ctx, path)
	if err != nil {
		return 0, err
	}
	skipped := 0
	for _, e := range l.Entries {
		if len(*steps) > treeMost {
			return skipped, errTreeTooBig
		}
		src, to := fold.Join(path, e.Name), into.Join(dst, e.Name)
		switch e.Type {
		case "file":
			*steps = append(*steps, treeStep{from: fold, src: src, dst: to, file: e})
			*total += e.Size
		case "dir":
			n, err := walkTree(ctx, fold, src, into, to, steps, total)
			skipped += n
			if err != nil {
				return skipped, err
			}
		default:
			skipped++
		}
	}
	return skipped, nil
}
