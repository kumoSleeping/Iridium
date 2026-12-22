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
	"github.com/kumoSleeping/iridium/internal/platform"
)

type Volume struct {
	Count int   `json:"count"`
	Bytes int64 `json:"bytes"`
}

func (v *Volume) Add(n int64) { v.Count++; v.Bytes += n }

type MountStat struct {
	Mount      string `json:"mount"`
	TotalBytes int64  `json:"totalBytes"`
	FreeBytes  int64  `json:"freeBytes"`
	UsedBytes  int64  `json:"usedBytes"`
	UsedPct    int    `json:"usedPct"`
}

type Entry struct {
	Base  string
	Path  string
	Info  fs.FileInfo
	Bytes int64
}

type ScanOptions struct {
	State           string
	ThumbsDir       string
	Home            string
	Claude          string
	Env             []string
	Keep            int
	Unlinked        func(string) bool
	ReferencedLinks map[string]bool
	TempDirs        []string
	WorktreeSeeds   []string
	ActiveCwds      []string
}

type Inventory struct {
	Mounts     []MountStat         `json:"mounts,omitempty"`
	Records    map[api.Agent]int64 `json:"records"`
	Cache      map[string]Volume   `json:"cache"`
	Database   int64               `json:"database"`
	Incomplete bool                `json:"incomplete,omitempty"`
	files      map[string][]Entry
	wtMains    map[string]string
}

var thumb = regexp.MustCompile(`^[a-f0-9]{32}\.(jpg|png)$`)

// IsThumbnail recognizes only generated thumbnail names.
func IsThumbnail(name string) bool { return thumb.MatchString(name) }

var backup = regexp.MustCompile(`^iridium\.db\.v[0-9]+(\.[0-9]+)*\.bak$`)
var legacyBackupImmediate = regexp.MustCompile(`^(iridium\..*\.bak|iridium\.bak|iridium\.db\.bak-[^/]+|iridium\.(no)?own\.txt|iridium\.rehearsal\.db(-wal|-shm|-journal)?)$`)
var staleTempBackup = regexp.MustCompile(`^iridium\..*\.bak\.[^/]+$`)
var stackDump = regexp.MustCompile(`^stacks-[0-9]{8}-[0-9]{6}\.txt$`)
var debug = regexp.MustCompile(`^[0-9a-fA-F-]{36}\.txt$`)
var rotated = regexp.MustCompile(`^codex-tui\.log\.[0-9.-]+(\.gz)?$`)
var orphan = regexp.MustCompile(`^[a-z2-7]{10}$`)
var tmpBuildOrTest = regexp.MustCompile(`^(go-build|Test)`)
var anyName = regexp.MustCompile(`^.+$`)

const StaleBackupTempAge = 2 * time.Hour

// Mounts returns deduplicated filesystem mount usage stats for the given paths.
func Mounts(paths ...string) []MountStat {
	seen := map[string]bool{}
	var out []MountStat
	for _, p := range paths {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		st, err := mountStat(p)
		if err != nil || st.Mount == "" || seen[st.Mount] {
			continue
		}
		seen[st.Mount] = true
		out = append(out, st)
	}
	return out
}

func existingAncestor(path string) string {
	cur := filepath.Clean(path)
	for {
		if _, err := os.Stat(cur); err == nil {
			return cur
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return cur
		}
		cur = parent
	}
}

func Size(ctx context.Context, path string) (int64, error) {
	cleanRoot := filepath.Clean(path)
	var n int64
	err := filepath.WalkDir(cleanRoot, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p != cleanRoot && os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if d.Type().IsRegular() {
			st, err := d.Info()
			if err != nil {
				if os.IsNotExist(err) {
					return nil
				}
				return err
			}
			n += st.Size()
		}
		return nil
	})
	return n, err
}

// Inspect checks a target path using its immediate parent directory as the symlink-tolerant base.
func Inspect(ctx context.Context, path string, dir bool) (Entry, error) {
	if !filepath.IsAbs(path) {
		return Entry{}, errors.New("indirect path")
	}
	clean := filepath.Clean(path)
	return InspectUnder(ctx, filepath.Dir(clean), clean, dir)
}

