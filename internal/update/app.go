package update

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"github.com/kumoSleeping/iridium/internal/macapp"
)

// A Mac's app (Iridium.app) updates to the files its release signed: the release's
// iridium-app-<GOOS>-<GOARCH>.zip (scripts/app-bundle.sh) unpacked beside the binary, its
// executable put in place as a binary is, then its Info.plist, _CodeSignature and Resources. Never
// signed again here: signed ad hoc, its designated requirement is the build's hash, and the access
// macOS gave it (辅助功能) is lost at each update; the release's certificate keeps it (kumo #379).
// Patches make a binary the release never signed: an app takes the zip whole.

// side is the directory of what the updater keeps of exe beside it: staged downloads, the binary
// before (Prev), a beta's marks. exe's own, but a Mac's app's: a file in the app its signature does
// not cover leaves it invalid ("file added"), the access macOS gave it with it, so outside, in
// ~/Library/Caches/Iridium/update (one volume with /Applications: renamed across; else copied).
func side(exe string) string {
	if !appsHere || macapp.Of(exe) == "" {
		return filepath.Dir(exe)
	}
	d, err := cacheDir()
	if err != nil {
		return filepath.Dir(exe)
	}
	d = filepath.Join(d, "Iridium", "update")
	if os.MkdirAll(d, 0o755) != nil {
		return filepath.Dir(exe)
	}
	return d
}

// sidePath is exe's side file named ext (iridium.prev): in side.
func sidePath(exe, ext string) string { return filepath.Join(side(exe), filepath.Base(exe)+ext) }

// appStage names the directory an app's zip is unpacked into, in side.
const appStage = staging + "app-"

// appsHere: is this a system whose app updates by its zip (a Mac)? cacheDir: where side keeps
// an app's.
var (
	appsHere = runtime.GOOS == "darwin"
	cacheDir = os.UserCacheDir
)

// resolveExe resolves symlinks on raw EXCEPT when a standalone daemon path named binName (such as
// ~/.local/opt/iridium/iridium) is a legacy symlink pointing inside a macOS .app bundle: stopping
// at the symlink path ensures daemon updates atomically replace ~/.local/opt/iridium/iridium as a
// standalone binary file rather than writing through the symlink into /Applications/Iridium.app.
func resolveExe(raw string) (string, error) {
	p, err := filepath.Abs(raw)
	if err != nil {
		return "", err
	}
	if !appsHere || macapp.Of(p) != "" {
		if r, err := filepath.EvalSymlinks(p); err == nil {
			return r, nil
		}
		return p, nil
	}
	cur := p
	for range 32 {
		if dir, err := filepath.EvalSymlinks(filepath.Dir(cur)); err == nil {
			cur = filepath.Join(dir, filepath.Base(cur))
		}
		fi, err := os.Lstat(cur)
		if err != nil {
			return "", err
		}
		if fi.Mode()&os.ModeSymlink == 0 {
			return cur, nil
		}
		target, err := os.Readlink(cur)
		if err != nil {
			return "", err
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(filepath.Dir(cur), target)
		}
		target = filepath.Clean(target)
		resolvedTarget := target
		if r, err := filepath.EvalSymlinks(target); err == nil {
			resolvedTarget = r
		}
		if filepath.Base(cur) == binName && (macapp.Of(target) != "" || macapp.Of(resolvedTarget) != "") {
			return cur, nil
		}
		cur = target
	}
	return filepath.EvalSymlinks(p)
}

// appAsset is m's app zip for this platform, when exe is in a Mac's app (and false otherwise:
// the binary, signed again in place, as before the release had its certificate).
func (m Manifest) appAsset(exe string) (Asset, bool) {
	if !appsHere || macapp.Of(exe) == "" {
		return Asset{}, false
	}
	a, ok := m.Apps[runtime.GOOS+"-"+runtime.GOARCH]
	return a, ok && a.URL != "" && len(a.SHA256) == 64
}

