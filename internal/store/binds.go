package store

import (
	"database/sql"
	"sync"

	"github.com/kumoSleeping/iridium/internal/fault"
)

// A login of this node bound to a login of a linked node (docs/link.md "账号绑定"): both kept by
// their whole IDs, so that renaming a node (RenameApp, NodeIDs) renames them too. One row a
// login and peer node: a login binds to at most one login of each node.
const bindsSchema = `CREATE TABLE binds (
 here TEXT NOT NULL,
 peer TEXT NOT NULL,
 there TEXT NOT NULL,
 state TEXT NOT NULL,
 name_node TEXT NOT NULL DEFAULT '',
 face_node TEXT NOT NULL DEFAULT '',
 ask TEXT NOT NULL DEFAULT '',
 at INTEGER NOT NULL,
 PRIMARY KEY (here, peer)
);
CREATE UNIQUE INDEX binds_there ON binds(there);`

// Bind states.
const (
	BindSent  = "sent"  // asked there by the login here
	BindAsked = "asked" // asked here by the login there
	BindBound = "bound"
	// BindDrop: ended here, the other node to be told (as it is next reached); no pair.
	BindDrop = "drop"
)

// Bind is a row of binds. Ask: an asked one's request as it came (JSON).
type Bind struct {
	Here, Peer, There, State string
	NameNode, FaceNode       string
	Ask                      string
	At                       int64
}

// ErrBound: the login here, or the one there, is bound already to another of that node.
var ErrBound = fault.New(fault.Bound, "bound already")

type bindCache struct {
	mu   sync.Mutex
	rows []Bind
	read bool
}

func (s *Store) bindsChanged() {
	s.binds.mu.Lock()
	s.binds.read = false
	s.binds.rows = nil
	s.binds.mu.Unlock()
}

// Binds is every row, read once till one changes. Callers do not change it.
func (s *Store) Binds() ([]Bind, error) {
	s.binds.mu.Lock()
	defer s.binds.mu.Unlock()
	if s.binds.read {
		return s.binds.rows, nil
	}
	rows, err := s.db.Query(`SELECT here, peer, there, state, name_node, face_node, ask, at FROM binds ORDER BY at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Bind
	for rows.Next() {
		var b Bind
		if err := rows.Scan(&b.Here, &b.Peer, &b.There, &b.State, &b.NameNode, &b.FaceNode, &b.Ask, &b.At); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	s.binds.rows, s.binds.read = out, true
	return out, nil
}

// PutBind keeps b in place of what is there for its login here and peer, and of the login
// there. ErrBound where either login is bound to another, or b is a request while they are bound.
func (s *Store) PutBind(b Bind) error {
	defer s.bindsChanged()
	if b.At == 0 {
		b.At = now()
	}
	return s.Tx(func(tx *sql.Tx) error {
		rows, err := tx.Query(`SELECT here, there, state FROM binds WHERE (here = ? AND peer = ?) OR there = ?`, b.Here, b.Peer, b.There)
		if err != nil {
			return err
		}
		for rows.Next() {
			var here, there, state string
			if err := rows.Scan(&here, &there, &state); err != nil {
				rows.Close()
				return err
			}
			if state == BindBound && (b.State != BindBound || here != b.Here || there != b.There) {
				rows.Close()
				return ErrBound
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM binds WHERE (here = ? AND peer = ?) OR there = ?`, b.Here, b.Peer, b.There); err != nil {
			return err
		}
		_, err = tx.Exec(`INSERT INTO binds(here, peer, there, state, name_node, face_node, ask, at) VALUES(?,?,?,?,?,?,?,?)`,
			b.Here, b.Peer, b.There, b.State, b.NameNode, b.FaceNode, b.Ask, b.At)
		return err
	})
}

// DropBind forgets the row of here and there, whatever its state: whether there was one.
func (s *Store) DropBind(here, there string) (bool, error) {
	defer s.bindsChanged()
	r, err := s.db.Exec(`DELETE FROM binds WHERE here = ? AND there = ?`, here, there)
	if err != nil {
		return false, err
	}
	n, err := r.RowsAffected()
	return n > 0, err
}

// EndBind ends the row of here and there, whatever its state: kept as BindDrop till the other
// node is told (DropBind).
func (s *Store) EndBind(here, there string) error {
	defer s.bindsChanged()
	_, err := s.db.Exec(`UPDATE binds SET state = ?, ask = '' WHERE here = ? AND there = ?`, BindDrop, here, there)
	return err
}

// SetBindLooks sets whose name and face a bound pair shows: whether it is bound.
func (s *Store) SetBindLooks(here, there, nameNode, faceNode string) (bool, error) {
	defer s.bindsChanged()
	r, err := s.db.Exec(`UPDATE binds SET name_node = ?, face_node = ? WHERE here = ? AND there = ? AND state = ?`, nameNode, faceNode, here, there, BindBound)
	if err != nil {
		return false, err
	}
	n, err := r.RowsAffected()
	return n > 0, err
}
