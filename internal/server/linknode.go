package server

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/channel"
	"github.com/kumoSleeping/iridium/internal/files"
	"github.com/kumoSleeping/iridium/internal/gate"
	serverlink "github.com/kumoSleeping/iridium/internal/link"
	"github.com/kumoSleeping/iridium/internal/session"
	"github.com/kumoSleeping/iridium/internal/store"
)

// What of another Iridium's channels is read here through its link (docs/link.md "重新设计"):
// the faces of its users and channels, the files its messages name. Each is asked of it with this
// one's TOKEN there (link.Client), by one here who reads what it shares (manager).

// ---- faces ----

// nodeFacePath is a face another Iridium names by a path of its own: a person's (gate.AvatarPrefix),
// a channel's or an agent's, an app's login's, a role's, its own; nothing else of it is asked.
var nodeFacePath = regexp.MustCompile(`^(?:/_ir/avatar/[^/]+|/v1/internal/channels/[^/]+/avatar|/v1/internal/apps/[^/]+/logins/[^/]+/avatar|/v1/internal/(?:roles|nodes)/[^/]+/avatar|/v1/internal/face)$`)

// nodeFaceURL is face src, a path at Iridium app, as an address here (GET internal/nodes/{app}/
// avatar?src=…, nodeAvatarGet), src's version (v) its own; any other face (none, a data: URL, a
// glyph) as it is.
func nodeFaceURL(app, src string) string {
	if !strings.HasPrefix(src, "/") || strings.HasPrefix(src, "//") {
		return src
	}
	u, err := url.Parse(src)
	if err != nil {
		return src
	}
	q := url.Values{"src": {src}}
	if v := u.Query().Get("v"); v != "" {
		q.Set("v", v)
	}
	return "/v1/internal/nodes/" + url.PathEscape(app) + "/avatar?" + q.Encode()
}

// faces makes each face in v (an "avatar" field) of Iridium app one here (nodeFaceURL).
func (n nodeIDs) faces(v any) {
	switch x := v.(type) {
	case []any:
		for _, e := range x {
			n.faces(e)
		}
	case map[string]any:
		for k, e := range x {
			if t, ok := e.(string); ok && k == "avatar" {
				x[k] = nodeFaceURL(n.app, t)
				continue
			}
			n.faces(e)
		}
	}
}

// nodeAvatarGet is GET internal/nodes/{node}/avatar?src=: face src (a path of its, nodeFacePath)
// of Iridium node (its name, an old name or its app ID), read there and kept here (nodeFace).
func (s *Server) nodeAvatarGet(w http.ResponseWriter, r *http.Request) {
	s.nodeAvatar(w, r, r.PathValue("node"), r.URL.Query().Get("src"))
}

// nodeAvatar serves a face through the named node. A link reading a shared channel may
// relay the face of an agent in it, under that agent's node and ID alone.
func (s *Server) nodeAvatar(w http.ResponseWriter, r *http.Request, node, src string) {
	app, err := s.nodeRef(node)
	if err == nil && app == "" {
		err = errNoNode
	}
	face, valid := parseNodeFace(src, 0)
	c := callerOf(r)
	if !s.readsShared(c, app) {
		link, linked := s.linkOf(c)
		if !valid || !linked || app == "" || face.session == "" || s.far.Far(face.session) != app || !s.linkRecord(link, face.session) {
			forbid(w, errSharedGuest)
			return
		}
	}
	if placeError(w, err) {
		return
	}
	if !valid {
		refuse(w, http.StatusNotFound, "not_found", "no avatar")
		return
	}
	img, v, ok := s.readNodeFace(r.Context(), app, face)
	if !ok {
		refuse(w, http.StatusNotFound, "not_found", "no avatar")
		return
	}
	serveFace(w, r, img, v)
}

