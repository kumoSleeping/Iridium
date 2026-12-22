package server

import (
	"cmp"
	"net/http"
	"strings"

	"github.com/kumoSleeping/iridium/internal/access"
	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/fault"
	"github.com/kumoSleeping/iridium/internal/ident"
	"github.com/kumoSleeping/iridium/internal/store"
)

// ExecUpgradeRequest upgrades a paired computer (authenticated by its own Bearer TOKEN)
// in-place into a pre-approved Link node owned by the same user, so desktop clients turning on
// Agent hosting (`serve --mode=link`) upgrade seamlessly without join codes or manual re-pairing.
type ExecUpgradeRequest struct {
	Node    string   `json:"node"`
	Name    string   `json:"name,omitempty"`
	Offered []string `json:"offered,omitempty"`
}

// ExecUpgradeReply returns the issued Link node token and peer metadata for `POST /v1/internal/serverlinks`.
type ExecUpgradeReply struct {
	Node  string `json:"node"`
	Name  string `json:"name"`
	Owner string `json:"owner"`
	App   string `json:"app"`
	Token string `json:"token"`
}

func (s *Server) execUpgrade(w http.ResponseWriter, r *http.Request) {
	c := callerOf(r)
	info, ok := s.gate().Endpoint(c.App)
	if c.Login != "" || c.Host() || c.socket || c.session != "" || !ok || !s.isComputer(info) {
		s.forbid(w, r, &access.Denied{What: "upgrading a computer connection", Rule: "a computer upgrades itself with its own TOKEN"})
		return
	}
	var req ExecUpgradeRequest
	if !readJSON(w, r, &req) {
		return
	}
	nodeID := strings.TrimSpace(req.Node)
	if !ident.ValidNode(nodeID) || nodeID == s.self {
		refuse(w, fault.BadNode, "valid peer node ID required")
		return
	}
	if info.Owner == "" {
		s.forbid(w, r, &access.Denied{What: "upgrading an unowned computer", Rule: "only a computer with an owner on this Iridium can upgrade in-place"})
		return
	}
	ownerIdent := s.webWho(info.Owner, "")
	if !s.can(ownerIdent, store.Host).Bash {
		s.forbid(w, r, &access.Denied{What: "upgrading a computer to a Link node", Need: access.NeedBash, Rule: "computer owner requires Bash access on this Iridium"})
		return
	}

	// Back rotates a peer's token. A computer may only renew a Link it
	// owns, never take over another login's Link or a different app.
	if prior, exists := s.gate().Endpoint(nodeID); exists && (!isNode(prior) || prior.Owner != info.Owner) {
		s.forbid(w, r, &access.Denied{What: "upgrading a computer connection", Rule: "the Link must belong to the computer owner"})
		return
	}
	var logins []api.PairLogin
	for _, kind := range req.Offered {
		k := strings.TrimSpace(kind)
		if api.Agent(k).Known() {
			logins = append(logins, api.PairLogin{ID: k, Name: k})
		}
	}

	desiredName := cmp.Or(strings.TrimSpace(req.Name), info.Name)
	app, tok, err := (linkLocal{s}).Back(nodeID, desiredName, logins)
	if err != nil {
		s.error(w, r, err)
		return
	}
	if _, err := s.gate().SetOwner(app, info.Owner); err != nil {
		s.error(w, r, err)
		return
	}
	ownerPerson := s.personID(info.Owner)
	s.logf("server: computer %s (%s) upgraded in-place to Link node %s for %s", info.Name, info.ID, app, ownerPerson)
	s.terminalsChanged()
	reply(w, http.StatusOK, ExecUpgradeReply{
		Node:  s.self,
		Name:  s.ownName(),
		Owner: ownerPerson,
		App:   app,
		Token: tok,
	})
}
