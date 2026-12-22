package server

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kumoSleeping/iridium/internal/access"
	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/channel"
	"github.com/kumoSleeping/iridium/internal/cmdline"
	"github.com/kumoSleeping/iridium/internal/fault"
	"github.com/kumoSleeping/iridium/internal/gate"
	"github.com/kumoSleeping/iridium/internal/passthrough"
	"github.com/kumoSleeping/iridium/internal/place"
	"github.com/kumoSleeping/iridium/internal/store"
)

func (s *Server) botWorkRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/internal/bot-work", s.botWorkList)
	mux.HandleFunc("POST /v1/internal/bot-work", s.botWorkCreate)
	mux.HandleFunc("DELETE /v1/internal/bot-work/{id}", s.botWorkDelete)
	mux.HandleFunc("POST /v1/internal/bot-work/{id}", s.botWorkUse)
}

const botWorkPrefix = "bot-work:"

type botWorkSpec struct {
	Access    string `json:"access"`
	Bot       string `json:"bot"`
	Target    string `json:"target"`
	Channel   string `json:"channel_id,omitempty"`
	Message   string `json:"message_id,omitempty"`
	Permanent bool   `json:"permanent,omitempty"`
}
type botGrant struct {
	botWorkSpec
	ID       string    `json:"id"`
	Edited   int64     `json:"edited,omitempty"`
	By       string    `json:"by"`
	Expires  time.Time `json:"expires,omitzero"`
	Created  time.Time `json:"created"`
	Ended    time.Time `json:"ended,omitzero"`
	Approved time.Time `json:"approved"`
	Node     string    `json:"node,omitempty"`
	Computer string    `json:"computer,omitempty"`
}

// Serialize admission and removal. No lock is held across a command or a Link call.
type botWorkState struct {
	mu     sync.Mutex
	active map[*http.Request]botRun
}

type botRun struct {
	grant  botGrant
	peer   *caller
	cancel context.CancelFunc
}

func (s *Server) cancelBotMessage(ch string, seq int64) {
	state := &s.botWork
	state.mu.Lock()
	message := strconv.FormatInt(seq, 10)
	for _, run := range state.active {
		if run.grant.Channel == ch && run.grant.Message == message {
			run.cancel()
		}
	}
	rows, err := s.st.KeptUnder(botWorkPrefix)
	if err != nil {
		state.mu.Unlock()
		s.logf("bot work: list grants for changed message: %v", err)
		return
	}
	var changed []botGrant
	for key, row := range rows {
		var g botGrant
		if json.Unmarshal([]byte(row), &g) != nil || key != botWorkPrefix+g.ID ||
			g.Channel != ch || g.Message != message || !g.Ended.IsZero() || s.botSource(g) {
			continue
		}
		g.Ended = time.Now()
		data, err := json.Marshal(g)
		if err == nil {
			err = s.st.Keep(key, string(data))
		}
		if err != nil {
			s.logf("bot work: end grant %s after message change: %v", g.ID, err)
		}
		changed = append(changed, g)
	}
	state.mu.Unlock()
	for _, g := range changed {
		s.botWorkChanged(g)
	}
}

func (s *Server) botAdmin(c caller) bool {
	return c.person() && !c.byAgent() && c.script == "" && s.adminBash(c)
}

// Bind to an approval, not just a reusable login name.
func (s *Server) botApproval(id string) time.Time {
	app, login, ok := s.appLoginOf(id)
	if !ok || id != s.self+"/"+app+"/"+login || !validLogin(login) || login == "*" || app == s.self {
		return time.Time{}
	}
	info, ok := s.gate().Endpoint(app)
	if !ok || info.Kind != gate.KindChannel || info.Host() || isNode(info) || s.isComputer(info) {
		return time.Time{}
	}
	l, ok, err := s.st.Login(app, login)
	if err != nil || !ok {
		return time.Time{}
	}
	return l.ApprovedAt
}

func (s *Server) botPrincipal(by string) (caller, bool) {
	if by == gate.HostID {
		return caller{Identity: s.gate().Host()}, true
	}
	login, ok := strings.CutPrefix(by, s.self+"/")
	if !ok {
		return caller{}, false
	}
	info, ok := s.gate().Endpoint(login)
	if !ok || info.Kind != gate.KindPanel {
		return caller{}, false
	}
	c := caller{Identity: s.gate().IdentityOf(info)}
	return c, s.botAdmin(c)
}

