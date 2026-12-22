package session

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/fault"
	"github.com/kumoSleeping/iridium/internal/pathsafe"
	"github.com/kumoSleeping/iridium/internal/place"
	"github.com/kumoSleeping/iridium/internal/remote"
	"github.com/kumoSleeping/iridium/internal/store"
	"github.com/kumoSleeping/iridium/internal/transcript"
)

var (
	// ErrColor is an invalid colour tag.
	ErrColor = fault.New(fault.BadRequest, "not a colour tag")
	// ErrNoName: an agent's name for its session that is nothing once cleaned.
	ErrNoName = fault.New(fault.BadRequest, "no name")
)

var homeLike = regexp.MustCompile(`^(?:[A-Za-z]:/Users/[^/]+|/Users/[^/]+|/home/[^/]+|/root)/?$`)

func cleanLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// dropStaleColors takes off the tags in a colour no longer offered.
func (m *Manager) dropStaleColors() {
	if m.o.Store == nil {
		return
	}
	keep := make([]string, len(api.Colors))
	for i, c := range api.Colors {
		keep[i] = string(c)
	}
	if err := m.o.Store.KeepColors(keep); err != nil {
		m.o.Logf("session: colors: %v", err)
	}
}

// SetRemote sets or updates the executor hub used by workspace status and remote folder checks.
func (m *Manager) SetRemote(r *remote.Hub) {
	m.remote.Store(r)
}

func (m *Manager) remoteHub() *remote.Hub {
	if r := m.remote.Load(); r != nil {
		return r
	}
	return m.o.Remote
}

// SetComputerNames tells the manager the name of each computer joined here (by its app ID; "" none),
// for its groups (api.Workspace.ComputerName), and republishes guilds.
func (m *Manager) SetComputerNames(f func(id string) string) {
	m.computerNames.Store(&f)
	m.PublishGuilds()
}

// SetNodeOnline tells the manager whether a linked node ID is online (for groups bound to a Link folder).
func (m *Manager) SetNodeOnline(f func(id string) bool) {
	m.nodeOnline.Store(&f)
}

func (m *Manager) holdsDir(root, cwd string, flat bool) bool {
	if root == "" || cwd == "" {
		return false
	}
	if root == "/" || (m.o.LoginHome != "" && root == m.o.LoginHome) || m.remoteTop(root) || flat {
		return cwd == root
	}
	return withinPlace(cwd, root)
}

func (m *Manager) remoteTop(root string) bool {
	machine, p, ok := strings.Cut(root, ":")
	if !ok || strings.HasPrefix(root, "/") {
		return false
	}
	if p == "/" || len(p) <= 3 && strings.HasSuffix(strings.TrimSuffix(p, "/"), ":") {
		return true
	}
	if hub := m.remoteHub(); hub != nil {
		if mc := hub.Find(machine); mc != nil {
			if hi, _ := mc.Hello(); hi != nil && hi.Home != "" {
				return root == place.Key(place.Place{App: machine, Path: hi.Home})
			}
		}
	}
	return homeLike.MatchString(p)
}

func (m *Manager) scratch(root string) bool {
	machine, p, ok := strings.Cut(root, ":")
	if !ok || strings.HasPrefix(root, "/") || filepath.IsAbs(root) {
		if p := m.StorageLocations().Scratch; p != "" {
			return root == p
		}
		if m.o.LoginHome != "" && root == filepath.Join(m.o.LoginHome, api.ScratchDir) {
			return true
		}
		home, ok := strings.CutSuffix(strings.TrimSuffix(filepath.ToSlash(root), "/"), "/"+api.ScratchDir)
		return ok && homeLike.MatchString(home)
	}
	if hub := m.remoteHub(); hub != nil {
		if mc := hub.Find(machine); mc != nil {
			if hi, _ := mc.Hello(); hi != nil && hi.Home != "" {
				return root == place.Key(place.Place{App: machine, Path: remote.Join(hi.Sep, hi.Home, api.ScratchDir)})
			}
		}
	}
	home, ok := strings.CutSuffix(strings.TrimSuffix(p, "/"), "/"+api.ScratchDir)
	return ok && homeLike.MatchString(home)
}

