package server

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/kumoSleeping/iridium/internal/access"
	"github.com/kumoSleeping/iridium/internal/agent"
	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/ctx/assemble"
	cu "github.com/kumoSleeping/iridium/icu"
	cucli "github.com/kumoSleeping/iridium/icu/cli"
	"github.com/kumoSleeping/iridium/internal/place"
	"github.com/kumoSleeping/iridium/internal/store"
)

func (s *Server) cuRoutes(mux *http.ServeMux) {
	// A Link login sent by nodeResponse has its own grant on the provider.
	allowed := func(c caller, r *http.Request) bool {
		return s.agentHere(c, r) || s.isLinkCaller(c) && s.usesWhole(c, store.Host)
	}
	mux.HandleFunc("GET /v1/internal/cu/cap", s.nonGuestOr(allowed, s.cuCap))
	mux.HandleFunc("POST /v1/internal/cu/run", s.nonGuestOr(allowed, s.cuRun))
	mux.HandleFunc("POST /v1/internal/sessions/inject-image", s.nonGuestOr(s.agentHere, s.injectImage))
}

var allowedInjectMIME = map[string]bool{
	"image/webp": true,
	"image/png":  true,
	"image/jpeg": true,
	"image/gif":  true,
}

// injectImage steers compressed images into the calling hosted session's active turn
// (used when agy calls icu/see MCP tools, because agy offloads MCP inline images to disk).
func (s *Server) injectImage(w http.ResponseWriter, r *http.Request) {
	c := callerOf(r)
	if c.session == "" {
		s.forbid(w, r, &access.Denied{What: "inject-image", Rule: "an agent calls it from its own session"})
		return
	}
	var req api.InjectImages
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 24<<20)).Decode(&req); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(req.Images) == 0 || len(req.Images) > 8 {
		fail(w, http.StatusBadRequest, "inject-image expects 1..8 images")
		return
	}
	const maxTotalBytes = 16 << 20
	imgs := make([]agent.Image, 0, len(req.Images))
	total := 0
	for i, im := range req.Images {
		mime := strings.ToLower(strings.TrimSpace(im.MIME))
		if mime == "image/jpg" {
			mime = "image/jpeg"
		}
		if !allowedInjectMIME[mime] {
			fail(w, http.StatusBadRequest, fmt.Sprintf("image %d: unsupported mimeType %q", i, im.MIME))
			return
		}
		raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(im.Data))
		if err != nil || len(raw) == 0 {
			fail(w, http.StatusBadRequest, fmt.Sprintf("image %d: invalid base64 image data", i))
			return
		}
		total += len(raw)
		if total > maxTotalBytes {
			fail(w, http.StatusBadRequest, "inject-image payload exceeds 16 MiB")
			return
		}
		imgs = append(imgs, agent.Image{MediaType: mime, Data: raw})
	}
	label := strings.TrimSpace(req.Text)
	if label == "" {
		tag := cmp.Or(strings.TrimSpace(req.Tag), "tool")
		if len(imgs) == 1 {
			label = tag + " image attached"
		} else {
			label = fmt.Sprintf("%s: %d images attached", tag, len(imgs))
		}
	}
	line := assemble.Of(assemble.IridiumPart(assemble.Iridium{Events: []string{label}}))
	ok, err := s.ss.SendIfRunning(r.Context(), c.session, "", line, imgs...)
	if err != nil {
		s.error(w, r, err)
		return
	}
	reply(w, http.StatusOK, api.InjectImagesResult{OK: true, Injected: ok})
}

func (s *Server) cuCap(w http.ResponseWriter, r *http.Request) {
	reply(w, http.StatusOK, api.CUCap{Supported: s.cu.usable(), OS: runtime.GOOS})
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
		// The node that called the turn holds the person's login (and routes 3-node places onward).
		req.Computer = at.ID
		setJSON(r, req)
		if !s.toCaller(w, r) {
			placeError(w, errOffline)
		}
	case placeNode:
		if err := s.mayReachNode(c, at.ID); err != nil {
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
	if s.cu.usable() && s.usesWhole(c, store.Host) {
		hosts = append(hosts, place.At(place.Host, s.ownName()))
	}
	var links []string
	for _, e := range s.gate().Access().Endpoints {
		if !isNode(e) || !s.nodeOnline(e.ID) {
			continue
		}
		if err := s.receivedNodeAdmin(c, e.ID); err != nil {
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

// Serialize scripts and retain a separate screenshot and pointer per caller.
type cuHost struct {
	open   func() (cu.Backend, error)
	ready  func() bool
	mu     sync.Mutex
	recent []cuSession
}

type cuSession struct {
	key [sha256.Size]byte
	mem cu.MemorySession
}

// newCUHost opens the native backend on each script, so a desktop started
// after the server is found then.
func newCUHost() cuHost {
	switch runtime.GOOS {
	case "darwin", "windows", "linux":
		return cuHost{open: cu.NewNativeBackend, ready: cu.Supported}
	}
	return cuHost{}
}

// usable: this host has a screen to control now.
func (h *cuHost) usable() bool { return h.open != nil && (h.ready == nil || h.ready()) }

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
	if !s.cu.usable() {
		msg := "native cu requires macOS, Windows, or Linux with DISPLAY set to an X11/VNC session (this host runs " + runtime.GOOS + "); Lite Bash connections are not supported, use a supported Link host (host@<node>). " + s.cuHostsHint(c)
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
	if closer, ok := backend.(io.Closer); ok {
		defer closer.Close()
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
