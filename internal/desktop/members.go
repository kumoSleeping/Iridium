package desktop

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/config"
	"github.com/kumoSleeping/iridium/internal/ident"
)

// 权限配置 of 应用设置 (kumo, 2026-12-22): the members of each Iridium this computer is given to,
// and what each may do with it. Two rosters, each where it is kept: the computer's at that Iridium
// (machines/<computer>/access, read and written as the login its page has here), the Link's at this
// computer's own (machines/link:<id>/access, by its socket), whose own members are 本机. The page
// names a place and a member; the addresses and the paths are this file's.

// RosterRow is a member's row of a roster, as the page shows it.
type RosterRow struct {
	Admin   bool     `json:"admin,omitempty"`
	ICU     bool     `json:"icu,omitempty"`
	All     bool     `json:"all,omitempty"`
	Guilds  []int64  `json:"guilds,omitempty"`
	Harness []string `json:"harness,omitempty"`
}

// RosterBind is another account of the same person.
type RosterBind struct {
	Node string `json:"node"`
	Name string `json:"name"`
}

// RosterMember is one login of a place: PC its row at the computer there, Node its row at the Link
// (本机: at the host); nil: none.
type RosterMember struct {
	Who    string       `json:"who"`
	Name   string       `json:"name"`
	Avatar string       `json:"avatar,omitempty"`
	Every  bool         `json:"every,omitempty"`  // everyone of it (<node>/*)
	Master bool         `json:"master,omitempty"` // 本机: its Master
	Owner  bool         `json:"owner,omitempty"`  // the computer's Master there
	PC     *RosterRow   `json:"pc,omitempty"`
	Node   *RosterRow   `json:"node,omitempty"`
	Bound  []RosterBind `json:"bound,omitempty"`
	// Of: another Iridium's, linked there (RosterPlace.Peers); As: the login there it is bound to,
	// whose rights at the computer it has.
	Of string `json:"of,omitempty"`
	As string `json:"as,omitempty"`
}

// RosterPeer is an Iridium linked to a place, whose people may be let use the computer there too.
type RosterPeer struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Avatar string `json:"avatar,omitempty"`
}

// RosterPlace is an Iridium's card. URL "": 本机.
type RosterPlace struct {
	URL     string         `json:"url"`
	EditPC  bool           `json:"editPc,omitempty"`
	HasPC   bool           `json:"hasPc,omitempty"`   // the computer's roster there is read
	HasNode bool           `json:"hasNode,omitempty"` // the Link's (本机: the host's) is read
	Invite  bool           `json:"invite,omitempty"`  // its own page adds members
	Waiting bool           `json:"waiting,omitempty"` // not joined or linked yet: a roster is still to come
	Error   string         `json:"error,omitempty"`
	Members []RosterMember `json:"members"`
	Peers   []RosterPeer   `json:"peers,omitempty"`

	node           string // its own ID
	computer, link string // the machine of each roster
}

// RosterGroup is a folder group of this computer's Iridium, for the chips.
type RosterGroup struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Avatar string `json:"avatar,omitempty"`
	Color  string `json:"color,omitempty"`
}

// NodeProc is a service this computer's Iridium looks after (docs of ir procs).
type NodeProc struct {
	ID      string  `json:"id"`
	Name    string  `json:"name"`
	State   string  `json:"state"`
	Restart string  `json:"restart,omitempty"`
	Port    int     `json:"port,omitempty"`
	CPU     float64 `json:"cpu"`
	Mem     uint64  `json:"mem"`
}

// nodeState is what the page shows of this computer's own Iridium.
type nodeState struct {
	Groups    []RosterGroup `json:"groups"`
	Procs     []NodeProc    `json:"procs"`
	PublicURL string        `json:"publicUrl,omitempty"`
}

// requestError is an Iridium's refusal. Msg is its words, for the person's eyes, never the log.
type requestError struct {
	What, Msg string
	Status    int
}

func (e *requestError) Error() string { return e.What }

// apiSite is an Iridium as one login of it, or this computer's own by its socket.
type apiSite struct {
	hc           *http.Client
	base, cookie string
}