// InspectUnder allows base itself to reside on a symlinked volume while rejecting any symlink
// at or inside base along the relative path to path.
func InspectUnder(ctx context.Context, base, path string, dir bool) (Entry, error) {
	if !filepath.IsAbs(base) || !filepath.IsAbs(path) {
		return Entry{}, errors.New("indirect path")
	}
	cleanBase := filepath.Clean(base)
	cleanPath := filepath.Clean(path)
	rel, err := filepath.Rel(cleanBase, cleanPath)
	if err != nil || (rel != "." && !filepath.IsLocal(rel)) {
		return Entry{}, errors.New("indirect path")
	}
	st, err := os.Lstat(cleanPath)
	if err != nil {
		return Entry{}, err
	}
	if st.Mode()&os.ModeSymlink != 0 {
		return Entry{}, errors.New("indirect path")
	}
	if dir != st.IsDir() || (!dir && !st.Mode().IsRegular()) {
		return Entry{}, errors.New("unexpected file type")
	}
	realBase, err := filepath.EvalSymlinks(cleanBase)
	if err != nil {
		return Entry{}, err
	}
	realEntry, err := filepath.EvalSymlinks(cleanPath)
	if err != nil {
		return Entry{}, err
	}
	wantReal := realBase
	if rel != "." {
		wantReal = filepath.Join(realBase, rel)
	}
	if realEntry != wantReal {
		return Entry{}, errors.New("indirect path")
	}
	size := st.Size()
	if dir {
		size, err = Size(ctx, cleanPath)
	}
	return Entry{Base: cleanBase, Path: cleanPath, Info: st, Bytes: size}, err
}

func (x Entry) Current(ctx context.Context) bool {
	base := x.Base
	if base == "" {
		base = filepath.Dir(filepath.Clean(x.Path))
	}
	now, err := InspectUnder(ctx, base, x.Path, x.Info.IsDir())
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
	return ScanWithOptions(ctx, ScanOptions{
		State:           state,
		ThumbsDir:       thumbsDir,
		Home:            home,
		Claude:          claude,
		Env:             env,
		Keep:            keep,
		Unlinked:        unlinked,
		ReferencedLinks: referencedLinks,
	})
}