// nodeFace is face src of Iridium app (a path of its, nodeFacePath): kept here by its path, read
// there again when its version (src's v) is another, or none is given; not connected, the one
// kept. ok false: none (there, or here as it is not connected).
func (s *Server) nodeFace(ctx context.Context, app, src string) (img []byte, v string, ok bool) {
	face, ok := parseNodeFace(src, 0)
	if !ok {
		return nil, "", false
	}
	return s.readNodeFace(ctx, app, face)
}

type nodeFaceRef struct {
	path, key, version string
	session            string // only a direct agent avatar, for the shared-channel check
}

// A nested src must itself be an avatar path. Each hop consumes one wrapper. The cache
// identity includes the whole source (but not its versions) so two faces never share an entry.
func parseNodeFace(src string, depth int) (nodeFaceRef, bool) {
	const maxHops = 4
	u, err := url.ParseRequestURI(src)
	if err != nil || u.IsAbs() || u.Host != "" || !nodeFacePath.MatchString(u.EscapedPath()) {
		return nodeFaceRef{}, false
	}
	for segment := range strings.SplitSeq(u.EscapedPath(), "/") {
		p, err := url.PathUnescape(segment)
		if err != nil || p == "." || p == ".." || strings.ContainsAny(p, "/\\%") {
			return nodeFaceRef{}, false
		}
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return nodeFaceRef{}, false
	}
	path := u.EscapedPath()
	of := q.Get("of")
	f := nodeFaceRef{path: path, key: path + "?of=" + of, version: q.Get("v")}
	ask := url.Values{}
	if strings.HasPrefix(path, "/v1/internal/nodes/") {
		if depth >= maxHops || len(q["src"]) != 1 {
			return nodeFaceRef{}, false
		}
		inner, ok := parseNodeFace(q.Get("src"), depth+1)
		if !ok {
			return nodeFaceRef{}, false
		}
		ask.Set("src", inner.path)
		f.key = path + "?src=" + url.QueryEscape(inner.key)
	} else if of != "" {
		ask.Set("of", of)
	} else if sid, ok := strings.CutPrefix(u.Path, "/v1/internal/channels/"); ok {
		f.session = strings.TrimSuffix(sid, "/avatar")
	}
	if f.version != "" {
		ask.Set("v", f.version)
	}
	if query := ask.Encode(); query != "" {
		f.path += "?" + query
	}
	return f, true
}

func (s *Server) readNodeFace(ctx context.Context, app string, face nodeFaceRef) (img []byte, v string, ok bool) {
	key := "nodeface:" + app + ":" + face.key
	want := face.version
	had, hv, found, _ := s.st.Avatar(key)
	if found && want != "" && hv == want {
		return had, hv, true
	}
	if id, linked := s.linkc.Of(app); linked && s.linkc.Online(id) {
		cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		got, err := s.linkc.Image(cctx, id, face.path)
		cancel()
		switch {
		case err == nil && got == nil:
			if found {
				_ = s.st.DeleteAvatar(key)
			}
			return nil, "", false
		case err == nil && isFace(got):
			sum := sha256.Sum256(got)
			v := cmp.Or(want, hex.EncodeToString(sum[:6]))
			if err := s.st.PutAvatar(key, got, v); err != nil {
				s.logf("server: a face of %s: %v", app, err)
			}
			return got, v, true
		}
	}
	return had, hv, found
}

// isFace: img is a picture (an SVG one too).
func isFace(img []byte) bool {
	return strings.HasPrefix(http.DetectContentType(img), "image/") || bytes.HasPrefix(bytes.TrimSpace(img), []byte("<svg"))
}

// ---- files ----

