package desktop

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
)

// The parts of this computer and who gets them: Link has Computer Use with it, Computer Use a
// terminal, each held while the other is on; an Iridium of the rail this computer was not given to
// gets nothing by a switch.
func TestModules(t *testing.T) {
	c := Config{ShellModOff: true, NoServer: true, Servers: []Server{{URL: "http://here", Local: true}, {URL: "https://given", NoShell: true, Roots: []string{"/work"}}, {URL: "https://seen", Off: true}}}
	given, seen := &c.Servers[1], &c.Servers[2]
	c.setModule(modICU, true)
	if c.ShellModOff || !c.icuEnabled() || !given.CU || given.NoShell || given.Link || len(given.Roots) != 1 {
		t.Fatalf("Computer Use on: %+v %+v", c, given)
	}
	if c.setModule(modShell, false) || c.ShellModOff {
		t.Fatal("a terminal goes off while Computer Use is on")
	}
	c.setModule(modLink, true)
	if !given.Link || given.Roots != nil || c.setModule(modICU, false) || c.effectiveServerMode() != "link" {
		t.Fatalf("Link on: %+v", given)
	}
	if seen.given() || c.joinWanted(*seen) {
		t.Fatalf("a switch gave this computer to one only looked at: %+v", seen)
	}
	c.give(seen)
	if !seen.CU || !seen.Link || seen.Off {
		t.Fatalf("given: %+v", seen)
	}
	seen.takeBack()
	if seen.given() || c.joinWanted(*seen) {
		t.Fatalf("taken back: %+v", seen)
	}
	c.setModule(modLink, false)
	if given.Link || !given.CU || c.effectiveServerMode() != "off" || !c.setModule(modICU, false) || !c.setModule(modShell, false) {
		t.Fatalf("all off: %+v %+v", c, given)
	}
	if c.joinWanted(*given) {
		t.Fatal("joined with every part off")
	}
}

