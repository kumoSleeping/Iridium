package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/ident"
	"github.com/kumoSleeping/iridium/internal/satori"
	"github.com/kumoSleeping/iridium/internal/store"
)

func botTestPNG(c color.RGBA) []byte {
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for y := range 8 {
		for x := range 8 {
			img.Set(x, y, c)
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func TestBotOwnerCeilingAndRevocation(t *testing.T) {
	t.Parallel()
	l := start(t)

	// Create two groups A and B and a channel in each.
	wsA, err := l.s.st.AddWorkspace("A", l.work+"/a")
	if err != nil {
		t.Fatal(err)
	}
	wsB, err := l.s.st.AddWorkspace("B", l.work+"/b")
	if err != nil {
		t.Fatal(err)
	}
	chA := l.create(200, "web", api.NewSession{Agent: api.AgentClaude, Cwd: atHost(l.work)})
	chB := l.create(200, "web", api.NewSession{Agent: api.AgentClaude, Cwd: atHost(l.work)})
	chAOpen := l.create(200, "web", api.NewSession{Agent: api.AgentClaude, Cwd: atHost(l.work)})
	l.s.st.Assign(chA, wsA, true)
	l.s.st.Assign(chB, wsB, true)
	l.s.st.Assign(chAOpen, wsA, true)

	// Restricted user owning group A only.
	owner := l.addGuest("alice")
	if err := l.s.setHostAccess(owner, store.Access{Guilds: []int64{wsA}, Harness: []string{api.AllHarness}}); err != nil {
		t.Fatal(err)
	}

	// Ownerless legacy Bot: zero visibility and zero speak access even when explicitly named.
	legacy := l.newApp("legacy")
	if _, err := l.s.st.AddApprovedLogin(legacy.App.ID, "main", "legacy", time.Now()); err != nil {
		t.Fatal(err)
	}
	l.nameIn(chA, legacy.App.ID)
	if list := l.sessions(legacy.Token); len(list) != 0 {
		t.Fatalf("ownerless Bot sees channels: %+v", list)
	}
	if code, _ := l.send(legacy.Token, chA, api.Send{Text: "hi"}); code == 200 {
		t.Fatalf("ownerless Bot spoke in channel: %d", code)
	}

	// Owned Bot: explicitly named in A and B, and NOT named in chAOpen (which has "*").
	tok := l.newApp("helper")
	if _, err := l.s.st.AddApprovedLogin(tok.App.ID, "main", "helper", time.Now()); err != nil {
		t.Fatal(err)
	}
	l.setBotOwner(tok.App.ID, owner)
	botMember := l.s.loginID(tok.App.ID, "main")
	l.want(200, "web", "PUT", "/v1/internal/channels/"+chA+"/people", api.People{People: []string{l.s.self + "/*", botMember}}, nil)
	l.want(200, "web", "PUT", "/v1/internal/channels/"+chB+"/people", api.People{People: []string{l.s.self + "/*", botMember}}, nil)
	l.want(200, "web", "PUT", "/v1/internal/channels/"+chAOpen+"/people", api.People{People: []string{"*"}}, nil)

	// Even a legacy direct store.Host row for the Bot grants no admin/bash/all rights.
	if err := l.s.st.ChangeAccess(store.Host, botMember, "", &store.Access{Admin: true, Bash: true, All: true}); err != nil {
		t.Fatal(err)
	}
	if got := l.s.can(l.s.identity(tok.App.ID, "main", "helper"), store.Host); got.Admin || got.Bash || got.All {
		t.Fatalf("Bot retained host rights: %+v", got)
	}

	// Sees chA only (not chB outside owner's groups, not chAOpen with "*").
	list := l.sessions(tok.Token)
	if len(list) != 1 || list[0].ID != chA {
		t.Fatalf("Bot sees %+v, want only %s", list, chA)
	}
	if code, _ := l.send(tok.Token, chA, api.Send{Text: "hello A"}); code != 200 {
		t.Fatalf("Bot in chA: %d", code)
	}
	if code, _ := l.send(tok.Token, chB, api.Send{Text: "hello B"}); code == 200 {
		t.Fatalf("Bot spoke in chB outside owner group")
	}
	if code, _ := l.send(tok.Token, chAOpen, api.Send{Text: "hello open"}); code == 200 {
		t.Fatalf("Bot spoke in wildcard channel chAOpen")
	}

	// Verify multi-connection online status and single-source-of-truth avatar.
	ws1 := l.satoriDial(nil)
	ws1.send(satori.OpIdentify, satori.Identify{Token: tok.Token})
	var r1 satori.Ready
	if op, err := ws1.read(&r1); op != satori.OpReady || err != nil {
		t.Fatalf("ws1 READY: %d %v", op, err)
	}
	ws2 := l.satoriDial(nil)
	ws2.send(satori.OpIdentify, satori.Identify{Token: tok.Token})
	var r2 satori.Ready
	if op, err := ws2.read(&r2); op != satori.OpReady || err != nil {
		t.Fatalf("ws2 READY: %d %v", op, err)
	}
	appOnline := func(id string) int {
		for _, e := range l.s.gate().Access().Endpoints {
			if e.ID == id {
				return e.Online
			}
		}
		return 0
	}
	if n := appOnline(tok.App.ID); n != 2 {
		t.Fatalf("expected 2 connections online, got %d", n)
	}
	// Closing one leaves the Bot online.
	_ = ws1.c.CloseNow()
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if appOnline(tok.App.ID) == 1 {
			break
		}
	}
	if n := appOnline(tok.App.ID); n != 1 {
		t.Fatalf("expected 1 connection left online, got %d", n)
	}

	// Seed a stale login avatar override, then let the non-admin owner update the Bot's app profile.
	stale := botTestPNG(color.RGBA{R: 255, A: 255})
	if err := l.s.st.PutAvatar(l.s.loginAvatarKey(tok.App.ID, "main"), stale, "stale1"); err != nil {
		t.Fatal(err)
	}
	fresh := botTestPNG(color.RGBA{G: 200, B: 255, A: 255})
	jsonHdr := http.Header{"Content-Type": {"application/json"}}
	if code := l.doWith(l.s.webToken, "PUT", "/v1/internal/apps/"+tok.App.ID+"/profile", map[string]string{
		"avatar": "data:image/png;base64," + base64.StdEncoding.EncodeToString(fresh),
	}, nil, http.Header{"Content-Type": {"application/json"}, satori.HeaderUser: {owner}}); code != 200 {
		t.Fatalf("owner updating Bot profile: %d", code)
	}
	_ = jsonHdr
	ev := ws2.event(func(ev satori.Event) bool { return ev.Type == "login-updated" })
	if ev.Login == nil || ev.Login.User == nil || ev.Login.User.Avatar == "" {
		t.Fatalf("login-updated missing avatar: %+v", ev)
	}
	if _, _, exists, _ := l.s.st.Avatar(l.s.loginAvatarKey(tok.App.ID, "main")); exists {
		t.Fatalf("stale single-login avatar override was not cleared")
	}
	u, ok := (satoriBackend{l.s}).UserOf(botMember)
	if !ok || !u.IsBot || u.Avatar == "" {
		t.Fatalf("UserOf for local Bot = %+v %v, want IsBot=true and Avatar", u, ok)
	}
	_ = ws2.c.CloseNow()

	// Revoking owner's group access immediately strips Bot visibility and speaking.
	if err := l.s.setHostAccess(owner, store.Access{Harness: []string{api.AllHarness}}); err != nil {
		t.Fatal(err)
	}
	if list := l.sessions(tok.Token); len(list) != 0 {
		t.Fatalf("after owner lost group A, Bot still sees %+v", list)
	}
	if code, _ := l.send(tok.Token, chA, api.Send{Text: "after revoke"}); code == 200 {
		t.Fatalf("after owner lost group A, Bot still spoke")
	}
}

func TestCrossLinkBotIdentityAndEvents(t *testing.T) {
	t.Parallel()
	a, b := start(t), start(t)
	nodeA, chShared, _ := remoteRoom(t, a, b)
	// Create a second shared channel in the same group that the Bot is NOT added to.
	g, _ := a.s.guildOf(chShared)
	chOther := a.create(200, "web", api.NewSession{Agent: api.AgentClaude, Cwd: atHost(a.work)})
	a.s.st.Assign(chOther, g, true)

	// Give B's Bot an owner who has access to A's shared group, and give the Bot its own avatar.
	ownerB := b.s.meID()
	botTok := b.newApp("scout")
	if _, err := b.s.st.AddApprovedLogin(botTok.App.ID, "main", "scout", time.Now()); err != nil {
		t.Fatal(err)
	}
	b.setBotOwner(botTok.App.ID, ownerB)
	botImg := botTestPNG(color.RGBA{R: 40, G: 180, B: 90, A: 255})
	if code := b.doWith(b.s.webToken, "PUT", "/v1/internal/apps/"+botTok.App.ID+"/profile", map[string]string{
		"avatar": "data:image/png;base64," + base64.StdEncoding.EncodeToString(botImg),
	}, nil, http.Header{"Content-Type": {"application/json"}, satori.HeaderUser: {ownerB}}); code != 200 {
		t.Fatalf("set Bot avatar on B: %d", code)
	}
	// Give ownerB a distinctly different avatar so we verify the Bot never uses the owner's face.
	ownerImg := botTestPNG(color.RGBA{R: 250, G: 20, B: 20, A: 255})
	if code := b.doWith(b.s.webToken, "PUT", "/v1/internal/me/profile", map[string]string{
		"avatar": "data:image/png;base64," + base64.StdEncoding.EncodeToString(ownerImg),
	}, nil, http.Header{"Content-Type": {"application/json"}, satori.HeaderUser: {ownerB}}); code != 200 {
		t.Fatalf("set owner avatar on B: %d", code)
	}

	// Wait for B to observe A's shared channels.
	remoteCh := nodeA + "/" + chShared
	remoteOther := nodeA + "/" + chOther
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(30 * time.Millisecond) {
		rows := (satoriBackend{b.s}).RemoteChannels(context.Background(), satori.Caller{App: b.s.self, Login: ownerB}, false)
		if slices.ContainsFunc(rows, func(c satori.Channel) bool { return c.ID == remoteCh }) &&
			slices.ContainsFunc(rows, func(c satori.Channel) bool { return c.ID == remoteOther }) {
			break
		}
	}

	// Add B's local Bot to A's shared channel via B's forwarded PUT .../people.
	localBotMember := b.s.loginID(botTok.App.ID, "main")
	b.want(200, "web", "PUT", "/v1/internal/channels/"+url.PathEscape(remoteCh)+"/people", api.People{
		People: []string{a.s.self + "/*", b.s.self + "/*", localBotMember},
	}, nil)

	// On A, the Bot must be stored with Link-safe ID "bot:<app>.<login>" and listed in Bots, not Logins.
	wantLinkLogin := ident.BotLinkPrefix + botTok.App.ID + ".main"
	wantLinkMember := b.s.self + "/" + wantLinkLogin
	var msA api.ChannelMembers
	a.want(200, "web", "GET", "/v1/internal/channels/"+chShared+"/members", nil, &msA)
	if slices.ContainsFunc(msA.Logins, func(l api.ChannelLogin) bool { return l.Member == wantLinkMember }) {
		t.Fatalf("cross-Link Bot leaked into human Logins: %+v", msA.Logins)
	}
	if !slices.ContainsFunc(msA.Bots, func(x api.ChannelBot) bool { return x.Member == wantLinkMember }) {
		t.Fatalf("cross-Link Bot missing from A's Bots: %+v", msA.Bots)
	}

	// On B, GET .../members translates the Bot back to its local ID and live state.
	var msB api.ChannelMembers
	b.want(200, "web", "GET", "/v1/internal/channels/"+url.PathEscape(remoteCh)+"/members", nil, &msB)
	if !slices.ContainsFunc(msB.Bots, func(x api.ChannelBot) bool { return x.Member == localBotMember && x.Node == "" }) {
		t.Fatalf("B did not translate its cross-Link Bot back to local ID: %+v", msB.Bots)
	}

	// Connect B's Bot to Satori WS and send a message into A's shared channel.
	ws := b.satoriDial(nil)
	ws.send(satori.OpIdentify, satori.Identify{Token: botTok.Token})
	var ready satori.Ready
	if op, err := ws.read(&ready); op != satori.OpReady || err != nil {
		t.Fatalf("Bot READY: %d %v", op, err)
	}
	var sent []satori.Message
	b.wantSat(200, botTok.Token, "message.create", map[string]any{
		"channel_id": remoteCh,
		"content":    "hello across link",
	}, &sent)
	if len(sent) != 1 || sent[0].ID == "" {
		t.Fatalf("cross-Link Bot message.create: %+v", sent)
	}

	// Verify on A: message author is the Bot's independent identity (never the owner's), UserOf says IsBot=true,
	// and the Bot's Link login avatar bytes match botImg (not ownerImg).
	var page struct{ Data []satori.Message }
	a.wantSat(200, "web", "message.list", map[string]any{"channel_id": chShared}, &page)
	found := false
	for _, m := range page.Data {
		if strings.Contains(m.Content, "hello across link") {
			found = true
			if m.User == nil || m.User.ID != wantLinkMember || !m.User.IsBot {
				t.Fatalf("message user on A = %+v, want %s IsBot=true", m.User, wantLinkMember)
			}
		}
	}
	if !found {
		t.Fatalf("message missing on A: %+v", page.Data)
	}
	u, ok := (satoriBackend{a.s}).UserOf(wantLinkMember)
	if !ok || !u.IsBot || u.Avatar == "" {
		t.Fatalf("UserOf cross-Link Bot on A = %+v %v", u, ok)
	}
	wantBotImg, _ := b.s.gate().AvatarOf(botTok.App.ID)
	ownerNormImg, _ := b.s.gate().AvatarOf(ownerB)
	gotAvatar, _, exists, err := a.s.st.Avatar(a.s.loginAvatarKey(b.s.self, wantLinkLogin))
	if err != nil || !exists || !bytes.Equal(gotAvatar, wantBotImg) || bytes.Equal(gotAvatar, ownerNormImg) {
		t.Fatalf("Bot avatar on A did not match botImg (exists=%v err=%v len=%d want=%d)", exists, err, len(gotAvatar), len(wantBotImg))
	}

	// Verify Link Bot receives zero admin/bash/share rights on A even if its owner has full Link rights.
	lid, _ := a.s.links.Of(b.s.self)
	lk, _ := a.s.links.Get(lid)
	botGrant := a.s.linkGrant(lk, a.s.identity(b.s.self, wantLinkLogin, "scout"), true)
	if botGrant.Admin || botGrant.Bash || botGrant.ShareLink {
		t.Fatalf("cross-Link Bot received privileged grant on A: %+v", botGrant)
	}

	// A turn the Bot begins on A is the Bot's own, not its creator's: capped, no admin/bash/share.
	var ms api.ChannelMembers
	a.want(200, "web", "POST", "/v1/internal/channels/"+chShared+"/members", api.NewMember{Agent: api.AgentClaude}, &ms)
	agent, nick := ms.Members[len(ms.Members)-1].Session, ms.Members[len(ms.Members)-1].Nick
	b.wantSat(200, botTok.Token, "message.create", map[string]any{"channel_id": remoteCh, "content": "@" + nick + " hi"}, &sent)
	a.waitSaid("web", agent, `<at name="`+nick+`"/> hi`)
	a.idle(agent)
	o, ok := a.s.originOf(agent)
	if !ok || o.App != b.s.self || o.Login != wantLinkLogin {
		t.Fatalf("turn begun by the cross-Link Bot is %+v %v, want %s/%s", o, ok, b.s.self, wantLinkLogin)
	}
	if g := a.s.linkGrant(lk, o, true); g.Admin || g.Bash || g.ShareLink {
		t.Fatalf("the Bot's turn holds a privileged grant on A: %+v", g)
	}

	// Event filtering: message in chOther (not joined by Bot) must NOT reach Bot WS; message in chShared must.
	a.send("web", chOther, api.Send{Text: "secret other"})
	a.send("web", chShared, api.Send{Text: "public shared"})
	ev := ws.event(func(ev satori.Event) bool {
		if ev.Type == "message-created" && ev.Channel != nil && ev.Channel.ID == remoteOther {
			t.Fatalf("Bot received event from unjoined remote channel: %+v", ev)
		}
		return ev.Type == "message-created" && ev.Channel != nil && ev.Channel.ID == remoteCh && ev.Message != nil && strings.Contains(ev.Message.Content, "public shared")
	})
	if ev.Channel == nil || ev.Channel.ID != remoteCh {
		t.Fatalf("unexpected event: %+v", ev)
	}
	_ = ws.c.CloseNow()

	// B reads A's people with its own Bot by its local ID, members and bots alike: the page puts
	// back the people it read, less the Bot, to take it out.
	b.want(200, "web", "GET", "/v1/internal/channels/"+url.PathEscape(remoteCh)+"/members", nil, &msB)
	if !slices.ContainsFunc(msB.Members, func(m api.ChannelMember) bool { return m.Member == localBotMember }) ||
		slices.ContainsFunc(msB.Members, func(m api.ChannelMember) bool { return m.Member == wantLinkMember }) {
		t.Fatalf("B's members of A's channel name its Bot by the Link ID: %+v", msB.Members)
	}

	// Everyone on A does not cover the Bot: setting A's people to "*" takes it out, and B stops
	// showing A's channel to it.
	botHere := caller{Identity: b.s.identity(botTok.App.ID, "main", "scout")}
	appA, _, _ := b.s.remoteID(remoteCh)
	a.want(200, "web", "PUT", "/v1/internal/channels/"+chShared+"/people", api.People{People: []string{"*", wantLinkMember}}, nil)
	for end := time.Now().Add(5 * time.Second); !b.s.remoteVisible(botHere, appA, remoteCh); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("B does not show A's channel to its joined Bot")
		}
	}
	a.want(200, "web", "PUT", "/v1/internal/channels/"+chShared+"/people", api.People{People: []string{"*"}}, nil)
	for end := time.Now().Add(5 * time.Second); b.s.remoteVisible(botHere, appA, remoteCh); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("people set to everyone on A, B still shows A's channel to the Bot")
		}
	}
}

