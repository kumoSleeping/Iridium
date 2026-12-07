package discover

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/hub"
	"github.com/kumoSleeping/iridium/internal/store"
)

// wsRig is an index of a store of its own, its home /home/u.
func wsRig(t *testing.T) (*Index, *store.Store) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "iridium.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return New(Options{Store: st, Home: "/home/u", Logf: t.Logf}), st
}

// A folder is listed in the workspace of the deepest folder holding it (its own or one more given
// it), at its machine; the home folder, / and a drive's root hold only their own; nothing is
// made for a folder none holds (其他).
func TestPlacer(t *testing.T) {
	x, st := wsRig(t)
	ir, _ := x.CreateWorkspace("/home/u/ir", "", false)
	home, _ := x.CreateWorkspace("/home/u", "", false)
	root, _ := x.CreateWorkspace("/", "", false)
	far, _ := x.CreateWorkspace("m:C:/Code/Starmod", "", false)
	drive, _ := x.CreateWorkspace("m:C:/", "", false)
	if err := x.AddFolder(ir.ID, "/home/u/ir-wt/x"); err != nil {
		t.Fatal(err)
	}
	before, _ := st.Workspaces()
	at := x.Placer()
	for p, want := range map[string]int64{
		"/home/u/ir":               ir.ID,
		"/home/u/ir/web/src":       ir.ID,
		"/home/u/ir-wt/x/internal": ir.ID,
		"/home/u/ir-wt/y":          0,
		"/home/u":                  home.ID,
		"/home/u/other":            0,
		"/":                        root.ID,
		"/tmp":                     0,
		"m:C:/Code/Starmod/x":      far.ID,
		"m:C:/":                    drive.ID,
		"m:C:/x":                   0,
		"m:/home/u/ir":             0,
		"n:C:/Code/Starmod":        0,
	} {
		if got, _ := at(p); got != want {
			t.Errorf("%s: in %d, want %d", p, got, want)
		}
		if got := x.HolderOf(p); got != want {
			t.Errorf("HolderOf %s: %d, want %d", p, got, want)
		}
	}
	if after, _ := st.Workspaces(); len(after) != len(before) {
		t.Errorf("placing made workspaces: %d, then %d", len(before), len(after))
	}
	// Taken away: listed in none, at once.
	if err := x.RemoveFolder("/home/u/ir-wt/x"); err != nil {
		t.Fatal(err)
	}
	if got, _ := x.Placer()("/home/u/ir-wt/x/internal"); got != 0 {
		t.Errorf("a folder taken off: still in %d", got)
	}
	if err := x.DeleteWorkspace(ir.ID); err != nil {
		t.Fatal(err)
	}
	if got := x.HolderOf("/home/u/ir/web"); got != 0 {
		t.Errorf("a workspace removed: still in %d", got)
	}
}

