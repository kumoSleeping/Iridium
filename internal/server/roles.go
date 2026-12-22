package server

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/kumoSleeping/iridium/internal/access"
	"github.com/kumoSleeping/iridium/internal/agents"
	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/deliver"
	"github.com/kumoSleeping/iridium/internal/fault"
	serverlink "github.com/kumoSleeping/iridium/internal/link"
	"github.com/kumoSleeping/iridium/internal/place"
	"github.com/kumoSleeping/iridium/internal/session"
	"github.com/kumoSleeping/iridium/internal/store"
)

// Roles (docs/channels.md "角色"): a card kept to start sessions from (a label, a persona, a face, a
// colour, an agentName its agents go by) and, on a bound card, an agent, a model, an effort, dsh's
// preset and a start key (UltraCode) (kumo, 2026-12-08: a quick preset for starting an agent); a
// generic card (no agent) goes on an agent picked elsewhere. No mode, which is the task's (otae,
// 2026-11-21). A role is only that shortcut (kumo, 2026-12-06): a session started from one takes
// copies of its card and its memory, and is independent from then on. 存为角色 copies a
// session's onto a new card or one chosen.

func (s *Server) roleRoutes(mux *http.ServeMux) {
	// Readers (local users, guild guests, linked peers within offered agents) read roles;
	// writes require admin (host admin or linked peer admin within offered agents).
	rolesRoot := func(*http.Request) string { return "/v1/internal/roles" }
	rolePath := func(r *http.Request) string { return "/v1/internal/roles/" + url.PathEscape(r.PathValue("id")) }
	mux.HandleFunc("GET /v1/internal/roles", s.nonGuestOr(s.readsChoices, s.rolesGet))
	mux.HandleFunc("POST /v1/internal/roles", s.nodeGuard(rolesRoot, nodeJSON, s.canAdmin, s.rolePost))
	mux.HandleFunc("PATCH /v1/internal/roles/{id}", s.nodeGuard(rolePath, nodeJSON, s.canAdmin, s.rolePatch))
	mux.HandleFunc("DELETE /v1/internal/roles", s.nonGuestOnly(s.roleUseDelete))
	mux.HandleFunc("DELETE /v1/internal/roles/{id}", s.nodeGuard(rolePath, nil, s.canAdmin, s.roleDelete))
	mux.HandleFunc("GET /v1/internal/roles/{id}/avatar", s.roleFace)
	mux.HandleFunc("GET /v1/internal/personas", s.nonGuestOr(s.readsChoices, s.personasGet))
	mux.HandleFunc("GET /v1/internal/favorites", s.favoritesGet)
	mux.HandleFunc("PUT /v1/internal/favorites", s.favoritesPut)
	mux.HandleFunc("PATCH /v1/internal/favorites", s.favoritesPatch)
}

func linkOffersAgent(l serverlink.Link, agent string) bool {
	return slices.ContainsFunc(l.Offered, func(o serverlink.Offer) bool {
		return string(o.Agent) == agent || o.Login == agent
	})
}

func (s *Server) linkUsesAgent(c caller, l serverlink.Link, agent string) bool {
	if !linkOffersAgent(l, agent) {
		return false
	}
	use, _ := s.agentRights(c, api.Agent(agent))
	return use
}

// roleKind normalizes a card kind: "" / "role" -> "" (role card); "decor" -> "decor" (decor card).
func roleKind(k api.RoleKind) (string, bool) {
	switch strings.TrimSpace(string(k)) {
	case "", string(api.RoleKindRole):
		return "", true
	case string(api.RoleKindDecor):
		return store.RoleKindDecor, true
	default:
		return "", false
	}
}

const errKind = "kind: role or decor"
const errDecorFields = "decor card only keeps agentName, color, avatar and folder"

// roleOut is role r as the API gives it.
func (s *Server) roleOut(r store.Role) api.Role {
	return s.roleOutWith(r, s.knownFaces(), nil)
}

func (s *Server) roleOutWith(r store.Role, faces knownFaces, profs map[string]store.Profile) api.Role {
	key := store.RoleProfileKey(r.ID)
	out := api.Role{ID: r.ID, Kind: api.RoleKind(r.Kind), Name: r.Name, AgentName: r.AgentName, Agent: api.Agent(r.Agent), Model: r.Model, Effort: r.Effort, Preset: r.Preset, Attach: r.Attach, Color: api.Color(r.Color), Folder: r.Folder}
	if r.Kind != store.RoleKindDecor {
		if profs != nil {
			out.Persona = profs[key].Persona
		} else {
			out.Persona = s.st.Profile(key).Persona
		}
		info, _ := agents.Get(out.Agent)
		out.ModelName = cmp.Or(info.Name, r.Agent)
		if api.KnownModel(r.Model) {
			out.ModelName += " " + r.Model
		}
	}
	if _, v, ok := faceIn(faces, key, roleModelKey(r)); ok {
		out.Avatar = "/v1/internal/roles/" + r.ID + "/avatar?v=" + v
	}
	return out
}

var (
	// errNoRole: no role card is the one a ref names.
	errNoRole = fault.New(fault.NoSuchRole, "no such role")
	// errRoleAmbiguous: a ref names several role cards by their label (409 role_ambiguous).
	errRoleAmbiguous = fault.New(fault.RoleAmbiguous, "matches several role cards")
)

// roleIn finds the role ref names in rs: its ID; else the one whose agentName it is (one card alone
// keeps one); else the one whose label it is (any case), errRoleAmbiguous where several have it.
func roleIn(rs []api.Role, ref string) (api.Role, error) {
	for _, r := range rs {
		if r.ID == ref {
			return r, nil
		}
	}
	for _, r := range rs {
		if r.AgentName != "" && strings.EqualFold(r.AgentName, ref) {
			return r, nil
		}
	}
	var named []api.Role
	for _, r := range rs {
		if r.Name != "" && strings.EqualFold(r.Name, ref) {
			named = append(named, r)
		}
	}
	switch len(named) {
	case 0:
		return api.Role{}, fmt.Errorf("%w %q (ir api GET internal/roles)", errNoRole, ref)
	case 1:
		return named[0], nil
	}
	ids := make([]string, len(named))
	for i, r := range named {
		ids[i] = r.ID
		if r.AgentName != "" {
			ids[i] += " (" + r.AgentName + ")"
		}
	}
	return api.Role{}, fmt.Errorf("role %q %w: %s; use the id", ref, errRoleAmbiguous, strings.Join(ids, ", "))
}

