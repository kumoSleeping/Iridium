package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/config"
	"github.com/kumoSleeping/iridium/internal/files"
	"github.com/kumoSleeping/iridium/internal/gate"
	"github.com/kumoSleeping/iridium/internal/pathsafe"
	"github.com/kumoSleeping/iridium/internal/place"
	"github.com/kumoSleeping/iridium/internal/session"
	"github.com/kumoSleeping/iridium/internal/sessions"
	"github.com/kumoSleeping/iridium/internal/store"
)

// newFiles is the file service over the manager's sessions, its guard denying the state and
// config directories and the agents' homes, all but the state directory's uploads.
func newFiles(cfg config.Config, ss sessions.Sessions, visualizations func(string) (string, string), thumbsDir func() string, logf func(string, ...any)) *files.Service {
	state := cfg.StatePath()
	deny := pathsafe.Deny(state, filepath.Dir(config.DefaultPath()), cfg.ClaudeDir())
	return files.New(files.Options{
		State:          state,
		ThumbsDir:      thumbsDir,
		Guard:          pathsafe.New(nil, deny, []string{files.UploadsFallback(state)}),
		Sessions:       sessionsOf{ss},
		Visualizations: visualizations,
		Keep:           cfg.Uploads.Keep.D(),
		MaxFile:        cfg.Uploads.MaxFile,
		Logf:           logf,
	})
}

type sessionsOf struct{ ss sessions.Sessions }

func (a sessionsOf) Cwd(id string) (string, error) {
	st, err := a.ss.State(id)
	if err != nil {
		return "", err
	}
	return st.Cwd, nil
}

func (a sessionsOf) After(id string, at int64) (api.MessagePage, error) {
	return a.ss.Raw(id, -1, at)
}

// fileRoutes are the files a session names, uploads, and by path: linking, listing and copying
// (on the socket, the local ir; on HTTP, an agent's ir that came by an app alone: viaOnly), and
// (local: the unix socket only) attaching; on HTTP, read-only browsing for one not a guest, and
// the folder over the wire (folderWire) for another Iridium's agent.
func (s *Server) fileRoutes(mux *http.ServeMux, local bool) {
	// Every terminal reads every session's files; one goes into a session only from a terminal
	// that may use it (one that sees it). The files service guards the paths.
	mux.HandleFunc("GET /v1/internal/sessions/{id}/files/{ref}", s.fileGet)
	mux.HandleFunc("GET /v1/internal/sessions/{id}/files/{ref}/thumb", s.fileThumb)
	mux.HandleFunc("GET /v1/internal/sessions/{id}/files/{ref}/info", s.fileInfo)
	// Into another Iridium's channel: made there (linkuploads.go).
	mux.HandleFunc("POST /v1/internal/sessions/{id}/uploads", nodeOr(s.nodeUploadNew, s.use(s.uploadCreate)))
	mux.HandleFunc("GET /v1/internal/uploads/{upload}", nodeOr(s.nodeUpload, s.uploadGet))
	mux.HandleFunc("PUT /v1/internal/uploads/{upload}", nodeOr(s.nodeUpload, s.uploadPut))
	mux.HandleFunc("POST /v1/internal/uploads/{upload}/complete", nodeOr(s.nodeUpload, s.uploadComplete))
	mux.HandleFunc("DELETE /v1/internal/uploads/{upload}", nodeOr(s.nodeUpload, s.uploadCancel))
	ir := func(h http.HandlerFunc) http.HandlerFunc {
		if local {
			return h
		}
		return s.viaOnly(h)
	}
	irOrLink := func(h http.HandlerFunc) http.HandlerFunc {
		if local {
			return h
		}
		return func(w http.ResponseWriter, r *http.Request) {
			c := callerOf(r)
			if c.via != "" && c.session != "" || s.isLinkCaller(c) && c.Login != "" {
				h(w, r)
				return
			}
			refuse(w, http.StatusForbidden, "no_permission", "file route on "+s.ownName()+" requires ir on the host, or an agent's ir at another computer or Iridium")
		}
	}
	// An agent's file links are made where its channels are: here (linkThere, linkFar).
	mux.HandleFunc("POST /v1/internal/links", ir(s.linkPath))
	// A folder listed by one not a guest or an agent here of a turn not a guest's (hostAgent),
	// one at the Iridium that called the agent's turn (callerAgent), a place c may use
	// (computerPath), or a linked Iridium forwarding a place path for live uses() verification;
	// copied or edited by an agent or non-guest here, each place authorized through folderFor.
	pathAsk := func(c caller, r *http.Request) bool {
		return (c.byAgent() || s.isLinkCaller(c)) && r.URL.Query().Get("path") != ""
	}
	mux.HandleFunc("GET /v1/internal/files", irOrLink(s.nonGuestOr(func(c caller, r *http.Request) bool {
		return s.callerAgent(c, r) || s.computerPath(c, r) || pathAsk(c, r)
	}, s.listDir)))
	byAgent := func(c caller, _ *http.Request) bool { return c.byAgent() }
	mux.HandleFunc("POST /v1/internal/files/tool", ir(s.nonGuestOr(byAgent, s.fileTool)))
	mux.HandleFunc("POST /v1/internal/files/copy", ir(s.nonGuestOr(byAgent, s.copyFile)))
	if local {
		mux.HandleFunc("POST /v1/internal/sessions/{id}/attach", s.use(s.attachPath))
		return
	}
	// files/copy's pieces, the folder over the wire, for an agent another Iridium runs (callerFiles)
	// or a linked Iridium forwarding placeNode operations (nodeFiles).
	wire := irOrLink(s.nonGuestOr(func(c caller, r *http.Request) bool {
		return c.byAgent() || s.isLinkCaller(c) && r.URL.Query().Get("path") != ""
	}, s.overWire))
	mux.HandleFunc("GET /v1/internal/files/stat", wire)
	mux.HandleFunc("GET /v1/internal/files/read", wire)
	mux.HandleFunc("PUT /v1/internal/files/write", wire)
	mux.HandleFunc("PUT /v1/internal/files/commit", wire)
	mux.HandleFunc("POST /v1/internal/files/mkdir", wire)
	mux.HandleFunc("GET /v1/internal/web/files", s.browseFiles)
	mux.HandleFunc("GET /v1/internal/web/files/content", s.browseFile)
}

