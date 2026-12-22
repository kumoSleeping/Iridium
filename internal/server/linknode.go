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
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kumoSleeping/iridium/internal/access"
	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/fault"
	"github.com/kumoSleeping/iridium/internal/files"
	"github.com/kumoSleeping/iridium/internal/gate"
	"github.com/kumoSleeping/iridium/internal/ident"
	serverlink "github.com/kumoSleeping/iridium/internal/link"
	"github.com/kumoSleeping/iridium/internal/satori"
	"github.com/kumoSleeping/iridium/internal/session"
	"github.com/kumoSleeping/iridium/internal/sessions"
	"github.com/kumoSleeping/iridium/internal/store"
)

// What of another Iridium's channels is read here through its link (docs/link.md "重新设计"):
// the faces of its users and channels, the files its messages name. Each is asked of it with this
// one's TOKEN there (link.Client), by one here who reads what it shares (manager).

// ---- faces ----

// nodeFacePath is a face another Iridium names by a path of its own: a person's (gate.AvatarPrefix),
// a channel's or an agent's, an app's login's, a role's, its own; nothing else of it is asked.
// One of an Iridium linked there, as it names it (nodes/{node}/avatar?src=: nodeAsk read through
// it, A to B to C) too.
var nodeFacePath = regexp.MustCompile(`^(?:/_ir/avatar/[^/]+|/v1/internal/channels/[^/]+/avatar|/v1/internal/guilds/[0-9]+/avatar|/v1/internal/apps/[^/]+/logins/[^/]+/avatar|/v1/internal/roles/[^/]+/avatar|/v1/internal/face|/v1/internal/nodes/[^/]+/avatar)$`)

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
// Another Iridium's person reads it too (a face of a node this one links, which the + of a
// channel here lists for it: nodeAsk); faces alone (nodeFacePath).
func (s *Server) nodeAvatarGet(w http.ResponseWriter, r *http.Request) {
	app, err := s.nodeRef(r.PathValue("node"))
	c := callerOf(r)
	if err := s.readsShared(c, app); err != nil && !s.isLinkCaller(c) && !s.manager(c) {
		s.forbid(w, r, err)
		return
	}
	if err == nil && app == "" {
		err = errNoNode
	}
	if placeError(w, err) {
		return
	}
	src := r.URL.Query().Get("src")
	if u, err := url.Parse(src); err == nil && strings.HasPrefix(u.Path, "/v1/internal/guilds/") {
		gid, err := strconv.ParseInt(strings.TrimSuffix(strings.TrimPrefix(u.Path, "/v1/internal/guilds/"), "/avatar"), 10, 64)
		if err != nil || !s.seesRemote(c, app, satori.Audience{Guild: s.cachedGuild(app, gid)}) {
			refuse(w, fault.NotFound, "no avatar")
			return
		}
	}
	s.nodeAvatar(w, r, app, src)
}

// nodeDecline is POST internal/nodes/{node}/guilds/{guild}/decline: group guild (its ID there)
// that Iridium shares with this one, shared no more: that Iridium takes it out of its Link's
// share (sessions.Peer Decline; kumo #440, 2026-12-16). One who reads that group here asks it.
func (s *Server) nodeDecline(w http.ResponseWriter, r *http.Request) {
	// Its share to this whole Iridium: one of this one's not a guest (hasAll), never another's
	// passing by.
	c := callerOf(r)
	if !s.hasAll(c) || s.isLinkCaller(c) || s.viaLink(c) || s.calledAt(c) != "" {
		s.forbid(w, r, errSharedGuest)
		return
	}
	app, err := s.nodeRef(r.PathValue("node"))
	if err == nil && app == "" {
		err = errNoNode
	}
	if placeError(w, err) {
		return
	}
	gid, err := strconv.ParseInt(r.PathValue("guild"), 10, 64)
	if err != nil || gid <= 0 {
		refuse(w, fault.BadRequest, "guild: not a group's ID")
		return
	}
	if !s.seesRemote(c, app, satori.Audience{Guild: s.cachedGuild(app, gid)}) {
		refuse(w, fault.NotFound, "no such group shared here")
		return
	}
	rm := s.far.Remote(app)
	if !rm.Online() {
		placeError(w, s.nodeDown(app))
		return
	}
	if err := rm.Decline(r.Context(), gid); err != nil {
		if errors.Is(err, sessions.ErrOlder) {
			refuse(w, fault.PeerOld, s.nodeName(app)+" is of an older version, which takes no decline")
			return
		}
		s.error(w, r, err)
		return
	}
	s.logf("server: %s declined group %d of %s", c.Name, gid, s.nodeName(app))
	reply(w, http.StatusOK, map[string]bool{"ok": true})
}

