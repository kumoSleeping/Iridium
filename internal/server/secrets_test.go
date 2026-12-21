package server

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/ident"
	"github.com/kumoSleeping/iridium/internal/session"
	"github.com/kumoSleeping/iridium/internal/store"
)

func ptr[T any](v T) *T { return &v }

// An agent's ir lists the secrets' names, never a value, in a turn of one on its roster
// (docs/api.md "凭据"), as it does in the host's; in a turn of one not on it, none.
func TestAgentListsSecretNames(t *testing.T) {
	t.Parallel()
	l := start(t)
	const val = "listed-fixture-value"
	l.want(200, "web", "PUT", "/v1/internal/secrets/LISTED", api.SetSecret{Value: val}, nil)
	ch := l.create(200, "web", api.NewSession{Agent: api.AgentClaude, Cwd: atHost(l.work), Text: "first"})
	l.waitReply("web", ch, "ok: first")
	var ms api.ChannelMembers
	l.want(200, "web", "GET", "/v1/internal/channels/"+ch+"/members", nil, &ms)
	i := slices.IndexFunc(ms.Members, func(m api.ChannelMember) bool { return m.Session != "" })
	if i < 0 {
		t.Fatalf("members: %+v", ms.Members)
	}
	ag, nick := ms.Members[i].Session, ms.Members[i].Shown
	kumo, guest := l.addPanel("kumo"), l.addGuest("visitor")
	l.nameLogin(ch, guest)
	// Its Master's alone till shared: with kumo.
	l.want(200, "web", "PUT", grantPath("secret:LISTED", l.s.personID(kumo)), api.MachineGrant{}, nil)
	// A message submitted to the agent is not necessarily a turn yet.
	started := make(chan struct{}, 1)
	l.s.ss.Watch(func(n session.Notice) {
		if n.Session == ag && n.Kind == session.NoticeTurnStart {
			select {
			case started <- struct{}{}:
			default:
			}
		}
	})
	// login's turn (HOLD: it goes on till the next word), the agent's ir listing in it, the turn ended.
	inTurn := func(login, method, path string, body any) (int, string) {
		t.Helper()
		say := func(text string) {
			if code := l.satAs(login, "message.create", map[string]any{"channel_id": ch, "content": "@" + nick + " " + text}, nil); code != 200 {
				t.Fatalf("%s says %s: %d", login, text, code)
			}
		}
		say("HOLD")
		select {
		case <-started:
		case <-time.After(10 * time.Second):
			t.Fatal("agent did not start a turn")
		}
		if o, ok := l.s.actsAs(ag); !ok || o.ID() != l.s.personID(login) {
			t.Fatal("agent did not assume the initiating login")
		}
		var raw string
		code := l.do("agent-in:"+ag, method, path, body, &raw)
		say("done")
		l.idle(ag)
		return code, raw
	}
	listIn := func(login string) (int, string) { return inTurn(login, "GET", "/v1/internal/secrets", nil) }
	if code, raw := listIn(kumo); code != 200 || !strings.Contains(raw, "LISTED") || strings.Contains(raw, val) {
		t.Fatalf("in a non-guest's turn: %d %s", code, raw)
	}
	if code, raw := listIn(guest); code != 200 || strings.Contains(raw, "LISTED") {
		t.Fatalf("in a guest's turn: %d %s", code, raw)
	}
	// A guest's own credential: in its own turn, at once (no confirmation; its roster decides).
	if err := l.s.st.PutSecret(store.Secret{Name: "OWN", Scope: string(api.ScopeAll), Master: l.s.personID(guest)}, "own-fixture-value"); err != nil {
		t.Fatal(err)
	}
	if code, raw := inTurn(guest, "POST", "/v1/internal/secrets/use", api.UseSecrets{Names: []string{"OWN"}, Command: "fixture"}); code != 200 || !strings.Contains(raw, "own-fixture-value") {
		t.Fatalf("a guest's own, in its turn: %d %s", code, raw)
	}
}