// ScanWithOptions builds a read-only inventory with mount usage, symlink-root tolerance,
// broadened backup/log matching, optional /tmp orphans, and merged clean git worktrees.
func ScanWithOptions(ctx context.Context, opts ScanOptions) Inventory {
	state := opts.State
	thumbsDir := opts.ThumbsDir
	home := opts.Home
	claude := opts.Claude
	env := opts.Env
	keep := opts.Keep
	unlinked := opts.Unlinked
	referencedLinks := opts.ReferencedLinks

	mountPaths := []string{state}
	if len(opts.TempDirs) > 0 {
		mountPaths = append(mountPaths, opts.TempDirs...)
	} else {
		mountPaths = append(mountPaths, os.TempDir())
	}
	inv := Inventory{
		Mounts:  Mounts(mountPaths...),
		Records: map[api.Agent]int64{},
		Cache:   map[string]Volume{},
		files:   map[string][]Entry{},
	}
	codex := cmp.Or(agent.GetEnv(env, "CODEX_HOME"), filepath.Join(home, ".codex"))
	pi := cmp.Or(agent.GetEnv(env, "PI_CODING_AGENT_SESSION_DIR"), filepath.Join(cmp.Or(agent.GetEnv(env, "PI_CODING_AGENT_DIR"), filepath.Join(home, ".pi/agent")), "sessions"))
	openCode := cmp.Or(agent.GetEnv(env, "OPENCODE_DATA_DIR"), filepath.Join(cmp.Or(agent.GetEnv(env, "XDG_DATA_HOME"), filepath.Join(home, ".local", "share")), "opencode"))
	agyRoot := filepath.Join(home, ".gemini", "antigravity-cli")
	dirs := map[api.Agent][]string{
		api.AgentClaude: {filepath.Join(claude, "projects")},
		api.AgentCodex:  {filepath.Join(codex, "sessions"), filepath.Join(codex, "archived_sessions")},
		api.AgentPi:     {pi},
		api.AgentDsh:    {filepath.Join(cmp.Or(agent.GetEnv(env, "DSH_HOME"), filepath.Join(home, ".dsh")), "sessions")},
		api.AgentAgy:    {filepath.Join(agyRoot, "conversations"), filepath.Join(agyRoot, "brain")},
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
		kind, base, dir string
		names           *regexp.Regexp
		exclude         *regexp.Regexp
		age             time.Duration
		allowDirs       bool
	}{
		{"thumbs", thumbsDir, thumbsDir, thumb, nil, 0, false},
		{"backups", state, state, backup, nil, 0, false},
		{"legacy_backups", state, state, legacyBackupImmediate, backup, 0, false},
		{"legacy_backups", state, state, staleTempBackup, backup, StaleBackupTempAge, false},
		{"stacks", state, state, stackDump, nil, 0, false},
		{"links", state, filepath.Join(state, "links"), orphan, nil, 24 * time.Hour, true},
		{"logs", claude, filepath.Join(claude, "debug"), debug, nil, 7 * 24 * time.Hour, false},
		{"logs", codex, filepath.Join(codex, "log"), rotated, nil, 7 * 24 * time.Hour, false},
		{"logs", home, filepath.Join(agyRoot, "log"), anyName, nil, 7 * 24 * time.Hour, true},
		{"logs", codex, filepath.Join(codex, ".tmp"), anyName, nil, 24 * time.Hour, true},
	} {
		if spec.dir == "" || spec.base == "" {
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
			name := d.Name()
			if !spec.names.MatchString(name) || (spec.exclude != nil && spec.exclude.MatchString(name)) {
				continue
			}
			fullPath := filepath.Join(spec.dir, name)
			link := spec.kind == "links"
			if link {
				if !d.IsDir() {
					continue
				}
				// A copied link has a single payload, not arbitrary nested data.
				contents, err := os.ReadDir(fullPath)
				if err != nil || len(contents) != 1 || !contents[0].Type().IsRegular() {
					continue
				}
				if unlinked != nil && unlinked(name) {
					x, err := InspectUnder(ctx, spec.base, fullPath, true)
					if err == nil && time.Since(x.Info.ModTime()) >= spec.age {
						inv.files["links"] = append(inv.files["links"], x)
					}
					continue
				}
				if referencedLinks != nil && vizComplete && !referencedLinks[name] && !vizLinks[name] {
					x, err := InspectUnder(ctx, spec.base, fullPath, true)
					if err != nil || time.Since(x.Info.ModTime()) < spec.age {
						continue
					}
					inv.files["unreferenced_links"] = append(inv.files["unreferenced_links"], x)
					if jx, jerr := InspectUnder(ctx, spec.base, fullPath+".json", false); jerr == nil {
						inv.files["unreferenced_links_meta"] = append(inv.files["unreferenced_links_meta"], jx)
					}
				}
				continue
			}
			isDir := d.IsDir()
			if isDir && !spec.allowDirs {
				continue
			}
			x, err := InspectUnder(ctx, spec.base, fullPath, isDir)
			if err != nil {
				continue
			}
			lastMod := x.Info.ModTime()
			if isDir {
				newest, hasSymlink, werr := subtreeNewestModTime(fullPath, false)
				if werr != nil || hasSymlink {
					continue
				}
				lastMod = newest
			}
			if time.Since(lastMod) < spec.age {
				continue
			}
			inv.files[spec.kind] = append(inv.files[spec.kind], x)
		}
	}
	// Exited detached unit logs older than 7 days in state/units.
	if state != "" {
		unitsDir := filepath.Join(state, "units")
		if ds, err := os.ReadDir(unitsDir); err == nil {
			det := &platform.Detached{Dir: unitsDir}
			for _, d := range ds {
				if ctx.Err() != nil {
					return inv
				}
				if !d.Type().IsRegular() {
					continue
				}
				name := d.Name()
				unit := ""
				switch {
				case strings.HasSuffix(name, ".log.1"):
					unit = strings.TrimSuffix(name, ".log.1")
				case strings.HasSuffix(name, ".log"):
					unit = strings.TrimSuffix(name, ".log")
				default:
					continue
				}
				if st, serr := det.State(ctx, unit); serr != nil || st.Exists {
					continue
				}
				x, ierr := InspectUnder(ctx, state, filepath.Join(unitsDir, name), false)
				if ierr == nil && time.Since(x.Info.ModTime()) >= 7*24*time.Hour {
					inv.files["logs"] = append(inv.files["logs"], x)
				}
			}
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
			x, err := InspectUnder(ctx, state, filepath.Join(sub.dir, d.Name()), d.IsDir())
			if err != nil {
				continue
			}
			inv.files[sub.kind] = append(inv.files[sub.kind], x)
		}
	}
	// Safe /tmp orphans: current-UID /tmp/go-build* & /tmp/Test* (>6h) and /tmp/ir-shadow/* (>24h).
	scanTmpOrphans(ctx, opts.TempDirs, &inv)
	// Sibling clean git worktrees (>3d, clean status & stash, not active cwd, merged into origin/main).
	if wts, mains := scanMergedWorktrees(ctx, opts.WorktreeSeeds, opts.ActiveCwds); len(wts) > 0 {
		inv.files["worktrees_merged"] = wts
		inv.wtMains = mains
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

func scanTmpOrphans(ctx context.Context, tempDirs []string, inv *Inventory) {
	if len(tempDirs) == 0 {
		return
	}
	seenTmp := map[string]bool{}
	for _, rawTmp := range tempDirs {
		if ctx.Err() != nil {
			return
		}
		rawTmp = strings.TrimSpace(rawTmp)
		if rawTmp == "" || !filepath.IsAbs(rawTmp) {
			continue
		}
		tmpDir := filepath.Clean(rawTmp)
		realTmp, err := filepath.EvalSymlinks(tmpDir)
		if err != nil || seenTmp[realTmp] {
			continue
		}
		seenTmp[realTmp] = true

		ds, err := os.ReadDir(tmpDir)
		if err != nil {
			continue
		}
		for _, d := range ds {
			if ctx.Err() != nil {
				return
			}
			name := d.Name()
			if name == "ir-shadow" {
				shadowDir := filepath.Join(tmpDir, "ir-shadow")
				st, err := os.Lstat(shadowDir)
				if err != nil || st.Mode()&os.ModeSymlink != 0 || !st.IsDir() || !ownedByCurrentUser(st) {
					continue
				}
				children, err := os.ReadDir(shadowDir)
				if err != nil {
					continue
				}
				for _, child := range children {
					if ctx.Err() != nil {
						return
					}
					if child.Type()&os.ModeSymlink != 0 || !child.IsDir() {
						continue
					}
					childPath := filepath.Join(shadowDir, child.Name())
					cst, err := os.Lstat(childPath)
					if err != nil || !ownedByCurrentUser(cst) {
						continue
					}
					newest, blocked, werr := subtreeNewestModTime(childPath, true)
					if werr != nil || blocked || time.Since(newest) < 24*time.Hour {
						continue
					}
					if x, err := InspectUnder(ctx, shadowDir, childPath, true); err == nil {
						inv.files["tmp_orphans"] = append(inv.files["tmp_orphans"], x)
					}
				}
				continue
			}
			if !tmpBuildOrTest.MatchString(name) || d.Type()&os.ModeSymlink != 0 {
				continue
			}
			entryPath := filepath.Join(tmpDir, name)
			st, err := os.Lstat(entryPath)
			if err != nil || st.Mode()&os.ModeSymlink != 0 || !ownedByCurrentUser(st) {
				continue
			}
			lastMod := st.ModTime()
			if st.IsDir() {
				newest, blocked, werr := subtreeNewestModTime(entryPath, false)
				if werr != nil || blocked {
					continue
				}
				lastMod = newest
			} else if !st.Mode().IsRegular() {
				continue
			}
			if time.Since(lastMod) < 6*time.Hour {
				continue
			}
			if x, err := InspectUnder(ctx, tmpDir, entryPath, st.IsDir()); err == nil {
				inv.files["tmp_orphans"] = append(inv.files["tmp_orphans"], x)
			}
		}
	}
}

func subtreeNewestModTime(root string, checkLocks bool) (newest time.Time, blocked bool, err error) {
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, werr error) error {
		if werr != nil {
			return werr
		}
		if d.Type()&os.ModeSymlink != 0 {
			blocked = true
			return fs.SkipAll
		}
		info, ierr := d.Info()
		if ierr != nil {
			return ierr
		}
		if !ownedByCurrentUser(info) {
			blocked = true
			return fs.SkipAll
		}
		if info.ModTime().After(newest) {
			newest = info.ModTime()
		}
		if checkLocks && !d.IsDir() && d.Name() == "lock" && info.Mode().IsRegular() {
			unlock, lerr := platform.TryLock(p)
			if lerr != nil {
				blocked = true
				return fs.SkipAll
			}
			unlock()
		}
		return nil
	})
	return newest, blocked, err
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
	prunedRepos := map[string]bool{}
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
		if kind == "worktrees_merged" && !verifyCleanMergedWorktree(ctx, x.Path) {
			return errors.New("worktree is no longer clean and merged; rescan required")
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
		if kind == "worktrees_merged" {
			if mainRepo := inv.wtMains[x.Path]; mainRepo != "" && !prunedRepos[mainRepo] {
				prunedRepos[mainRepo] = true
				pruneWorktreeMeta(ctx, mainRepo)
			}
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
