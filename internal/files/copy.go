package files

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"

	"github.com/kumoSleeping/iridium/internal/access"
	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/pathsafe"
)

// Pieces returns the preferred read size in bytes, or 0 for no preference.
// On a connected computer each read is a round trip.
func Pieces(r io.Reader) int {
	if p, ok := r.(interface{ Pieces() int }); ok {
		return p.Pieces()
	}
	return 0
}

type beforeCommitKey struct{}

// WithBeforeCommit attaches a check run immediately before final file commit.
func WithBeforeCommit(ctx context.Context, fn func() error) context.Context {
	if fn == nil {
		return ctx
	}
	prev, _ := ctx.Value(beforeCommitKey{}).(func() error)
	if prev == nil {
		return context.WithValue(ctx, beforeCommitKey{}, fn)
	}
	return context.WithValue(ctx, beforeCommitKey{}, func() error {
		if err := prev(); err != nil {
			return err
		}
		return fn()
	})
}

// BeforeCommit runs any pre-commit checks attached to ctx.
func BeforeCommit(ctx context.Context) error {
	if fn, _ := ctx.Value(beforeCommitKey{}).(func() error); fn != nil {
		return fn()
	}
	return nil
}

// WriteResumable makes the new file to (absolute) of the size bytes src has, the guard's way:
// written to a part beside it (.<name>.<key>.part), then linked into place, never over a file.
// A part an earlier write of the same key left, cut off, is taken up again: src is read from
// where it ends, in pieces of buf bytes. perm is the file's mode. done is told the bytes there
// so far. It gives the whole file's sha256. key must be one plain name (hex): the same key, the
// same src and to. When scope is given, the resolved destination must stay within those roots.
func (s *Service) WriteResumable(ctx context.Context, to, key string, src io.ReaderAt, size int64, perm os.FileMode, buf int, done func(int64), scope ...string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	p, err := s.Guarded(to, scope...)
	if err != nil {
		return "", err
	}
	if _, err := os.Lstat(p); err == nil {
		return "", fmt.Errorf("%w: %s", ErrExists, to)
	}
	tmp := filepath.Join(filepath.Dir(p), "."+filepath.Base(p)+"."+key+".part")
	out, err := os.OpenFile(tmp, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return "", err
	}
	defer out.Close()
	have, err := out.Seek(0, io.SeekEnd)
	if err != nil {
		return "", err
	}
	if have > size {
		if err := out.Truncate(0); err != nil {
			return "", err
		}
		have = 0
	}
	h := sha256.New()
	// What an earlier run wrote counts towards the sum.
	if _, err := io.Copy(h, io.NewSectionReader(out, 0, have)); err != nil {
		return "", err
	}
	done(have)
	if _, err := out.Seek(have, io.SeekStart); err != nil {
		return "", err
	}
	in := &counted{ctx: ctx, r: io.NewSectionReader(src, have, size-have), n: have, done: done}
	if _, err := io.CopyBuffer(struct{ io.Writer }{io.MultiWriter(out, h)}, in, make([]byte, max(1, buf))); err != nil {
		var denied *access.Denied
		var statusErr interface{ HTTPStatus() int }
		if BeforeCommit(ctx) != nil || errors.Is(err, pathsafe.ErrOutside) || errors.Is(err, pathsafe.ErrDenied) ||
			errors.As(err, &denied) || (errors.As(err, &statusErr) && statusErr.HTTPStatus() == 403) {
			_ = out.Close()
			_ = os.Remove(tmp)
		}
		return "", err
	}
	if in.n != size {
		return "", fmt.Errorf("%s changed while it was copied: %d of %d bytes", to, in.n, size)
	}
	if err := out.Sync(); err != nil {
		return "", err
	}
	_ = out.Chmod(perm)
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := BeforeCommit(ctx); err != nil {
		_ = out.Close()
		_ = os.Remove(tmp)
		return "", err
	}
	if p, err = s.Guarded(to, scope...); err != nil {
		return "", err
	}
	if err := os.Link(tmp, p); err != nil {
		return "", fmt.Errorf("%w: %v", ErrExists, err)
	}
	os.Remove(tmp)
	sum := sumOf(h)
	if ft, err := os.Stat(p); err == nil {
		s.remember(sumKey{p, ft.Size(), ft.ModTime().UnixNano()}, sum)
	}
	return sum, nil
}

