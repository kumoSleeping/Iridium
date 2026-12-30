package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coder/websocket"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/channel"
	"github.com/kumoSleeping/iridium/internal/config"
	"github.com/kumoSleeping/iridium/internal/gate"
	"github.com/kumoSleeping/iridium/internal/ident"
	serverlink "github.com/kumoSleeping/iridium/internal/link"
	"github.com/kumoSleeping/iridium/internal/satori"
	"github.com/kumoSleeping/iridium/internal/session"
	"github.com/kumoSleeping/iridium/internal/sessions"
	"github.com/kumoSleeping/iridium/internal/store"
	"github.com/kumoSleeping/iridium/internal/testagent"
)

// pairBoth pairs a to b both ways (docs/link.md "双向"): a's link to b, and b's back to a, both
// up. rm: a's sessions at b; node: a's app ID at b.
func pairBoth(t *testing.T, a, b *live) (rm *sessions.Remote, node string) {
	t.Helper()
	a.s.linkOrigin = a.base
	rm = pairLink(t, a, b)
	// Paired by node ID (docs/node.md "身份"): each side's app of the other is the other's node.
	if rm.App != a.s.self {
		t.Fatalf("A's app at B is %s, not A's node %s", rm.App, a.s.self)
	}
	if ls := a.s.links.List(); len(ls) != 1 || ls[0].App != b.s.self {
		t.Fatalf("B's app at A is not B's node %s: %+v", b.s.self, ls)
	}
	for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		bToA, bOk := b.s.linkc.Of(rm.App)
		aToB, aOk := a.s.linkc.Of(b.s.self)
		if bOk && b.s.linkc.Online(bToA) && aOk && a.s.linkc.Online(aToB) && a.s.far.Remote(b.s.self).Online() {
			// Grant each peer's primary web login admin[bash] (matching v2 Link confirmation)
			// while keeping the wildcard <peer>/* at user (All) tier.
			grant := store.Access{Admin: true, Bash: true, All: true, Harness: []string{"*"}}
			grantPeer := func(provider, peer *live) {
				lid, ok := provider.s.links.Of(peer.s.self)
				if !ok {
					return
				}
				if err := provider.s.st.ChangeAccess("link:"+lid, peer.s.self+"/*", "", &store.Access{All: true, Harness: []string{"*"}}); err != nil {
					t.Fatal(err)
				}
				for _, login := range []string{gate.HostID, peer.s.meID()} {
					if login == "" {
						continue
					}
					if err := provider.s.st.ChangeAccess("link:"+lid, peer.s.personID(login), "", &grant); err != nil {
						t.Fatal(err)
					}
				}
				provider.s.publishLinkAccess(lid)
			}
			grantPeer(a, b)
			grantPeer(b, a)
			return rm, rm.App
		}
		if time.Now().After(deadline) {
			t.Fatalf("pairBoth not online both ways (b->a linkc=%v, a->b linkc=%v, a->b far=%v): %+v",
				bOk && b.s.linkc.Online(bToA), aOk && a.s.linkc.Online(aToB), a.s.far.Remote(b.s.self).Online(), b.s.links.List())
		}
	}
}

func withDiscover(_ *testing.T) func(*Server, config.Config, string) {
	return func(*Server, config.Config, string) {}
}

// followEvents is b's events as an app that takes messages whole has them, from now: each event
// as it comes.
func followEvents(t *testing.T, l *live) <-chan satori.Event {
	t.Helper()
	return follow(t, l, false)
}

// follow is followEvents; asLive: as its page has them, messages as they are written.
func follow(t *testing.T, l *live, asLive bool) <-chan satori.Event {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	dctx, dcancel := context.WithTimeout(ctx, 5*time.Second)
	defer dcancel()
	c, _, err := websocket.Dial(dctx, "ws"+strings.TrimPrefix(l.base, "http")+"/v1/events", &websocket.DialOptions{HTTPClient: l.web})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.CloseNow() })
	b, _ := json.Marshal(map[string]any{"op": satori.OpIdentify, "body": satori.Identify{Live: asLive}})
	if err := c.Write(dctx, websocket.MessageText, b); err != nil {
		t.Fatal(err)
	}
	// READY follows the choice of the event cursor. Earlier messages may be skipped.
	ws := &satoriWS{t: t, c: c}
	if op, err := ws.read(nil); err != nil || op != satori.OpReady {
		t.Fatalf("READY: %d %v", op, err)
	}
	out := make(chan satori.Event, 1000)
	go func() {
		defer close(out)
		for {
			_, b, err := c.Read(ctx)
			if err != nil {
				return
			}
			var sig satori.Signal
			if json.Unmarshal(b, &sig) != nil || sig.Op != satori.OpEvent {
				continue
			}
			var ev satori.Event
			json.Unmarshal(sig.Body, &ev)
			out <- ev
		}
	}()
	return out
}

// A channel another Iridium shares is archived from here as one of its own people not a guest
// archives it (channel.delete); one not shared is none.
func TestLinkRemoteChannelDelete(t *testing.T) {
	t.Parallel()
	b, a := start(t), start(t)
	node, room, _ := remoteRoom(t, a, b)
	b.wantSat(200, "web", "channel.delete", map[string]any{"channel_id": node + "/" + room}, nil)
	if st, err := a.s.ss.State(room); err != nil || !st.Archived {
		t.Fatalf("not archived at A: %+v %v", st, err)
	}
	there := a.create(200, "socket", api.NewSession{Cwd: atHost(a.work)})
	if code := b.sat("web", "channel.delete", map[string]any{"channel_id": node + "/" + there}, nil); code < 400 {
		t.Fatalf("a channel not shared archived from B: %d", code)
	}
}

func mustSeq(t *testing.T, id string) int64 {
	t.Helper()
	var n int64
	if _, err := fmt.Sscan(id, &n); err != nil {
		t.Fatalf("not a number: %q", id)
	}
	return n
}

// remoteRoom is channel "room" of A, in a folder group A's link to B shares, B linked both ways:
// node, A's app ID at B; room, its id at A; whose, B's app at A.
func remoteRoom(t *testing.T, a, b *live) (node, room, whose string) {
	t.Helper()
	_, node = pairBoth(t, a, b)
	g, err := a.s.st.AddWorkspace("g", a.work+"/g")
	if err != nil {
		t.Fatal(err)
	}
	var made satori.Channel
	a.wantSat(200, "web", "channel.create", map[string]any{"data": map[string]any{"name": "room"}, "_data": map[string]any{"cwd": atHost(a.work)}}, &made)
	a.s.st.Assign(made.ID, g, true)
	link := a.s.links.List()[0]
	for _, row := range []struct {
		who   string
		grant store.Access
	}{
		{b.s.self + "/*", store.Access{Guilds: []int64{g}, Harness: []string{api.AllHarness}}},
		{b.s.personID(gate.HostID), store.Access{Admin: true, Bash: true, Guilds: []int64{g}, Harness: []string{api.AllHarness}}},
		{b.s.personID(b.s.meID()), store.Access{Admin: true, Bash: true, Guilds: []int64{g}, Harness: []string{api.AllHarness}}},
	} {
		if err := a.s.st.ChangeAccess("link:"+link.ID, row.who, "", &row.grant); err != nil {
			t.Fatal(err)
		}
	}
	a.s.publishLinkAccess(link.ID)
	// pairBoth's initial All grant also covers g. Wait for B to see the narrower grant.
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if v, ok := b.s.receivedAccess.Load(node); ok {
			access := v.(api.LinkAccess)
			if !access.All && access.Shares(g) {
				return node, made.ID, link.App
			}
		}
		if time.Now().After(end) {
			t.Fatalf("B did not receive the restricted grant for group %d from %s", g, node)
		}
	}
}