func (s apiSite) do(ctx context.Context, method, path string, in, out any) error {
	h := http.Header{}
	if s.cookie != "" {
		h.Set("Cookie", s.cookie)
		h.Set("Origin", originOf(s.base))
	}
	return apiRequest(ctx, s.hc, method, s.base, path, h, in, out)
}

// rosterClient follows no redirect: a login page is no answer.
var rosterClient = &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// ownSite is this computer's own Iridium by its socket; ok false: none runs.
func ownSite(c Config) (s apiSite, done func(), ok bool) {
	if c.effectiveServerMode() == "off" {
		return s, nil, false
	}
	cfg, err := config.Load(localPath())
	if err != nil {
		return s, nil, false
	}
	hc := socketClient(cfg.SocketPath(), 15*time.Second)
	return apiSite{hc: hc, base: "http://ir"}, hc.CloseIdleConnections, true
}

// face is the picture at path of s, small, as a data: URL, kept.
func (u *ui) face(s apiSite, at, path string) string {
	if !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") {
		return ""
	}
	key := at + path
	u.side.Lock()
	u.side.init()
	data, had := u.side.faces[key]
	wait := time.Since(u.side.failed[key]) < faceRetry
	u.side.Unlock()
	if had || wait {
		return data
	}
	data = fetchFace(s.hc, s.base+path, s.cookie)
	u.side.Lock()
	if data != "" {
		u.side.faces[key] = data
	} else {
		u.side.failed[key] = time.Now()
	}
	u.side.Unlock()
	return data
}

// peopleOf are the people of node among logins.
func peopleOf(node string, logins []api.Login) []api.Login {
	var out []api.Login
	for _, l := range logins {
		if l.App == node && l.ID != "local" && (l.ApprovedAt > 0 || l.Master) && !strings.ContainsAny(l.ID, ":") && !api.Agent(l.ID).Known() {
			out = append(out, l)
		}
	}
	return out
}

// people are logins of s, as members with no row yet.
func (u *ui) people(s apiSite, at string, logins []api.Login) []RosterMember {
	slices.SortStableFunc(logins, func(a, b api.Login) int {
		switch {
		case a.Master == b.Master:
			return 0
		case a.Master:
			return -1
		}
		return 1
	})
	out := make([]RosterMember, len(logins))
	var wg sync.WaitGroup
	slots := make(chan struct{}, 4)
	for i, l := range logins {
		out[i] = RosterMember{Who: l.App + "/" + l.ID, Name: cmp.Or(l.Name, l.ID), As: l.Bound}
		wg.Go(func() {
			slots <- struct{}{}
			out[i].Avatar = u.face(s, at, l.Avatar)
			<-slots
		})
	}
	wg.Wait()
	return out
}

func rosterRow(m api.MachineMember) *RosterRow {
	return &RosterRow{Admin: m.Admin, ICU: m.ICU, All: m.All, Guilds: m.Guilds, Harness: m.Harness}
}

// member finds who in p, added when it is there by its row alone.
func (p *RosterPlace) member(who string) *RosterMember {
	for i := range p.Members {
		if p.Members[i].Who == who {
			return &p.Members[i]
		}
	}
	node, login, _ := strings.Cut(who, "/")
	m := RosterMember{Who: who, Name: login, Every: login == "*"}
	if node != p.node {
		m.Of = node
	}
	if m.Every {
		p.Members = slices.Insert(p.Members, 0, m)
		return &p.Members[0]
	}
	p.Members = append(p.Members, m)
	return &p.Members[len(p.Members)-1]
}

// ownLinks are the Links of this computer's own Iridium, by address. Gone: those deleted there,
// which stay so while the switch is on (syncPeerLinks).
type ownLinks struct {
	at   map[string]api.ServerLink
	gone map[string]bool
}

func readOwnLinks(ctx context.Context, own apiSite) (ownLinks, error) {
	ls := ownLinks{at: map[string]api.ServerLink{}, gone: map[string]bool{}}
	var all []api.ServerLink
	if err := own.do(ctx, "GET", "serverlinks", nil, &all); err != nil {
		return ls, err
	}
	for _, l := range all {
		if a, err := normalize(l.URL); err == nil {
			ls.at[a] = l
		}
	}
	cfg, err := config.Load(localPath())
	if err != nil {
		return ls, err
	}
	managed, err := readDesktopLinks(filepath.Join(cfg.StatePath(), "desktop-links.json"))
	for a := range managed {
		if _, ok := ls.at[a]; !ok {
			ls.gone[a] = true
		}
	}
	return ls, err
}

