package discover

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/place"
	"github.com/kumoSleeping/iridium/internal/remote"
	"github.com/kumoSleeping/iridium/internal/store"
	"github.com/kumoSleeping/iridium/internal/transcript"
)

// Workspaces (docs/workspaces.md, otae-c, 2026-12-07): a workspace is a folder set by hand (and
// the other folders given it), a group (分组) a folder in one set apart by hand. Nothing is made
// by discovery. Which workspace a session is listed in is worked out from its folder each time
// the list is made (Placer), never stored: the workspace holding it, else none (其他). The home
// folder, / and a drive's root hold only the sessions right in them, so the folders in them may
// be workspaces of their own; no other workspace is in another's folder.

// ErrInWorkspace: the folder is in a workspace's already.
type ErrInWorkspace struct{ Name string }

func (e ErrInWorkspace) Error() string { return fmt.Sprintf("the folder is in workspace %s", e.Name) }

// ErrHasWorkspaces: workspaces are in the folder; set it with merge to make them its groups.
type ErrHasWorkspaces struct{ Names []string }

func (e ErrHasWorkspaces) Error() string {
	return "workspaces are in the folder: " + strings.Join(e.Names, ", ")
}

// ErrNoHolder: a group goes in a workspace's folder, below it.
var ErrNoHolder = errors.New("a group is a folder in a workspace")

// ErrInGroup: groups are not in groups.
type ErrInGroup struct{ Name string }

func (e ErrInGroup) Error() string { return fmt.Sprintf("the folder is in or around group %s", e.Name) }

// ErrOnlyHere: the home folder, / and a drive's root hold only what is right in them: no group.
var ErrOnlyHere = errors.New("this workspace holds only what is right in its folder: it has no groups")

// holds: a workspace of folder root holds a session in cwd. The home folder and / hold only their
// own; so does another machine's home, or a drive's root there.
func (x *Index) holds(root, cwd string) bool {
	if root == "" || cwd == "" {
		return false
	}
	if x.only(root) {
		return cwd == root
	}
	return within(cwd, root)
}

// only: a workspace of folder root holds only what is right in it.
func (x *Index) only(root string) bool {
	return root == "/" || root == x.o.Home || x.remoteTop(root)
}

// rootsOf is each workspace's folders, by ID: its own first.
func (x *Index) rootsOf(ws []store.Workspace) map[int64][]string {
	more, err := x.o.Store.WorkspaceFolders()
	if err != nil {
		x.o.Logf("discover: %v", err)
	}
	roots := map[int64][]string{}
	for _, w := range ws {
		roots[w.ID] = append([]string{w.Path}, more[w.ID]...)
	}
	return roots
}

// roots is rootsOf the stored workspaces, kept till they change (publishGuilds): read for each
// state a session publishes.
func (x *Index) roots() (map[int64][]string, error) {
	r, _, err := x.kept()
	return r, err
}

// kept is roots and the groups' paths, kept till they change (publishGuilds).
func (x *Index) kept() (map[int64][]string, []string, error) {
	x.rootsMu.Lock()
	defer x.rootsMu.Unlock()
	if x.rootsKept != nil {
		return x.rootsKept, x.groupsKept, nil
	}
	ws, err := x.o.Store.Workspaces()
	if err != nil {
		return nil, nil, err
	}
	gs, err := x.o.Store.Groups()
	if err != nil {
		return nil, nil, err
	}
	x.rootsKept, x.groupsKept = x.rootsOf(ws), make([]string, len(gs))
	for i, g := range gs {
		x.groupsKept[i] = g.Path
	}
	return x.rootsKept, x.groupsKept, nil
}

// remoteTop: root ("<machine>:<path>") is that machine's home or a root of its file system.
func (x *Index) remoteTop(root string) bool {
	machine, p, ok := strings.Cut(root, ":")
	if !ok || strings.HasPrefix(root, "/") {
		return false
	}
	if p == "/" || len(p) <= 3 && strings.HasSuffix(strings.TrimSuffix(p, "/"), ":") { // "/", "C:", "C:/"
		return true
	}
	if x.hub != nil {
		if mc := x.hub.Find(machine); mc != nil {
			if hi, _ := mc.Hello(); hi != nil && hi.Home != "" {
				return root == remote.GroupPath(machine, hi.Home)
			}
		}
	}
	// Not connected now: a folder where homes are.
	return homeLike.MatchString(p)
}