// A session link keeps its target when a message crosses a Link in either direction.
// A channel has a bare ID at its own node, including when the sender picked it elsewhere.
func TestLinkSessionReferences(t *testing.T) {
	t.Parallel()
	a, b := start(t), start(t)
	node, room, peer := remoteRoom(t, a, b)
	here := node + "/" + room
	link := func(id string) string { return "[Room](ir:session/" + id + ")" }
	// A local short ID, the viewer's own channel, and a third node. A literal example stays put.
	extra := " " + link("third/12345678") + " `" + link("deadbeef") + "`"
	atA := link(room[:8]) + " " + link(peer+"/1234abcd") + extra
	atB := link(node+"/"+room[:8]) + " " + link("1234abcd") + extra
	var sent []satori.Message
	a.wantSat(200, "web", "message.create", map[string]any{"channel_id": room, "content": atA}, &sent)
	read := func(l *live, ch, want string) {
		t.Helper()
		var got satori.Message
		l.wantSat(200, "web", "message.get", map[string]any{"channel_id": ch, "message_id": sent[0].ID}, &got)
		if got.Content != want {
			t.Errorf("read in %s: got %q, want %q", ch, got.Content, want)
		}
	}
	read(b, here, atB)
	b.wantSat(200, "web", "message.create", map[string]any{"channel_id": here, "content": link(here) + ` <sharp id="` + here + `" name="Room"/>`}, &sent)
	read(a, room, link(room)+" "+link(room))
	read(b, here, link(here)+" "+link(here))
	b.wantSat(200, "web", "message.update", map[string]any{"channel_id": here, "message_id": sent[0].ID, "_data": map[string]any{"text": atB}}, nil)
	read(a, room, atA)
	read(b, here, atB)
	// A channel of B's by the start of its id (the composer's short id): said there by its whole id,
	// which A can find (a start is no id there).
	var mine satori.Channel
	b.wantSat(200, "web", "channel.create", map[string]any{"data": map[string]any{"name": "mine"}, "_data": map[string]any{"cwd": atHost(b.work)}}, &mine)
	b.wantSat(200, "web", "message.create", map[string]any{"channel_id": here, "content": link(mine.ID[:8])}, &sent)
	read(a, room, link(peer+"/"+mine.ID))
}

// What of A's channel B reads through its link (docs/link.md "重新设计"): the faces of A's users,
// their addresses B's (GET internal/nodes/{node}/avatar), kept there to show while A is gone; the
// files A's words name (ir:<node>/<id>), whole, as thumbnails, their info, by the channel's file
// route; none a message there does not name; none of it to an app of B's.
func TestLinkRemoteFacesFiles(t *testing.T) {
	t.Parallel()
	b, a := start(t), start(t)
	node, room, _ := remoteRoom(t, a, b)
	here := node + "/" + room
	esc := url.PathEscape

	// An agent of A's in room with a face of its own says a picture A has linked.
	var ms api.ChannelMembers
	a.want(200, "web", "POST", "/v1/internal/channels/"+room+"/members", api.NewMember{Agent: api.AgentClaude, Nick: "Mio"}, &ms)
	agent := ms.Members[len(ms.Members)-1].Session
	var img bytes.Buffer
	_ = png.Encode(&img, image.NewRGBA(image.Rect(0, 0, 8, 8)))
	a.want(200, "web", "PUT", "/v1/internal/channels/"+agent+"/avatar", map[string]any{"avatar": base64.StdEncoding.EncodeToString(img.Bytes())}, nil)
	link := func(name, body string) string {
		t.Helper()
		p := filepath.Join(a.work, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		l, err := a.s.files.Link("", p)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimPrefix(l.Link, "ir:")
	}
	pic, other := link("pic.png", img.String()), link("other.txt", "not named")
	a.wantSat(200, "agent-in:"+agent, "message.create", map[string]any{"channel_id": room, "content": "see ![a pic](ir:" + pic + ")"}, nil)

	var ml satori.BidiList[satori.Message]
	b.wantSat(200, "web", "message.list", map[string]any{"channel_id": here}, &ml)
	j := slices.IndexFunc(ml.Data, func(m satori.Message) bool { return strings.Contains(m.Content, "see ") })
	if j < 0 || !strings.Contains(ml.Data[j].Content, "ir:"+node+"/"+pic) || ml.Data[j].User == nil {
		t.Fatalf("A's words at B: %+v", ml.Data)
	}
	face := ml.Data[j].User.Avatar
	if !strings.HasPrefix(face, "/v1/internal/nodes/"+esc(node)+"/avatar?") {
		t.Fatalf("A's agent's face at B: %q", face)
	}
	var got string
	if code := b.do("web", "GET", face, nil, &got); code != 200 || got != string(img.Bytes()) && !strings.HasPrefix(got, "\x89PNG") {
		t.Fatalf("its face: %d %d bytes", code, len(got))
	}
	// Its channel's face by the channel's own route, as for one here.
	if code := b.do("web", "GET", "/v1/internal/channels/"+esc(node+"/"+agent)+"/avatar", nil, nil); code != 200 {
		t.Fatalf("its face by the channel's route: %d", code)
	}
	// The room's row (the sidebar's): its agent's face asked of A by its session, read through A.
	var cl satori.List[satori.Channel]
	b.wantSat(200, "web", "channel.list", nil, &cl)
	k := slices.IndexFunc(cl.Data, func(c satori.Channel) bool { return c.ID == here })
	if k < 0 || cl.Data[k].Data == nil {
		t.Fatalf("room's row: %+v", cl.Data)
	}
	ags := cl.Data[k].Data.Agents
	n := slices.IndexFunc(ags, func(x api.ChannelAgent) bool { return x.Session == agent })
	if n < 0 || !strings.HasPrefix(ags[n].Avatar, "/v1/internal/nodes/"+esc(node)+"/avatar?") {
		t.Fatalf("its agents in the row: %+v", ags)
	}
	got = ""
	if code := b.do("web", "GET", ags[n].Avatar, nil, &got); code != 200 || !strings.HasPrefix(got, "\x89PNG") {
		t.Fatalf("its face in the row: %d %d bytes", code, len(got))
	}
	// None but a face's path is asked there.
	if code := b.do("web", "GET", "/v1/internal/nodes/"+esc(node)+"/avatar?src="+url.QueryEscape("/v1/internal/me"), nil, nil); code != 404 {
		t.Fatalf("not a face: %d", code)
	}

	// Its file, by the channel's route here: whole, the thumbnail (none made: whole), its info.
	base := "/v1/internal/sessions/" + esc(here) + "/files/" + esc(node+"/"+pic)
	got = ""
	if code := b.do("web", "GET", base, nil, &got); code != 200 || got != img.String() {
		t.Fatalf("the file: %d %d bytes", code, len(got))
	}
	got = ""
	if code := b.do("web", "GET", base+"/thumb?size=64", nil, &got); code != 200 || !strings.HasPrefix(got, "\x89PNG") && !strings.HasPrefix(got, "\xff\xd8") && !strings.HasPrefix(got, "RIFF") {
		t.Fatalf("its thumbnail: %d %q", code, got[:min(8, len(got))])
	}
	var f api.FileRef
	b.want(200, "web", "GET", base+"/info", nil, &f)
	if f.Ref != node+"/"+pic || f.Path != "ir:"+node+"/"+pic || f.Name != "pic.png" {
		t.Fatalf("info: %+v", f)
	}
	// One the channel's words do not name; one of another node; not a link: none.
	for _, p := range []string{
		"/v1/internal/sessions/" + esc(here) + "/files/" + esc(node+"/"+other),
		"/v1/internal/sessions/" + esc(here) + "/files/" + esc("elsewhere/"+pic),
		"/v1/internal/sessions/" + esc(here) + "/files/" + esc(node+"/notalink"),
	} {
		if code := b.do("web", "GET", p, nil, nil); code == 200 {
			t.Fatalf("%s read", p)
		}
	}
	// At A itself, B's app reads only what A's shared words name.
	if code := b.do("web", "GET", "/v1/internal/sessions/"+esc(here)+"/files/"+esc(node+"/"+other), nil, nil); code != 422 {
		t.Fatalf("not named, at A: %d", code)
	}
	// An app of B's: none of it.
	bot := b.newBot("qq").Token
	for _, p := range []string{base, face} {
		if code := b.do(bot, "GET", p, nil, nil); code != 403 {
			t.Fatalf("%s to an app: %d", p, code)
		}
	}

	// A gone: the face kept shows; the file is not there.
	a.stop()
	for deadline := time.Now().Add(15 * time.Second); b.s.nodeOnline(node); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("still online")
		}
	}
	if code := b.do("web", "GET", face, nil, nil); code != 200 {
		t.Fatalf("the face kept: %d", code)
	}
	if code := b.do("web", "GET", base, nil, nil); code != 409 {
		t.Fatalf("the file, A gone: %d", code)
	}
}

