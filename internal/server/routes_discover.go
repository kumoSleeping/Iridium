package server

import (
	"cmp"
	"context"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/discover"
	"github.com/kumoSleeping/iridium/internal/pathsafe"
	"github.com/kumoSleeping/iridium/internal/remote"
	"github.com/kumoSleeping/iridium/internal/store"
	"github.com/kumoSleeping/iridium/internal/transcript"
)

// discoverRoutes are the workspaces, what lies over a session, and the folder picker
// (docs/api.md "工作区和目录"). Only when the server has a discovery index; the folder picker always
// (another machine's folders need none).
func (s *Server) discoverRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/internal/folders", s.folders)
	mux.HandleFunc("POST /v1/internal/folders", s.makeFolder)
	if s.Discover == nil {
		return
	}
	// Workspaces and groups are set by hand (docs/workspaces.md, otae-c, 2026-12-07); a channel
	// is listed by its folder, never moved. A folder's marks (channel.update of folder:<path>) are
	// Satori's.
	mux.HandleFunc("POST /v1/internal/guilds", s.manages(s.createGuild))
	mux.HandleFunc("PATCH /v1/internal/guilds/{id}", s.manages(s.patchGuild))
	mux.HandleFunc("DELETE /v1/internal/guilds/{id}", s.manages(s.deleteGuild))
	mux.HandleFunc("POST /v1/internal/guilds/{id}/folders", s.manages(s.addGuildFolder))
	mux.HandleFunc("DELETE /v1/internal/guilds/{id}/folders", s.manages(s.removeGuildFolder))
	mux.HandleFunc("POST /v1/internal/groups", s.manages(s.addGroup))
	mux.HandleFunc("PATCH /v1/internal/groups", s.manages(s.renameGroup))
	mux.HandleFunc("DELETE /v1/internal/groups", s.manages(s.removeGroup))
}

// folderKey is folder p (a place: 名字:路径, or a whole path here) as workspaces have it: a path
// here, "<computer>:<path>" at another.
func (s *Server) folderKey(c caller, p string) (string, error) {
	computer, path, err := s.placeOf(c, p)
	if err != nil {
		return "", err
	}
	if computer == "" {
		if path, err = s.hostPath(c, path); err != nil {
			return "", err
		}
		return filepath.Clean(path), nil
	}
	return remote.GroupPath(computer, path), nil
}

// createGuild sets a folder apart as a workspace (api.NewWorkspace).
func (s *Server) createGuild(w http.ResponseWriter, r *http.Request) {
	var req api.NewWorkspace
	if !readJSON(w, r, &req) {
		return
	}
	p, err := s.folderKey(callerOf(r), req.Path)
	if err != nil {
		s.error(w, err)
		return
	}
	ws, err := s.Discover.CreateWorkspace(p, req.Name, req.Merge)
	if err != nil {
		s.discoverError(w, err)
		return
	}
	reply(w, http.StatusOK, ws)
}

// deleteGuild takes a workspace away (移除): its channels are listed in 其他.
func (s *Server) deleteGuild(w http.ResponseWriter, r *http.Request) {
	id, ok := workspaceID(w, r)
	if !ok {
		return
	}
	s.discoverDone(w, s.Discover.DeleteWorkspace(id))
}

// addGuildFolder gives a workspace one more folder (api.WorkspaceFolder).
func (s *Server) addGuildFolder(w http.ResponseWriter, r *http.Request) {
	id, ok := workspaceID(w, r)
	if !ok {
		return
	}
	var req api.WorkspaceFolder
	if !readJSON(w, r, &req) {
		return
	}
	p, err := s.folderKey(callerOf(r), req.Path)
	if err != nil {
		s.error(w, err)
		return
	}
	s.discoverDone(w, s.Discover.AddFolder(id, p))
}

// removeGuildFolder takes one more folder (?path=, as Workspace.folders has it) off.
func (s *Server) removeGuildFolder(w http.ResponseWriter, r *http.Request) {
	if _, ok := workspaceID(w, r); !ok {
		return
	}
	s.discoverDone(w, s.Discover.RemoveFolder(r.URL.Query().Get("path")))
}

// addGroup sets a folder in a workspace apart as a group (api.WorkspaceFolder: its path, name).
func (s *Server) addGroup(w http.ResponseWriter, r *http.Request) {
	var req api.WorkspaceFolder
	if !readJSON(w, r, &req) {
		return
	}
	p, err := s.folderKey(callerOf(r), req.Path)
	if err != nil {
		s.error(w, err)
		return
	}
	s.discoverDone(w, s.Discover.AddGroup(p, req.Name))
}

// renameGroup names a group (api.WorkspaceFolder: its path as Guilds.groups has it, a name).
func (s *Server) renameGroup(w http.ResponseWriter, r *http.Request) {
	var req api.WorkspaceFolder
	if !readJSON(w, r, &req) {
		return
	}
	s.discoverDone(w, s.Discover.RenameGroup(req.Path, req.Name))
}

