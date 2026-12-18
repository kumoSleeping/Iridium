package server

import (
	"net/http"
	"slices"
	"testing"

	"github.com/kumoSleeping/iridium/internal/api"
	serverlink "github.com/kumoSleeping/iridium/internal/link"
	"github.com/kumoSleeping/iridium/internal/store"
)

// Each member's Harness and ShareLink (docs/access.md "成员"; kumo #733, #736): a host row uses the
// kinds of its Harness (a new row every kind); ShareLink offers them over a Link, the Master's
// always; a Link's offers already made stay.
func TestMemberHarness(t *testing.T) {
	t.Parallel()
	l := start(t)
	peer := start(t)
	l.want(200, "socket", "PUT", "/v1/internal/public", api.SetPublic{Origin: "https://ir.example.com"}, nil)
	master := l.addGuest("master")
	admin := l.addGuest("admin")
	l.want(200, "socket", "PUT", "/v1/internal/machines/host/master", api.SetMaster{Who: l.s.personID(master)}, nil)
	if err := l.s.setHostAccess(admin, store.Access{Admin: true}); err != nil {
		t.Fatal(err)
	}
	as := func(login, method, path string, body, out any) int {
		t.Helper()
		return l.asLogin(l.s.webToken, login, method, path, body, out)
	}
	type row struct {
		api.MachineGrant
		ShareLink *bool `json:"shareLink,omitempty"`
	}
	set := func(by, who string, harness []string, shareLink *bool) int {
		t.Helper()
		return as(by, http.MethodPut, grantPath("host", who), row{MachineGrant: api.MachineGrant{Admin: true, Harness: harness}, ShareLink: shareLink}, nil)
	}
	yes, no := true, false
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

	// A new row uses every kind and offers none; the kinds' rosters are gone.
	if a := hostRow(admin); !slices.Equal(a.Harness, []string{api.AllHarness}) || a.ShareLink {
		t.Fatalf("a new row: %+v", a)
	}
	if code := as(admin, "GET", "/v1/internal/machines/agent:claude/access", nil, nil); code != 422 {
		t.Fatalf("agent:claude's roster: %d, want 422", code)
	}
	if !canLink(master, api.AgentClaude) || canLink(admin, api.AgentClaude) {
		t.Fatal("canLink: the Master's alone at first")
	}

	// ShareLink: given by the Master, never by oneself; a tier written keeps it.
	if code := set(admin, l.s.personID(admin), nil, &yes); code != 403 {
		t.Fatalf("ShareLink given to oneself: %d, want 403", code)
	}
	newLink := func(by string, kinds ...api.Agent) (serverlink.View, int) {
		var v serverlink.View
		var offered []serverlink.OfferState
		for _, k := range kinds {
			offered = append(offered, serverlink.OfferState{Login: string(k), Agent: k})
		}
		code := as(by, "POST", "/v1/internal/serverlinks", serverlink.NewLink{Name: "Hub", URL: peer.base, As: "spoke", Offered: offered}, &v)
		return v, code
	}
	if _, code := newLink(admin, api.AgentClaude); code != 403 {
		t.Fatalf("an Admin offers claude without ShareLink: %d, want 403", code)
	}
	if code := set(master, l.s.personID(admin), nil, &yes); code != 200 {
		t.Fatalf("the Master gives ShareLink: %d", code)
	}
	if a := hostRow(admin); !a.ShareLink || !slices.Equal(a.Harness, []string{api.AllHarness}) {
		t.Fatalf("ShareLink given, Harness kept: %+v", a)
	}
	if err := l.s.setHostAccess(admin, store.Access{Admin: true}); err != nil {
		t.Fatal(err)
	}
	if a := hostRow(admin); !a.ShareLink {
		t.Fatalf("a tier written drops ShareLink: %+v", a)
	}
	if !canLink(admin, api.AgentClaude) {
		t.Fatal("canLink after ShareLink given")
	}
	v, code := newLink(admin, api.AgentClaude)
	if code != 200 {
		t.Fatalf("an Admin with ShareLink offers claude: %d", code)
	}

	// PATCH: what it offers already stays; a kind added needs ShareLink.
	patch := func(kinds ...api.Agent) int {
		offered := []api.ServerLinkOffer{}
		for _, k := range kinds {
			offered = append(offered, api.ServerLinkOffer{Login: string(k), Agent: k})
		}
		return as(admin, "PATCH", "/v1/internal/serverlinks/"+v.ID, api.ServerLinkPatch{Offered: &offered}, nil)
	}
	if code := set(master, l.s.personID(admin), nil, &no); code != 200 {
		t.Fatalf("ShareLink taken: %d", code)
	}
	if code := patch(api.AgentClaude); code != 200 {
		t.Fatalf("an offer made kept: %d", code)
	}
	if code := patch(api.AgentClaude, api.AgentCodex); code != 403 {
		t.Fatalf("codex added without ShareLink: %d, want 403", code)
	}
	if code := patch(); code != 200 {
		t.Fatalf("offers taken off: %d", code)
	}

	// Harness: a kind out of it is neither started nor called; the Master's has every kind.
	if code := set(master, l.s.personID(admin), []string{"nope"}, nil); code != 400 {
		t.Fatalf("an unknown kind: %d, want 400", code)
	}
	ch := l.create(200, "socket", api.NewSession{Agent: api.AgentClaude, Cwd: atHost(l.work)})
	call := func(login string) int {
		t.Helper()
		return l.satAs(login, "message.create", map[string]any{"channel_id": ch, "content": `<at name="claude"/> hi`}, nil)
	}
	if code := call(admin); code != 200 {
		t.Fatalf("called with claude: %d", code)
	}
	if code := set(master, l.s.personID(admin), []string{"codex"}, nil); code != 200 {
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
	if code := set(master, l.s.personID(admin), []string{"codex", "claude", "codex"}, nil); code != 200 {
		t.Fatalf("Harness widened: %d", code)
	}
	if a := hostRow(admin); !slices.Equal(a.Harness, []string{"codex", "claude"}) {
		t.Fatalf("Harness kept once each: %+v", a.Harness)
	}
	if code := l.satAs(admin, "channel.create", createBody(api.NewSession{Agent: api.AgentClaude, Cwd: atHost(l.work)}), nil); code != 200 {
		t.Fatalf("started in its Harness: %d", code)
	}
}