func (m *Manager) ungrouped(cwd, root string, marks []store.Ungrouped) bool {
	for _, mk := range marks {
		if len(mk.Path) > len(root) && (cwd == mk.Path || !mk.Only && withinPlace(cwd, mk.Path)) {
			return true
		}
	}
	return false
}

func (m *Manager) groupOf(cwd string, ws []store.Workspace) (int64, string) {
	best, bestRoot, depth := int64(0), "", -1
	for _, w := range ws {
		if m.holdsDir(w.Path, cwd, w.Flat) && len(w.Path) > depth {
			best, bestRoot, depth = w.ID, w.Path, len(w.Path)
		}
	}
	return best, bestRoot
}

// GroupFor is the group a session or channel in cwd goes in as it is made: the deepest holding it;
// else a new group of cwd. 0 if cwd is in a folder whose group was removed, or at another computer
// where no group was made by hand.
func (m *Manager) GroupFor(cwd string) int64 {
	if cwd == "" || m.o.Store == nil {
		return 0
	}
	ws, err := m.o.Store.Workspaces()
	if err != nil {
		m.o.Logf("session: %v", err)
		return 0
	}
	marks, err := m.o.Store.Ungrouped()
	if err != nil {
		m.o.Logf("session: %v", err)
		return 0
	}
	id, root := m.groupOf(cwd, ws)
	if m.ungrouped(cwd, root, marks) {
		return 0
	}
	if id != 0 || place.FromKey(cwd).App != "" {
		return id
	}
	w, err := m.groupFor(cwd)
	if err != nil {
		m.o.Logf("session: a group for %s: %v", cwd, err)
		return 0
	}
	return w.ID
}

// HolderOf is the group a folder cwd is listed under now (the deepest holding it), making none.
func (m *Manager) HolderOf(cwd string) int64 {
	if m.o.Store == nil {
		return 0
	}
	ws, err := m.o.Store.Workspaces()
	if err != nil {
		return 0
	}
	id, _ := m.groupOf(cwd, ws)
	return id
}

func (m *Manager) groupFor(cwd string) (store.Workspace, error) {
	cwd = place.Key(place.Place{Path: cwd})
	ws, err := m.o.Store.Workspaces()
	if err != nil {
		return store.Workspace{}, err
	}
	for _, w := range ws {
		if w.Path == cwd {
			return w, nil
		}
	}
	id, err := m.o.Store.AddWorkspace(cleanLine(filepath.Base(cwd)), cwd)
	if err != nil {
		return store.Workspace{}, err
	}
	m.PublishGuilds()
	return store.Workspace{ID: id, Name: filepath.Base(cwd), Path: cwd}, nil
}

func withinPlace(path, dir string) bool {
	p, d := place.FromKey(path), place.FromKey(dir)
	return p.App == d.App && pathsafe.Within(p.Path, d.Path)
}

func (m *Manager) Workspaces() ([]api.Workspace, error) {
	if m.o.Store == nil {
		return nil, nil
	}
	ws, err := m.o.Store.Workspaces()
	if err != nil {
		return nil, err
	}
	keys, err := m.o.Store.GroupOrder()
	if err != nil {
		return nil, err
	}
	gone, err := m.o.Store.GoneFolders()
	if err != nil {
		m.o.Logf("session: gone folders: %v", err)
	}
	out := make([]api.Workspace, 0, len(ws))
	faces, err := m.o.Store.Faces()
	if err != nil {
		return nil, err
	}
	for _, w := range ws {
		g := m.workspace(w, gone)
		if v := faces.Versions[store.GuildAvatarKey(w.ID)]; v != "" {
			g.Avatar = fmt.Sprintf("/v1/internal/guilds/%d/avatar?v=%s", w.ID, v)
		}
		out = append(out, g)
	}
	rank := func(w api.Workspace) int {
		if i := slices.Index(keys, groupKey(w.ID)); i >= 0 {
			return i
		}
		return len(keys)
	}
	slices.SortStableFunc(out, func(a, b api.Workspace) int { return rank(a) - rank(b) })
	return out, nil
}