// nodeRefOK is a file's ref another Iridium may name (a link's id, a file's ref there): nothing of
// a path in it.
var nodeRefOK = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// nodeFile serves file {ref} ("<node>/<ref>": a file link a message of another Iridium's channel
// names, ir:<node>/<link>, or a file a message of it carries, uploaded there) of channel {id}
// ("<node>/<channel>") as that Iridium gives it
// (sub: "", the file; "thumb"; "info"): read there by this one's link, to one who reads what it
// shares. False: {id} is no other Iridium's channel.
func (s *Server) nodeFile(w http.ResponseWriter, r *http.Request, sub string) bool {
	app, ch, ok := s.remoteID(r.PathValue("id"))
	if !ok {
		return false
	}
	if !s.readsShared(callerOf(r), app) {
		forbid(w, errSharedGuest)
		return true
	}
	ref := r.PathValue("ref")
	at, link, cut := strings.Cut(ref, "/")
	if !cut || at != app || !nodeRefOK.MatchString(link) {
		s.fileError(w, files.ErrNoRef)
		return true
	}
	id, linked := s.linkc.Of(app)
	if !linked {
		placeError(w, errNoNode)
		return true
	}
	path := "/v1/internal/sessions/" + url.PathEscape(ch) + "/files/" + link
	if sub != "" {
		path += "/" + sub
	}
	if r.URL.RawQuery != "" {
		path += "?" + r.URL.RawQuery
	}
	resp, err := s.linkc.Fetch(r.Context(), id, path, r.Header)
	if errors.Is(err, serverlink.ErrOffline) {
		placeError(w, errOffline)
		return true
	}
	if err != nil {
		s.error(w, err)
		return true
	}
	defer resp.Body.Close()
	if sub == "info" && resp.StatusCode == http.StatusOK {
		var f api.FileRef
		if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&f); err != nil {
			s.error(w, err)
			return true
		}
		// As named here.
		f = nodeFileHere(app, f)
		f.Ref = ref
		if files.IsLink(link) {
			f.Path = "ir:" + ref
		}
		reply(w, http.StatusOK, f)
		return true
	}
	h := w.Header()
	for _, k := range []string{"Content-Type", "Content-Length", "Content-Range", "Content-Disposition", "Content-Security-Policy",
		"Accept-Ranges", "Last-Modified", "ETag", "Cache-Control", "X-Content-Type-Options"} {
		if v := resp.Header.Values(k); len(v) > 0 {
			h[k] = v
		}
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
	return true
}

// ---- an agent's state ----

// nodeSession serves GET internal/sessions/{id} (sub "") or …/{id}/quota (sub "quota") of {id},
// "<node>/<session>": an agent of a channel another Iridium shares with this one, as that one gives
// it to another Iridium (nonGuestAt: its state as one not a guest sees it, the quota of
// the account it runs under), read there by this one's link, to one who reads what it shares;
// a state's id and node as named here. False: {id} is of no node.
func (s *Server) nodeSession(w http.ResponseWriter, r *http.Request, sub string) bool {
	app, sid, ok := s.remoteID(r.PathValue("id"))
	if !ok {
		return false
	}
	if !s.readsShared(callerOf(r), app) {
		forbid(w, errSharedGuest)
		return true
	}
	id, linked := s.linkc.Of(app)
	if !linked {
		placeError(w, errNoNode)
		return true
	}
	path := "/v1/internal/sessions/" + url.PathEscape(sid)
	if sub != "" {
		path += "/" + sub
	}
	if r.URL.RawQuery != "" {
		path += "?" + r.URL.RawQuery
	}
	resp, err := s.linkc.Fetch(r.Context(), id, path, nil)
	if errors.Is(err, serverlink.ErrOffline) {
		placeError(w, errOffline)
		return true
	}
	if err != nil {
		s.error(w, err)
		return true
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		s.error(w, err)
		return true
	}
	if sub == "" && resp.StatusCode == http.StatusOK {
		var st api.SessionState
		if err := json.Unmarshal(body, &st); err != nil {
			s.error(w, err)
			return true
		}
		// As named here: its id, the node it is on; nothing of a place there.
		st.ID, st.Node, st.Computer, st.Cwd, st.WorkChannel = r.PathValue("id"), app, "", "", ""
		reply(w, http.StatusOK, st)
		return true
	}
	w.Header().Set("Content-Type", cmp.Or(resp.Header.Get("Content-Type"), "application/json"))
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(body)
	return true
}

