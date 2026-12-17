package server

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/cu"
	"github.com/kumoSleeping/iridium/internal/cucli"
	"github.com/kumoSleeping/iridium/internal/place"
)

func (s *Server) cuRoutes(mux *http.ServeMux) {
	// A Link login sent by nodeResponse has its own grant on the provider.
	allowed := func(c caller, r *http.Request) bool {
		return s.agentHere(c, r) || s.isLinkCaller(c) && s.linkRights(c).Bash
	}
	mux.HandleFunc("GET /v1/internal/cu/cap", s.nonGuestOr(allowed, s.cuCap))
	mux.HandleFunc("POST /v1/internal/cu/run", s.nonGuestOr(allowed, s.cuRun))
}

func (s *Server) cuCap(w http.ResponseWriter, r *http.Request) {
	reply(w, http.StatusOK, api.CUCap{Supported: s.cu.open != nil, OS: runtime.GOOS})
}

// cuRun resolves the host before checking for a native backend. A node
// without screen support can still reach a linked Mac.
func (s *Server) cuRun(w http.ResponseWriter, r *http.Request) {
	var req api.CURun
	if !readJSON(w, r, &req) {
		return
	}
	c := callerOf(r)
	ref := strings.TrimSpace(req.Computer)
	comp, _, whole := place.Ref(ref)
	if whole && comp != "" && !strings.EqualFold(comp, place.Host) {
		s.cuUnsupportedComputer(w, c)
		return
	}
	at, err := s.placeID(c, ref)
	if placeError(w, err) {
		return
	}
	if err != nil {
		s.error(w, r, err)
		return
	}
	switch at.Kind {
	case placeCaller:
		// The node that called the turn holds the person's login.
		req.Computer = ""
		setJSON(r, req)
		if !s.toCaller(w, r) {
			placeError(w, errOffline)
		}
	case placeNode:
		if err := s.readsShared(c, at.ID); err != nil {
			s.forbid(w, r, err)
			return
		}
		req.Computer = ""
		setJSON(r, req)
		resp := s.nodeResponse(w, r, at.ID, "/v1/internal/cu/run", nil)
		if resp == nil {
			return
		}
		defer resp.Body.Close()
		w.Header().Set("Content-Type", cmp.Or(resp.Header.Get("Content-Type"), "application/json"))
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	case placeHere:
		if err := s.termsAt(c, ""); err != nil {
			s.forbid(w, r, err)
			return
		}
		s.cuLocal(w, r, c, req)
	default:
		s.cuUnsupportedComputer(w, c)
	}
}

func (s *Server) cuAvailableHosts(c caller) []string {
	var hosts []string
	if s.cu.open != nil && s.termsAt(c, "") == nil {
		hosts = append(hosts, place.At(place.Host, s.ownName()))
	}
	var links []string
	for _, e := range s.gate().Access().Endpoints {
		if !isNode(e) || !s.nodeOnline(e.ID) {
			continue
		}
		if s.readsShared(c, e.ID) != nil {
			continue
		}
		links = append(links, place.At(place.Host, e.Name))
	}
	slices.Sort(links)
	return append(hosts, links...)
}

func (s *Server) cuHostsHint(c caller) string {
	avail := s.cuAvailableHosts(c)
	if len(avail) == 0 {
		return "No online Link nodes or supported local host available right now."
	}
	return "Available targets (Link/host): " + strings.Join(avail, ", ") + "."
}

func (s *Server) cuUnsupportedComputer(w http.ResponseWriter, c caller) {
	msg := "cu only supports Link hosts (host@<node>) or a supported local host; Lite Bash connections are not supported. " + s.cuHostsHint(c)
	refuse(w, http.StatusNotImplemented, "cu_not_supported", msg)
}

// cuHost owns the physical keyboard, pointer and screen. A second script
// must not move the pointer between the first script's capture and click.
type cuHost struct {
	open   func() (cu.Backend, error)
	mu     sync.Mutex
	recent []cuSession
}

type cuSession struct {
	key [sha256.Size]byte
	mem cu.MemorySession
}

func newCUHost() cuHost {
	if !cu.Supported() {
		return cuHost{}
	}
	return cuHost{open: sync.OnceValues(cu.NewNativeBackend)}
}

