package store

import (
	"database/sql"
	"errors"
	"strings"
)

// ErrNoWorkspace: no workspace of that id.
var ErrNoWorkspace = errors.New("no such workspace")

// ErrWorkspacePath: a workspace of that folder is there already.
var ErrWorkspacePath = errors.New("a workspace of that folder exists")

// Assignment is the group a session was put in before workspaces were set by hand (0: none),
// and whether it was put there by hand: read once, by the upgrade that kept or dropped those
// groups (server upgradeWorkspaces), before 0.2.119-assignments drops the table.
type Assignment struct {
	Workspace int64
	Manual    bool
}

// OldAssignments is every row of assignments, by session (for the upgrade alone).
func (s *Store) OldAssignments() (map[string]Assignment, error) {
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

// DropAssignments drops the table of OldAssignments, read by then.
func (s *Store) DropAssignments() error {
	_, err := s.db.Exec(`DROP TABLE IF EXISTS assignments`)
	return err
}

// Workspace is the workspace of id, or ErrNoWorkspace.
func (s *Store) Workspace(id int64) (Workspace, error) {
	w := Workspace{ID: id}
	err := s.db.QueryRow(`SELECT name, path FROM workspaces WHERE id = ?`, id).Scan(&w.Name, &w.Path)
	if errors.Is(err, sql.ErrNoRows) {
		return w, ErrNoWorkspace
	}
	return w, err
}

// CreateWorkspace makes a workspace of folder path, or ErrWorkspacePath if there is one.
func (s *Store) CreateWorkspace(name, path string) (int64, error) {
	id, err := s.AddWorkspace(name, path)
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return 0, ErrWorkspacePath
	}
	return id, err
}

func (s *Store) RenameWorkspace(id int64, name string) error {
	r, err := s.db.Exec(`UPDATE workspaces SET name = ? WHERE id = ?`, name, id)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return ErrNoWorkspace
	}
	return nil
}

// DeleteWorkspace drops a workspace; its sessions are listed by their folders (docs/workspaces.md).
func (s *Store) DeleteWorkspace(id int64) error {
	return s.Tx(func(tx *sql.Tx) error {
		// A basic login given it is given it no more (docs/api.md "身份").
		if _, err := tx.Exec(`DELETE FROM login_guilds WHERE guild = ?`, id); err != nil {
			return err
		}
		r, err := tx.Exec(`DELETE FROM workspaces WHERE id = ?`, id)
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n == 0 {
			return ErrNoWorkspace
		}
		return nil
	})
}