// Another Iridium's person takes off reactions as one of this one's people not a guest does:
// its own, another's, every one of a message cleared.
func TestLinkRemoteReactions(t *testing.T) {
	t.Parallel()
	b, a := start(t), start(t)
	node, room, _ := remoteRoom(t, a, b)
	here := node + "/" + room
	var sent []satori.Message
	a.wantSat(200, "web", "message.create", map[string]any{"channel_id": room, "content": "react to me"}, &sent)
	msg := sent[0].ID
	var me api.Me
	a.want(200, "web", "GET", "/v1/internal/me", nil, &me)
	a.wantSat(200, "web", "reaction.create", map[string]any{"channel_id": room, "message_id": msg, "emoji": "👍"}, nil)
	b.wantSat(200, "web", "reaction.create", map[string]any{"channel_id": here, "message_id": msg, "emoji": "👍"}, nil)
	count := func() int {
		t.Helper()
		var l satori.List[satori.User]
		a.wantSat(200, "web", "reaction.list", map[string]any{"channel_id": room, "message_id": msg, "emoji": "👍"}, &l)
		return len(l.Data)
	}
	if n := count(); n != 2 {
		t.Fatalf("reactions: %d", n)
	}
	// Its own, by its id as B names it.
	var bme api.Me
	b.want(200, "web", "GET", "/v1/internal/me", nil, &bme)
	b.wantSat(200, "web", "reaction.delete", map[string]any{"channel_id": here, "message_id": msg, "emoji": "👍", "user_id": bme.ID}, nil)
	if n := count(); n != 1 {
		t.Fatalf("its own not taken off: %d", n)
	}
	// As one of A's own people not a guest: A's taken off too, and every one
	// of a message cleared.
	b.wantSat(200, "web", "reaction.delete", map[string]any{"channel_id": here, "message_id": msg, "emoji": "👍", "user_id": me.ID}, nil)
	if n := count(); n != 0 {
		t.Fatalf("A's reaction not taken off from B: %d", n)
	}
	b.wantSat(200, "web", "reaction.create", map[string]any{"channel_id": here, "message_id": msg, "emoji": "👍"}, nil)
	b.wantSat(200, "web", "reaction.clear", map[string]any{"channel_id": here, "message_id": msg}, nil)
	if n := count(); n != 0 {
		t.Fatalf("not cleared from B: %d", n)
	}
}

// How far this side's people and agents have read another Iridium's channel is kept in the store
// (channel_reads by "<node>/<id>"): what is known of that channel read again from where it is
// kept, a person's unread is as it was; an agent is held to where it read after it (here: the
// memory of it) is gone.
func TestLinkRemoteReads(t *testing.T) {
	t.Parallel()
	b, a := start(t), start(t)
	node, room, _ := remoteRoom(t, a, b)
	here := node + "/" + room
	events := followEvents(t, b)
	var sent []satori.Message
	a.wantSat(200, "socket", "message.create", map[string]any{"channel_id": room, "content": "one"}, &sent)
	for deadline := time.After(15 * time.Second); ; {
		select {
		case e := <-events:
			if e.Message == nil || e.Message.Content != "one" {
				continue
			}
		case <-deadline:
			t.Fatal("no event at B")
		}
		break
	}
	b.want(200, "web", "POST", "/v1/internal/channels/"+url.PathEscape(here)+"/read", api.Read{Seq: mustSeq(t, sent[0].ID)}, nil)
	a.wantSat(200, "socket", "message.create", map[string]any{"channel_id": room, "content": "two"}, nil)
	unread := func() api.ChannelUnread {
		t.Helper()
		var u api.ChannelUnreads
		b.want(200, "web", "GET", "/v1/internal/unread", nil, &u)
		return u[here]
	}
	for deadline := time.Now().Add(10 * time.Second); unread().N != 1; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("unread: %+v", unread())
		}
	}
	// What was known in memory, gone (as after a restart): the same.
	b.s.remotes.mu.Lock()
	b.s.remotes.nodes = nil
	b.s.remotes.mu.Unlock()
	if u := unread(); u.N != 1 || u.Read != mustSeq(t, sent[0].ID) {
		t.Fatalf("unread, read again: %+v", u)
	}

	// An agent reads the channel: kept, by its member.
	agent := b.create(200, "socket", api.NewSession{Cwd: atHost(b.work)})
	var ml satori.BidiList[satori.Message]
	b.wantSat(200, "agent-in:"+agent, "message.list", map[string]any{"channel_id": here}, &ml)
	if seq, err := b.s.st.ChannelReadOf(here, ident.AgentOf(b.s.self, agent)); err != nil || seq < mustSeq(t, sent[0].ID)+1 {
		t.Fatalf("the agent's read place: %d %v", seq, err)
	}
}