// No workspace in another's folder (but the home's, /'s, a drive root's), none of a folder twice;
// one around others asks first, then makes them its groups.
func TestCreateWorkspace(t *testing.T) {
	x, st := wsRig(t)
	if _, err := x.CreateWorkspace("/home/u", "", false); err != nil {
		t.Fatal(err)
	}
	ds, err := x.CreateWorkspace("/home/u/Ds/Ds_1017", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if ds.Name != "Ds_1017" || ds.Only {
		t.Errorf("made: %+v", ds)
	}
	if _, err := x.CreateWorkspace("/home/u/Ds/Ds_1017/", "", false); !errors.Is(err, store.ErrWorkspacePath) {
		t.Errorf("the same folder again: %v", err)
	}
	var in ErrInWorkspace
	if _, err := x.CreateWorkspace("/home/u/Ds/Ds_1017/sub", "", false); !errors.As(err, &in) || in.Name != "Ds_1017" {
		t.Errorf("in a workspace's folder: %v", err)
	}
	if err := x.AddGroup("/home/u/Ds/Ds_1017/web", ""); err != nil {
		t.Fatal(err)
	}
	other, _ := x.CreateWorkspace("/home/u/Ds/Ds_1018", "", false)
	var has ErrHasWorkspaces
	if _, err := x.CreateWorkspace("/home/u/Ds", "", false); !errors.As(err, &has) || len(has.Names) != 2 {
		t.Fatalf("around workspaces: %v", err)
	}
	ws, err := x.CreateWorkspace("/home/u/Ds", "Ds", true)
	if err != nil {
		t.Fatal(err)
	}
	all, _ := x.Workspaces()
	if len(all) != 2 {
		t.Errorf("after the merge: %+v", all)
	}
	groups, _ := x.Groups()
	byPath := map[string]string{}
	for _, g := range groups {
		byPath[g.Path] = g.Name
	}
	if len(groups) != 2 || byPath["/home/u/Ds/Ds_1017"] != "Ds_1017" || byPath["/home/u/Ds/Ds_1018"] != "Ds_1018" {
		t.Errorf("groups after the merge: %+v", groups)
	}
	if _, err := st.Workspace(other.ID); !errors.Is(err, store.ErrNoWorkspace) {
		t.Errorf("a merged workspace kept: %v", err)
	}
	if got := x.HolderOf("/home/u/Ds/Ds_1018/x"); got != ws.ID {
		t.Errorf("in a merged one: %d, want %d", got, ws.ID)
	}
	// One more folder: none a workspace holds, nor around one.
	if err := x.AddFolder(ws.ID, "/home/u/Ds/x"); err == nil {
		t.Error("one more folder in its own")
	}
	if err := x.AddFolder(ws.ID, "/home/u/Ds-wt"); err != nil {
		t.Fatal(err)
	}
	if _, err := x.CreateWorkspace("/home/u/Ds-wt/a", "", false); !errors.As(err, &in) {
		t.Errorf("in one more folder: %v", err)
	}
	// Bad paths.
	for _, p := range []string{"", "relative/x"} {
		if _, err := x.CreateWorkspace(p, "", false); err == nil {
			t.Errorf("%q made", p)
		}
	}
}

// A group is a folder below a workspace's (not the home's, /'s): none in another, none around one;
// removing the workspace takes its groups.
func TestGroups(t *testing.T) {
	x, st := wsRig(t)
	h := hub.New()
	x.o.Hub = h
	home, _ := x.CreateWorkspace("/home/u", "", false)
	ir, _ := x.CreateWorkspace("/home/u/ir", "", false)
	if err := x.AddGroup("/home/u/kumo", ""); !errors.Is(err, ErrOnlyHere) {
		t.Errorf("a group in the home's: %v", err)
	}
	if err := x.AddGroup("/srv/x", ""); !errors.Is(err, ErrNoHolder) {
		t.Errorf("a group in none: %v", err)
	}
	if err := x.AddGroup("/home/u/ir", ""); !errors.Is(err, ErrNoHolder) {
		t.Errorf("the workspace's own folder: %v", err)
	}
	if err := x.AddGroup("/home/u/ir/web", "前端"); err != nil {
		t.Fatal(err)
	}
	if err := x.AddGroup("/home/u/ir/web", ""); !errors.Is(err, store.ErrGroupPath) {
		t.Errorf("twice: %v", err)
	}
	var in ErrInGroup
	if err := x.AddGroup("/home/u/ir/web/src", ""); !errors.As(err, &in) || in.Name != "前端" {
		t.Errorf("in a group: %v", err)
	}
	if err := x.AddGroup("/home/u/ir/internal/store", ""); err != nil {
		t.Fatal(err)
	}
	if err := x.AddGroup("/home/u/ir/internal", ""); !errors.As(err, &in) {
		t.Errorf("around a group: %v", err)
	}
	if err := x.RenameGroup("/home/u/ir/internal/store", "存储"); err != nil {
		t.Fatal(err)
	}
	// Its folders are not on this machine's disk (Gone).
	var carried api.Guilds
	json.Unmarshal(h.Get("guilds"), &carried)
	if len(carried.Guilds) != 2 || len(carried.Groups) != 2 || carried.Groups[0] != (api.FolderGroup{Path: "/home/u/ir/internal/store", Name: "存储", Gone: true}) {
		t.Errorf("carried: %s", h.Get("guilds"))
	}
	red := api.Color("red")
	if err := x.MarkFolder("/home/u/ir/web", api.FolderPatch{Color: &red}); err != nil {
		t.Fatal(err)
	}
	if err := x.RemoveGroup("/home/u/ir/internal/store"); err != nil {
		t.Fatal(err)
	}
	if err := x.RemoveGroup("/home/u/ir/internal/store"); !errors.Is(err, store.ErrNoGroup) {
		t.Errorf("removed twice: %v", err)
	}
	if err := x.DeleteWorkspace(ir.ID); err != nil {
		t.Fatal(err)
	}
	if g, _ := x.Groups(); len(g) != 0 {
		t.Errorf("groups of a workspace removed: %+v", g)
	}
	if c, _ := st.FolderColors(); len(c) != 0 {
		t.Errorf("a removed group's colour kept: %v", c)
	}
	// Set again: none of what it had comes back.
	again, _ := x.CreateWorkspace("/home/u/ir", "", false)
	if again.ID == ir.ID || again.Name != "ir" {
		t.Errorf("again: %+v", again)
	}
	if x.HolderOf("/home/u") != home.ID {
		t.Error("the home's")
	}
}

// A workspace says whether it holds only its own folder (/, the home folder, a drive's root or a
// home at another machine), so the page has no groups for it.
func TestWorkspacesOnly(t *testing.T) {
	x, _ := wsRig(t)
	want := map[string]bool{"/": true, "/home/u": true, "/home/u/ir": false, "m:C:/": true, "m:C:/Users/o": true, "m:C:/Code": false}
	for p := range want {
		if _, err := x.CreateWorkspace(p, "", false); err != nil {
			t.Fatal(err)
		}
	}
	got, err := x.Workspaces()
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range got {
		if w.Only != want[w.Path] {
			t.Errorf("%s: only %v, want %v", w.Path, w.Only, want[w.Path])
		}
	}
}

// A session is not moved: where it is listed is its folder's.
func TestNoMove(t *testing.T) {
	x, _ := wsRig(t)
	ws, _ := x.CreateWorkspace("/home/u/ir", "", false)
	if err := x.Patch("s", api.SessionPatch{Workspace: &ws.ID}); !errors.Is(err, ErrMove) {
		t.Errorf("moved: %v", err)
	}
}

// A workspace's or a group's folder gone from disk is said so (Gone), carried again at the next
// rescan, and is not once made again; one at another machine is never looked at.
func TestGone(t *testing.T) {
	x, _ := wsRig(t)
	h := hub.New()
	x.o.Hub = h
	dir := t.TempDir()
	ws := filepath.Join(dir, "ws")
	sub := filepath.Join(ws, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	w, _ := x.CreateWorkspace(ws, "", false)
	if _, err := x.CreateWorkspace("m:/nowhere", "", false); err != nil {
		t.Fatal(err)
	}
	if err := x.AddGroup(sub, ""); err != nil {
		t.Fatal(err)
	}
	gone := func() (wsGone, groupGone, farGone bool) {
		t.Helper()
		var g api.Guilds
		if err := json.Unmarshal(h.Get("guilds"), &g); err != nil {
			t.Fatal(err)
		}
		for _, x := range g.Guilds {
			if x.ID == w.ID {
				wsGone = x.Gone
			} else {
				farGone = x.Gone
			}
		}
		return wsGone, g.Groups[0].Gone, farGone
	}
	if a, b, c := gone(); a || b || c {
		t.Fatalf("on disk: %v %v %v", a, b, c)
	}
	if err := os.RemoveAll(ws); err != nil {
		t.Fatal(err)
	}
	x.lookGone()
	if a, b, c := gone(); !a || !b || c {
		t.Fatalf("gone: %v %v %v", a, b, c)
	}
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	x.lookGone()
	if a, b, _ := gone(); a || b {
		t.Fatalf("made again: %v %v", a, b)
	}
}
