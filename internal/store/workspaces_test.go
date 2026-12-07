package store

import (
	"path/filepath"
	"testing"
)

func TestWorkspaces(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ws, err := s.CreateWorkspace("w", "/w")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateWorkspace("w2", "/w"); err != ErrWorkspacePath {
		t.Errorf("same folder: %v", err)
	}
	must(t, s.TakeOut("a"))
	if err := s.DeleteWorkspace(ws); err != nil {
		t.Fatal(err)
	}
	// Taken out from under its launcher whatever workspace is set or removed.
	if o, _ := s.Overlays(); !o["a"].TakenOut {
		t.Errorf("overlay: %+v", o["a"])
	}
	if err := s.DeleteWorkspace(ws); err != ErrNoWorkspace {
		t.Errorf("delete twice: %v", err)
	}
	if err := s.RenameWorkspace(ws, "x"); err != ErrNoWorkspace {
		t.Errorf("rename gone: %v", err)
	}
	// Removed and set again: a new ID.
	if again, _ := s.CreateWorkspace("w", "/w"); again == ws {
		t.Errorf("ID %d given again", ws)
	}
}

// Migration 77: one taken out from under its launcher (assignments.manual) in taken_out; the
// folders' pins and a workspace's hidden and flat gone; assignments kept for the upgrade to read,
// then dropped (DropAssignments).
func TestLeftOverDropped(t *testing.T) {
	path := filepath.Join(t.TempDir(), "iridium.db")
	db := openAt(t, path, 76)
	if _, err := db.Exec(`INSERT INTO workspaces (id, name, path, created_at, hidden, flat) VALUES (3, 'w', '/w', 1, 1, 1);
		INSERT INTO assignments (session, workspace, manual, at) VALUES ('out', 3, 1, 7), ('auto', 3, 0, 8), ('none', NULL, 1, 9);
		INSERT INTO folder_pins (path, at) VALUES ('/w/x', 1)`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	o, _ := s.Overlays()
	if !o["out"].TakenOut || !o["none"].TakenOut || o["auto"].TakenOut {
		t.Errorf("taken out: %+v", o)
	}
	if ws, err := s.Workspaces(); err != nil || len(ws) != 1 || ws[0] != (Workspace{ID: 3, Name: "w", Path: "/w"}) {
		t.Errorf("workspaces: %+v %v", ws, err)
	}
	var n int
	for _, q := range []string{
		`SELECT COUNT(*) FROM sqlite_master WHERE name = 'folder_pins'`,
		`SELECT COUNT(*) FROM pragma_table_info('workspaces') WHERE name IN ('hidden', 'flat')`,
	} {
		if err := s.db.QueryRow(q).Scan(&n); err != nil || n != 0 {
			t.Errorf("%s: %d %v", q, n, err)
		}
	}
	if a, err := s.OldAssignments(); err != nil || a["out"] != (Assignment{Workspace: 3, Manual: true}) || len(a) != 3 {
		t.Errorf("old assignments: %+v %v", a, err)
	}
	must(t, s.DropAssignments())
	must(t, s.DropAssignments())
	if _, err := s.OldAssignments(); err == nil {
		t.Error("assignments still there")
	}
	// A session made its own channel (MoveOwn) after: taken_out goes with it, assignments gone.
	must(t, s.TakeOut("later"))
	if o, _ := s.Overlays(); !o["later"].TakenOut {
		t.Errorf("later: %+v", o["later"])
	}
}
