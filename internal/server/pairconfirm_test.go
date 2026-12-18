package server

import (
	"strings"
	"testing"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/store"
)

func TestPrivateLinkPair(t *testing.T) {
	for _, tc := range []struct {
		name                             string
		back, admin, inbox, share, later bool
	}{
		{name: "OneWay"},
		{name: "Immediate", back: true, admin: true, inbox: true, share: true},
		{name: "InboxDecline", back: true, admin: true, inbox: true},
		{name: "Requested", back: true},
		{name: "PrivateDecline", back: true, admin: true},
		{name: "PrivateAccept", back: true, admin: true, share: true},
		{name: "PrivateLater", back: true, admin: true, later: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, b := start(t), start(t)
			a.s.linkOrigin = a.base
			source := a.addPanel("sender")
			other := a.addPanel("other")
			// Offering claude: ShareLink, given by the Master.
			if err := a.s.st.ChangeAccess(store.Host, a.s.personID(source), "", &store.Access{Admin: true, Bash: true, Harness: []string{"*"}, ShareLink: true}); err != nil {
				t.Fatal(err)
			}
			receiver := b.addGuest("reader")
			if tc.admin {
				receiver = b.addPanel("approver")
				if err := b.s.st.ChangeAccess(store.Host, b.s.personID(receiver), "", &store.Access{Admin: true, Bash: true, Harness: []string{"*"}, ShareLink: true}); err != nil {
					t.Fatal(err)
				}
			}
			req := api.NewServerLink{V: 2, Name: "Destination", URL: b.base, As: "Source", Offered: []api.ServerLinkOffer{{Agent: api.AgentClaude}}}
			if tc.back {
				req.Back = &api.LinkScope{All: true}
			}
			var made api.ServerLink
			if code := a.asLogin(a.s.webToken, source, "POST", "/v1/internal/serverlinks", req, &made); code != 200 {
				t.Fatalf("start: %d", code)
			}
			read := func(login string) api.ServerLink {
				var list []api.ServerLink
				if code := a.asLogin(a.s.webToken, login, "GET", "/v1/internal/serverlinks", nil, &list); code != 200 || len(list) != 1 {
					t.Fatalf("links: %d", code)
				}
				return list[0]
			}
			until := time.Now().Add(15 * time.Second)
			for made.Confirm == "" {
				if time.Now().After(until) || made.Pairing == "refused" {
					t.Fatalf("no confirmation: %s %s", made.Pairing, made.Error)
				}
				made = read(source)
				time.Sleep(20 * time.Millisecond)
			}
			if x := read(other); x.Code != "" || x.Confirm != "" {
				t.Fatal("other admin saw private code")
			}
			if !strings.HasPrefix(made.Confirm, b.base+"/_ir/link?code=") || made.Code == "" {
				t.Fatal("expected a private confirmation")
			}
			var inbox api.Needs
			if code := b.asLogin(b.s.webToken, receiver, "GET", "/v1/internal/needs", nil, &inbox); code != 200 || (len(inbox.Pending) == 1) != tc.admin {
				t.Fatalf("incoming Link visibility: %d, %d pending", code, len(inbox.Pending))
			}
			if tc.admin && (inbox.Pending[0].Kind != api.NeedLinkConfirm || inbox.Pending[0].Code != "" || inbox.Pending[0].Asker != a.s.personID(source) || inbox.Pending[0].Pair == nil || inbox.Pending[0].Pair.Login == nil || inbox.Pending[0].Pair.Login.Name != "sender") {
				t.Fatalf("expected incoming Link without private code and with sender name: %+v", inbox.Pending[0])
			}
			var preview api.LinkConfirmation
			path := "/v1/internal/link/confirm"
			if code := b.asLogin(b.s.webToken, receiver, "GET", path+"?code="+made.Code, nil, &preview); code != 200 || preview.By.ID != a.s.personID(source) || preview.Admin != tc.admin {
				t.Fatalf("preview: %d", code)
			}
			answer := api.ConfirmLink{Code: made.Code, Later: tc.later}
			if tc.share && !tc.inbox {
				answer.Back = &api.LinkScope{}
			}
			if !tc.back {
				// The desktop supplies an origin when it has one. A receiving
				// admin still cannot turn the pairing into a return grant.
				admin := b.addPanel("admin")
				if code := b.asLogin(b.s.webToken, admin, "POST", path, api.ConfirmLink{Code: made.Code, Back: &api.LinkScope{All: true}}, nil); code != 403 {
					t.Fatalf("unsolicited return share: %d", code)
				}
			}
			if tc.inbox {
				approval := api.NeedAnswer{Allow: true}
				if tc.share {
					approval.Offered = []api.ServerLinkOffer{{Agent: api.AgentClaude}}
				}
				var result api.NeedReply
				if code := b.asLogin(b.s.webToken, receiver, "POST", "/v1/internal/needs/"+inbox.Pending[0].ID, approval, &result); code != 200 || result.State != "allowed" {
					t.Fatalf("inbox approval: %d %s", code, result.State)
				}
			} else if code := b.asLogin(b.s.webToken, receiver, "POST", path, answer, nil); code != 200 {
				t.Fatalf("confirm: %d", code)
			}
			if len(b.s.asks.pending().Pending) != 0 {
				t.Fatal("answered Link still pending")
			}
			if code := b.asLogin(b.s.webToken, receiver, "POST", path, answer, nil); code != 422 {
				t.Fatalf("replay: %d", code)
			}
			for {
				l, ok := b.s.links.ByApp(a.s.self)
				if ok {
					fwd, err := a.s.st.AccessList("link:" + made.ID)
					got := fwd.Users[b.s.personID(receiver)]
					if err != nil || len(fwd.Users) != 1 || !got.All || !got.Admin || !got.Bash {
						t.Fatalf("confirmer should receive Member: %+v err=%v", fwd, err)
					}
					a.want(400, "socket", "PUT", "/v1/internal/machines/link:"+made.ID+"/master", api.SetMaster{Who: b.s.personID(receiver)}, nil)
					pending := tc.back && (!tc.admin || tc.later)
					if !tc.share {
						if l.On || !l.ReceiveOnly {
							t.Fatal("unapproved return")
						}
						ret, err := b.s.st.AccessList("link:" + l.ID)
						if _, granted := ret.Users[a.s.personID(source)]; err != nil || granted {
							t.Fatalf("unexpected return grant: %v", err)
						}
						var links []api.ServerLink
						b.want(200, "socket", "GET", "/v1/internal/serverlinks", nil, &links)
						if len(links) != 0 {
							t.Fatal("incoming transport listed as outgoing")
						}
						b.want(422, "socket", "PATCH", "/v1/internal/serverlinks/"+l.ID, api.ServerLinkPatch{On: ptr(true)}, nil)
						b.want(422, "socket", "POST", "/v1/internal/serverlinks/"+l.ID+"/pair", nil, nil)
						b.want(400, "socket", "PUT", "/v1/internal/machines/link:"+l.ID+"/master", api.SetMaster{Who: a.s.personID(source)}, nil)
					}
					ns := b.s.asks.pending().Pending
					if !pending && len(ns) != 0 {
						t.Fatal("unexpected pending return request")
					}
					if pending {
						if len(ns) != 1 || ns[0].ReturnLink != l.ID || ns[0].ReturnScope == nil || !ns[0].ReturnScope.All {
							t.Fatal("missing return request")
						}
						b.want(200, "socket", "POST", "/v1/internal/needs/"+ns[0].ID, api.NeedAnswer{Allow: true, All: true}, nil)
						l, _ = b.s.links.Get(l.ID)
					}
					if tc.share || pending {
						if !l.On || l.All != pending {
							t.Fatal("wrong return scope")
						}
						ret, err := b.s.st.AccessList("link:" + l.ID)
						rg := ret.Users[a.s.personID(source)]
						if err != nil || !rg.All || !rg.Admin || !rg.Bash {
							t.Fatalf("return Link grant = %+v, want Member err=%v", ret, err)
						}
					}
					break
				}
				if time.Now().After(until) {
					x := read(source)
					t.Fatalf("no peer: %s %s", x.Pairing, x.Error)
				}
				time.Sleep(25 * time.Millisecond)
			}
			if !tc.back {
				testReturnVisit(t, a, b, made.ID, source, receiver)
			}
		})
	}
}

