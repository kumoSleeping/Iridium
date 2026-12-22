package store

import (
	"database/sql"
	"errors"
	"strconv"

	"github.com/kumoSleeping/iridium/internal/fault"
)

// ErrNoWorkspace: no workspace of that id.
var ErrNoWorkspace = fault.New(fault.NoSuchWorkspace, "no such workspace")

// Assignment is where a session was put: Workspace 0 is none (未归类). Manual: the user moved it,
// so discovery never moves it again.
type Assignment struct {
	Workspace int64
	Manual    bool
}

// Assignments is every session that was put somewhere, unassigned ones too: a session with a row
// here has been seen, and is never classified again.
func (s *Store) Assignments() (map[string]Assignment, error) {
	rows, err := s.db.Query(`SELECT session, IFNULL(workspace, 0), manual FROM assignments`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]Assignment{}
	for rows.Next() {
		var id string
		var a Assignment
		if err := rows.Scan(&id, &a.Workspace, &a.Manual); err != nil {
			return nil, err
		}
		out[id] = a
	}
	return out, rows.Err()
}

// AssignIfNew puts a session seen for the first time in a workspace (0: none). A session with a
// row already is left where it is; ok says whether this wrote one.
func (s *Store) AssignIfNew(session string, workspace int64) (bool, error) {
	var ws any
	if workspace != 0 {
		ws = workspace
	}
	r, err := s.db.Exec(`INSERT INTO assignments (session, workspace, manual, at) VALUES (?, ?, 0, ?) ON CONFLICT (session) DO NOTHING`, session, ws, now())
	if err != nil {
		return false, err
	}
	n, err := r.RowsAffected()
	return n == 1, err
}

// AssignAuto puts session in workspace by discovery: one not assigned yet, or in none and not
// moved there by you. False if it was not put there.
func (s *Store) AssignAuto(session string, workspace int64) (bool, error) {
	r, err := s.db.Exec(`INSERT INTO assignments (session, workspace, manual, at) VALUES (?, ?, 0, ?)
		ON CONFLICT (session) DO UPDATE SET workspace = excluded.workspace, at = excluded.at
		WHERE assignments.workspace IS NULL AND assignments.manual = 0`, session, workspace, now())
	if err != nil {
		return false, err
	}
	n, err := r.RowsAffected()
	return n == 1, err
}

// Move is the user moving a session to a workspace (0: none). It sticks: discovery never moves
// the session again.
func (s *Store) Move(session string, workspace int64) error {
	if workspace != 0 {
		if _, err := s.Workspace(workspace); err != nil {
			return err
		}
	}
	return s.Assign(session, workspace, true)
}

// Workspace is the workspace of id, or ErrNoWorkspace.
func (s *Store) Workspace(id int64) (Workspace, error) {
	w := Workspace{ID: id}
	err := s.db.QueryRow(`SELECT name, path, flat, color, parent FROM workspaces WHERE id = ?`, id).Scan(&w.Name, &w.Path, &w.Flat, &w.Color, &w.Parent)
	if errors.Is(err, sql.ErrNoRows) {
		return w, ErrNoWorkspace
	}
	return w, err
}

func workspaceCountByPath(q interface{ QueryRow(string, ...any) *sql.Row }, path string) (int, error) {
	if path == "" {
		return 0, nil
	}
	var n int
	err := q.QueryRow(`SELECT COUNT(*) FROM workspaces WHERE path = ?`, path).Scan(&n)
	return n, err
}

func (s *Store) UpdateWorkspace(id int64, name, path *string) error {
	r, err := s.db.Exec(`UPDATE workspaces SET name=COALESCE(?1,name), path=COALESCE(?2,path),
        flat=CASE WHEN ?2 IS NOT NULL AND ?2<>path THEN 0 ELSE flat END WHERE id=?3`, name, path, id)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return ErrNoWorkspace
	}
	return nil
}

// ErrNesting: a group put where groups do not go: in itself, in a subgroup, or holding subgroups
// itself (one level, kumo #477).
var ErrNesting = fault.New(fault.BadRequest, "a group goes in a group at the top, and one with groups in it in none")

