package store

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/kumoSleeping/iridium/internal/gate"
)

// Migration 106 (docs/access.md "成员"): a host row's Harness is the kinds whose roster had it,
// or the node's everyone row ("*" when every roster did); Link on a kind is ShareLink; the kinds'
// rosters go.
func TestMigrateMemberRows(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "iridium.db")
	db := openAt(t, path, 105)
	for _, q := range []string{
		`INSERT OR REPLACE INTO meta(key, value) VALUES ('server:node', 'nodeaaaaaaaaaaaa'), ('seeded:agent:claude', '1')`,
		`INSERT INTO access(machine, who, admin, bash, all_groups, guilds) VALUES
		 ('host', 'nodeaaaaaaaaaaaa/everyone0000000', 0, 0, 0, '[3]'),
		 ('host', 'nodeaaaaaaaaaaaa/picked000000000', 0, 0, 1, '[]'),
		 ('host', 'nodeaaaaaaaaaaaa/linker000000000', 1, 1, 1, '[]'),
		 ('link:l1', 'peeraaaaaaaaaaaa/*', 0, 0, 1, '[]'),
		 ('agent:claude', 'nodeaaaaaaaaaaaa/*', 0, 1, 1, '[]'),
		 ('agent:codex', 'nodeaaaaaaaaaaaa/*', 0, 1, 1, '[]'),
		 ('agent:pi', 'nodeaaaaaaaaaaaa/picked000000000', 0, 1, 1, '[]'),
		 ('agent:pi', 'nodeaaaaaaaaaaaa/linker000000000', 1, 1, 1, '[]')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(q, err)
		}
	}
	db.Close()
	st, err := Open(path)
	must(t, err)
	t.Cleanup(func() { st.Close() })
	host, err := st.AccessList(Host)
	must(t, err)
	for who, want := range map[string][]string{
		"nodeaaaaaaaaaaaa/everyone0000000": {"claude", "codex"},
		"nodeaaaaaaaaaaaa/picked000000000": {"*"},
		"nodeaaaaaaaaaaaa/linker000000000": {"*"},
	} {
		got := slices.Clone(host.Users[who].Harness)
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("%s: harness %v, want %v", who, got, want)
		}
	}
	if !host.Users["nodeaaaaaaaaaaaa/linker000000000"].ShareLink || host.Users["nodeaaaaaaaaaaaa/picked000000000"].ShareLink {
		t.Errorf("share_link: %+v", host.Users)
	}
	link, err := st.AccessList("link:l1")
	must(t, err)
	if a := link.Users["peeraaaaaaaaaaaa/*"]; !slices.Equal(a.Harness, []string{"*"}) || !a.All {
		t.Errorf("a Link row: %+v", a)
	}
	if n, err := strs(st.db, `SELECT machine FROM access WHERE machine GLOB 'agent:*' UNION ALL SELECT key FROM meta WHERE key GLOB 'seeded:agent:*'`); err != nil || len(n) > 0 {
		t.Errorf("the kinds' rosters left: %v %v", n, err)
	}
}

// Bash alone keeps its groups; 管理成员 has Bash and every group (kumo #810).
func TestChangeAccessBashAlone(t *testing.T) {
	t.Parallel()
	st, _ := open(t)
	g, err := gate.New(gate.Config{Self: st.Node(), Store: st.Gate()})
	must(t, err)
	defer g.Close()
	info, err := g.CreateWebLogin("friend")
	must(t, err)
	who := st.Node() + "/" + info.ID
	must(t, st.ChangeAccess(Host, who, "", &Access{Bash: true, Guilds: []int64{7}, Harness: []string{"codex"}}))
	m, err := st.AccessList(Host)
	must(t, err)
	if a := m.Users[who]; !a.Bash || a.Admin || a.All || !slices.Equal(a.Guilds, []int64{7}) || !slices.Equal(a.Harness, []string{"codex"}) {
		t.Fatalf("Bash alone: %+v", a)
	}
	must(t, st.ChangeAccess(Host, who, "", &Access{Admin: true}))
	m, err = st.AccessList(Host)
	must(t, err)
	if a := m.Users[who]; !a.Bash || !a.Admin || !a.All || len(a.Guilds) > 0 || !slices.Equal(a.Harness, []string{"codex"}) {
		t.Fatalf("管理成员, Harness kept: %+v", a)
	}
}