// fault is why a roster of p was not read: with no answer, it is still to come.
func (p *RosterPlace) fault(err error) {
	var re *requestError
	if errors.As(err, &re) {
		p.Error = rosterFault(err)
	} else {
		p.Waiting = true
	}
}

// readPeers adds to p the people of each Iridium linked there, for the computer's roster to name.
func (u *ui) readPeers(ctx context.Context, there apiSite, p *RosterPlace, apps api.Apps) {
	var peers []api.App
	for _, a := range apps.Apps {
		if a.Type == "iridium" {
			peers = append(peers, a)
		}
	}
	found := make([][]RosterMember, len(peers))
	p.Peers = make([]RosterPeer, len(peers))
	var wg sync.WaitGroup
	for i, a := range peers {
		wg.Go(func() {
			p.Peers[i] = RosterPeer{ID: a.ID, Name: a.Name, Avatar: u.face(there, p.URL, a.Avatar)}
			logins := peopleOf(a.ID, apps.Logins)
			var live []api.Login
			if a.Online && there.do(ctx, "GET", "nodes/"+url.PathEscape(a.ID)+"/logins", nil, &live) == nil {
				logins = peopleOf(a.ID, live)
			}
			found[i] = u.people(there, p.URL, logins)
			for j := range found[i] {
				found[i][j].Of = a.ID
			}
		})
	}
	wg.Wait()
	p.Members = append(p.Members, slices.Concat(found...)...)
}

// readPlace reads s's card: its people, the computer's roster there, the Link's here. joined: this
// computer was connected there before the reading.
func (u *ui) readPlace(ctx context.Context, c Config, s Server, own *apiSite, links ownLinks, joined bool) RosterPlace {
	p := RosterPlace{URL: s.URL, Members: []RosterMember{}}
	there := apiSite{hc: rosterClient, base: s.URL, cookie: u.cookies(s.URL)}
	var me api.Me
	var apps api.Apps
	err := there.do(ctx, "GET", "me", nil, &me)
	if err == nil {
		err = there.do(ctx, "GET", "apps", nil, &apps)
	}
	if err != nil {
		p.fault(err)
	} else {
		p.Invite = me.Admin
		p.node = me.Node
		p.Members = u.people(there, s.URL, peopleOf(me.Node, apps.Logins))
		// This computer there: the one of its name, which no other has.
		for _, a := range apps.Apps {
			if a.Type == api.TypeComputer && a.Name == s.computerName() && c.joinWanted(s) {
				p.computer = a.ID
			}
		}
		switch {
		case p.computer != "":
			var list api.MachineAccess
			if err := there.do(ctx, "GET", machinePath(p.computer), nil, &list); err != nil {
				p.fault(err)
			} else {
				p.HasPC = true
				p.EditPC = list.Master == me.ID || slices.ContainsFunc(list.Users, func(x api.MachineMember) bool { return x.Who == me.ID && x.Admin })
				if p.EditPC {
					u.readPeers(ctx, there, &p, apps)
				}
				for _, x := range list.Users {
					// Another Iridium's everyone gives nothing at a computer (docs/access.md).
					if node, login, _ := strings.Cut(x.Who, "/"); login != "*" || node == me.Node {
						p.member(x.Who).PC = rosterRow(x)
					}
				}
				if list.Master != "" {
					p.member(list.Master).Owner = true
				}
			}
		case joined:
			p.Error = "读取失败" // there, and not shown to the login of its page
		default:
			p.Waiting = true
		}
	}
	l, linked := links.at[s.URL]
	switch {
	case !c.offersAgents(s) || links.gone[s.URL]:
	case own == nil || !linked:
		p.Waiting = true
	default:
		p.link = "link:" + l.ID
		p.node = cmp.Or(p.node, l.App) // its page logged out: its members are its own still
		var list api.MachineAccess
		if err := own.do(ctx, "GET", machinePath(p.link), nil, &list); err != nil {
			p.fault(err)
		} else {
			p.HasNode = true
			// 默认配置 (docs/access.md): its card is there with no row too.
			if l.App != "" {
				p.member(l.App + "/*")
			}
			for _, x := range list.Users {
				p.member(x.Who).Node = rosterRow(x)
			}
		}
	}
	u.bindPlace(&p)
	return p
}