// The credentials: stored from the page, a person's ir, an agent's ir through a panel; used by ir
// run alone, as their scopes and confirmations say; masked in what carries transcripts.
func TestSecrets(t *testing.T) {
	t.Parallel()
	l := start(t)
	const val = "ghp_s3cretvalue42"

	// The page (本机 here) stores one; listing never gives the value.
	var info api.SecretInfo
	l.want(200, "web", "PUT", "/v1/internal/secrets/GITHUB_TOKEN", api.SetSecret{Value: val, Note: ptr("push to kumo/foo")}, &info)
	if info.Name != "GITHUB_TOKEN" || info.Scope != api.ScopeAll || info.Note != "push to kumo/foo" {
		t.Fatalf("stored: %+v", info)
	}
	l.want(400, "web", "PUT", "/v1/internal/secrets/lower", api.SetSecret{Value: "x"}, nil)
	l.want(400, "web", "PUT", "/v1/internal/secrets/NEW_ONE", api.SetSecret{}, nil) // no value
	var raw string
	raw = l.wantRaw(200, "agent", "GET", "/v1/internal/secrets", nil)
	if strings.Contains(raw, val) || !strings.Contains(raw, "GITHUB_TOKEN") {
		t.Fatalf("list: %s", raw)
	}

	// Credentials are the host's and this node's logins not guests' to list and set, the host's to
	// delete (decision 14; TestAccessTableFolders): an app does none of it.
	var tok api.Token
	tok = l.newApp("bot")
	l.setBotOwner(tok.App.ID)
	bot := tok.Token
	l.want(403, bot, "PUT", "/v1/internal/secrets/BOT_KEY", api.SetSecret{Value: "abcdefgh"}, nil)
	l.want(403, bot, "GET", "/v1/internal/secrets", nil, nil)
	l.want(403, bot, "DELETE", "/v1/internal/secrets/GITHUB_TOKEN", nil, nil)
	l.want(200, "web", "PUT", "/v1/internal/secrets/BOT_KEY", api.SetSecret{Value: "abcdefgh"}, nil)
	l.want(200, "web", "DELETE", "/v1/internal/secrets/BOT_KEY", nil, nil)

	// An agent's ir: a confirmation, whose panel types the value; the agent learns only the outcome.
	var p api.Pending
	l.want(202, "agent", "PUT", "/v1/internal/secrets/NAS_PASSWORD", api.SetSecret{Note: ptr("mount the NAS"), Value: "ignored"}, &p)
	if p.Need.Kind != api.NeedSecretSet || p.Need.Name != "NAS_PASSWORD" || p.Need.Note != "mount the NAS" || p.Need.Session != "caller-session" || p.Need.Replace {
		t.Fatalf("pending: %+v", p.Need)
	}
	l.want(422, "web", "POST", "/v1/internal/needs/"+p.Need.ID, api.NeedAnswer{Allow: true}, nil) // no value typed
	var rep string
	rep = l.wantRaw(200, "web", "POST", "/v1/internal/needs/"+p.Need.ID, api.NeedAnswer{Allow: true, Value: "nas-pass-123"})
	if strings.Contains(rep, "nas-pass-123") || !strings.Contains(rep, `"allowed"`) {
		t.Fatalf("answer: %s", rep)
	}
	rep = l.wantRaw(200, "agent", "GET", "/v1/internal/needs/"+p.Need.ID, nil)
	if strings.Contains(rep, "nas-pass-123") || !strings.Contains(rep, `"allowed"`) {
		t.Fatalf("state: %s", rep)
	}

	// Values over the socket only.
	use := api.UseSecrets{Names: []string{"GITHUB_TOKEN", "NAS_PASSWORD"}, Command: "git push {{GITHUB_TOKEN}}"}
	l.want(403, "web", "POST", "/v1/internal/secrets/use", use, nil)
	var vals api.SecretValues
	l.want(200, "socket", "POST", "/v1/internal/secrets/use", use, &vals)
	if vals.Values["GITHUB_TOKEN"] != val || vals.Values["NAS_PASSWORD"] != "nas-pass-123" {
		t.Fatalf("values: %+v", vals)
	}
	// An agent in a session 本机 opened: at once.
	l.want(200, "agent", "POST", "/v1/internal/secrets/use", use, &vals)
	var list api.Secrets
	l.want(200, "web", "GET", "/v1/internal/secrets", nil, &list)
	if len(list.Uses) != 4 || list.Uses[0].Command != "git push {{GITHUB_TOKEN}}" || list.Secrets[0].Uses != 2 || list.Secrets[0].LastUse == nil {
		t.Fatalf("uses: %+v", list)
	}

	// A turn an app started, in a channel that names it: as a guest's turn (kumo, 2026-12-04:
	// every app limited): each use asks, "this session" does not hold.
	its := l.create(200, "web", api.NewSession{Agent: api.AgentClaude, Cwd: atHost(l.work), Text: "first"})
	l.waitReply("web", its, "ok: first")
	agent := l.agentOf(its)
	l.nameIn(its, tok.App.ID)
	every := onFrom("*")
	l.want(200, "web", "PATCH", "/v1/internal/channels/"+its+"/members/"+ident.AgentOf(l.s.self, agent), api.MemberPatch{On: &every}, nil)
	if code, _ := l.send(bot, its, api.Send{Text: "token " + val + " here"}); code != 200 {
		t.Fatalf("the app speaks: %d", code)
	}
	l.waitReply("web", its, "ok: token [secret:GITHUB_TOKEN] here") // masked already
	in := "agent-in:" + agent
	one := api.UseSecrets{Names: []string{"GITHUB_TOKEN"}, Command: "gh auth"}
	l.want(202, in, "POST", "/v1/internal/secrets/use", one, &p)
	if p.Need.Kind != api.NeedSecretUse || p.Need.Session != agent || p.Need.Command != "gh auth" || len(p.Need.Secrets) != 1 || !p.Need.Always {
		t.Fatalf("use pending: %+v", p.Need)
	}
	l.want(200, "socket", "POST", "/v1/internal/needs/"+p.Need.ID, api.NeedAnswer{Allow: true}, nil)
	once := one
	once.Confirm = p.Need.ID
	l.want(200, in, "POST", "/v1/internal/secrets/use", once, &vals)
	l.want(202, in, "POST", "/v1/internal/secrets/use", once, &p) // spent
	if !p.Need.Always {
		t.Fatalf("a turn of an app, not every time: %+v", p.Need)
	}
	l.want(200, "socket", "POST", "/v1/internal/needs/"+p.Need.ID, api.NeedAnswer{Allow: true, ForSession: true}, nil)
	l.want(202, in, "POST", "/v1/internal/secrets/use", one, nil)

	// Every time: any session asks, and "this session" does not hold.
	l.want(200, "web", "PUT", "/v1/internal/secrets/GITHUB_TOKEN", api.SetSecret{Always: ptr(true)}, nil)
	l.want(202, "agent", "POST", "/v1/internal/secrets/use", one, &p)
	if !p.Need.Always {
		t.Fatalf("always: %+v", p.Need)
	}
	l.want(200, "socket", "POST", "/v1/internal/needs/"+p.Need.ID, api.NeedAnswer{Allow: true, ForSession: true}, nil)
	l.want(202, "agent", "POST", "/v1/internal/secrets/use", one, nil)
	l.want(200, "socket", "POST", "/v1/internal/secrets/use", one, nil) // a person at the machine: at once

	// No "owner" scope any more.
	l.want(400, "web", "PUT", "/v1/internal/secrets/NAS_PASSWORD", api.SetSecret{Scope: "owner"}, nil)
	// Some workspaces: the session is in none.
	l.want(200, "web", "PUT", "/v1/internal/secrets/NAS_PASSWORD", api.SetSecret{Scope: api.ScopeWorkspaces, Workspaces: []int64{99}}, nil)
	l.want(403, in, "POST", "/v1/internal/secrets/use", api.UseSecrets{Names: []string{"NAS_PASSWORD"}}, nil)
	l.want(422, "agent", "POST", "/v1/internal/secrets/use", api.UseSecrets{Names: []string{"NOPE"}}, nil)
	// Storing one is not saying who may use it.
	l.want(403, bot, "PUT", "/v1/internal/secrets/NAS_PASSWORD", api.SetSecret{Scope: api.ScopeAll}, nil)

	// What carries the transcript masks the value: the page of messages (the channel's as Satori's
	// messages, its agent's as blocks), the state, the list, the stream. The agent's record is read
	// on a timer of its own, after the channel has its words: each waited for until it has them
	// masked, never with the value.
	masked := func(what string, get func() string) {
		t.Helper()
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			raw := get()
			if strings.Contains(raw, val) {
				t.Fatalf("%s not masked: %.400s", what, raw)
			}
			if strings.Contains(raw, "[secret:GITHUB_TOKEN]") {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s without the masked words: %.400s", what, raw)
			}
		}
	}
	for _, call := range []struct {
		method string
		body   map[string]any
	}{
		{"message.list", map[string]any{"channel_id": its}},
		{"internal/block.list", map[string]any{"channel_id": agent, "_data": map[string]any{"blocks": true}}},
		{"channel.list", map[string]any{"_data": map[string]any{"all": true}}},
	} {
		masked(call.method, func() string { l.wantSat(200, "web", call.method, call.body, &raw); return raw })
	}
	for _, id := range []string{its, agent} {
		masked("the state of "+id, func() string { return l.wantRaw(200, "web", "GET", "/v1/internal/sessions/"+id, nil) })
	}
	// GET /v1/internal/sessions/{agent} reads h.said directly under h.mu, which readRecord updates
	// just before h.publish() writes the new state into the hub (under -tags oneconn, Overlay waits
	// on the single DB connection). Check every state frame for leaks and wait until the updated
	// masked state arrives on the stream.
	func() {
		stream := watchStates(t, l.base, nil, "session:"+agent)
		deadline := time.NewTimer(10 * time.Second)
		defer deadline.Stop()
		for {
			select {
			case st, ok := <-stream:
				if !ok {
					t.Fatal("the stream closed before the masked state")
				}
				if st.Type != "state" {
					continue
				}
				ev := string(st.Data)
				if strings.Contains(ev, val) {
					t.Fatalf("stream not masked: %.400s", ev)
				}
				if strings.Contains(ev, "[secret:GITHUB_TOKEN]") {
					return
				}
			case <-deadline.C:
				t.Fatal("stream without the masked words")
			}
		}
	}()

	// Deleting is a person's at the host, never an agent's; then it is masked no more.
	l.want(403, "agent", "DELETE", "/v1/internal/secrets/GITHUB_TOKEN", nil, nil)
	l.want(200, "socket", "DELETE", "/v1/internal/secrets/GITHUB_TOKEN", nil, nil)
	l.want(422, "socket", "DELETE", "/v1/internal/secrets/GITHUB_TOKEN", nil, nil)
	l.wantSat(200, "web", "internal/block.list", map[string]any{"channel_id": agent, "_data": map[string]any{"blocks": true}}, &raw)
	if !strings.Contains(raw, val) {
		t.Fatalf("still masked after delete: %.300s", raw)
	}
}

