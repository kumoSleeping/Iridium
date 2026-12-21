package server

import (
	"net/http"
	"slices"
	"testing"

	"github.com/kumoSleeping/iridium/internal/api"
	serverlink "github.com/kumoSleeping/iridium/internal/link"
	"github.com/kumoSleeping/iridium/internal/store"
)

// Each member's Harness and Link offering (kumo #975, #994, #1005): a host row uses the kinds of
// its Harness (a new row every kind); an Admin (and the Master) may offer kinds within their own
// Harness over a Link, whereas a non-admin cannot; a Link's offers already made stay.
func TestMemberHarness(t *testing.T) {
	t.Parallel()
	l := start(t)
	peer := start(t)
	l.want(200, "socket", "PUT", "/v1/internal/public", api.SetPublic{Origin: "https://ir.example.com"}, nil)
	master := l.addGuest("master")
	admin := l.addGuest("admin")
	member := l.addGuest("member")
	l.want(200, "socket", "PUT", "/v1/internal/machines/host/master", api.SetMaster{Who: l.s.personID(master)}, nil)
	if err := l.s.setHostAccess(admin, store.Access{Admin: true}); err != nil {
		t.Fatal(err)
	}
	if err := l.s.setHostAccess(member, store.Access{Bash: true, All: true, Harness: []string{api.AllHarness}}); err != nil {
		t.Fatal(err)
	}
	as := func(login, method, path string, body, out any) int {
		t.Helper()
		return l.asLogin(l.s.webToken, login, method, path, body, out)
	}
	set := func(by, who string, isAdmin bool, harness []string) int {
		t.Helper()
		return as(by, http.MethodPut, grantPath("host", who), api.MachineGrant{Admin: isAdmin, Harness: harness}, nil)
	}
	canLink := func(login string, kind api.Agent) bool {
		t.Helper()
		var list []api.AgentInfo
		if code := as(login, "GET", "/v1/internal/agents", nil, &list); code != 200 {
			t.Fatalf("agents: %d", code)
		}
		i := slices.IndexFunc(list, func(a api.AgentInfo) bool { return a.Agent == kind })
		return i >= 0 && list[i].CanLink
	}
	hostRow := func(who string) store.Access {
		t.Helper()
		m, err := l.s.st.AccessList(store.Host)
		if err != nil {
			t.Fatal(err)
		}
		return m.Users[l.s.personID(who)]
	}

	// A new row uses every kind; the kinds' rosters are gone.
	if a := hostRow(admin); !slices.Equal(a.Harness, []string{api.AllHarness}) {
		t.Fatalf("a new row: %+v", a)
	}
	if code := as(admin, "GET", "/v1/internal/machines/agent:claude/access", nil, nil); code != 422 {
		t.Fatalf("agent:claude's roster: %d, want 422", code)
	}
	// Master and Admin can offer kinds in their Harness; non-admin member cannot.
	if !canLink(master, api.AgentClaude) || !canLink(admin, api.AgentClaude) || canLink(member, api.AgentClaude) {
		t.Fatal("canLink: Master and Admin yes, non-admin member no")
	}

	// Cannot edit oneself.
	if code := set(admin, l.s.personID(admin), true, []string{"claude"}); code != 403 {
		t.Fatalf("editing oneself: %d, want 403", code)
	}
	newLink := func(by string) (serverlink.View, int) {
		var v serverlink.View
		code := as(by, "POST", "/v1/internal/serverlinks", serverlink.NewLink{Name: "Hub", URL: peer.base, As: "spoke"}, &v)
		return v, code
	}
	if _, code := newLink(member); code != 403 {
		t.Fatalf("non-admin creates Link: %d, want 403", code)
	}
	// Limit admin's Harness to claude alone -> canLink follows admin's own Harness; creating a Link needs Admin.
	if code := set(master, l.s.personID(admin), true, []string{"claude"}); code != 200 {
		t.Fatalf("set admin Harness: %d", code)
	}
	if !canLink(admin, api.AgentClaude) || canLink(admin, api.AgentCodex) {
		t.Fatal("canLink follows admin's own Harness")
	}
	if _, code := newLink(admin); code != 200 {
		t.Fatalf("an Admin creates Link: %d", code)
	}

	// Harness: a kind out of it is neither started nor called; the Master's has every kind.
	if code := set(master, l.s.personID(admin), true, []string{"nope"}); code != 400 {
		t.Fatalf("an unknown kind: %d, want 400", code)
	}
	ch := l.create(200, "socket", api.NewSession{Agent: api.AgentClaude, Cwd: atHost(l.work)})
	call := func(login string) int {
		t.Helper()
		return l.satAs(login, "message.create", map[string]any{"channel_id": ch, "content": `<at name="claude"/> hi`}, nil)
	}
	if code := set(master, l.s.personID(admin), true, []string{"codex"}); code != 200 {
		t.Fatalf("Harness set: %d", code)
	}
	if code := l.satAs(admin, "channel.create", createBody(api.NewSession{Agent: api.AgentClaude, Cwd: atHost(l.work)}), nil); code != 403 {
		t.Fatalf("started out of its Harness: %d, want 403", code)
	}
	if code := call(admin); code != 403 {
		t.Fatalf("called out of its Harness: %d, want 403", code)
	}
	if code := call(master); code != 200 {
		t.Fatalf("the Master calls it: %d", code)
	}
	if code := set(master, l.s.personID(admin), true, []string{"codex", "claude", "codex"}); code != 200 {
		t.Fatalf("Harness widened: %d", code)
	}
	if a := hostRow(admin); !slices.Equal(a.Harness, []string{"codex", "claude"}) {
		t.Fatalf("Harness kept once each: %+v", a.Harness)
	}
	if code := l.satAs(admin, "channel.create", createBody(api.NewSession{Agent: api.AgentClaude, Cwd: atHost(l.work)}), nil); code != 200 {
		t.Fatalf("started in its Harness: %d", code)
	}
}