func (m *Manager) goneGroup(gone map[store.GoneFolder]int64, path string) bool {
	p := place.FromKey(path)
	if gone[store.GoneFolder{Computer: p.App, Path: p.Path}] == 0 {
		return false
	}
	return p.App == "" || m.connected(p.App)
}

func (m *Manager) connected(id string) bool {
	if f := m.nodeOnline.Load(); f != nil && (*f)(id) {
		return true
	}
	hub := m.remoteHub()
	if hub == nil {
		return false
	}
	mc := hub.Find(id)
	if mc == nil {
		return false
	}
	_, ok := mc.Hello()
	return ok
}

func (m *Manager) workspace(w store.Workspace, gone map[store.GoneFolder]int64) api.Workspace {
	if w.Path == "" {
		return api.Workspace{ID: w.ID, Name: w.Name, Color: api.Color(w.Color), Parent: w.Parent}
	}
	out := api.Workspace{ID: w.ID, Name: w.Name, Path: w.Path, Color: api.Color(w.Color), Only: m.onlyOwn(w), Scratch: m.scratch(w.Path), Gone: m.goneGroup(gone, w.Path), Parent: w.Parent}
	if p := place.FromKey(w.Path); p.App != "" {
		out.Computer, out.ComputerName, out.Folder = p.App, m.computerName(p.App), p.Path
		out.Offline = m.remoteHub() != nil && !m.connected(p.App)
	}
	return out
}

func (m *Manager) computerName(id string) string {
	if f := m.computerNames.Load(); f != nil {
		return (*f)(id)
	}
	return ""
}

func (m *Manager) onlyOwn(w store.Workspace) bool {
	return w.Path == "/" || (m.o.LoginHome != "" && w.Path == m.o.LoginHome) || m.remoteTop(w.Path) || w.Flat
}

func groupKey(id int64) string { return "w" + strconv.FormatInt(id, 10) }

// CreateWorkspace makes the group of folder path by hand (POST internal/guilds).
func (m *Manager) CreateWorkspace(path, name string, color ...api.Color) (api.Workspace, error) {
	var c api.Color
	if len(color) > 0 {
		c = color[0]
		if !c.Normalize() {
			return api.Workspace{}, ErrColor
		}
	}
	at := place.FromKey(path)
	if at.App == "" && path != "" {
		path = filepath.Clean(path)
		at.Path = path
	}
	if name = cleanLine(name); name == "" {
		if path == "" {
			return api.Workspace{}, errors.New("a group needs a name")
		}
		name = folderName(at.Path)
	}
	id, err := m.o.Store.AddWorkspace(name, path)
	if err != nil {
		return api.Workspace{}, err
	}
	if c != "" {
		if err := m.o.Store.SetWorkspaceColor(id, string(c)); err != nil {
			return api.Workspace{}, err
		}
		if path != "" && filepath.IsAbs(path) {
			if err := m.o.Store.SyncSoleGroupColor(path, string(c), true); err != nil {
				return api.Workspace{}, err
			}
		}
	}
	if path != "" {
		if err := m.o.Store.Regrouped(path); err != nil {
			return api.Workspace{}, err
		}
	}
	m.PublishGuilds()
	return m.workspace(store.Workspace{ID: id, Name: name, Path: path, Color: string(c)}, nil), nil
}

