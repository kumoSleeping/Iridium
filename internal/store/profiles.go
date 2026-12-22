package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/kumoSleeping/iridium/internal/fault"
)

// Profiles and roles (docs/channels.md "资料", "角色").

// ChannelProfileKey is the profile key of a channel, or of a session's agent: "c:<id>", by the
// channel's id or the session's.
func ChannelProfileKey(id string) string { return "c:" + id }

// PersonProfileKey is the profile key of a person or an app, by its member ("<app>/<login>", "<app>").
func PersonProfileKey(member string) string { return "u:" + member }

// RoleProfileKey is the profile key of role id.
func RoleProfileKey(id string) string { return "r:" + id }

// BackgroundKey is where the background image of the profile under key was kept (avatars): no
// card has a background now (kumo, 2026-11-25); what was kept is taken away with its profile.
func BackgroundKey(key string) string { return "b:" + key }

// Profile is what is kept of a profile beside its name and its face's image: Persona, an agent's
// own words on how it works, for its system prompt alone; Avatar: an emoji or a colour
// ("#2f4f6f") in place of an image, "" for the image, or none. The table's background column is
// no longer read or written.
type Profile struct {
	Role    string
	Persona string
	Avatar  string
}

// Profile is the profile kept under key; zero if none.
func (s *Store) Profile(key string) Profile {
	var p Profile
	_ = s.db.QueryRow(`SELECT role_name, persona, avatar FROM profiles WHERE key = ?`, key).Scan(&p.Role, &p.Persona, &p.Avatar)
	return p
}

// Profiles are the profiles whose keys begin with prefix, by key.
func (s *Store) Profiles(prefix string) (map[string]Profile, error) {
	rows, err := s.db.Query(`SELECT key, role_name, persona, avatar FROM profiles WHERE substr(key, 1, ?) = ?`, len(prefix), prefix)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]Profile{}
	for rows.Next() {
		var k string
		var p Profile
		if err := rows.Scan(&k, &p.Role, &p.Persona, &p.Avatar); err != nil {
			return nil, err
		}
		out[k] = p
	}
	return out, rows.Err()
}

// SetProfile keeps p under key, in place of what was there; a zero p takes the row away.
func (s *Store) SetProfile(key string, p Profile) error {
	defer s.facesChanged()
	if p == (Profile{}) {
		_, err := s.db.Exec(`DELETE FROM profiles WHERE key = ?`, key)
		return err
	}
	_, err := s.db.Exec(`INSERT INTO profiles (key, role_name, persona, avatar, at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (key) DO UPDATE SET role_name = excluded.role_name, persona = excluded.persona, avatar = excluded.avatar, at = excluded.at`,
		key, p.Role, p.Persona, p.Avatar, now())
	return err
}

// CopyRole copies the template's name, persona and avatar, even when it has no persona.
func (s *Store) CopyRole(r Role, to string) error {
	from := RoleProfileKey(r.ID)
	defer s.facesChanged()
	return s.Tx(func(tx *sql.Tx) error {
		for _, q := range []struct {
			q    string
			args []any
		}{
			{`DELETE FROM profiles WHERE key = ?`, []any{to}},
			{`INSERT INTO profiles (key, role_name, persona, avatar, at)
            SELECT ?, ?, coalesce(persona,''), coalesce(avatar,''), ? FROM (SELECT 1) LEFT JOIN profiles ON key = ?`, []any{to, r.Name, now(), from}},
			{`DELETE FROM avatars WHERE key IN (?, ?)`, []any{to, BackgroundKey(to)}},
			{`INSERT INTO avatars (key, image, version, at) SELECT ?, image, version, ? FROM avatars WHERE key = ?`, []any{to, now(), from}},
		} {
			if _, err := tx.Exec(q.q, q.args...); err != nil {
				return err
			}
		}
		return nil
	})
}

// CopyDecor overlays a decor card's face (image or glyph) onto profile key to without touching its
// role_name (职位) or persona. If the decor card has no face of its own, to's face is left alone.
func (s *Store) CopyDecor(d Role, to string) error {
	from := RoleProfileKey(d.ID)
	img, v, hasImg, err := s.Avatar(from)
	if err != nil {
		return err
	}
	glyph := s.Profile(from).Avatar
	if !hasImg && glyph == "" {
		return nil
	}
	defer s.facesChanged()
	return s.Tx(func(tx *sql.Tx) error {
		ts := now()
		if hasImg {
			if _, err := tx.Exec(`DELETE FROM avatars WHERE key IN (?, ?)`, to, BackgroundKey(to)); err != nil {
				return err
			}
			if _, err := tx.Exec(`INSERT INTO avatars (key, image, version, at) VALUES (?, ?, ?, ?)`, to, img, v, ts); err != nil {
				return err
			}
			_, err := tx.Exec(`UPDATE profiles SET avatar = '', at = ? WHERE key = ?`, ts, to)
			return err
		}
		if _, err := tx.Exec(`DELETE FROM avatars WHERE key IN (?, ?)`, to, BackgroundKey(to)); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO profiles (key, role_name, persona, avatar, at) VALUES (?, '', '', ?, ?)
			ON CONFLICT (key) DO UPDATE SET avatar = excluded.avatar, at = excluded.at`, to, glyph, ts)
		return err
	})
}

// DropProfile takes away what is kept under key: the profile, the face, a background once kept.
func (s *Store) DropProfile(key string) error {
	defer s.facesChanged()
	return s.Tx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM profiles WHERE key = ?`, key); err != nil {
			return err
		}
		_, err := tx.Exec(`DELETE FROM avatars WHERE key IN (?, ?)`, key, BackgroundKey(key))
		return err
	})
}