// Keep recent full-resolution captures for zoom and drift checks. A single
// large display can occupy the whole cache.
func (h *cuHost) remember(session cuSession) {
	const maxBytes = 128 << 20
	const maxSessions = 8
	size := session.mem.ImageBytes()
	if size == 0 {
		return
	}
	h.recent = slices.Insert(h.recent, 0, session)
	for i := 1; i < len(h.recent); i++ {
		size += h.recent[i].mem.ImageBytes()
		if i == maxSessions || size > maxBytes {
			h.recent = slices.Delete(h.recent, i, len(h.recent))
			break
		}
	}
}

func (s *Server) cuLocal(w http.ResponseWriter, r *http.Request, c caller, req api.CURun) {
	if strings.TrimSpace(req.Script) == "" {
		fail(w, http.StatusBadRequest, "empty cu script")
		return
	}
	if req.MaxWidth < 0 || req.Quality < 0 || req.Quality > 100 {
		fail(w, http.StatusBadRequest, "maxWidth must be non-negative and quality must be 1..100 (0 for default)")
		return
	}
	if s.cu.open == nil {
		msg := "native cu requires macOS (this host runs " + runtime.GOOS + "); Lite Bash connections are not supported, use a linked macOS host (host@<node>). " + s.cuHostsHint(c)
		refuse(w, http.StatusNotImplemented, "cu_not_supported", msg)
		return
	}
	key := sha256.Sum256([]byte(strings.Join([]string{c.ID(), c.linkFor, c.session, cmp.Or(req.Session, "default")}, "\x00")))
	dir := filepath.Join(s.listenConfig().StatePath(), "cu", fmt.Sprintf("%x", key))
	result, err := s.cu.run(r.Context(), key, dir, req)
	if errors.Is(err, errCUBusy) {
		refuse(w, http.StatusConflict, "cu_busy", err.Error())
		return
	}
	if err != nil {
		fail(w, http.StatusBadRequest, s.MaskText(err.Error()))
		return
	}
	result.Text = s.MaskText(result.Text)
	result.Error = s.MaskText(result.Error)
	reply(w, http.StatusOK, result)
}

var errCUBusy = errors.New("another cu script is controlling this host")

func (h *cuHost) run(ctx context.Context, key [sha256.Size]byte, dir string, req api.CURun) (api.CUResult, error) {
	if !h.mu.TryLock() {
		return api.CUResult{}, errCUBusy
	}
	defer h.mu.Unlock()

	backend, err := h.open()
	if err != nil {
		return api.CUResult{Error: err.Error()}, nil
	}
	session := cuSession{key: key}
	for i, prev := range h.recent {
		if prev.key == key {
			session = prev
			h.recent = slices.Delete(h.recent, i, i+1)
			break
		}
	}
	defer func() { h.remember(session) }()
	eng, err := cu.NewEngine(backend, cu.Options{
		Memory: &session.mem, SessionDir: dir, Format: req.Format,
		MaxWidth: req.MaxWidth, Quality: req.Quality, KeepRaw: req.Raw,
		NoZones: req.NoZones, NoOverlay: req.NoOverlay, Force: req.Force,
	})
	if err != nil {
		return api.CUResult{}, err
	}
	run, err := cucli.RunScript(ctx, eng, strings.NewReader(req.Script), false, false)
	if err != nil {
		return api.CUResult{}, err
	}
	if run.Total == 0 {
		return api.CUResult{}, errors.New("empty cu script")
	}
	out := api.CUResult{OK: run.StoppedReason == "", Text: run.Text(), Error: run.StoppedReason}
	for _, step := range run.Steps {
		if step.Error != "" {
			out.Error = step.Error
		}
		if step.Changed != nil && (out.Changed == nil || *step.Changed) {
			out.Changed = step.Changed
		}
	}
	frame := eng.Frame()
	if len(frame.Marked) != 0 {
		out.MIME = http.DetectContentType(frame.Marked)
		out.MarkedBase64 = base64.StdEncoding.EncodeToString(frame.Marked)
		out.RawBase64 = base64.StdEncoding.EncodeToString(frame.Raw)
		out.OutW, out.OutH = frame.Size.W, frame.Size.H
		out.Marks = make([]api.CUMark, len(frame.Marks))
		for i, mark := range frame.Marks {
			out.Marks[i] = api.CUMark{ID: mark.ID, Label: mark.Label, Zone: mark.Zone,
				Box: api.CUBox(mark.Box), Center: api.CUPoint(mark.Center)}
		}
	}
	return out, nil
}