// Resolve names once and compare stable IDs again at every use. A disconnected
// computer must never resolve to the host or another device with its old name.
func (s *Server) botTarget(c caller, target string) (node, computer string, ok bool) {
	at, err := s.placeRef(c, target)
	if err != nil {
		return "", "", false
	}
	switch at.Kind {
	case placeHere:
		return "", "", s.usesWhole(c, store.Host)
	case placeComputer:
		return "", at.ID, s.usesWhole(c, at.ID)
	case placeNode:
		if at.Computer == "" {
			return at.ID, "", c.Web() && s.receivedNodeAdmin(c, at.ID) == nil
		}
		s.pairPCs.mu.Lock()
		defer s.pairPCs.mu.Unlock()
		pair, ok := s.pairPCs.of[[2]string{c.ID(), at.ID}]
		if ok {
			for _, pc := range pair.computers {
				if pc.ID != "" && gate.NameKey(pc.Name) == gate.NameKey(at.Computer) {
					return at.ID, pc.ID, true
				}
			}
		}
	}
	return "", "", false
}

// A task points at the original Satori message. Reading an ordinary message
// alone never delegates machine access.
func (s *Server) botSource(g botGrant) bool {
	return s.matchBotSource(&g, false)
}

func (s *Server) matchBotSource(g *botGrant, creating bool) bool {
	if g.Permanent {
		return g.Channel == "" && g.Message == ""
	}
	seq, err := strconv.ParseInt(g.Message, 10, 64)
	if err != nil || seq <= 0 || strconv.FormatInt(seq, 10) != g.Message || g.Channel == "" {
		return false
	}
	app, login, ok := s.appLoginOf(g.Bot)
	if !ok || !s.named(caller{Identity: s.identity(app, login, "")}, g.Channel) {
		return false
	}
	m, found, err := s.st.ChannelMessage(g.Channel, seq)
	if err != nil || !found || m.Gone || m.Author != g.By || m.Kind != channel.KindUser {
		return false
	}
	if creating {
		g.Edited = m.Edited
	}
	return g.Edited == m.Edited
}

func (s *Server) botWorkCreate(w http.ResponseWriter, r *http.Request) {
	c := callerOf(r)
	if !s.botAdmin(c) {
		s.forbid(w, r, errAdminBashOnly)
		return
	}
	var spec botWorkSpec
	if !readJSON(w, r, &spec) {
		return
	}
	g := botGrant{botWorkSpec: spec, By: c.ID(), Created: time.Now(), ID: gate.NewID(24), Approved: s.botApproval(spec.Bot)}
	if g.Approved.IsZero() || spec.Target == "" {
		refuse(w, fault.BadRequest, "invalid bot or target")
		return
	}
	switch g.Access {
	case "":
		g.Access = "read"
	case "read", "write", "shell":
	default:
		refuse(w, fault.BadRequest, "invalid bot access")
		return
	}
	if !s.matchBotSource(&g, true) {
		refuse(w, fault.BadRequest, "invalid source message")
		return
	}
	p, ok := s.botPrincipal(g.By)
	if !ok {
		s.forbid(w, r, errAdminBashOnly)
		return
	}
	g.Node, g.Computer, ok = s.botTarget(p, g.Target)
	if !ok {
		s.forbid(w, r, errNonGuestOnly)
		return
	}
	if !g.Permanent {
		g.Expires = time.Now().Add(time.Hour)
	}
	saved, created, err := s.saveBotGrant(g)
	if err == nil && !created {
		if saved.Access != g.Access {
			refuse(w, fault.Conflict, "revoke the existing grant before changing access")
			return
		}
		reply(w, 200, saved)
		return
	}
	if err != nil {
		s.error(w, r, err)
		return
	}
	s.botWorkChanged(g)
	s.logf("bot work: grant %s by %s to %s at %s permanent=%t", g.ID, g.By, g.Bot, g.Target, g.Permanent)
	reply(w, 200, g)
}