// What a node answers keeps its identities as they are (docs/node.md "身份": one string on both
// sides of a Link): an agent's message keeps its _data (kind, session, block: what draws it as an
// agent's, its work); its author, the members an event names and who put a reaction on are the
// same IDs there and here, a user of another node saying its node (_data.node, its kind beside),
// this one's own with none; its channel is "<node>/<id>" here.
func TestNodeIDsWhole(t *testing.T) {
	t.Parallel()
	const a1, b1 = "aaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbb"
	n := nodeIDs{app: a1, self: b1}
	raw := `{"id":"5","content":"x<iridium:work steps=\"2\" from=\"10\"/>","channel":{"id":"c1"},"user":{"id":"` + a1 + `/agent:s1","is_bot":true,"_data":{"runs":"Claude","agent":"claude"}},` +
		`"_data":{"kind":"reply","session":"s1","block":"10.0","from":3,"to":9,` +
		`"event":{"type":"people","member":"` + a1 + `/agent:s2","by":"Kumo","added":["` + a1 + `/kumo","*","` + b1 + `/me"]},` +
		`"reactions":[{"emoji":"+1","count":2,"users":[{"id":"` + a1 + `/agent:s1"},{"id":"` + b1 + `/agent:mine","_data":{"node":"` + b1 + `"}}]}]}}`
	var m struct {
		Content string         `json:"content"`
		Channel satori.Channel `json:"channel"`
		User    satori.User    `json:"user"`
		Data    struct {
			Kind      string               `json:"kind"`
			Session   string               `json:"session"`
			Block     string               `json:"block"`
			From      int64                `json:"from"`
			To        int64                `json:"to"`
			Event     channel.Event        `json:"event"`
			Reactions []satori.ReactionSum `json:"reactions"`
		} `json:"_data"`
	}
	if err := json.Unmarshal((&Server{}).fromNode(n, "message.get", json.RawMessage(raw)), &m); err != nil {
		t.Fatal(err)
	}
	if m.User.ID != a1+"/agent:s1" || !m.User.IsBot || m.User.XData == nil || m.User.XData.Node != a1 || m.User.XData.Agent != "claude" || m.User.XData.Runs != "Claude" {
		t.Errorf("author: %+v %+v", m.User, m.User.XData)
	}
	if m.Channel.ID != a1+"/c1" {
		t.Errorf("channel: %+v", m.Channel)
	}
	if d := m.Data; d.Kind != "reply" || d.Session != "s1" || d.Block != "10.0" || d.From != 3 || d.To != 9 || !strings.Contains(m.Content, "<iridium:work") {
		t.Errorf("its own: %+v %q", d, m.Content)
	}
	if e := m.Data.Event; e.Member != a1+"/agent:s2" || e.By != "Kumo" || !slices.Equal(e.Added, []string{a1 + "/kumo", "*", b1 + "/me"}) {
		t.Errorf("event: %+v", e)
	}
	if len(m.Data.Reactions) != 1 || len(m.Data.Reactions[0].Users) != 2 {
		t.Fatalf("reactions: %+v", m.Data.Reactions)
	}
	if u := m.Data.Reactions[0].Users; u[0].ID != a1+"/agent:s1" || u[0].XData == nil || u[0].XData.Node != a1 || u[1].ID != b1+"/agent:mine" || u[1].XData != nil {
		t.Errorf("who reacted: %+v %+v", u[0], u[1])
	}
}

// The record of an agent of a channel A shares, read at B as its work line opens (docs/link.md
// "谁"): block.list and block.get of "<node>/<session>" go to A as the person's login there; A
// answers them of an agent of a channel the link shares alone, its ids made B's; any other
// session is none, any other record method refused.
func TestLinkRemoteRecord(t *testing.T) {
	t.Parallel()
	b, a := start(t), start(t)
	node, room, _ := remoteRoom(t, a, b)
	a.want(200, "web", "POST", "/v1/internal/channels/"+room+"/members", api.NewMember{Agent: api.AgentClaude, Nick: "Mio"}, nil)
	worker := ""
	var ms api.ChannelMembers
	a.want(200, "web", "GET", "/v1/internal/channels/"+room+"/members", nil, &ms)
	for _, m := range ms.Members {
		if m.Session != "" {
			worker = m.Session
		}
	}
	if worker == "" {
		t.Fatalf("no agent in room: %+v", ms)
	}
	if code, _ := a.send("web", room, api.Send{Text: "@Mio look FASTSTREAM"}); code != 200 {
		t.Fatalf("send: %d", code)
	}
	a.waitSaid("web", room, "That is all of it.")
	// An agent of a channel not shared, and one in none.
	var made satori.Channel
	a.wantSat(200, "web", "channel.create", map[string]any{"data": map[string]any{"name": "hall"}, "_data": map[string]any{"cwd": atHost(a.work)}}, &made)
	a.want(200, "web", "POST", "/v1/internal/channels/"+made.ID+"/members", api.NewMember{Agent: api.AgentClaude, Nick: "Rio"}, nil)
	hidden := ""
	a.want(200, "web", "GET", "/v1/internal/channels/"+made.ID+"/members", nil, &ms)
	for _, m := range ms.Members {
		if m.Session != "" {
			hidden = m.Session
		}
	}
	lone := a.create(200, "socket", api.NewSession{Cwd: atHost(a.work)})

	rec := node + "/" + worker
	var page satori.BidiList[satori.Message]
	b.wantSat(200, "web", "internal/block.list", map[string]any{"channel_id": rec}, &page)
	call := slices.IndexFunc(page.Data, func(m satori.Message) bool { return strings.Contains(m.Content, "useFlip") })
	if call < 0 || page.XData == nil || page.XData.End == 0 {
		t.Fatalf("its record at B: %+v", page)
	}
	for _, m := range page.Data {
		if m.Channel == nil || m.Channel.ID != rec || m.User != nil && !strings.HasPrefix(m.User.ID, node+"/") && m.User.ID != b.s.personID(b.s.meID()) && m.User.ID != string(api.AgentClaude) {
			t.Fatalf("its ids at B: %+v %+v", m.Channel, m.User)
		}
	}
	var one satori.Message
	b.wantSat(200, "web", "internal/block.get", map[string]any{"channel_id": rec, "message_id": page.Data[call].ID}, &one)
	if one.ID != page.Data[call].ID || one.Channel == nil || one.Channel.ID != rec {
		t.Fatalf("a block at B: %+v", one)
	}
	b.wantSat(200, "web", "internal/block.list", map[string]any{"channel_id": rec, "next": "0", "direction": "after"}, nil)
	// None other.
	for _, id := range []string{hidden, lone, room} {
		b.wantSat(422, "web", "internal/block.list", map[string]any{"channel_id": node + "/" + id}, nil)
		b.wantSat(422, "web", "internal/block.get", map[string]any{"channel_id": node + "/" + id, "message_id": "0"}, nil)
	}
	// Its outline as here.
	b.wantSat(200, "web", "internal/block.outline", map[string]any{"channel_id": rec}, nil)
	a.send("web", room, api.Send{Text: "@Mio PICTURE"})
	a.waitSaid("web", room, "ok:", "PICTURE")
	checkReadImage(t, b, rec)
}