// readHere is 本机: this computer's own members.
func (u *ui) readHere(ctx context.Context, c Config, own apiSite, me api.Me) RosterPlace {
	p := RosterPlace{Members: []RosterMember{}, link: "host", Invite: c.serverOn()}
	var apps api.Apps
	var list api.MachineAccess
	err := own.do(ctx, "GET", "apps", nil, &apps)
	if err == nil {
		p.node = me.Node
		p.Members = u.people(own, "", peopleOf(me.Node, apps.Logins))
		err = own.do(ctx, "GET", machinePath("host"), nil, &list)
	}
	if err != nil {
		p.fault(err)
		return p
	}
	p.HasNode = true
	for _, x := range list.Users {
		// Its Bots, scripts and schedules have rows here too, each on its own page.
		if node, login, ok := ident.Login(x.Who); ok && node == me.Node && !strings.ContainsAny(login, ":/") {
			p.member(x.Who).Node = rosterRow(x)
		}
	}
	if list.Master != "" {
		p.member(list.Master).Master = true
	}
	return p
}

func machinePath(machine string) string { return "machines/" + url.PathEscape(machine) + "/access" }

// bindPlace marks p's members with their other accounts, as that Iridium tells its page.
func (u *ui) bindPlace(p *RosterPlace) {
	u.side.Lock()
	binds := u.side.binds[p.URL]
	u.side.Unlock()
	for _, b := range binds {
		if b.State != api.BindBound {
			continue
		}
		for i := range p.Members {
			if p.Members[i].Who == b.Here {
				p.Members[i].Bound = append(p.Members[i].Bound, RosterBind{Node: b.PeerName, Name: cmp.Or(b.ThereName, b.Name)})
			}
		}
	}
}

// rosterFault is why a card has no members, as the page says it.
func rosterFault(err error) string {
	var re *requestError
	if errors.As(err, &re) {
		if re.Status == http.StatusUnauthorized || re.Status/100 == 3 {
			return "未登录"
		}
		return cmp.Or(re.Msg, "读取失败")
	}
	return "未连接"
}

// rosterReread reads the cards again while one has a roster still to come (this computer just given
// to an Iridium joins it a few seconds later), one reading at a time.
func (u *ui) rosterReread() {
	u.console.mu.Lock()
	defer u.console.mu.Unlock()
	if u.console.rereading {
		return
	}
	for _, p := range u.console.rosters {
		if p.Waiting {
			u.console.rereading = true
			go func() {
				u.rosterRefresh()
				u.console.mu.Lock()
				u.console.rereading = false
				u.console.mu.Unlock()
			}()
			return
		}
	}
}