// roleBy is the role ref names (roleIn).
func (s *Server) roleBy(ref string) (store.Role, error) {
	if r, ok, err := s.st.Role(ref); err != nil {
		return store.Role{}, err
	} else if ok {
		return r, nil
	}
	rs, err := s.st.Roles()
	if err != nil {
		return store.Role{}, err
	}
	cards := make([]api.Role, len(rs))
	for i, r := range rs {
		cards[i] = api.Role{ID: r.ID, Name: r.Name, AgentName: r.AgentName}
	}
	r, err := roleIn(cards, ref)
	if err != nil {
		return store.Role{}, err
	}
	return rs[slices.IndexFunc(rs, func(x store.Role) bool { return x.ID == r.ID })], nil
}

// roleRefFault answers with what roleBy found wrong.
// errRoleNotOffered: another Iridium's person sets a role here of an agent this Iridium's Link
// does not offer it.
var errRoleNotOffered = &access.Denied{What: "a role of an agent this Link does not offer", Rule: "the Master or an Admin here offers agents in Settings › Link"}

func (s *Server) roleRefFault(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, errNoRole) {
		refuse(w, fault.NotFound, err.Error())
		return
	}
	s.error(w, r, err)
}

func (s *Server) rolesGet(w http.ResponseWriter, r *http.Request) {
	c := callerOf(r)
	q := r.URL.Query()
	// Another Iridium's channel's (?channel=<node>/<ch>): everything asked of it answered there, as
	// that one answers its own channel's hand and + (its roles, its links' roles with ?node=, this
	// person's recent uses there with ?used=).
	if _, _, far := s.remoteID(q.Get("channel")); far && s.nodeAsk(w, r, "/v1/internal/roles") {
		return
	}
	if q.Get("used") == "recent" {
		reply(w, http.StatusOK, s.recentKindUses(r.Context(), s.memberOf(c)))
		return
	}
	if q.Get("used") == "kinds" {
		uses, err := s.st.RoleUses(s.memberOf(c))
		if err != nil {
			s.error(w, r, err)
			return
		}
		out := map[string]int64{}
		for k, at := range uses {
			rest, ok := strings.CutPrefix(k, "far:")
			if !ok {
				continue
			}
			node, kind, ok := strings.Cut(rest, "/kind:")
			if ok && node != "" && kind != "" && at > out[node+"/"+kind] {
				out[node+"/"+kind] = at
			}
		}
		reply(w, http.StatusOK, out)
		return
	}
	// Another Iridium's roles (?node=; with ?channel= one of this one's channels, read as this
	// one's host, nodeAskFix): overlay this caller's usage timestamps recorded when they opened
	// sessions on that node from here.
	if q.Get("node") != "" {
		uses, err := s.st.RoleUses(s.memberOf(c))
		if err != nil {
			s.error(w, r, err)
			return
		}
		if s.nodeAskFix(w, r, "/v1/internal/roles", func(n nodeIDs, raw []byte) []byte {
			raw = nodeJSON(n, raw)
			var rs []api.Role
			if json.Unmarshal(raw, &rs) != nil {
				return raw
			}
			for i := range rs {
				rs[i].Used = max(rs[i].Used, uses["far:"+n.app+"/role:"+rs[i].ID])
			}
			if b, err := json.Marshal(rs); err == nil {
				return b
			}
			return raw
		}) {
			return
		}
	}
	rs, err := s.st.Roles()
	if err != nil {
		s.error(w, r, err)
		return
	}
	// Each with the caller's own last use of it (the empty channel's hand: the one used last first).
	uses, err := s.st.RoleUses(s.memberOf(c))
	if err != nil {
		s.error(w, r, err)
		return
	}
	profs, err := s.st.Profiles("r:")
	if err != nil {
		s.error(w, r, err)
		return
	}
	faces := s.knownFaces()
	l, _, linked := s.turnLink(c)
	filterOffered := linked && q.Get("channel") == ""
	out := make([]api.Role, 0, len(rs))
	for _, x := range rs {
		if filterOffered && x.Agent != "" && !s.linkUsesAgent(c, l, x.Agent) {
			continue
		}
		o := s.roleOutWith(x, faces, profs)
		o.Used = uses[x.ID]
		out = append(out, o)
	}
	reply(w, http.StatusOK, out)
}

// roleModelKey is where the face of the sessions of role r's model is kept: a role with no face
// of its own has it, as a session does.
func roleModelKey(r store.Role) string {
	if r.Agent == "" || r.Model == "" || r.Model == "default" {
		return ""
	}
	return "m:" + r.Agent + ":" + r.Model
}

func (s *Server) roleFace(w http.ResponseWriter, r *http.Request) {
	role, err := s.roleBy(r.PathValue("id"))
	if err != nil {
		s.roleRefFault(w, r, err)
		return
	}
	img, v, ok := s.face(store.RoleProfileKey(role.ID), roleModelKey(role))
	if !ok {
		refuse(w, fault.NotFound, "none")
		return
	}
	serveFace(w, r, img, v)
}

// roleFault answers with an error of a role's.
func (s *Server) roleFault(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, store.ErrAgentName) {
		refuse(w, fault.AgentNameTaken, err.Error())
		return
	}
	s.error(w, r, err)
}

