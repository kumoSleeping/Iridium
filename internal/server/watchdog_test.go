package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kumoSleeping/iridium/internal/access"
	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/config"
	serverlink "github.com/kumoSleeping/iridium/internal/link"
	"github.com/kumoSleeping/iridium/internal/store"
)

func startIndexed(t *testing.T) *live {
	t.Helper()
	return startWith(t, func(_ *Server, _ config.Config, _ string) {})
}

func TestAdminPeersCanEditEachOther(t *testing.T) {
	t.Parallel()
	l := start(t)
	l.want(200, "socket", "PUT", "/v1/internal/public", api.SetPublic{Origin: "https://ir.example.com"}, nil)
	master := l.addGuest("master")
	a1 := l.addGuest("admin1")
	a2 := l.addGuest("admin2")
	u1 := l.addGuest("user1")
	l.want(200, "socket", "PUT", "/v1/internal/machines/host/master", api.SetMaster{Who: l.s.personID(master)}, nil)

	// Master grants Admin (without Bash flag) -> normalized to Admin+Bash+All.
	var got api.MachineMember
	if code := l.asLogin(l.s.webToken, master, "PUT", grantPath(store.Host, l.s.personID(a1)), api.MachineGrant{Admin: true}, &got); code != 200 {
		t.Fatalf("master grant a1: %d", code)
	}
	if !got.Admin || !got.Bash || !got.All {
		t.Fatalf("a1 grant not normalized: %+v", got)
	}
	if code := l.asLogin(l.s.webToken, master, "PUT", grantPath(store.Host, l.s.personID(a2)), api.MachineGrant{Admin: true}, nil); code != 200 {
		t.Fatalf("master grant a2: %d", code)
	}

	// Admin1 can promote User1 and edit/revoke/delete peer Admin2, but cannot touch Master or self.
	if code := l.asLogin(l.s.webToken, a1, "PUT", grantPath(store.Host, l.s.personID(u1)), api.MachineGrant{All: true}, nil); code != 200 {
		t.Fatalf("a1 grant u1 all: %d", code)
	}
	if code := l.asLogin(l.s.webToken, a1, "PUT", grantPath(store.Host, l.s.personID(u1)), api.MachineGrant{Admin: true}, nil); code != 200 {
		t.Fatalf("a1 promote u1 to admin: %d, want 200", code)
	}
	if code := l.asLogin(l.s.webToken, a1, "PUT", grantPath(store.Host, l.s.personID(a2)), api.MachineGrant{All: true}, nil); code != 200 {
		t.Fatalf("a1 demote a2: %d, want 200", code)
	}
	if code := l.asLogin(l.s.webToken, a1, "DELETE", grantPath(store.Host, l.s.personID(a2)), nil, nil); code != 200 {
		t.Fatalf("a1 revoke a2: %d, want 200", code)
	}
	if code := l.asLogin(l.s.webToken, a1, "DELETE", "/v1/internal/apps/"+url.PathEscape(a2), nil, nil); code != 200 {
		t.Fatalf("a1 delete a2 login: %d, want 200", code)
	}
	if code := l.asLogin(l.s.webToken, a1, "PUT", grantPath(store.Host, l.s.personID(master)), api.MachineGrant{All: true}, nil); code != 403 {
		t.Fatalf("a1 demote master: %d, want 403", code)
	}
	if code := l.asLogin(l.s.webToken, a1, "DELETE", grantPath(store.Host, l.s.personID(a1)), nil, nil); code != 403 {
		t.Fatalf("a1 revoke self: %d, want 403", code)
	}

	// Outgoing Link: any host Member can grant and change Member rows (#612).
	peer, _, err := l.s.gate().CreateApp("east", linkAppType)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.s.links.Add(serverlink.Link{ID: "lk1", Name: "east", URL: "http://127.0.0.1:1", Token: "tok", App: peer.ID}); err != nil {
		t.Fatal(err)
	}
	pAdmin := peer.ID + "/padmin"
	pUser := peer.ID + "/puser"
	if code := l.asLogin(l.s.webToken, master, "PUT", grantPath("link:lk1", pAdmin), api.MachineGrant{Admin: true}, nil); code != 200 {
		t.Fatalf("master grant link admin: %d", code)
	}
	if code := l.asLogin(l.s.webToken, a1, "PUT", grantPath("link:lk1", pUser), api.MachineGrant{Admin: true}, nil); code != 200 {
		t.Fatalf("a1 grant link admin: %d, want 200", code)
	}
	if code := l.asLogin(l.s.webToken, a1, "PUT", grantPath("link:lk1", pAdmin), api.MachineGrant{All: true}, nil); code != 200 {
		t.Fatalf("a1 demote link admin: %d, want 200", code)
	}
	if code := l.asLogin(l.s.webToken, a1, "PUT", grantPath("link:lk1", pUser), api.MachineGrant{All: true}, nil); code != 200 {
		t.Fatalf("a1 grant link user: %d, want 200", code)
	}

	// Master can revoke promoted u1 and peer admin.
	if code := l.asLogin(l.s.webToken, master, "DELETE", grantPath(store.Host, l.s.personID(u1)), nil, nil); code != 200 {
		t.Fatalf("master revoke u1: %d", code)
	}
	if code := l.asLogin(l.s.webToken, master, "DELETE", grantPath("link:lk1", pAdmin), nil, nil); code != 200 {
		t.Fatalf("master revoke link admin: %d", code)
	}
}

