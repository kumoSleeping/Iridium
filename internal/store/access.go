package store

import (
	"database/sql"
	"encoding/json"
	"slices"
	"sync"

	"github.com/kumoSleeping/iridium/internal/gate"
	"github.com/kumoSleeping/iridium/internal/ident"
)

// Migration 85 runs before the gate reads logins. A database predating node
// IDs still calls this node ir_web. NodeIDs rewrites those IDs at startup.
const accessSchema = `CREATE TABLE access (
 machine TEXT NOT NULL,
 who TEXT NOT NULL,
 admin INTEGER NOT NULL DEFAULT 0,
 bash INTEGER NOT NULL DEFAULT 0,
 guilds TEXT NOT NULL DEFAULT '[]',
 PRIMARY KEY (machine, who)
);
INSERT INTO access(machine, who, admin, bash, guilds)
 SELECT 'host', l.app || '/' || l.id, NOT l.guest, NOT l.guest,
 CASE WHEN l.guest THEN (SELECT json_group_array(guild ORDER BY guild) FROM login_guilds WHERE login=l.id) ELSE '[]' END
 FROM logins l
 WHERE l.app IN ('ir_web', (SELECT value FROM meta WHERE key='server:node')) AND l.id NOT LIKE 'agent:%' AND l.id <> '*';
INSERT INTO channel_members(channel, member, triggers, joined_at)
 SELECT c.channel, l.app || '/' || l.id, 'all', l.created_at/1000000
 FROM login_channels c JOIN logins l ON l.id=c.login
 WHERE l.guest AND EXISTS (SELECT 1 FROM access WHERE machine='host' AND who=l.app || '/' || l.id)
 ON CONFLICT(channel, member) DO NOTHING;
DROP TABLE login_guilds;
DROP TABLE login_channels;
ALTER TABLE logins DROP COLUMN guest;`

const Host = "host"

type Access struct {
	Admin  bool
	Bash   bool
	Guilds []int64
}

func (a Access) Allows(guild int64) bool {
	return a.Bash || slices.Contains(a.Guilds, guild)
}

// MachineAccess is a read-only snapshot. A list of sessions can check thousands of
// rows without a database query for each row. Writers invalidate after commit.
type MachineAccess struct {
	Master string
	Users  map[string]Access
}

type accessLists struct {
	mu        sync.Mutex
	byMachine map[string]MachineAccess
}

func (s *Store) accessChanged() {
	s.access.mu.Lock()
	s.access.byMachine = nil
	s.access.mu.Unlock()
}

func (s *Store) AccessList(machine string) (MachineAccess, error) {
	s.access.mu.Lock()
	defer s.access.mu.Unlock()
	if m, ok := s.access.byMachine[machine]; ok {
		return m, nil
	}
	rows, err := s.db.Query(`SELECT who,admin,bash,guilds FROM access WHERE machine=?1
 UNION ALL SELECT value,0,0,NULL FROM meta WHERE ?1='host' AND key='master' AND value<>''
 UNION ALL SELECT ?2 || '/' || owner,0,0,NULL FROM apps WHERE id=?1 AND type='computer' AND owner<>''`, machine, s.Node())
	if err != nil {
		return MachineAccess{}, err
	}
	defer rows.Close()
	m := MachineAccess{Users: map[string]Access{}}
	for rows.Next() {
		var who string
		var a Access
		var guilds sql.NullString
		if err := rows.Scan(&who, &a.Admin, &a.Bash, &guilds); err != nil {
			return MachineAccess{}, err
		}
		if !guilds.Valid {
			m.Master = who
			continue
		}
		if err := json.Unmarshal([]byte(guilds.String), &a.Guilds); err != nil {
			return MachineAccess{}, err
		}
		m.Users[who] = a
	}
	if err := rows.Err(); err != nil {
		return MachineAccess{}, err
	}
	if s.access.byMachine == nil {
		s.access.byMachine = map[string]MachineAccess{}
	}
	s.access.byMachine[machine] = m
	return m, nil
}

func putAccess(tx *sql.Tx, machine, who string, a Access) error {
	if a.Bash || len(a.Guilds) == 0 {
		a.Guilds = []int64{}
	}
	data, err := json.Marshal(a.Guilds)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT OR REPLACE INTO access(machine,who,admin,bash,guilds) VALUES(?,?,?,?,?)`, machine, who, a.Admin, a.Bash, string(data))
	return err
}

func (s *Store) SetAccess(machine, who string, a Access) error {
	defer s.accessChanged()
	return s.Tx(func(tx *sql.Tx) error { return putAccess(tx, machine, who, a) })
}

// Replace a Computer's shares only if ownership has not changed since the request.
func (s *Store) SetComputerUsers(machine, owner string, users []string) error {
	defer s.accessChanged()
	return s.Tx(func(tx *sql.Tx) error {
		var current string
		if err := tx.QueryRow(`SELECT owner FROM apps WHERE id=? AND type='computer'`, machine).Scan(&current); err != nil {
			return err
		}
		if current == "" || owner != current {
			return gate.ErrComputerOwner
		}
		if _, err := tx.Exec(`DELETE FROM access WHERE machine=?`, machine); err != nil {
			return err
		}
		for _, id := range users {
			if id == owner {
				continue
			}
			var exists bool
			if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM logins WHERE app=? AND id=?)`, s.Node(), id).Scan(&exists); err != nil {
				return err
			}
			if !exists {
				return gate.ErrNotFound
			}
			if err := putAccess(tx, machine, ident.PersonOf(s.Node(), id), Access{Bash: true}); err != nil {
				return err
			}
		}
		return nil
	})
}

// UpgradeComputerAccess consumes only explicit shares. An interrupted
// upgrade can be retried without replacing a newer grant.
func (s *Store) UpgradeComputerAccess() error {
	defer s.accessChanged()
	return s.Tx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO access(machine,who,bash)
   SELECT a.id,l.app || '/' || l.id,1 FROM apps a
   JOIN meta m ON m.key='computerUsers:' || a.id
   JOIN json_each(m.value) u JOIN logins l ON l.app=? AND l.id=u.value
   WHERE a.type='computer' AND a.owner<>'' AND l.id<>a.owner AND l.id<>'*'
   ON CONFLICT(machine,who) DO NOTHING`, s.Node())
		if err != nil {
			return err
		}
		_, err = tx.Exec(`DELETE FROM meta WHERE key GLOB 'computerUsers:*'`)
		return err
	})
}

func removeGuild(tx *sql.Tx, id int64) error {
	_, err := tx.Exec(`UPDATE access SET guilds=(SELECT json_group_array(value) FROM json_each(guilds) WHERE value<>?1)
 WHERE EXISTS (SELECT 1 FROM json_each(guilds) WHERE value=?1)`, id)
	return err
}