// roleFrom fills r with what session id runs as now: its agent, model, effort, preset and the key
// it runs with pressed (session.StartPick).
func (s *Server) roleFrom(r *store.Role, id string) error {
	st, err := s.ss.State(id)
	if err != nil {
		return err
	}
	if st.Channel || st.Agent == "" {
		return fmt.Errorf("%w: a channel with no agent of its own is no role", session.ErrBadRequest)
	}
	model := cmp.Or(st.Pick, st.Model)
	if model == "default" {
		model = st.Model
	}
	if !api.KnownModel(model) {
		model = "" // a placeholder (pi's "unknown/unknown"): its default
	}
	r.Agent, r.Model, r.Effort, r.Preset = string(st.Agent), model, st.Effort, st.Preset
	r.Attach = s.m.StartPick(st)
	return nil
}

// roleRuns says whether role r may keep what it starts with, as a start would take it (session
// create): an effort its agent has (any where it names none: dsh's are its models'), a preset only
// for an agent with presets (dsh's own list is asked at the start), a key of its start keys
// (Manager.CheckPick). A generic card starts with nothing of its own.
func (s *Server) roleRuns(r store.Role) error {
	if r.Agent == "" {
		return nil
	}
	info, _ := agents.Get(api.Agent(r.Agent))
	if r.Effort != "" && len(info.Caps.Efforts) > 0 && !slices.Contains(info.Caps.Efforts, r.Effort) {
		return fmt.Errorf("%w: %s has no effort %q (%s)", session.ErrBadRequest, info.Name, r.Effort, strings.Join(info.Caps.Efforts, ", "))
	}
	if r.Preset != "" && !info.Presets {
		return fmt.Errorf("%w: %s has no presets", session.ErrBadRequest, cmp.Or(info.Name, r.Agent))
	}
	return s.m.CheckPick(api.Agent(r.Agent), r.Attach)
}

// rolePost keeps a role: from a session (copies of its card, its memory and what it runs, as they
// are now), a new one or over one (req.Over); or as given.
func (s *Server) rolePost(w http.ResponseWriter, r *http.Request) {
	c := callerOf(r)
	var req api.NewRole
	if !readJSON(w, r, &req) {
		return
	}
	if !req.Color.Normalize() {
		s.error(w, r, errColor)
		return
	}
	kind, ok := roleKind(req.Kind)
	if !ok {
		refuse(w, fault.BadRequest, errKind)
		return
	}
	folder, ok := roleFolder(req.Folder)
	if !ok {
		refuse(w, fault.BadRequest, errFolder)
		return
	}
	role := store.Role{Kind: kind, Folder: folder, ID: session.NewChannelID(), Name: strings.TrimSpace(req.Name), AgentName: strings.TrimSpace(req.AgentName), Agent: string(req.Agent), Model: req.Model, Effort: req.Effort, Preset: req.Preset, Attach: req.Attach, Color: string(req.Color),
		Sort: float64(s.rolesSeq.Add(1))}
	if rs, err := s.st.Roles(); err == nil && len(rs) > 0 {
		role.Sort = rs[len(rs)-1].Sort + 1
	}
	id := ""
	var was *store.Role
	// named: a label given; pers: the persona the card gets (the label is only with one).
	named, pers := role.Name != "", ""
	// An agent of another Iridium's channel: what it runs with and its card as that one says
	// (linknode.go roleFromNode); nothing of it kept here by its session.
	var far *nodeCard
	if req.Session != "" {
		var err error
		if app, sid, ok := s.remoteID(req.Session); ok {
			card, e := s.roleFromNode(r.Context(), c, app, sid, &role)
			if answerNode(w, e) {
				return
			}
			if e != nil {
				s.error(w, r, e)
				return
			}
			far = &card
		} else if id, err = s.sessionArg(r.Context(), c, req.Session); err != nil {
			s.error(w, r, err)
			return
		} else if _, err := s.using(c, id); err != nil {
			s.error(w, r, err)
			return
		}
		if req.Over != "" {
			old, err := s.roleBy(req.Over)
			if err != nil {
				s.roleRefFault(w, r, err)
				return
			}
			was = &old
			role.ID, role.Sort, role.Created = old.ID, old.Sort, old.Created
			if req.Kind == "" {
				role.Kind = old.Kind
			}
			role.Name = cmp.Or(role.Name, old.Name)
		}
		if role.Kind == store.RoleKindDecor {
			// Saving a session's appearance as a decor card: appearance only (no agent/model/label/persona).
			if was != nil && was.Kind != store.RoleKindDecor {
				refuse(w, fault.BadRequest, "over: target card is not a decor card")
				return
			}
			role.Name, role.Agent, role.Model, role.Effort, role.Preset, role.Attach = "", "", "", "", "", ""
			if id != "" && role.Color == "" {
				role.Color = s.st.SessionColor(id)
			}
			if was != nil {
				role.Color = cmp.Or(role.Color, was.Color)
				role.Folder = cmp.Or(role.Folder, was.Folder)
				role.AgentName = cmp.Or(role.AgentName, was.AgentName)
			}
		} else {
			if far == nil {
				if err := s.roleFrom(&role, id); err != nil {
					s.error(w, r, err)
					return
				}
			}
			// Over a role: what the session does not say stays the role's (kumo, 2026-12-08): its
			// colour, a model the session names none of, the effort and preset where the session has
			// none set (the effort only while the model is the same), a start key where it has none.
			if was != nil && was.Kind == store.RoleKindDecor {
				refuse(w, fault.BadRequest, "over: target card is a decor card")
				return
			}
			if was != nil && was.Agent != role.Agent {
				refuse(w, fault.BadRequest, "over: a role keeps its agent ("+was.Agent+"), the session is "+role.Agent)
				return
			}
			if was != nil {
				role.Color = cmp.Or(role.Color, was.Color)
				role.Folder = cmp.Or(role.Folder, was.Folder)
				role.AgentName = cmp.Or(role.AgentName, was.AgentName)
				if role.Model == "" {
					role.Model = was.Model
				}
				if role.Effort == "" && role.Model == was.Model {
					role.Effort = was.Effort
				}
				role.Preset = cmp.Or(role.Preset, was.Preset)
				role.Attach = cmp.Or(role.Attach, was.Attach)
			}
			// The persona the card gets (keepCard, keepNodeCard): the session's, else, over a role,
			// the role's. A label only with it: none given, the session's name (else its kind) where
			// there is one, else none; a role's kept over it only so too.
			if far != nil {
				pers = far.persona
			} else if card, err := s.ss.Card(r.Context(), id); err == nil {
				pers = card.Persona
			}
			if strings.TrimSpace(pers) == "" && was != nil {
				pers = s.st.Profile(store.RoleProfileKey(was.ID)).Persona
			}
			switch {
			case strings.TrimSpace(pers) == "" && !named:
				role.Name = ""
			case role.Name == "" && far != nil:
				role.Name = cmp.Or(roleName(far.name), string(role.Agent))
			case role.Name == "":
				role.Name = cmp.Or(roleName(s.ch.Name(id)), string(role.Agent))
			}
		}
	} else if req.Over != "" {
		refuse(w, fault.BadRequest, "over: with session alone")
		return
	} else {
		var err error
		if pers, err = persona(req.Persona); err != nil {
			s.error(w, r, err)
			return
		}
		if role.Kind == store.RoleKindDecor {
			if role.Name != "" || strings.TrimSpace(pers) != "" || role.Agent != "" || role.Model != "" || role.Effort != "" || role.Preset != "" || role.Attach != "" {
				refuse(w, fault.BadRequest, errDecorFields)
				return
			}
		}
	}
	if role.AgentName != "" && !deliver.ValidNick(role.AgentName) {
		refuse(w, fault.BadRequest, "invalid agentName")
		return
	}
	if !validLabel(role.Name) {
		refuse(w, fault.BadRequest, errLabel)
		return
	}
	if role.Name != "" && strings.TrimSpace(pers) == "" {
		refuse(w, fault.BadRequest, errLabelAlone)
		return
	}
	if role.Agent == "" {
		role.Model, role.Effort, role.Preset, role.Attach = "", "", "", ""
	} else if _, ok := agents.Get(api.Agent(role.Agent)); !ok {
		refuse(w, fault.BadRequest, "unknown agent")
		return
	}
	if l, _, linked := s.turnLink(c); linked && role.Agent != "" && !s.linkUsesAgent(c, l, role.Agent) {
		s.forbid(w, r, errRoleNotOffered)
		return
	}
	if err := s.roleRuns(role); err != nil && req.Session == "" {
		s.error(w, r, err)
		return
	}
	if err := s.st.PutRole(role); err != nil {
		s.roleFault(w, r, err)
		return
	}
	key := store.RoleProfileKey(role.ID)
	if far != nil {
		if role.Kind == store.RoleKindDecor {
			far.persona = ""
		}
		if err := s.keepNodeCard(key, *far, was != nil); err != nil {
			s.error(w, r, err)
			return
		}
	} else if id != "" {
		if err := s.keepCard(r.Context(), id, key, was != nil); err != nil {
			s.error(w, r, err)
			return
		}
		if role.Kind == store.RoleKindDecor {
			prof := s.st.Profile(key)
			if prof.Persona != "" || prof.Role != "" {
				prof.Persona, prof.Role = "", ""
				if err := s.st.SetProfile(key, prof); err != nil {
					s.error(w, r, err)
					return
				}
			}
		}
	} else {
		prof := store.Profile{Persona: pers}
		_, err := s.setFace(c, key, &prof, strp(req.Avatar), place.Place{}, "")
		if err == nil {
			err = s.st.SetProfile(key, prof)
		}
		if err != nil {
			_ = s.st.DeleteRole(role.ID)
			s.error(w, r, err)
			return
		}
	}
	s.rolesChanged()
	reply(w, http.StatusOK, s.roleOut(role))
}