// ---- what a person here does in another Iridium's channel ----

// What one here does in a channel another Iridium shares, to it and its agents (docs/link.md
// "谁"; kumo, 2026-12-08: 远端和本地一样): what a member of a channel does to its agents here
// (stop, its model, its wake-up, out…), asked of that Iridium by this one's link as the login
// there of the one who does it (linkLogin), that Iridium's to allow (it takes such a login for a
// guest of the channels the link shares) and to refuse, its refusal the answer.

// nodeSend makes r (its method, its query with this one's ids of app's made app's own, and its
// body, made by body where given) at path of Iridium app as the login there of r's caller, one
// here who reads what it shares (manager): app's answer, its status and its body, a 2xx JSON body
// made as named here by fix (nil: as it is). Not linked, not connected: as placeError has them.
func (s *Server) nodeSend(w http.ResponseWriter, r *http.Request, app, path string, body, fix func(n nodeIDs, raw []byte) []byte) {
	c := callerOf(r)
	if !s.readsShared(c, app) {
		forbid(w, errSharedGuest)
		return
	}
	if s.linkc == nil {
		placeError(w, errNoNode)
		return
	}
	id, linked := s.linkc.Of(app)
	if !linked {
		placeError(w, errNoNode)
		return
	}
	as := s.linkLogin(c)
	n := nodeIDs{app: app, self: s.linkc.Self(id), me: as.ID}
	if as.ID == gate.HostID {
		n.me = ""
	}
	if q := r.URL.Query(); len(q) > 0 {
		for k, vs := range q {
			for i, v := range vs {
				if rest, ok := strings.CutPrefix(v, app+"/"); ok {
					vs[i] = rest
				}
			}
			q[k] = vs
		}
		path += "?" + q.Encode()
	}
	var in []byte
	if r.Body != nil && r.Method != http.MethodGet && r.Method != http.MethodHead {
		var err error
		// As large as a face's (avatarBody, in base64).
		if in, err = io.ReadAll(http.MaxBytesReader(w, r.Body, 6<<20)); err != nil {
			refuse(w, http.StatusBadRequest, "bad_request", "the body: "+err.Error())
			return
		}
		if body != nil && len(bytes.TrimSpace(in)) > 0 {
			in = body(n, in)
		}
	}
	var rd io.Reader = http.NoBody
	if in != nil {
		rd = bytes.NewReader(in)
	}
	req, err := http.NewRequestWithContext(r.Context(), r.Method, path, rd)
	if err != nil {
		s.error(w, err)
		return
	}
	if in != nil {
		req.Header.Set("Content-Type", cmp.Or(r.Header.Get("Content-Type"), "application/json"))
	}
	resp, err := s.linkc.Send(r.Context(), id, &as, req)
	if errors.Is(err, serverlink.ErrOffline) {
		placeError(w, errOffline)
		return
	}
	if err != nil {
		s.error(w, err)
		return
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		placeError(w, errOffline)
		return
	}
	ok := resp.StatusCode >= 200 && resp.StatusCode < 300
	if ok && fix != nil && json.Valid(raw) {
		raw = fix(n, raw)
	}
	// Its TOKEN there is this one's, not the page's: what it does not take is refused, not a
	// login gone here.
	status := resp.StatusCode
	if status == http.StatusUnauthorized {
		status = http.StatusForbidden
	}
	w.Header().Set("Content-Type", cmp.Or(resp.Header.Get("Content-Type"), "application/json"))
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}

