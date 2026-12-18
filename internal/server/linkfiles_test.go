package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/config"
	"github.com/kumoSleeping/iridium/internal/gate"
	"github.com/kumoSleeping/iridium/internal/passthrough"
	"github.com/kumoSleeping/iridium/internal/place"
	"github.com/kumoSleeping/iridium/internal/remote/wire"
	"github.com/kumoSleeping/iridium/internal/satori"
	"github.com/kumoSleeping/iridium/internal/session"
	"github.com/kumoSleeping/iridium/internal/sessions"
	"github.com/kumoSleeping/iridium/internal/store"
)

func bindLogins(t *testing.T, provider *live, providerLogin string, client *live, clientLogin string) {
	t.Helper()
	if code := client.asLogin(client.s.webToken, clientLogin, "POST", "/v1/internal/binds", api.NewBind{There: provider.s.personID(providerLogin)}, nil); code != 200 {
		t.Fatalf("bind ask: %d", code)
	}
	var needs api.Needs
	if code := provider.asLogin(provider.s.webToken, providerLogin, "GET", "/v1/internal/needs", nil, &needs); code != 200 {
		t.Fatalf("bind needs: %d", code)
	}
	for _, n := range needs.Pending {
		if n.Kind == api.NeedLinkBind {
			if code := provider.asLogin(provider.s.webToken, providerLogin, "POST", "/v1/internal/needs/"+n.ID, api.NeedAnswer{Allow: true}, nil); code != 200 {
				t.Fatalf("bind allow: %d", code)
			}
			return
		}
	}
	t.Fatal("missing link_bind need")
}

func waitPairRefresh(t *testing.T, l *live) {
	t.Helper()
	l.s.pairPlacesSoon()
	for deadline := time.Now().Add(8 * time.Second); ; time.Sleep(15 * time.Millisecond) {
		l.s.pairPCs.mu.Lock()
		busy := l.s.pairPCs.busy
		l.s.pairPCs.mu.Unlock()
		if !busy {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("pairPlaces refresh timed out")
		}
	}
}

func startAgentTurnFor(t *testing.T, l *live, sid, login string) string {
	t.Helper()
	in := session.NewInputID()
	l.s.noteInput(sid, in, l.s.webWho(login, login))
	l.s.originNotice(session.Notice{Kind: session.NoticeTurnStart, Session: sid, Turn: "turn-" + in, Input: in})
	return "agent-in:" + sid
}

