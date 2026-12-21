package server

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"slices"
	"strconv"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/folder"
	"github.com/kumoSleeping/iridium/internal/gate"
	serverlink "github.com/kumoSleeping/iridium/internal/link"
	"github.com/kumoSleeping/iridium/internal/place"
	"github.com/kumoSleeping/iridium/internal/session"
	"github.com/kumoSleeping/iridium/internal/sessions"
	"github.com/kumoSleeping/iridium/internal/store"
)

var errNoExecutors = errors.New("no executors here")

// folder is the files at place at for c: this computer's (placeHere), a connected computer's
// through its executor, another Iridium's linked here (its host or a bound/shared computer there)
// over its HTTP file routes (nodeFolder), or a computer of the Iridium that called c's turn over
// its file routes (callerFiles). The one place that tells them apart.
func (s *Server) folder(ctx context.Context, c caller, at placeAt) (folder.Folder, error) {
	switch at.Kind {
	case placeHere:
		return s.localFolder("")
	case placeNode:
		return s.nodeFolder(ctx, c, at.ID, at.Computer)
	case placeCaller:
		ir := s.calledAt(c)
		return folder.Node(at.ID, "", callerFiles{s: s, ir: ir, session: c.session, name: at.ID}, nil), nil
	}
	return s.localFolder(at.ID)
}

// localFolder is the files at a place of this Iridium's own by its app ID: "" this computer's,
// else a connected computer's through its executor.
func (s *Server) localFolder(id string) (folder.Folder, error) {
	if id == "" {
		return folder.Host(s.files), nil
	}
	if s.Remote == nil {
		return nil, errNoExecutors
	}
	mc := s.Remote.Find(id)
	if mc == nil {
		return nil, fmt.Errorf("%w: %s", errOffline, s.offlineText(id))
	}
	hi, ok := mc.Hello()
	if !ok {
		return nil, fmt.Errorf("%w: %s", errOffline, s.offlineText(id))
	}
	return folder.Computer(mc, hi), nil
}

// nodeFolder forwards file operations at node (another Iridium linked here, its app ID) and
// computer (its name there, "" its host) over Link HTTP to that peer's /v1/internal/files* routes
// as c's Link login (linkLogin), so the peer authorizes every call live through its own uses().
func (s *Server) nodeFolder(_ context.Context, c caller, node, computer string) (folder.Folder, error) {
	if s.far != nil {
		rm := s.far.Remote(node)
		if !rm.Online() {
			return nil, fmt.Errorf("%w: %s", errOffline, s.nodeName(node))
		}
		if !rm.Gives(sessions.GivesHTTPFiles) {
			return nil, fmt.Errorf("%w: %s: 对方版本过旧", errOffline, s.nodeName(node))
		}
	}
	linkID, linked := "", false
	if s.linkc != nil {
		linkID, linked = s.linkc.Of(node)
	}
	if !linked {
		return nil, fmt.Errorf("%w: %s", errOffline, s.nodeName(node))
	}
	f := nodeFiles{
		s:      s,
		c:      c,
		node:   node,
		linkID: linkID,
		pre:    place.At(computer, node),
	}
	return folder.Node(node, computer, f, nil), nil
}

// nodeFiles reaches a linked Iridium's files over Link HTTP (/v1/internal/files*) as c's linkLogin.
type nodeFiles struct {
	s      *Server
	c      caller
	node   string
	linkID string
	pre    string
}

func (x nodeFiles) do(ctx context.Context, method, route, path string, q url.Values, body io.Reader, size int64) ([]byte, error) {
	if q == nil {
		q = url.Values{}
	}
	q.Set("path", place.Join(x.pre, path))
	rd := body
	hasBody := body != nil
	if hasBody && size == 0 {
		rd = http.NoBody
	}
	req, err := http.NewRequestWithContext(ctx, method, "/v1/internal/"+route+"?"+q.Encode(), rd)
	if err != nil {
		return nil, err
	}
	if hasBody {
		req.ContentLength = size
		req.Header.Set("Content-Type", "application/octet-stream")
	}
	if x.c.byAgent() && x.c.session != "" && x.c.linkCommand == nil && x.s.turnRevoked(x.c.session) {
		return nil, errNonGuestOnly.Doing("using " + x.s.nodeName(x.node)).Because("all permissions on this turn were revoked")
	}
	as := x.s.linkLogin(x.c, x.node)
	if hasBody && size > 0 && route == "files/write" && x.c.byAgent() && x.c.session != "" && x.c.linkCommand == nil {
		startedFor := as
		req.GetBody = nil
		req.Body = io.NopCloser(folder.CheckStream(rd, size, func() error {
			if x.s.turnRevoked(x.c.session) {
				return errNonGuestOnly.Doing("using " + x.s.nodeName(x.node)).Because("all permissions on this turn were revoked")
			}
			cur := x.s.linkLogin(x.c, x.node)
			if cur.For == startedFor.For && (cur.Holders != nil) == (startedFor.Holders != nil) && slices.Equal(cur.Holders, startedFor.Holders) && cur.Limited == startedFor.Limited {
				return nil
			}
			// The active holder behind the Link login changed mid-transfer; confirm live with the
			// peer that the remaining holder is still allowed before streaming further bytes (#400).
			if _, err := x.FolderStat(ctx, path); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			startedFor = cur
			return nil
		}))
	}
	resp, err := x.s.linkc.Send(ctx, x.linkID, &as, req)
	if errors.Is(err, serverlink.ErrOffline) {
		return nil, x.s.offlineErr(x.node)
	}
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, sessions.MaxFolderRead+1<<20))
	if err != nil {
		return nil, x.s.offlineErr(x.node)
	}
	status := resp.StatusCode
	if status == http.StatusUnauthorized {
		status = http.StatusForbidden
	}
	if status >= 300 {
		return nil, callerRefusal(status, raw)
	}
	return raw, nil
}