// A work summary, its full step and its picture use the same result
// position, both for a linked agent here and a channel read over a Link.
func TestLinkedReadImage(t *testing.T) {
	t.Parallel()
	r := newFarRig(t)
	r.b.send("web", r.ch, api.Send{Text: "@" + r.nick + " PICTURE"})
	r.b.waitSaid("web", r.ch, "ok:", "PICTURE")
	checkReadImage(t, r.b, r.far)
}

func checkReadImage(t *testing.T, viewer *live, id string) {
	t.Helper()
	var page satori.BidiList[satori.Message]
	viewer.wantSat(200, "web", "internal/block.list", map[string]any{"channel_id": id, "_data": map[string]bool{"brief": true}}, &page)
	if page.XData == nil || !page.XData.Brief {
		t.Fatalf("no work summary for %s", id)
	}
	for _, b := range page.XData.Blocks {
		if b.ID != "toolu_pic" || b.Kind != api.BlockKindTool {
			continue
		}
		if b.Result == nil || len(b.Result.Images) != 2 || b.Result.Images[0].Mime != "image/png" || b.Result.Images[1].W != 2 || b.Result.Images[1].H != 1 {
			t.Fatalf("%s: missing picture metadata: %+v", id, b.Result)
		}
		var m satori.Message
		viewer.wantSat(200, "web", "internal/block.get", map[string]any{"channel_id": id, "message_id": b.At}, &m)
		if strings.Count(m.Content, "<iridium:image") != 2 {
			t.Fatalf("read details: %s", m.Content)
		}
		path := "/v1/internal/sessions/" + url.PathEscape(id) + "/image?at=" + url.QueryEscape(b.Result.At) + "&n=0"
		var got string
		if status := viewer.do("web", "GET", path, nil, &got); status != 200 || base64.StdEncoding.EncodeToString([]byte(got)) != testagent.TinyPNG {
			t.Fatalf("wrong picture from %s: HTTP %d, %d bytes", id, status, len(got))
		}
		// Asked for smaller than it is not: the same picture; a size out of bounds is refused.
		if status := viewer.do("web", "GET", path+"&size=1024", nil, &got); status != 200 || base64.StdEncoding.EncodeToString([]byte(got)) != testagent.TinyPNG {
			t.Fatalf("within the size asked for, %s: HTTP %d, %d bytes", id, status, len(got))
		}
		if status := viewer.do("web", "GET", path+"&size=8", nil, &got); status != 400 {
			t.Fatalf("size 8, %s: HTTP %d", id, status)
		}
		code := viewer.doWith("web", "GET", path, nil, &got, http.Header{"Range": {"bytes=1-3"}})
		if code != http.StatusPartialContent || got != "PNG" {
			t.Fatalf("image range %s: HTTP %d, %d bytes", id, code, len(got))
		}
		return
	}
	t.Fatalf("read missing from %s: %+v", id, page.XData.Blocks)
}

// An agent of a channel another Iridium shares, read here as one of this one's is (docs/link.md
// "谁"; kumo, 2026-12-08: 远端和本地一样): its state at GET internal/sessions/{<node>/<session>},
// what a guest of the channel sees of it (its model, effort, lamp, context; no asks, queue or
// place), its quota at …/quota; any other session of that Iridium's none.
func TestLinkRemoteAgentState(t *testing.T) {
	t.Parallel()
	b, a := start(t), start(t)
	node, room, _ := remoteRoom(t, a, b)
	a.want(200, "web", "POST", "/v1/internal/channels/"+room+"/members", api.NewMember{Agent: api.AgentClaude, Nick: "Mio"}, nil)
	worker := ""
	var ms api.ChannelMembers
	a.want(200, "web", "GET", "/v1/internal/channels/"+room+"/members", nil, &ms)
	for _, m := range ms.Members {
		if m.Session != "" {
			worker = m.Session
		}
	}
	if worker == "" {
		t.Fatalf("no agent in room: %+v", ms)
	}
	var there api.SessionState
	a.want(200, "web", "GET", "/v1/internal/sessions/"+worker, nil, &there)
	lone := a.create(200, "socket", api.NewSession{Cwd: atHost(a.work)})

	rec := node + "/" + worker
	var st api.SessionState
	b.want(200, "web", "GET", "/v1/internal/sessions/"+url.PathEscape(rec), nil, &st)
	if st.ID != rec || st.Node != node || st.Agent != there.Agent || st.AgentName != "Mio" || st.Status == "" || len(st.Efforts) == 0 || st.Cwd != "" || st.Computer != "" {
		t.Fatalf("its state at B: %+v\nthere: %+v", st, there)
	}
	if len(st.Asks) != 0 || len(st.Queue) != 0 || len(st.Tasks) != 0 || st.Tail != nil {
		t.Fatalf("its state at B says more than a guest sees: %+v", st)
	}
	b.want(200, "web", "GET", "/v1/internal/sessions/"+url.PathEscape(rec)+"/quota", nil, nil)
	// None other of A's; what is done to it, done there (TestLinkRemoteActs).
	b.want(422, "web", "GET", "/v1/internal/sessions/"+url.PathEscape(node+"/"+lone), nil, nil)
	b.want(422, "web", "GET", "/v1/internal/sessions/"+url.PathEscape(node+"/"+lone)+"/quota", nil, nil)
	if code := b.do("web", "POST", "/v1/internal/sessions/"+url.PathEscape(node+"/"+lone)+"/stop", nil, nil); code < 400 {
		t.Fatalf("an agent of no channel shared stopped from B: %d", code)
	}
	if code := a.do("web", "GET", "/v1/internal/sessions/"+worker, nil, nil); code != 200 {
		t.Fatalf("A reads its own: %d", code)
	}
}

func TestNodeIDsMembersRunningNode(t *testing.T) {
	t.Parallel()
	const otae, kumo, starfx = "aaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbb", "cccccccccccccccc"
	n := nodeIDs{app: otae, self: kumo}
	got := n.members(api.ChannelMembers{
		Channel: "c1",
		Members: []api.ChannelMember{
			{Member: otae + "/agent:s1", Session: "s1", Node: kumo, Cwd: "/x", Computer: "box"},
			{Member: otae + "/agent:s2", Session: "s2", Node: starfx, Cwd: "/y"},
			{Member: otae + "/agent:s3", Session: "s3", Node: ""},
			{Member: kumo + "/u1", Node: ""},
		},
	})
	if len(got.Members) != 4 {
		t.Fatalf("members: %+v", got.Members)
	}
	wantNodes := []string{kumo, starfx, otae, ""}
	for i, want := range wantNodes {
		if m := got.Members[i]; m.Node != want || m.Cwd != "" || m.Computer != "" {
			t.Errorf("member[%d] (%s): got node=%q cwd=%q computer=%q, want node=%q", i, m.Member, m.Node, m.Cwd, m.Computer, want)
		}
	}
}

