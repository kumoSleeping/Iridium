package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"strconv"

	"github.com/kumoSleeping/iridium/internal/access"
	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/fault"
	"github.com/kumoSleeping/iridium/internal/files"
	"github.com/kumoSleeping/iridium/internal/folder"
	serverlink "github.com/kumoSleeping/iridium/internal/link"
	"github.com/kumoSleeping/iridium/internal/place"
	"github.com/kumoSleeping/iridium/internal/session"
	"github.com/kumoSleeping/iridium/internal/sessions"
)

// now is B's link as kept now; taken away, one that shares nothing.
func (p linkPeer) now() serverlink.Link {
	if p.s.links != nil {
		if l, ok := p.s.links.Get(p.l.ID); ok {
			return l
		}
	}
	return serverlink.Link{ID: p.l.ID}
}

// folderWire is a folder served over HTTP (/v1/internal/files/{stat,read,write,commit,mkdir}): at
// resolves a path asked to a folder and the whole path there (overWire: placeFolder's, authorized
// live by Server.uses).
type folderWire struct {
	at func(ctx context.Context, path string) (folder.Folder, string, error)
}

func (x folderWire) FolderList(ctx context.Context, path string) (api.DirListing, error) {
	fold, path, err := x.at(ctx, path)
	if err != nil {
		return api.DirListing{}, err
	}
	return fold.List(ctx, path)
}

func (x folderWire) FolderStat(ctx context.Context, path string) (api.DirEntry, error) {
	fold, path, err := x.at(ctx, path)
	if err != nil {
		return api.DirEntry{}, err
	}
	return fold.Stat(ctx, path)
}

// FolderRead: length bytes (at most sessions.MaxFolderRead) of the file at path from offset,
// fewer at its end.
func (x folderWire) FolderRead(ctx context.Context, path string, offset, length int64) ([]byte, error) {
	if offset < 0 || length < 0 {
		return nil, fmt.Errorf("%w: offset, length: not below 0", session.ErrBadRequest)
	}
	fold, path, err := x.at(ctx, path)
	if err != nil {
		return nil, err
	}
	f, err := fold.Open(ctx, path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b := make([]byte, min(length, sessions.MaxFolderRead))
	n, err := f.ReadAt(b, offset)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return b[:n], nil
}

// FolderWrite: a new file at path of r's size bytes, never over one (folder.Folder's Write).
func (x folderWire) FolderWrite(ctx context.Context, path string, r io.Reader, size int64) error {
	if size < 0 {
		return fmt.Errorf("%w: size: not below 0", session.ErrBadRequest)
	}
	fold, path, err := x.at(ctx, path)
	if err != nil {
		return err
	}
	if most := fold.WriteMax(); most > 0 && size > most {
		return fmt.Errorf("%w: %d bytes: to that computer at most %d (its Iridium is older)", files.ErrTooLarge, size, most)
	}
	return fold.Write(ctx, path, r, size)
}

// FolderMkdir: a folder made at path, its parent there.
func (x folderWire) FolderMkdir(ctx context.Context, path string) error {
	fold, path, err := x.at(ctx, path)
	if err != nil {
		return err
	}
	return fold.Mkdir(ctx, path)
}

// overWire is GET files/stat, GET files/read?offset&length, PUT files/write?size (the body),
// PUT files/commit?base and POST files/mkdir, each ?path a place: the folder over the wire on
// HTTP, its places as for the caller (placeFolder).
func (s *Server) overWire(w http.ResponseWriter, r *http.Request) {
	q, ctx, c := r.URL.Query(), r.Context(), callerOf(r)
	x := folderWire{func(ctx context.Context, p string) (folder.Folder, string, error) { return s.placeFolder(ctx, c, p) }}
	num := func(k string) int64 {
		n, err := strconv.ParseInt(q.Get(k), 10, 64)
		if err != nil {
			return -1
		}
		return n
	}
	var err error
	switch p := q.Get("path"); path.Base(r.URL.Path) {
	case "stat":
		var e api.DirEntry
		if e, err = x.FolderStat(ctx, p); err == nil {
			reply(w, http.StatusOK, e)
			return
		}
	case "read":
		var b []byte
		if b, err = x.FolderRead(ctx, p, num("offset"), num("length")); err == nil {
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(b)
			return
		}
	case "commit":
		fold, name := s.folderPlace(w, r, p)
		if fold == nil {
			return
		}
		data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, sessions.MaxFolderRead))
		if err != nil {
			refuse(w, fault.TooLarge, err.Error())
			return
		}
		if s.commitFile(w, r, fold, name, q.Get("base"), data) {
			w.WriteHeader(http.StatusNoContent)
		}
		return
	case "write":
		if err = x.FolderWrite(ctx, p, r.Body, num("size")); err == nil {
			w.WriteHeader(http.StatusNoContent)
			return
		}
	case "mkdir":
		if err = x.FolderMkdir(ctx, p); err == nil {
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}
	s.folderFault(w, r, err)
}

// linkCwd resolves folder dir when B opens a session here with an explicit Cwd (#99, #121, #208).
// Shared folder groups do not govern machine access: callers with Admin on this Link may pick any
// valid absolute directory on this host (guarded by pathsafe); non-admin callers must omit Cwd.
func (p linkPeer) linkCwd(ctx context.Context, dir string) (string, error) {
	if !p.callerAdmin {
		return "", &access.Denied{What: "starting an agent in a folder here", Need: access.NeedBash}
	}
	rest := dir
	if name, sub, ok := place.Split(dir); ok {
		comp, _, at := place.Ref(name)
		if !at {
			return "", fmt.Errorf("%w: cwd %q: (%v)", session.ErrBadRequest, dir, place.Whole(dir, place.At(name, p.s.ownName())))
		}
		if !place.IsHost(comp) {
			return "", fmt.Errorf("%w: cwd %q: a folder at a computer here; an agent runs on this Iridium's own", session.ErrBadRequest, dir)
		}
		rest = sub
	}
	fold := folder.Host(p.s.files)
	resolved := fold.Native(rest)
	if !fold.IsAbs(resolved) {
		return "", fmt.Errorf("%w: cwd %q: a whole path", session.ErrBadRequest, dir)
	}
	st, err := fold.Stat(ctx, resolved)
	if err != nil {
		return "", fmt.Errorf("%w: cwd %q: %v", session.ErrBadRequest, dir, err)
	}
	if st.Type != "dir" {
		return "", fmt.Errorf("%w: cwd %q: no folder", session.ErrBadRequest, dir)
	}
	return resolved, nil
}