// nodeChannel serves internal/channels/{id}/<sub> of {id}, another Iridium's channel
// ("<node>/<channel>"), there (nodeSend), as a guest of it does it there: its profile (GET
// …/profile, PATCH ""), its face (PUT, DELETE …/avatar), its commands read (GET …/scripts,
// …/scripts/{name}/runs); the answer's faces and channels as here (nodeJSON). False: {id} is none.
func (s *Server) nodeChannel(w http.ResponseWriter, r *http.Request, sub string) bool {
	app, ch, ok := s.remoteID(r.PathValue("id"))
	if !ok {
		return false
	}
	path := "/v1/internal/channels/" + url.PathEscape(ch)
	if sub != "" {
		path += "/" + sub
	}
	s.nodeSend(w, r, app, path, nil, func(n nodeIDs, raw []byte) []byte {
		raw = nodeJSON(n, raw)
		// Its profile: its id as here; no session of that one's named as if here.
		var p map[string]any
		if sub == "profile" || sub == "" {
			if json.Unmarshal(raw, &p) == nil && p["kind"] == "channel" && p["id"] == ch {
				p["id"] = n.app + "/" + ch
				delete(p, "session")
				raw, _ = json.Marshal(p)
			}
		}
		return raw
	})
	return true
}

// nodeAsk serves r, a read of what is picked from to add an agent (GET internal/agents, roles,
// personas) of another Iridium, there (nodeSend): for a channel of its (?channel=), or for one
// here (?node=, the Iridium by its name or ID, as memberNode has it): what it has to add, its
// faces as here. False: neither names another Iridium.
func (s *Server) nodeAsk(w http.ResponseWriter, r *http.Request, path string) bool {
	q := r.URL.Query()
	app, _, ok := s.remoteID(q.Get("channel"))
	if !ok && q.Get("node") != "" {
		node, err := s.nodeRef(q.Get("node"))
		if err != nil {
			placeError(w, err)
			return true
		}
		if node == "" {
			return false
		}
		q.Del("node")
		r.URL.RawQuery = q.Encode()
		app, ok = node, true
	}
	if !ok {
		return false
	}
	s.nodeSend(w, r, app, path, nil, nodeJSON)
	return true
}

// nodeJSON is raw, an answer of Iridium n.app's, as here: each face (avatar) one here (faces),
// each "channel" its id here.
func nodeJSON(n nodeIDs, raw []byte) []byte {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return raw
	}
	n.faces(v)
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case []any:
			for _, e := range x {
				walk(e)
			}
		case map[string]any:
			for k, e := range x {
				if t, ok := e.(string); ok && k == "channel" && t != "" {
					x[k] = n.app + "/" + t
					continue
				}
				walk(e)
			}
		}
	}
	walk(v)
	out, err := json.Marshal(v)
	if err != nil {
		return raw
	}
	return out
}

// nodeSessionAct: method sub (internal/sessions/{id}/<sub>) of an agent of another Iridium's
// channel is done there (nodeSend), whatever it is, that Iridium's to allow: but its state and
// quota (nodeSession), its files (nodeFile) and uploads (linkuploads.go), read there their own
// way.
func nodeSessionAct(method, sub string) bool {
	first, _, _ := strings.Cut(sub, "/")
	read := method == http.MethodGet || method == http.MethodHead
	return !(read && (sub == "" || sub == "quota")) && first != "files" && sub != "uploads"
}

// nodeSessionSend is internal/sessions/{id}/<sub> (escaped: rest) of {id}, "<node>/<session>",
// done there (nodeSessionAct): what was given it there (injections) by its channels as here.
func (s *Server) nodeSessionSend(w http.ResponseWriter, r *http.Request, app, sid, rest string) {
	path := "/v1/internal/sessions/" + url.PathEscape(sid)
	if rest != "" {
		path += "/" + rest
	}
	s.nodeSend(w, r, app, path, nil, func(n nodeIDs, raw []byte) []byte {
		// A command line started there: its run as here (nodeForward).
		if rest == "shell" {
			var st api.ShellStarted
			if json.Unmarshal(raw, &st) != nil || st.Run == "" {
				return raw
			}
			st.Run = n.app + "/" + st.Run
			out, _ := json.Marshal(st)
			return out
		}
		var l []map[string]any
		if json.Unmarshal(raw, &l) != nil {
			return raw
		}
		for _, x := range l {
			if ch, ok := x["channel"].(string); ok && ch != "" {
				x["channel"] = n.app + "/" + ch
			}
		}
		out, _ := json.Marshal(l)
		return out
	})
}