func (s *Server) lookup(w http.ResponseWriter, r *http.Request) (string, bool) {
	p, err := s.lookupAs(callerOf(r), r.PathValue("id"), r.PathValue("ref"))
	if err != nil {
		s.fileError(w, r, err)
		return "", false
	}
	return p, true
}

// farFile serves a file a session another Iridium runs names, as that Iridium gives it (no
// thumbnail made of it here: the picture whole); info, what it is alone. False: no such session.
func (s *Server) farFile(w http.ResponseWriter, r *http.Request, info bool) bool {
	id, ref := r.PathValue("id"), r.PathValue("ref")
	// A link made here (linkFar) is served here, whatever session's.
	if files.IsLink(ref) {
		if _, err := s.files.Linked(ref); err == nil {
			return false
		}
	}
	target := id
	if s.far.Far(target) == "" {
		var at string
		var ok bool
		if s.isLinkCaller(callerOf(r)) {
			at, ok = s.carriedIn(id, ref)
		} else {
			at, ok = s.channelFileSession(id, ref)
		}
		if !ok || s.far.Far(at) == "" {
			return false
		}
		target = at
	}
	f, src, err := sessions.ReadFile(r.Context(), s.ss, target, ref)
	if err != nil {
		s.fileError(w, r, err)
		return true
	}
	if info {
		reply(w, http.StatusOK, f)
		return true
	}
	if files.HTMLPreview(r) {
		files.ServeHTMLPreview(w, r, f.Name, "", src)
		return true
	}
	files.ServeGiven(w, r, f.Name, time.UnixMilli(f.Mtime), src)
	return true
}

func (s *Server) fileGet(w http.ResponseWriter, r *http.Request) {
	if s.nodeFile(w, r, "") || s.farFile(w, r, false) {
		return
	}
	if p, ok := s.lookup(w, r); ok {
		s.files.ServeFile(w, r, p)
	}
}