// homeLike: a home folder on Windows, macOS or Linux, '/'-separated.
var homeLike = regexp.MustCompile(`^(?:[A-Za-z]:/Users/[^/]+|/Users/[^/]+|/home/[^/]+|/root)/?$`)

// groupOf is the workspace of the deepest folder holding cwd; 0 if none does.
func (x *Index) groupOf(cwd string, roots map[int64][]string) int64 {
	best, depth := int64(0), -1
	for ws, rs := range roots {
		for _, root := range rs {
			if x.holds(root, cwd) && len(root) > depth {
				best, depth = ws, len(root)
			}
		}
	}
	return best
}

// GroupFor is the workspace a session in cwd is listed in (HolderOf): none is made for it.
func (x *Index) GroupFor(cwd string) int64 { return x.HolderOf(cwd) }

// HolderOf is the workspace a folder cwd is listed in now: 0 if none holds it. cwd at another
// machine: "<machine>:<path>".
func (x *Index) HolderOf(cwd string) int64 {
	roots, err := x.roots()
	if err != nil {
		return 0
	}
	return x.groupOf(cwd, roots)
}

// Placer is where a folder is listed, on the workspaces and groups as they are now, read once:
// for each row of a list. Its workspace (HolderOf), and in it the deepest group holding it ("":
// none).
func (x *Index) Placer() func(path string) (int64, string) {
	roots, groups, err := x.kept()
	if err != nil {
		x.o.Logf("discover: %v", err)
		return func(string) (int64, string) { return 0, "" }
	}
	return func(path string) (int64, string) {
		ws := x.groupOf(path, roots)
		if ws == 0 {
			return 0, ""
		}
		g := ""
		for _, p := range groups {
			if within(path, p) && len(p) > len(g) {
				g = p
			}
		}
		return ws, g
	}
}

// within: path is dir or below it.
func within(path, dir string) bool {
	if path == dir {
		return true
	}
	if dir == "/" {
		return strings.HasPrefix(path, "/")
	}
	return strings.HasPrefix(path, dir+"/")
}

// ---- workspaces ----

func (x *Index) Workspaces() ([]api.Workspace, error) {
	ws, err := x.o.Store.Workspaces()
	if err != nil {
		return nil, err
	}
	keys, err := x.o.Store.GroupOrder()
	if err != nil {
		return nil, err
	}
	more, err := x.o.Store.WorkspaceFolders()
	if err != nil {
		return nil, err
	}
	out := make([]api.Workspace, 0, len(ws))
	for _, w := range ws {
		out = append(out, api.Workspace{ID: w.ID, Name: w.Name, Path: w.Path, Only: x.only(w.Path), Folders: more[w.ID], Gone: missing(w.Path)})
	}
	// In the order they were dragged to; those never dragged after them, as made.
	rank := func(w api.Workspace) int {
		if i := slices.Index(keys, groupKey(w.ID)); i >= 0 {
			return i
		}
		return len(keys)
	}
	slices.SortStableFunc(out, func(a, b api.Workspace) int { return rank(a) - rank(b) })
	return out, nil
}

// groupKey is a group's key in the stored order.
func groupKey(id int64) string { return "w" + strconv.FormatInt(id, 10) }