// A Bot's colour: made with one, from a decor card (its agentName, colour and picture, what the
// request says winning), changed by PUT …/color, gone with the Bot.
func TestBotColorAndDecor(t *testing.T) {
	t.Parallel()
	l := start(t)
	pic := botTestPNG(color.RGBA{R: 30, G: 90, B: 200, A: 255})
	var decor api.Role
	l.want(200, "web", "POST", "/v1/internal/roles", api.NewRole{Role: api.Role{
		Kind: api.RoleKindDecor, AgentName: "Kobayashi", Color: "blue",
		Avatar: "data:image/png;base64," + base64.StdEncoding.EncodeToString(pic),
	}}, &decor)

	var made api.Token
	l.want(200, "web", "POST", "/v1/internal/apps", api.NewApp{Decor: decor.ID}, &made)
	if made.App.Name != "Kobayashi" || made.App.Color != "blue" || made.App.Avatar == "" {
		t.Fatalf("Bot from a decor card: %+v", made.App)
	}
	if img, _ := l.s.gate().AvatarOf(made.App.ID); img == nil {
		t.Fatal("the decor card's picture was not given to the Bot")
	}

	var other api.Token
	l.want(200, "web", "POST", "/v1/internal/apps", api.NewApp{Name: "Tohru", Color: "red", Decor: decor.ID}, &other)
	if other.App.Name != "Tohru" || other.App.Color != "red" {
		t.Fatalf("name and colour said lose to the card's: %+v", other.App)
	}
	l.want(400, "web", "POST", "/v1/internal/apps", api.NewApp{Name: "Kanna", Color: "nope"}, nil)

	var app api.App
	l.want(200, "web", "PUT", "/v1/internal/apps/"+made.App.ID+"/color", api.AppColor{Color: "green"}, &app)
	if app.Color != "green" {
		t.Fatalf("colour changed: %+v", app)
	}
	var apps api.Apps
	l.want(200, "web", "GET", "/v1/internal/apps", nil, &apps)
	if i := slices.IndexFunc(apps.Apps, func(a api.App) bool { return a.ID == made.App.ID }); i < 0 || apps.Apps[i].Color != "green" {
		t.Fatalf("apps list colour: %+v", apps.Apps)
	}
	l.want(400, "web", "PUT", "/v1/internal/apps/"+made.App.ID+"/color", api.AppColor{Color: "nope"}, nil)
	var cleared api.App
	l.want(200, "web", "PUT", "/v1/internal/apps/"+made.App.ID+"/color", api.AppColor{}, &cleared)
	if cleared.Color != "" || l.s.st.Kept(appColorPrefix+made.App.ID) != "" {
		t.Fatalf("colour cleared: %+v", cleared)
	}

	l.want(200, "web", "DELETE", "/v1/internal/apps/"+other.App.ID, nil, nil)
	if v := l.s.st.Kept(appColorPrefix + other.App.ID); v != "" {
		t.Fatalf("a deleted Bot's colour is kept: %q", v)
	}
}