// keepNodeCard keeps card, of an agent of another Iridium's channel (roleFromNode), under key (a
// role's): its persona and its face; over a role, what the card has none of stays the role's.
func (s *Server) keepNodeCard(key string, card nodeCard, over bool) error {
	prof := s.st.Profile(key)
	if card.persona != "" || !over {
		prof.Persona = card.persona
	}
	switch {
	case len(card.img) > 0:
		if err := s.st.PutAvatar(key, card.img, card.v); err != nil {
			return err
		}
		prof.Avatar = ""
	case card.avatar != "":
		prof.Avatar = card.avatar
	}
	return s.st.SetProfile(key, prof)
}

// roleName is name as a role may go by (deliver.ValidNick), "" where it may not.
func roleName(name string) string {
	if deliver.ValidNick(name) {
		return name
	}
	return ""
}

// errLabel, errLabelAlone: what a label refused is told. A label goes with a persona: the two are
// the agent's <role> in its system prompt (prompts/templates/profile.tmpl; kumo, 2026-12-15).
const (
	errLabel      = "name: one line, at most 32 characters"
	errLabelAlone = "name (职位) needs a persona: the two are the agent's <role>"
)

// validLabel: a role's label (its 职位) is free text, trimmed: one line, at most 32 characters,
// no control characters; it may be empty (kumo, 2026-12-15).
func validLabel(s string) bool {
	if !utf8.ValidString(s) || utf8.RuneCountInString(s) > 32 {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' {
			return false
		}
	}
	return true
}

// errFolder: what a folder refused is told.
const errFolder = "folder: at most two levels split by /, each one line of 1 to 32 characters"

// roleFolder is folder as a role keeps it: segments split by "/", each trimmed, one line, at most
// 32 characters and not empty; at most two (kumo, 2026-12-15). "" (or blank) is none.
func roleFolder(folder string) (string, bool) {
	if strings.TrimSpace(folder) == "" {
		return "", true
	}
	segs := strings.Split(folder, "/")
	if len(segs) > 2 {
		return "", false
	}
	for i, seg := range segs {
		seg = strings.TrimSpace(seg)
		if seg == "" || !validLabel(seg) {
			return "", false
		}
		segs[i] = seg
	}
	return strings.Join(segs, "/"), true
}