// counted is r read on while ctx is not done, n the bytes so far, each told to done.
type counted struct {
	ctx  context.Context
	r    io.Reader
	n    int64
	done func(int64)
}

func (c *counted) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := c.r.Read(p)
	if cerr := c.ctx.Err(); cerr != nil {
		return 0, cerr
	}
	if n > 0 {
		c.n += int64(n)
		c.done(c.n)
	}
	return n, err
}

// List is one level of the directory at path: name, size, time and type of each entry.
// When scope is given, the resolved path must also lie inside one of those roots.
func (s *Service) List(path string, scope ...string) (api.DirListing, error) {
	return s.list(path, false, scope...)
}

// Browse is List for the web file browser: it omits dot entries (a path through one is read as
// any, kumo #4740),
// and for an ancestor outside scope lists only the next path components leading to readable
// directories (with Open false), leaving ordinary List untouched for ir and internal reads.
func (s *Service) Browse(path string, scope ...string) (api.DirListing, error) {
	if filepath.Separator == '\\' && path == "/" {
		drives, err := pathsafe.BrowserDrives(s.o.Guard.BrowserRoots(scope), func(root string) (string, error) { return s.Guarded(root, scope...) })
		if err != nil {
			return api.DirListing{}, err
		}
		out := api.DirListing{Path: "/", Entries: []api.DirEntry{}, ReadOnly: true}
		for _, name := range drives {
			out.Entries = append(out.Entries, api.DirEntry{Name: name, Type: "dir"})
		}
		return out, nil
	}
	return s.list(path, true, scope...)
}

func (s *Service) list(path string, browser bool, scope ...string) (api.DirListing, error) {
	if !filepath.IsAbs(path) {
		return api.DirListing{}, fmt.Errorf("%w: the path must be absolute", ErrBad)
	}
	path = filepath.Clean(path)
	real, err := s.Guarded(path, scope...)
	if err != nil {
		if browser && errors.Is(err, pathsafe.ErrOutside) {
			children := pathsafe.BrowserChildren(path, s.o.Guard.BrowserRoots(scope), func(root string) (string, error) {
				return s.Guarded(root, scope...)
			})
			if len(children) > 0 {
				out := api.DirListing{Path: path, Entries: make([]api.DirEntry, 0, len(children))}
				for _, name := range children {
					out.Entries = append(out.Entries, api.DirEntry{Name: name, Type: "dir"})
				}
				return out, nil
			}
		}
		return api.DirListing{}, err
	}
	ents, err := os.ReadDir(real)
	if err != nil {
		return api.DirListing{}, err
	}
	out := api.DirListing{Path: path, Entries: []api.DirEntry{}, Open: true, ReadOnly: !writable(real)}
	for _, e := range ents {
		if browser && pathsafe.BrowserHidden(e.Name()) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		out.Entries = append(out.Entries, Entry(e.Name(), info))
	}
	return out, nil
}

// Entry is info as a listing has it, named name: its type file, dir, link or other; a
// directory's size 0.
func Entry(name string, info os.FileInfo) api.DirEntry {
	t := "other"
	switch m := info.Mode(); {
	case m.IsRegular():
		t = "file"
	case m.IsDir():
		t = "dir"
	case m&os.ModeSymlink != 0:
		t = "link"
	}
	size := info.Size()
	if t == "dir" {
		size = 0
	}
	return api.DirEntry{Name: name, Size: size, Mtime: info.ModTime().UnixMilli(), Type: t}
}

// Guarded is path, absolute, as the guard lets it be read or written here (the copies across
// machines' side on this one); when scope is given, the resolved path must also lie inside one of
// those roots.
func (s *Service) Guarded(path string, scope ...string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("%w: paths must be absolute", ErrBad)
	}
	return s.o.Guard.Check(filepath.Clean(path), scope...)
}

func sumOf(h hash.Hash) string { return hex.EncodeToString(h.Sum(nil)) }
