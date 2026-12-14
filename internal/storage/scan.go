// Package storage builds read-only disk inventories. Cleanup accepts only
// server-side entries from an inventory, never a client-provided path.
package storage

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/kumoSleeping/iridium/internal/agent"
	"github.com/kumoSleeping/iridium/internal/api"
)

type Volume struct {
	Count int   `json:"count"`
	Bytes int64 `json:"bytes"`
}

func (v *Volume) Add(n int64) { v.Count++; v.Bytes += n }

type Entry struct {
	Path  string
	Info  fs.FileInfo
	Bytes int64
}
type Inventory struct {
	Records    map[api.Agent]int64 `json:"records"`
	Cache      map[string]Volume   `json:"cache"`
	Database   int64               `json:"database"`
	Incomplete bool                `json:"incomplete,omitempty"`
	files      map[string][]Entry
}

var thumb = regexp.MustCompile(`^[a-f0-9]{32}\.(jpg|png)$`)
var backup = regexp.MustCompile(`^iridium\.db\.v[0-9]+(\.[0-9]+)*\.bak$`)
var debug = regexp.MustCompile(`^[0-9a-fA-F-]{36}\.txt$`)
var rotated = regexp.MustCompile(`^codex-tui\.log\.[0-9.-]+(\.gz)?$`)
var orphan = regexp.MustCompile(`^[a-z2-7]{10}$`)

func Size(ctx context.Context, path string) (int64, error) {
	var n int64
	err := filepath.WalkDir(path, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if d.Type().IsRegular() {
			st, err := d.Info()
			if err != nil {
				return err
			}
			n += st.Size()
		}
		return nil
	})
	return n, err
}

// No symlink in the path to a deletion target, including its ancestors.
func Inspect(ctx context.Context, path string, dir bool) (Entry, error) {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return Entry{}, err
	}
	if !filepath.IsAbs(path) || real != path {
		return Entry{}, errors.New("indirect path")
	}
	st, err := os.Lstat(path)
	if err != nil {
		return Entry{}, err
	}
	if dir != st.IsDir() || (!dir && !st.Mode().IsRegular()) {
		return Entry{}, errors.New("unexpected file type")
	}
	size := st.Size()
	if dir {
		size, err = Size(ctx, path)
	}
	return Entry{path, st, size}, err
}
func (x Entry) Current(ctx context.Context) bool {
	now, err := Inspect(ctx, x.Path, x.Info.IsDir())
	return err == nil && os.SameFile(x.Info, now.Info) && now.Info.ModTime().Equal(x.Info.ModTime()) && x.Bytes == now.Bytes
}

// Scan counts recognized record directories, not the login and configuration
// files alongside them. Only explicitly disposable, non-session files qualify.
func Scan(ctx context.Context, state, home, claude string, env []string, keep int, unlinked func(string) bool) Inventory {
	inv := Inventory{Records: map[api.Agent]int64{}, Cache: map[string]Volume{}, files: map[string][]Entry{}}
	codex := cmp.Or(agent.GetEnv(env, "CODEX_HOME"), filepath.Join(home, ".codex"))
	pi := cmp.Or(agent.GetEnv(env, "PI_CODING_AGENT_SESSION_DIR"), filepath.Join(cmp.Or(agent.GetEnv(env, "PI_CODING_AGENT_DIR"), filepath.Join(home, ".pi/agent")), "sessions"))
	dirs := map[api.Agent][]string{
		api.AgentClaude: {filepath.Join(claude, "projects")},
		api.AgentCodex:  {filepath.Join(codex, "sessions"), filepath.Join(codex, "archived_sessions")},
		api.AgentPi:     {pi},
		api.AgentDsh:    {filepath.Join(cmp.Or(agent.GetEnv(env, "DSH_HOME"), filepath.Join(home, ".dsh")), "sessions")},
		api.AgentAgy:    {filepath.Join(home, ".gemini/antigravity-cli/conversations")},
	}
	for a, roots := range dirs {
		for _, path := range roots {
			n, err := Size(ctx, path)
			if err != nil && !os.IsNotExist(err) {
				inv.Incomplete = true
			}
			inv.Records[a] += n
		}
	}
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if st, err := os.Lstat(filepath.Join(state, "iridium.db"+suffix)); err == nil {
			inv.Database += st.Size()
		}
	}
	for _, spec := range []struct {
		kind, dir string
		names     *regexp.Regexp
		age       time.Duration
	}{
		{"thumbs", filepath.Join(state, "thumbs"), thumb, 0},
		{"backups", state, backup, 0},
		{"links", filepath.Join(state, "links"), orphan, 24 * time.Hour},
		{"logs", filepath.Join(claude, "debug"), debug, 7 * 24 * time.Hour},
		{"logs", filepath.Join(codex, "log"), rotated, 7 * 24 * time.Hour},
	} {
		ds, err := os.ReadDir(spec.dir)
		if err != nil && !os.IsNotExist(err) {
			inv.Incomplete = true
		}
		for _, d := range ds {
			if ctx.Err() != nil {
				return inv
			}
			if !spec.names.MatchString(d.Name()) {
				continue
			}
			link := spec.kind == "links"
			if link {
				if !unlinked(d.Name()) || !d.IsDir() {
					continue
				}
				// A copied link has a single payload, not arbitrary nested data.
				contents, err := os.ReadDir(filepath.Join(spec.dir, d.Name()))
				if err != nil || len(contents) != 1 || !contents[0].Type().IsRegular() {
					continue
				}
			}
			x, err := Inspect(ctx, filepath.Join(spec.dir, d.Name()), link)
			if err != nil || time.Since(x.Info.ModTime()) < spec.age {
				continue
			}
			inv.files[spec.kind] = append(inv.files[spec.kind], x)
		}
	}
	backups := inv.files["backups"]
	slices.SortFunc(backups, func(a, b Entry) int { return b.Info.ModTime().Compare(a.Info.ModTime()) })
	inv.files["backups"] = backups[min(len(backups), max(keep, 1)):]
	for kind, files := range inv.files {
		var v Volume
		for _, x := range files {
			v.Add(x.Bytes)
		}
		inv.Cache[kind] = v
	}
	return inv
}

func (inv Inventory) Clean(ctx context.Context, kind string, unlinked func(string) bool) error {
	for _, x := range inv.files[kind] {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !x.Current(ctx) {
			return fmt.Errorf("%s changed; rescan required", kind)
		}
		if kind == "links" && !unlinked(filepath.Base(x.Path)) {
			return errors.New("attachment in use")
		}
		root, err := os.OpenRoot(filepath.Dir(x.Path))
		if err != nil {
			return err
		}
		name := filepath.Base(x.Path)
		if kind == "links" {
			err = root.RemoveAll(name)
		} else {
			err = root.Remove(name)
		}
		root.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

// Native reports only transcript formats with independent per-session files.
// Private stores and shared indexes remain in their owner's hands.
func Native(a api.Agent, id, path string) bool {
	if path == "" || id == "" || strings.ContainsAny(id, "/\\*?[]") {
		return false
	}
	name := filepath.Base(path)
	switch a {
	case api.AgentClaude:
		return name == id+".jsonl"
	case api.AgentCodex:
		return strings.HasPrefix(name, "rollout-") && strings.HasSuffix(name, "-"+id+".jsonl")
	case api.AgentPi:
		return strings.HasSuffix(name, "_"+id+".jsonl")
	}
	return false
}