func (s *Server) fileThumb(w http.ResponseWriter, r *http.Request) {
	side := files.ThumbSide
	if v := r.URL.Query().Get("size"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 32 || n > 4096 {
			fail(w, http.StatusBadRequest, "size is 32 to 4096")
			return
		}
		side = n
	}
	if s.nodeFile(w, r, "thumb") || s.farFile(w, r, false) {
		return
	}
	if p, ok := s.lookup(w, r); ok {
		s.files.Thumb(w, r, p, side)
	}
}

func (s *Server) fileInfo(w http.ResponseWriter, r *http.Request) {
	if s.nodeFile(w, r, "info") || s.farFile(w, r, true) {
		return
	}
	p, ok := s.lookup(w, r)
	if !ok {
		return
	}
	var info api.FileRef
	var err error
	if ref := r.PathValue("ref"); files.IsLink(ref) {
		info, err = s.files.LinkInfo(ref)
	} else {
		info, err = s.files.Info(p)
	}
	if err == nil && info.Sha256 == "" {
		info.Sha256, err = s.files.Sum(p)
	}
	if err != nil {
		s.fileError(w, r, err)
		return
	}
	info.Ref = r.PathValue("ref")
	reply(w, http.StatusOK, info)
}

func (s *Server) uploadCreate(w http.ResponseWriter, r *http.Request) {
	var req api.NewUpload
	if !readJSON(w, r, &req) {
		return
	}
	u, err := s.files.CreateUpload(r.PathValue("id"), req)
	if err != nil {
		s.fileError(w, r, err)
		return
	}
	reply(w, http.StatusOK, u)
}

func (s *Server) uploadGet(w http.ResponseWriter, r *http.Request) {
	u, err := s.files.UploadState(r.PathValue("upload"))
	if err != nil {
		s.fileError(w, r, err)
		return
	}
	reply(w, http.StatusOK, u)
}

// uploadPut takes a chunk at ?offset=. A 409 carries the Upload, to go on from its received.
func (s *Server) uploadPut(w http.ResponseWriter, r *http.Request) {
	off, err := strconv.ParseInt(r.URL.Query().Get("offset"), 10, 64)
	if err != nil || off < 0 {
		fail(w, http.StatusBadRequest, "bad offset")
		return
	}
	// A big chunk on a slow link takes a while; the server's own timeouts are for headers.
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(10 * time.Minute))
	u, err := s.files.Put(r.PathValue("upload"), off, r.Body, r.ContentLength)
	if err != nil {
		if errors.Is(err, files.ErrOffset) || errors.Is(err, files.ErrBusy) || errors.Is(err, files.ErrDone) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(struct {
				api.Upload
				Error string `json:"error"`
			}{u, err.Error()})
			return
		}
		s.fileError(w, r, err)
		return
	}
	reply(w, http.StatusOK, u)
}

func (s *Server) uploadComplete(w http.ResponseWriter, r *http.Request) {
	var req api.CompleteUpload
	if !readJSON(w, r, &req) {
		return
	}
	u, err := s.files.Complete(r.PathValue("upload"), req.Sha256)
	if err != nil {
		s.fileError(w, r, err)
		return
	}
	reply(w, http.StatusOK, u)
}