// A retried POST must not leave a second live grant after revocation.
func (s *Server) saveBotGrant(g botGrant) (botGrant, bool, error) {
	state := &s.botWork
	state.mu.Lock()
	defer state.mu.Unlock()
	rows, err := s.st.KeptUnder(botWorkPrefix)
	if err != nil {
		return botGrant{}, false, err
	}
	for k, row := range rows {
		var old botGrant
		if json.Unmarshal([]byte(row), &old) != nil || k != botWorkPrefix+old.ID || !old.Ended.IsZero() || !old.Permanent && !time.Now().Before(old.Expires) {
			continue
		}
		if old.Bot == g.Bot && old.By == g.By && old.Channel == g.Channel && old.Message == g.Message && old.Edited == g.Edited && old.Permanent == g.Permanent && old.Node == g.Node && old.Computer == g.Computer && old.Approved.Equal(g.Approved) {
			return old, false, nil
		}
	}
	b, err := json.Marshal(g)
	if err == nil {
		err = s.st.Keep(botWorkPrefix+g.ID, string(b))
	}
	return g, true, err
}

func (g botGrant) permits(op botOperation) bool {
	if op.Channel != g.Channel || op.Message != g.Message {
		return false
	}
	switch g.Access {
	case "read":
		return op.Op == "read"
	case "write":
		return op.Op == "read" || op.Op == "commit"
	case "shell":
		return op.Op == "read" || op.Op == "commit" || op.Op == "run"
	}
	return false
}

func (g botGrant) allows(c caller, approved time.Time) bool {
	return g.Ended.IsZero() && !c.byAgent() && c.script == "" && !approved.IsZero() && g.Approved.Equal(approved) && g.Bot == c.ID() && (g.Permanent || time.Now().Before(g.Expires))
}

func (s *Server) botWorkChanged(g botGrant) {
	if app, login, ok := s.appLoginOf(g.Bot); ok && s.sat != nil {
		s.sat.BotWorkChanged(app, login)
	}
}

// The settings page and the channel menu use the same picker and resolution
// rules as creation, including the computer IDs of a bound pair.
type botOption struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}
type botPanel struct {
	Bots    []botOption `json:"bots"`
	Targets []string    `json:"targets"`
	Grants  []botGrant  `json:"grants"`
}

func (s *Server) botOptions(c caller, ch string, grants []botGrant) (botPanel, error) {
	out := botPanel{Bots: []botOption{}, Targets: []string{place.At("", s.ownName())}, Grants: grants}
	logins, err := s.st.Logins()
	if err != nil {
		return out, err
	}
	for _, l := range logins {
		id := s.loginID(l.App, l.ID)
		if l.ApprovedAt.IsZero() || s.botApproval(id).IsZero() {
			continue
		}
		if ch != "" && !s.named(caller{Identity: s.identity(l.App, l.ID, l.Name)}, ch) {
			continue
		}
		info, _ := s.gate().Endpoint(l.App)
		name := info.Name
		if l.Name != "" && l.Name != name {
			name += " " + l.Name
		}
		out.Bots = append(out.Bots, botOption{id, name})
	}
	add := func(target string) {
		if _, _, ok := s.botTarget(c, target); ok {
			out.Targets = append(out.Targets, target)
		}
	}
	for _, info := range s.gate().Access().Endpoints {
		switch {
		case s.isComputer(info):
			add(place.At(info.Name, s.ownName()))
		case isNode(info) && info.ID != s.self:
			add(place.At("", s.nodeName(info.ID)))
		}
	}
	var pairs []pairPlacesOf
	s.pairPCs.mu.Lock()
	for k, pair := range s.pairPCs.of {
		if k[0] == c.ID() {
			pairs = append(pairs, pair)
		}
	}
	s.pairPCs.mu.Unlock()
	for _, pair := range pairs {
		for _, pc := range pair.computers {
			add(place.At(pc.Name, s.nodeName(pair.peer)))
		}
	}
	slices.Sort(out.Targets[1:])
	out.Targets = slices.Compact(out.Targets)
	return out, nil
}