// A Link login with Bash can copy files to its host without sharing a group.
// Downgrading that login must take effect on the same connection.
func TestLinkHostFilesWithBash(t *testing.T) {
	t.Parallel()
	a, b := start(t), start(t)
	rm := pairLink(t, a, b)
	link, _ := a.s.links.Of(b.s.self)
	grant := grantPath("link:"+link, b.s.personID(b.s.meID()))
	a.want(200, "socket", "PUT", grant, api.MachineGrant{Admin: true, Bash: true}, nil)

	ch := b.create(200, "web", api.NewSession{Agent: api.AgentClaude, Cwd: atHost(b.work), Text: "first"})
	b.waitReply("web", ch, "ok: first")
	as := "agent-in:" + b.agentOf(ch)
	dst := filepath.Join(a.work, "Downloads")
	remote := place.Join(place.At("", b.s.nodeName(rm.App)), filepath.ToSlash(dst))
	list := "/v1/internal/files?path=" + url.QueryEscape(remote)
	req := api.Copy{To: remote}
	for _, name := range []string{"manual.docx", "source.docx"} {
		p := filepath.Join(b.work, name)
		if err := os.WriteFile(p, []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
		req.Sources = append(req.Sources, atHost(p))
	}
	var raw string
	if code := b.do(as, "POST", "/v1/internal/files/copy", req, &raw); code != 200 {
		t.Fatalf("copy: %d %s", code, raw)
	}
	for _, src := range req.Sources {
		name := filepath.Base(src)
		if got, err := os.ReadFile(filepath.Join(dst, name)); err != nil || string(got) != name {
			t.Fatalf("copy %s: %q %v (%s)", name, got, err, raw)
		}
	}
	b.want(200, as, "GET", list, nil, nil)
	a.want(200, "socket", "PUT", grant, api.MachineGrant{All: true}, nil)
	b.want(403, as, "GET", list, nil, nil)
}

// A node is a place (docs/node.md "目标"): B reads and writes what A shares of its files, the
// folders of the groups A's link shares, as "host@<A's name>:<path>", as files here are; nothing
// outside them, nothing at all while none is shared. A session B opens at A goes in a folder of them, never another.
func TestLinkFolders(t *testing.T) {
	t.Parallel()
	b, a := start(t), start(t)
	rm := pairLink(t, a, b)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	g, h := filepath.Join(a.work, "g"), filepath.Join(a.work, "h")
	for name, body := range map[string]string{"g/a.txt": "hello", "g/.env": "SECRET=1", "g/sub/b.txt": "b", "h/secret.txt": "no"} {
		p := filepath.Join(a.work, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	gid, err := a.s.st.AddWorkspace("g", g)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.s.st.AddWorkspace("h", h); err != nil {
		t.Fatal(err)
	}
	node, ok := b.s.gate().Endpoint(rm.App)
	if !ok || node.Name == "" {
		t.Fatalf("A at B: %+v", node)
	}
	atPlace := func(p string) string { return place.Join("host@"+node.Name, p) }
	at := func(p string) string { return url.QueryEscape(atPlace(p)) }

	// Without Admin on the Link, file access and explicit cwd are refused even when a folder group
	// is shared: shared folder groups govern channel visibility only (#112, #198, #208).
	b.want(403, "socket", "GET", "/v1/internal/files?path="+at(g), nil, nil)
	if _, err := rm.Open(ctx, sessions.Open{Login: "claude", New: &api.NewSession{Cwd: g}}); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Fatalf("opened without Admin: %v", err)
	}

	links := a.s.links.List()
	a.want(200, "socket", "PATCH", "/v1/internal/serverlinks/"+links[0].ID, api.ServerLinkPatch{Groups: &[]int64{gid}}, nil)
	b.want(403, "socket", "GET", "/v1/internal/files?path="+at(g), nil, nil)

	// Grant Admin on the Link: full host file access (both g and unshared h) and explicit cwd work.
	for _, who := range []string{b.s.personID(b.s.meID()), b.s.personID(gate.HostID)} {
		a.want(200, "socket", "PUT", grantPath("link:"+links[0].ID, who), api.MachineGrant{Admin: true}, nil)
	}

	// Listed, by its name, as a folder here is: names with a dot first too, written to, the path
	// said as it is asked again.
	var l api.DirListing
	b.want(200, "socket", "GET", "/v1/internal/files?path="+at(g), nil, &l)
	names := []string{}
	for _, e := range l.Entries {
		names = append(names, e.Name)
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{".env", "a.txt", "sub"}) || l.ReadOnly || l.Path != atPlace(filepath.ToSlash(g)) {
		t.Fatalf("listed: %+v", l)
	}
	var body string
	if code := b.do("web", "GET", "/v1/internal/web/files/content?path="+at(filepath.Join(g, "a.txt")), nil, &body); code != 200 || body != "hello" {
		t.Fatalf("read: %q", body)
	}
	if code := b.do("web", "GET", "/v1/internal/web/files/content?path="+at(filepath.Join(g, ".env")), nil, &body); code != 200 || body != "SECRET=1" {
		t.Fatalf("a dot name asked for in the file browser: %d %q", code, body)
	}
	// Copied here (ir cp /@ir/host@otae/<path> <here>), a dot name too; and there, in pieces past one call's.
	var raw string
	b.do("socket", "POST", "/v1/internal/files/copy", api.Copy{From: atPlace(filepath.Join(g, "a.txt")), To: atHost(filepath.Join(b.work, "a.txt"))}, &raw)
	if got, err := os.ReadFile(filepath.Join(b.work, "a.txt")); err != nil || string(got) != "hello" {
		t.Fatalf("copied: %q %v %s", got, err, raw)
	}
	b.do("socket", "POST", "/v1/internal/files/copy", api.Copy{From: atPlace(filepath.Join(g, ".env")), To: atHost(filepath.Join(b.work, ".env"))}, &raw)
	if got, err := os.ReadFile(filepath.Join(b.work, ".env")); err != nil || string(got) != "SECRET=1" {
		t.Fatalf("a dot name copied: %q %v %s", got, err, raw)
	}
	big := bytes.Repeat([]byte("0123456789abcdef"), (sessions.MaxFolderRead*2+100)/16)
	if err := os.WriteFile(filepath.Join(b.work, "big.bin"), big, 0o600); err != nil {
		t.Fatal(err)
	}
	b.do("socket", "POST", "/v1/internal/files/copy", api.Copy{From: atHost(filepath.Join(b.work, "big.bin")), To: atPlace(filepath.Join(g, "sub"))}, &raw)
	if got, err := os.ReadFile(filepath.Join(g, "sub", "big.bin")); err != nil || !bytes.Equal(got, big) {
		t.Fatalf("copied there: %d bytes %v %s", len(got), err, raw)
	}
	// Never over a file there.
	b.do("socket", "POST", "/v1/internal/files/copy", api.Copy{From: atHost(filepath.Join(b.work, "big.bin")), To: atPlace(filepath.Join(g, "a.txt"))}, &raw)
	if got, _ := os.ReadFile(filepath.Join(g, "a.txt")); string(got) != "hello" {
		t.Fatalf("written over: %s", raw)
	}
	// A folder made there.
	b.want(200, "socket", "POST", "/v1/internal/folders", api.NewFolder{Path: atPlace(g), Name: "x"}, nil)
	if st, err := os.Stat(filepath.Join(g, "x")); err != nil || !st.IsDir() {
		t.Fatalf("not made at A: %v", err)
	}
	b.want(409, "socket", "POST", "/v1/internal/folders", api.NewFolder{Path: atPlace(g), Name: "x"}, nil)
	// The picker's subfolders.
	var fs api.Folders
	b.want(200, "socket", "GET", "/v1/internal/folders?path="+at(g), nil, &fs)
	if !slices.Equal(fs.Folders, []string{"sub", "x"}) {
		t.Fatalf("folders: %+v", fs)
	}
	// Admin also reaches unshared folder h (files-only scoping is gone; #198, #208).
	b.want(200, "web", "GET", "/v1/internal/web/files/content?path="+at(filepath.Join(h, "secret.txt")), nil, nil)
	// Added to a channel at B by a place at A: A's agent, in that folder.
	ch := b.create(200, "web", api.NewSession{Cwd: atHost(b.work)})
	var ms api.ChannelMembers
	b.want(200, "web", "POST", "/v1/internal/channels/"+ch+"/members", api.NewMember{Agent: api.AgentClaude, Cwd: atPlace(filepath.Join(g, "sub"))}, &ms)
	i := slices.IndexFunc(ms.Members, func(m api.ChannelMember) bool { return m.Node == rm.App })
	if i < 0 {
		t.Fatalf("members: %+v", ms.Members)
	}
	st, err := a.s.ss.State(ms.Members[i].Session)
	if err != nil || st.Cwd != filepath.Join(g, "sub") {
		t.Fatalf("at A: %+v %v", st, err)
	}
	// A folder at another place is no folder of A's.
	b.want(400, "web", "POST", "/v1/internal/channels/"+ch+"/members", api.NewMember{Node: rm.App, Agent: api.AgentClaude, Cwd: atHost(g)}, nil)
}

// A group whose folder is at a computer of A's is shared as one here is: B reaches it through that
// computer, as "<the computer's name>@<A's name>:<path>" (A writes it with its own name, B with
// its name for A), read and written as files here are, nothing outside it; no session of B's
// opens in it (an agent runs on A's own).
func TestLinkComputerFolders(t *testing.T) {
	t.Parallel()
	g, b := startBox(t), start(t)
	a := g.l
	g.computer()
	box := a.s.computerName(g.id)
	rm := pairLink(t, a, b)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	proj := filepath.Join(g.root, "proj")
	for name, body := range map[string]string{"proj/a.txt": "hello", "proj/.env": "SECRET=1", "c.txt": "no"} {
		p := filepath.Join(g.root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	gid, err := a.s.st.AddWorkspace("boxed", place.Key(place.Place{App: g.id, Path: filepath.ToSlash(proj)}))
	if err != nil {
		t.Fatal(err)
	}
	links := a.s.links.List()
	a.want(200, "socket", "PATCH", "/v1/internal/serverlinks/"+links[0].ID, api.ServerLinkPatch{Groups: &[]int64{gid}}, nil)
	node, _ := b.s.gate().Endpoint(rm.App)
	there := place.Join(place.At(box, a.s.ownName()), filepath.ToSlash(proj))
	boxAt := place.At(box, node.Name)
	here := place.Join(boxAt, filepath.ToSlash(proj))
	at := func(p string) string { return url.QueryEscape(here + p) }

	// Sharing a folder group on a personal computer never grants another node access to that
	// computer (#112, #198, #208); only its owner (or a login granted/bound to it) can access it.
	b.want(403, "web", "GET", "/v1/internal/web/files?path="+url.QueryEscape(place.Join(boxAt, "")), nil, nil)
	b.want(403, "socket", "GET", "/v1/internal/files?path="+at(""), nil, nil)
	// Granting b's owner access to the computer via the bound pair enables file access.
	if _, err := a.s.gate().SetOwner(g.id, a.s.meID()); err != nil {
		t.Fatal(err)
	}
	if err := a.s.st.ChangeAccess(g.id, "", a.s.personID(a.s.meID()), nil); err != nil {
		t.Fatal(err)
	}
	if err := a.s.st.ChangeAccess("link:"+links[0].ID, b.s.personID(b.s.meID()), "", &store.Access{Admin: true}); err != nil {
		t.Fatal(err)
	}
	if err := a.s.st.PutBind(store.Bind{Here: a.s.personID(a.s.meID()), There: b.s.personID(b.s.meID()), Peer: b.s.self, State: store.BindBound}); err != nil {
		t.Fatal(err)
	}
	var body string
	if code := b.do("web", "GET", "/v1/internal/web/files/content?path="+at("/a.txt"), nil, &body); code != 200 || body != "hello" {
		t.Fatalf("read after bind: %d %q", code, body)
	}
	var raw string
	// No session there.
	if _, err := rm.Open(ctx, sessions.Open{Login: "claude", New: &api.NewSession{Cwd: there}}); err == nil {
		t.Fatalf("opened at the computer")
	}
	// Nor a member added at B there: the place goes to A as written, and A's answer comes back.
	ch := b.create(200, "web", api.NewSession{Cwd: atHost(b.work)})
	if code := b.do("web", "POST", "/v1/internal/channels/"+ch+"/members", api.NewMember{Agent: api.AgentClaude, Cwd: here}, &raw); code != 400 || !strings.Contains(raw, "a folder at a computer here") {
		t.Fatalf("member at the computer: %d %s", code, raw)
	}
}

// Stage 4 (#22 category 1 & capability check):
// Cross-Link ~/Downloads multi-file copy, list, file tool read/edit, web browser, folder mkdir,
// 403 refusal never becoming {missing: true}, and older-peer Hello.Gives refusal ("对方版本过旧").
func TestLinkHTTPFilesHomeOlderPeerAndToolRefusal(t *testing.T) {
	aHome := t.TempDir()
	if err := os.Mkdir(filepath.Join(aHome, "Downloads"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", aHome)

	a, b := start(t), start(t)
	rm, aAtB := pairBoth(t, a, b)
	hostA := place.At("", b.s.nodeName(aAtB))

	ownerB := b.s.meID()
	asAgentB := startAgentTurnFor(t, b, "sid-b-home", ownerB)

	src1 := filepath.Join(b.work, "设计说明书.docx")
	src2 := filepath.Join(b.work, "鉴别材料.pdf")
	if err := os.WriteFile(src1, []byte("doc-1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(src2, []byte("pdf-2"), 0o600); err != nil {
		t.Fatal(err)
	}

	destRel := "~/Downloads/GEO软著申请材料"
	destPlace := place.Join(hostA, destRel)
	var raw string
	if code := b.do(asAgentB, "POST", "/v1/internal/files/copy", api.Copy{
		Sources: []string{atHost(src1), atHost(src2)},
		To:      destPlace + "/",
	}, &raw); code != 200 {
		t.Fatalf("multi-file copy to ~/Downloads: %d %s", code, raw)
	}
	for name, want := range map[string]string{"设计说明书.docx": "doc-1", "鉴别材料.pdf": "pdf-2"} {
		got, err := os.ReadFile(filepath.Join(aHome, "Downloads", "GEO软著申请材料", name))
		if err != nil || string(got) != want {
			t.Fatalf("copied %s: %q %v (%s)", name, got, err, raw)
		}
	}

	var listing api.DirListing
	b.want(200, asAgentB, "GET", "/v1/internal/files?path="+url.QueryEscape(destPlace), nil, &listing)
	if len(listing.Entries) != 2 {
		t.Fatalf("expected 2 entries in ~/Downloads subdir, got %+v", listing)
	}

	// Read and edit through POST /v1/internal/files/tool.
	docPlace := destPlace + "/设计说明书.docx"
	var rep passthrough.FileReply
	b.want(200, asAgentB, "POST", "/v1/internal/files/tool", passthrough.FileRequest{Path: docPlace}, &rep)
	if rep.Missing || string(rep.Data) != "doc-1" {
		t.Fatalf("files/tool read: %+v", rep)
	}
	b.want(200, asAgentB, "POST", "/v1/internal/files/tool", passthrough.FileRequest{
		Path: docPlace,
		Base: passthrough.Hash(rep.Data),
		Data: []byte("doc-1-edited"),
	}, nil)
	if got, err := os.ReadFile(filepath.Join(aHome, "Downloads", "GEO软著申请材料", "设计说明书.docx")); err != nil || string(got) != "doc-1-edited" {
		t.Fatalf("files/tool edit on disk: %q %v", got, err)
	}

	// Downgrade ownerB on A's Link to All:true with zero shared folders: refusal must be 403,
	// NEVER 200 {missing: true} or 422.
	linkID, _ := a.s.links.Of(b.s.self)
	grant := grantPath("link:"+linkID, b.s.personID(ownerB))
	a.want(200, "socket", "PUT", grant, api.MachineGrant{All: true}, nil)

	var toolRaw string
	if code := b.do(asAgentB, "POST", "/v1/internal/files/tool", passthrough.FileRequest{Path: docPlace}, &toolRaw); code != 403 {
		t.Fatalf("refused files/tool must return 403 (not missing:true), got %d %s", code, toolRaw)
	}
	b.want(403, asAgentB, "GET", "/v1/internal/files?path="+url.QueryEscape(destPlace), nil, nil)

	// Older peer without GivesHTTPFiles must report "对方版本过旧".
	a.s.links.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	old := oldQuotaPeer{t: t, in: make(chan sessions.Msg, 1), ready: make(chan struct{})}
	old.in <- sessions.Msg{Hello: &sessions.Hello{
		Node:    a.s.self,
		Wire:    sessions.WireNow,
		Methods: []string{"PeerUsage"},
		Gives:   []string{sessions.TakesIr, sessions.GivesChannelUsage},
	}}
	done := make(chan error, 1)
	go func() { done <- rm.Attach(ctx, old) }()
	select {
	case <-old.ready:
	case err := <-done:
		t.Fatalf("attach old peer: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	var oldErr string
	if code := b.do(asAgentB, "GET", "/v1/internal/files?path="+url.QueryEscape(destPlace), nil, &oldErr); code != 409 || !strings.Contains(oldErr, "对方版本过旧") {
		t.Fatalf("older peer without GivesHTTPFiles: got %d %s, want 409 containing 对方版本过旧", code, oldErr)
	}
	cancel()
	<-done
}

// Stage 4 (#22 categories 2 & 5):
// Bound-account personal computers across multiple peers (alpha@A and bravo@C) have full parity
// across ls, files/tool read/edit, cp pull/push/cross-peer, web/files, and folders without any
// Link shared folder groups; unbound users get 403 (never missing:true).
func TestLinkBoundComputerAndMultiPeerFiles(t *testing.T) {
	t.Parallel()
	boxA := startBoxNamed(t, "alpha")
	boxA.computer()
	a := boxA.l
	a.mine(boxA.id)
	alphaRoot := boxA.root

	boxC := startBoxNamed(t, "bravo")
	boxC.computer()
	cNode := boxC.l
	cNode.mine(boxC.id)
	bravoRoot := boxC.root

	b := start(t)

	if err := os.WriteFile(filepath.Join(alphaRoot, "alpha.txt"), []byte("from-alpha"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bravoRoot, "bravo.txt"), []byte("from-bravo"), 0o600); err != nil {
		t.Fatal(err)
	}

	pairBoth(t, b, a)
	aAtB := a.s.self
	_, cAtB := pairBoth(t, cNode, b)

	ownerA, ownerB, ownerC := a.s.meID(), b.s.meID(), cNode.s.meID()
	otherB := b.addPanel("other-b")

	// Downgrade Link grants on A and C to User (All:true, no Bash, zero shared workspace groups)
	// so bound computer access relies strictly on account binding + Server.uses.
	linkAB, _ := a.s.links.Of(b.s.self)
	a.want(200, "socket", "PUT", grantPath("link:"+linkAB, b.s.personID(ownerB)), api.MachineGrant{All: true}, nil)
	linkCB, _ := cNode.s.links.Of(b.s.self)
	cNode.want(200, "socket", "PUT", grantPath("link:"+linkCB, b.s.personID(ownerB)), api.MachineGrant{All: true}, nil)

	bindLogins(t, a, ownerA, b, ownerB)
	bindLogins(t, cNode, ownerC, b, ownerB)
	waitPairRefresh(t, b)

	alphaAtB := place.At("alpha", b.s.nodeName(aAtB))
	bravoAtB := place.At("bravo", b.s.nodeName(cAtB))

	asOwnerAgentB := startAgentTurnFor(t, b, "sid-bound-b", ownerB)
	asOtherAgentB := startAgentTurnFor(t, b, "sid-unbound-b", otherB)

	for _, tc := range []struct {
		prefix string
		root   string
		seed   string
		want   string
	}{
		{alphaAtB, alphaRoot, "alpha.txt", "from-alpha"},
		{bravoAtB, bravoRoot, "bravo.txt", "from-bravo"},
	} {
		dirPlace := place.Join(tc.prefix, filepath.ToSlash(tc.root))
		filePlace := place.Join(tc.prefix, filepath.ToSlash(filepath.Join(tc.root, tc.seed)))

		var l api.DirListing
		b.want(200, asOwnerAgentB, "GET", "/v1/internal/files?path="+url.QueryEscape(dirPlace), nil, &l)

		var rep passthrough.FileReply
		b.want(200, asOwnerAgentB, "POST", "/v1/internal/files/tool", passthrough.FileRequest{Path: filePlace}, &rep)
		if string(rep.Data) != tc.want {
			t.Fatalf("%s files/tool read: %q, want %q", tc.prefix, rep.Data, tc.want)
		}

		// Web browser & folder picker as ownerB in person.
		var bl api.DirListing
		if code := b.asLogin(b.s.webToken, ownerB, "GET", "/v1/internal/web/files?path="+url.QueryEscape(dirPlace), nil, &bl); code != 200 {
			t.Fatalf("%s web/files: %d", tc.prefix, code)
		}
		if code := b.asLogin(b.s.webToken, ownerB, "POST", "/v1/internal/folders", api.NewFolder{Path: dirPlace, Name: "sub"}, nil); code != 200 {
			t.Fatalf("%s mkdir via folders: %d", tc.prefix, code)
		}
		if st, err := os.Stat(filepath.Join(tc.root, "sub")); err != nil || !st.IsDir() {
			t.Fatalf("%s subdir not created: %v", tc.prefix, err)
		}

		// Unbound user otherB gets 403 across all routes (never missing:true).
		var deniedRaw string
		if code := b.do(asOtherAgentB, "POST", "/v1/internal/files/tool", passthrough.FileRequest{Path: filePlace}, &deniedRaw); code != 403 {
			t.Fatalf("%s unbound files/tool: %d %s, want 403", tc.prefix, code, deniedRaw)
		}
		b.want(403, asOtherAgentB, "GET", "/v1/internal/files?path="+url.QueryEscape(dirPlace), nil, nil)
	}

	// Direct cross-peer copy from alpha@A to bravo@C through B!
	var copyRaw string
	if code := b.do(asOwnerAgentB, "POST", "/v1/internal/files/copy", api.Copy{
		From: place.Join(alphaAtB, filepath.ToSlash(filepath.Join(alphaRoot, "alpha.txt"))),
		To:   place.Join(bravoAtB, filepath.ToSlash(filepath.Join(bravoRoot, "from-alpha.txt"))),
	}, &copyRaw); code != 200 {
		t.Fatalf("alpha@A -> bravo@C copy: %d %s", code, copyRaw)
	}
	if got, err := os.ReadFile(filepath.Join(bravoRoot, "from-alpha.txt")); err != nil || string(got) != "from-alpha" {
		t.Fatalf("alpha@A -> bravo@C file: %q %v", got, err)
	}
}

// Stage 4 (#22 categories 3 & 6):
// Link guest roles (Bash vs files-only User vs empty User), mid-transfer cross-Link revocation
// leaving zero file on the destination peer, and 1-hop vs 3rd-hop visiting Link turn enforcement.
func TestLinkRolesMidTransferRevocationAndHops(t *testing.T) {
	t.Parallel()

	ready := make(chan struct{})
	resume := make(chan struct{})
	var once, closeOnce sync.Once
	unpause := func() { closeOnce.Do(func() { close(resume) }) }
	defer unpause()

	b := startWith(t, func(s *Server, _ config.Config, _ string) {
		s.copies.Piece = func(done int64) {
			if done >= wire.MaxRead {
				once.Do(func() {
					close(ready)
					<-resume
				})
			}
		}
	})
	a, cNode := start(t), start(t)

	_, bAtA := pairBoth(t, b, a)
	aAtB := a.s.self
	_, cAtB := pairBoth(t, cNode, b)

	sharedDir := filepath.Join(a.work, "shared")
	privateDir := filepath.Join(a.work, "private")
	for _, d := range []string{sharedDir, privateDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(sharedDir, "in.txt"), []byte("shared-ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(privateDir, "out.txt"), []byte("private-no"), 0o600); err != nil {
		t.Fatal(err)
	}
	gid, err := a.s.st.AddWorkspace("shared", sharedDir)
	if err != nil {
		t.Fatal(err)
	}
	linkAB, _ := a.s.links.Of(b.s.self)
	a.want(200, "socket", "PATCH", "/v1/internal/serverlinks/"+linkAB, api.ServerLinkPatch{Groups: &[]int64{gid}}, nil)

	guestBashB := b.addGuest("guest-bash")
	guestFilesB := b.addGuest("guest-files")
	guestNoneB := b.addGuest("guest-none")
	a.want(200, "socket", "PUT", grantPath("link:"+linkAB, b.s.personID(guestBashB)), api.MachineGrant{Admin: true, Bash: true, All: true}, nil)
	a.want(200, "socket", "PUT", grantPath("link:"+linkAB, b.s.personID(guestFilesB)), api.MachineGrant{All: true}, nil)

	asBashAgent := startAgentTurnFor(t, b, "sid-g-bash", guestBashB)
	asFilesAgent := startAgentTurnFor(t, b, "sid-g-files", guestFilesB)
	asNoneAgent := startAgentTurnFor(t, b, "sid-g-none", guestNoneB)

	hostA := place.At("", b.s.nodeName(aAtB))
	inPlace := place.Join(hostA, filepath.ToSlash(filepath.Join(sharedDir, "in.txt")))
	outPlace := place.Join(hostA, filepath.ToSlash(filepath.Join(privateDir, "out.txt")))

	// Guest with Link Bash reads both shared and private paths on host@A.
	b.want(200, asBashAgent, "POST", "/v1/internal/files/tool", passthrough.FileRequest{Path: outPlace}, nil)
	// Guest with Link User (no Admin) gets 403 on both sharedDir and privateDir (no files-only; #198, #208).
	b.want(403, asFilesAgent, "POST", "/v1/internal/files/tool", passthrough.FileRequest{Path: inPlace}, nil)
	b.want(403, asFilesAgent, "POST", "/v1/internal/files/tool", passthrough.FileRequest{Path: outPlace}, nil)
	// Guest with no Link grant gets 403 on both.
	b.want(403, asNoneAgent, "POST", "/v1/internal/files/tool", passthrough.FileRequest{Path: inPlace}, nil)

	// Cross-Link mid-transfer revocation: stream a multi-chunk file to privateDir on host@A as
	// guestBashB's agent, downgrade guestBashB to User mid-stream, and verify no file is committed.
	bigSrc := filepath.Join(b.work, "cross-src.bin")
	bigData := bytes.Repeat([]byte("revokecheck!"), (2*wire.MaxRead)/12+17)
	if err := os.WriteFile(bigSrc, bigData, 0o600); err != nil {
		t.Fatal(err)
	}
	// Grant guestBashB local host Bash on B only for reading bigSrc, OR read from sharedDir? Give
	// ownerB the streaming test so B's local source stays valid while A's Link grant is revoked!
	ownerB := b.s.meID()
	asOwnerB := startAgentTurnFor(t, b, "sid-owner-stream", ownerB)
	dstOnA := filepath.Join(privateDir, "cross-revoked.bin")
	doneCh := make(chan string, 1)
	go func() {
		var raw string
		b.do(asOwnerB, "POST", "/v1/internal/files/copy", api.Copy{
			From: atHost(bigSrc),
			To:   place.Join(hostA, filepath.ToSlash(dstOnA)),
		}, &raw)
		doneCh <- raw
	}()

	select {
	case <-ready:
	case raw := <-doneCh:
		t.Fatalf("cross-Link copy finished before pause: %s", raw)
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for first cross-Link chunk")
	}

	// Revoke ownerB's Bash on A's Link mid-transfer (downgrade to User: privateDir is outside sharedDir).
	a.want(200, "socket", "PUT", grantPath("link:"+linkAB, b.s.personID(ownerB)), api.MachineGrant{All: true}, nil)
	unpause()

	var streamRaw string
	select {
	case streamRaw = <-doneCh:
	case <-time.After(10 * time.Second):
		t.Fatal("cross-Link copy did not terminate after revocation")
	}
	var last api.CopyProgress
	for _, line := range strings.Split(strings.TrimSpace(streamRaw), "\n") {
		_ = json.Unmarshal([]byte(line), &last)
	}
	if last.Error == "" {
		t.Fatalf("expected revocation error in copy stream, got: %s", streamRaw)
	}
	if _, err := os.Stat(dstOnA); err == nil {
		t.Fatal("destination file on peer A was committed despite mid-transfer Link revocation")
	}

	// Category 6: Visiting Link turn on B (woken by A's owner over shared room):
	// 1 hop back to host@A succeeds (200), 3rd hop to host@C is refused with errThirdHop (403).
	gb, err := b.s.st.AddWorkspace("b-room", b.work)
	if err != nil {
		t.Fatal(err)
	}
	var room satori.Channel
	b.wantSat(200, "web", "channel.create", map[string]any{"data": map[string]any{"name": "visit"}, "_data": map[string]any{"cwd": atHost(b.work)}}, &room)
	b.s.st.Assign(room.ID, gb, true)
	linkBA, _ := b.s.links.Of(a.s.self)
	b.want(200, "socket", "PATCH", "/v1/internal/serverlinks/"+linkBA, api.ServerLinkPatch{Groups: &[]int64{gb}}, nil)
	var ms api.ChannelMembers
	b.want(200, "web", "POST", "/v1/internal/channels/"+room.ID+"/members", api.NewMember{Agent: api.AgentClaude, Nick: "Visitor"}, &ms)
	idx := slices.IndexFunc(ms.Members, func(m api.ChannelMember) bool { return m.Shown == "Visitor" })
	if idx < 0 {
		t.Fatalf("visitor not in members: %+v", ms.Members)
	}
	visitorSID := ms.Members[idx].Session
	a.wantSat(200, "web", "message.create", map[string]any{"channel_id": bAtA + "/" + room.ID, "content": "@Visitor HOLD"}, nil)
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if o, ok := b.s.actsAs(visitorSID); ok && o.App == a.s.self && o.Login == a.s.meID() {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("visitor turn at B never became A's owner's")
		}
	}
	b.want(200, "agent-in:"+visitorSID, "GET", "/v1/internal/files?path="+url.QueryEscape(place.Join(hostA, filepath.ToSlash(sharedDir))), nil, nil)
	// 3-node hop A -> B -> C is allowed; when A's owner is not bound/granted on C, C itself refuses (403).
	hostC := place.At("", b.s.nodeName(cAtB))
	var hopRaw string
	if code := b.do("agent-in:"+visitorSID, "GET", "/v1/internal/files?path="+url.QueryEscape(place.Join(hostC, filepath.ToSlash(cNode.work))), nil, &hopRaw); code != 403 {
		t.Fatalf("ungranted 3-node file list to C: got %d %s, want 403", code, hopRaw)
	}
}