// nodeMember serves GET and PATCH internal/members/{who} of {who}, "<node>/agent:<session>", an
// agent of a channel another Iridium shares: its card read and edited there (nodeSend),
// that Iridium's to allow; its faces as here. False: {who} is none.
func (s *Server) nodeMember(w http.ResponseWriter, r *http.Request) bool {
	app, rest, ok := s.remoteID(r.PathValue("who"))
	if !ok || !strings.HasPrefix(rest, "agent:") {
		return false
	}
	s.nodeSend(w, r, app, "/v1/internal/members/"+url.PathEscape(rest), nil, nodeJSON)
	return true
}

// nodeForward forwards r to another Iridium, before any route, where what it names is that one's: a
// command line's run "<node>/<run>" (GET, DELETE internal/shell/{run}; nodeSessionSend names it
// so) read or stopped there, an agent's memories (GET internal/memory, DELETE …/{id} of
// ?session=<node>/<session>) read or forgotten there (nodeSend). False: r is none of those.
func (s *Server) nodeForward(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodDelete {
		return false
	}
	p := r.URL.EscapedPath()
	if esc, ok := strings.CutPrefix(p, "/v1/internal/shell/"); ok && esc != "" && !strings.Contains(esc, "/") {
		run, _ := url.PathUnescape(esc)
		app, there, remote := s.remoteID(run)
		if remote {
			s.nodeSend(w, r, app, "/v1/internal/shell/"+url.PathEscape(there), nil, nil)
		}
		return remote
	}
	id, sub := strings.CutPrefix(p, "/v1/internal/memory/")
	if r.Method == http.MethodGet && p == "/v1/internal/memory" || r.Method == http.MethodDelete && sub && id != "" && !strings.Contains(id, "/") {
		app, _, remote := s.remoteID(r.URL.Query().Get("session"))
		if remote {
			s.nodeSend(w, r, app, p, nil, nodeJSON)
		}
		return remote
	}
	return false
}

// nodeMembers serves internal/channels/{id}/members (GET), …/members/{member} (PATCH, DELETE) of
// {id}, another Iridium's channel ("<node>/<channel>"), done there (nodeSend): the member, and the
// senders a wake-up names, as there (nodeIDs.memberThere); the answer, the channel's members, as
// here (nodeIDs.members). False: {id} is none.
func (s *Server) nodeMembers(w http.ResponseWriter, r *http.Request) bool {
	return s.nodeMembersAt(w, r, "members")
}

// nodeMembersAt is nodeMembers at internal/channels/{id}/<sub>: "members" (GET; POST, an agent
// added there, made there; …/{member} PATCH, DELETE) or "archived" (POST …/{member}, one taken
// out and archived brought back).
func (s *Server) nodeMembersAt(w http.ResponseWriter, r *http.Request, sub string) bool {
	app, ch, ok := s.remoteID(r.PathValue("id"))
	if !ok {
		return false
	}
	path := "/v1/internal/channels/" + url.PathEscape(ch) + "/" + sub
	if m := r.PathValue("member"); m != "" {
		n := nodeIDs{app: app}
		if s.linkc != nil {
			if id, linked := s.linkc.Of(app); linked {
				n.self = s.linkc.Self(id)
			}
		}
		path += "/" + url.PathEscape(n.memberThere(m))
	}
	// What wakes it (PATCH, an agent added), its senders as there.
	body := func(n nodeIDs, raw []byte) []byte {
		var p map[string]json.RawMessage
		var on []api.Trigger
		if json.Unmarshal(raw, &p) != nil || json.Unmarshal(p["on"], &on) != nil || on == nil {
			return raw
		}
		p["on"], _ = json.Marshal(n.triggers(on, n.memberThere))
		out, _ := json.Marshal(p)
		return out
	}
	s.nodeSend(w, r, app, path, body, func(n nodeIDs, raw []byte) []byte {
		var ms api.ChannelMembers
		if json.Unmarshal(raw, &ms) != nil {
			return raw
		}
		out, _ := json.Marshal(n.members(ms))
		return out
	})
	return true
}