func TestLinkCwdAllowsAdminWithoutSharedFolder(t *testing.T) {
	t.Parallel()
	provider, client := start(t), start(t)
	_, node := pairBoth(t, provider, client)
	lid, ok := provider.s.links.Of(client.s.self)
	if !ok {
		t.Fatal("missing provider link")
	}
	// Explicitly grant ZERO folder groups on the provider's Link member row.
	provider.want(200, "socket", "PUT", grantPath("link:"+lid, client.s.personID(client.s.meID())), map[string]any{"admin": true, "all": false, "guilds": []int64{}, "harness": []string{"*"}}, nil)

	dir := filepath.Join(provider.work, "unshared")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	ch := client.create(200, "web", api.NewSession{Cwd: atHost(client.work)})
	var raw string
	deadline := time.Now().Add(5 * time.Second)
	for {
		code := client.do("web", "POST", "/v1/internal/channels/"+ch+"/members", api.NewMember{Node: node, Agent: api.AgentClaude, Cwd: dir}, &raw)
		if code == 200 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("admin adding remote agent with unshared cwd failed (#99): %d %s", code, raw)
		}
		time.Sleep(50 * time.Millisecond)
	}

	// Downgrade to User (even with a shared folder group): remote explicit cwd is refused.
	g, err := provider.s.st.AddWorkspace("shared", dir)
	if err != nil {
		t.Fatal(err)
	}
	provider.want(200, "socket", "PUT", grantPath("link:"+lid, client.s.personID(client.s.meID())), api.MachineGrant{Guilds: []int64{g}}, nil)
	code := client.do("web", "POST", "/v1/internal/channels/"+ch+"/members", api.NewMember{Node: node, Agent: api.AgentClaude, Cwd: dir}, &raw)
	if code == 200 {
		t.Fatalf("non-admin remote agent with explicit cwd unexpectedly succeeded: %s", raw)
	}
}

func TestForbidLogsWatchdogDenyOnce(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var lines []string
	l := startWith(t, func(s *Server, _ config.Config, _ string) {
		prev := s.logf
		s.logf = func(format string, args ...any) {
			mu.Lock()
			lines = append(lines, fmt.Sprintf(format, args...))
			mu.Unlock()
			prev(format, args...)
		}
	})
	countDeny := func() int {
		mu.Lock()
		defer mu.Unlock()
		n := 0
		for _, line := range lines {
			if strings.Contains(line, "watchdog: deny") {
				n++
			}
		}
		return n
	}
	reset := func() {
		mu.Lock()
		lines = nil
		mu.Unlock()
	}

	guest := l.addGuest("guest")
	c := caller{Identity: l.s.webWho(guest, "guest")}
	newReq := func(path string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		return r.WithContext(context.WithValue(r.Context(), callerKey{}, c))
	}

	reset()
	rec := httptest.NewRecorder()
	l.s.forbid(rec, newReq("/v1/internal/plain-check"), errors.New("plain refusal"))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("plain forbid status = %d, want 403", rec.Code)
	}
	if n := countDeny(); n != 1 {
		t.Fatalf("plain forbid logged %d watchdog: deny lines, want 1 (%v)", n, lines)
	}

	reset()
	rec = httptest.NewRecorder()
	l.s.forbid(rec, newReq("/v1/internal/denied-check"), &access.Denied{What: "secret op", Need: access.NeedAdmin})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("access.Denied forbid status = %d, want 403", rec.Code)
	}
	if n := countDeny(); n != 1 {
		t.Fatalf("access.Denied forbid logged %d watchdog: deny lines, want 1 (%v)", n, lines)
	}

	reset()
	rec = httptest.NewRecorder()
	told := l.s.deny(c, &access.Denied{What: "already told", Need: access.NeedAdmin})
	l.s.forbid(rec, newReq("/v1/internal/told-check"), told)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("told forbid status = %d, want 403", rec.Code)
	}
	if n := countDeny(); n != 1 {
		t.Fatalf("deny+forbid logged %d watchdog: deny lines, want 1 (%v)", n, lines)
	}
}
