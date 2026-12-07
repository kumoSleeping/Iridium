package store

import (
	"database/sql"
	"errors"
	"strings"
)

// groupsSchema (IF NOT EXISTS: a test instance had it as 75 once): a workspace's other folders (one folder is one workspace's at most) and the
// groups (分组), each a folder by its path as grouped ("<machine>:<path>" at another machine).
const groupsSchema = `CREATE TABLE IF NOT EXISTS workspace_folders (
		path TEXT PRIMARY KEY,
		workspace INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE
	);
	CREATE TABLE IF NOT EXISTS folder_groups (path TEXT PRIMARY KEY, name TEXT NOT NULL, created_at INTEGER NOT NULL);`

// ErrNoGroup: no group of that folder.
var ErrNoGroup = errors.New("no such group")

// ErrGroupPath: that folder is a group already.
var ErrGroupPath = errors.New("that folder is a group already")

// Group is a folder set apart in its workspace (分组): its path as grouped, its name.
type Group struct {
	Path string
	Name string
}

// WorkspaceFolders are the workspaces' other folders, by workspace.
func (s *Store) WorkspaceFolders() (map[int64][]string, error) {
	rows, err := s.db.Query(`SELECT workspace, path FROM workspace_folders ORDER BY workspace, path`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64][]string{}
	for rows.Next() {
		var id int64
		var p string
		if err := rows.Scan(&id, &p); err != nil {
			return nil, err
		}
		out[id] = append(out[id], p)
	}
	return out, rows.Err()
}

// AddWorkspaceFolder gives workspace id one more folder; ErrWorkspacePath if a workspace has it.
func (s *Store) AddWorkspaceFolder(id int64, path string) error {
	if _, err := s.Workspace(id); err != nil {
		return err
	}
	_, err := s.db.Exec(`INSERT INTO workspace_folders (path, workspace) VALUES (?, ?)`, path, id)
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return ErrWorkspacePath
	}
	return err
}

// RemoveWorkspaceFolder takes folder path off the workspace it was one more folder of.
func (s *Store) RemoveWorkspaceFolder(path string) error {
	r, err := s.db.Exec(`DELETE FROM workspace_folders WHERE path = ?`, path)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return ErrNoWorkspace
	}
	return nil
}

// Groups are the groups, by path.
func (s *Store) Groups() ([]Group, error) {
	rows, err := s.db.Query(`SELECT path, name FROM folder_groups ORDER BY path`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Group
	for rows.Next() {
		var g Group
		if err := rows.Scan(&g.Path, &g.Name); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// AddGroup sets folder path apart as a group named name; ErrGroupPath if it is one.
func (s *Store) AddGroup(path, name string) error {
	_, err := s.db.Exec(`INSERT INTO folder_groups (path, name, created_at) VALUES (?, ?, ?)`, path, name, now())
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return ErrGroupPath
	}
	return err
}

// RenameGroup names the group of path.
func (s *Store) RenameGroup(path, name string) error {
	r, err := s.db.Exec(`UPDATE folder_groups SET name = ? WHERE path = ?`, name, path)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return ErrNoGroup
	}
	return nil
}

// RemoveGroups takes the groups of paths away, their marks (colour, pin, order) with them.
func (s *Store) RemoveGroups(paths ...string) error {
	return s.Tx(func(tx *sql.Tx) error {
		for _, p := range paths {
			if err := dropFolder(tx, p); err != nil {
				return err
			}
		}
		return nil
	})
}

// dropFolder takes folder p's group and marks away.
func dropFolder(tx *sql.Tx, p string) error {
	for _, q := range []string{
		`DELETE FROM folder_groups WHERE path = ?`,
		`DELETE FROM folder_colors WHERE path = ?`,
		`DELETE FROM folder_pins WHERE path = ?`,
		`DELETE FROM folder_order WHERE path = ?`,
	} {
		if _, err := tx.Exec(q, p); err != nil {
			return err
		}
	}
	return nil
}

// WorkspaceToGroup makes workspace id a group of its folder, named as it was (a workspace set
// around it, merged in): its other folders, order and logins given it go; its marks stay.
func (s *Store) WorkspaceToGroup(id int64) error {
	return s.Tx(func(tx *sql.Tx) error {
		var name, path string
		if err := tx.QueryRow(`SELECT name, path FROM workspaces WHERE id = ?`, id).Scan(&name, &path); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNoWorkspace
			}
			return err
		}
		if _, err := tx.Exec(`INSERT OR IGNORE INTO folder_groups (path, name, created_at) VALUES (?, ?, ?)`, path, name, now()); err != nil {
			return err
		}
		for _, q := range []string{
			`UPDATE assignments SET workspace = NULL WHERE workspace = ?`,
			`DELETE FROM login_guilds WHERE guild = ?`,
			`DELETE FROM workspaces WHERE id = ?`,
		} {
			if _, err := tx.Exec(q, id); err != nil {
				return err
			}
		}
		return nil
	})
}

// KeepFolderMarks drops every folder's marks but those of keep (the workspaces' and groups'
// folders): the folders of the list before workspaces (UpgradeWorkspaces).
func (s *Store) KeepFolderMarks(keep map[string]bool) error {
	return s.Tx(func(tx *sql.Tx) error {
		var all []string
		for _, t := range []string{"folder_colors", "folder_pins", "folder_order"} {
			rows, err := tx.Query(`SELECT path FROM ` + t)
			if err != nil {
				return err
			}
			for rows.Next() {
				var p string
				if err := rows.Scan(&p); err != nil {
					rows.Close()
					return err
				}
				all = append(all, p)
			}
			rows.Close()
		}
		for _, p := range all {
			if keep[p] {
				continue
			}
			for _, t := range []string{"folder_colors", "folder_pins", "folder_order"} {
				if _, err := tx.Exec(`DELETE FROM `+t+` WHERE path = ?`, p); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// BackUp copies the database beside it, its name and suffix: before a step that cannot be undone.
func (s *Store) BackUp(suffix string) (string, error) {
	p := s.path + suffix
	return p, copyTo(s.db, p)
}