// keepCard makes session id's card, read where it runs (sessions.Sessions.Card, Face), the one
// kept under key (a role's): its persona and the face it is drawn with, its own or, with none, its
// model's (kumo, 2026-11-17: a role kept from a session that had its model's face had none).
// over: kept over a role, whose persona and face stay where the session has
// none of its own (kumo, 2026-12-08).
func (s *Server) keepCard(ctx context.Context, id, key string, over bool) error {
	card, err := s.ss.Card(ctx, id)
	if err != nil {
		return err
	}
	was := s.st.Profile(key)
	wasImg, wasV, wasFace, err := s.st.Avatar(key)
	if err != nil {
		return err
	}
	if err := s.st.DropProfile(key); err != nil {
		return err
	}
	prof := store.Profile{Persona: card.Persona, Avatar: card.Glyph}
	if over && prof.Persona == "" {
		prof.Persona = was.Persona
	}
	switch {
	case card.Glyph != "":
	case card.Face == "" && over && (wasFace || was.Avatar != ""):
		prof.Avatar = was.Avatar
		if wasFace {
			if err := s.st.PutAvatar(key, wasImg, wasV); err != nil {
				return err
			}
		}
	default:
		// Its own image, else its model's.
		if img, v, err := s.ss.Face(ctx, id); err == nil {
			if err := s.st.PutAvatar(key, img, v); err != nil {
				return err
			}
		}
	}
	return s.st.SetProfile(key, prof)
}

// strp is v as a patch's field: nil for none.
func strp(v string) *string {
	if v == "" {
		return nil
	}
	return &v
}

func (s *Server) rolesChanged() {
	s.hub.Set("roles", s.rolesSeq.Add(1))
	s.cardsChanged(true)
}

func (s *Server) rolePatch(w http.ResponseWriter, r *http.Request) {
	c := callerOf(r)
	role, err := s.roleBy(r.PathValue("id"))
	if err != nil {
		s.roleRefFault(w, r, err)
		return
	}
	if l, _, linked := s.turnLink(c); linked && role.Agent != "" && !s.linkUsesAgent(c, l, role.Agent) {
		s.forbid(w, r, errRoleNotOffered)
		return
	}
	var p api.RolePatch
	if !readJSON(w, r, &p) {
		return
	}
	key := store.RoleProfileKey(role.ID)
	wasDecor := role.Kind == store.RoleKindDecor
	if p.Kind != nil {
		k, ok := roleKind(*p.Kind)
		if !ok {
			refuse(w, fault.BadRequest, errKind)
			return
		}
		role.Kind = k
	}
	if role.Kind == store.RoleKindDecor {
		nonEmpty := func(s *string) bool { return s != nil && strings.TrimSpace(*s) != "" }
		if (p.Agent != nil && *p.Agent != "") || nonEmpty(p.Name) || nonEmpty(p.Persona) || nonEmpty(p.Model) || nonEmpty(p.Effort) || nonEmpty(p.Preset) || nonEmpty(p.Attach) {
			refuse(w, fault.BadRequest, errDecorFields)
			return
		}
		if !wasDecor {
			role.Name, role.Agent, role.Model, role.Effort, role.Preset, role.Attach = "", "", "", "", "", ""
		}
	}
	if p.Agent != nil && string(*p.Agent) != role.Agent {
		if _, ok := agents.Get(*p.Agent); !ok && *p.Agent != "" {
			refuse(w, fault.BadRequest, "unknown agent")
			return
		}
		if l, _, linked := s.turnLink(c); linked && *p.Agent != "" && !s.linkUsesAgent(c, l, string(*p.Agent)) {
			s.forbid(w, r, errRoleNotOffered)
			return
		}
		// Each agent has its own models, effort levels, presets and launch keys; a generic card none.
		role.Agent = string(*p.Agent)
		role.Model, role.Effort, role.Preset, role.Attach = "", "", "", ""
	}
	if p.Name != nil {
		if !validLabel(strings.TrimSpace(*p.Name)) {
			refuse(w, fault.BadRequest, errLabel)
			return
		}
		role.Name = strings.TrimSpace(*p.Name)
	}
	if p.Folder != nil {
		f, ok := roleFolder(*p.Folder)
		if !ok {
			refuse(w, fault.BadRequest, errFolder)
			return
		}
		role.Folder = f
	}
	if p.AgentName != nil {
		role.AgentName = strings.TrimSpace(*p.AgentName)
		if role.AgentName != "" && !deliver.ValidNick(role.AgentName) {
			refuse(w, fault.BadRequest, "invalid agentName")
			return
		}
	}
	if p.Color != nil {
		if !p.Color.Normalize() {
			s.error(w, r, errColor)
			return
		}
		role.Color = string(*p.Color)
	}
	for _, f := range []struct {
		to   *string
		from *string
	}{{&role.Model, p.Model}, {&role.Effort, p.Effort}, {&role.Preset, p.Preset}, {&role.Attach, p.Attach}} {
		if f.from != nil && role.Agent != "" {
			*f.to = *f.from
		}
	}
	// What is changed of what it starts with, checked; what is not is left as it is.
	chk := store.Role{Agent: role.Agent}
	for _, f := range []struct {
		given bool
		to    *string
		from  string
	}{{p.Effort != nil, &chk.Effort, role.Effort}, {p.Preset != nil, &chk.Preset, role.Preset}, {p.Attach != nil, &chk.Attach, role.Attach}} {
		if f.given {
			*f.to = f.from
		}
	}
	if err := s.roleRuns(chk); err != nil {
		s.error(w, r, err)
		return
	}
	if p.Sort != nil {
		role.Sort = *p.Sort
	}
	prof := s.st.Profile(key)
	if role.Kind == store.RoleKindDecor {
		prof.Persona, prof.Role = "", ""
	} else if p.Persona != nil {
		v, err := persona(*p.Persona)
		if err != nil {
			s.error(w, r, err)
			return
		}
		prof.Persona = v
	}
	// A label only with a persona (errLabelAlone): the persona cleared clears it; one given
	// without a persona is refused. A card kept before the rule is left as it is till either changes.
	if prof.Persona == "" && p.Persona != nil && p.Name == nil {
		role.Name = ""
	}
	if prof.Persona == "" && role.Name != "" && (p.Name != nil || p.Persona != nil) {
		refuse(w, fault.BadRequest, errLabelAlone)
		return
	}
	if _, err := s.setFace(c, key, &prof, p.Avatar, place.Place{}, ""); err != nil {
		s.error(w, r, err)
		return
	}
	if err := s.st.SetProfile(key, prof); err != nil {
		s.error(w, r, err)
		return
	}
	if err := s.st.PutRole(role); err != nil {
		s.roleFault(w, r, err)
		return
	}
	s.rolesChanged()
	reply(w, http.StatusOK, s.roleOut(role))
}