func (s *Server) uploadCancel(w http.ResponseWriter, r *http.Request) {
	if err := s.files.Cancel(r.PathValue("upload")); err != nil {
		s.fileError(w, r, err)
		return
	}
	reply(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) attachPath(w http.ResponseWriter, r *http.Request) {
	var req api.AttachPath
	if !readJSON(w, r, &req) {
		return
	}
	p, err := s.hostPath(callerOf(r), req.Path)
	if err != nil {
		s.error(w, r, err)
		return
	}
	info, err := s.files.Attach(r.PathValue("id"), p)
	if err != nil {
		s.fileError(w, r, err)
		return
	}
	reply(w, http.StatusOK, info)
}

// linkPath gives a file a link (POST internal/links), in the session ir runs in if it runs in
// one: path a place as files/copy takes it (places.go), a bare one at the computer the caller's
// session runs at; a file at another computer is copied here (files.LinkFrom). An agent another
// Iridium runs for this one gives ref, its link there, sent on from there (linkThere, linkFar).
// What is not there or not read is told now, not as a picture that never shows.
func (s *Server) linkPath(w http.ResponseWriter, r *http.Request) {
	var req api.AttachPath
	if !readJSON(w, r, &req) {
		return
	}
	c := callerOf(r)
	if req.Ref != "" {
		s.linkFar(w, r, c, req.Ref)
		return
	}
	l, err := s.linkPlace(r.Context(), c, req.Path)
	if err != nil {
		s.folderFault(w, r, err)
		return
	}
	if s.linkThere(w, r, c, l) {
		return
	}
	reply(w, http.StatusOK, l)
}

// farRuns: session id is one another Iridium runs for this one.
func (s *Server) farRuns(id string) bool {
	return id != "" && s.far != nil && s.far.Far(id) != ""
}

// linkPlace links the file at place p (<computer>@<node>:<path>: placeOf) for c:
// here, or read from the place it is at (folderFor).
func (s *Server) linkPlace(ctx context.Context, c caller, p string) (api.FileLink, error) {
	pa, path, err := s.placeOf(c, p)
	if err != nil {
		return api.FileLink{}, err
	}
	if pa.Kind == placeHere {
		// The host, as listing and copying use it (folderFor): its own place it uses already.
		if s.ownPlace(c) != "" {
			if err := s.usesComputer(c, gate.HostID); err != nil {
				return api.FileLink{}, err
			}
		}
		hp, err := s.hostPath(c, path)
		if err != nil {
			return api.FileLink{}, err
		}
		return s.files.Link(c.session, hp)
	}
	// Its own place it uses already (where does the same).
	fold, err := s.folderFor(ctx, c, pa, true)
	if err != nil {
		return api.FileLink{}, err
	}
	at, err := s.pathAt(c, fold, path)
	if err != nil {
		return api.FileLink{}, err
	}
	st, err := fold.Stat(ctx, at)
	if err == nil && st.Type != "file" {
		err = fmt.Errorf("%w: %s", files.ErrNotFile, at)
	}
	if err != nil {
		return api.FileLink{}, err
	}
	f, err := fold.Open(ctx, at)
	if err != nil {
		return api.FileLink{}, err
	}
	defer f.Close()
	from := pa.ID
	if pa.Computer != "" {
		from += "/" + pa.Computer
	}
	return s.files.LinkFrom(c.session, from+":"+at, st.Name, st.Size, time.UnixMilli(st.Mtime), f)
}

// folderFault answers an error of a place or of its folder (folderFor, linkPlace, folderWire): a
// place's as placeError, a computer's or a file's as folderError.
func (s *Server) folderFault(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case placeError(w, err):
	case errors.Is(err, errNoExecutors):
		refuse(w, http.StatusUnprocessableEntity, "not_here", err.Error())
	default:
		s.folderError(w, r, err)
	}
}

// linkThere: in a turn another Iridium (B) called (agentir.go), link l, made here, is made at B,
// where the channel shows it: B reads it from here by FileRead (sessions.TakesLinks) and B's answer
// (its link) is the caller's. False: none such, or B takes none (before this): l is the answer.
func (s *Server) linkThere(w http.ResponseWriter, r *http.Request, c caller, l api.FileLink) bool {
	if c.session == "" || s.ir == nil {
		return false
	}
	ir := s.calledIr(c.session)
	if ir == "" || !s.ir.Takes(ir, sessions.TakesLinks) {
		return false
	}
	body, _ := json.Marshal(api.AttachPath{Ref: strings.TrimPrefix(l.Link, "ir:")})
	r2 := r.Clone(r.Context())
	r2.Body, r2.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
	r2.Header.Set("Content-Type", "application/json")
	return s.ir.Serve(w, r2, ir, c.session)
}