func (x nodeFiles) FolderList(ctx context.Context, path string) (api.DirListing, error) {
	return x.list(ctx, path, nil)
}

func (x nodeFiles) FolderBrowse(ctx context.Context, path string) (api.DirListing, error) {
	return x.list(ctx, path, url.Values{"browse": {"1"}})
}

func (x nodeFiles) list(ctx context.Context, path string, q url.Values) (api.DirListing, error) {
	b, err := x.do(ctx, http.MethodGet, "files", path, q, nil, 0)
	if err != nil {
		return api.DirListing{}, err
	}
	var l api.DirListing
	if err := json.Unmarshal(b, &l); err != nil {
		return api.DirListing{}, err
	}
	if _, rest, ok := place.Split(l.Path); ok {
		l.Path = rest
	}
	return l, nil
}

func (x nodeFiles) FolderRoots(ctx context.Context) ([]string, error) {
	b, err := x.do(ctx, http.MethodGet, "files", "", url.Values{"roots": {"1"}}, nil, 0)
	if err != nil {
		return nil, err
	}
	var roots []string
	if err := json.Unmarshal(b, &roots); err != nil {
		return nil, err
	}
	return roots, nil
}

func (x nodeFiles) FolderStat(ctx context.Context, path string) (api.DirEntry, error) {
	b, err := x.do(ctx, http.MethodGet, "files/stat", path, nil, nil, 0)
	if err != nil {
		return api.DirEntry{}, err
	}
	var e api.DirEntry
	return e, json.Unmarshal(b, &e)
}

func (x nodeFiles) FolderRead(ctx context.Context, path string, offset, length int64) ([]byte, error) {
	q := url.Values{"offset": {strconv.FormatInt(offset, 10)}, "length": {strconv.FormatInt(length, 10)}}
	return x.do(ctx, http.MethodGet, "files/read", path, q, nil, 0)
}

func (x nodeFiles) FolderWrite(ctx context.Context, path string, r io.Reader, size int64) error {
	q := url.Values{"size": {strconv.FormatInt(size, 10)}}
	_, err := x.do(ctx, http.MethodPut, "files/write", path, q, r, size)
	return err
}

func (x nodeFiles) FolderMkdir(ctx context.Context, path string) error {
	_, err := x.do(ctx, http.MethodPost, "files/mkdir", path, nil, nil, 0)
	return err
}

func (x nodeFiles) FolderCommit(ctx context.Context, path, base string, data []byte) error {
	_, err := x.do(ctx, http.MethodPut, "files/commit", path, url.Values{"base": {base}}, bytes.NewReader(data), int64(len(data)))
	return err
}

// mayReachNode checks 3-node hop eligibility for c before forwarding a files, terminals, or
// desktop request to node; the peer's own checkMachine performs all permission checks.
func (s *Server) mayReachNode(c caller, node string) error {
	if err := s.checkHop(c, node); err != nil {
		return err
	}
	if ir := s.calledAt(c); ir != "" && node != s.callerApp(ir) {
		if _, ok := s.resolvePeerCaller(c); !ok {
			return s.thirdHopErr(node, s.effectiveHops(c))
		}
		return nil
	}
	if c.Host() || c.Web() || s.viaLink(c) || s.isLinkCaller(c) {
		return nil
	}
	// A visiting member may wake an agent running on the channel node itself.
	if c.byAgent() && c.Node && c.App != "" {
		return nil
	}
	if c.session != "" && node != "" && node == c.App {
		return nil
	}
	return errNonGuestOnly
}

// folderFor is the folder at place at for c, wrapped with folder.Checked so every call, streamed
// piece and final commit re-verifies s.checkMachine.
func (s *Server) folderFor(ctx context.Context, c caller, at placeAt, own bool) (folder.Folder, error) {
	switch at.Kind {
	case placeCaller:
		if s.calledAt(c) == "" {
			return nil, errOffline
		}
		fold, err := s.folder(ctx, c, at)
		if err != nil {
			return nil, err
		}
		return folder.Checked(fold, func() (bool, []string, error) {
			ir := s.calledAt(c)
			if ir == "" {
				return false, nil, errOffline
			}
			if c.byAgent() && c.session != "" && c.linkCommand == nil && s.turnRevoked(c.session) {
				return false, nil, errNonGuestOnly.Doing("using " + s.nodeName(s.callerApp(ir))).Because("all permissions on this turn were revoked")
			}
			return true, nil, nil
		}), nil
	case placeNode:
		if err := s.mayReachNode(c, at.ID); err != nil {
			return nil, err
		}
		return s.folder(ctx, c, at)
	}
	if own && at.ID == s.ownPlace(c) {
		return s.folder(ctx, c, at)
	}
	machine := cmp.Or(at.ID, store.Host)
	if err := s.checkMachine(c, machine); err != nil {
		return nil, err
	}
	fold, err := s.folder(ctx, c, at)
	if err != nil {
		return nil, err
	}
	return folder.Checked(fold, func() (bool, []string, error) {
		if err := s.checkMachine(c, machine); err != nil {
			return false, nil, err
		}
		return true, nil, nil
	}), nil
}

