package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/gate"
	"github.com/kumoSleeping/iridium/internal/ident"
	serverlink "github.com/kumoSleeping/iridium/internal/link"
	"github.com/kumoSleeping/iridium/internal/place"
	"github.com/kumoSleeping/iridium/internal/session"
	"github.com/kumoSleeping/iridium/internal/store"
)

const thirdNode = "zzzzthirdnode234"

// wordRig is newFarRig, A's Link on at B, and B linked to a third node with alice, bound to kumo
// at B, and bob, on box's roster. A runs no turn of theirs: it only says so.
type wordRig struct {
	*farRig
	alice, bob string
	toB        string
}

func newWordRig(t *testing.T) *wordRig {
	t.Helper()
	r := &wordRig{farRig: newFarRig(t), alice: thirdNode + "/alice", bob: thirdNode + "/bob"}
	waitFarBack(t, r.farRig)
	onB, _ := r.b.s.links.Of(r.a.s.self)
	if err := r.b.s.links.AllowReturn(onB); err != nil {
		t.Fatal(err)
	}
	r.toB, _ = r.a.s.linkc.Of(r.b.s.self)
	if _, _, err := r.b.s.gate().CreateAppID(thirdNode, "charlie", linkAppType); err != nil {
		t.Fatal(err)
	}
	if err := r.b.s.st.PutBind(store.Bind{Here: r.b.s.personID(r.kumo), Peer: thirdNode, There: r.alice, State: store.BindBound}); err != nil {
		t.Fatal(err)
	}
	if err := r.b.s.st.ChangeAccess(r.g.id, r.bob, r.b.s.personID(r.kumo), &store.Access{Bash: true, All: true}); err != nil {
		t.Fatal(err)
	}
	return r
}