// wantRaw is want, giving the reply's body as is.
func (l *live) wantRaw(code int, as, method, path string, body any) string {
	l.t.Helper()
	var raw string
	if got := l.do(as, method, path, body, &raw); got != code {
		l.t.Fatalf("%s %s as %.8s: %d, want %d: %s", method, path, as, got, code, raw)
	}
	return raw
}

// A credential's roster (docs/access.md, kumo 2026-12-15): who stores a new one is its Master;
// a row uses it, an Admin row manages it too; "<node>/*" is every person's login here, to use
// it alone. A turn of one not on it asks, and only who manages it allows that; a Bot's TOKEN is
// stored under a name another's credential has only by who manages that one.
func TestSecretRoster(t *testing.T) {
	t.Parallel()
	l := start(t)
	l.want(200, "socket", "PUT", "/v1/internal/public", api.SetPublic{Origin: "https://ir.example.com"}, nil)
	var inv api.Invite
	l.want(200, "socket", "POST", "/v1/internal/invites", api.NewInvite{Name: "kumo", Bash: true}, &inv)
	kumo := enter(l, inv.URL)
	l.want(200, "socket", "POST", "/v1/internal/invites", api.NewInvite{Name: "otae", Bash: true}, &inv)
	otae := enter(l, inv.URL)
	l.want(200, "socket", "POST", "/v1/internal/invites", api.NewInvite{Name: "pad"}, &inv)
	pad := enter(l, inv.URL)
	var km, om, pm api.Me
	kumo.do("GET", "/v1/internal/me", nil, &km)
	otae.do("GET", "/v1/internal/me", nil, &om)
	pad.do("GET", "/v1/internal/me", nil, &pm)
	sees := func(b *browser, name string) (bool, bool) {
		t.Helper()
		var list api.Secrets
		if code := b.do("GET", "/v1/internal/secrets", nil, &list); code != 200 {
			t.Fatalf("list: %d", code)
		}
		for _, s := range list.Secrets {
			if s.Name == name {
				return true, s.Manage
			}
		}
		return false, false
	}
	put := func(b *browser, name string, body api.SetSecret) int {
		t.Helper()
		return b.do("PUT", "/v1/internal/secrets/"+name, body, nil)
	}
	roster := func(b *browser, who string, g api.MachineGrant) int {
		t.Helper()
		return b.do("PUT", grantPath("secret:KEY", who), g, nil)
	}

	// New: its storer's, Master and the only one who sees it; a guest's too.
	var info api.SecretInfo
	if code := kumo.do("PUT", "/v1/internal/secrets/KEY", api.SetSecret{Value: "key-fixture-value"}, &info); code != 200 || info.Master != km.ID || !info.Manage {
		t.Fatalf("stored: %d %+v", code, info)
	}
	if code := pad.do("PUT", "/v1/internal/secrets/PAD", api.SetSecret{Value: "pad-fixture-value"}, &info); code != 200 || info.Master != pm.ID || !info.Manage {
		t.Fatalf("a guest stores one: %d %+v", code, info)
	}
	if on, manage := sees(pad, "PAD"); !on || !manage {
		t.Fatalf("its own: seen %v, manages %v", on, manage)
	}
	if on, _ := sees(kumo, "PAD"); on {
		t.Fatal("a guest's seen by one not on its roster")
	}
	// Given to another login by its Master alone, its roster cleared.
	if code := pad.do("PUT", grantPath("secret:PAD", om.ID), api.MachineGrant{}, nil); code != 200 {
		t.Fatalf("share PAD: %d", code)
	}
	give := func(b *browser, who string) int {
		return b.do("PUT", "/v1/internal/machines/secret:PAD/master", api.SetMaster{Who: who}, nil)
	}
	if code := give(otae, om.ID); code != 403 {
		t.Fatalf("given by a row: %d, want 403", code)
	}
	if code := give(pad, km.ID); code != 200 {
		t.Fatalf("given: %d", code)
	}
	if m, err := l.s.st.AccessList("secret:PAD"); err != nil || m.Master != km.ID || len(m.Users) != 0 {
		t.Fatalf("after giving: %+v %v", m, err)
	}
	if on, _ := sees(pad, "PAD"); on {
		t.Fatal("still seen by who gave it")
	}
	if code := give(pad, pm.ID); code != 403 {
		t.Fatalf("given back by its former Master: %d, want 403", code)
	}
	if on, _ := sees(otae, "KEY"); on {
		t.Fatal("seen by one not on its roster")
	}
	if code := put(otae, "KEY", api.SetSecret{Value: "other"}); code != 403 {
		t.Fatalf("replaced by one not on its roster: %d", code)
	}
	if code := roster(otae, pm.ID, api.MachineGrant{}); code != 403 {
		t.Fatalf("roster by one not on it: %d", code)
	}
	// A row: uses it, manages nothing.
	if code := roster(kumo, om.ID, api.MachineGrant{}); code != 200 {
		t.Fatalf("share: %d", code)
	}
	if on, manage := sees(otae, "KEY"); !on || manage {
		t.Fatalf("a row: seen %v, manages %v", on, manage)
	}
	if code := put(otae, "KEY", api.SetSecret{Note: ptr("x")}); code != 403 {
		t.Fatalf("changed by a row: %d", code)
	}
	if code := otae.do("DELETE", "/v1/internal/secrets/KEY", nil, nil); code != 403 {
		t.Fatalf("deleted by a row: %d", code)
	}
	// An Admin row manages it.
	if code := roster(kumo, om.ID, api.MachineGrant{Admin: true}); code != 200 {
		t.Fatalf("admin: %d", code)
	}
	if on, manage := sees(otae, "KEY"); !on || !manage {
		t.Fatalf("an Admin row: seen %v, manages %v", on, manage)
	}
	if code := put(otae, "KEY", api.SetSecret{Note: ptr("by otae")}); code != 200 {
		t.Fatalf("changed by an Admin row: %d", code)
	}
	if code := roster(otae, l.s.self+"/*", api.MachineGrant{Admin: true}); code != 403 {
		t.Fatalf("Admin to everyone here: %d", code)
	}
	// Everyone here: every person's login, a guest's too.
	if code := roster(otae, l.s.self+"/*", api.MachineGrant{}); code != 200 {
		t.Fatalf("everyone here: %d", code)
	}
	if on, _ := sees(pad, "KEY"); !on {
		t.Fatal("a guest not by everyone here")
	}
	if code := kumo.do("DELETE", grantPath("secret:KEY", l.s.self+"/*"), nil, nil); code != 200 {
		t.Fatalf("unshare everyone: %d", code)
	}
	if code := roster(kumo, om.ID, api.MachineGrant{}); code != 200 {
		t.Fatalf("a row again: %d", code)
	}

	// A turn of the guest, not on its roster: asked each time, allowed by who manages it alone.
	ch := l.create(200, "web", api.NewSession{Agent: api.AgentClaude, Cwd: atHost(l.work), Text: "first"})
	l.waitReply("web", ch, "ok: first")
	ag := l.agentOf(ch)
	l.s.noteOrigin(caller{Identity: l.s.webWho(pm.Login, "pad")}, ag, "")
	in := "agent-in:" + ag
	use := api.UseSecrets{Names: []string{"KEY"}, Command: "curl {{KEY}}"}
	var p api.Pending
	l.want(202, in, "POST", "/v1/internal/secrets/use", use, &p)
	if p.Need.Kind != api.NeedSecretUse || !p.Need.Always || p.Need.Origin != pm.ID {
		t.Fatalf("need: %+v", p.Need)
	}
	if code := otae.do("POST", "/v1/internal/needs/"+p.Need.ID, api.NeedAnswer{Allow: true}, nil); code != 403 {
		t.Fatalf("allowed by a row: %d", code)
	}
	if code := kumo.do("POST", "/v1/internal/needs/"+p.Need.ID, api.NeedAnswer{Allow: true}, nil); code != 200 {
		t.Fatalf("allowed by its Master: %d", code)
	}
	use.Confirm = p.Need.ID
	var vals api.SecretValues
	l.want(200, in, "POST", "/v1/internal/secrets/use", use, &vals)
	if vals.Values["KEY"] != "key-fixture-value" {
		t.Fatalf("values: %+v", vals)
	}

	// A Bot's TOKEN under a name another's credential has: not by one who does not manage it.
	if code := kumo.do("PUT", "/v1/internal/secrets/MY_BOT_TOKEN", api.SetSecret{Value: "mine-fixture-value"}, nil); code != 200 {
		t.Fatalf("store: %d", code)
	}
	if code := l.do("agent", "POST", "/v1/internal/apps", api.NewApp{Name: "my bot"}, &p); code != 202 || p.Need.Secrets[0] != "MY_BOT_TOKEN" {
		t.Fatalf("ask: %d %+v", code, p.Need)
	}
	var e api.Error
	if code := otae.do("POST", "/v1/internal/needs/"+p.Need.ID, api.NeedAnswer{Allow: true}, &e); code != 409 || e.Code != "name_taken" {
		t.Fatalf("over another's: %d %+v", code, e)
	}
	if v, _ := l.s.st.SecretValue("MY_BOT_TOKEN"); v != "mine-fixture-value" {
		t.Fatal("another's credential overwritten")
	}
	if _, ok := l.s.gate().Find("my bot"); ok {
		t.Fatal("made though refused")
	}

	// Deleted by its Master: its roster with it.
	if code := kumo.do("DELETE", "/v1/internal/secrets/KEY", nil, nil); code != 200 {
		t.Fatalf("delete: %d", code)
	}
	if m, err := l.s.st.AccessList("secret:KEY"); err != nil || len(m.Users) != 0 || m.Master != "" {
		t.Fatalf("roster kept: %+v %v", m, err)
	}
}
