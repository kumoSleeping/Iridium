package access

import (
	"errors"
	"fmt"
	"slices"
	"testing"
)

func TestHigher(t *testing.T) {
	user := Grant{All: true}
	admin := Grant{Admin: true, All: true}
	if g := Higher(user, admin); !g.Admin || !g.All || g.Bash {
		t.Fatalf("user, admin: %+v", g)
	}
	if g := Higher(Grant{Guilds: []int64{3, 1}}, Grant{Guilds: []int64{2, 3}}); g.All || !slices.Equal(g.Guilds, []int64{1, 2, 3}) {
		t.Fatalf("groups: %+v", g)
	}
	if g := Higher(Grant{Guilds: []int64{1}}, user); !g.All || g.Guilds != nil {
		t.Fatalf("groups, user: %+v", g)
	}
	if g := Higher(Grant{}, Grant{}); Tier(false, g) != "" {
		t.Fatalf("none: %+v", g)
	}
}

// A Link's grant never lifts the host to admin or bash, and drops groups declined by the peer.
func TestToHost(t *testing.T) {
	adminBash := Grant{Admin: true, Bash: true, All: true}
	if g := ToHost(adminBash, nil); g.Admin || g.Bash || !g.All {
		t.Fatalf("admin[bash]: %+v", g)
	}
	if g := ToHost(Grant{All: true}, []int64{4}); g.Admin || g.Bash || !g.All {
		t.Fatalf("user: %+v", g)
	}
	if g := ToHost(Grant{Guilds: []int64{4, 9}}, []int64{9}); !slices.Equal(g.Guilds, []int64{4}) {
		t.Fatalf("one group declined: %+v", g)
	}
	if g := ToHost(Grant{}, nil); Tier(false, g) != "" {
		t.Fatalf("none: %+v", g)
	}
}

func TestFromHost(t *testing.T) {
	if g := FromHost(true, Grant{}); Tier(false, g) != "admin" || !g.Bash || g.All || len(g.Guilds) != 0 || len(g.Harness) != 0 {
		t.Fatalf("master: %+v", g)
	}
	if g := FromHost(false, Grant{Admin: true, Bash: true, All: true, Guilds: []int64{1, 2}, Harness: []string{"*"}}); Tier(false, g) != "admin" || !g.Bash || g.All || len(g.Guilds) != 0 || len(g.Harness) != 0 {
		t.Fatalf("admin: %+v", g)
	}
	if g := FromHost(false, Grant{All: true, Guilds: []int64{1}, Harness: []string{"claude"}}); Tier(false, g) != "" || g.All || len(g.Guilds) != 0 || len(g.Harness) != 0 {
		t.Fatalf("user-only host grant must not leak groups or harness: %+v", g)
	}
	// The example of docs/link.md "账号绑定": the Master at one node, User by the other's Link.
	if g := Higher(Grant{All: true}, FromHost(true, Grant{})); Tier(false, g) != "admin" || !g.All {
		t.Fatalf("master and user: %+v", g)
	}
}

// A refusal reads: what was refused, the right it needs and the rule, whom the caller acts as,
// who can grant it (kumo, 2026-12-15).
func TestDeniedText(t *testing.T) {
	join := &Denied{What: "adding an existing session to a channel", Need: NeedBash, Rule: "without it, a new agent of this Iridium is added"}
	for _, tc := range []struct {
		d    *Denied
		want string
	}{
		{join, "Adding an existing session to a channel is refused: without it, a new agent of this Iridium is added."},
		{join.For("Admin[Bash] on otae's Link for Kumo-2", "kumo of Kumo-2 through its Link, with User", "an Admin[Bash] of otae can give kumo Admin[Bash] in Settings › Link › Kumo-2"),
			"Adding an existing session to a channel is refused: it needs Admin[Bash] on otae's Link for Kumo-2; without it, a new agent of this Iridium is added. " +
				"You act here as kumo of Kumo-2 through its Link, with User; an Admin[Bash] of otae can give kumo Admin[Bash] in Settings › Link › Kumo-2."},
		{(&Denied{Need: NeedBash}).Doing("PUT internal/update").For("Admin[Bash] on otae", "natsu, with Admin", "the Master or an Admin[Bash] of otae can give natsu Admin[Bash] in Settings › 成员"),
			"PUT internal/update is refused: it needs Admin[Bash] on otae. You act here as natsu, with Admin; the Master or an Admin[Bash] of otae can give natsu Admin[Bash] in Settings › 成员."},
		{(&Denied{What: "going on to a third Iridium", Rule: "another Iridium's call goes no further than this one"}).For("", "app Kumo-2", ""),
			"Going on to a third Iridium is refused: another Iridium's call goes no further than this one. You act here as app Kumo-2."},
		{&Denied{Need: NeedLogin, Grant: "log in first"}, "This is refused. Log in first."},
		{Told("Managing this is refused: it needs Admin on otae."), "Managing this is refused: it needs Admin on otae."},
	} {
		if got := tc.d.Error(); got != tc.want {
			t.Errorf("got  %q\nwant %q", got, tc.want)
		}
	}
}

// A refusal told for a caller is still the one it was told from (errors.Is), wrapped or not.
func TestDeniedIs(t *testing.T) {
	told := ErrManage.Doing("PUT internal/roles").For("Admin on otae", "natsu, with User", "")
	if !errors.Is(told, ErrManage) || !errors.Is(fmt.Errorf("roles: %w", told), ErrManage) || !IsDenied(told) {
		t.Fatal("a told refusal is not ErrManage")
	}
	other := &Denied{What: "x"}
	if errors.Is(told, other) || errors.Is(other, ErrManage) {
		t.Fatal("refusals told apart are one")
	}
	if !told.Told() || ErrManage.Told() || !Told("x").Told() {
		t.Fatal("Told")
	}
}