// nodeFaceFresh bounds how long an unversioned (?v= omitted) cached remote face is served before
// revalidating upstream with If-None-Match.
var nodeFaceFresh = 30 * time.Second

const maxNodeFaceBytes = 4 << 20

type nodeFaceResult struct {
	img []byte
	v   string
	ok  bool
}

type singleflightCall[V any] struct {
	done chan struct{}
	val  V
	err  error
}

type singleflightGroup[V any] struct {
	mu    sync.Mutex
	calls map[string]*singleflightCall[V]
}

func (g *singleflightGroup[V]) Do(key string, fn func() (V, error)) (V, error) {
	g.mu.Lock()
	if g.calls == nil {
		g.calls = make(map[string]*singleflightCall[V])
	}
	if c, ok := g.calls[key]; ok {
		g.mu.Unlock()
		<-c.done
		return c.val, c.err
	}
	c := &singleflightCall[V]{done: make(chan struct{})}
	g.calls[key] = c
	g.mu.Unlock()

	defer func() {
		g.mu.Lock()
		delete(g.calls, key)
		g.mu.Unlock()
		close(c.done)
	}()
	c.val, c.err = fn()
	return c.val, c.err
}

func (s *Server) forgetNodeFaces(apps ...string) {
	if s == nil {
		return
	}
	for _, app := range apps {
		if app == "" {
			continue
		}
		prefix := "nodeface:" + app + ":"
		s.nodeFaceChecked.Range(func(k, _ any) bool {
			if ks, ok := k.(string); ok && strings.HasPrefix(ks, prefix) {
				s.nodeFaceChecked.Delete(k)
			}
			return true
		})
		if s.st != nil {
			_ = s.st.DeleteAvatarsPrefix(prefix)
		}
	}
}

func faceETagMatches(inm, v string) bool {
	if inm == "" || v == "" {
		return false
	}
	want := `"` + v + `"`
	for part := range strings.SplitSeq(inm, ",") {
		p := strings.TrimPrefix(strings.TrimSpace(part), "W/")
		if p == "*" || p == want {
			return true
		}
	}
	return false
}

// nodeAvatar serves face src of Iridium app, the caller let already.
func (s *Server) nodeAvatar(w http.ResponseWriter, r *http.Request, app, src string) {
	img, v, ok := s.nodeFaceFor(r.Context(), app, src, r.Header.Get("If-None-Match"))
	if !ok {
		refuse(w, fault.NotFound, "no avatar")
		return
	}
	serveFace(w, r, img, v)
}

// nodeFace is face src of Iridium app (a path of its, nodeFacePath): kept here by its path, read
// there again when its version (src's v) is another, or none is given; not connected, the one
// kept. ok false: none (there, or here as it is not connected).
func (s *Server) nodeFace(ctx context.Context, app, src string) (img []byte, v string, ok bool) {
	return s.nodeFaceFor(ctx, app, src, "")
}