func (s *Server) botWorkList(w http.ResponseWriter, r *http.Request) {
	c := callerOf(r)
	admin := s.botAdmin(c)
	approval := s.botApproval(c.ID())
	if !admin && (approval.IsZero() || c.byAgent() || c.script != "") {
		s.forbid(w, r, errAdminBashOnly)
		return
	}
	rows, err := s.st.KeptUnder(botWorkPrefix)
	if err != nil {
		s.error(w, r, err)
		return
	}
	panel := admin && r.URL.Query().Has("options")
	out := []botGrant{}
	for k, v := range rows {
		var g botGrant
		if json.Unmarshal([]byte(v), &g) != nil || k != botWorkPrefix+g.ID {
			continue
		}
		if panel && r.URL.Query().Get("channel_id") != "" && g.Channel != r.URL.Query().Get("channel_id") {
			continue
		}
		if g.Ended.IsZero() && !g.Permanent && !time.Now().Before(g.Expires) {
			g.Ended = g.Expires
		}
		if g.Ended.IsZero() && !g.Permanent && !s.botSource(g) {
			continue
		}
		if !g.Ended.IsZero() {
			if time.Since(g.Ended) > 30*24*time.Hour {
				_ = s.st.ForgetKept(k)
				continue
			}
			if !panel {
				continue
			}
		}
		if !admin {
			if !g.allows(c, approval) {
				continue
			}
			if _, ok := s.botAuthority(g); !ok {
				continue
			}
		}
		out = append(out, g)
	}
	slices.SortFunc(out, func(a, b botGrant) int { return b.Created.Compare(a.Created) })
	if panel {
		p, ok := s.botPrincipal(c.ID())
		if !ok {
			s.forbid(w, r, errAdminBashOnly)
			return
		}
		options, err := s.botOptions(p, r.URL.Query().Get("channel_id"), out)
		if err != nil {
			s.error(w, r, err)
			return
		}
		reply(w, 200, options)
		return
	}
	reply(w, 200, out)
}

func (s *Server) botGrant(id string) botGrant {
	var g botGrant
	if json.Unmarshal([]byte(s.st.Kept(botWorkPrefix+id)), &g) != nil || g.ID != id {
		return botGrant{}
	}
	return g
}

func (s *Server) botWorkDelete(w http.ResponseWriter, r *http.Request) {
	c, id := callerOf(r), r.PathValue("id")
	state := &s.botWork
	state.mu.Lock()
	defer state.mu.Unlock()
	g := s.botGrant(id)
	if !s.botAdmin(c) && (g.Permanent || !g.allows(c, s.botApproval(c.ID()))) {
		s.forbid(w, r, errAdminBashOnly)
		return
	}
	if g.ID == "" || !g.Ended.IsZero() {
		reply(w, 200, struct{}{})
		return
	}
	g.Ended = time.Now()
	raw, err := json.Marshal(g)
	if err == nil {
		err = s.st.Keep(botWorkPrefix+id, string(raw))
	}
	if err != nil {
		s.error(w, r, err)
		return
	}
	for _, run := range state.active {
		if run.grant.ID == id {
			run.cancel()
		}
	}
	s.botWorkChanged(g)
	s.logf("bot work: end %s by %s", id, c.ID())
	reply(w, 200, struct{}{})
}

func (s *Server) botAuthority(g botGrant) (caller, bool) {
	p, ok := s.botPrincipal(g.By)
	if !ok || !s.botSource(g) {
		return p, false
	}
	node, computer, ok := s.botTarget(p, g.Target)
	return p, ok && node == g.Node && computer == g.Computer
}

// Recheck in-flight operations as well as the next admission.
func (s *Server) enforceBotWork(change accessChange) {
	state := &s.botWork
	state.mu.Lock()
	defer state.mu.Unlock()
	for _, run := range state.active {
		g := run.grant
		if run.peer != nil {
			continue
		}
		if change.channel != "" && change.channel != g.Channel {
			continue
		}
		if _, ok := s.botAuthority(g); !ok || !g.Approved.Equal(s.botApproval(g.Bot)) {
			run.cancel()
		}
	}
}

func (s *Server) admitBot(r *http.Request) (botGrant, caller, *http.Request, func()) {
	c, id := callerOf(r), r.PathValue("id")
	state := &s.botWork
	state.mu.Lock()
	defer state.mu.Unlock()
	g := s.botGrant(id)
	if !g.allows(c, s.botApproval(c.ID())) {
		return g, caller{}, nil, nil
	}
	p, ok := s.botAuthority(g)
	if !ok {
		return g, p, nil, nil
	}
	var ctx context.Context
	var cancel context.CancelFunc
	if g.Permanent {
		ctx, cancel = context.WithCancel(r.Context())
	} else {
		ctx, cancel = context.WithDeadline(r.Context(), g.Expires)
	}
	if state.active == nil {
		state.active = make(map[*http.Request]botRun)
	}
	state.active[r] = botRun{grant: g, cancel: cancel}
	return g, p, r.WithContext(ctx), func() {
		cancel()
		state.mu.Lock()
		delete(state.active, r)
		state.mu.Unlock()
	}
}