// linkFar: the agent of a session another Iridium (A) runs for this one, its ir sent on from A
// (linkThere): the file of A's link ref, read from A in pieces (sessions.ReadFile), given a link
// here, where its channels are.
func (s *Server) linkFar(w http.ResponseWriter, r *http.Request, c caller, ref string) {
	if !s.viaLink(c) {
		fail(w, http.StatusBadRequest, "ref: for an agent another Iridium runs, sent on from there")
		return
	}
	if !files.IsLink(ref) {
		fail(w, http.StatusBadRequest, "ref: a file link of the Iridium that runs this session; a path there is linked by its own ir")
		return
	}
	f, src, err := sessions.ReadFile(r.Context(), s.ss, c.session, ref)
	if err != nil {
		s.fileError(w, r, err)
		return
	}
	l, err := s.files.LinkFrom(c.session, s.far.Far(c.session)+":ir:"+ref, f.Name, src.Size(), time.UnixMilli(f.Mtime), src)
	if err != nil {
		s.fileError(w, r, err)
		return
	}
	reply(w, http.StatusOK, l)
}

// listDir is GET /v1/internal/files?path=: one level of a folder here or at a computer, path a
// place (<computer>@<node>:<path>), checked against caller and guard. With ?roots=1 it answers
// the folder's Roots; with ?browse=1 it answers the web file-browser listing.
func (s *Server) listDir(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	c := callerOf(r)
	if q.Get("roots") == "1" {
		at, _, err := s.placeOf(c, q.Get("path"))
		if err != nil {
			s.folderFault(w, r, err)
			return
		}
		fold := s.folderAt(w, r, at)
		if fold == nil {
			return
		}
		roots := fold.Roots()
		out := make([]string, 0, len(roots))
		for _, root := range roots {
			out = append(out, fold.Page(root))
		}
		reply(w, http.StatusOK, out)
		return
	}
	if q.Get("browse") == "1" {
		at, p, err := s.placeOf(c, q.Get("path"))
		if err != nil {
			s.folderFault(w, r, err)
			return
		}
		fold := s.folderAt(w, r, at)
		if fold == nil {
			return
		}
		if p == "" {
			p = "~"
			if roots := fold.Roots(); len(roots) > 0 {
				p = roots[0]
			}
		}
		if !(p == "/" && windowsFolder(fold)) {
			if p, err = s.pathAt(c, fold, p); err != nil {
				s.folderFault(w, r, err)
				return
			}
		}
		b := fold.Browser()
		l, err := b.List(r.Context(), p)
		if err != nil {
			s.folderError(w, r, err)
			return
		}
		l.AtRoot = l.AtRoot || atRoot(b, l.Path)
		l.Path = s.placeOut(c, b, l.Path)
		reply(w, http.StatusOK, l)
		return
	}
	fold, p := s.folderPlace(w, r, q.Get("path"))
	if fold == nil {
		return
	}
	l, err := fold.List(r.Context(), p)
	if err != nil {
		s.folderError(w, r, err)
		return
	}
	l.Path = s.placeOut(c, fold, l.Path)
	reply(w, http.StatusOK, l)
}

// copyFile is POST /v1/internal/files/copy: a file, a folder (copyTree) or several (Sources),
// from a place to a place (here, a computer, either way). Each side a place as written
// (places.go): <computer>@<node>:<path>. A file is one copy (copyOne); its lines as copyOne's.
func (s *Server) copyFile(w http.ResponseWriter, r *http.Request) {
	var req api.Copy
	if !readJSON(w, r, &req) {
		return
	}
	if len(req.Sources) > 0 {
		if req.From != "" {
			fail(w, http.StatusBadRequest, "from or sources, not both")
			return
		}
		s.copySeveral(w, r, req)
		return
	}
	var from, to copyEnd
	if from.fold, from.path = s.folderPlace(w, r, req.From); from.fold == nil {
		return
	}
	if to.fold, to.path = s.folderPlace(w, r, req.To); to.fold == nil {
		return
	}
	src, err := from.fold.Stat(r.Context(), from.path)
	if err == nil && src.Type == "dir" {
		s.copyTree(w, r, []copyEnd{from}, to, false)
		return
	}
	if err == nil && src.Type != "file" {
		err = fmt.Errorf("%w: %s", files.ErrNotFile, from.path)
	}
	if err != nil {
		s.folderError(w, r, err)
		return
	}
	s.copyOne(w, r, from, src, to)
}

