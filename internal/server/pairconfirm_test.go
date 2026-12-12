package server

import (
	"strings"
	"testing"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
)

func TestPrivateLinkPair(t *testing.T) {
	for _, tc := range []struct {
		name        string
		back, admin bool
	}{
		{"OneWay", false, false}, {"Immediate", true, true}, {"Requested", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, b := start(t), start(t)
			a.s.linkOrigin = a.base
			source := a.addPanel("sender")
			other := a.addPanel("other")
			receiver := b.addGuest("reader")
			if tc.admin {
				receiver = b.addPanel("approver")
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
			if !strings.HasPrefix(made.Confirm, b.base+"/_ir/link?code=") || made.Code == "" || len(b.s.asks.pending().Pending) != 0 {
				t.Fatal("expected a private confirmation")
			}
			var preview api.LinkConfirmation
			path := "/v1/internal/link/confirm"
			if code := b.asLogin(b.s.webToken, receiver, "GET", path+"?code="+made.Code, nil, &preview); code != 200 || preview.By.ID != a.s.personID(source) || preview.Admin != tc.admin {
				t.Fatalf("preview: %d", code)
			}
			answer := api.ConfirmLink{Code: made.Code}
			if tc.admin {
				answer.Back = &api.LinkScope{Offered: []api.ServerLinkOffer{{Agent: api.AgentClaude}}}
			}
			if code := b.asLogin(b.s.webToken, receiver, "POST", path, answer, nil); code != 200 {
				t.Fatalf("confirm: %d", code)
			}
			if code := b.asLogin(b.s.webToken, receiver, "POST", path, answer, nil); code != 422 {
				t.Fatalf("replay: %d", code)
			}
			for {
				l, ok := b.s.links.ByApp(a.s.self)
				if ok {
					if read(source).Master != b.s.personID(receiver) {
						t.Fatal("wrong first Master")
					}
					if !tc.admin {
						var links []api.ServerLink
						b.want(200, "socket", "GET", "/v1/internal/serverlinks", nil, &links)
						if len(links) != 0 {
							t.Fatal("incoming transport listed as outgoing")
						}
						b.want(422, "socket", "PATCH", "/v1/internal/serverlinks/"+l.ID, api.ServerLinkPatch{On: ptr(true)}, nil)
						b.want(422, "socket", "POST", "/v1/internal/serverlinks/"+l.ID+"/pair", nil, nil)
						b.want(422, "socket", "PUT", "/v1/internal/machines/link:"+l.ID+"/master", api.SetMaster{Who: a.s.personID(source)}, nil)
					}
					if !tc.admin && l.On {
						t.Fatal("unapproved return")
					}
					if tc.back && !tc.admin {
						ns := b.s.asks.pending().Pending
						if len(ns) != 1 || ns[0].ReturnLink != l.ID || ns[0].ReturnScope == nil || !ns[0].ReturnScope.All {
							t.Fatal("missing return request")
						}
						b.want(200, "socket", "POST", "/v1/internal/needs/"+ns[0].ID, api.NeedAnswer{Allow: true, All: true}, nil)
						l, _ = b.s.links.Get(l.ID)
					}
					if tc.back && (!l.On || l.Master != a.s.personID(source) || l.All == tc.admin) {
						t.Fatal("wrong return grant")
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