func TestLinkRemoteAgentStatePreservesRunningNode(t *testing.T) {
	t.Parallel()
	b, a := start(t), start(t)
	// Pair B -> A (B offers claude to A, and A links back to B).
	pairBoth(t, b, a)
	node := a.s.self
	// Create a folder group + channel on A and share that group with B.
	g, err := a.s.st.AddWorkspace("g", a.work+"/g")
	if err != nil {
		t.Fatal(err)
	}
	var made satori.Channel
	a.wantSat(200, "web", "channel.create", map[string]any{"data": map[string]any{"name": "room"}, "_data": map[string]any{"cwd": atHost(a.work)}}, &made)
	a.s.st.Assign(made.ID, g, true)
	room := made.ID

	// Add a session on A driven by B (its real running node is B, while its member ID is A's).
	a.want(200, "web", "POST", "/v1/internal/channels/"+room+"/members", api.NewMember{
		Node:  b.s.self,
		Agent: api.AgentClaude,
		Nick:  "Sora",
	}, nil)

	var ms api.ChannelMembers
	b.want(200, "web", "GET", "/v1/internal/channels/"+url.PathEscape(node+"/"+room)+"/members", nil, &ms)
	var sora *api.ChannelMember
	for i := range ms.Members {
		if ms.Members[i].Name == "Sora" || ms.Members[i].Shown == "Sora" {
			sora = &ms.Members[i]
			break
		}
	}
	if sora == nil {
		t.Fatalf("Sora not in remote members: %+v", ms.Members)
	}
	if sora.Node != b.s.self {
		t.Fatalf("remote member running on B: got node=%q, want %q (not host %q)", sora.Node, b.s.self, node)
	}
	rec := node + "/" + sora.Session
	var st api.SessionState
	b.want(200, "web", "GET", "/v1/internal/sessions/"+url.PathEscape(rec), nil, &st)
	if st.ID != rec || st.Node != b.s.self {
		t.Fatalf("remote session state running on B: got id=%q node=%q, want id=%q node=%q", st.ID, st.Node, rec, b.s.self)
	}
}

// A peer can consistently be slower than the interactive deadline. Its last
// successful page signals the test, not a change to the peer's latency.
type listPeer struct {
	serverlink.Client
	app         string
	online      bool
	only        int64
	delay       time.Duration
	fail        error
	done        chan string
	beforeReply func()
}

func (p *listPeer) Of(app string) (string, bool) { return app, app == p.app }
func (p *listPeer) Online(id string) bool        { return p.online && id == p.app }

func (p *listPeer) Call(ctx context.Context, id string, as serverlink.Login, method string, body []byte) (json.RawMessage, error) {
	if p.fail != nil {
		return nil, p.fail
	}
	var q struct {
		Next string
		Data struct{ All bool } `json:"_data"`
	}
	if len(body) > 0 {
		if err := json.Unmarshal(body, &q); err != nil {
			return nil, err
		}
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(p.delay):
	}
	group, next := int64(1), "second"
	if q.Next != "" {
		group, next = 2, ""
	}
	if p.only != 0 {
		group, next = p.only, ""
	}
	if next == "" && p.beforeReply != nil {
		p.beforeReply()
	}
	if next == "" && p.done != nil {
		p.done <- method
	}
	gid := strconv.FormatInt(group, 10)
	switch method {
	case "channel.list":
		row := satori.Channel{ID: "ch" + gid, Data: &api.Session{Workspace: group, Archived: q.Data.All}, Audience: &satori.Audience{Guild: group}}
		return json.Marshal(satori.List[satori.Channel]{Data: []satori.Channel{row}, Next: next})
	case "guild.list":
		return json.Marshal(satori.List[satori.Guild]{Data: []satori.Guild{{ID: gid, Name: "group" + gid, Data: &api.Workspace{ID: group}}}, Next: next})
	default:
		return nil, fmt.Errorf("unexpected method %q", method)
	}
}

func setupListPeer(t *testing.T) (*Server, *listPeer, satori.Caller) {
	t.Helper()
	s, _, _ := setup(t)
	synctest.Wait()
	info, _, err := s.gate().CreateApp("slow", linkAppType)
	if err != nil {
		t.Fatal(err)
	}
	// Drain Gate.commitLocked's async OnTerminals -> terminalsChanged callback before replacing s.linkc.
	synctest.Wait()
	p := &listPeer{Client: s.linkc, app: info.ID, online: true}
	s.linkc = p
	login := s.meID()
	s.far.Remote(p.app).OnAccess(api.LinkAccess{On: true, All: true, Users: []api.MachineMember{{Who: s.personID(login), Bash: true}}})
	return s, p, satori.Caller{App: s.self, Login: login}
}

// A peer back from being offline, slower to answer than a reader waits, is online here once it
// has answered in the background, and the pages are told so; each list by its own answer.
func TestRemoteSlowRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, peer, c := setupListPeer(t)
		b := satoriBackend{s}
		check := func(offline bool) {
			t.Helper()
			rows := b.RemoteChannels(t.Context(), c, false)
			if len(rows) != 2 {
				t.Fatalf("channels: %+v", rows)
			}
			for i, row := range rows {
				if row.ID != fmt.Sprintf("%s/ch%d", peer.app, i+1) || row.Data == nil || row.Data.Offline != offline || row.Audience != nil {
					t.Fatalf("channel %s, want offline=%v: %+v", row.ID, offline, row.Data)
				}
			}
		}
		check(false)
		if gs := b.RemoteGuilds(t.Context(), c); len(gs) != 2 || gs[0].Data.Offline {
			t.Fatal("missing online groups")
		}
		peer.online = false
		check(true)
		peer.online = true
		peer.delay = remoteWait + time.Millisecond
		peer.done = make(chan string, 4)
		seq := s.channelsSeq.Load()
		check(true)
		wait := func(method string) {
			t.Helper()
			select {
			case got := <-peer.done:
				if got != method {
					t.Fatalf("retry of %s fetched %s", method, got)
				}
			case <-time.After(time.Minute):
				t.Fatalf("slow peer never completed the background listing: %s", method)
			}
			synctest.Wait()
			if s.channelsSeq.Load() <= seq || string(s.hub.Get("channels")) != strconv.FormatInt(s.channelsSeq.Load(), 10) {
				t.Fatal("online snapshot did not notify pages")
			}
			seq = s.channelsSeq.Load()
		}
		wait("channel.list")
		if gs := b.RemoteGuilds(t.Context(), c); len(gs) != 2 || !gs[0].Data.Offline {
			t.Fatal("channel refresh marked stalled groups as live")
		}
		wait("guild.list")
		check(false)
		if gs := b.RemoteGuilds(t.Context(), c); len(gs) != 2 || gs[1].Data.Offline {
			t.Fatal("groups still offline after recovery")
		}
	})
}