// removeGroup takes a group (?path=, as Guilds.groups has it) away: its channels are listed in its
// workspace again.
func (s *Server) removeGroup(w http.ResponseWriter, r *http.Request) {
	s.discoverDone(w, s.Discover.RemoveGroup(r.URL.Query().Get("path")))
}

func workspaceID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		fail(w, http.StatusBadRequest, "bad workspace id")
		return 0, false
	}
	return id, true
}

// patchGuild renames a folder group, moves it among the groups, or splits it at its folder.
func (s *Server) patchGuild(w http.ResponseWriter, r *http.Request) {
	id, ok := workspaceID(w, r)
	if !ok {
		return
	}
	var req api.GuildPatch
	if !readJSON(w, r, &req) {
		return
	}
	var err error
	if req.Name != nil {
		err = s.Discover.RenameWorkspace(id, *req.Name)
	}
	if err == nil && req.Position != nil {
		err = s.Discover.MoveGroup(id, *req.Position)
	}
	s.discoverDone(w, err)
}

// errNotIndexed: no discovery index here (the session manager alone, in tests).
var errNotIndexed = errors.New("sessions are not indexed here")

// errPatchManager wraps an error of the session manager's in patch (the rest are Discover's).
var errPatchManager = errors.New("session")

type managerErr struct{ err error }

func (e managerErr) Error() string        { return e.err.Error() }
func (e managerErr) Unwrap() error        { return e.err }
func (e managerErr) Is(target error) bool { return target == errPatchManager }

// patchAs changes session or channel id as p says, for cl (channel.update, channel.delete,
// PATCH internal/sessions/{id}).
func (s *Server) patchAs(ctx context.Context, cl caller, id string, p api.SessionPatch) error {
	// A guest: of a channel it acts in, or an agent there, what a member changes (guestPatch);
	// an agent of its turn names its own session.
	guest := !s.nonGuest(cl) && (cl.session == "" || cl.session != id)
	if !guest || !s.guestSteers(cl, id) {
		if _, err := s.using(cl, id); err != nil {
			return err
		}
	}
	if guest {
		if err := s.guestPatch(cl, id, p); err != nil {
			return err
		}
	}
	// A channel named as it is already (channel.create's data.name, given as it was made):
	// nothing to change.
	if ch, is := s.ch.Channel(id); is && p.Name != nil && *p.Name == ch.Name && (p == api.SessionPatch{Name: p.Name}) {
		return nil
	}
	// A channel: whoever manages it, an agent not in it too (managesChannel); a session: inChannel.
	if err := s.managesChannel(cl, id); err != nil {
		return err
	}
	// An agent's name: cleaned as a title line is. A channel takes it whoever named it before
	// (kumo, 2026-12-06), and keeps who did (Channel.NamedBy); a session's name a person gave stays.
	if p.Name != nil && (cl.agent || cl.session != "") {
		p.ByAgent = true
	}
	p.By = cl.ID()
	if cl.session != "" {
		p.By = store.AgentMember(cl.session)
	}
	err := s.patch(ctx, id, p)
	if errors.Is(err, errPatchManager) {
		return errors.Unwrap(err)
	}
	return err
}

// patch changes session or channel id as req says (patchAs).
func (s *Server) patch(ctx context.Context, id string, req api.SessionPatch) error {
	// Archiving is the shown marker's, and stops a hosted agent: the session manager's; the
	// sessions hung under it go with it (ir archive too).
	if req.Archived != nil {
		if err := s.m.ArchiveTree(ctx, id, *req.Archived); err != nil {
			return managerErr{err}
		}
		req.Archived = nil
	}
	if req.Detach != nil && *req.Detach {
		if err := s.m.Detach(ctx, id); err != nil {
			return managerErr{err}
		}
	}
	req.Detach = nil
	// A channel is named in its row (the channels table).
	if _, is := s.ch.Channel(id); is && req.Name != nil {
		// An agent's title for it, as a session's is taken: one line, without the quotes around it.
		if req.ByAgent {
			*req.Name = transcript.CleanName(*req.Name)
		}
		if err := s.ch.Rename(id, *req.Name, req.By); err != nil {
			return managerErr{err}
		}
		req.Name = nil
		s.m.Refresh([]string{id})
	}
	if req == (api.SessionPatch{ByAgent: req.ByAgent, By: req.By}) {
		return nil // nothing more to change
	}
	if s.Discover == nil {
		return managerErr{errNotIndexed}
	}
	return s.Discover.Patch(id, req)
}

