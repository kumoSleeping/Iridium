package server

import (
	"errors"
	"net/http"

	"github.com/kumoSleeping/iridium/internal/access"
	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/fault"
	"github.com/kumoSleeping/iridium/internal/gate"
)

// This Iridium's face (docs/app.md "服务器头像", kumo 2026-11-20): what stands for it where it is
// one among others (the desktop app's list of Iridiums). Inside, Iridium keeps its own mark.
// Seen by anyone (the app shows it before logging in); set by a person who manages it.
const serverFaceKey = "server:face"

func (s *Server) serverFaceRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/internal/face", s.serverFaceGet)
	mux.HandleFunc("PUT /v1/internal/face", s.serverFacePut)
	mux.HandleFunc("DELETE /v1/internal/face", s.serverFacePut)
	mux.HandleFunc("PUT /v1/internal/name", s.ownNamePut)
}

// ownNamePut is PUT /v1/internal/name {name}: this Iridium's own name as a node (docs/node.md
// "名字"; Apps.ownName), set by a person who manages it, as its face.
func (s *Server) ownNamePut(w http.ResponseWriter, r *http.Request) {
	if !s.panel(callerOf(r)) {
		refuse(w, fault.Forbidden, s.told(r, &access.Denied{What: "naming " + s.ownName(), Need: access.NeedAdmin}).Error())
		return
	}
	var req api.OwnName
	if !readJSON(w, r, &req) {
		return
	}
	n, err := s.setOwnName(req.Name)
	if err != nil {
		var ne *gate.NameError
		switch {
		case errors.Is(err, gate.ErrNameTaken):
			reply(w, http.StatusConflict, api.Error{Code: fault.NameTaken.Code, Message: err.Error(), NameError: "taken"})
		case errors.As(err, &ne):
			reply(w, http.StatusUnprocessableEntity, api.Error{Code: fault.BadName.Code, Message: err.Error(), NameError: ne.Code})
		default:
			s.error(w, r, err)
		}
		return
	}
	s.logf("server: %s named this Iridium %q", callerOf(r).Name, n)
	s.facesChanged()
	reply(w, http.StatusOK, api.OwnName{Name: n})
}

func (s *Server) serverFaceGet(w http.ResponseWriter, r *http.Request) {
	img, v, ok, err := s.st.Avatar(serverFaceKey)
	if err != nil {
		s.error(w, r, err)
		return
	}
	if !ok {
		refuse(w, fault.NotFound, "no face set")
		return
	}
	serveFace(w, r, img, v)
}

func (s *Server) serverFacePut(w http.ResponseWriter, r *http.Request) {
	if !s.panel(callerOf(r)) {
		refuse(w, fault.Forbidden, s.told(r, &access.Denied{What: "setting " + s.ownName() + "'s face", Need: access.NeedAdmin}).Error())
		return
	}
	if r.Method == http.MethodDelete {
		if err := s.st.DeleteAvatar(serverFaceKey); err != nil {
			s.error(w, r, err)
			return
		}
	} else {
		img, v, ok := avatarBody(w, r)
		if !ok {
			return
		}
		if err := s.st.PutAvatar(serverFaceKey, img, v); err != nil {
			s.error(w, r, err)
			return
		}
	}
	s.facesChanged()
	// The Iridiums that are apps here show this face as this one's there: told, they take it again.
	for _, a := range s.gate().Access().Endpoints {
		if a.Kind == gate.KindChannel && a.Type == linkAppType {
			go s.botChanged(a.ID)
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// hostStore keeps the host's own name and face (gate host.go) in the store: the name under
// host:name (meta), the face under host:face (avatars).
type hostStore struct{ s *Server }

func (h hostStore) LoadHost() (gate.HostProfile, error) {
	p := gate.HostProfile{Name: h.s.st.Kept("host:name")}
	img, v, ok, err := h.s.st.Avatar("host:face")
	if err != nil {
		return p, err
	}
	if ok {
		p.Avatar, p.AvatarVersion = img, v
	}
	return p, nil
}

func (h hostStore) SaveHost(p gate.HostProfile) error {
	if err := h.s.st.Keep("host:name", p.Name); err != nil {
		return err
	}
	if p.AvatarVersion == "" {
		return h.s.st.DeleteAvatar("host:face")
	}
	return h.s.st.PutAvatar("host:face", p.Avatar, p.AvatarVersion)
}