// cleanPath is a folder as grouped: here an absolute path, cleaned; at another machine
// "<machine>:<path>", '/'-separated.
func cleanPath(path string) (string, error) {
	if path == "" || len(path) > 4096 {
		return "", errors.New("no folder path")
	}
	if filepath.IsAbs(path) {
		return filepath.Clean(path), nil
	}
	if m, p, ok := strings.Cut(path, ":"); ok && m != "" && p != "" {
		p = strings.ReplaceAll(p, `\`, "/")
		// Its root ("/", "C:/") as a session there says it; any other with no "/" after.
		if t := strings.TrimRight(p, "/"); t != "" && !strings.HasSuffix(t, ":") {
			p = t
		}
		return m + ":" + p, nil
	}
	return "", errors.New("a folder is a whole path, or <computer>:<path>")
}

// nameOf is a folder's last name.
func nameOf(path string) string {
	p := strings.TrimSuffix(strings.ReplaceAll(path, `\`, "/"), "/")
	if i := strings.LastIndexAny(p, "/:"); i >= 0 && i < len(p)-1 {
		p = p[i+1:]
	}
	return oneLine(p)
}

// CreateWorkspace sets folder path apart as a workspace named name ("": the folder's). Not in a
// workspace's folder (but the home's, /'s or a drive root's), not one already. Workspaces in it:
// ErrHasWorkspaces, or with merge each made a group of it (its groups dropped: none in a group).
func (x *Index) CreateWorkspace(path, name string, merge bool) (api.Workspace, error) {
	path, err := cleanPath(path)
	if err != nil {
		return api.Workspace{}, err
	}
	if name = oneLine(name); name == "" {
		name = nameOf(path)
	}
	ws, err := x.o.Store.Workspaces()
	if err != nil {
		return api.Workspace{}, err
	}
	roots := x.rootsOf(ws)
	byID := map[int64]store.Workspace{}
	for _, w := range ws {
		byID[w.ID] = w
	}
	var inside []store.Workspace
	for id, rs := range roots {
		for _, r := range rs {
			if r == path {
				return api.Workspace{}, store.ErrWorkspacePath
			}
			if x.holds(r, path) {
				return api.Workspace{}, ErrInWorkspace{byID[id].Name}
			}
			if !x.only(path) && within(r, path) && !slices.ContainsFunc(inside, func(w store.Workspace) bool { return w.ID == id }) {
				inside = append(inside, byID[id])
			}
		}
	}
	if len(inside) > 0 && !merge {
		names := make([]string, len(inside))
		for i, w := range inside {
			names[i] = w.Name
		}
		return api.Workspace{}, ErrHasWorkspaces{names}
	}
	if len(inside) > 0 {
		groups, err := x.o.Store.Groups()
		if err != nil {
			return api.Workspace{}, err
		}
		for _, w := range inside {
			var drop []string
			for _, g := range groups {
				for _, r := range roots[w.ID] {
					if within(g.Path, r) {
						drop = append(drop, g.Path)
					}
				}
			}
			if err := x.o.Store.RemoveGroups(drop...); err != nil {
				return api.Workspace{}, err
			}
			if err := x.o.Store.WorkspaceToGroup(w.ID); err != nil {
				return api.Workspace{}, err
			}
		}
	}
	id, err := x.o.Store.CreateWorkspace(name, path)
	if err != nil {
		return api.Workspace{}, err
	}
	x.publishGuilds()
	x.Changed()
	return api.Workspace{ID: id, Name: name, Path: path, Only: x.only(path)}, nil
}

// AddFolder gives workspace id one more folder (a worktree, say): one no workspace holds, nor
// holding one.
func (x *Index) AddFolder(id int64, path string) error {
	path, err := cleanPath(path)
	if err != nil {
		return err
	}
	ws, err := x.o.Store.Workspaces()
	if err != nil {
		return err
	}
	for wid, rs := range x.rootsOf(ws) {
		for _, r := range rs {
			if r == path {
				return store.ErrWorkspacePath
			}
			if x.holds(r, path) || within(r, path) {
				name := ""
				for _, w := range ws {
					if w.ID == wid {
						name = w.Name
					}
				}
				return ErrInWorkspace{name}
			}
		}
	}
	if err := x.o.Store.AddWorkspaceFolder(id, path); err != nil {
		return err
	}
	x.publishGuilds()
	x.Changed()
	return nil
}

// RemoveFolder takes one more folder off its workspace, the groups in it with it.
func (x *Index) RemoveFolder(path string) error {
	path, err := cleanPath(path)
	if err != nil {
		return err
	}
	if err := x.dropGroupsIn(path); err != nil {
		return err
	}
	if err := x.o.Store.RemoveWorkspaceFolder(path); err != nil {
		return err
	}
	x.publishGuilds()
	x.Changed()
	return nil
}

// dropGroupsIn takes away the groups in folder root.
func (x *Index) dropGroupsIn(root string) error {
	groups, err := x.o.Store.Groups()
	if err != nil {
		return err
	}
	var drop []string
	for _, g := range groups {
		if within(g.Path, root) {
			drop = append(drop, g.Path)
		}
	}
	return x.o.Store.RemoveGroups(drop...)
}

// AddGroup sets folder path in a workspace apart as a group named name ("": the folder's): below
// one of the workspace's folders, not in a group nor around one.
func (x *Index) AddGroup(path, name string) error {
	path, err := cleanPath(path)
	if err != nil {
		return err
	}
	roots, err := x.roots()
	if err != nil {
		return err
	}
	// The deepest of the workspaces' folders it is in.
	in := ""
	for _, rs := range roots {
		for _, r := range rs {
			if within(path, r) && len(r) > len(in) {
				in = r
			}
		}
	}
	switch {
	case in == "" || in == path:
		return ErrNoHolder
	case x.only(in):
		return ErrOnlyHere
	}
	groups, err := x.o.Store.Groups()
	if err != nil {
		return err
	}
	for _, g := range groups {
		if g.Path == path {
			return store.ErrGroupPath
		}
		if within(path, g.Path) || within(g.Path, path) {
			return ErrInGroup{g.Name}
		}
	}
	if name = oneLine(name); name == "" {
		name = nameOf(path)
	}
	if err := x.o.Store.AddGroup(path, name); err != nil {
		return err
	}
	x.publishGuilds()
	x.Changed()
	return nil
}

// RenameGroup names the group of path.
func (x *Index) RenameGroup(path, name string) error {
	if name = oneLine(name); name == "" {
		return errors.New("a group needs a name")
	}
	if err := x.o.Store.RenameGroup(path, name); err != nil {
		return err
	}
	x.publishGuilds()
	x.Changed()
	return nil
}

// RemoveGroup takes the group of path away: its channels are listed in its workspace again.
func (x *Index) RemoveGroup(path string) error {
	groups, err := x.o.Store.Groups()
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(groups, func(g store.Group) bool { return g.Path == path }) {
		return store.ErrNoGroup
	}
	if err := x.o.Store.RemoveGroups(path); err != nil {
		return err
	}
	x.publishGuilds()
	x.Changed()
	return nil
}

// Groups are the groups, by path.
func (x *Index) Groups() ([]api.FolderGroup, error) {
	gs, err := x.o.Store.Groups()
	if err != nil {
		return nil, err
	}
	out := make([]api.FolderGroup, len(gs))
	for i, g := range gs {
		out[i] = api.FolderGroup{Path: g.Path, Name: g.Name, Gone: missing(g.Path)}
	}
	return out, nil
}

func (x *Index) RenameWorkspace(id int64, name string) error {
	if name = oneLine(name); name == "" {
		return errors.New("a workspace needs a name")
	}
	if err := x.o.Store.RenameWorkspace(id, name); err != nil {
		return err
	}
	x.Changed()
	return nil
}

// MoveGroup puts group id at position among the groups (0 first, as Workspaces lists them).
func (x *Index) MoveGroup(id int64, position int) error {
	ws, err := x.Workspaces()
	if err != nil {
		return err
	}
	keys := make([]string, 0, len(ws))
	found := false
	for _, w := range ws {
		if w.ID == id {
			found = true
			continue
		}
		keys = append(keys, groupKey(w.ID))
	}
	if !found {
		return store.ErrNoWorkspace
	}
	keys = slices.Insert(keys, max(0, min(position, len(keys))), groupKey(id))
	if err := x.o.Store.SetGroupOrder(keys); err != nil {
		return err
	}
	x.publishGuilds()
	return nil
}

// Marks are the folders marked by hand: colour, the key it was dragged to.
func (x *Index) Marks() ([]api.FolderMark, error) {
	st := x.o.Store
	order, err := st.FolderOrder()
	if err != nil {
		return nil, err
	}
	colors, err := st.FolderColors()
	if err != nil {
		return nil, err
	}
	m := map[string]*api.FolderMark{}
	at := func(p string) *api.FolderMark {
		if m[p] == nil {
			m[p] = &api.FolderMark{Path: p}
		}
		return m[p]
	}
	for p, o := range order {
		at(p).Order = o
	}
	for p, c := range colors {
		at(p).Color = api.Color(c)
	}
	out := make([]api.FolderMark, 0, len(m))
	for _, f := range m {
		out = append(out, *f)
	}
	slices.SortFunc(out, func(a, b api.FolderMark) int { return strings.Compare(a.Path, b.Path) })
	return out, nil
}

// MarkFolder marks the folder of path (as grouped) as p says, and carries it.
func (x *Index) MarkFolder(path string, p api.FolderPatch) error {
	if path == "" || len(path) > 4096 {
		return errors.New("no folder path")
	}
	if p.Color != nil {
		if !validColor(*p.Color) {
			return ErrColor
		}
		if !filepath.IsAbs(path) {
			return errors.New("a colour goes on a folder here (an absolute path)")
		}
	}
	st := x.o.Store
	if p.Order != nil {
		if err := st.SetFolderOrder(path, *p.Order); err != nil {
			return err
		}
	}
	if p.Color != nil {
		if err := st.SetFolderColor(filepath.Clean(path), string(*p.Color)); err != nil {
			return err
		}
	}
	x.publishGuilds()
	return nil
}

// Guilds is the carried state "guilds".
func (x *Index) Guilds() (api.Guilds, error) {
	ws, err := x.Workspaces()
	if err != nil {
		return api.Guilds{}, err
	}
	groups, err := x.Groups()
	if err != nil {
		return api.Guilds{}, err
	}
	marks, err := x.Marks()
	return api.Guilds{Guilds: ws, Groups: groups, Folders: marks}, err
}

// WorkspacesChanged is told when the workspaces, their folders or the groups changed in the store
// (UpgradeWorkspaces): read again, and carried.
func (x *Index) WorkspacesChanged() {
	x.publishGuilds()
	x.Changed()
}

// missing: path, a folder of this machine's, is not on disk (one at another machine,
// "<machine>:<path>", is not looked at; nor one that cannot be read for another reason).
func missing(path string) bool {
	if !filepath.IsAbs(path) {
		return false
	}
	_, err := os.Stat(path)
	return errors.Is(err, fs.ErrNotExist)
}

// goneOf is which of g's folders are not on disk, as a key.
func goneOf(g api.Guilds) string {
	var b strings.Builder
	for _, w := range g.Guilds {
		if w.Gone {
			b.WriteString(w.Path + "\x00")
		}
	}
	for _, f := range g.Groups {
		if f.Gone {
			b.WriteString(f.Path + "\x00")
		}
	}
	return b.String()
}

// lookGone carries the guilds again if a folder of theirs went from disk or came back since they
// were last carried (each rescan).
func (x *Index) lookGone() {
	if x.o.Hub == nil {
		return
	}
	g, err := x.Guilds()
	if err != nil {
		return
	}
	x.rootsMu.Lock()
	same := goneOf(g) == x.goneKept
	x.rootsMu.Unlock()
	if !same {
		x.publishGuilds()
	}
}

func (x *Index) publishGuilds() {
	x.rootsMu.Lock()
	x.rootsKept, x.groupsKept = nil, nil
	x.rootsMu.Unlock()
	if x.o.Hub == nil {
		return
	}
	g, err := x.Guilds()
	if err != nil {
		x.o.Logf("discover: guilds: %v", err)
		return
	}
	x.rootsMu.Lock()
	x.goneKept = goneOf(g)
	x.rootsMu.Unlock()
	x.o.Hub.Set("guilds", g)
}

// DeleteWorkspace takes a workspace away, and the groups in its folders: its sessions are listed
// in 其他, or in another workspace holding them. Nothing on disk is touched.
func (x *Index) DeleteWorkspace(id int64) error {
	roots, err := x.roots()
	if err != nil {
		return err
	}
	rs, ok := roots[id]
	if !ok {
		return store.ErrNoWorkspace
	}
	for _, r := range rs {
		if !x.only(r) {
			if err := x.dropGroupsIn(r); err != nil {
				return err
			}
		}
	}
	if err := x.o.Store.DeleteWorkspace(id); err != nil {
		return err
	}
	x.publishGuilds()
	x.Changed()
	return nil
}

// ErrNoName: an agent's name for its session that is nothing once cleaned.
var ErrNoName = errors.New("no name")

// ErrMove: a session or channel is not moved; where it is listed is its folder's
// (docs/workspaces.md).
var ErrMove = errors.New("a channel is listed by its folder: it is not moved")

// Patch changes what lies over session id: its name, pin, colour (archiving is the session
// manager's: it is the shown marker's, and stops a hosted agent).
func (x *Index) Patch(id string, p api.SessionPatch) error {
	st := x.o.Store
	if p.Color != nil && !validColor(*p.Color) {
		return ErrColor
	}
	if p.Workspace != nil {
		return ErrMove
	}
	if p.Name != nil && p.ByAgent {
		name := transcript.CleanName(*p.Name)
		if name == "" {
			return ErrNoName
		}
		if err := st.SetAgentName(id, name); err != nil {
			return err
		}
	} else if p.Name != nil {
		if err := st.SetName(id, oneLine(*p.Name)); err != nil {
			return err
		}
	}
	if p.Pinned != nil {
		if err := st.SetPinned(id, *p.Pinned); err != nil {
			return err
		}
	}
	if p.Color != nil {
		if err := st.SetColor(id, string(*p.Color)); err != nil {
			return err
		}
	}
	if p.Order != nil {
		if err := st.SetOrder(id, *p.Order); err != nil {
			return err
		}
	}
	x.Changed(id)
	return nil
}

// machineOf is the computer of a group's path: "" for this one's (absolute here, a Windows drive
// too), else the "<computer>" of "<computer>:<path>" (remote.GroupPath).
func machineOf(path string) string {
	return place.FromKey(path).App
}
