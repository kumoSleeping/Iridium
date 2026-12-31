package folder

import (
	"context"
	"fmt"
	"io"
	"os"
	"sync/atomic"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/files"
	"github.com/kumoSleeping/iridium/internal/pathsafe"
)

// checkQuantum is how many streamed bytes may pass between live ScopeCheck re-evaluations;
// final commit always re-checks unconditionally via files.WithBeforeCommit.
const checkQuantum = 4 << 20

// ScopeCheck reports the caller's live machine scope: whole true allows any path the underlying
// Folder permits; whole false restricts paths to roots. A non-nil error denies access.
type ScopeCheck func() (whole bool, roots []string, err error)

// Checked wraps f so every Folder operation, every streamed read or write piece, and final file
// commit re-queries check. Browser, Within, Computer() and package-private resumer are preserved.
func Checked(f Folder, check ScopeCheck) Folder {
	if f == nil || check == nil {
		return f
	}
	c := checked{f: f, check: check}
	if _, ok := f.(resumer); ok {
		return checkedResumer{c}
	}
	return c
}

type checked struct {
	f       Folder
	check   ScopeCheck
	browser bool
	scope   []string
}

type checkedResumer struct {
	checked
}

func (c checked) wrap(browser bool, scope []string) Folder {
	next := checked{f: c.f, check: c.check, browser: browser, scope: scope}
	if _, ok := c.f.(resumer); ok {
		return checkedResumer{next}
	}
	return next
}

func (c checked) App() string                  { return c.f.App() }
func (c checked) Computer() string             { return computerOf(c.f) }
func (c checked) IsAbs(p string) bool          { return c.f.IsAbs(p) }
func (c checked) Join(dir, name string) string { return c.f.Join(dir, name) }
func (c checked) Dir(p string) string          { return c.f.Dir(p) }
func (c checked) Page(p string) string         { return c.f.Page(p) }
func (c checked) WriteMax() int64              { return c.f.WriteMax() }

func (c checked) Native(p string) string {
	if p == "" {
		if r := c.Roots(); len(r) > 0 && c.f.App() != "" {
			return r[0]
		}
	}
	return c.f.Native(p)
}

func (c checked) Roots() []string {
	whole, roots, err := c.check()
	if err == nil && !whole && len(roots) > 0 {
		if len(c.scope) > 0 {
			return intersectScope(c.scope, roots)
		}
		return roots
	}
	return c.f.Roots()
}

func (c checked) Browser(scope ...string) Folder {
	s := scope
	if len(s) == 0 {
		s = c.scope
	} else if len(c.scope) > 0 {
		s = intersectScope(c.scope, scope)
	}
	return c.wrap(true, s)
}

func (c checked) Within(scope ...string) Folder {
	s := scope
	if len(c.scope) > 0 && len(scope) > 0 {
		s = intersectScope(c.scope, scope)
	}
	return c.wrap(c.browser, s)
}

func (c checked) target() (Folder, []string, bool, error) {
	whole, roots, err := c.check()
	if err != nil {
		return nil, nil, false, err
	}
	var eff []string
	if !whole {
		if len(roots) == 0 {
			return nil, nil, false, pathsafe.ErrOutside
		}
		if len(c.scope) == 0 {
			eff = roots
		} else {
			eff = intersectScope(c.scope, roots)
			if len(eff) == 0 {
				return nil, nil, false, pathsafe.ErrOutside
			}
		}
	} else {
		eff = c.scope
	}
	t := c.f
	if c.browser {
		t = t.Browser(eff...)
	} else if len(eff) > 0 {
		t = t.Within(eff...)
	}
	return t, eff, whole, nil
}

func (c checked) recheckPath(path string) error {
	t, eff, whole, err := c.target()
	if err != nil {
		return err
	}
	if h, ok := t.(host); ok {
		if !c.browser || len(eff) > 0 {
			_, err := h.fs.Guarded(path, eff...)
			return err
		}
		return nil
	}
	if !whole || len(eff) > 0 {
		for _, root := range eff {
			if pathsafe.Within(c.f.Page(path), c.f.Page(root)) || pathsafe.Within(path, root) {
				return nil
			}
		}
		return fmt.Errorf("%w: %s", pathsafe.ErrOutside, path)
	}
	return nil
}

func (c checked) Stat(ctx context.Context, path string) (api.DirEntry, error) {
	t, _, _, err := c.target()
	if err != nil {
		return api.DirEntry{}, err
	}
	return t.Stat(ctx, path)
}

func (c checked) List(ctx context.Context, path string) (api.DirListing, error) {
	t, _, _, err := c.target()
	if err != nil {
		return api.DirListing{}, err
	}
	return t.List(ctx, path)
}

func (c checked) Mkdir(ctx context.Context, path string) error {
	if c.browser {
		return errReadOnly
	}
	t, _, _, err := c.target()
	if err != nil {
		return err
	}
	return t.Mkdir(ctx, path)
}

