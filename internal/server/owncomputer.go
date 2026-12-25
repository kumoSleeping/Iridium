package server

import (
	"cmp"
	"net/http"

	"github.com/kumoSleeping/iridium/internal/access"
	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/ident"
	"github.com/kumoSleeping/iridium/internal/store"
)

// A person's own computers (kumo, 2026-12-02): a login of this node, a guest or not, has computers
// of its own (api.App.Owner). A guest adds one (it allows a computer's pairing,
// which is its own then) and keeps its own: what it opens there (grant), its
// folders, its name and face, its owner (none), removing it. Never another's, nor by an agent;
// the agents' settings there stay a non-guest's.

// webPerson: c is a person (a login of this node), not an agent in its turn.
func webPerson(c caller) bool { return c.Web() && !c.byAgent() }

// ownComputer: c, a person (a login of this node), owns computer ref (its ID or name).
func (s *Server) ownComputer(c caller, ref string) bool {
	if !webPerson(c) || ref == "" {
		return false
	}
	info, ok := s.computerInfo(ref)
	return ok && info.Owner != "" && info.Owner == s.loginHere(c)
}

// errNotOwner: a computer is its users' alone to use; usesComputer says why not
// to one.
var errNotOwner = &access.Denied{What: "using this computer", Need: access.NeedOwner}

// Both file operations and terminal or agent discovery use the target
// Computer's grant. Being able to manage its connection grants no use.
func (s *Server) ownerOnly(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.ownComputer(callerOf(r), r.PathValue("id")) {
			s.forbid(w, r, errNotOwner)
			return
		}
		h(w, r)
	}
}

// errComputerPerson: this machine's own ir, logged in nowhere, speaks as no one: a computer is
// its person's (kumo #4790).
var errComputerPerson = &access.Denied{What: "using a computer", Need: access.NeedLogin, Rule: "a computer is used as its owner"}

// usesComputer: c may use computer ref (its ID or name): its files and folders, a command line
// there. A computer has one rule (kumo #4726, #4755, #4790): it is used in a turn of one of its
// users alone, a person on that login or an agent of a turn of its, a guest's too
// (kumo, 2026-12-07: a guest's agent on the guest's own Mac); this machine's own ir and page as
// the person they are logged in as, none while logged in nowhere. The host, which runs this
// Iridium, is no person's: this machine's own way in, and an agent this Iridium runs, whoever's
// turn, as it runs there already (its shell reaches it; not one whose ir came by an app, c.via: a
// computer's executor, or another Iridium that runs it, the person's its turn is for; #4334).
// What ref names that is no computer: who is no guest, for what comes after to say.
func (s *Server) usesComputer(c caller, ref string) error {
	return s.checkMachine(c, cmp.Or(ref, store.Host))
}

// owns: the request's path value param names a computer c owns.
func (s *Server) owns(param string) func(c caller, r *http.Request) bool {
	return func(c caller, r *http.Request) bool { return s.ownComputer(c, r.PathValue(param)) }
}

// ownBot reports whether c is the creator (owner) of Bot ref, or an agent in a turn of theirs
// (inPerson).
func (s *Server) ownBot(c caller, ref string) bool {
	if !s.actsInPerson(c) || ref == "" {
		return false
	}
	info, ok := s.appRef(ref)
	return ok && isBot(info) && info.Owner != "" && info.Owner == s.loginHere(c)
}

// ownBotMember reports whether who is a Bot of this node ("<self>/bot:<id>") owned by c.
func (s *Server) ownBotMember(c caller, who string) bool {
	node, bot, ok := ident.BotLogin(who)
	return ok && node == s.self && s.ownBot(c, bot)
}

// ownsApp: param names a computer or Bot owned by c.
func (s *Server) ownsApp(param string) func(c caller, r *http.Request) bool {
	return func(c caller, r *http.Request) bool {
		id := r.PathValue(param)
		return s.ownComputer(c, id) || s.ownBot(c, id)
	}
}

// approverOr admits an admin in person or an owner managing their own connection.
func (s *Server) approverOr(ok func(c caller, r *http.Request) bool, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if c := callerOf(r); !s.panel(c) && !ok(c, r) {
			s.forbid(w, r, errApprove)
			return
		}
		h(w, r)
	}
}

// computerJoin: need n asks to pair a new computer (not to renew an app there): one any person
// sees and allows, the computer its own then.
func computerJoin(n api.Need) bool {
	return n.Kind == api.NeedAppJoin && n.Pair != nil && n.Pair.OS != ""
}