func (s *Server) roleDelete(w http.ResponseWriter, r *http.Request) {
	c := callerOf(r)
	role, err := s.roleBy(r.PathValue("id"))
	if err != nil {
		s.roleRefFault(w, r, err)
		return
	}
	if l, _, linked := s.turnLink(c); linked && role.Agent != "" && !s.linkUsesAgent(c, l, role.Agent) {
		s.forbid(w, r, errRoleNotOffered)
		return
	}
	if err := s.st.DeleteRole(role.ID); err != nil {
		s.error(w, r, err)
		return
	}
	s.rolesChanged()
	reply(w, http.StatusOK, map[string]any{"ok": true})
}

// decorBy finds a decoration card ref names (by id or agentName).
func (s *Server) decorBy(ref string) (store.Role, error) {
	d, err := s.roleBy(ref)
	if errors.Is(err, errNoRole) {
		return store.Role{}, fmt.Errorf("%w: no such decor card %q", session.ErrBadRequest, ref)
	}
	if err != nil {
		return store.Role{}, err
	}
	if d.Kind != store.RoleKindDecor {
		return store.Role{}, fmt.Errorf("%w: %q is a role card, not a decor card", session.ErrBadRequest, ref)
	}
	return d, nil
}

// asRole fills what req leaves unsaid from the role and/or decor card it names: the role and the
// decor card, if any. A generic role card (no agent) takes req's agent, model, effort, preset and
// key alone (req.Agent required). A decor card overlays appearance only (agentName, color, avatar)
// and may be paired with any role card or bare agent/model. For backwards compatibility, passing a
// decor card in req.Role alone (when req.Decor is empty) treats it as a decor card on req.Agent.
func (s *Server) asRole(req *api.NewSession) (*store.Role, *store.Role, error) {
	none := map[*string]bool{}
	for _, f := range []*string{&req.Model, &req.Effort, &req.Preset, &req.Attach} {
		if *f == api.NoneOfRole {
			*f, none[f] = "", true
		}
	}
	var role, decor *store.Role
	if req.Role != "" {
		r, err := s.roleBy(req.Role)
		if errors.Is(err, errNoRole) {
			return nil, nil, fmt.Errorf("%w: %w", session.ErrBadRequest, err)
		}
		if err != nil {
			return nil, nil, err
		}
		if r.Kind == store.RoleKindDecor {
			if req.Decor != "" {
				return nil, nil, fmt.Errorf("%w: %q is a decor card; pass it in decor alone", session.ErrBadRequest, req.Role)
			}
			if req.Agent == "" {
				return nil, nil, fmt.Errorf("%w: decor card %s has no agent; give agent (and model)", session.ErrBadRequest, cmp.Or(r.AgentName, r.ID))
			}
			req.Role, req.Decor = "", r.ID
			decor = &r
		} else if r.Agent == "" {
			if req.Agent == "" {
				return nil, nil, fmt.Errorf("%w: role %s has no agent; give agent (and model)", session.ErrBadRequest, r.Name)
			}
			role = &r
		} else {
			if req.Agent != "" && string(req.Agent) != r.Agent {
				return nil, nil, fmt.Errorf("%w: role %s is %s, not %s", session.ErrBadRequest, r.Name, r.Agent, req.Agent)
			}
			req.Agent = api.Agent(r.Agent)
			if req.Effort == "" && !none[&req.Effort] && !none[&req.Model] && (req.Model == "" || req.Model == r.Model) {
				req.Effort = r.Effort
			}
			if req.Model == "" && !none[&req.Model] {
				req.Model = r.Model
			}
			if req.Preset == "" && !none[&req.Preset] {
				req.Preset = r.Preset
			}
			if req.Attach == "" && !none[&req.Attach] && s.m.CheckPick(req.Agent, r.Attach) == nil {
				req.Attach = r.Attach
			}
			role = &r
		}
	}
	if req.Decor != "" && decor == nil {
		d, err := s.decorBy(req.Decor)
		if err != nil {
			return nil, nil, err
		}
		decor = &d
	}
	return role, decor, nil
}

// userOf is the member (memberOf) that starts something c asks for: c, or for an agent's ir (via:
// the session it runs in) the one whose turn it runs; false: that is not known.
func (s *Server) userOf(c caller, via string) (string, bool) {
	via = cmp.Or(via, c.session)
	if c.byAgent() || (c.socket && via != "") {
		o, ok := s.originOf(via)
		if !ok {
			return "", false
		}
		return s.memberOf(caller{Identity: o}), true
	}
	return s.memberOf(c), true
}

