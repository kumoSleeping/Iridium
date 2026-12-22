// Package pathsafe says whether a path may be read or written for someone (plan "文件传输"):
// symlinks are resolved before the path is compared with the allowed roots, and the directories
// that hold secrets are denied whatever the roots say: Iridium's own state and config, ~/.ssh,
// and the agents' homes (agents.Homes, including OpenCode data, config and state). File references, uploads, ir cp and
// ir files all ask a Guard; peers will too.
package pathsafe

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/kumoSleeping/iridium/internal/agents"
	"github.com/kumoSleeping/iridium/internal/fault"
	"github.com/kumoSleeping/iridium/internal/place"
)

var (
	ErrDenied   = fault.New(fault.Outside, "path denied")
	ErrOutside  = fault.New(fault.Outside, "path outside the allowed directories")
	ErrRelative = fault.New(fault.BadRequest, "path is not absolute")
)

// Guard checks paths. Its zero value allows everything; use New.
type Guard struct {
	allow  []string // resolved; nil: anywhere
	deny   []string // resolved, and as given
	except []string // inside a denied directory but allowed all the same
}

// New makes a Guard. allow: the roots paths must be under, nil for anywhere. deny: directories
// always refused (see Deny). except: directories inside denied ones that are allowed after all
// (the state directory's uploads).
func New(allow, deny, except []string) *Guard {
	g := &Guard{}
	if allow != nil {
		g.allow = []string{}
	}
	for _, a := range allow {
		g.allow = append(g.allow, both(a)...)
	}
	for _, d := range deny {
		g.deny = append(g.deny, both(d)...)
	}
	for _, e := range except {
		g.except = append(g.except, both(e)...)
	}
	return g
}

// Deny is the directories always denied: Iridium's state and config directories, extra (the
// agents' homes where moved, as by CLAUDE_CONFIG_DIR), ~/.ssh, the agents' homes (agents.Homes),
// and /proc (other processes' environments).
func Deny(state, config string, extra ...string) []string {
	home, _ := os.UserHomeDir()
	out := []string{state, config, "/proc"}
	if home != "" {
		out = append(out, filepath.Join(home, ".ssh"))
	}
	out = append(out, agents.Homes(home, os.Getenv)...)
	for _, e := range extra {
		if e != "" {
			out = append(out, e)
		}
	}
	return out
}

// both is p cleaned and, if it differs, p with its symlinks resolved.
func both(p string) []string {
	if p == "" || !filepath.IsAbs(p) {
		return nil
	}
	p = filepath.Clean(p)
	r, err := Resolve(p)
	if err != nil || r == p {
		return []string{p}
	}
	return []string{p, r}
}

// Resolve is p (absolute) with every symlink resolved. Where p does not exist, its deepest
// existing parent is resolved and the rest joined on, so a file about to be written resolves
// to where it would land.
func Resolve(p string) (string, error) { return resolve(p, 0) }