// A reader waits for each page of a peer's list, not for the list; the archived list and the
// sidebar's are two; a refusal is not kept.
func TestLinkRemoteChannelsPerPageTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, p, c := setupListPeer(t)
		b := satoriBackend{s}
		// The two pages take longer together than one interactive request.
		p.delay = remoteWait * 2 / 3
		ch := b.RemoteChannels(t.Context(), c, false)
		gs := b.RemoteGuilds(t.Context(), c)
		if len(ch) != 2 || len(gs) != 2 || ch[1].Data.Offline || gs[1].Data.Offline {
			t.Fatalf("incomplete live lists: %v, %v", ch, gs)
		}
		// An archived listing cannot stand in for a sidebar listing.
		if ch := b.RemoteChannels(t.Context(), c, true); len(ch) != 2 || !ch[0].Data.Archived {
			t.Fatal("archive reused the sidebar")
		}
		if ch := b.RemoteChannels(t.Context(), c, false); len(ch) != 2 || ch[0].Data.Archived {
			t.Fatal("archive replaced the sidebar")
		}

		// A rejection is final. The next caller must be free to try again.
		p.online = false
		b.RemoteChannels(t.Context(), c, false)
		p.online = true
		p.fail = &satori.Error{Status: 403, Code: "forbidden"}
		b.RemoteChannels(t.Context(), c, false)
		p.fail = nil
		if ch := b.RemoteChannels(t.Context(), c, false); len(ch) != 2 || ch[0].Data.Offline {
			t.Fatalf("not asked again after a refusal: %+v", ch)
		}
	})
}

// A list is complete only for the login that fetched it. Its order must
// survive a second login merging different rows into the offline copy.
func TestRemoteListAccess(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, p, c := setupListPeer(t)
		b := satoriBackend{s}
		other, err := s.gate().CreateWebLogin("reader")
		if err != nil {
			t.Fatal(err)
		}
		guest := satori.Caller{App: s.self, Login: other.ID}
		access := s.far.Remote(p.app).OnAccess
		set := func(group int64) {
			access(api.LinkAccess{On: true, All: true, Users: []api.MachineMember{
				{Who: s.personID(c.Login), Bash: true},
				{Who: s.personID(guest.Login), Guilds: []int64{group}},
			}})
		}
		set(2)
		check := func(who satori.Caller, ids ...int64) {
			t.Helper()
			rows := b.RemoteChannels(t.Context(), who, false)
			guilds := b.RemoteGuilds(t.Context(), who)
			if len(rows) != len(ids) || len(guilds) != len(ids) {
				t.Fatalf("wanted groups %v: channels %v, guilds %v", ids, rows, guilds)
			}
			for i, id := range ids {
				if rows[i].Data.Workspace != id || guilds[i].Data.ID != id || rows[i].Data.Offline || guilds[i].Data.Offline {
					t.Fatalf("wrong view for %s: %v, %v", who.Login, rows, guilds)
				}
			}
		}
		p.only = 2
		check(guest, 2)
		p.only = 0
		check(c, 1, 2)
		check(guest, 2)
		set(1)
		p.only = 1
		check(guest, 1)
		access(api.LinkAccess{On: false})
		check(guest)
	})
}

// A grant can be revoked while a page is on the wire. The old response
// must not resurrect the listing, even in the copy used after a restart.
func TestRemoteListRevokedInFlight(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, p, c := setupListPeer(t)
		b := satoriBackend{s}
		access := s.far.Remote(p.app).OnAccess
		p.beforeReply = func() { access(api.LinkAccess{}) }
		if rows := b.RemoteChannels(t.Context(), c, false); len(rows) > 0 {
			t.Fatalf("revoked rows: %+v", rows)
		}
		p.online = false
		s.remotes.forget(p.app)
		access(api.LinkAccess{On: true, All: true, Users: []api.MachineMember{{Who: s.personID(c.Login), Bash: true}}})
		if rows := b.RemoteChannels(t.Context(), c, false); len(rows) > 0 {
			t.Fatal("late reply reached the offline cache")
		}
	})
}

// A successful write must be visible on the very next read, even if the
// peer's event stream has not yet delivered the change.
func TestRemoteListAfterWrite(t *testing.T) {
	t.Parallel()
	b, a := start(t), start(t)
	b.s.linkc.OnEvent(nil)
	node, room, _ := remoteRoom(t, a, b)
	id := node + "/" + room
	check := func(want string) {
		t.Helper()
		var page satori.List[satori.Channel]
		b.wantSat(200, "web", "channel.list", nil, &page)
		i := slices.IndexFunc(page.Data, func(ch satori.Channel) bool { return ch.ID == id })
		if i < 0 || page.Data[i].Name != want || page.Data[i].Data == nil || page.Data[i].Data.Offline {
			t.Errorf("next list should show %q online: %+v", want, page.Data)
		}
	}
	check("room")
	b.wantSat(200, "web", "channel.update", map[string]any{"channel_id": id, "data": map[string]string{"name": "via Satori"}}, nil)
	check("via Satori")
	b.want(200, "web", "PATCH", "/v1/internal/channels/"+url.PathEscape(id), api.ProfilePatch{Name: ptr("via HTTP")}, nil)
	check("via HTTP")
}

// A page closing during the first read cannot turn another page's list
// offline.
func TestRemoteListReaderCanceled(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, p, c := setupListPeer(t)
		b := satoriBackend{s}
		p.delay = 100 * time.Millisecond
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go b.RemoteChannels(ctx, c, false)
		synctest.Wait()
		const readers = 3
		results := make(chan []satori.Channel, readers)
		for range readers {
			go func() { results <- b.RemoteChannels(t.Context(), c, false) }()
		}
		synctest.Wait()
		cancel()
		for range readers {
			rows := <-results
			if len(rows) != 2 || rows[0].Data.Offline || rows[1].Data.Offline {
				t.Fatalf("canceled leader left a reader offline: %+v", rows)
			}
		}
	})
}