type botOperation struct {
	Channel string `json:"channel_id,omitempty"`
	Message string `json:"message_id,omitempty"`
	Op      string `json:"op"`
	Line    string `json:"line,omitempty"`
	With    string `json:"with,omitempty"`
	Cwd     string `json:"cwd,omitempty"`
	passthrough.FileRequest
	// Set only by the sending node.
	Bot      string `json:"bot,omitempty"`
	Computer string `json:"computer,omitempty"`
}

func (s *Server) botPeerAllowed(c caller, computer string) bool {
	if _, ok := s.linkOf(c); !ok || c.Login == "" {
		return false
	}
	if computer == "" {
		return s.usesWhole(c, store.Host)
	}
	return s.usesWhole(c, computer)
}

// A provider can revoke a running command locally even if the originating
// node has not received the updated roster yet.
func (s *Server) admitBotPeer(r *http.Request, c caller, computer string) (*http.Request, func()) {
	if _, ok := s.linkOf(c); !ok || c.Login == "" {
		return nil, nil
	}
	ctx, cancel := context.WithCancel(r.Context())
	release, err := s.admit(c, cmp.Or(computer, store.Host), access.NeedBash, cancel)
	if err != nil {
		cancel()
		return nil, nil
	}
	return r.WithContext(ctx), func() {
		release()
		cancel()
	}
}

func (s *Server) botWorkUse(w http.ResponseWriter, r *http.Request) {
	c := callerOf(r)
	var op botOperation
	if !readJSON(w, r, &op) {
		return
	}
	if _, linked := s.linkOf(c); linked {
		// One hop. Check the provider's live grant before touching the target.
		_, login, valid := strings.Cut(strings.TrimPrefix(op.Bot, c.App+"/"), "/")
		if !strings.HasPrefix(op.Bot, c.App+"/") || !valid || !validLogin(login) {
			s.forbid(w, r, errNonGuestOnly)
			return
		}
		req, done := s.admitBotPeer(r, c, op.Computer)
		if done == nil {
			s.forbid(w, r, errNonGuestOnly)
			return
		}
		defer done()
		r = req
	} else {
		g, p, req, done := s.admitBot(r)
		if done == nil {
			s.forbid(w, r, errNonGuestOnly)
			return
		}
		defer done()
		if !g.permits(op) {
			s.forbid(w, r, errNonGuestOnly)
			return
		}
		r = req
		op.Bot, op.Computer = g.Bot, g.Computer
		s.logf("bot work: %s %q by %s for %s at %s", g.ID, op.Op, g.Bot, g.By, g.Target)
		if g.Node != "" {
			setJSON(r, op)
			s.nodeSent(w, r.WithContext(context.WithValue(r.Context(), callerKey{}, p)), g.Node, "/v1/internal/bot-work/"+g.ID, nil, nil)
			return
		}
		c = p
	}
	if op.Computer != "" {
		info, ok := s.gate().Endpoint(op.Computer)
		if !ok || !s.isComputer(info) {
			s.forbid(w, r, errNonGuestOnly)
			return
		}
		if err := s.checkMachine(c, info.ID); err != nil {
			if !asksOwner(err) {
				err = errNonGuestOnly
			}
			s.forbid(w, r, err)
			return
		}
	}
	if r.Context().Err() != nil {
		refuse(w, fault.Ended.At(http.StatusRequestTimeout), "task ended")
		return
	}
	s.logf("bot work: execute %s %q bot=%s by=%s computer=%s", r.PathValue("id"), op.Op, op.Bot, c.ID(), op.Computer)
	switch op.Op {
	case "run":
		if strings.TrimSpace(op.Line) == "" || !cmdline.Known(op.With) {
			refuse(w, fault.BadRequest, "invalid command")
			return
		}
		s.runPlain(w, r, op.Computer, api.TermRun{Line: op.Line, Cwd: op.Cwd, With: op.With})
	case "read", "commit":
		if op.Path == "" || (op.Op == "commit") != (op.Base != "") || passthrough.IsVirtual(op.Path) {
			refuse(w, fault.BadRequest, "invalid path or baseline")
			return
		}
		fold, err := s.localFolder(op.Computer)
		if err != nil {
			s.folderFault(w, r, err)
			return
		}
		path, err := s.pathAt(c, fold, op.Path)
		if err != nil {
			s.folderFault(w, r, err)
			return
		}
		// Leave space for base64 and metadata under the JSON request limit.
		s.serveFileTool(w, r, fold, path, op.FileRequest, 720<<10)
	default:
		refuse(w, fault.BadRequest, "invalid operation")
	}
}