// members is ms, a channel's members as Iridium app gives them, as here: its id "<app>/<id>",
// each member as a user of app's is here (memberHere; this one's own as they are, else their node
// said), what wakes an agent by the same names; nothing of a place there. Those archived as
// they are, by the same names.
func (n nodeIDs) members(ms api.ChannelMembers) api.ChannelMembers {
	ms.Channel = n.app + "/" + ms.Channel
	if ms.Me != "" {
		ms.Me, _ = n.memberHere(ms.Me)
	}
	for _, l := range [][]api.ChannelMember{ms.Members, ms.Archived} {
		for i := range l {
			m := &l[i]
			here, own := n.memberHere(m.Member)
			m.Member, m.Cwd, m.Computer, m.Node = here, "", "", ""
			if !own {
				m.Node = n.app
			}
			if m.On != nil {
				m.On = n.triggers(m.On, func(e string) string { x, _ := n.memberHere(e); return x })
			}
			if m.Avatar != "" {
				m.Avatar = nodeFaceURL(n.app, m.Avatar)
			}
		}
	}
	// The apps and logins among its people: an app of app's by "<app>/<id>", its all and each
	// login as members are (memberHere), one not this one's own of its node.
	for i := range ms.Apps {
		a := &ms.Apps[i]
		a.ID, a.Avatar = n.app+"/"+a.ID, nodeFaceURL(n.app, a.Avatar)
		a.Member, _ = n.memberHere(a.Member)
	}
	for i := range ms.Logins {
		l := &ms.Logins[i]
		here, own := n.memberHere(l.Member)
		l.App, l.Member, l.Avatar = n.app+"/"+l.App, here, nodeFaceURL(n.app, l.Avatar)
		if !own {
			l.Node = n.app
		}
	}
	return ms
}

// memberHere is member m of a channel of Iridium app (or a sender a wake-up names) as here: the
// user it is there (an agent "agent:<session>", a person of its pages by its login, a login of an
// app "<app>/<login>") as a user of app's is here (user: "<app>/<id>", this one's own as it is:
// own); everyone and every agent as they are.
func (n nodeIDs) memberHere(m string) (here string, own bool) {
	if m == "" || m == channel.Everyone || m == api.AnyAgent {
		return m, false
	}
	if login, ok := strings.CutPrefix(m, gate.WebApp+"/"); ok && login != "*" {
		m = login
	}
	// All who speak from this one, its app there whole: an app of app's as any ("<app>/<self>/*",
	// memberThere's "<self>/*"), no login of this one's.
	if n.self != "" && m == channel.AppMember(n.self) {
		return n.app + "/" + m, false
	}
	return n.user(m)
}

// memberThere is memberHere the other way: one of app's as a member there ("<app>/agent:<s>" as
// "agent:<s>", a person of its pages "<app>/<login>" as "ir_web/<login>"), one of this one's as
// its login there ("<self>/<id>").
func (n nodeIDs) memberThere(m string) string {
	if m == "" || m == channel.Everyone || m == api.AnyAgent {
		return m
	}
	if rest, ok := strings.CutPrefix(m, n.app+"/"); ok {
		if strings.HasPrefix(rest, "agent:") || strings.Contains(rest, "/") {
			return rest
		}
		return gate.WebApp + "/" + rest
	}
	if login, ok := strings.CutPrefix(m, gate.WebApp+"/"); ok && login != "*" {
		m = login
	}
	return n.self + "/" + m
}