// folders is GET /v1/internal/folders?path=: the subfolders of a folder, written as a place
// (名字:路径; no prefix, the caller's own place; machine=, before 0.3, its computer apart).
func (s *Server) folders(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	computer, path, err := s.placeQuery(callerOf(r), q.Get("path"), q.Get("machine"))
	if err != nil {
		s.error(w, err)
		return
	}
	if computer != "" {
		s.remoteFolders(w, r, computer, path) // its owner's (machineAt)
		return
	}
	if err := s.needNonGuest(callerOf(r)); err != nil {
		s.error(w, err)
		return
	}
	if s.Discover == nil {
		refuse(w, http.StatusUnprocessableEntity, "not_here", "no folders here")
		return
	}
	l, err := s.Folders.List(path)
	if err != nil {
		s.discoverError(w, err)
		return
	}
	reply(w, http.StatusOK, l)
}

func (s *Server) makeFolder(w http.ResponseWriter, r *http.Request) {
	var req api.NewFolder
	if !readJSON(w, r, &req) {
		return
	}
	// Path as a place (名字:路径; Machine, before 0.3, its computer apart). At a computer: its
	// owner's (machineAt). Here: one not a guest's (docs/api.md "身份").
	computer, path, err := s.placeQuery(callerOf(r), req.Path, req.Machine)
	if err != nil {
		s.error(w, err)
		return
	}
	req.Path, req.Machine = path, ""
	if computer != "" {
		s.remoteMkdir(w, r, computer, req)
		return
	}
	if err := s.needNonGuest(callerOf(r)); err != nil {
		s.error(w, err)
		return
	}
	// Where the file browser shows (kumo, 2026-11-30: a folder it showed, made in, was "not a
	// folder you may pick"): any folder, no hidden one; what the system lets this user write.
	name := strings.TrimSpace(req.Name)
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`+"\x00") || pathsafe.BrowserHidden(name) {
		fail(w, http.StatusBadRequest, "not a folder name")
		return
	}
	dir, err := s.hostPath(callerOf(r), cmp.Or(req.Path, "~"))
	if err != nil {
		s.error(w, err)
		return
	}
	p := filepath.Join(dir, name)
	real, err := filepath.EvalSymlinks(dir)
	if err == nil {
		err = pathsafe.CheckBrowser(p, filepath.Join(real, name))
	}
	if err == nil {
		err = os.Mkdir(p, 0o755)
	}
	switch {
	case err == nil:
		reply(w, http.StatusOK, api.FolderReply{Path: p})
	case errors.Is(err, fs.ErrExist):
		refuse(w, http.StatusConflict, "exists", err.Error())
	case errors.Is(err, fs.ErrPermission):
		refuse(w, http.StatusForbidden, "no_permission", err.Error())
	case errors.Is(err, fs.ErrNotExist):
		refuse(w, http.StatusUnprocessableEntity, "no_such_path", err.Error())
	default:
		s.fileError(w, err)
	}
}

func (s *Server) discoverDone(w http.ResponseWriter, err error) {
	if err != nil {
		s.discoverError(w, err)
		return
	}
	reply(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) discoverError(w http.ResponseWriter, err error) {
	var in discover.ErrInWorkspace
	var has discover.ErrHasWorkspaces
	var inGroup discover.ErrInGroup
	switch {
	case errors.As(err, &has):
		refuse(w, http.StatusConflict, "has_workspaces", strings.Join(has.Names, "\n"))
	case errors.As(err, &in):
		refuse(w, http.StatusConflict, "in_workspace", in.Name)
	case errors.As(err, &inGroup):
		refuse(w, http.StatusConflict, "in_group", inGroup.Name)
	case errors.Is(err, discover.ErrNoHolder):
		refuse(w, http.StatusUnprocessableEntity, "not_in_workspace", err.Error())
	case errors.Is(err, discover.ErrOnlyHere):
		refuse(w, http.StatusUnprocessableEntity, "only_here", err.Error())
	case errors.Is(err, discover.ErrMove):
		refuse(w, http.StatusUnprocessableEntity, "not_moved", err.Error())
	case errors.Is(err, store.ErrNoGroup):
		refuse(w, http.StatusUnprocessableEntity, "no_such_group", err.Error())
	case errors.Is(err, store.ErrGroupPath):
		refuse(w, http.StatusConflict, "is_group", err.Error())
	case errors.Is(err, store.ErrWorkspacePath):
		refuse(w, http.StatusConflict, "is_workspace", err.Error())
	case errors.Is(err, store.ErrNoWorkspace):
		refuse(w, http.StatusUnprocessableEntity, "no_such_workspace", err.Error())
	case errors.Is(err, fs.ErrNotExist):
		refuse(w, http.StatusUnprocessableEntity, "no_such_path", err.Error())
	case errors.Is(err, store.ErrWorkspacePath), errors.Is(err, fs.ErrExist), errors.Is(err, store.ErrUserNamed):
		fail(w, http.StatusConflict, err.Error())
	case errors.Is(err, discover.ErrOutside), errors.Is(err, fs.ErrPermission):
		refuse(w, http.StatusForbidden, "outside", err.Error())
	default:
		// The rest are what was asked: not a folder, not a folder name, no name.
		fail(w, http.StatusBadRequest, err.Error())
	}
}
