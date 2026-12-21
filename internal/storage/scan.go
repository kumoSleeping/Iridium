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

// IsThumbnail recognizes only generated thumbnail names.
func IsThumbnail(name string) bool { return thumb.MatchString(name) }

var backup = regexp.MustCompile(`^iridium\.db\.v[0-9]+(\.[0-9]+)*\.bak$`)
var legacyBackup = regexp.MustCompile(`^(iridium\.db\.(greeted|own)\.bak|iridium\.db\.v[0-9]+(\.[0-9]+)*\.bak\.[0-9]+(-journal)?|iridium\.db\.bak-[^/]+|iridium\.(no)?own\.txt)$`)
var stackDump = regexp.MustCompile(`^stacks-[0-9]{8}-[0-9]{6}\.txt$`)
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
	return ScanWithRefs(ctx, state, filepath.Join(state, "thumbs"), home, claude, env, keep, unlinked, nil)
}

// ScanWithRefs extends Scan with optional referencedLinks (link IDs referenced in channel messages)
// so logical orphan attachments (links/<id>/ + <id>.json with zero message references) can be
// queued separately from physical orphans.
func ScanWithRefs(ctx context.Context, state, thumbsDir, home, claude string, env []string, keep int, unlinked func(string) bool, referencedLinks map[string]bool) Inventory {
	inv := Inventory{Records: map[api.Agent]int64{}, Cache: map[string]Volume{}, files: map[string][]Entry{}}
	codex := cmp.Or(agent.GetEnv(env, "CODEX_HOME"), filepath.Join(home, ".codex"))
	pi := cmp.Or(agent.GetEnv(env, "PI_CODING_AGENT_SESSION_DIR"), filepath.Join(cmp.Or(agent.GetEnv(env, "PI_CODING_AGENT_DIR"), filepath.Join(home, ".pi/agent")), "sessions"))
	openCode := cmp.Or(agent.GetEnv(env, "OPENCODE_DATA_DIR"), filepath.Join(cmp.Or(agent.GetEnv(env, "XDG_DATA_HOME"), filepath.Join(home, ".local", "share")), "opencode"))
	dirs := map[api.Agent][]string{
		api.AgentClaude: {filepath.Join(claude, "projects")},
		api.AgentCodex:  {filepath.Join(codex, "sessions"), filepath.Join(codex, "archived_sessions")},
		api.AgentPi:     {pi},
		api.AgentDsh:    {filepath.Join(cmp.Or(agent.GetEnv(env, "DSH_HOME"), filepath.Join(home, ".dsh")), "sessions")},
		api.AgentAgy:    {filepath.Join(home, ".gemini/antigravity-cli/conversations")},
		// OpenCode keeps all sessions in one database. Exclude credentials and repositories.
		api.AgentOpenCode: {filepath.Join(openCode, "opencode.db"), filepath.Join(openCode, "opencode.db-wal"), filepath.Join(openCode, "opencode.db-shm"), filepath.Join(openCode, "storage", "session"), filepath.Join(openCode, "storage", "message"), filepath.Join(openCode, "storage", "part")},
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
	vizLinks := map[string]bool{}
	vizComplete := true
	if vds, err := os.ReadDir(filepath.Join(state, "links", "visualizations")); err == nil {
		for _, vd := range vds {
			if ctx.Err() != nil {
				return inv
			}
			if !vd.Type().IsRegular() {
				continue
			}
			b, rerr := os.ReadFile(filepath.Join(state, "links", "visualizations", vd.Name()))
			if rerr != nil {
				inv.Incomplete = true
				vizComplete = false
				break
			}
			if id := strings.TrimSpace(string(b)); orphan.MatchString(id) {
				vizLinks[id] = true
			}
		}
	} else if !os.IsNotExist(err) {
		inv.Incomplete = true
		vizComplete = false
	}
	for _, spec := range []struct {
		kind, dir string
		names     *regexp.Regexp
		age       time.Duration
	}{
		{"thumbs", thumbsDir, thumb, 0},
		{"backups", state, backup, 0},
		{"legacy_backups", state, legacyBackup, 0},
		{"stacks", state, stackDump, 0},
		{"links", filepath.Join(state, "links"), orphan, 24 * time.Hour},
		{"logs", filepath.Join(claude, "debug"), debug, 7 * 24 * time.Hour},
		{"logs", filepath.Join(codex, "log"), rotated, 7 * 24 * time.Hour},
	} {
		if spec.dir == "" {
			inv.Incomplete = true
			continue
		}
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
				if !d.IsDir() {
					continue
				}
				// A copied link has a single payload, not arbitrary nested data.
				contents, err := os.ReadDir(filepath.Join(spec.dir, d.Name()))
				if err != nil || len(contents) != 1 || !contents[0].Type().IsRegular() {
					continue
				}
				if unlinked(d.Name()) {
					x, err := Inspect(ctx, filepath.Join(spec.dir, d.Name()), true)
					if err == nil && time.Since(x.Info.ModTime()) >= spec.age {
						inv.files["links"] = append(inv.files["links"], x)
					}
					continue
				}
				if referencedLinks != nil && vizComplete && !referencedLinks[d.Name()] && !vizLinks[d.Name()] {
					x, err := Inspect(ctx, filepath.Join(spec.dir, d.Name()), true)
					if err != nil || time.Since(x.Info.ModTime()) < spec.age {
						continue
					}
					inv.files["unreferenced_links"] = append(inv.files["unreferenced_links"], x)
					if jx, jerr := Inspect(ctx, filepath.Join(spec.dir, d.Name()+".json"), false); jerr == nil {
						inv.files["unreferenced_links_meta"] = append(inv.files["unreferenced_links_meta"], jx)
					}
				}
				continue
			}
			x, err := Inspect(ctx, filepath.Join(spec.dir, d.Name()), false)
			if err != nil || time.Since(x.Info.ModTime()) < spec.age {
				continue
			}
			inv.files[spec.kind] = append(inv.files[spec.kind], x)
		}
	}
	// Migration PutAside leftovers (state/released/*) and remote DSH mirrors (state/remote-dsh/*).
	for _, sub := range []struct {
		kind, dir string
		dirOnly   bool
	}{
		{"released", filepath.Join(state, "released"), true},
		{"remote_dsh", filepath.Join(state, "remote-dsh"), false},
	} {
		ds, err := os.ReadDir(sub.dir)
		if err != nil && !os.IsNotExist(err) {
			inv.Incomplete = true
		}
		for _, d := range ds {
			if ctx.Err() != nil {
				return inv
			}
			if sub.dirOnly && !d.IsDir() {
				continue
			}
			x, err := Inspect(ctx, filepath.Join(sub.dir, d.Name()), d.IsDir())
			if err != nil {
				continue
			}
			inv.files[sub.kind] = append(inv.files[sub.kind], x)
		}
	}
	backups := inv.files["backups"]
	slices.SortFunc(backups, func(a, b Entry) int { return b.Info.ModTime().Compare(a.Info.ModTime()) })
	inv.files["backups"] = backups[min(len(backups), max(keep, 1)):]
	for kind, files := range inv.files {
		if kind == "unreferenced_links_meta" {
			continue
		}
		var v Volume
		for _, x := range files {
			v.Add(x.Bytes)
		}
		if kind == "unreferenced_links" {
			for _, mx := range inv.files["unreferenced_links_meta"] {
				v.Bytes += mx.Bytes
			}
		}
		inv.Cache[kind] = v
	}
	return inv
}