// triggers is on with the senders its messages' wake-ups name made by f.
func (n nodeIDs) triggers(on []api.Trigger, f func(string) string) []api.Trigger {
	out := make([]api.Trigger, len(on))
	for i, t := range on {
		if t.Message != nil {
			m := *t.Message
			m.From = make([]string, len(t.Message.From))
			for j, e := range t.Message.From {
				m.From[j] = f(e)
			}
			t.Message = &m
		}
		out[i] = t
	}
	return out
}

// nodeAnswer is what another Iridium answered a call made there for one here (nodeGet) that it
// did not do: its status and body, the answer here as they are.
type nodeAnswer struct {
	status int
	body   []byte
}

func (e *nodeAnswer) Error() string { return fmt.Sprintf("%d %s", e.status, bytes.TrimSpace(e.body)) }

// nodeGet reads path of Iridium app as the login there of c, one here who reads what it shares,
// into out: a refusal there a *nodeAnswer.
func (s *Server) nodeGet(ctx context.Context, c caller, app, path string, out any) error {
	if !s.readsShared(c, app) {
		return errSharedGuest
	}
	if s.linkc == nil {
		return errNoNode
	}
	id, linked := s.linkc.Of(app)
	if !linked {
		return errNoNode
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, path, nil)
	if err != nil {
		return err
	}
	as := s.linkLogin(c)
	resp, err := s.linkc.Send(ctx, id, &as, req)
	if errors.Is(err, serverlink.ErrOffline) {
		return errOffline
	}
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return errOffline
	}
	if resp.StatusCode != http.StatusOK {
		return &nodeAnswer{status: resp.StatusCode, body: raw}
	}
	return json.Unmarshal(raw, out)
}

// answerNode answers with err where another Iridium refused (nodeAnswer); false: it did not.
func answerNode(w http.ResponseWriter, err error) bool {
	var e *nodeAnswer
	if !errors.As(err, &e) {
		return false
	}
	status := e.status
	if status == http.StatusUnauthorized {
		status = http.StatusForbidden
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(e.body)
	return true
}

// nodeCard is what a role kept from an agent of another Iridium's channel takes of its card
// there (roleFromNode): its name, its persona, its face (an image, v its version; or an emoji or
// a colour).
type nodeCard struct {
	name, persona, avatar string
	img                   []byte
	v                     string
}

// roleFromNode makes r what agent sid of a channel Iridium app shares runs with, as its state
// there says, and gives its card there (docs/link.md "谁": 存为角色 keeps a role here, of what
// that one says of it), both read by this one's link as c's login there. Its memory is that
// one's: none kept.
func (s *Server) roleFromNode(ctx context.Context, c caller, app, sid string, r *store.Role) (nodeCard, error) {
	var st api.SessionState
	if err := s.nodeGet(ctx, c, app, "/v1/internal/sessions/"+url.PathEscape(sid), &st); err != nil {
		return nodeCard{}, err
	}
	if st.Channel || st.Agent == "" {
		return nodeCard{}, fmt.Errorf("%w: a channel with no agent of its own is no role", session.ErrBadRequest)
	}
	var card api.MemberCard
	if err := s.nodeGet(ctx, c, app, "/v1/internal/members/"+url.PathEscape(store.AgentMember(sid)), &card); err != nil {
		return nodeCard{}, err
	}
	model := cmp.Or(st.Pick, st.Model)
	if model == "default" {
		model = st.Model
	}
	if !api.KnownModel(model) {
		model = ""
	}
	r.Agent, r.Model, r.Effort, r.Preset = string(st.Agent), model, st.Effort, st.Preset
	out := nodeCard{name: cmp.Or(card.Name, st.AgentName), persona: card.Persona}
	switch {
	case strings.HasPrefix(card.Avatar, "/"):
		// Its face, a path there: read by the link (nodeFace).
		if img, v, ok := s.nodeFace(ctx, app, card.Avatar); ok {
			out.img, out.v = img, v
		}
	default:
		out.avatar = card.Avatar
	}
	return out, nil
}