// AvatarVersions are the versions of the images whose keys begin with prefix, by key.
func (s *Store) AvatarVersions(prefix string) (map[string]string, error) {
	rows, err := s.db.Query(`SELECT key, version FROM avatars WHERE substr(key, 1, ?) = ?`, len(prefix), prefix)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

// ---- the sessions before a cleared one ----

// Now is the session session goes on as now: the one it was cleared into, and on through each
// cleared after (MoveAgent); session itself if it never was.
func (s *Store) Now(session string) string {
	seen := map[string]bool{session: true}
	for range 64 {
		var next string
		if s.db.QueryRow(`SELECT session FROM session_before WHERE before = ? ORDER BY at DESC LIMIT 1`, session).Scan(&next) != nil || seen[next] {
			break
		}
		seen[next] = true
		session = next
	}
	return session
}

// Before are the sessions session went on from, the latest first: the one it was cleared from,
// the one that was, at most limit of them.
func (s *Store) Before(session string, limit int) []Cleared {
	var out []Cleared
	seen := map[string]bool{session: true}
	for len(out) < limit {
		var c Cleared
		if s.db.QueryRow(`SELECT before, at FROM session_before WHERE session = ?`, session).Scan(&c.Session, &c.At) != nil || seen[c.Session] {
			break
		}
		seen[c.Session] = true
		out = append(out, c)
		session = c.Session
	}
	return out
}

// Cleared is a session another went on from, and when (ms).
type Cleared struct {
	Session string
	At      int64
}

// ---- who was named ----

// ChannelAt is the first message of Channel that names Reader (a login, "<app>/<login>") and
// that it has not read. Everyone: it names all the members, not the reader alone.
type ChannelAt struct {
	Channel  string
	Reader   string
	Seq      int64
	Everyone bool
}

// AddChannelAt notes that message seq of channel names reader, unless an earlier one that it
// has not read is noted already, or it has read that far (an agent's words are noted a moment
// after they are in the channel, and may have been read by then); one that named everyone gives
// way to one that names the reader.
func (s *Store) AddChannelAt(channel, reader string, seq int64, everyone bool) error {
	_, err := s.db.Exec(`INSERT INTO channel_ats (channel, reader, seq, everyone)
		SELECT ?, ?, ?, ? WHERE NOT EXISTS (SELECT 1 FROM channel_reads WHERE channel = ? AND reader = ? AND seq >= ?)
		ON CONFLICT (channel, reader) DO UPDATE SET everyone = 0 WHERE channel_ats.everyone = 1 AND excluded.everyone = 0`,
		channel, reader, seq, everyone, channel, reader, seq)
	return err
}

// ClearChannelAts forgets what named reader in channel up to message seq: it has read them.
// It reports whether there was something.
func (s *Store) ClearChannelAts(channel, reader string, seq int64) (bool, error) {
	res, err := s.db.Exec(`DELETE FROM channel_ats WHERE channel = ? AND reader = ? AND seq <= ?`, channel, reader, seq)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

type Mention struct {
	Channel, Name, Text string
	Seq                 int64
}

// UnreadMentions returns the sender and words of each marked unread mention for reader.
func (s *Store) UnreadMentions(reader string) ([]Mention, error) {
	rows, err := s.db.Query(`SELECT a.channel, a.seq, m.name, m.text
		FROM channel_ats a JOIN channel_messages m ON m.channel = a.channel AND m.seq = a.seq
		WHERE a.reader = ? AND m.gone = 0 ORDER BY a.channel, a.seq`, reader)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Mention
	for rows.Next() {
		var m Mention
		if err := rows.Scan(&m.Channel, &m.Seq, &m.Name, &m.Text); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// ChannelAts are what names reader and it has not read, in every channel.
func (s *Store) ChannelAts(reader string) ([]ChannelAt, error) {
	rows, err := s.db.Query(`SELECT channel, reader, seq, everyone FROM channel_ats WHERE reader = ?`, reader)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ChannelAt
	for rows.Next() {
		var a ChannelAt
		if err := rows.Scan(&a.Channel, &a.Reader, &a.Seq, &a.Everyone); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// ---- what an agent was told of the profiles ----

// ProfileTold is what session's agent was last told of the profiles in channel (JSON); "" if
// nothing yet.
func (s *Store) ProfileTold(session, channel string) string {
	var v string
	_ = s.db.QueryRow(`SELECT told FROM profile_told WHERE session = ? AND channel = ?`, session, channel).Scan(&v)
	return v
}

// SetProfileTold keeps told as what session's agent was last told of the profiles in channel.
func (s *Store) SetProfileTold(session, channel, told string) error {
	_, err := s.db.Exec(`INSERT INTO profile_told (session, channel, told) VALUES (?, ?, ?)
		ON CONFLICT (session, channel) DO UPDATE SET told = excluded.told`, session, channel, told)
	return err
}

// ---- roles ----

// RoleKindDecor marks a decoration card (appearance only: agentName, color, avatar, folder).
// An empty Kind is a role card.
const RoleKindDecor = "decor"

// Role is a card kept to start sessions from: Kind "" is a role card (behaviour + optional runtime
// preset + optional default appearance), Kind "decor" is a decoration card (appearance only:
// agentName, color, avatar, folder). Name is a role card's label (职位; cards may share one); its
// persona and face are the profile under RoleProfileKey(ID). AgentName: the name its agents go by,
// reserved for them (no draw gives it; one card alone keeps it). Agent "" on a role card is a
// generic role card (no agent/model/effort/preset/attach). Color: its card's tag. Folder: where it
// is kept on the roles page, "" none, else "a" or "a/b" (two levels at most).
type Role struct {
	ID        string
	Kind      string
	Name      string
	AgentName string
	Agent     string
	Model     string
	Effort    string
	Preset    string
	Attach    string
	Color     string
	Folder    string
	Sort      float64
	Created   int64
}

// ErrAgentName: another role card keeps the agentName.
var ErrAgentName = fault.New(fault.AgentNameTaken, "another role card keeps that agentName")

// PutRole writes r, in place of the one with its id; ErrAgentName if another keeps its agentName.
func (s *Store) PutRole(r Role) error {
	if r.Created == 0 {
		r.Created = now()
	}
	_, err := s.db.Exec(`INSERT INTO roles (id, kind, name, agent_name, agent, model, effort, preset, attach, color, folder, sort, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET kind = excluded.kind, name = excluded.name, agent_name = excluded.agent_name, agent = excluded.agent, model = excluded.model,
			effort = excluded.effort, preset = excluded.preset, attach = excluded.attach, color = excluded.color, folder = excluded.folder, sort = excluded.sort`,
		r.ID, r.Kind, r.Name, r.AgentName, r.Agent, r.Model, r.Effort, r.Preset, r.Attach, r.Color, r.Folder, r.Sort, r.Created)
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return fmt.Errorf("%q: %w", r.AgentName, ErrAgentName)
	}
	return err
}

// Role is the role with exact id; ok false if none.
func (s *Store) Role(id string) (Role, bool, error) {
	if id == "" {
		return Role{}, false, nil
	}
	var r Role
	err := s.db.QueryRow(`SELECT id, kind, name, agent_name, agent, model, effort, preset, attach, color, folder, sort, created_at FROM roles WHERE id = ?`, id).
		Scan(&r.ID, &r.Kind, &r.Name, &r.AgentName, &r.Agent, &r.Model, &r.Effort, &r.Preset, &r.Attach, &r.Color, &r.Folder, &r.Sort, &r.Created)
	if errors.Is(err, sql.ErrNoRows) {
		return Role{}, false, nil
	}
	if err != nil {
		return Role{}, false, err
	}
	return r, true, nil
}

// Roles are the roles, in their order.
func (s *Store) Roles() ([]Role, error) {
	rows, err := s.db.Query(`SELECT id, kind, name, agent_name, agent, model, effort, preset, attach, color, folder, sort, created_at FROM roles ORDER BY sort, created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Role
	for rows.Next() {
		var r Role
		if err := rows.Scan(&r.ID, &r.Kind, &r.Name, &r.AgentName, &r.Agent, &r.Model, &r.Effort, &r.Preset, &r.Attach, &r.Color, &r.Folder, &r.Sort, &r.Created); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// RoleUsed notes that login (a member: channel.PersonMember, AppMember) started a session as role
// id now.
func (s *Store) RoleUsed(login, id string) error {
	_, err := s.db.Exec(`INSERT INTO role_uses (login, role, at) VALUES (?, ?, ?)
		ON CONFLICT (login, role) DO UPDATE SET at = excluded.at`, login, id, now())
	return err
}

// RoleUses is when login last started a session as each role (ms), by the role's id.
func (s *Store) RoleUses(login string) (map[string]int64, error) {
	rows, err := s.db.Query(`SELECT role, at FROM role_uses WHERE login = ?`, login)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var id string
		var at int64
		if err := rows.Scan(&id, &at); err != nil {
			return nil, err
		}
		out[id] = at
	}
	return out, rows.Err()
}

// DeleteRole takes role id away, with its profile (the sessions started from it
// keep their copies).
func (s *Store) DeleteRole(id string) error {
	if err := s.DropProfile(RoleProfileKey(id)); err != nil {
		return err
	}
	return s.Tx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM roles WHERE id = ?`, id); err != nil {
			return err
		}
		_, err := tx.Exec(`DELETE FROM role_uses WHERE role = ?`, id)
		return err
	})
}