// Samples returns up to limit largest entries for kind, formatted as "name (size)".
func (inv Inventory) Samples(kind string, limit int) []string {
	list := slices.Clone(inv.files[kind])
	if len(list) == 0 || limit <= 0 {
		return nil
	}
	slices.SortFunc(list, func(a, b Entry) int { return cmp.Compare(b.Bytes, a.Bytes) })
	if len(list) > limit {
		list = list[:limit]
	}
	out := make([]string, 0, len(list))
	for _, x := range list {
		out = append(out, fmt.Sprintf("%s (%s)", filepath.Base(x.Path), humanBytes(x.Bytes)))
	}
	return out
}

func humanBytes(n int64) string {
	const (
		kb = 1024
		mb = 1024 * kb
		gb = 1024 * mb
	)
	switch {
	case n >= gb:
		return fmt.Sprintf("%.2f GB", float64(n)/float64(gb))
	case n >= mb:
		return fmt.Sprintf("%.1f MB", float64(n)/float64(mb))
	case n >= kb:
		return fmt.Sprintf("%.0f KB", float64(n)/float64(kb))
	default:
		return fmt.Sprintf("%d B", n)
	}
}

// LinkIDs returns the attachment link IDs queued under kind ("links" or "unreferenced_links").
func (inv Inventory) LinkIDs(kind string) []string {
	list := inv.files[kind]
	if len(list) == 0 {
		return nil
	}
	out := make([]string, 0, len(list))
	for _, x := range list {
		if id := filepath.Base(x.Path); orphan.MatchString(id) {
			out = append(out, id)
		}
	}
	return out
}

func (inv Inventory) Clean(ctx context.Context, kind string, unlinked func(string) bool) error {
	if kind == "unreferenced_links" {
		metaByID := make(map[string]Entry, len(inv.files["unreferenced_links_meta"]))
		for _, mx := range inv.files["unreferenced_links_meta"] {
			id := strings.TrimSuffix(filepath.Base(mx.Path), ".json")
			metaByID[id] = mx
		}
		for _, x := range inv.files["unreferenced_links"] {
			if err := ctx.Err(); err != nil {
				return err
			}
			id := filepath.Base(x.Path)
			mx, hasMeta := metaByID[id]
			// Skip any entry modified since scan rather than aborting the batch or leaving half-deleted links.
			if !x.Current(ctx) || (hasMeta && !mx.Current(ctx)) {
				continue
			}
			root, err := os.OpenRoot(filepath.Dir(x.Path))
			if err != nil {
				if os.IsNotExist(err) {
					continue
				}
				return err
			}
			if hasMeta {
				if rerr := root.Remove(filepath.Base(mx.Path)); rerr != nil && !os.IsNotExist(rerr) {
					root.Close()
					return rerr
				}
			}
			err = root.RemoveAll(id)
			root.Close()
			if err != nil && !os.IsNotExist(err) {
				return err
			}
		}
		return nil
	}
	for _, x := range inv.files[kind] {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !x.Current(ctx) {
			continue
		}
		if kind == "links" && unlinked != nil && !unlinked(filepath.Base(x.Path)) {
			continue
		}
		root, err := os.OpenRoot(filepath.Dir(x.Path))
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return err
		}
		name := filepath.Base(x.Path)
		if x.Info.IsDir() {
			err = root.RemoveAll(name)
		} else {
			err = root.Remove(name)
		}
		root.Close()
		if err != nil && !os.IsNotExist(err) {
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