// appPlatform is the GOOS-GOARCH of iridium-app-<GOOS>-<GOARCH>.zip.
func appPlatform(name string) (string, bool) {
	rest, ok := strings.CutPrefix(name, "iridium-app-")
	if !ok {
		return "", false
	}
	rest, ok = strings.CutSuffix(rest, ".zip")
	if !ok || strings.ContainsAny(rest, ".") || strings.Count(rest, "-") != 1 {
		return "", false
	}
	return rest, true
}

// stageApp downloads a (checked against its sha256), unpacks it into a new directory beside exe
// and gives the path of the binary in it.
func (u *Updater) stageApp(ctx context.Context, a Asset, exe string) (string, error) {
	dir := side(exe)
	z, err := u.fetch(ctx, a, dir, "", true)
	if err != nil {
		return "", err
	}
	defer os.Remove(z)
	root, err := os.MkdirTemp(dir, appStage+"*")
	if err != nil {
		return "", err
	}
	app, err := unzipApp(z, root)
	if err != nil {
		os.RemoveAll(root)
		return "", err
	}
	return filepath.Join(app, "Contents", "MacOS", binName), nil
}

// unzipApp unpacks the zip at z into root, modes kept, and gives the app in it (root/X.app).
func unzipApp(z, root string) (string, error) {
	r, err := zip.OpenReader(z)
	if err != nil {
		return "", err
	}
	defer r.Close()
	app := ""
	for _, f := range r.File {
		name := strings.TrimSuffix(f.Name, "/")
		if !filepath.IsLocal(name) {
			return "", fmt.Errorf("the app's zip has %q", f.Name)
		}
		top, _, _ := strings.Cut(name, "/")
		if !strings.HasSuffix(top, ".app") || app != "" && top != filepath.Base(app) {
			return "", fmt.Errorf("the app's zip has %q", f.Name)
		}
		app = filepath.Join(root, top)
		p := filepath.Join(root, filepath.FromSlash(name))
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(p, 0o755); err != nil {
				return "", err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return "", err
		}
		if err := unzipFile(f, p); err != nil {
			return "", err
		}
	}
	if app == "" {
		return "", errors.New("the app's zip is empty")
	}
	if _, err := os.Stat(filepath.Join(app, "Contents", "MacOS", binName)); err != nil {
		return "", fmt.Errorf("the app's zip has no %s: %w", binName, err)
	}
	return app, nil
}

func unzipFile(f *zip.File, p string) error {
	in, err := f.Open()
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, f.Mode().Perm()|0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, io.LimitReader(in, MaxBinary+1)); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// stagedApp is the app (…/.iridium-update-app-*/X.app) bin was unpacked in; "" none.
func stagedApp(bin string) string {
	macos := filepath.Dir(bin)
	contents := filepath.Dir(macos)
	app := filepath.Dir(contents)
	if filepath.Base(macos) != "MacOS" || filepath.Base(contents) != "Contents" || !strings.HasSuffix(app, ".app") || !strings.HasPrefix(filepath.Base(filepath.Dir(app)), appStage) {
		return ""
	}
	return app
}

// stagedDir is the file or directory beside the binary that staged bin: an app's directory, or
// bin itself.
func stagedDir(bin string) string {
	if app := stagedApp(bin); app != "" {
		return filepath.Dir(app)
	}
	return bin
}

// dropStaged removes what staged bin (stagedDir).
func dropStaged(bin string) { os.RemoveAll(stagedDir(bin)) }

// put puts bin in place of exe (replace), then, bin an app's (stagedApp), the rest of that app's
// files in place of the ones of exe's app, else exe's app signed again (resign). The first error
// is the binary's (nothing changed); the second, the app's (the binary in place either way).
func put(bin, exe, version string) (error, error) {
	from := stagedApp(bin)
	if from == "" {
		if err := replace(bin, exe); err != nil {
			return err, nil
		}
		return nil, resign(exe, version)
	}
	if err := move(bin, exe); err != nil {
		return err, nil
	}
	defer os.RemoveAll(filepath.Dir(from))
	defer tidyApp(exe)
	return nil, placeApp(from, macapp.Of(exe))
}

