package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"

	"github.com/kumoSleeping/iridium/internal/api"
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

type Access api.MachineGrant

func (a Access) Allows(guild int64) bool {
	return a.All || slices.Contains(a.Guilds, guild)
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
	rows, err := s.db.Query(`SELECT who,admin,bash,all_groups,guilds,harness,share_link FROM access WHERE machine=?1
 UNION ALL SELECT value,0,0,0,NULL,'[]',0 FROM meta WHERE ?1='host' AND key='master' AND value<>''
 UNION ALL SELECT ?2 || '/' || owner,0,0,0,NULL,'[]',0 FROM apps WHERE id=?1 AND (type='computer' OR (type='' AND EXISTS(SELECT 1 FROM machines WHERE terminal=?1))) AND owner<>''
 UNION ALL SELECT master,0,0,0,NULL,'[]',0 FROM secrets WHERE 'secret:' || name=?1 AND master<>''`, machine, s.Node())
	if err != nil {
		return MachineAccess{}, err
	}
	defer rows.Close()
	m := MachineAccess{Users: map[string]Access{}}
	for rows.Next() {
		var who string
		var a Access
		var guilds sql.NullString
		var harness string
		if err := rows.Scan(&who, &a.Admin, &a.Bash, &a.All, &guilds, &harness, &a.ShareLink); err != nil {
			return MachineAccess{}, err
		}
		if !guilds.Valid {
			m.Master = who
			continue
		}
		if err := json.Unmarshal([]byte(guilds.String), &a.Guilds); err != nil {
			return MachineAccess{}, err
		}
		if err := json.Unmarshal([]byte(harness), &a.Harness); err != nil {
			return MachineAccess{}, err
		}
		if a.Harness == nil {
			a.Harness = []string{}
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

// ChangeAccess replaces a single grant, or removes it when a is nil.
// A Computer can change owners on a desktop reconnect. Verify the owner
// (a credential's Master) again under the same write lock as the grant.
// A Computer's or a credential's roster may have the row "<node>/*".
func (s *Store) ChangeAccess(machine, who, owner string, a *Access) error {
	defer s.accessChanged()
	return s.Tx(func(tx *sql.Tx) error {
		name, secret := strings.CutPrefix(machine, "secret:")
		switch {
		case secret:
			var current string
			if err := tx.QueryRow(`SELECT master FROM secrets WHERE name=?`, name).Scan(&current); errors.Is(err, sql.ErrNoRows) {
				return ErrNoSecret
			} else if err != nil {
				return err
			}
			if current != owner {
				return gate.ErrComputerOwner
			}
		case machine != Host && !strings.HasPrefix(machine, "link:"):
			var current string
			if err := tx.QueryRow(`SELECT owner FROM apps WHERE id=?1 AND (type='computer' OR (type='' AND EXISTS(SELECT 1 FROM machines WHERE terminal=?1)))`, machine).Scan(&current); err != nil {
				return err
			}
			if current == "" || ident.PersonOf(s.Node(), current) != owner {
				return gate.ErrComputerOwner
			}
		}
		if a == nil {
			_, err := tx.Exec(`DELETE FROM access WHERE machine=? AND who=?`, machine, who)
			return err
		}
		if !strings.HasPrefix(machine, "link:") && (machine == Host || who != ident.People(s.Node())) {
			if node, _, isScript := ident.ScriptName(who); machine == Host && isScript {
				if node != s.Node() || owner == who {
					return gate.ErrNotFound
				}
			} else {
				node, login, ok := ident.Login(who)
				app, approved := node, false
				if machine == Host && !ok {
					node, app, login, ok = ident.BotLogin(who)
					approved = true
				}
				if !ok || owner == who {
					return gate.ErrNotFound
				}
				if node != s.Node() {
					// Personal computers accept explicit remote <node>/<login> entries without requiring
					// a local account binding (#295, #300); host and credentials stay local-only.
					if machine == Host || strings.HasPrefix(machine, "secret:") || !ident.ValidNode(node) {
						return gate.ErrNotFound
					}
				} else {
					var exists bool
					if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM logins WHERE app=? AND id=? AND (NOT ? OR approved_at IS NOT NULL))`, app, login, approved).Scan(&exists); err != nil {
						return err
					}
					if !exists {
						return gate.ErrNotFound
					}
				}
			}
		}
		hostOrLink := machine == Host || strings.HasPrefix(machine, "link:")
		if a.Harness != nil && hostOrLink {
			if machine == Host {
				a.Bash = a.Admin || len(a.Harness) > 0
			} else {
				a.Bash = a.Admin
			}
		} else if hostOrLink && a.Admin {
			a.Bash = true
			if len(a.Guilds) == 0 {
				a.All = true
			}
		}
		if !hostOrLink {
			a.All = a.All || a.Admin || a.Bash
		}
		if a.All {
			a.Guilds = nil
		}
		guilds := a.Guilds
		if len(guilds) == 0 {
			guilds = []int64{}
		}
		data, err := json.Marshal(guilds)
		if err != nil {
			return err
		}
		// Harness nil: the row's own, kept with its ShareLink (a write that does not say them: a
		// tier, an invite, a pairing); a new row every kind.
		harness, shareLink := `["*"]`, a.ShareLink
		if a.Harness == nil {
			var had string
			var shared bool
			switch err := tx.QueryRow(`SELECT harness,share_link FROM access WHERE machine=? AND who=?`, machine, who).Scan(&had, &shared); {
			case err == nil:
				harness, shareLink = had, shared
			case !errors.Is(err, sql.ErrNoRows):
				return err
			}
		} else {
			b, err := json.Marshal(a.Harness)
			if err != nil {
				return err
			}
			harness = string(b)
		}
		_, err = tx.Exec(`INSERT OR REPLACE INTO access(machine,who,admin,bash,all_groups,guilds,harness,share_link) VALUES(?,?,?,?,?,?,?,?)`, machine, who, a.Admin, a.Bash, a.All, string(data), harness, shareLink)
		return err
	})
}

func (s *Store) SetHostMaster(who string) error {
	defer s.accessChanged()
	return s.Tx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM access WHERE machine='host' AND who=?`, who); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT OR REPLACE INTO meta(key,value) VALUES('master',?)`, who)
		return err
	})
}

func (s *Store) DropAccess(machine string) error {
	defer s.accessChanged()
	_, err := s.db.Exec(`DELETE FROM access WHERE machine=?`, machine)
	return err
}

// Existing unused links to a login remain device links. Keep the rights of
// invitations issued before host roles were split.
func (s *Store) UpgradeInviteAccess() error {
	_, err := s.db.Exec(`UPDATE invites SET perms=json_set(json_remove(perms,'$.guest'), '$.bash',json(CASE WHEN json_extract(perms,'$.guest')=0 THEN 'true' ELSE 'false' END))
 WHERE login='' AND json_valid(perms) AND json_type(perms,'$.guest') IN ('true','false')`)
	return err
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