func resolve(p string, depth int) (string, error) {
	if !filepath.IsAbs(p) {
		return "", ErrRelative
	}
	if depth > 32 {
		return "", errors.New("too many levels of symbolic links")
	}
	p = filepath.Clean(p)
	rest := ""
	for {
		r, err := filepath.EvalSymlinks(p)
		if err == nil {
			return filepath.Join(r, rest), nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(p)
		if parent == p {
			return filepath.Join(p, rest), nil
		}
		// A dangling symlink: where it points may be anywhere, so resolve its target too.
		if t, lerr := os.Readlink(p); lerr == nil {
			if !filepath.IsAbs(t) {
				t = filepath.Join(parent, t)
			}
			if rest != "" {
				t = filepath.Join(t, rest)
			}
			if t == p {
				return "", err
			}
			return resolve(t, depth+1)
		}
		rest = filepath.Join(filepath.Base(p), rest)
		p = parent
	}
}

// Check is the resolved path, or why p may not be used. p must be absolute; it need not exist.
// Both the path as given and as resolved must be outside every denied directory (an exception
// aside), and the resolved one inside an allowed root. When scope is given, the resolved path
// must also lie inside one of those roots.
func (g *Guard) Check(p string, scope ...string) (string, error) {
	if !filepath.IsAbs(p) {
		return "", ErrRelative
	}
	p = filepath.Clean(p)
	r, err := Resolve(p)
	if err != nil {
		return "", err
	}
	for _, c := range []string{p, r} {
		if g.denied(c) {
			return "", fmt.Errorf("%w: %s", ErrDenied, p)
		}
	}
	if g.allow != nil {
		ok := false
		for _, a := range g.allow {
			if Within(r, a) {
				ok = true
				break
			}
		}
		if !ok {
			return "", fmt.Errorf("%w: %s", ErrOutside, p)
		}
	}
	if len(scope) > 0 && !InRoots(r, scope) {
		return "", fmt.Errorf("%w: %s", ErrOutside, p)
	}
	return r, nil
}

// InRoots reports whether resolved path lies under one of roots, resolving each root too.
func InRoots(path string, roots []string) bool {
	for _, root := range roots {
		real, err := Resolve(root)
		if err != nil {
			continue
		}
		rel, err := filepath.Rel(real, path)
		if err == nil && filepath.IsLocal(rel) {
			return true
		}
	}
	return false
}

// BrowserHidden reports whether name is a dot-prefixed entry omitted by the web file browser,
// matching ordinary ls.
func BrowserHidden(name string) bool {
	return strings.HasPrefix(name, ".")
}

// BrowserRoots includes candidates from both limits. Each must still pass Check.
func (g *Guard) BrowserRoots(scope []string) []string {
	return slices.Concat(scope, g.allow)
}

// BrowserChildren is the next path component of each readable directory root below path.
// These names come from the configured paths, not from the contents of the ancestor.
// readable must apply the normal browser checks, including scope.
func BrowserChildren(path string, roots []string, readable func(string) (string, error)) []string {
	path = filepath.Clean(path)
	if _, err := Resolve(path); err != nil {
		return nil
	}
	seen := map[string]bool{}
	var children []string
	for _, root := range roots {
		rel, err := filepath.Rel(path, root)
		if err != nil || rel == "." || !filepath.IsLocal(rel) {
			continue
		}
		name, _, _ := strings.Cut(rel, string(filepath.Separator))
		if seen[name] {
			continue
		}
		real, err := readable(root)
		if err != nil {
			continue
		}
		if info, err := os.Stat(real); err != nil || !info.IsDir() {
			continue
		}
		seen[name] = true
		children = append(children, name)
	}
	slices.Sort(children)
	return children
}

func (g *Guard) denied(p string) bool {
	for _, d := range g.deny {
		if Within(p, d) {
			for _, e := range g.except {
				if Within(p, e) && len(e) > len(d) {
					return false
				}
			}
			return true
		}
	}
	return false
}

// Within: p is dir or inside it, both as this computer or another writes them, cleaned first. The
// one test of it (here, at an executor, a group's folder, a guest's). A Windows path (any path
// on Windows; elsewhere one with a drive, C:\ or C:/, or a share, \\server\share) takes either
// separator and its names in any case, as filepath.Rel there; any other, / alone and its case. A
// path of one form is never in one of the other, nor a rooted one in a relative one.
func Within(p, dir string) bool {
	if p == "" || dir == "" {
		return false
	}
	pv, pn, pw := names(p)
	dv, dn, dw := names(dir)
	if pw != dw || len(pn) < len(dn) || !same(pw, pv, dv) {
		return false
	}
	for i, d := range dn {
		if !same(pw, pn[i], d) {
			return false
		}
	}
	return len(pn) == len(dn) || pn[len(dn)] != ".." // a relative one's .. leads out
}

// names is p's volume ("/" rooted, "C:/" a drive's, "//server/share/" a share's, "" relative, "C:"
// a drive's relative), its names cleaned, and whether it is a Windows path.
func names(p string) (vol string, ns []string, win bool) {
	win = runtime.GOOS == "windows" || place.IsDrive(p) || strings.HasPrefix(p, `\\`)
	if win {
		p = strings.ReplaceAll(p, `\`, "/")
		switch {
		case len(p) >= 2 && p[1] == ':':
			vol, p = p[:2], p[2:]
		case strings.HasPrefix(p, "//"):
			server, rest, _ := strings.Cut(p[2:], "/")
			share, rest, _ := strings.Cut(rest, "/")
			vol, p = "//"+server+"/"+share, "/"+rest
		}
	}
	if strings.HasPrefix(p, "/") {
		vol += "/"
	}
	for _, n := range strings.Split(path.Clean(p), "/") {
		if n != "" && n != "." {
			ns = append(ns, n)
		}
	}
	return vol, ns, win
}

// same: names a and b are one, in any case on Windows.
func same(win bool, a, b string) bool {
	if win {
		return strings.EqualFold(a, b)
	}
	return a == b
}