// carded gives session id, just made and not yet started, the card req asks for: its role's
// card (copy; the role's label is not its name, its agentName is, docs/channels.md "角色"), its
// decor card's appearance overlay (agentName, color, avatar), then what req itself gives.
func (s *Server) carded(c caller, id string, req api.NewSession, role, decor *store.Role) error {
	key := store.ChannelProfileKey(id)
	var preferred string
	var roleColor, decorColor api.Color
	if role != nil {
		preferred = role.AgentName
		roleColor = api.Color(role.Color)
	}
	if decor != nil {
		if decor.AgentName != "" {
			preferred = decor.AgentName
		}
		decorColor = api.Color(decor.Color)
	}
	req.Color = cmp.Or(req.Color, decorColor, roleColor)
	if req.ForChannel && (s.ch.GiveName == nil || req.Nick != "" || preferred != "" || req.Color != "") {
		if err := s.assignPoolNameAndColor(id, req, preferred, decor != nil); err != nil {
			return err
		}
	} else if req.Nick != "" {
		if err := s.ch.SetName(id, req.Nick); err != nil {
			return err
		}
	}
	if role != nil {
		if err := s.st.CopyRole(*role, key); err != nil {
			return err
		}
		// The hand lists the templates this caller started most recently first.
		if who, ok := s.userOf(c, req.Caller); ok {
			if err := s.st.RoleUsed(who, role.ID); err != nil {
				s.logf("server: role %s used: %v", role.ID, err)
			} else {
				s.hub.Set("roles", s.rolesSeq.Add(1))
			}
		}
	}
	if decor != nil {
		if err := s.st.CopyDecor(*decor, key); err != nil {
			return err
		}
	}
	if req.Persona == "" && req.Avatar == "" {
		return nil
	}
	prof := s.st.Profile(key)
	if req.Persona != "" {
		v, err := persona(req.Persona)
		if err != nil {
			return err
		}
		prof.Persona = v
	}
	if _, err := s.setFace(c, key, &prof, strp(req.Avatar), place.Place{App: req.Computer, Path: req.Cwd}, ""); err != nil {
		return err
	}
	return s.st.SetProfile(key, prof)
}

// cardCaller carries the template(s) resolved by asRole through session creation.
type cardCaller struct{}
type sessionCard struct {
	caller caller
	role   *store.Role
	decor  *store.Role
}

const (
	kindUsePrefix  = "kinduse:"
	kindHidePrefix = "kindhide:"
)

func kindUseKey(who, node string, agent api.Agent, model string) string {
	scope := cmp.Or(node, "local")
	slot := cmp.Or(model, "default")
	return kindUsePrefix + who + ":" + scope + ":" + string(agent) + ":" + slot
}

func kindHideKey(who, node string, agent api.Agent, model string) string {
	scope := cmp.Or(node, "local")
	slot := cmp.Or(model, "default")
	return kindHidePrefix + who + ":" + scope + ":" + string(agent) + ":" + slot
}

// roleHideKey hides role card id of node (another Iridium's) from who's hand.
func roleHideKey(who, node, role string) string {
	return kindHidePrefix + who + ":" + node + ":role:" + role
}

// noteKindUse keeps a person's last-used non-role launch configuration (model, effort, preset,
// start key, avatar) keyed by (who, node, agent, model) so the empty channel's hand restores
// exact settings instead of falling back to the agent's default model (kumo, 2026-12-13).
func (s *Server) noteKindUse(who string, u api.KindUse) bool {
	if who == "" || u.Agent == "" {
		return false
	}
	if u.Model == "default" {
		u.Model = ""
	}
	if u.Used == 0 {
		u.Used = time.Now().UnixMilli()
	}
	if u.Avatar == "" && u.Node == "" && u.Model != "" {
		u.Avatar = s.modelFaceURL(u.Agent, u.Model)
	}
	_ = s.st.ForgetKept(kindHideKey(who, u.Node, u.Agent, u.Model))
	key := kindUseKey(who, u.Node, u.Agent, u.Model)
	if prev := s.st.Kept(key); prev != "" && u.Avatar == "" {
		var old api.KindUse
		if json.Unmarshal([]byte(prev), &old) == nil && old.Avatar != "" {
			u.Avatar = old.Avatar
		}
	}
	b, err := json.Marshal(u)
	if err != nil {
		return false
	}
	if err := s.st.Keep(key, string(b)); err != nil {
		s.logf("server: kind use %s: %v", key, err)
		return false
	}
	return true
}

// roleUseDelete removes a non-role launch card or hides a linked-node role card from the caller's
// empty-channel hand (kumo, 2026-12-14). Historical session backfill skips hidden entries until the
// caller explicitly launches that configuration again.
func (s *Server) roleUseDelete(w http.ResponseWriter, r *http.Request) {
	who := s.memberOf(callerOf(r))
	if who == "" {
		refuse(w, fault.BadRequest, "no caller")
		return
	}
	q := r.URL.Query()
	node := strings.TrimSpace(q.Get("node"))
	agent := api.Agent(strings.TrimSpace(q.Get("agent")))
	model := strings.TrimSpace(q.Get("model"))
	if model == "default" {
		model = ""
	}
	role := strings.TrimSpace(q.Get("role"))
	now := time.Now().UnixMilli()

	var hideKey string
	var marker api.KindUse
	if role != "" {
		if node == "" {
			refuse(w, fault.BadRequest, "node required for role hide")
			return
		}
		hideKey = roleHideKey(who, node, role)
		marker = api.KindUse{Node: node, Agent: agent, Role: role, Hidden: true, Used: now}
	} else {
		if agent == "" {
			refuse(w, fault.BadRequest, "agent or role required")
			return
		}
		if err := s.st.ForgetKept(kindUseKey(who, node, agent, model)); err != nil {
			s.error(w, r, err)
			return
		}
		hideKey = kindHideKey(who, node, agent, model)
		marker = api.KindUse{Node: node, Agent: agent, Model: model, Hidden: true, Used: now}
	}
	b, err := json.Marshal(marker)
	if err != nil {
		s.error(w, r, err)
		return
	}
	if err := s.st.Keep(hideKey, string(b)); err != nil {
		s.error(w, r, err)
		return
	}
	s.rolesChanged()
	reply(w, http.StatusOK, map[string]bool{"ok": true})
}

