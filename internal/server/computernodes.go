package server

import (
	"cmp"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kumoSleeping/iridium/internal/access"
	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/fault"
	"github.com/kumoSleeping/iridium/internal/gate"
	"github.com/kumoSleeping/iridium/internal/ident"
	"github.com/kumoSleeping/iridium/internal/store"
)

// Whose word a personal computer takes (docs/may.md "谁替人说话"). A computer is its owner's,
// whichever Iridium it hangs at, and an Iridium says of every turn it sends here whose it is: one
// of its own people, whom it answers for, or a third node's, whom it only names. A name is no
// proof, so for the second kind the owner must take that Iridium's word: by an account of theirs
// bound there, or by allowing it once on a card of their own. Not taken yet, the owner is asked;
// nobody is turned away for good.

// computerNodePrefix keeps the Iridiums an owner takes at their word ("<owner>:<node>", when);
// computerNodeAskPrefix the cards waiting for one.
const (
	computerNodePrefix    = "computer-node:"
	computerNodeAskPrefix = "computer-node-ask:"
	computerNodeNeed      = "computer_node:"
)

func computerNodeKey(owner, node string) string { return owner + ":" + node }

// speaker is the Iridium that says whose h is (turnIdentity takes its word): the one it came from,
// with a Link here or none any more; "" for this one's own.
func (s *Server) speaker(h caller) string {
	if l, _, ok := s.turnLink(h); ok {
		return l.App
	}
	app := h.App
	if h.linkCommand != nil && h.linkCommand.App != "" {
		app = h.linkCommand.App
	} else if h.Web() || h.Host() {
		return ""
	}
	if app == "" || app == s.self || !s.isNodeApp(app) {
		return ""
	}
	return app
}

// answersFor: node may say a turn is id's: its own person, or one with an account bound at both
// (it could name that account as its own).
func (s *Server) answersFor(node string, id gate.Identity) bool {
	if id.App == node {
		return true
	}
	b, ok := s.boundOf(id.ID())
	return ok && s.boundAt(b.Here, node)
}

// boundAt: who, a person here, has an account bound at node.
func (s *Server) boundAt(who, node string) bool {
	return slices.ContainsFunc(s.bindRows(), func(b store.Bind) bool {
		return b.State == store.BindBound && b.Here == who && b.Peer == node
	})
}

// takesWord: owner, a login here, lets node say whose turn uses their computers.
func (s *Server) takesWord(owner, node string) bool {
	if owner == "" || node == "" {
		return false
	}
	return s.boundAt(s.personID(owner), node) || s.st.Kept(computerNodePrefix+computerNodeKey(owner, node)) != ""
}

// asksOwner: err refuses a computer only till its owner takes the asking Iridium's word.
func asksOwner(err error) bool {
	var d *access.Denied
	return errors.As(err, &d) && d.Asks != ""
}

// offers: c may use computer, or its owner is asked as it does: the computers c is told of.
func (s *Server) offers(c caller, computer string) bool {
	err := s.checkMachine(c, computer)
	return err == nil || asksOwner(err)
}

// askComputerNode puts the card before computer's owner: the Iridium c came by names who, a third
// node's person. One card for each Iridium and owner.
func (s *Server) askComputerNode(c caller, computer, who string) {
	node, owner := s.speaker(c), s.computerOwner(computer)
	if node == "" || owner == "" || s.st == nil {
		return
	}
	key := computerNodeAskPrefix + computerNodeKey(owner, node)
	var was api.Need
	if json.Unmarshal([]byte(s.st.Kept(key)), &was) == nil && was.Computer == computer && was.ComputerNode != nil && was.ComputerNode.Who == who {
		return
	}
	name := ""
	if p, ok := s.personProfile(who); ok {
		name = p.Name
	}
	if app, login, ok := ident.Login(who); ok {
		name = cmp.Or(name, s.peerLoginName(app, login, caller{}))
	}
	raw, err := json.Marshal(api.Need{Computer: computer, CreatedAt: time.Now().UnixMilli(),
		ComputerNode: &api.ComputerNodeAsk{Node: node, Who: who, WhoName: name}})
	if err == nil {
		err = s.st.Keep(key, string(raw))
	}
	if err != nil {
		s.logf("server: keeping %s: %v", key, err)
		return
	}
	s.logf("server: %s names %s for %s: its owner is asked", node, who, s.computerName(computer))
	s.asks.poke()
}