// tidyApp removes what is in the folder of exe, in a Mac's app, but exe: files the updater kept
// there before side (iridium.prev, staged downloads), which the release's signature does not
// cover.
func tidyApp(exe string) {
	ents, _ := os.ReadDir(filepath.Dir(exe))
	for _, e := range ents {
		if e.Name() != filepath.Base(exe) {
			os.RemoveAll(filepath.Join(filepath.Dir(exe), e.Name()))
		}
	}
}

// sealed are an app's files beside its binary that its signature covers.
var sealed = []string{"Resources", "Info.plist", "_CodeSignature"}

// prevApp is where keepPrev keeps, beside Prev, the files the binary before was signed with in its
// app (sealed): put back with it (rollBack), the app's signature whole again (Toshio #442).
func prevApp(exe string) string { return sidePath(exe, ".prev.app") }

// keepPrevApp keeps the sealed files of exe's app, a Mac's (else nothing), in prevApp.
func keepPrevApp(exe string) error {
	app := macapp.Of(exe)
	if !appsHere || app == "" {
		return nil
	}
	dst := prevApp(exe)
	tmp := dst + ".tmp"
	os.RemoveAll(tmp)
	for _, name := range sealed {
		src := filepath.Join(app, "Contents", name)
		if _, err := os.Lstat(src); err != nil {
			continue
		}
		if err := copyTree(src, filepath.Join(tmp, "Contents", name)); err != nil {
			os.RemoveAll(tmp)
			return err
		}
	}
	os.RemoveAll(dst)
	return os.Rename(tmp, dst)
}

// restorePrevApp puts the sealed files keepPrevApp kept back in exe's app (kept still, as Prev is).
func restorePrevApp(exe string) error {
	app, kept := macapp.Of(exe), prevApp(exe)
	if !appsHere || app == "" {
		return nil
	}
	if _, err := os.Stat(kept); err != nil {
		return nil
	}
	back := kept + ".back"
	os.RemoveAll(back)
	defer os.RemoveAll(back)
	if err := copyTree(kept, back); err != nil {
		return err
	}
	return placeApp(back, app)
}

// placeApp puts the files of the app from that its signature covers, but its binary (put in place
// already), in place of to's.
func placeApp(from, to string) error {
	if to == "" {
		return errors.New("no app to put the files in")
	}
	for _, name := range sealed {
		src, dst := filepath.Join(from, "Contents", name), filepath.Join(to, "Contents", name)
		if _, err := os.Lstat(src); errors.Is(err, os.ErrNotExist) {
			if err := os.RemoveAll(dst); err != nil {
				return err
			}
			continue
		}
		old := dst + ".old"
		os.RemoveAll(old)
		if err := os.Rename(dst, old); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := move(src, dst); err != nil {
			os.Rename(old, dst)
			return err
		}
		os.RemoveAll(old)
	}
	return nil
}

// move renames src (a file or a directory) to dst, over a file there; across file systems, a copy
// made beside dst renamed to it (a running binary keeps its inode either way).
func move(src, dst string) error {
	err := os.Rename(src, dst)
	if !errors.Is(err, syscall.EXDEV) {
		return err
	}
	tmp := dst + ".new"
	os.RemoveAll(tmp)
	if err := copyTree(src, tmp); err != nil {
		os.RemoveAll(tmp)
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		os.RemoveAll(tmp)
		return err
	}
	os.RemoveAll(src)
	return nil
}

// copyTree copies the file or directory src to dst, modes kept.
func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		to := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(to, 0o755)
		}
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			return err
		}
		return copyFile(p, to)
	})
}