// folderAt is folderFor's folder at place at for the request's caller; it has answered when nil.
func (s *Server) folderAt(w http.ResponseWriter, r *http.Request, at placeAt) folder.Folder {
	fold, err := s.folderFor(r.Context(), callerOf(r), at, false)
	if err != nil {
		s.folderFault(w, r, err)
	}
	return fold
}

// placeFolder is the folder at c's place and the whole path there (pathAt): path as written
// (<computer>@<node>:<path>).
func (s *Server) placeFolder(ctx context.Context, c caller, path string) (folder.Folder, string, error) {
	at, p, err := s.placeOf(c, path)
	if err != nil {
		return nil, "", err
	}
	fold, err := s.folderFor(ctx, c, at, false)
	if err != nil {
		return nil, "", err
	}
	p, err = s.pathAt(c, fold, p)
	return fold, p, err
}

// folderPlace is placeFolder for a request; it has answered when the folder is nil.
func (s *Server) folderPlace(w http.ResponseWriter, r *http.Request, path string) (folder.Folder, string) {
	fold, p, err := s.placeFolder(r.Context(), callerOf(r), path)
	if err != nil {
		s.folderFault(w, r, err)
		return nil, ""
	}
	return fold, p
}

// pathAt is p as a whole path at fold (<computer>@<node>:p too, fold's): ~ and ~/… its home, a
// relative one from the caller's session's folder when that runs at fold, else from its home
// (kumo, #4457).
func (s *Server) pathAt(c caller, fold folder.Folder, p string) (string, error) {
	if name, path, ok := place.Split(p); ok {
		at, err := s.placeID(c, name)
		switch {
		case err != nil:
			return "", err
		case at.ID != fold.App() || gate.NameKey(at.Computer) != gate.NameKey(folderComputer(fold)):
			return "", fmt.Errorf("%w: %s is at %s, not here", session.ErrBadRequest, p, name)
		}
		p = path
	}
	p = fold.Native(p)
	if fold.IsAbs(p) {
		return p, nil
	}
	if bm, cwd, ok := s.base(c); ok && bm == fold.App() {
		return fold.Join(cwd, p), nil
	}
	if p == "" || p == "." {
		p = "~"
	} else {
		p = fold.Native("~/" + p)
	}
	if p = fold.Native(p); fold.IsAbs(p) {
		return p, nil
	}
	return "", errWhole(p)
}

// placeOut is path at fold as an answer to c writes it: whole (placePrefix; at another Iridium's
// computer <computer>@<node>), so that what is answered is asked again as it is.
func (s *Server) placeOut(c caller, fold folder.Folder, path string) string {
	if path == "" {
		return path
	}
	if comp := folderComputer(fold); comp != "" {
		return place.Join(place.At(comp, s.nodeName(fold.App())), path)
	}
	return place.Format(place.Place{App: fold.App(), Path: path}, s.placePrefix)
}

// folderComputer is the computer at another Iridium fold is at, by its name there ("" none: its
// host, or not another Iridium's; folder.Node).
func folderComputer(fold folder.Folder) string {
	if n, ok := fold.(interface{ Computer() string }); ok {
		return n.Computer()
	}
	return ""
}

// placePrefix is how a place at app id is prefixed (place.Format): "" this node's host
// host@<its name>, a node's host@<its name>, a computer here <its name>@<this node>; else id as
// it is (a place at the Iridium that called a turn: <computer>@<node>).
func (s *Server) placePrefix(id string) string {
	if id == "" {
		return place.At("", s.ownName())
	}
	if info, ok := s.gate().Endpoint(id); ok {
		if isNode(info) {
			return place.At("", cmp.Or(info.Name, id))
		}
		return place.At(cmp.Or(info.Name, id), s.ownName())
	}
	return id
}

// folderError answers a Folder's error: a computer's as remoteFileError, this one's as fileError.
func (s *Server) folderError(w http.ResponseWriter, r *http.Request, err error) {
	if callerRefused(w, err) {
		return
	}
	if folder.IsComputer(err) {
		s.remoteFileError(w, err)
		return
	}
	s.fileError(w, r, err)
}

// readAll is the file at path in fold, read up to a byte past limit.
func readAll(ctx context.Context, fold folder.Folder, path string, limit int64) ([]byte, error) {
	f, err := fold.Open(ctx, path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, limit+1))
}