func (c checked) Commit(ctx context.Context, path, base string, data []byte) error {
	if c.browser {
		return errReadOnly
	}
	t, _, _, err := c.target()
	if err != nil {
		return err
	}
	if err := c.recheckPath(path); err != nil {
		return err
	}
	return t.Commit(ctx, path, base, data)
}

func (c checked) Open(ctx context.Context, path string) (File, error) {
	t, _, _, err := c.target()
	if err != nil {
		return nil, err
	}
	f, err := t.Open(ctx, path)
	if err != nil {
		return nil, err
	}
	cf := checkedFile{File: f, pc: &pieceChecker{still: func() error { return c.recheckPath(path) }}}
	if n := files.Pieces(f); n > 0 {
		return checkedPieceFile{cf, n}, nil
	}
	return cf, nil
}

func (c checked) Write(ctx context.Context, path string, r io.Reader, size int64) error {
	if c.browser {
		return errReadOnly
	}
	t, _, _, err := c.target()
	if err != nil {
		return err
	}
	still := func() error { return c.recheckPath(path) }
	ctx = files.WithBeforeCommit(ctx, still)
	return t.Write(ctx, path, CheckStream(r, size, still), size)
}

func (c checkedResumer) resume(ctx context.Context, path, key string, src io.ReaderAt, size int64, perm os.FileMode, done func(int64)) (string, error) {
	if c.browser {
		return "", errReadOnly
	}
	t, _, _, err := c.target()
	if err != nil {
		return "", err
	}
	tr, ok := t.(resumer)
	if !ok {
		return "", errReadOnly
	}
	still := func() error { return c.recheckPath(path) }
	ctx = files.WithBeforeCommit(ctx, still)
	return tr.resume(ctx, path, key, checkedReaderAt{r: src, pc: &pieceChecker{still: still}}, size, perm, done)
}

type pieceChecker struct {
	still func() error
	bytes atomic.Int64
}

func (p *pieceChecker) before() error {
	for {
		cur := p.bytes.Load()
		if cur < checkQuantum {
			return nil
		}
		if p.bytes.CompareAndSwap(cur, cur%checkQuantum) {
			return p.still()
		}
	}
}

func (p *pieceChecker) add(n int) {
	if n > 0 {
		p.bytes.Add(int64(n))
	}
}

type checkedFile struct {
	File
	pc *pieceChecker
}

func (f checkedFile) Read(p []byte) (int, error) {
	if err := f.pc.before(); err != nil {
		return 0, err
	}
	n, err := f.File.Read(p)
	f.pc.add(n)
	return n, err
}

func (f checkedFile) ReadAt(p []byte, off int64) (int, error) {
	if err := f.pc.before(); err != nil {
		return 0, err
	}
	n, err := f.File.ReadAt(p, off)
	f.pc.add(n)
	return n, err
}

type checkedPieceFile struct {
	checkedFile
	pieces int
}

func (f checkedPieceFile) Pieces() int { return f.pieces }

// CheckStream wraps r so still is re-evaluated every checkQuantum bytes and right before yielding
// the final byte of size (or EOF), allowing a streaming write to abort before the receiver commits.
func CheckStream(r io.Reader, size int64, still func() error) io.Reader {
	if r == nil || still == nil {
		return r
	}
	return &checkedReader{r: r, pc: &pieceChecker{still: still}, size: size}
}

type checkedReader struct {
	r     io.Reader
	pc    *pieceChecker
	size  int64
	total atomic.Int64
}

func (r *checkedReader) Read(p []byte) (int, error) {
	if err := r.pc.before(); err != nil {
		return 0, err
	}
	n, err := r.r.Read(p)
	r.pc.add(n)
	if n > 0 && r.size > 0 && r.total.Add(int64(n)) >= r.size {
		if serr := r.pc.still(); serr != nil {
			return 0, serr
		}
	} else if err == io.EOF {
		if serr := r.pc.still(); serr != nil {
			return 0, serr
		}
	}
	return n, err
}

type checkedReaderAt struct {
	r  io.ReaderAt
	pc *pieceChecker
}

func (r checkedReaderAt) ReadAt(p []byte, off int64) (int, error) {
	if err := r.pc.before(); err != nil {
		return 0, err
	}
	n, err := r.r.ReadAt(p, off)
	r.pc.add(n)
	return n, err
}

// intersectScope returns the directory roots satisfying both a and b.
func intersectScope(a, b []string) []string {
	var out []string
	add := func(p string) {
		for _, have := range out {
			if have == p {
				return
			}
		}
		out = append(out, p)
	}
	for _, x := range a {
		for _, y := range b {
			switch {
			case pathsafe.Within(x, y):
				add(x)
			case pathsafe.Within(y, x):
				add(y)
			}
		}
	}
	return out
}