// rosterRefresh reads every card again and tells the open pages, each as it comes. One asked for
// while another reads takes its place.
func (u *ui) rosterRefresh() {
	c, err := loadConfig()
	if err != nil {
		return
	}
	u.console.mu.Lock()
	if u.console.granting {
		u.console.mu.Unlock()
		return // read once its rows are written
	}
	u.console.rosterSeq++
	seq := u.console.rosterSeq
	u.console.mu.Unlock()
	put := func(p RosterPlace) {
		u.console.mu.Lock()
		now := seq == u.console.rosterSeq
		if now {
			if u.console.rosters == nil {
				u.console.rosters = map[string]RosterPlace{}
			}
			u.console.rosters[p.URL] = p
		}
		u.console.mu.Unlock()
		if now {
			u.tellRosters()
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	var own *apiSite
	var links ownLinks
	rec, _ := RuntimeRecord()
	node := nodeState{Groups: []RosterGroup{}, Procs: []NodeProc{}}
	want := map[string]bool{}
	var wg sync.WaitGroup
	if s, done, ok := ownSite(c); ok {
		defer done()
		var me api.Me
		if s.do(ctx, "GET", "me", nil, &me) == nil {
			want[""] = true
			if ls, err := readOwnLinks(ctx, s); err == nil {
				own, links = &s, ls
			}
			node = u.readNode(ctx, s)
			wg.Go(func() { put(u.readHere(ctx, c, s, me)) })
		}
	}
	for _, s := range c.Servers {
		if s.given() && c.joinWanted(s) {
			want[s.URL] = true
		}
	}
	u.console.mu.Lock()
	now := seq == u.console.rosterSeq
	if now {
		u.console.node = node
		maps.DeleteFunc(u.console.rosters, func(at string, _ RosterPlace) bool { return !want[at] })
	}
	u.console.mu.Unlock()
	if !now {
		return
	}
	u.tellRosters()
	for _, s := range c.Servers {
		if want[s.URL] {
			wg.Go(func() { put(u.readPlace(ctx, c, s, own, links, rec.joined(s.URL))) })
		}
	}
	wg.Wait()
}

// readNode is this computer's own Iridium beside its members: its groups, services and address.
func (u *ui) readNode(ctx context.Context, own apiSite) nodeState {
	n := nodeState{Groups: []RosterGroup{}, Procs: []NodeProc{}}
	var gs api.Guilds
	_ = own.do(ctx, "GET", "guilds", nil, &gs)
	colors := map[string]string{}
	for _, f := range gs.Folders {
		colors[f.Path] = string(f.Color)
	}
	for _, g := range gs.Guilds {
		if g.Node != "" {
			continue
		}
		name := g.Name
		if g.Scratch {
			name = say("临时")
		}
		n.Groups = append(n.Groups, RosterGroup{ID: g.ID, Name: name, Avatar: u.face(own, "", g.Avatar), Color: cmp.Or(string(g.Color), colors[g.Path])})
	}
	var ps api.ProcsSnapshot
	_ = own.do(ctx, "GET", "procs", nil, &ps)
	for _, p := range ps.Procs {
		if p.Kind == "service" {
			n.Procs = append(n.Procs, NodeProc{ID: p.ID, Name: p.Name, State: p.State, Restart: p.Restart, Port: p.Port, CPU: p.Latest.CPUPercent, Mem: p.Latest.MemBytes})
		}
	}
	var pub api.PublicState
	if own.do(ctx, "GET", "public", nil, &pub) == nil {
		n.PublicURL = pub.Origin
	}
	return n
}

// rosterView is what the page has of the cards.
func (u *ui) rosterView() map[string]any {
	u.console.mu.Lock()
	defer u.console.mu.Unlock()
	return map[string]any{"places": slices.Collect(maps.Values(u.console.rosters)), "node": u.console.node}
}

func (u *ui) tellRosters() {
	v := map[string]any{"roster": u.rosterView()}
	for _, hp := range u.openConsolePages() {
		if p := hp.page(); p != nil {
			reply(p, v)
		}
	}
}

// rosterWrite is one row to write. The computer's with neither, the others' with no Harness said: the
// row goes.
type rosterWrite struct {
	Who   string `json:"who"`
	Shell bool   `json:"shell"` // the computer's: a terminal and files
	RosterRow
}

// rosterGrant writes rows of a card's roster (pc: the computer's there; else the Link's or 本机's),
// one after another as they were asked for, then reads the cards again once none is left: a row
// refused shows as it is. What was being read before is let go: it is older than the page.
func (u *ui) rosterGrant(p *mygo.Page, body string) {
	var req rosterAsk
	if json.Unmarshal([]byte(body), &req) != nil {
		return
	}
	req.page = p
	u.console.mu.Lock()
	defer u.console.mu.Unlock()
	u.console.rosterSeq++
	u.console.asks = append(u.console.asks, req)
	if !u.console.granting {
		u.console.granting = true
		go u.rosterGrants()
	}
}

// rosterAsk is a page's asking for rows to be written.
type rosterAsk struct {
	URL  string        `json:"url"`
	PC   bool          `json:"pc"`
	Rows []rosterWrite `json:"rows"`

	page *mygo.Page
}

func (u *ui) rosterGrants() {
	for {
		u.console.mu.Lock()
		if len(u.console.asks) == 0 {
			u.console.granting = false
			u.console.mu.Unlock()
			u.rosterRefresh()
			return
		}
		req := u.console.asks[0]
		u.console.asks = u.console.asks[1:]
		at, ok := u.console.rosters[req.URL]
		u.console.mu.Unlock()
		if !ok {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		if err := u.writeRows(ctx, at, req.PC, req.Rows); err != nil {
			appLog()("roster of %s: %v", cmp.Or(req.URL, "this computer"), err)
			reply(req.page, map[string]any{"rosterError": rosterFault(err)})
		} else {
			u.wrote(req)
		}
		cancel()
	}
}

// wrote keeps a's rows as the card has them, for the next one waiting.
func (u *ui) wrote(a rosterAsk) {
	u.console.mu.Lock()
	defer u.console.mu.Unlock()
	at, ok := u.console.rosters[a.URL]
	if !ok {
		return
	}
	at.Members = slices.Clone(at.Members)
	for _, r := range a.Rows {
		m, row := at.member(r.Who), r.RosterRow
		switch {
		case !a.PC && row.Harness == nil:
			m.Node = nil
		case !a.PC:
			m.Node = &row
		case r.Shell || r.ICU:
			m.PC = &row
		default:
			m.PC = nil
		}
	}
	u.console.rosters[a.URL] = at
}

func (u *ui) writeRows(ctx context.Context, at RosterPlace, pc bool, rows []rosterWrite) error {
	c, err := loadConfig()
	if err != nil {
		return err
	}
	site := apiSite{hc: rosterClient, base: at.URL, cookie: u.cookies(at.URL)}
	machine := at.computer
	if !pc {
		own, done, ok := ownSite(c)
		if !ok {
			return errors.New("this computer's own Iridium is off")
		}
		defer done()
		site, machine = own, at.link
	}
	if machine == "" {
		return errors.New("no such roster")
	}
	for _, r := range rows {
		if r.Who == "" {
			continue
		}
		// An Iridium of before knows no icu: said only where it was, or is, given.
		icu := slices.ContainsFunc(at.Members, func(m RosterMember) bool { return m.Who == r.Who && m.PC != nil && m.PC.ICU })
		method, in := r.call(machine, pc, icu)
		if err := site.do(ctx, method, machinePath(machine)+"/"+url.PathEscape(r.Who), in, nil); err != nil {
			return err
		}
	}
	return nil
}

// call is how r is written to machine's roster. hadICU: the computer's row has Computer Use now.
func (r rosterWrite) call(machine string, pc, hadICU bool) (method string, in any) {
	switch {
	case pc && (r.Shell || r.ICU):
		g := map[string]any{"bash": true}
		if r.ICU || hadICU {
			g["icu"] = r.ICU
		}
		return "PUT", g
	// A row with nothing in it gives nothing; with no Harness said it is taken back, and the login
	// has what one with none does (docs/access.md "默认配置").
	case !pc && r.Harness != nil:
		return "PUT", map[string]any{"admin": r.Admin, "all": r.All, "guilds": append([]int64{}, r.Guilds...), "harness": r.Harness, "shareLink": machine == "host" && r.Admin}
	}
	return "DELETE", nil
}

// rosterPeople opens the members' page of a card's Iridium, where one is added.
func (u *ui) rosterPeople(address string) {
	c, _ := loadConfig()
	if address == "" {
		if l := c.local(); l != nil && c.serverOn() {
			address = l.URL
		}
	}
	if c.server(address) != nil {
		u.openServerSettings(address, "members", "")
	}
}

// openPublic opens where this computer's own Iridium is made public.
func (u *ui) openPublic() {
	c, _ := loadConfig()
	if l := c.local(); l != nil && c.serverOn() {
		u.openServerSettings(l.URL, "ir", "")
	}
}

// consoleProc starts or stops a service this computer's Iridium looks after.
func (u *ui) consoleProc(p *mygo.Page, body string) {
	var req struct {
		ID string `json:"id"`
		On bool   `json:"on"`
	}
	if json.Unmarshal([]byte(body), &req) != nil || req.ID == "" {
		return
	}
	c, _ := loadConfig()
	own, done, ok := ownSite(c)
	if !ok {
		return
	}
	defer done()
	verb := "stop"
	if req.On {
		verb = "start"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := own.do(ctx, "POST", "procs/"+url.PathEscape(req.ID)+"/"+verb, nil, nil); err != nil {
		reply(p, map[string]any{"rosterError": rosterFault(err)})
	}
	n := u.readNode(ctx, own)
	u.console.mu.Lock()
	u.console.node = n
	u.console.mu.Unlock()
	u.tellRosters()
}