// as is method path at B by A's agent, A saying its turn is who's.
func (r *wordRig) as(who, method, path, body string) (int, string) {
	r.t.Helper()
	req, _ := http.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := r.a.s.linkc.Send(r.t.Context(), r.toB, &serverlink.Login{ID: ident.AgentPrefix + "named", Name: "x", For: who, Holders: []string{who}}, req)
	if err != nil {
		r.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// takeNode is l's owner allowing node on the computer_node card waiting (computernodes.go).
func takeNode(t *testing.T, l *live, node string) {
	t.Helper()
	var ns api.Needs
	l.want(200, "web", "GET", "/v1/internal/needs", nil, &ns)
	i := slices.IndexFunc(ns.Pending, func(n api.Need) bool { return n.ComputerNode != nil && n.ComputerNode.Node == node })
	if i < 0 {
		t.Fatalf("no card for %s: %+v", node, ns.Pending)
	}
	l.want(200, "web", "POST", "/v1/internal/needs/"+url.PathEscape(ns.Pending[i].ID), api.NeedAnswer{Allow: true}, nil)
}

func (r *wordRig) run(who, computer, line string) (int, string) {
	b, _ := json.Marshal(api.TermRun{Computer: computer, Line: line, Cwd: r.g.root})
	return r.as(who, "POST", "/v1/internal/terms/run", string(b))
}

// cards are the computer_node cards login sees at B.
func (r *wordRig) cards(login string) []api.Need {
	r.t.Helper()
	var ns api.Needs
	if code := r.b.asLogin(r.b.s.webToken, login, "GET", "/v1/internal/needs", nil, &ns); code != 200 {
		r.t.Fatalf("needs: %d", code)
	}
	return slices.DeleteFunc(ns.Pending, func(n api.Need) bool { return n.Kind != api.NeedComputerNode })
}

func (r *wordRig) answer(login, id string, allow bool) int {
	return r.b.asLogin(r.b.s.webToken, login, "POST", "/v1/internal/needs/"+url.PathEscape(id), api.NeedAnswer{Allow: allow}, nil)
}

// A linked Iridium that only names a third node's person uses no computer of theirs till its owner
// lets it: the owner alone is asked, once; nobody else can answer, and nothing else changes.
func TestComputerTakesItsOwnersWord(t *testing.T) {
	t.Parallel()
	r := newWordRig(t)
	refused := func(what, who string) {
		t.Helper()
		code, raw := r.run(who, "box@Bravo", "echo RAN")
		if code != 403 || !strings.Contains(raw, "The owner is asked on a card in Bravo") {
			t.Fatalf("%s: %d %s", what, code, raw)
		}
	}
	// Nobody's here: refused as before, no card.
	if code, raw := r.run(thirdNode+"/stranger", "box@Bravo", "echo RAN"); code != 403 || !strings.Contains(raw, "is not shared with") && !strings.Contains(raw, "not shared with") {
		t.Fatalf("a stranger: %d %s", code, raw)
	}
	if n := r.cards(r.kumo); len(n) != 0 {
		t.Fatalf("a stranger's card: %+v", n)
	}
	// Told of, never asked for by it.
	code, raw := r.as(r.alice, "GET", "/v1/internal/apps", "")
	if code != 200 || !strings.Contains(raw, `"box"`) {
		t.Fatalf("apps before it is allowed: %d %s", code, raw)
	}
	if n := r.cards(r.kumo); len(n) != 0 {
		t.Fatalf("a list made a card: %+v", n)
	}

	refused("bound, named by A", r.alice)
	refused("again", r.alice)
	cards := r.cards(r.kumo)
	if len(cards) != 1 || cards[0].Name != "box" || cards[0].ComputerNode == nil || cards[0].ComputerNode.Node != r.a.s.self || cards[0].ComputerNode.NodeName != "east" || cards[0].ComputerNode.Who != r.alice {
		t.Fatalf("cards: %+v", cards)
	}
	if n := r.cards(r.other); len(n) != 0 {
		t.Fatalf("another's: %+v", n)
	}
	id := cards[0].ID
	if code := r.answer(r.other, id, true); code != 403 {
		t.Fatalf("another allows: %d", code)
	}
	if code, raw := r.as(r.alice, "POST", "/v1/internal/needs/"+url.PathEscape(id), `{"allow":true}`); code != 403 {
		t.Fatalf("A allows itself: %d %s", code, raw)
	}
	refused("nobody of box's allowed", r.alice)
	if code := r.answer(r.kumo, id, false); code != 200 || len(r.cards(r.kumo)) != 0 {
		t.Fatalf("denied: %d %+v", code, r.cards(r.kumo))
	}
	refused("denied, asked again", r.bob)
	if cards = r.cards(r.kumo); len(cards) != 1 || cards[0].ComputerNode.Who != r.bob {
		t.Fatalf("asked again: %+v", cards)
	}

	// Allowed: A's word is taken for everyone who may use it, and nobody else.
	if code := r.answer(r.kumo, id, true); code != 200 || len(r.cards(r.kumo)) != 0 {
		t.Fatalf("allowed: %d", code)
	}
	for _, who := range []string{r.alice, r.bob} {
		if code, raw := r.run(who, "box@Bravo", "echo RAN"); code != 200 || !strings.Contains(raw, "RAN") {
			t.Fatalf("%s allowed: %d %s", who, code, raw)
		}
	}
	if code, raw := r.as(r.alice, "GET", "/v1/internal/files?path="+url.QueryEscape(place.Join("box@Bravo", r.g.root)), ""); code != 200 || !strings.Contains(raw, "note.txt") {
		t.Fatalf("files: %d %s", code, raw)
	}
	if code, _ := r.run(thirdNode+"/stranger", "box@Bravo", "echo RAN"); code != 403 {
		t.Fatalf("a stranger once allowed: %d", code)
	}
	if code, _ := r.run(r.alice, "host@Bravo", "echo RAN"); code != 403 {
		t.Fatalf("B's host: %d", code)
	}

	// Kept, listed for the owner, and taken back: what runs stops.
	var list api.MachineAccess
	if code := r.b.asLogin(r.b.s.webToken, r.kumo, "GET", "/v1/internal/machines/"+r.g.id+"/access", nil, &list); code != 200 || len(list.Nodes) != 1 || list.Nodes[0].ID != r.a.s.self || list.Nodes[0].Name != "east" {
		t.Fatalf("nodes: %d %+v", code, list.Nodes)
	}
	b, _ := json.Marshal(api.TermRun{Computer: "box@Bravo", Line: "sleep 60", Cwd: r.g.root, Wait: 1})
	code, raw = r.as(r.alice, "POST", "/v1/internal/terms/run", string(b))
	var sc api.TermScreen
	if code != 200 || json.Unmarshal([]byte(raw), &sc) != nil || !sc.Running {
		t.Fatalf("a long one: %d %s", code, raw)
	}
	if code := r.b.asLogin(r.b.s.webToken, r.kumo, "DELETE", "/v1/internal/computers/nodes/"+r.a.s.self, nil, nil); code != 200 {
		t.Fatalf("taken back: %d", code)
	}
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if x := r.b.s.terms.Get(sc.Term); x == nil {
			break
		} else if over, _, _ := x.Ended(); over {
			break
		}
		if time.Now().After(end) {
			t.Fatal("it runs on")
		}
	}
	refused("taken back", r.alice)
}

// An Iridium where the owner, or the person named, has an account bound says nothing it could not
// say of its own people: no card, as before.
func TestComputerWordOfABoundNode(t *testing.T) {
	t.Parallel()
	r := newWordRig(t)
	if err := r.b.s.st.PutBind(store.Bind{Here: r.b.s.personID(r.kumo), Peer: r.a.s.self, There: r.a.s.self + "/kumoatA", State: store.BindBound}); err != nil {
		t.Fatal(err)
	}
	for _, who := range []string{r.alice, r.bob} {
		if code, raw := r.run(who, "box@Bravo", "echo RAN"); code != 200 {
			t.Fatalf("%s: %d %s", who, code, raw)
		}
	}
	if n := r.cards(r.kumo); len(n) != 0 {
		t.Fatalf("cards: %+v", n)
	}
}

// A turn A calls of B's own agent, said to be a third node's person's: no right of theirs at B,
// its host's or a computer's.
func TestCalledTurnNamesNoThirdPerson(t *testing.T) {
	t.Parallel()
	r := newWordRig(t)
	s := r.b.s
	onB, _ := s.links.Of(r.a.s.self)
	l, _ := s.links.Get(onB)
	if err := s.st.ChangeAccess("link:"+onB, r.alice, "", &store.Access{Admin: true, Bash: true, All: true}); err != nil {
		t.Fatal(err)
	}
	for _, who := range []string{r.alice, r.a.s.self + "/" + r.alice, s.personID(r.kumo)} {
		from := linkPeer{s: s, l: l}.From("sess", session.Call{Who: who})
		c := caller{Identity: s.linkCallOrigin(session.Call{From: from}), agent: true, session: "sess"}
		for _, at := range []string{store.Host, r.g.id} {
			if s.usesWhole(c, at) {
				t.Errorf("%s, called by A, uses %s as %s", who, at, c.Identity.ID())
			}
		}
	}
}

// Credentials: named only, not of the roster: each use is asked.
func TestSecretOfANamedPerson(t *testing.T) {
	t.Parallel()
	r := newWordRig(t)
	s := r.b.s
	kumo := s.personID(r.kumo)
	if err := s.st.PutSecret(store.Secret{Name: "KEY", Scope: string(api.ScopeAll), Master: kumo}, "v"); err != nil {
		t.Fatal(err)
	}
	c := caller{Identity: gate.Identity{Self: s.self, Node: true, App: r.a.s.self, Login: ident.AgentPrefix + "x"}, linkFor: r.alice}
	c.linkCommand = s.linkCommandOf(c)
	c.Identity = s.identity(thirdNode, "alice", "")
	if use, _ := s.secretRights(c, "KEY"); use {
		t.Fatal("a named person's credential given")
	}
	if err := s.st.PutBind(store.Bind{Here: kumo, Peer: r.a.s.self, There: r.a.s.self + "/kumoatA", State: store.BindBound}); err != nil {
		t.Fatal(err)
	}
	if use, _ := s.secretRights(c, "KEY"); !use {
		t.Fatal("bound at both, refused")
	}
}