// SetWorkspaceParent puts group id in group parent (0: at the top), one level: parent at the top,
// id holding none.
func (s *Store) SetWorkspaceParent(id, parent int64) error {
	return s.Tx(func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM workspaces WHERE id = ?`, id).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			return ErrNoWorkspace
		}
		if parent != 0 {
			if parent == id {
				return ErrNesting
			}
			var up int64
			err := tx.QueryRow(`SELECT parent FROM workspaces WHERE id = ?`, parent).Scan(&up)
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNoWorkspace
			}
			if err != nil {
				return err
			}
			if up != 0 {
				return ErrNesting
			}
			if err := tx.QueryRow(`SELECT COUNT(*) FROM workspaces WHERE parent = ?`, id).Scan(&n); err != nil {
				return err
			}
			if n > 0 {
				return ErrNesting
			}
		}
		_, err := tx.Exec(`UPDATE workspaces SET parent = ? WHERE id = ?`, parent, id)
		return err
	})
}

// SetWorkspaceColor stores a group's colour tag ("" clears it).
func (s *Store) SetWorkspaceColor(id int64, color string) error {
	r, err := s.db.Exec(`UPDATE workspaces SET color = ? WHERE id = ?`, color, id)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return ErrNoWorkspace
	}
	return nil
}

// SyncSoleGroupColor keeps folder and group colours bidirectionally in sync when path has a single
// bound group; when multiple groups share path, neither side overwrites the other.
func (s *Store) SyncSoleGroupColor(path, color string, toFolder bool) error {
	n, err := workspaceCountByPath(s.db, path)
	if err != nil || n != 1 {
		return err
	}
	if toFolder {
		return s.SetFolderColor(path, color)
	}
	_, err = s.db.Exec(`UPDATE workspaces SET color = ? WHERE path = ?`, color, path)
	return err
}

func GuildAvatarKey(id int64) string { return "guild:" + strconv.FormatInt(id, 10) }

func deleteGroup(tx *sql.Tx, id int64) error {
	if err := removeGuild(tx, id); err != nil {
		return err
	}
	// Its subgroups back at the top.
	if _, err := tx.Exec("UPDATE workspaces SET parent = 0 WHERE parent = ?", id); err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM avatars WHERE key=?", GuildAvatarKey(id)); err != nil {
		return err
	}
	_, err := tx.Exec("DELETE FROM workspaces WHERE id=?", id)
	return err
}

// DeleteWorkspace drops a workspace, removed by you: its sessions are put in none by hand (未分组),
// so discovery leaves them there, and its folder is marked ungrouped (only: that folder alone, not
// those below it), so discovery makes no group there again.
func (s *Store) DeleteWorkspace(id int64, only bool) error {
	defer s.accessChanged()
	defer s.facesChanged()
	return s.Tx(func(tx *sql.Tx) error {
		var path string
		err := tx.QueryRow(`SELECT path FROM workspaces WHERE id = ?`, id).Scan(&path)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNoWorkspace
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE assignments SET workspace = NULL, manual = 1, at = ? WHERE workspace = ?`, now(), id); err != nil {
			return err
		}
		if err := deleteGroup(tx, id); err != nil {
			return err
		}
		if path == "" {
			return nil
		}
		// Only mark the folder ungrouped when no sibling group still uses it.
		remaining, err := workspaceCountByPath(tx, path)
		if err != nil {
			return err
		}
		if remaining > 0 {
			return nil
		}
		_, err = tx.Exec(`INSERT INTO ungrouped (path, only, at) VALUES (?, ?, ?)
			ON CONFLICT (path) DO UPDATE SET only = excluded.only, at = excluded.at`, path, only, now())
		return err
	})
}

// DropWorkspace removes workspace id as discovery would never have made it (upgrade
// 0.2.121-computer-groups): its sessions to none as discovery's, so a group made there by hand
// later takes them; its folder not marked. ErrNoWorkspace if there is none.
func (s *Store) DropWorkspace(id int64) error {
	defer s.accessChanged()
	defer s.facesChanged()
	return s.Tx(func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM workspaces WHERE id = ?`, id).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			return ErrNoWorkspace
		}
		// Before the group goes: its assignments go with it (ON DELETE CASCADE).
		if _, err := tx.Exec(`UPDATE assignments SET workspace = NULL, manual = 0, at = ? WHERE workspace = ?`, now(), id); err != nil {
			return err
		}
		return deleteGroup(tx, id)
	})
}

// Ungrouped is a folder whose group was removed (DeleteWorkspace): discovery groups no session
// there, nor below it unless Only.
type Ungrouped struct {
	Path string
	Only bool
}

// Ungrouped is every folder whose group was removed and not made again by hand.
func (s *Store) Ungrouped() ([]Ungrouped, error) {
	rows, err := s.db.Query(`SELECT path, only FROM ungrouped ORDER BY path`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Ungrouped
	for rows.Next() {
		var u Ungrouped
		if err := rows.Scan(&u.Path, &u.Only); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// Regrouped takes the mark off folder path: a group was made there by hand.
func (s *Store) Regrouped(path string) error {
	_, err := s.db.Exec(`DELETE FROM ungrouped WHERE path = ?`, path)
	return err
}

// Adopt puts the given sessions in workspace, those that are in none and were never moved by
// the user; the others stay. It gives how many moved.
func (s *Store) Adopt(workspace int64, sessions []string) (int, error) {
	n := 0
	err := s.Tx(func(tx *sql.Tx) error {
		for _, id := range sessions {
			r, err := tx.Exec(`INSERT INTO assignments (session, workspace, manual, at) VALUES (?, ?, 0, ?)
				ON CONFLICT (session) DO UPDATE SET workspace = excluded.workspace, at = excluded.at
				WHERE assignments.workspace IS NULL AND assignments.manual = 0`, id, workspace, now())
			if err != nil {
				return err
			}
			k, _ := r.RowsAffected()
			n += int(k)
		}
		return nil
	})
	return n, err
}