func (s *Server) fileError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, files.ErrNoRef), errors.Is(err, files.ErrNoUpload), errors.Is(err, os.ErrNotExist), errors.Is(err, session.ErrNotFound):
		refuse(w, http.StatusUnprocessableEntity, "no_such_file", err.Error())
	case errors.Is(err, pathsafe.ErrDenied), errors.Is(err, pathsafe.ErrOutside):
		refuse(w, http.StatusForbidden, "outside", err.Error())
	case errors.Is(err, files.ErrExists), errors.Is(err, files.ErrOffset), errors.Is(err, files.ErrBusy),
		errors.Is(err, files.ErrIncomplete), errors.Is(err, files.ErrDone):
		fail(w, http.StatusConflict, err.Error())
	case errors.Is(err, files.ErrChecksum):
		fail(w, http.StatusUnprocessableEntity, err.Error())
	case errors.Is(err, files.ErrTooLarge), errors.Is(err, files.ErrTooLong):
		fail(w, http.StatusRequestEntityTooLarge, err.Error())
	case errors.Is(err, files.ErrChanged):
		fail(w, http.StatusGone, err.Error())
	case errors.Is(err, files.ErrNotImage):
		fail(w, http.StatusUnsupportedMediaType, err.Error())
	case errors.Is(err, files.ErrBad), errors.Is(err, files.ErrNotFile), errors.Is(err, pathsafe.ErrRelative):
		fail(w, http.StatusBadRequest, err.Error())
	default:
		s.error(w, r, err)
	}
}

// viaOnly lets h through for an agent's ir that came by an app alone (caller.via): at another
// computer (its session's TOKEN), or sent on by the Iridium that runs it (linkAgent). ir on the
// host is the socket's.
func (s *Server) viaOnly(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if c := callerOf(r); c.via == "" || c.session == "" {
			refuse(w, http.StatusForbidden, "no_permission", "file route on "+s.ownName()+" requires ir on the host, or an agent's ir at another computer or Iridium")
			return
		}
		h(w, r)
	}
}

// agentHere: c is an agent of anyone's turn whose ir comes from the computer it runs at: run here,
// or by another Iridium that sends it on (viaLink); not one at a computer's executor.
func (s *Server) agentHere(c caller, _ *http.Request) bool {
	return c.byAgent() && (c.via == "" || s.viaLink(c))
}

// hostAgent: agentHere with full host use (usesWhole).
func (s *Server) hostAgent(c caller, r *http.Request) bool {
	return s.agentHere(c, r) && s.usesWhole(c, store.Host)
}

// computerPath: the request's ?path is at a place c may use (uses).
func (s *Server) computerPath(c caller, r *http.Request) bool {
	name, _, ok := place.Split(r.URL.Query().Get("path"))
	if !ok {
		return false
	}
	at, err := s.placeRef(c, name)
	if err != nil {
		return false
	}
	switch at.Kind {
	case placeHere:
		return s.checkMachine(c, store.Host) == nil
	case placeComputer:
		return s.checkMachine(c, at.ID) == nil
	case placeNode:
		return s.mayReachNode(c, at.ID) == nil
	case placeCaller:
		return s.calledAt(c) != ""
	}
	return false
}

// callerAgent: agentHere, in a turn another Iridium called, the folder asked (?path) at that
// Iridium (placeCaller): sent there, for it to decide (callerFiles).
func (s *Server) callerAgent(c caller, r *http.Request) bool {
	if !s.agentHere(c, r) || s.calledAt(c) == "" {
		return false
	}
	name, _, ok := place.Split(r.URL.Query().Get("path"))
	if !ok {
		return false
	}
	at, err := s.placeRef(c, name)
	return err == nil && at.Kind == placeCaller
}