// Expiry schedules a refresh. Readers can keep using their last complete
// rows, still online, until the peer supplies the new list.
func TestRemoteListExpired(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, p, c := setupListPeer(t)
		b := satoriBackend{s}
		read := func() [2]int64 {
			ch := b.RemoteChannels(t.Context(), c, false)
			gs := b.RemoteGuilds(t.Context(), c)
			var pair [2]int64
			if len(ch) == 1 && ch[0].Data != nil && !ch[0].Data.Offline {
				pair[0] = ch[0].Data.Workspace
			}
			if len(gs) == 1 && gs[0].Data != nil && !gs[0].Data.Offline {
				pair[1] = gs[0].Data.ID
			}
			return pair
		}
		p.only = 1
		if got := read(); got != [2]int64{1, 1} {
			t.Fatalf("first lists: %v", got)
		}
		time.Sleep(remoteFresh + time.Millisecond) // virtual clock
		p.only = 2
		p.delay = remoteWait / 2 // a reader that waited for it would have the new list
		p.done = make(chan string, 8)
		seq := s.channelsSeq.Load()
		const readers = 4
		results := make(chan [2]int64, readers)
		for range readers {
			go func() { results <- read() }()
		}
		for range readers {
			if got := <-results; got != [2]int64{1, 1} {
				t.Fatalf("not the last complete rows, online, during the refresh: %v", got)
			}
		}
		for range 2 {
			select {
			case <-p.done:
			case <-time.After(time.Minute):
				t.Fatal("slow refresh did not finish")
			}
		}
		synctest.Wait()
		if s.channelsSeq.Load() <= seq {
			t.Fatal("no notification after revalidation")
		}
		if got := read(); got != [2]int64{2, 2} {
			t.Fatalf("refreshed lists: %v", got)
		}
		// A permanent refusal ends reuse. A later read must contact the peer.
		time.Sleep(remoteFresh + time.Millisecond)
		p.fail = &satori.Error{Status: 403, Code: "forbidden"}
		if got := read(); got != [2]int64{2, 2} {
			t.Fatalf("revalidation blocked the existing view: %v", got)
		}
		synctest.Wait()
		p.fail, p.done, p.delay, p.only = nil, nil, 0, 1
		if got := read(); got != [2]int64{1, 1} {
			t.Fatalf("reused a view after refusal: %v", got)
		}
	})
}

// Carried "noderows" stays non-blocking on SSE, proactively prewarms active watchers,
// respects grant revocations immediately, and reflects archived remote channels in place
// without flipping the live group back to offline.
func TestNodeRowsSSEPrewarmAndArchive(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, p, c := setupListPeer(t)
		cl := s.callerAs(c)
		p.delay = 200 * time.Millisecond
		p.done = make(chan string, 4)

		unwatch := s.nodeWatch.add(cl)
		defer unwatch()

		readNR := func() api.NodeRows {
			t.Helper()
			var nr api.NodeRows
			if err := json.Unmarshal(s.nodeRowsFor(cl), &nr); err != nil {
				t.Fatalf("unmarshal noderows: %v", err)
			}
			return nr
		}

		// A cold read does not wait for the peer: empty, the lists asked for behind it.
		cold := readNR()
		if len(cold.Guilds) != 0 || len(cold.Channels) != 0 {
			t.Fatalf("expected empty cold rows, got %+v", cold)
		}

		for range 2 {
			select {
			case <-p.done:
			case <-time.After(time.Minute):
				t.Fatal("prewarm did not finish")
			}
		}
		synctest.Wait()

		warm := readNR()
		if len(warm.Guilds) != 2 || len(warm.Channels) != 2 || warm.Guilds[0].Offline || warm.Channels[0].Offline {
			t.Fatalf("expected live prewarmed noderows, got %+v", warm)
		}

		// Archiving a remote channel via applyRemoteWrite + invalidateRemoteViews drops it in place
		// while keeping remaining rows live (no offline/syncing flash).
		body, _ := json.Marshal(map[string]any{"channel_id": "ch1", "_data": map[string]any{"archived": true}})
		s.applyRemoteWrite(p.app, "channel.update", body)
		s.invalidateRemoteViews(p.app, nil)
		afterArchive := readNR()
		if len(afterArchive.Channels) != 1 || afterArchive.Channels[0].ID != p.app+"/ch2" || afterArchive.Channels[0].Offline {
			t.Fatalf("expected ch1 removed live in place, got %+v", afterArchive.Channels)
		}

		// Revoking access immediately filters out the revoked guild and its channels.
		s.receiveLinkAccess(p.app, api.LinkAccess{On: true, Groups: []int64{2}, Users: []api.MachineMember{{Who: s.personID(c.Login), Guilds: []int64{2}}}})
		revoked := readNR()
		if len(revoked.Guilds) != 1 || revoked.Guilds[0].ID != 2 {
			t.Fatalf("expected only guild 2 after scope shrink, got %+v", revoked.Guilds)
		}
		if len(revoked.Channels) != 1 || revoked.Channels[0].ID != p.app+"/ch2" {
			t.Fatalf("expected only ch2 after scope shrink, got %+v", revoked.Channels)
		}
	})
}

// A session this Iridium runs for another: what that one's people do to its agent (sessions.PeerMay;
// docs/link.md "会话接口") goes whatever the Link gives them (kumo #261, #283); the record's calls
// carry no one (Remote.Messages).
func TestLinkChannelCallsWhateverTheGrant(t *testing.T) {
	a, b := start(t), start(t)
	pairBoth(t, a, b)
	l, ok := a.s.links.Get(a.s.links.List()[0].ID)
	if !ok {
		t.Fatal("no link at A")
	}
	p := linkPeer{s: a.s, l: l}
	// The Link scoped to people named: that Iridium's everyone given nothing.
	if err := a.s.st.ChangeAccess("link:"+l.ID, l.App+"/*", "", nil); err != nil {
		t.Fatal(err)
	}
	nobody := ident.PersonOf(p.now().App, "nobody")
	for m := range sessions.PeerMay {
		for _, who := range []string{"", nobody} {
			if _, err := p.CheckCall(sessions.Msg{M: m, Who: who}); err != nil {
				t.Errorf("%s by %q: %v", m, who, err)
			}
		}
	}
}

// NoticeMessage Before/After offsets cross Link intact so a linked OwnRecord (agy) agent's
// work spans do not swallow the next message's tool call or slice its result.
func TestLinkRemoteMessageBounds(t *testing.T) {
	t.Parallel()
	a, b := start(t), start(t)
	pairBoth(t, a, b)

	ch := a.create(200, "web", api.NewSession{Agent: api.AgentClaude, Cwd: atHost(a.work), Text: "seed"})
	a.waitReply("web", ch, "ok:")
	a.idle(a.agentOf(ch))
	a.settled(a.agentOf(ch))

	// Add an agy agent hosted on B into A's channel.
	var ms api.ChannelMembers
	a.want(200, "web", "POST", "/v1/internal/channels/"+ch+"/members", api.NewMember{Node: b.s.self, Agent: api.AgentAgy, Nick: "Kana"}, &ms)
	var kana string
	for _, m := range ms.Members {
		if m.Nick == "Kana" {
			kana = m.Session
		}
	}
	if kana == "" {
		t.Fatalf("Kana not added: %+v", ms)
	}

	var mu sync.Mutex
	var got []session.Notice
	a.s.ss.Watch(func(n session.Notice) {
		if n.Session == kana && n.Kind == session.NoticeMessage {
			mu.Lock()
			got = append(got, n)
			mu.Unlock()
		}
	})

	if code, _ := a.send("web", ch, api.Send{Text: "@Kana hello"}); code != 200 {
		t.Fatalf("send: %d", code)
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(got)
		mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(got) == 0 {
		t.Fatal("no NoticeMessage received across Link")
	}
	last := got[len(got)-1]
	if last.Before < 0 || last.After <= last.Before {
		t.Fatalf("cross-Link NoticeMessage bounds = [%d, %d), want valid range", last.Before, last.After)
	}
}