func (s *Server) nodeFaceFor(ctx context.Context, app, src, clientINM string) (img []byte, v string, ok bool) {
	u, err := url.Parse(src)
	if err != nil || !nodeFacePath.MatchString(u.EscapedPath()) || slices.ContainsFunc(strings.Split(u.Path, "/"), func(p string) bool { return p == "." || p == ".." }) {
		return nil, "", false
	}
	q := u.Query()
	want, of, far := q.Get("v"), q.Get("of"), q.Get("src")
	ask := url.Values{}
	if of != "" {
		ask.Set("of", of)
	}
	if far != "" {
		ask.Set("src", far)
	}
	if want != "" {
		ask.Set("v", want)
	}
	there := u.EscapedPath()
	if e := ask.Encode(); e != "" {
		there += "?" + e
	}
	key := "nodeface:" + app + ":" + u.EscapedPath() + "?of=" + of + "&src=" + far
	had, hv, found, _ := s.st.Avatar(key)
	if found && want != "" && hv == want {
		return had, hv, true
	}
	if found && want == "" {
		if at, fresh := s.nodeFaceChecked.Load(key); fresh && time.Since(at.(time.Time)) < nodeFaceFresh {
			return had, hv, true
		}
		if faceETagMatches(clientINM, hv) && (s.linkc == nil || func() bool {
			id, linked := s.linkc.Of(app)
			return !linked || !s.linkc.Online(id)
		}()) {
			return had, hv, true
		}
	}
	if s.linkc == nil {
		return had, hv, found
	}
	if id, linked := s.linkc.Of(app); linked && s.linkc.Online(id) {
		res, _ := s.nodeFaceFlight.Do(key+"\x00"+want, func() (nodeFaceResult, error) {
			cur, cv, cfound, _ := s.st.Avatar(key)
			if cfound && want != "" && cv == want {
				return nodeFaceResult{cur, cv, true}, nil
			}
			if cfound && want == "" {
				if at, fresh := s.nodeFaceChecked.Load(key); fresh && time.Since(at.(time.Time)) < nodeFaceFresh {
					return nodeFaceResult{cur, cv, true}, nil
				}
			}
			cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
			defer cancel()
			var hdr http.Header
			if cfound && cv != "" && want == "" {
				hdr = http.Header{"If-None-Match": {`"` + cv + `"`}}
			}
			resp, err := s.linkc.Fetch(cctx, id, there, hdr, nil)
			if err != nil {
				return nodeFaceResult{cur, cv, cfound}, nil
			}
			defer resp.Body.Close()
			switch resp.StatusCode {
			case http.StatusNotModified:
				if cfound {
					s.nodeFaceChecked.Store(key, time.Now())
					return nodeFaceResult{cur, cv, true}, nil
				}
			case http.StatusNotFound:
				if cfound {
					_ = s.st.DeleteAvatar(key)
				}
				s.nodeFaceChecked.Delete(key)
				return nodeFaceResult{}, nil
			case http.StatusOK:
				got, err := io.ReadAll(io.LimitReader(resp.Body, maxNodeFaceBytes+1))
				if err == nil && len(got) <= maxNodeFaceBytes && isFace(got) {
					sum := sha256.Sum256(got)
					ver := cmp.Or(want, hex.EncodeToString(sum[:6]))
					if !cfound || cv != ver || !bytes.Equal(cur, got) {
						if err := s.st.PutAvatar(key, got, ver); err != nil {
							s.logf("server: a face of %s: %v", app, err)
						}
					}
					s.nodeFaceChecked.Store(key, time.Now())
					return nodeFaceResult{got, ver, true}, nil
				}
			}
			return nodeFaceResult{cur, cv, cfound}, nil
		})
		return res.img, res.v, res.ok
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
// shares. A tool image is the same file transfer, identified by the result's
// position and image index instead of a file ref.
func (s *Server) nodeFile(w http.ResponseWriter, r *http.Request, sub string) bool {
	app, ch, ok := s.remoteID(r.PathValue("id"))
	if !ok {
		return false
	}
	if err := s.readsShared(callerOf(r), app); err != nil {
		s.forbid(w, r, err)
		return true
	}
	path := "/v1/internal/sessions/" + url.PathEscape(ch)
	ref := r.PathValue("ref")
	at, link, cut := strings.Cut(ref, "/")
	if sub != "image" {
		if !cut || at != app || !nodeRefOK.MatchString(link) {
			s.fileError(w, r, files.ErrNoRef)
			return true
		}
		path += "/files/" + link
	}
	if sub != "" {
		path += "/" + sub
	}
	id, linked := s.linkc.Of(app)
	if !linked {
		placeError(w, errNoNode)
		return true
	}
	if r.URL.RawQuery != "" {
		path += "?" + r.URL.RawQuery
	}
	as := s.linkLogin(callerOf(r), app)
	resp, err := s.linkc.Fetch(r.Context(), id, path, r.Header, &as)
	if errors.Is(err, serverlink.ErrOffline) {
		placeError(w, s.nodeDown(app))
		return true
	}
	if err != nil {
		s.error(w, r, err)
		return true
	}
	defer resp.Body.Close()
	if sub == "image" && resp.StatusCode == http.StatusUnauthorized {
		resp.StatusCode = http.StatusForbidden
	}
	if sub == "info" && resp.StatusCode == http.StatusOK {
		var f api.FileRef
		if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&f); err != nil {
			s.error(w, r, err)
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
	files.ProxyFileHeaders(w.Header(), r, sub, resp.StatusCode, resp.Header)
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
	if err := s.readsShared(callerOf(r), app); err != nil {
		s.forbid(w, r, err)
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
	as := s.linkLogin(callerOf(r), app)
	resp, err := s.linkc.Fetch(r.Context(), id, path, nil, &as)
	if errors.Is(err, serverlink.ErrOffline) {
		placeError(w, s.nodeDown(app))
		return true
	}
	if err != nil {
		s.error(w, r, err)
		return true
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		s.error(w, r, err)
		return true
	}
	if sub == "" && resp.StatusCode == http.StatusOK {
		var st api.SessionState
		if err := json.Unmarshal(body, &st); err != nil {
			s.error(w, r, err)
			return true
		}
		// As named here: its id, the node it runs on (else the node it came from); nothing of a place there.
		st.ID, st.Node, st.Computer, st.Cwd, st.WorkChannel = r.PathValue("id"), cmp.Or(st.Node, app), "", "", ""
		for i := range st.TurnHolders {
			if st.TurnHolders[i].Avatar != "" {
				st.TurnHolders[i].Avatar = nodeFaceURL(app, st.TurnHolders[i].Avatar)
			}
		}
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
	if err := s.readsShared(callerOf(r), app); err != nil {
		s.forbid(w, r, err)
		return
	}
	s.nodeSent(w, r, app, path, body, fix)
}

// nodeResponse forwards an authorized request as the caller. A non-nil
// response belongs to the caller, which may stream a large body directly.
func (s *Server) nodeResponse(w http.ResponseWriter, r *http.Request, app, path string, body func(nodeIDs, []byte) []byte) *http.Response {
	c := callerOf(r)
	if s.linkc == nil {
		placeError(w, errNoNode)
		return nil
	}
	id, linked := s.linkc.Of(app)
	if !linked {
		placeError(w, errNoNode)
		return nil
	}
	as := s.linkLogin(c, app)
	n := s.nodeIDs(app)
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
	write := r.Method != http.MethodGet && r.Method != http.MethodHead
	if r.Body != nil && write {
		var err error
		// As large as a face's (avatarBody, in base64).
		if in, err = io.ReadAll(http.MaxBytesReader(w, r.Body, 6<<20)); err != nil {
			refuse(w, fault.BadRequest, "the body: "+err.Error())
			return nil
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
		s.error(w, r, err)
		return nil
	}
	if in != nil {
		req.Header.Set("Content-Type", cmp.Or(r.Header.Get("Content-Type"), "application/json"))
	}
	if cb := r.Header.Get(serverlink.CallbackHeader); cb != "" {
		req.Header.Set(serverlink.CallbackHeader, cb)
	}
	if write {
		s.notePeerAct(app, c, as)
	}
	resp, err := s.linkc.Send(r.Context(), id, &as, req)
	if errors.Is(err, serverlink.ErrOffline) {
		placeError(w, s.nodeDown(app))
		return nil
	}
	if err != nil {
		s.error(w, r, err)
		return nil
	}
	// A rejected Link token does not expire the user's local login.
	if resp.StatusCode == http.StatusUnauthorized {
		resp.StatusCode = http.StatusForbidden
	}
	return resp
}

// nodeSent is nodeSend, r's caller let already.
func (s *Server) nodeSent(w http.ResponseWriter, r *http.Request, app, path string, body, fix func(n nodeIDs, raw []byte) []byte) {
	resp := s.nodeResponse(w, r, app, path, body)
	if resp == nil {
		return
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		placeError(w, s.nodeDown(app))
		return
	}
	ok := resp.StatusCode >= 200 && resp.StatusCode < 300
	if ok && r.Method != http.MethodGet && r.Method != http.MethodHead {
		s.invalidateRemoteViews(app, nil)
		s.publishNodeRows()
		s.warmRemoteWatchers(app)
	}
	if ok && fix != nil && json.Valid(raw) {
		raw = fix(s.nodeIDs(app), raw)
	}
	w.Header().Set("Content-Type", cmp.Or(resp.Header.Get("Content-Type"), "application/json"))
	w.WriteHeader(resp.StatusCode)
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
	var bodyFn func(nodeIDs, []byte) []byte
	if sub == "people" {
		bodyFn = s.encodeBotLinkPeople
	}
	s.nodeSend(w, r, app, path, bodyFn, func(n nodeIDs, raw []byte) []byte {
		if sub == "people" {
			var ms api.ChannelMembers
			if json.Unmarshal(raw, &ms) == nil && ms.Channel != "" {
				out, _ := json.Marshal(s.decodeBotLinkMembers(n.members(ms)))
				return out
			}
		}
		raw = nodeJSON(n, raw)
		// Its profile: its id as here; no session of that one's named as if here.
		var p map[string]any
		if sub == "profile" || sub == "" {
			if json.Unmarshal(raw, &p) == nil && p["kind"] == "channel" && p["id"] == ch {
				if r.Method == http.MethodPatch && sub == "" {
					need, _ := p["need"].(string)
					var needFor, needNames []string
					if arr, ok := p["needFor"].([]any); ok {
						for _, v := range arr {
							if str, ok := v.(string); ok {
								needFor = append(needFor, str)
							}
						}
					}
					if arr, ok := p["needNames"].([]any); ok {
						for _, v := range arr {
							if str, ok := v.(string); ok {
								needNames = append(needNames, str)
							}
						}
					}
					fullID := n.app + "/" + ch
					updated := false
					s.remotes.update(s, app, func(rn *remoteNode) {
						for i := range rn.Channels {
							if rn.Channels[i].ID == fullID && rn.Channels[i].Data != nil {
								d := *rn.Channels[i].Data
								d.Needs = need
								d.NeedsFor = needFor
								d.NeedsNames = needNames
								rn.Channels[i].Data = &d
								updated = true
								return
							}
						}
					})
					if updated {
						s.publishNodeRows()
					}
				}
				p["id"] = n.app + "/" + ch
				delete(p, "session")
				raw, _ = json.Marshal(p)
			}
		}
		return raw
	})
	return true
}

// forwardToNode forwards a request targeting ?node=<name|id> to the linked Iridium via nodeSend,
// stripping the node query parameter. Shared by cross-node config endpoints (roles, name pool).
func (s *Server) forwardToNode(w http.ResponseWriter, r *http.Request, path string, fix func(n nodeIDs, raw []byte) []byte) bool {
	node := strings.TrimSpace(r.URL.Query().Get("node"))
	if node == "" {
		return false
	}
	app, err := s.nodeRef(node)
	if placeError(w, err) {
		return true
	}
	if app == "" {
		return false
	}
	q := r.URL.Query()
	q.Del("node")
	r.URL.RawQuery = q.Encode()
	s.nodeSend(w, r, app, path, nil, fix)
	return true
}

// nodeGuard resolves ?node= first: remote targets forward via forwardToNode (the peer enforces its
// own rights); local targets (including ?node=<this node>) require allow(c).
func (s *Server) nodeGuard(path func(*http.Request) string, fix func(nodeIDs, []byte) []byte, allow func(caller) bool, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c := callerOf(r)
		if (c.Web() || c.Host() || c.byAgent()) && s.forwardToNode(w, r, path(r), fix) {
			return
		}
		if !allow(c) {
			if r.Method == http.MethodGet {
				s.forbid(w, r, &access.Denied{Need: access.NeedUser})
				return
			}
			s.forbid(w, r, access.ErrManage)
			return
		}
		h(w, r)
	}
}

// nodeAsk serves r, a read of what is picked from to add an agent (GET internal/agents, roles,
// personas, apps) of another Iridium, there (nodeSend): for a channel of its (?channel=), or for
// one here (?node=, the Iridium by its name or ID, as memberNode has it): what it has to add, its
// faces as here. Another Iridium's person asking for one of a channel here its link shares
// (?channel= with ?node=) reads it as this one's own would: what it sees there it may add
// (memberAdd, nonGuestAt). False: neither names another Iridium.
func (s *Server) nodeAsk(w http.ResponseWriter, r *http.Request, path string) bool {
	return s.nodeAskFix(w, r, path, nodeJSON)
}

func (s *Server) nodeAskFix(w http.ResponseWriter, r *http.Request, path string, fix func(n nodeIDs, raw []byte) []byte) bool {
	q := r.URL.Query()
	app, _, ok := s.remoteID(q.Get("channel"))
	send := s.nodeSend
	if !ok && q.Get("node") != "" {
		node, err := s.nodeRef(q.Get("node"))
		if err != nil {
			placeError(w, err)
			return true
		}
		if node == "" {
			return false
		}
		// Read as this Iridium's own (its host): what that one offers this one, no one's own,
		// and another Iridium's person has no login there.
		if ch := q.Get("channel"); ch != "" && !s.nonGuest(callerOf(r)) {
			c := callerOf(r)
			if !s.nonGuestAt(c, ch) {
				s.forbid(w, r, errSharedGuest)
				return true
			}
			if err := s.checkHop(c, node); err != nil {
				s.forbid(w, r, err)
				return true
			}
			send = s.nodeSent
			host := caller{Identity: gate.HostIdentity, hops: joinHops(s.effectiveHops(c))}
			r = r.WithContext(context.WithValue(gate.NewContext(r.Context(), host.Identity), callerKey{}, host))
		}
		q.Del("node")
		q.Del("channel") // this one's, none of that one's
		r.URL.RawQuery = q.Encode()
		app, ok = node, true
	}
	if !ok {
		return false
	}
	send(w, r, app, path, nil, fix)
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
// quota (nodeSession), its files and images (nodeFile) and uploads (linkuploads.go), read there their own
// way.
func nodeSessionAct(method, sub string) bool {
	first, _, _ := strings.Cut(sub, "/")
	read := method == http.MethodGet || method == http.MethodHead
	return !(read && (sub == "" || sub == "quota" || sub == "image")) && first != "files" && sub != "uploads"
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
// agent of a channel another Iridium shares: its card read and edited there by the same ID
// (nodeSend), that Iridium's to allow; its faces as here. False: {who} is none.
func (s *Server) nodeMember(w http.ResponseWriter, r *http.Request) bool {
	who := r.PathValue("who")
	app, rest, ok := s.remoteID(who)
	if !ok || !strings.HasPrefix(rest, ident.AgentPrefix) {
		return false
	}
	s.nodeSend(w, r, app, "/v1/internal/members/"+url.PathEscape(who), nil, nodeJSON)
	return true
}

// nodeForward forwards r to another Iridium, before any route, where what it names is that one's: a
// command line's run "<node>/<run>" (GET, DELETE internal/shell/{run}; nodeSessionSend names it
// so) read or stopped there. False: r is none of those.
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
	return false
}

// nodeMembers serves internal/channels/{id}/members (GET), …/members/{member} (PATCH, DELETE) of
// {id}, another Iridium's channel ("<node>/<channel>"), done there (nodeSend), its members and
// the senders a wake-up names written whole on both sides; the answer, the channel's members, as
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
		// "self", an agent's own (docs/channels.md "称呼"): its member there, by that one's ID
		// ("<that node>/agent:<session>", docs/node.md "身份").
		if c := callerOf(r); m == "self" && c.session != "" {
			m = ident.AgentOf(app, c.session)
		}
		path += "/" + url.PathEscape(m)
	}
	// An agent here putting itself or a same-node teammate of its active channel into app's channel
	// (docs/link.md "加入"): app may drive it before it is asked (it reads its state as it lets it
	// in); rolled back if app refuses and did not hold it already.
	c := callerOf(r)
	sid, allowHop, err := s.joinsThere(r, c, sub)
	if err != nil {
		s.error(w, r, err)
		return true
	}
	if sid == "" {
		_, allowHop = s.leavesThere(r, c, app, sub)
	}
	if !allowHop {
		if ir := s.calledAt(c); ir != "" && app != s.callerApp(ir) {
			return s.serveTarget(w, r, idViaCaller)
		}
	}
	had := sid == "" || s.heldBy(app, sid)
	if !had {
		if err := s.st.Keep(heldKey(sid, app), s.joinHeldValue(sid)); err != nil {
			s.error(w, r, err)
			return true
		}
	}
	in := false
	send := s.nodeSend
	if allowHop {
		send = s.nodeSent
	}
	send(w, r, app, path, nil, func(n nodeIDs, raw []byte) []byte {
		in = true
		var ms api.ChannelMembers
		if json.Unmarshal(raw, &ms) != nil {
			return raw
		}
		out, _ := json.Marshal(s.decodeBotLinkMembers(n.members(ms)))
		return out
	})
	if !had {
		if !in {
			if err := s.st.ForgetKept(heldKey(sid, app)); err != nil {
				s.logf("server: %s, not let in at %s: %v", sid, app, err)
			}
		} else {
			s.m.Refresh([]string{sid})
		}
	}
	return true
}

// canBringThere reports whether c, an agent hosted here, may put target (itself or a same-node
// teammate in c's active channel) into or take it out of another linked Iridium's channel, and
// whether the call is an allowed 3rd-hop self/teammate migration in a linked turn. Sessions in
// this Iridium's own local channels are never forwarded on a linked turn (TestOwnSessionNotTakenOn).
func (s *Server) canBringThere(ctx context.Context, c caller, target string) (ok, allowHop bool) {
	if c.session == "" || target == "" || s.m == nil {
		return false, false
	}
	if st, err := s.m.State(target); err != nil || st.Channel {
		return false, false
	}
	ir := s.calledAt(c)
	if ir == "" {
		return target == c.session || s.peers(c.session, target), false
	}
	if s.links == nil || s.ch != nil && (len(s.ch.Of(c.session)) > 0 || len(s.ch.Of(target)) > 0) {
		return false, false
	}
	l, found := s.links.Get(ir)
	if !found {
		return false, false
	}
	whose := linkWhose(l)
	callerPeer, ok1 := s.heldValue(whose, c.session)
	targetPeer, ok2 := s.heldValue(whose, target)
	if !ok1 || !ok2 || !callerPeer || !targetPeer {
		return false, false
	}
	if target != c.session && !s.callerChannelHas(ctx, c.session, ir, target) {
		return false, false
	}
	return true, true
}

func (s *Server) callerChannelHas(ctx context.Context, callerSession, ir, target string) bool {
	call, ok := s.route.WorkChannel(callerSession)
	if !ok || call.Channel == "" {
		return false
	}
	raw, err := s.callerDo(ctx, callerSession, ir, http.MethodGet, "/v1/internal/channels/"+url.PathEscape(call.Channel)+"/members", nil)
	if err != nil {
		return false
	}
	var ms api.ChannelMembers
	if json.Unmarshal(raw, &ms) != nil {
		return false
	}
	return slices.ContainsFunc(ms.Members, func(m api.ChannelMember) bool { return m.Session == target })
}

// leavesThere is the session hosted here that r's agent caller takes out of app's channel.
func (s *Server) leavesThere(r *http.Request, c caller, app, sub string) (string, bool) {
	if r.Method != http.MethodDelete || sub != "members" || c.session == "" {
		return "", false
	}
	target := ""
	switch m := r.PathValue("member"); {
	case m == "self":
		target = c.session
	case strings.HasPrefix(m, app+"/"+ident.AgentPrefix):
		target = strings.TrimPrefix(m, app+"/"+ident.AgentPrefix)
	case strings.HasPrefix(m, ident.AgentPrefix):
		target = strings.TrimPrefix(m, ident.AgentPrefix)
	default:
		return "", false
	}
	ok, hop := s.canBringThere(r.Context(), c, target)
	if !ok {
		return "", false
	}
	return target, hop
}

// joinsThere is the session hosted here that r's agent caller puts into another Iridium's channel.
// When c names a local agent session here that is neither itself nor a teammate in c's active
// channel, refuse here instead of forwarding to the peer (where joinsItself would otherwise let in
// a session that peer already holds in another channel).
func (s *Server) joinsThere(r *http.Request, c caller, sub string) (string, bool, error) {
	var req api.NewMember
	if r.Method != http.MethodPost || sub != "members" || r.PathValue("member") != "" || c.session == "" || !peekJSON(r, &req) || req.Session == "" || req.Node != "" {
		return "", false, nil
	}
	ok, hop := s.canBringThere(r.Context(), c, req.Session)
	if !ok {
		if s.m != nil {
			if st, err := s.m.State(req.Session); err == nil && !st.Channel {
				if s.calledAt(c) != "" {
					return "", false, s.thirdHopErr(s.callerApp(s.calledAt(c)), s.effectiveHops(c))
				}
				return "", false, errNotMember
			}
		}
		return "", false, nil
	}
	return req.Session, hop, nil
}

// members is ms, a channel's members as Iridium app gives them, as here: its id "<app>/<id>",
// each member, app and login by its ID as it is (one not this one's own, its node said); nothing
// of a place there.
func (n nodeIDs) members(ms api.ChannelMembers) api.ChannelMembers {
	ms.Channel = n.app + "/" + ms.Channel
	for _, l := range [][]api.ChannelMember{ms.Members, ms.Archived} {
		for i := range l {
			m := &l[i]
			m.Cwd, m.Computer = "", ""
			if m.Node == "" && !n.own(m.Member) {
				m.Node = n.nodeOf(m.Member)
			}
			if m.Avatar != "" {
				m.Avatar = nodeFaceURL(n.app, m.Avatar)
			}
		}
	}
	for i := range ms.Apps {
		ms.Apps[i].Avatar = nodeFaceURL(n.app, ms.Apps[i].Avatar)
	}
	for i := range ms.Logins {
		l := &ms.Logins[i]
		l.Avatar = nodeFaceURL(n.app, l.Avatar)
		if !n.own(l.Member) {
			l.Node = n.nodeOf(l.Member)
		}
	}
	for i := range ms.Bots {
		b := &ms.Bots[i]
		b.Avatar = nodeFaceURL(n.app, b.Avatar)
		if b.Node == "" && !n.own(b.Member) {
			b.Node = n.nodeOf(b.Member)
		}
	}
	return ms
}

// encodeBotLinkPeople rewrites local Bot members ("<self>/<app>/<login>" or "<self>/<app>/*")
// into Link-safe single-segment login IDs ("<self>/bot:<app>.<login>") when updating a remote channel.
func (s *Server) encodeBotLinkPeople(_ nodeIDs, in []byte) []byte {
	var req api.People
	if json.Unmarshal(in, &req) != nil || len(req.People) == 0 {
		return in
	}
	out := make([]string, 0, len(req.People))
	changed := false
	for _, p := range req.People {
		node, app, login, ok := ident.BotLogin(p)
		if ok && node == s.self && s.isBotApp(app) {
			out = append(out, ident.PersonOf(s.self, ident.BotLinkPrefix+app+"."+login))
			changed = true
			continue
		}
		if rest, cut := strings.CutPrefix(p, s.self+"/"); cut {
			if app, star, two := strings.Cut(rest, "/"); two && star == "*" && s.isBotApp(app) {
				if sole, found := s.singleBotLogin(app); found {
					out = append(out, ident.PersonOf(s.self, ident.BotLinkPrefix+app+"."+sole))
					changed = true
					continue
				}
			}
		}
		out = append(out, p)
	}
	if !changed {
		return in
	}
	req.People = out
	raw, err := json.Marshal(req)
	if err != nil {
		return in
	}
	return raw
}

// decodeBotLinkMembers maps this node's own cross-Link Bot entries ("<self>/bot:<app>.<login>")
// back to their local Bot identity and live state.
func (s *Server) decodeBotLinkMembers(ms api.ChannelMembers) api.ChannelMembers {
	// Its people's entries too: the page names the people it puts back by these.
	for i := range ms.Members {
		if app, login, ok := s.ownBotLink(ms.Members[i].Member); ok {
			ms.Members[i].Member = s.loginID(app, login)
		}
	}
	var endpoints []gate.EndpointInfo
	for i := range ms.Bots {
		b := &ms.Bots[i]
		app, login, ok := s.ownBotLink(b.Member)
		if !ok {
			continue
		}
		if endpoints == nil {
			endpoints = s.gate().Access().Endpoints
		}
		b.App, b.ID, b.Node = app, login, ""
		b.Member = s.loginID(app, login)
		if j := slices.IndexFunc(endpoints, func(e gate.EndpointInfo) bool { return e.ID == app }); j >= 0 {
			info := endpoints[j]
			b.Online = info.Online > 0
			b.CreatedAt = msMillis(info.CreatedAt)
			if name, one := s.shownNames()[app+"/"+login]; one {
				b.Name = name
			}
			if face := s.loginAvatarURL(app, login); face != "" {
				b.Avatar = face
			} else if info.Avatar != "" {
				b.Avatar = info.Avatar
			}
		}
	}
	return ms
}

// ownBotLink reads "<self>/bot:<app>.<login>", one of this node's Bots as another Iridium names it.
func (s *Server) ownBotLink(member string) (app, login string, ok bool) {
	rest, ok := strings.CutPrefix(member, s.self+"/"+ident.BotLinkPrefix)
	if !ok {
		return "", "", false
	}
	app, login, ok = strings.Cut(rest, ".")
	if !ok || !s.isBotApp(app) {
		return "", "", false
	}
	return app, login, true
}

func msMillis(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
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
	if err := s.readsShared(c, app); err != nil {
		return err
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
	as := s.linkLogin(c, app)
	resp, err := s.linkc.Send(ctx, id, &as, req)
	if errors.Is(err, serverlink.ErrOffline) {
		return s.nodeDown(app)
	}
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return s.nodeDown(app)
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
	if err := s.nodeGet(ctx, c, app, "/v1/internal/members/"+url.PathEscape(ident.AgentOf(app, sid)), &card); err != nil {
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

// ServeNodeFile is a file of another Iridium's channel read by an internal: URL (satori
// NodeFiler): as GET internal/sessions/{id}/files/{ref} reads it (nodeFile), as the caller.
func (b satoriBackend) ServeNodeFile(w http.ResponseWriter, r *http.Request, _ satori.Caller, id, ref string) bool {
	r.SetPathValue("id", id)
	r.SetPathValue("ref", ref)
	return b.s.nodeFile(w, r, "")
}