// recentKindUses returns a person's recent non-role agent launch configurations, combining
// explicitly saved snapshots with a backfill from existing local and linked-node sessions opened
// by that person (so models, efforts and avatars used before this snapshot existed are restored),
// followed by Hidden tombstones for cards explicitly removed from the recommended hand.
func (s *Server) recentKindUses(ctx context.Context, who string) []api.KindUse {
	if who == "" {
		return []api.KindUse{}
	}
	hiddenKinds := map[string]bool{}
	var hiddenList []api.KindUse
	if kept, err := s.st.KeptUnder(kindHidePrefix + who + ":"); err == nil {
		for _, raw := range kept {
			var u api.KindUse
			if json.Unmarshal([]byte(raw), &u) != nil || !u.Hidden {
				continue
			}
			if u.Model == "default" {
				u.Model = ""
			}
			if u.Role == "" && u.Agent != "" {
				hiddenKinds[kindUseKey(who, u.Node, u.Agent, u.Model)] = true
			}
			hiddenList = append(hiddenList, u)
		}
	}

	byKey := map[string]api.KindUse{}
	merge := func(u api.KindUse) {
		if u.Agent == "" {
			return
		}
		if u.Model == "default" {
			u.Model = ""
		}
		k := kindUseKey(who, u.Node, u.Agent, u.Model)
		if hiddenKinds[k] {
			return
		}
		if cur, ok := byKey[k]; ok {
			if u.Used > cur.Used {
				if u.Avatar == "" {
					u.Avatar = cur.Avatar
				}
				if u.Effort == "" {
					u.Effort = cur.Effort
				}
				if u.Preset == "" {
					u.Preset = cur.Preset
				}
				if u.Attach == "" {
					u.Attach = cur.Attach
				}
				byKey[k] = u
			} else {
				if cur.Avatar == "" && u.Avatar != "" {
					cur.Avatar = u.Avatar
					byKey[k] = cur
				}
			}
			return
		}
		byKey[k] = u
	}

	faces := s.knownFaces()
	if kept, err := s.st.KeptUnder(kindUsePrefix + who + ":"); err == nil {
		for _, raw := range kept {
			var u api.KindUse
			if json.Unmarshal([]byte(raw), &u) == nil && u.Agent != "" {
				if u.Avatar == "" && u.Node == "" && u.Model != "" {
					u.Avatar = modelFaceURLIn(faces, u.Agent, u.Model)
				}
				merge(u)
			}
		}
	}

	// Backfill from existing local sessions opened by this person (skip role-shaped sessions with
	// a custom persona so roles do not duplicate as bare kind cards).
	owned := func(id string) bool {
		op, ok := s.openerOf(id)
		return ok && s.memberOf(caller{Identity: op}) == who
	}

	if list, err := s.m.List(ctx); err == nil {
		cProfs, _ := s.st.Profiles("c:")
		for _, x := range list {
			if x.Channel || x.Subagent || x.Node != "" || x.Agent == "" || !owned(x.ID) {
				continue
			}
			if cProfs != nil {
				if cProfs[store.ChannelProfileKey(x.ID)].Persona != "" {
					continue
				}
			} else if s.st.Profile(store.ChannelProfileKey(x.ID)).Persona != "" {
				continue
			}
			st, err := s.ss.State(x.ID)
			if err != nil || st == nil {
				continue
			}
			model := cmp.Or(st.Pick, st.Model)
			if !api.KnownModel(model) {
				model = ""
			}
			avatar := sessionFaceURL(st)
			if avatar == "" && model != "" {
				avatar = modelFaceURLIn(faces, x.Agent, model)
			}
			merge(api.KindUse{
				Agent:  x.Agent,
				Model:  model,
				Effort: cmp.Or(st.Effort, st.EffortNow),
				Preset: st.Preset,
				Avatar: avatar,
				Used:   max(x.CreatedAt, x.UpdatedAt),
			})
		}
	}

	// Backfill from existing linked-node (far) sessions opened by this person.
	if farRows, err := s.st.KeptUnder(farPrefix); err == nil {
		for k, raw := range farRows {
			id, ok := strings.CutPrefix(k, farPrefix)
			if !ok || id == "" || !owned(id) {
				continue
			}
			var row farRow
			if json.Unmarshal([]byte(raw), &row) != nil || row.App == "" || row.Login == "" || row.Role != "" {
				continue
			}
			var st *api.SessionState
			if live, ok := s.far.FarLast(id); ok && live != nil {
				st = live
			} else if saved := s.st.Kept(farStatePrefix + id); saved != "" {
				var cp api.SessionState
				if json.Unmarshal([]byte(saved), &cp) == nil {
					st = &cp
				}
			}
			if st == nil || st.Channel || st.Subagent {
				continue
			}
			model := cmp.Or(st.Pick, st.Model)
			if !api.KnownModel(model) {
				model = ""
			}
			merge(api.KindUse{
				Node:   row.App,
				Agent:  api.Agent(row.Login),
				Model:  model,
				Effort: cmp.Or(st.Effort, st.EffortNow),
				Preset: st.Preset,
				Avatar: sessionFaceURL(st),
				Used:   max(st.CreatedAt, st.UpdatedAt),
			})
		}
	}

	out := make([]api.KindUse, 0, len(byKey)+len(hiddenList))
	for _, u := range byKey {
		out = append(out, u)
	}
	slices.SortFunc(out, func(a, b api.KindUse) int {
		if b.Used != a.Used {
			return cmp.Compare(b.Used, a.Used)
		}
		if a.Node != b.Node {
			return cmp.Compare(a.Node, b.Node)
		}
		if a.Agent != b.Agent {
			return cmp.Compare(a.Agent, b.Agent)
		}
		return cmp.Compare(a.Model, b.Model)
	})
	slices.SortFunc(hiddenList, func(a, b api.KindUse) int {
		if a.Node != b.Node {
			return cmp.Compare(a.Node, b.Node)
		}
		if a.Agent != b.Agent {
			return cmp.Compare(a.Agent, b.Agent)
		}
		if a.Role != b.Role {
			return cmp.Compare(a.Role, b.Role)
		}
		return cmp.Compare(a.Model, b.Model)
	})
	return append(out, hiddenList...)
}