// A card of 权限配置: the Iridium's people with their rows at this computer there, and a row
// written, as the login its page has.
func TestRosterOfAnIridium(t *testing.T) {
	home := t.TempDir()
	for _, k := range []string{"HOME", "XDG_STATE_HOME", "LOCALAPPDATA"} {
		t.Setenv(k, home)
	}
	t.Setenv("IR_APP_CONFIG", filepath.Join(home, "app.json"))
	const node = "bbbbbbbbbbbbbbbb"
	rows := map[string]api.MachineMember{node + "/ann": {Who: node + "/ann", Bash: true}}
	var sent []string
	name := ""          // this computer's there; "": not joined yet
	var peers []api.App // the Iridiums linked there
	mux := http.NewServeMux()
	json200 := func(w http.ResponseWriter, v any) { json.NewEncoder(w).Encode(v) }
	mux.HandleFunc("GET /v1/internal/me", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != "in=1" {
			w.WriteHeader(401)
			return
		}
		json200(w, api.Me{ID: node + "/kumo", Node: node, Admin: true})
	})
	mux.HandleFunc("GET /v1/internal/apps", func(w http.ResponseWriter, r *http.Request) {
		json200(w, api.Apps{
			Apps:   append([]api.App{{ID: "other", Name: "desk", Type: api.TypeComputer}, {ID: "pc", Name: name, Type: api.TypeComputer}}, peers...),
			Logins: []api.Login{{App: node, ID: "ann", Name: "Ann", ApprovedAt: 1}, {App: node, ID: "kumo", Name: "kumo", ApprovedAt: 1, Master: true}, {App: node, ID: "late"}, {App: "elsewhere", ID: "x", ApprovedAt: 1}},
		})
	})
	mux.HandleFunc("GET /v1/internal/machines/pc/access", func(w http.ResponseWriter, r *http.Request) {
		out := api.MachineAccess{Master: node + "/kumo"}
		for _, x := range rows {
			out.Users = append(out.Users, x)
		}
		json200(w, out)
	})
	mux.HandleFunc("PUT /v1/internal/machines/pc/access/{who}", func(w http.ResponseWriter, r *http.Request) {
		var g map[string]any
		json.NewDecoder(r.Body).Decode(&g)
		b, _ := json.Marshal(g)
		sent = append(sent, r.PathValue("who")+" "+string(b))
		icu, _ := g["icu"].(bool)
		rows[r.PathValue("who")] = api.MachineMember{Who: r.PathValue("who"), Bash: true, ICU: icu}
		json200(w, rows[r.PathValue("who")])
	})
	mux.HandleFunc("DELETE /v1/internal/machines/pc/access/{who}", func(w http.ResponseWriter, r *http.Request) {
		sent = append(sent, r.PathValue("who")+" gone")
		delete(rows, r.PathValue("who"))
		json200(w, map[string]bool{"ok": true})
	})
	mux.HandleFunc("GET /v1/internal/nodes/far/logins", func(w http.ResponseWriter, r *http.Request) {
		json200(w, []api.Login{{App: "far", ID: "zoe", Name: "Zoe", ApprovedAt: 1}, {App: "far", ID: "ann2", Name: "Ann F", ApprovedAt: 1, Bound: node + "/ann"}, {App: "far", ID: "claude", ApprovedAt: 1}})
	})
	var linked []api.MachineMember // the Link's
	mux.HandleFunc("GET /v1/internal/machines/link:l1/access", func(w http.ResponseWriter, r *http.Request) {
		json200(w, api.MachineAccess{Users: linked})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	on := true
	c := Config{ICUOn: &on, Servers: []Server{{URL: srv.URL, CU: true, Computer: "laptop"}, {URL: "https://seen", Off: true}}}
	if err := saveConfig(c); err != nil {
		t.Fatal(err)
	}
	cookie := "in=1"
	u := &ui{pageCookies: func(string) string { return cookie }}
	card := func() RosterPlace {
		t.Helper()
		u.rosterRefresh()
		if len(u.console.rosters) != 1 {
			t.Fatalf("cards: %v", u.console.rosters)
		}
		return u.console.rosters[srv.URL]
	}
	// Read before the computer has joined: still to come, and read again by itself once it has.
	if p := card(); !p.Waiting || p.HasPC || p.Error != "" || len(p.Members) != 2 {
		t.Fatalf("not joined yet: %+v", p)
	}
	name = "laptop"
	u.rosterReread()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		u.console.mu.Lock()
		p, busy := u.console.rosters[srv.URL], u.console.rereading
		u.console.mu.Unlock()
		if !busy && p.HasPC && !p.Waiting {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("joined, not read again: %+v", p)
		}
	}
	if u.rosterReread(); u.console.rereading {
		t.Fatal("read again with nothing to come")
	}
	p := card()
	if !p.HasPC || !p.EditPC || p.HasNode || len(p.Members) != 2 {
		t.Fatalf("card: %+v", p)
	}
	if m := p.Members[0]; m.Name != "kumo" || !m.Owner || m.PC != nil {
		t.Fatalf("its owner: %+v", m)
	}
	if m := p.Members[1]; m.Name != "Ann" || m.PC == nil || m.PC.ICU {
		t.Fatalf("a member: %+v", m)
	}
	// Pressed one after another: written in that order, each knowing what the one before wrote.
	give := func(to ...[2]bool) {
		u.console.granting = true
		for _, x := range to {
			b, _ := json.Marshal(map[string]any{"url": srv.URL, "pc": true, "rows": []map[string]any{{"who": node + "/ann", "shell": x[0], "icu": x[1]}}})
			u.rosterGrant(nil, string(b))
		}
		u.rosterGrants()
	}
	give([2]bool{true, true})
	if m := card().Members[1]; !m.PC.ICU {
		t.Fatalf("Computer Use given: %+v", m)
	}
	give([2]bool{true, false}, [2]bool{true, false}, [2]bool{}) // one with no Computer Use: an Iridium of before is not told of it
	want := []string{node + `/ann {"bash":true,"icu":true}`, node + `/ann {"bash":true,"icu":false}`, node + `/ann {"bash":true}`, node + "/ann gone"}
	if got, _ := json.Marshal(sent); string(got) != func() string { b, _ := json.Marshal(want); return string(b) }() {
		t.Fatalf("written: %s", got)
	}
	// The people of the Iridiums linked there: asked of one connected, known of one that is not; one
	// with a row alone is there by it, another's everyone is no one.
	peers = []api.App{{ID: "far", Name: "Far", Type: "iridium", Online: true}, {ID: "elsewhere", Name: "Else", Type: "iridium"}}
	rows = map[string]api.MachineMember{"far/zoe": {Who: "far/zoe", Bash: true}, "gone/y": {Who: "gone/y", Bash: true}, "far/*": {Who: "far/*", Bash: true}}
	p = card()
	of := map[string]string{}
	for _, m := range p.Members {
		of[m.Who] = m.Of + " " + m.As
	}
	if len(p.Peers) != 2 || p.Peers[0].Name != "Far" || len(of) != 6 || of[node+"/ann"] != " " || of["far/zoe"] != "far " || of["far/ann2"] != "far "+node+"/ann" || of["elsewhere/x"] != "elsewhere " || of["gone/y"] != "gone " {
		t.Fatalf("other Iridiums' people: %v %v", p.Peers, of)
	}
	if m := p.member("far/zoe"); m.PC == nil || m.Name != "Zoe" {
		t.Fatalf("one of them given it: %+v", m)
	}
	peers, rows = nil, map[string]api.MachineMember{}
	// There, and its page's login is not shown it.
	name = "another"
	if p := u.readPlace(t.Context(), c, c.Servers[0], nil, ownLinks{}, true); p.Waiting || p.Error != "读取失败" {
		t.Fatalf("not shown: %+v", p)
	}
	// Link on: its roster comes with the Link, unless that was deleted here.
	name = "laptop"
	c.AgentOn, c.Servers[0].Link = true, true
	if p := u.readPlace(t.Context(), c, c.Servers[0], nil, ownLinks{}, true); !p.Waiting || !p.HasPC {
		t.Fatalf("not linked yet: %+v", p)
	}
	if p := u.readPlace(t.Context(), c, c.Servers[0], nil, ownLinks{gone: map[string]bool{srv.URL: true}}, true); p.Waiting || !p.HasPC {
		t.Fatalf("its Link deleted: %+v", p)
	}
	// Linked: 默认配置 is there with no row of it, each login's row its own.
	own := apiSite{hc: rosterClient, base: srv.URL, cookie: cookie}
	links := ownLinks{at: map[string]api.ServerLink{srv.URL: {ID: "l1", App: node}}}
	if p := u.readPlace(t.Context(), c, c.Servers[0], &own, links, true); !p.HasNode || len(p.Members) != 3 || !p.Members[0].Every || p.Members[0].Who != node+"/*" || p.Members[0].Node != nil {
		t.Fatalf("no default: %+v", p)
	}
	linked = []api.MachineMember{{Who: node + "/*", Harness: []string{"claude"}}, {Who: node + "/ann", Harness: []string{}}}
	if p := u.readPlace(t.Context(), c, c.Servers[0], &own, links, true); len(p.Members) != 3 || p.Members[0].Node == nil || p.Members[1].Node != nil || p.Members[2].Node == nil {
		t.Fatalf("a default, one with a row, one with none: %+v", p)
	}
	own.cookie, cookie = "in=1", ""
	if p := u.readPlace(t.Context(), c, c.Servers[0], &own, links, true); p.Error != "未登录" || len(p.Members) != 2 || p.Members[1].Of != "" {
		t.Fatalf("logged out, linked: %+v", p)
	}
	if p := card(); p.Error != "未登录" {
		t.Fatalf("logged out: %+v", p)
	}
}

// A row on a Link emptied stays one that gives nothing; taken back, its login follows 默认配置.
func TestRosterWrite(t *testing.T) {
	for in, want := range map[string]string{
		`{"who":"n/a","harness":["claude"],"guilds":[3]}`: `PUT {"admin":false,"all":false,"guilds":[3],"harness":["claude"],"shareLink":false}`,
		`{"who":"n/a","harness":[]}`:                      `PUT {"admin":false,"all":false,"guilds":[],"harness":[],"shareLink":false}`,
		`{"who":"n/a"}`:                                   `DELETE null`,
	} {
		var r rosterWrite
		if err := json.Unmarshal([]byte(in), &r); err != nil {
			t.Fatal(err)
		}
		method, body := r.call("link:l1", false, false)
		if b, _ := json.Marshal(body); method+" "+string(b) != want {
			t.Errorf("%s: %s %s, want %s", in, method, b, want)
		}
	}
}