// computerNodeNeeds are the cards waiting, each while its computer is still that owner's.
func (s *Server) computerNodeNeeds() []api.Need {
	if s.st == nil {
		return nil
	}
	rows, err := s.st.KeptUnder(computerNodeAskPrefix)
	if err != nil {
		return nil
	}
	var out []api.Need
	for k, raw := range rows {
		tail := strings.TrimPrefix(k, computerNodeAskPrefix)
		owner, node, _ := strings.Cut(tail, ":")
		var n api.Need
		if json.Unmarshal([]byte(raw), &n) != nil || n.ComputerNode == nil || s.computerOwner(n.Computer) != owner {
			continue
		}
		n.ID, n.Kind, n.Name = computerNodeNeed+tail, api.NeedComputerNode, s.computerName(n.Computer)
		n.Asker = n.ComputerNode.Who
		n.ComputerNode.NodeName = cmp.Or(s.nodeName(node), node)
		out = append(out, n)
	}
	slices.SortFunc(out, func(a, b api.Need) int {
		return cmp.Or(cmp.Compare(a.CreatedAt, b.CreatedAt), strings.Compare(a.ID, b.ID))
	})
	return out
}

// answersComputerNode: c is the owner a computer_node card is for, in person.
func (s *Server) answersComputerNode(c caller, id string) bool {
	owner, _, ok := strings.Cut(strings.TrimPrefix(id, computerNodeNeed), ":")
	return ok && owner != "" && webPerson(c) && s.loginHere(c) == owner
}

// answerComputerNode is the owner's answer: allowed, kept (dropComputerNode takes it back);
// denied, the card is gone and the next use asks again.
func (s *Server) answerComputerNode(w http.ResponseWriter, r *http.Request, c caller, id string, allow bool) {
	if !s.answersComputerNode(c, id) {
		s.forbid(w, r, needRefusal(c, api.Need{Kind: api.NeedComputerNode}))
		return
	}
	i := slices.IndexFunc(s.computerNodeNeeds(), func(n api.Need) bool { return n.ID == id })
	if i < 0 {
		refuse(w, fault.NoSuchNeed, "no such need waiting")
		return
	}
	tail := strings.TrimPrefix(id, computerNodeNeed)
	st := api.NeedState{ID: id, Kind: api.NeedComputerNode, State: "denied"}
	if allow {
		if err := s.st.Keep(computerNodePrefix+tail, strconv.FormatInt(time.Now().UnixMilli(), 10)); err != nil {
			s.error(w, r, err)
			return
		}
		st.State = "allowed"
	}
	if err := s.st.ForgetKept(computerNodeAskPrefix + tail); err != nil {
		s.error(w, r, err)
		return
	}
	s.logf("server: %s answered need %s (%s): %s", c.Name, id, st.Kind, st.State)
	s.asks.poke()
	reply(w, http.StatusOK, api.NeedReply{NeedState: st})
}

// computerNodes are the Iridiums owner allowed on a card.
func (s *Server) computerNodes(owner string) []api.ComputerNode {
	rows, err := s.st.KeptUnder(computerNodePrefix + owner + ":")
	if owner == "" || err != nil {
		return nil
	}
	var out []api.ComputerNode
	for k, at := range rows {
		node := strings.TrimPrefix(k, computerNodePrefix+owner+":")
		ms, _ := strconv.ParseInt(at, 10, 64)
		out = append(out, api.ComputerNode{ID: node, Name: cmp.Or(s.nodeName(node), node), At: ms})
	}
	slices.SortFunc(out, func(a, b api.ComputerNode) int { return cmp.Compare(a.At, b.At) })
	return out
}

// dropComputerNode is DELETE /v1/internal/computers/nodes/{node}: the caller no longer takes
// node's word for others at their computers; what runs on it stops.
func (s *Server) dropComputerNode(w http.ResponseWriter, r *http.Request) {
	c := callerOf(r)
	owner := s.loginHere(c)
	if !webPerson(c) || owner == "" {
		s.forbid(w, r, errNotOwner)
		return
	}
	if err := s.st.ForgetKept(computerNodePrefix + computerNodeKey(owner, r.PathValue("node"))); err != nil {
		s.error(w, r, err)
		return
	}
	s.recheckLeases()
	reply(w, http.StatusOK, map[string]bool{"ok": true})
}

// forgetComputerNodes drops what was allowed to and asked for id, an Iridium or a login gone.
func (s *Server) forgetComputerNodes(id string) {
	if s.st == nil || id == "" || !ident.ValidNode(id) && strings.Contains(id, ":") {
		return
	}
	for _, prefix := range []string{computerNodePrefix, computerNodeAskPrefix} {
		rows, err := s.st.KeptUnder(prefix)
		if err != nil {
			continue
		}
		for k := range rows {
			if owner, node, _ := strings.Cut(strings.TrimPrefix(k, prefix), ":"); owner == id || node == id {
				_ = s.st.ForgetKept(k)
			}
		}
	}
}
