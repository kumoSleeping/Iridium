package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"

	"github.com/kumoSleeping/iridium/internal/ident"
)

// DropArchive checks every alias under the same transaction as staging the
// files. A concurrent restore, subscription or peer hold vetoes the deletion.
func (s *Store) DropArchive(agent string, ids map[string]int64, heldPrefix string, keepNative bool, stage func() error) error {
	if len(ids) == 0 {
		return errors.New("missing archive")
	}
	return s.Tx(func(tx *sql.Tx) error {
		for id, at := range ids {
			var marked int
			err := tx.QueryRow(`SELECT count(*) FROM shown WHERE agent=? AND session=? AND shown=0 AND at=? AND quiet_until<=?`, agent, id, at, now()).Scan(&marked)
			if err != nil {
				return err
			}
			if marked != 1 {
				return errors.New("archive changed")
			}
			var used bool
			err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM channel_members WHERE member=?) OR EXISTS(SELECT 1 FROM meta WHERE key GLOB ? AND value!='') OR EXISTS(SELECT 1 FROM shown WHERE session=? AND shown=1)`, ident.AgentOf(s.Node(), id), heldPrefix+id+"/*", id).Scan(&used)
			if err != nil {
				return err
			}
			if used {
				return errors.New("session in use")
			}
			if !keepNative {
				if _, err := tx.Exec("DELETE FROM shown WHERE agent=? AND session=? AND shown=0", agent, id); err != nil {
					return err
				}
			}
		}
		return stage()
	})
}

// Vacuum runs outside a transaction; SQLite may require twice the file size
// in free space for the new database and rollback journal.
func (s *Store) Vacuum(ctx context.Context) error {
	st, err := os.Stat(s.path)
	if err != nil {
		return err
	}
	free, err := freeSpace(s.path)
	if err != nil {
		return err
	}
	if free < uint64(st.Size())*2+(64<<20) {
		return fmt.Errorf("insufficient disk space: %d bytes free", free)
	}
	_, err = s.db.ExecContext(ctx, "VACUUM")
	return err
}