func folderName(p string) string {
	t := strings.TrimRight(p, `/\`)
	if i := strings.LastIndexAny(t, `/\`); i >= 0 && i < len(t)-1 {
		return t[i+1:]
	}
	if t == "" {
		return p
	}
	return t
}

func (m *Manager) UpdateWorkspace(id int64, name, path *string) error {
	if name != nil {
		n := cleanLine(*name)
		if n == "" {
			return errors.New("a group needs a name")
		}
		name = &n
	}
	if err := m.o.Store.UpdateWorkspace(id, name, path); err != nil {
		return err
	}
	if path != nil && *path != "" {
		if err := m.o.Store.Regrouped(*path); err != nil {
			return err
		}
	}
	m.PublishGuilds()
	return nil
}

func (m *Manager) SetWorkspaceParent(id, parent int64) error {
	for _, g := range []int64{id, parent} {
		if g == 0 {
			continue
		}
		w, err := m.o.Store.Workspace(g)
		if err != nil {
			return err
		}
		if parent != 0 && m.scratch(w.Path) {
			return store.ErrNesting
		}
	}
	if err := m.o.Store.SetWorkspaceParent(id, parent); err != nil {
		return err
	}
	m.PublishGuilds()
	return nil
}

func (m *Manager) SetWorkspaceColor(id int64, c api.Color) error {
	if !c.Normalize() {
		return ErrColor
	}
	w, err := m.o.Store.Workspace(id)
	if err != nil {
		return err
	}
	if err := m.o.Store.SetWorkspaceColor(id, string(c)); err != nil {
		return err
	}
	if w.Path != "" && filepath.IsAbs(w.Path) {
		if err := m.o.Store.SyncSoleGroupColor(filepath.Clean(w.Path), string(c), true); err != nil {
			return err
		}
	}
	m.PublishGuilds()
	return nil
}

func validGroupKey(k string) bool {
	rest, ok := strings.CutPrefix(k, "w")
	if !ok || rest == "" {
		return false
	}
	if node, id, remote := strings.Cut(rest, "/"); remote {
		if node == "" || strings.ContainsAny(node, "/ \t\n\r") {
			return false
		}
		n, err := strconv.ParseInt(id, 10, 64)
		return err == nil && n > 0
	}
	n, err := strconv.ParseInt(rest, 10, 64)
	return err == nil && n > 0
}

func (m *Manager) SetGroupOrder(keys []string) error {
	const maxGroupOrder = 512
	if len(keys) > maxGroupOrder {
		return errors.New("too many group keys")
	}
	seen := make(map[string]bool, len(keys))
	clean := make([]string, 0, len(keys))
	for _, k := range keys {
		if !validGroupKey(k) {
			return fmt.Errorf("bad group key %q", k)
		}
		if seen[k] {
			continue
		}
		seen[k] = true
		clean = append(clean, k)
	}
	if err := m.o.Store.SetGroupOrder(clean); err != nil {
		return err
	}
	m.PublishGuilds()
	return nil
}

func (m *Manager) MoveGroup(id int64, position int) error {
	ws, err := m.Workspaces()
	if err != nil {
		return err
	}
	localKeys := make(map[string]bool, len(ws))
	found := false
	for _, w := range ws {
		if w.ID == id {
			found = true
		}
		localKeys[groupKey(w.ID)] = true
	}
	if !found {
		return store.ErrNoWorkspace
	}
	stored, err := m.o.Store.GroupOrder()
	if err != nil {
		return err
	}
	target := groupKey(id)
	keys := make([]string, 0, len(ws)+len(stored))
	seen := make(map[string]bool, len(ws)+len(stored))
	for _, k := range stored {
		if k == target || seen[k] {
			continue
		}
		if strings.Contains(k, "/") || localKeys[k] {
			seen[k] = true
			keys = append(keys, k)
		}
	}
	for _, w := range ws {
		k := groupKey(w.ID)
		if k == target || seen[k] {
			continue
		}
		seen[k] = true
		keys = append(keys, k)
	}
	keys = slices.Insert(keys, max(0, min(position, len(keys))), target)
	if err := m.o.Store.SetGroupOrder(keys); err != nil {
		return err
	}
	m.PublishGuilds()
	return nil
}

func (m *Manager) Marks() ([]api.FolderMark, error) {
	st := m.o.Store
	if st == nil {
		return nil, nil
	}
	order, err := st.FolderOrder()
	if err != nil {
		return nil, err
	}
	pinned, err := st.FolderPins()
	if err != nil {
		return nil, err
	}
	colors, err := st.FolderColors()
	if err != nil {
		return nil, err
	}
	mp := map[string]*api.FolderMark{}
	at := func(p string) *api.FolderMark {
		if mp[p] == nil {
			mp[p] = &api.FolderMark{Path: p}
		}
		return mp[p]
	}
	for p, o := range order {
		at(p).Order = o
	}
	for _, p := range pinned {
		at(p).Pinned = true
	}
	for p, c := range colors {
		at(p).Color = api.Color(c)
	}
	out := make([]api.FolderMark, 0, len(mp))
	for _, f := range mp {
		out = append(out, *f)
	}
	slices.SortFunc(out, func(a, b api.FolderMark) int { return strings.Compare(a.Path, b.Path) })
	return out, nil
}

func (m *Manager) MarkFolder(path string, p api.FolderPatch) error {
	if path == "" || len(path) > 4096 {
		return errors.New("no folder path")
	}
	if p.Color != nil {
		if !p.Color.Normalize() {
			return ErrColor
		}
		if !filepath.IsAbs(path) {
			return errors.New("a colour goes on a folder here (an absolute path)")
		}
	}
	st := m.o.Store
	if p.Order != nil {
		if err := st.SetFolderOrder(path, *p.Order); err != nil {
			return err
		}
	}
	if p.Pinned != nil {
		if err := st.SetFolderPinned(path, *p.Pinned); err != nil {
			return err
		}
	}
	if p.Color != nil {
		clean := filepath.Clean(path)
		if err := st.SetFolderColor(clean, string(*p.Color)); err != nil {
			return err
		}
		if err := st.SyncSoleGroupColor(clean, string(*p.Color), false); err != nil {
			return err
		}
	}
	m.PublishGuilds()
	return nil
}

// Guilds is the carried state "guilds".
func (m *Manager) Guilds() (api.Guilds, error) {
	ws, err := m.Workspaces()
	if err != nil {
		return api.Guilds{}, err
	}
	marks, err := m.Marks()
	if err != nil {
		return api.Guilds{}, err
	}
	var order []string
	if m.o.Store != nil {
		order, err = m.o.Store.GroupOrder()
		if err != nil {
			return api.Guilds{}, err
		}
	}
	return api.Guilds{Guilds: ws, Folders: marks, Order: order}, nil
}

// PublishGuilds updates the carried state "guilds" on the hub.
func (m *Manager) PublishGuilds() {
	if m.o.Hub == nil || m.o.Store == nil {
		return
	}
	g, err := m.Guilds()
	if err != nil {
		m.o.Logf("session: guilds: %v", err)
		return
	}
	m.o.Hub.Set("guilds", g)
}

// DeleteWorkspace removes a group and leaves its channels/sessions ungrouped.
func (m *Manager) DeleteWorkspace(id int64) error {
	before, err := m.o.Store.Assignments()
	if err != nil {
		return err
	}
	ws, err := m.o.Store.Workspaces()
	if err != nil {
		return err
	}
	only := false
	if i := slices.IndexFunc(ws, func(w store.Workspace) bool { return w.ID == id }); i >= 0 {
		if m.scratch(ws[i].Path) {
			return errors.New("cannot remove the scratch group")
		}
		only = m.onlyOwn(ws[i])
	}
	if err := m.o.Store.DeleteWorkspace(id, only); err != nil {
		return err
	}
	var ids []string
	for sid, a := range before {
		if a.Workspace == id {
			ids = append(ids, sid)
		}
	}
	m.PublishGuilds()
	m.Refresh(ids)
	return nil
}

// Patch changes what lies over session or channel id: its name, pin, colour, workspace, order.
func (m *Manager) Patch(id string, p api.SessionPatch) error {
	st := m.o.Store
	if !p.Color.Normalize() {
		return ErrColor
	}
	if p.Workspace != nil {
		if err := st.Move(id, *p.Workspace); err != nil {
			return err
		}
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
		if err := st.SetName(id, cleanLine(*p.Name)); err != nil {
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
	m.Refresh([]string{id})
	return nil
}