func TestPrivateLinkPairAutoNames(t *testing.T) {
	a, b := start(t), start(t)
	a.s.linkOrigin = a.base
	if err := a.s.st.Keep(serverNameKey, "Alpha"); err != nil {
		t.Fatal(err)
	}
	if err := b.s.st.Keep(serverNameKey, "Beta"); err != nil {
		t.Fatal(err)
	}
	source := a.addPanel("sender")
	if err := a.s.st.SetHostMaster(a.s.personID(source)); err != nil {
		t.Fatal(err)
	}
	receiver := b.addGuest("reader")
	// Both name and as omitted: handshake synchronizes peer node names automatically.
	req := api.NewServerLink{V: 2, URL: b.base, Offered: []api.ServerLinkOffer{{Agent: api.AgentClaude}}}
	var made api.ServerLink
	if code := a.asLogin(a.s.webToken, source, "POST", "/v1/internal/serverlinks", req, &made); code != 200 {
		t.Fatalf("start: %d", code)
	}
	read := func() api.ServerLink {
		var list []api.ServerLink
		if code := a.asLogin(a.s.webToken, source, "GET", "/v1/internal/serverlinks", nil, &list); code != 200 || len(list) != 1 {
			t.Fatalf("links: %d", code)
		}
		return list[0]
	}
	until := time.Now().Add(15 * time.Second)
	for made.Confirm == "" {
		if time.Now().After(until) || made.Pairing == "refused" {
			t.Fatalf("no confirmation: %s %s", made.Pairing, made.Error)
		}
		made = read()
		time.Sleep(20 * time.Millisecond)
	}
	if code := b.asLogin(b.s.webToken, receiver, "POST", "/v1/internal/link/confirm", api.ConfirmLink{Code: made.Code}, nil); code != 200 {
		t.Fatalf("confirm: %d", code)
	}
	for {
		cur := read()
		if cur.App == b.s.self && cur.Pairing == "" {
			if cur.Name != "Beta" {
				t.Fatalf("auto peer name on A = %q, want Beta", cur.Name)
			}
			if info, ok := b.s.gate().Endpoint(a.s.self); !ok || info.Name != "Alpha" {
				t.Fatalf("auto peer name on B = %q (ok=%v), want Alpha", info.Name, ok)
			}
			fwd, err := a.s.st.AccessList("link:" + made.ID)
			if err != nil || len(fwd.Users) != 1 || !fwd.Users[b.s.personID(receiver)].Bash {
				t.Fatalf("confirming user grant = %+v err=%v", fwd, err)
			}
			break
		}
		if time.Now().After(until) {
			t.Fatalf("timeout waiting for pairing: %+v", cur)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func TestLinkConfirmDuplicatePendingAndNameTaken(t *testing.T) {
	b := start(t)
	b.want(200, "socket", "PUT", "/v1/internal/public", api.SetPublic{Origin: "https://ir.example.com"}, nil)
	req := func(node, name string) (int, api.Pairing, api.Error) {
		body := map[string]any{
			"v":    2,
			"name": name,
			"type": "iridium",
			"node": node,
			"by":   map[string]any{"id": node + "/alice", "name": "Alice"},
		}
		var out api.Pairing
		var errBody api.Error
		code := b.public("POST", "/v1/internal/pair", "", body, &out)
		if code != 200 {
			_ = b.public("POST", "/v1/internal/pair", "", body, &errBody)
		}
		return code, out, errBody
	}
	// First node requests name "codex" -> accepted.
	code, _, _ := req("aaaaaaaaaaaaaaaa", "codex")
	if code != 200 {
		t.Fatalf("first pairAsk: %d", code)
	}
	// Different node asking for the same pending name "codex" -> refused immediately (409 name_taken).
	if code, _, e := req("bbbbbbbbbbbbbbbb", "codex"); code != 409 || e.Code != "name_taken" {
		t.Fatalf("duplicate pending name: %d %+v, want 409 name_taken", code, e)
	}
	// Same node retrying -> supersedes its earlier waiting card rather than piling up duplicates.
	if code, _, _ := req("aaaaaaaaaaaaaaaa", "codex"); code != 200 {
		t.Fatalf("same-node retry: %d", code)
	}
	admin := b.addPanel("admin")
	var inbox api.Needs
	if code := b.asLogin(b.s.webToken, admin, "GET", "/v1/internal/needs", nil, &inbox); code != 200 {
		t.Fatalf("inbox: %d", code)
	}
	if len(inbox.Pending) != 1 {
		t.Fatalf("pending count after retry = %d, want 1", len(inbox.Pending))
	}
	// If another Link takes the name before confirmation, confirming returns 409 name_taken (not 422 bad_name).
	if _, _, err := b.s.gate().CreateApp("codex", "iridium"); err != nil {
		t.Fatal(err)
	}
	var conflict api.Error
	if code := b.asLogin(b.s.webToken, admin, "POST", "/v1/internal/needs/"+inbox.Pending[0].ID, api.NeedAnswer{Allow: true}, &conflict); code != 409 || conflict.Code != "name_taken" {
		t.Fatalf("confirm with taken name: %d %+v, want 409 name_taken", code, conflict)
	}
}
