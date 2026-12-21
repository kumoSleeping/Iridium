package server

import (
	"database/sql"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/ident"
	"github.com/kumoSleeping/iridium/internal/session"
	"github.com/kumoSleeping/iridium/internal/sessions"
	"github.com/kumoSleeping/iridium/internal/store"
)

// onlyNames leaves keep alone free in l's pool, every other built-in name reserved by a generic
// role card of its own.
func onlyNames(t *testing.T, l *live, keep ...string) {
	t.Helper()
	var pool api.NamePool
	l.want(200, "socket", "GET", "/v1/internal/utils/names", nil, &pool)
	err := l.s.st.Tx(func(tx *sql.Tx) error {
		for i, e := range pool.Entries {
			if !e.Builtin || slices.Contains(keep, e.Name) {
				continue
			}
			if _, err := tx.Exec(`INSERT INTO roles (id, name, agent_name, agent, created_at) VALUES (?, 'Held', ?, '', ?)`, "held-"+e.Name, e.Name, i); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// createFault is channel.create of n as as, answered with code: the error's code.
func (l *live) createFault(code int, as string, n api.NewSession) string {
	l.t.Helper()
	var e api.Error
	l.wantSat(code, as, "channel.create", createBody(n), &e)
	return e.Code
}

func TestNamePoolRoutesAndLowWaterAlert(t *testing.T) {
	l := start(t)

	// The built-in names are served via GET /v1/internal/utils/names.
	var pool api.NamePool
	l.want(200, "socket", "GET", "/v1/internal/utils/names", nil, &pool)
	if pool.Total < 950 || pool.Free < 950 || pool.Node == "" || !pool.Entries[0].Builtin {
		t.Fatalf("initial pool: node=%q total=%d free=%d", pool.Node, pool.Total, pool.Free)
	}
	onlyNames(t, l, "Sakura")

	var added api.NamePoolAddResult
	l.want(200, "socket", "POST", "/v1/internal/utils/names", api.NamePoolAdd{Names: []string{"FallbackStar", "Sakura", "bad name"}}, &added)
	if added.Added != 1 || added.Free != 2 || added.Node != pool.Node || !slices.Equal(added.Invalid, []string{"bad name"}) {
		t.Fatalf("add: %+v", added)
	}

	// Creating a channel agent draws a free name and queues a low-pool note.
	if _, err := l.s.st.Show(string(api.AgentClaude), "sess-auto"); err != nil {
		t.Fatal(err)
	}
	if err := l.s.assignPoolNameAndColor("sess-auto", api.NewSession{Agent: api.AgentClaude, ForChannel: true}, "", false); err != nil {
		t.Fatal(err)
	}
	if got := l.s.ch.Name("sess-auto"); got != "FallbackStar" && got != "Sakura" {
		t.Fatalf("drawn %q", got)
	}
	if got := l.s.st.Overlay("sess-auto").Color; got == "" {
		t.Fatalf("expected auto-assigned color")
	}
	led, ok := l.s.st.SessionLedger("sess-auto")
	if !ok || !slices.ContainsFunc(led.Notes, func(s string) bool {
		return strings.Contains(s, "Name pool") && strings.Contains(s, "is low (1 free)") &&
			strings.Contains(s, "style or theme") && strings.Contains(s, "--node "+pool.Node) &&
			!strings.Contains(s, "PATCH internal/self")
	}) {
		t.Fatalf("expected low-pool note on session ledger, got: ok=%v notes=%v", ok, led.Notes)
	}

	// Built-in names stay; the added one goes. With none free the new agent gets no name and the
	// self-naming note.
	var rm api.NamePoolRemoveResult
	l.want(200, "socket", "DELETE", "/v1/internal/utils/names", api.NamePoolRemove{Names: []string{"FallbackStar", "sakura"}}, &rm)
	if rm.Removed != 1 || !slices.Equal(rm.Builtin, []string{"sakura"}) || rm.Total != pool.Total {
		t.Fatalf("remove: %+v", rm)
	}
	if _, err := l.s.st.Show(string(api.AgentClaude), "sess-x"); err != nil {
		t.Fatal(err)
	}
	if err := l.s.assignPoolNameAndColor("sess-x", api.NewSession{Agent: api.AgentClaude, ForChannel: true}, "", false); err != nil {
		t.Fatal(err)
	}
	if _, err := l.s.st.Show(string(api.AgentClaude), "sess-empty"); err != nil {
		t.Fatal(err)
	}
	if err := l.s.assignPoolNameAndColor("sess-empty", api.NewSession{Agent: api.AgentClaude, ForChannel: true}, "", false); err != nil {
		t.Fatal(err)
	}
	if got := l.s.ch.Name("sess-empty"); got != "" {
		t.Fatalf("expected empty pool to leave agent unnamed for self-naming, got %q", got)
	}
	ledEmpty, ok := l.s.st.SessionLedger("sess-empty")
	if !ok || !slices.ContainsFunc(ledEmpty.Notes, func(s string) bool {
		return strings.Contains(s, "has no free name") &&
			strings.Contains(s, "PATCH internal/self name=<name>") &&
			strings.Contains(s, "style or theme") &&
			strings.Contains(s, "--node "+pool.Node)
	}) {
		t.Fatalf("expected empty-pool self-naming note on session ledger, got: ok=%v notes=%v", ok, ledEmpty.Notes)
	}
}

// A role's agentName is its agents' name and no draw's; taken by another, a start is refused
// (409 nick_taken), as is a nick taken. A role change on a live agent copies the card's label and
// persona, and keeps the agent's name and colour.
func TestRolePoolIdentity(t *testing.T) {
	t.Parallel()
	l := start(t)
	l.s.ch.GiveName = nil
	const names = "/v1/internal/utils/names"
	const roles = "/v1/internal/roles"
	onlyNames(t, l, "Hina", "Sakura")
	var role api.Role
	l.want(200, "web", "POST", roles, api.NewRole{Role: api.Role{Name: "Review", Agent: api.AgentClaude, AgentName: "Hina", Color: "#7BD", Persona: "review changes"}}, &role)
	first := l.agentOf(l.create(200, "web", api.NewSession{Cwd: atHost(l.work), Role: role.ID}))
	a := l.s.selfText(first)
	if a.Name != "Hina" || a.Color != "#77bbdd" {
		t.Fatalf("from the role: %+v", a)
	}
	if !strings.Contains(a.Section("self"), `name="Hina" color="#77bbdd" role="Review"`) ||
		!strings.Contains(a.Section("role"), "<role name=\"Review\">\nreview changes\n</role>") {
		t.Fatalf("initial prompt: %s %s", a.Section("self"), a.Section("role"))
	}
	if got := l.createFault(409, "web", api.NewSession{Cwd: atHost(l.work), Role: role.ID}); got != "nick_taken" {
		t.Fatalf("second start of the role: %q", got)
	}
	if got := l.createFault(409, "web", api.NewSession{Cwd: atHost(l.work), Agent: api.AgentClaude, Nick: "hina"}); got != "nick_taken" {
		t.Fatalf("taken nick: %q", got)
	}
	// A draw skips the reserved name.
	drawn := l.agentOf(l.create(200, "web", api.NewSession{Cwd: atHost(l.work), Agent: api.AgentClaude}))
	if got := l.s.selfText(drawn); got.Name != "Sakura" {
		t.Fatalf("draw: %+v", got)
	}
	// Switching to a different template does not import its agent name or colour.
	ref := "Write"
	var other api.Role
	l.want(200, "web", "POST", roles, api.NewRole{Role: api.Role{Name: ref, Agent: api.AgentClaude, AgentName: "Other", Color: "purple", Persona: "write docs"}}, &other)
	l.want(200, "agent-in:"+first, "PATCH", roles+"/"+other.ID, api.RolePatch{Color: new(api.Color("#F0A"))}, &other)
	if other.Color != "#ff00aa" || other.AgentName != "Other" {
		t.Fatalf("edited role: %+v", other)
	}
	l.want(200, "web", "PATCH", "/v1/internal/members/"+drawn, api.ProfilePatch{Role: &ref}, nil)
	if now := l.s.selfText(drawn); now.Role != ref || now.Persona != "write docs" || now.Name != "Sakura" {
		t.Fatalf("after role change: %+v", now)
	}
	l.want(200, "agent-in:"+first, "DELETE", roles+"/"+other.ID, nil, nil)
	if err := l.s.ss.Archive(t.Context(), drawn, true); err != nil {
		t.Fatal(err)
	}
	var pool api.NamePool
	l.want(200, "web", "GET", names, nil, &pool)
	i := slices.IndexFunc(pool.Entries, func(e api.NamePoolEntry) bool { return e.Name == "Sakura" })
	j := slices.IndexFunc(pool.Entries, func(e api.NamePoolEntry) bool { return e.Name == "Hina" })
	if i < 0 || j < 0 {
		t.Fatal("missing names")
	}
	if e := pool.Entries[i]; e.Active || !e.UsedEver || !e.Builtin || pool.Free != 1 {
		t.Fatalf("released name: %+v, free %d", e, pool.Free)
	}
	if e := pool.Entries[j]; !e.Active || e.Reserved != "Review" || e.Session != first || e.Role != "Review" {
		t.Fatalf("reserved name: %+v", e)
	}
}

// A linked login that can start an offered agent needs to avoid names in
// use, including those held by sessions it cannot see.
func TestNamePoolForLinkedAgent(t *testing.T) {
	t.Parallel()
	provider, viewer := start(t), start(t)
	_, node := pairBoth(t, provider, viewer)
	link, ok := provider.s.links.Of(viewer.s.self)
	if !ok {
		t.Fatal("missing Link")
	}
	login := viewer.addGuest("picker")
	if err := viewer.s.setHostAccess(login, store.Access{All: true}); err != nil {
		t.Fatal(err)
	}
	grant := store.Access{Harness: []string{"claude"}}
	if err := provider.s.st.ChangeAccess("link:"+link, viewer.s.personID(login), "", &grant); err != nil {
		t.Fatal(err)
	}
	provider.create(200, "web", api.NewSession{Agent: api.AgentCodex, Cwd: atHost(provider.work), Nick: "Hina"})
	path := "/v1/internal/utils/names?node=" + url.QueryEscape(node)
	var pool api.NamePool
	if code := viewer.asLogin(viewer.s.webToken, login, "GET", path, nil, &pool); code != 200 {
		t.Fatalf("offered agent: GET names = %d", code)
	}
	i := slices.IndexFunc(pool.Entries, func(e api.NamePoolEntry) bool { return e.Name == "Hina" })
	if i < 0 || !pool.Entries[i].Active {
		t.Fatal("the private session's name was available")
	}
	e := pool.Entries[i]
	if e.Session != "" || e.Agent != "" || e.Model != "" || e.ActiveColor != "" || e.Role != "" {
		t.Fatalf("private session disclosed: %+v", e)
	}

	// Keep the login's Harness, but withdraw the offer.
	if err := provider.s.links.SetScope(link, api.ServerLinkPatch{Offered: &[]api.ServerLinkOffer{}}); err != nil {
		t.Fatal(err)
	}
	if code := viewer.asLogin(viewer.s.webToken, login, "GET", path, nil, nil); code != 403 {
		t.Fatalf("no offered agent: GET names = %d, want 403", code)
	}
}

// TestNamePoolCrossNodeRouting verifies that a cross-node agent running on A in a turn called by B:
//   - routes `internal/utils/names` without `?node=` to the calling node B (reusing toCaller), and
//   - routes `?node=<A>` via B's Link chain (`nodeSend`) back to A when B's caller has Link Bash.
func TestNamePoolCrossNodeRouting(t *testing.T) {
	t.Parallel()
	b, a := start(t), start(t)
	_ = a.s.st.Keep(serverNameKey, "NodeA")
	wantB := b.s.ownName()
	rm, nodeA := pairBoth(t, a, b)

	ch := b.create(200, "web", api.NewSession{Agent: api.AgentClaude, Cwd: atHost(b.work), Text: "first"})
	b.waitReply("web", ch, "ok: first")
	own := b.agentOf(ch)

	var ms api.ChannelMembers
	b.want(200, "web", "POST", "/v1/internal/channels/"+ch+"/members", api.NewMember{Agent: api.AgentClaude, Node: rm.App, Nick: "helper"}, &ms)
	i := slices.IndexFunc(ms.Members, func(m api.ChannelMember) bool { return m.Session != "" && m.Session != own })
	if i < 0 {
		t.Fatalf("members: %+v", ms.Members)
	}
	far, nick := ms.Members[i].Session, ms.Members[i].Shown

	// Start a turn on A called by B's non-guest web user and wait until A holds the live turn.
	b.send("web", ch, api.Send{Text: "@" + nick + " please ASK"})
	for end := time.Now().Add(15 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		var ap api.Approvals
		b.want(200, "web", "GET", "/v1/internal/approvals", nil, &ap)
		if len(ap.Pending) > 0 {
			break
		}
		if time.Now().After(end) {
			t.Fatal("timed out waiting for cross-node turn on A")
		}
	}

	hasName := func(l *live, target string) bool {
		var p api.NamePool
		l.want(200, "socket", "GET", "/v1/internal/utils/names", nil, &p)
		return slices.ContainsFunc(p.Entries, func(e api.NamePoolEntry) bool { return e.Name == target })
	}

	// 1. Default (no ?node=): agent on A adds to calling node B (no 403!).
	var addB api.NamePoolAddResult
	a.want(200, "agent-in:"+far, "POST", "/v1/internal/utils/names", api.NamePoolAdd{Names: []string{"HarukaB"}}, &addB)
	if addB.Node != wantB || addB.Added != 1 {
		t.Fatalf("default cross-node add: %+v (want node %q)", addB, wantB)
	}
	if !hasName(b, "HarukaB") || hasName(a, "HarukaB") {
		t.Fatalf("expected HarukaB only on B: onB=%v onA=%v", hasName(b, "HarukaB"), hasName(a, "HarukaB"))
	}

	// 2. Explicit ?node=<A>: routes A -> B (toCaller) -> A (nodeSend) and adds to A's pool.
	qA := "?node=" + url.QueryEscape(b.s.nodeName(nodeA))
	var addA api.NamePoolAddResult
	a.want(200, "agent-in:"+far, "POST", "/v1/internal/utils/names"+qA, api.NamePoolAdd{Names: []string{"ChihayaA"}}, &addA)
	if addA.Node != "NodeA" || addA.Added != 1 {
		t.Fatalf("targeted cross-node add: %+v", addA)
	}
	if !hasName(a, "ChihayaA") || hasName(b, "ChihayaA") {
		t.Fatalf("expected ChihayaA only on A: onA=%v onB=%v", hasName(a, "ChihayaA"), hasName(b, "ChihayaA"))
	}

	// 3. Direct ?node=<A> from B's own web caller reads A's pool.
	var viewA api.NamePool
	b.want(200, "web", "GET", "/v1/internal/utils/names"+qA, nil, &viewA)
	if viewA.Node != "NodeA" || !slices.ContainsFunc(viewA.Entries, func(e api.NamePoolEntry) bool { return e.Name == "ChihayaA" }) {
		t.Fatalf("web ?node=A read: node=%q len=%d", viewA.Node, len(viewA.Entries))
	}

	// 4. Targeted DELETE via ?node=<A> removes from A's pool.
	var rmA api.NamePoolRemoveResult
	a.want(200, "agent-in:"+far, "DELETE", "/v1/internal/utils/names"+qA, api.NamePoolRemove{Names: []string{"ChihayaA"}}, &rmA)
	if rmA.Node != "NodeA" || rmA.Removed != 1 || hasName(a, "ChihayaA") {
		t.Fatalf("targeted cross-node remove: %+v onA=%v", rmA, hasName(a, "ChihayaA"))
	}

	// 5. Unknown ?node= returns 422.
	if code := b.do("web", "GET", "/v1/internal/utils/names?node=NoSuchNode", nil, nil); code != 422 {
		t.Fatalf("unknown node status = %d, want 422", code)
	}
}

// TestPeerCloseReleasesNamePoolAndResumeRestores verifies #172:
// releasing a peer-started session via linkPeer.Close archives it on the hosting node so its
// name is returned to name_pool, and resuming it via droveKey unarchives safely via restoreNames.
func TestPeerCloseReleasesNamePoolAndResumeRestores(t *testing.T) {
	t.Parallel()
	b, a := start(t), start(t)
	a.s.ch.GiveName = nil // use production name_pool auto-assignment on A

	// Leave A's pool a single known name.
	onlyNames(t, a, "SolePeerName")
	a.want(200, "socket", "POST", "/v1/internal/utils/names", api.NamePoolAdd{Names: []string{"SolePeerName"}}, nil)
	var pool api.NamePool

	rm, _ := pairBoth(t, a, b)
	ch := b.create(200, "web", api.NewSession{Agent: api.AgentClaude, Cwd: atHost(b.work), Text: "first"})
	b.waitReply("web", ch, "ok: first")
	own := b.agentOf(ch)

	// Pull first remote agent from A; it draws SolePeerName from A's pool.
	var ms api.ChannelMembers
	b.want(200, "web", "POST", "/v1/internal/channels/"+ch+"/members", api.NewMember{Agent: api.AgentClaude, Node: rm.App}, &ms)
	i := slices.IndexFunc(ms.Members, func(m api.ChannelMember) bool { return m.Session != "" && m.Session != own })
	if i < 0 {
		t.Fatalf("members after first add: %+v", ms.Members)
	}
	far1 := ms.Members[i].Session
	if got := a.s.ch.Name(far1); got != "SolePeerName" {
		t.Fatalf("far1 name on A = %q, want SolePeerName", got)
	}
	a.want(200, "socket", "GET", "/v1/internal/utils/names", nil, &pool)
	if pool.Active != 1 || pool.Free != 0 {
		t.Fatalf("pool while far1 active: %+v", pool)
	}

	// Remove far1 from B's last channel: linkPeer.Close must archive far1 on A and free SolePeerName.
	b.want(200, "web", "DELETE", "/v1/internal/channels/"+ch+"/members/"+url.PathEscape(ident.AgentOf(b.s.self, far1)), nil, nil)
	st1, err := a.s.m.State(far1)
	if err != nil || !st1.Archived {
		t.Fatalf("far1 on A after Close: archived=%v err=%v", st1.Archived, err)
	}
	a.want(200, "socket", "GET", "/v1/internal/utils/names", nil, &pool)
	if pool.Active != 0 || pool.Free != 1 {
		t.Fatalf("pool after far1 closed: active=%d free=%d", pool.Active, pool.Free)
	}

	// Pull a second remote agent from A: it must be able to reuse SolePeerName.
	b.want(200, "web", "POST", "/v1/internal/channels/"+ch+"/members", api.NewMember{Agent: api.AgentClaude, Node: rm.App}, &ms)
	j := slices.IndexFunc(ms.Members, func(m api.ChannelMember) bool { return m.Session != "" && m.Session != own && m.Session != far1 })
	if j < 0 {
		t.Fatalf("members after second add: %+v", ms.Members)
	}
	far2 := ms.Members[j].Session
	if got := a.s.ch.Name(far2); got != "SolePeerName" {
		t.Fatalf("far2 name on A = %q, want SolePeerName", got)
	}

	// Resume far1 via droveKey: must unarchive far1 and clear its conflicting SolePeerName via restoreNames.
	resumed, err := rm.Open(t.Context(), sessions.Open{Resume: far1, Login: string(api.AgentClaude)})
	if err != nil || resumed != far1 {
		t.Fatalf("resume far1: resumed=%q err=%v", resumed, err)
	}
	st1, err = a.s.m.State(far1)
	if err != nil || st1.Archived {
		t.Fatalf("far1 on A after resume: archived=%v err=%v", st1.Archived, err)
	}
	if got := a.s.ch.Name(far2); got != "SolePeerName" {
		t.Fatalf("far2 should keep SolePeerName, got %q", got)
	}
	if got := a.s.ch.Name(far1); got == "SolePeerName" {
		t.Fatalf("resumed far1 should not duplicate active name SolePeerName")
	}
}

// TestUpgradeArchiveReleasedPeerSessions verifies the one-shot upgrade step for #172 archives
// already-leaked drove-only peer sessions while leaving held or local-channel sessions untouched.
func TestUpgradeArchiveReleasedPeerSessions(t *testing.T) {
	t.Parallel()
	l := start(t)

	// 1. Leaked peer session: droveKey set, no heldKey, no local channel, shown=1, holds a name.
	if _, err := l.s.st.Show(string(api.AgentClaude), "peer-leaked"); err != nil {
		t.Fatal(err)
	}
	if err := l.s.ch.SetName("peer-leaked", "LeakedPoolName"); err != nil {
		t.Fatal(err)
	}
	if err := l.s.st.Keep(droveKey("peer-leaked", "peerB"), "1"); err != nil {
		t.Fatal(err)
	}

	// 2. Still-held peer session: droveKey + heldKey set, must stay shown=1.
	if _, err := l.s.st.Show(string(api.AgentClaude), "peer-held"); err != nil {
		t.Fatal(err)
	}
	if err := l.s.ch.SetName("peer-held", "HeldPoolName"); err != nil {
		t.Fatal(err)
	}
	if err := l.s.st.Keep(droveKey("peer-held", "peerB"), "1"); err != nil {
		t.Fatal(err)
	}
	if err := l.s.st.Keep(heldKey("peer-held", "peerC"), session.HeldPeer); err != nil {
		t.Fatal(err)
	}

	if err := l.s.upgradeArchiveReleasedPeerSessions(); err != nil {
		t.Fatalf("upgradeArchiveReleasedPeerSessions: %v", err)
	}

	active, err := l.s.st.ActiveNames()
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, a := range active {
		names = append(names, a.Name)
	}
	if slices.Contains(names, "LeakedPoolName") {
		t.Fatalf("expected LeakedPoolName to be freed, active=%v", names)
	}
	if !slices.Contains(names, "HeldPoolName") {
		t.Fatalf("expected HeldPoolName to remain active, active=%v", names)
	}
	// Idempotent on second run.
	if err := l.s.upgradeArchiveReleasedPeerSessions(); err != nil {
		t.Fatalf("second upgradeArchiveReleasedPeerSessions: %v", err)
	}
}
