package server

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kumoSleeping/iridium/internal/access"
	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/pathsafe"
	"github.com/kumoSleeping/iridium/internal/prochost"
	"github.com/kumoSleeping/iridium/internal/store"
)

var webPageIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,47}$`)

type webPageGrant struct {
	pageID string
	exp    time.Time
}

type webPageTokens struct {
	mu     sync.Mutex
	tokens map[string]webPageGrant
}

const (
	webPageTokenTTL = 12 * time.Hour
	webPageTokenCap = 2048
)

func (t *webPageTokens) issue(pageID string) string {
	var raw [18]byte
	_, _ = rand.Read(raw[:])
	tok := base64.RawURLEncoding.EncodeToString(raw[:])
	now := time.Now()
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.tokens == nil {
		t.tokens = make(map[string]webPageGrant)
	}
	if len(t.tokens) >= webPageTokenCap {
		for k, g := range t.tokens {
			if now.After(g.exp) {
				delete(t.tokens, k)
			}
		}
		if len(t.tokens) >= webPageTokenCap {
			// Drop oldest quarter to bound memory.
			dropped := 0
			for k := range t.tokens {
				delete(t.tokens, k)
				dropped++
				if dropped >= webPageTokenCap/4 {
					break
				}
			}
		}
	}
	t.tokens[tok] = webPageGrant{pageID: pageID, exp: now.Add(webPageTokenTTL)}
	return tok
}

func (t *webPageTokens) resolve(tok string) (string, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	g, ok := t.tokens[tok]
	if !ok {
		return "", false
	}
	if time.Now().After(g.exp) {
		delete(t.tokens, tok)
		return "", false
	}
	return g.pageID, true
}

func (t *webPageTokens) revokePage(pageID string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for k, g := range t.tokens {
		if g.pageID == pageID {
			delete(t.tokens, k)
		}
	}
}

func (s *Server) webpageRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/internal/webpages", s.webpagesList)
	mux.HandleFunc("POST /v1/internal/webpages", s.procsAccess(s.webpagesUpsert))
	mux.HandleFunc("PATCH /v1/internal/webpages/{id}", s.procsAccess(s.webpagesPatch))
	mux.HandleFunc("DELETE /v1/internal/webpages/{id}", s.procsAccess(s.webpagesDelete))
}

func (s *Server) guildOfChannel(ch string) string {
	if ch == "" {
		return ""
	}
	assigns, err := s.st.Assignments()
	if err != nil {
		return ""
	}
	if a, ok := assigns[ch]; ok && a.Workspace > 0 {
		return strconv.FormatInt(a.Workspace, 10)
	}
	return ""
}

func (s *Server) channelsInGuild(guildID string) []string {
	gid, err := strconv.ParseInt(guildID, 10, 64)
	if err != nil || gid <= 0 {
		return nil
	}
	assigns, err := s.st.Assignments()
	if err != nil {
		return nil
	}
	var out []string
	for ch, a := range assigns {
		if a.Workspace == gid {
			out = append(out, ch)
		}
	}
	return out
}

func (s *Server) canManageWebPages(c caller) bool {
	return s.may(c, store.Host, access.NeedBash) == nil
}

func (s *Server) callerWebPageAllowed(c caller, p store.WebPage) bool {
	if s.canManageWebPages(c) {
		return true
	}
	switch p.Access {
	case "", "all":
		return true
	case "members":
		return s.nonGuest(c) || c.byAgent()
	case "selected":
		if len(p.AllowUsers) == 0 {
			return false
		}
		ids := []string{}
		if c.Login != "" {
			ids = append(ids, c.Login)
			if s.self != "" {
				ids = append(ids, s.self+"/"+c.Login)
			}
		}
		if c.session != "" {
			ids = append(ids, c.session, "agent:"+c.session)
			if s.self != "" {
				ids = append(ids, s.self+"/agent:"+c.session)
			}
		}
		for _, allow := range p.AllowUsers {
			for _, id := range ids {
				if id != "" && strings.EqualFold(allow, id) {
					return true
				}
			}
		}
		return false
	default:
		return false
	}
}

func (s *Server) resolveWebPagePort(ctx context.Context, p store.WebPage) (port int, procState string) {
	port = p.Port
	if p.ProcID != "" && s.Procs != nil {
		if entry, err := s.Procs.Get(ctx, p.ProcID, false); err == nil {
			procState = entry.State
			if entry.Port > 0 {
				port = entry.Port
			}
		} else {
			procState = "missing"
		}
	}
	return port, procState
}

func (s *Server) toAPIWebPage(ctx context.Context, c caller, p store.WebPage, issueToken bool) api.WebPage {
	allowed := s.callerWebPageAllowed(c, p)
	canManage := s.canManageWebPages(c)
	port, procState := s.resolveWebPagePort(ctx, p)
	out := api.WebPage{
		ID:         p.ID,
		Scope:      p.Scope,
		Target:     p.Target,
		Title:      p.Title,
		Kind:       p.Kind,
		Entry:      p.Entry,
		ProcID:     p.ProcID,
		Port:       port,
		ProcState:  procState,
		Access:     cmp.Or(p.Access, "all"),
		AllowUsers: p.AllowUsers,
		Allowed:    allowed,
		CanManage:  canManage,
		CreatedBy:  p.CreatedBy,
		CreatedAt:  p.CreatedAt,
		UpdatedAt:  p.UpdatedAt,
	}
	if canManage {
		out.Path = p.Path
	}
	if allowed && issueToken {
		tok := s.wpTokens.issue(p.ID)
		out.ServeURL = "/w/" + tok + "/"
	}
	return out
}

func (s *Server) notifyWebPages(scope, target string) {
	now := time.Now().UnixMilli()
	var channels []string
	if scope == "channel" && target != "" {
		channels = []string{target}
	} else if scope == "guild" && target != "" {
		channels = s.channelsInGuild(target)
	}
	for _, ch := range channels {
		pages := s.webPagesForChannel(ch)
		var latestID string
		var latestAt int64
		for _, p := range pages {
			if p.UpdatedAt > latestAt {
				latestAt = p.UpdatedAt
				latestID = p.ID
			}
		}
		s.hub.Set("webpages:"+ch, api.WebPageSignal{
			Rev:      now,
			Count:    len(pages),
			LatestID: latestID,
			LatestAt: latestAt,
		})
	}
}

func (s *Server) webPagesForChannel(ch string) []store.WebPage {
	var out []store.WebPage
	seen := make(map[string]struct{})
	if list, err := s.st.WebPagesByScope("channel", ch); err == nil {
		for _, p := range list {
			seen[p.ID] = struct{}{}
			out = append(out, p)
		}
	}
	if gid := s.guildOfChannel(ch); gid != "" {
		if list, err := s.st.WebPagesByScope("guild", gid); err == nil {
			for _, p := range list {
				if _, ok := seen[p.ID]; !ok {
					seen[p.ID] = struct{}{}
					out = append(out, p)
				}
			}
		}
	}
	slices.SortFunc(out, func(a, b store.WebPage) int {
		if a.UpdatedAt != b.UpdatedAt {
			if a.UpdatedAt > b.UpdatedAt {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return out
}

func (s *Server) firstChannelOfSession(sessionID string) string {
	if sessionID == "" || s.ch == nil {
		return ""
	}
	if chs := s.ch.Of(sessionID); len(chs) > 0 {
		return chs[0]
	}
	return ""
}

func (s *Server) webpagesList(w http.ResponseWriter, r *http.Request) {
	c := callerOf(r)
	ch := strings.TrimSpace(r.URL.Query().Get("channel"))
	guild := strings.TrimSpace(r.URL.Query().Get("guild"))
	if ch == "" && guild == "" && c.session != "" {
		if ownCh := s.firstChannelOfSession(c.session); ownCh != "" {
			ch = ownCh
		}
	}

	var rows []store.WebPage
	switch {
	case ch != "":
		if !s.canManageWebPages(c) && !s.seesID(c, ch) {
			s.forbid(w, r, &access.Denied{What: "webpages", Rule: "caller cannot view channel"})
			return
		}
		rows = s.webPagesForChannel(ch)
	case guild != "":
		gid, err := strconv.ParseInt(guild, 10, 64)
		if err != nil || gid <= 0 {
			fail(w, http.StatusBadRequest, "invalid guild id")
			return
		}
		if !s.canManageWebPages(c) && !s.seesGuild(c, gid) {
			s.forbid(w, r, &access.Denied{What: "webpages", Rule: "caller cannot view guild"})
			return
		}
		seen := make(map[string]struct{})
		if list, err := s.st.WebPagesByScope("guild", guild); err == nil {
			for _, p := range list {
				seen[p.ID] = struct{}{}
				rows = append(rows, p)
			}
		}
		for _, gch := range s.channelsInGuild(guild) {
			if !s.canManageWebPages(c) && !s.seesID(c, gch) {
				continue
			}
			if list, err := s.st.WebPagesByScope("channel", gch); err == nil {
				for _, p := range list {
					if _, ok := seen[p.ID]; !ok {
						seen[p.ID] = struct{}{}
						rows = append(rows, p)
					}
				}
			}
		}
	default:
		if !s.canManageWebPages(c) {
			fail(w, http.StatusBadRequest, "channel or guild query parameter required")
			return
		}
		var err error
		rows, err = s.st.WebPagesByScope("", "")
		if err != nil {
			s.error(w, r, err)
			return
		}
	}

	out := make([]api.WebPage, 0, len(rows))
	for _, p := range rows {
		out = append(out, s.toAPIWebPage(r.Context(), c, p, true))
	}
	w.Header().Set("Cache-Control", "no-store")
	reply(w, http.StatusOK, api.WebPageList{Pages: out})
}

func generateWebPageID() string {
	var raw [6]byte
	_, _ = rand.Read(raw[:])
	return "wp_" + strings.ToLower(base64.RawURLEncoding.EncodeToString(raw[:]))
}

func validateWebPageAccess(a string) (string, error) {
	a = strings.TrimSpace(strings.ToLower(a))
	if a == "" {
		return "all", nil
	}
	switch a {
	case "all", "members", "selected":
		return a, nil
	default:
		return "", fmt.Errorf("invalid access %q (want all, members, or selected)", a)
	}
}

func (s *Server) webpagesUpsert(w http.ResponseWriter, r *http.Request) {
	var req api.WebPageUpsert
	if !readJSON(w, r, &req) {
		return
	}
	c := callerOf(r)
	rec, code, msg, err := s.upsertWebPage(r.Context(), c, req)
	if err != nil {
		s.error(w, r, err)
		return
	}
	if code != 0 {
		fail(w, code, msg)
		return
	}
	reply(w, http.StatusOK, s.toAPIWebPage(r.Context(), c, rec, true))
}

// upsertWebPage is the single source of truth for validating and persisting a webpage
// (shared by POST /v1/internal/webpages and POST /v1/internal/procs mount).
func (s *Server) upsertWebPage(ctx context.Context, c caller, req api.WebPageUpsert) (store.WebPage, int, string, error) {
	id := strings.TrimSpace(req.ID)
	if id == "" {
		id = generateWebPageID()
	} else if !webPageIDRe.MatchString(id) {
		return store.WebPage{}, http.StatusBadRequest, "invalid webpage id (want [a-z0-9][a-z0-9_-]{0,47})", nil
	}

	var scope, target string
	if g := strings.TrimSpace(req.Guild); g != "" {
		if gid, err := strconv.ParseInt(g, 10, 64); err != nil || gid <= 0 {
			return store.WebPage{}, http.StatusBadRequest, "invalid guild id", nil
		}
		scope = "guild"
		target = g
	} else {
		ch := strings.TrimSpace(req.Channel)
		if ch == "" && c.session != "" {
			ch = cmp.Or(s.firstChannelOfSession(c.session), c.session)
		}
		if ch == "" {
			return store.WebPage{}, http.StatusBadRequest, "channel or guild is required", nil
		}
		scope = "channel"
		target = ch
	}

	title := strings.TrimSpace(req.Title)
	if title == "" {
		return store.WebPage{}, http.StatusBadRequest, "title is required", nil
	}

	kind := strings.TrimSpace(strings.ToLower(req.Kind))
	if kind == "" {
		if strings.TrimSpace(req.ProcID) != "" || req.Port > 0 {
			kind = "service"
		} else {
			kind = "static"
		}
	}

	var resolvedPath, entry, procID string
	var port int
	switch kind {
	case "static":
		rawPath := strings.TrimSpace(req.Path)
		if rawPath == "" {
			return store.WebPage{}, http.StatusBadRequest, "path is required for static webpage", nil
		}
		hp, err := s.hostPath(c, rawPath)
		if err != nil {
			return store.WebPage{}, http.StatusBadRequest, err.Error(), nil
		}
		checked, err := s.files.CheckPath(hp)
		if err != nil {
			return store.WebPage{}, http.StatusForbidden, err.Error(), nil
		}
		st, err := os.Stat(checked)
		if err != nil {
			return store.WebPage{}, http.StatusUnprocessableEntity, fmt.Sprintf("static path not found: %v", err), nil
		}
		resolvedPath = checked
		entry = strings.TrimSpace(req.Entry)
		if st.IsDir() {
			if entry == "" {
				entry = "index.html"
			}
			if strings.Contains(entry, "..") || strings.ContainsAny(entry, `/\`) {
				return store.WebPage{}, http.StatusBadRequest, "entry must be a plain file name", nil
			}
			idxCand := filepath.Join(checked, entry)
			if _, err := s.files.CheckPath(idxCand); err != nil {
				return store.WebPage{}, http.StatusForbidden, err.Error(), nil
			}
		} else {
			ext := strings.ToLower(filepath.Ext(checked))
			if ext != ".html" && ext != ".htm" {
				return store.WebPage{}, http.StatusBadRequest, "static file must be .html or .htm (or a directory)", nil
			}
			entry = filepath.Base(checked)
		}
	case "service":
		procID = strings.TrimSpace(req.ProcID)
		port = req.Port
		if procID != "" {
			if s.Procs == nil {
				return store.WebPage{}, http.StatusServiceUnavailable, "managed process host unavailable", nil
			}
			e, err := s.Procs.Get(ctx, procID, false)
			if err != nil {
				return store.WebPage{}, http.StatusNotFound, "prochost service not found: " + procID, nil
			}
			if port == 0 {
				port = e.Port
			}
		}
		if port < 1 || port > 65535 {
			return store.WebPage{}, http.StatusBadRequest, "service webpage requires port 1..65535 (or a prochost service with port set)", nil
		}
		if s.isOwnHTTPPort(nil, port) {
			return store.WebPage{}, http.StatusForbidden, "cannot proxy to Iridium's own HTTP listen port", nil
		}
	default:
		return store.WebPage{}, http.StatusBadRequest, "kind must be static or service", nil
	}

	acc, err := validateWebPageAccess(req.Access)
	if err != nil {
		return store.WebPage{}, http.StatusBadRequest, err.Error(), nil
	}

	now := time.Now().UnixMilli()
	prev, hadPrev, err := s.st.WebPage(id)
	if err != nil {
		return store.WebPage{}, 0, "", err
	}
	createdAt := now
	createdBy := cmp.Or(c.Login, c.session)
	if hadPrev {
		createdAt = prev.CreatedAt
		createdBy = prev.CreatedBy
	}

	rec := store.WebPage{
		ID:         id,
		Scope:      scope,
		Target:     target,
		Title:      title,
		Kind:       kind,
		Path:       resolvedPath,
		Entry:      entry,
		ProcID:     procID,
		Port:       port,
		Access:     acc,
		AllowUsers: req.AllowUsers,
		CreatedBy:  createdBy,
		CreatedAt:  createdAt,
		UpdatedAt:  now,
	}
	if err := s.st.UpsertWebPage(rec); err != nil {
		return store.WebPage{}, 0, "", err
	}
	s.wpTokens.revokePage(id)
	if hadPrev && (prev.Scope != rec.Scope || prev.Target != rec.Target) {
		s.notifyWebPages(prev.Scope, prev.Target)
	}
	s.notifyWebPages(rec.Scope, rec.Target)
	return rec, 0, "", nil
}

func (s *Server) webpagesPatch(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	rec, ok, err := s.st.WebPage(id)
	if err != nil {
		s.error(w, r, err)
		return
	}
	if !ok {
		fail(w, http.StatusNotFound, "webpage not found")
		return
	}
	var req api.WebPagePatch
	if !readJSON(w, r, &req) {
		return
	}
	c := callerOf(r)

	if req.Title != nil {
		t := strings.TrimSpace(*req.Title)
		if t == "" {
			fail(w, http.StatusBadRequest, "title cannot be empty")
			return
		}
		rec.Title = t
	}
	if req.Path != nil {
		if rec.Kind != "static" {
			fail(w, http.StatusBadRequest, "path applies only to static webpages")
			return
		}
		hp, err := s.hostPath(c, strings.TrimSpace(*req.Path))
		if err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		checked, err := s.files.CheckPath(hp)
		if err != nil {
			fail(w, http.StatusForbidden, err.Error())
			return
		}
		if _, err := os.Stat(checked); err != nil {
			fail(w, http.StatusUnprocessableEntity, fmt.Sprintf("static path not found: %v", err))
			return
		}
		rec.Path = checked
	}
	if req.Entry != nil {
		e := strings.TrimSpace(*req.Entry)
		if strings.Contains(e, "..") || strings.ContainsAny(e, `/\`) {
			fail(w, http.StatusBadRequest, "entry must be a plain file name")
			return
		}
		rec.Entry = e
	}
	if rec.Kind == "static" && rec.Path != "" {
		if st, err := os.Stat(rec.Path); err == nil && st.IsDir() {
			if _, err := s.files.CheckPath(filepath.Join(rec.Path, cmp.Or(rec.Entry, "index.html"))); err != nil {
				fail(w, http.StatusForbidden, err.Error())
				return
			}
		}
	}
	if req.ProcID != nil {
		if rec.Kind != "service" {
			fail(w, http.StatusBadRequest, "proc_id applies only to service webpages")
			return
		}
		pid := strings.TrimSpace(*req.ProcID)
		if pid != "" {
			if s.Procs == nil {
				fail(w, http.StatusServiceUnavailable, "managed process host unavailable")
				return
			}
			e, err := s.Procs.Get(r.Context(), pid, false)
			if err != nil {
				fail(w, http.StatusNotFound, "prochost service not found: "+pid)
				return
			}
			if e.Port > 0 && req.Port == nil {
				if s.isOwnHTTPPort(r, e.Port) {
					fail(w, http.StatusForbidden, "cannot proxy to Iridium's own HTTP listen port")
					return
				}
				rec.Port = e.Port
			}
		}
		rec.ProcID = pid
	}
	if req.Port != nil {
		if rec.Kind != "service" {
			fail(w, http.StatusBadRequest, "port applies only to service webpages")
			return
		}
		if *req.Port < 1 || *req.Port > 65535 {
			fail(w, http.StatusBadRequest, "port must be 1..65535")
			return
		}
		if s.isOwnHTTPPort(r, *req.Port) {
			fail(w, http.StatusForbidden, "cannot proxy to Iridium's own HTTP listen port")
			return
		}
		rec.Port = *req.Port
	}
	if req.Access != nil {
		acc, err := validateWebPageAccess(*req.Access)
		if err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		rec.Access = acc
	}
	if req.AllowUsers != nil {
		rec.AllowUsers = *req.AllowUsers
	}
	rec.UpdatedAt = time.Now().UnixMilli()

	if err := s.st.UpsertWebPage(rec); err != nil {
		s.error(w, r, err)
		return
	}
	s.wpTokens.revokePage(id)
	s.notifyWebPages(rec.Scope, rec.Target)
	reply(w, http.StatusOK, s.toAPIWebPage(r.Context(), c, rec, true))
}

func (s *Server) webpagesDelete(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	rec, ok, err := s.st.WebPage(id)
	if err != nil {
		s.error(w, r, err)
		return
	}
	if !ok {
		fail(w, http.StatusNotFound, "webpage not found")
		return
	}
	if _, err := s.st.DeleteWebPage(id); err != nil {
		s.error(w, r, err)
		return
	}
	s.wpTokens.revokePage(id)
	s.notifyWebPages(rec.Scope, rec.Target)
	reply(w, http.StatusOK, map[string]bool{"ok": true})
}

// serveWebPageProxy serves /w/{tok}/... for sandboxed interactive web pages (static file/dir or
// reverse-proxied local service) without exposing Iridium's cookies or /v1/internal APIs.
func (s *Server) serveWebPageProxy(w http.ResponseWriter, r *http.Request) {
	if _, ok := validWebPageHost(r.Host); !ok {
		http.Error(w, "invalid host header", http.StatusBadRequest)
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/w/")
	tok, sub, hasSlash := strings.Cut(rest, "/")
	if tok == "" {
		http.NotFound(w, r)
		return
	}
	pageID, ok := s.wpTokens.resolve(tok)
	if !ok {
		http.Error(w, "webpage session expired or invalid", http.StatusForbidden)
		return
	}
	rec, ok, err := s.st.WebPage(pageID)
	if err != nil || !ok {
		http.NotFound(w, r)
		return
	}
	if !hasSlash {
		target := "/w/" + tok + "/"
		if r.URL.RawQuery != "" {
			target += "?" + r.URL.RawQuery
		}
		http.Redirect(w, r, target, http.StatusTemporaryRedirect)
		return
	}

	prefixURL, hostOrigin := webPageOriginPrefix(r, tok)
	applyWebPageSandboxHeaders(w.Header(), prefixURL, hostOrigin, rec.Kind == "service")

	switch rec.Kind {
	case "static":
		s.serveWebPageStatic(w, r, rec, tok, sub)
	case "service":
		s.serveWebPageService(w, r, rec, tok, sub, prefixURL, hostOrigin)
	default:
		http.NotFound(w, r)
	}
}

func (s *Server) isOwnHTTPPort(r *http.Request, port int) bool {
	if s == nil || port < 1 || port > 65535 {
		return false
	}
	checkAddr := func(addr string) bool {
		if addr == "" {
			return false
		}
		_, ps, err := net.SplitHostPort(addr)
		if err != nil {
			return false
		}
		p, err := strconv.Atoi(ps)
		return err == nil && p == port
	}
	if checkAddr(s.listenConfig().Listen) {
		return true
	}
	if f := s.front.Load(); f != nil {
		if a := f.Addr(); a != nil && checkAddr(a.String()) {
			return true
		}
	}
	if r != nil {
		if la, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr); ok && la != nil && checkAddr(la.String()) {
			return true
		}
	}
	return false
}

// validWebPageHost validates r.Host as a strict HTTP authority (DNS name, IPv4, or bracketed IPv6
// with optional numeric port 1..65535), rejecting semicolons, whitespace, control characters, and
// any CSP token injection syntax. An empty Host returns ("", true).
func validWebPageHost(raw string) (string, bool) {
	if raw == "" {
		return "", true
	}
	if len(raw) > 255 {
		return "", false
	}
	for i := 0; i < len(raw); i++ {
		ch := raw[i]
		if ch <= 0x20 || ch >= 0x7f {
			return "", false
		}
		switch ch {
		case ';', ',', '\'', '"', '/', '\\', '?', '#', '@', '%', '*':
			return "", false
		}
	}
	validPort := func(ps string) bool {
		if ps == "" || len(ps) > 5 {
			return false
		}
		for i := 0; i < len(ps); i++ {
			if ps[i] < '0' || ps[i] > '9' {
				return false
			}
		}
		n, err := strconv.Atoi(ps)
		return err == nil && n >= 1 && n <= 65535
	}
	var hostPart string
	if strings.HasPrefix(raw, "[") {
		if strings.HasSuffix(raw, "]") {
			hostPart = raw[1 : len(raw)-1]
		} else {
			h, ps, err := net.SplitHostPort(raw)
			if err != nil || !validPort(ps) || raw != "["+h+"]:"+ps {
				return "", false
			}
			hostPart = h
		}
		addr, err := netip.ParseAddr(hostPart)
		if err != nil || !addr.Is6() || addr.Zone() != "" {
			return "", false
		}
		return raw, true
	}
	hostPart = raw
	if strings.Contains(raw, ":") {
		h, ps, err := net.SplitHostPort(raw)
		if err != nil || !validPort(ps) || raw != h+":"+ps {
			return "", false
		}
		hostPart = h
	}
	if hostPart == "" {
		return "", false
	}
	if addr, err := netip.ParseAddr(hostPart); err == nil {
		return raw, addr.Is4()
	}
	trimmed := strings.TrimSuffix(hostPart, ".")
	if trimmed == "" {
		return "", false
	}
	for label := range strings.SplitSeq(trimmed, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return "", false
		}
		for i := 0; i < len(label); i++ {
			ch := label[i]
			if !((ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '-') {
				return "", false
			}
		}
	}
	return raw, true
}

func webPageOriginPrefix(r *http.Request, tok string) (prefixURL, hostOrigin string) {
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	host, ok := validWebPageHost(r.Host)
	if !ok || host == "" {
		return "'self'", ""
	}
	hostOrigin = scheme + "://" + host
	return hostOrigin + "/w/" + tok + "/", hostOrigin
}

func applyWebPageSandboxHeaders(h http.Header, prefixURL, hostOrigin string, allowWS bool) {
	if prefixURL == "" {
		prefixURL = "'self'"
	}
	connectSrc := prefixURL + " data: blob:"
	if allowWS {
		if strings.HasPrefix(prefixURL, "https://") {
			connectSrc += " wss://" + strings.TrimPrefix(prefixURL, "https://")
		} else if strings.HasPrefix(prefixURL, "http://") {
			connectSrc += " ws://" + strings.TrimPrefix(prefixURL, "http://")
		}
	}
	frameAncestors := "'self'"
	if hostOrigin != "" {
		frameAncestors += " " + hostOrigin
	}
	const viz = "https://persistent.oaistatic.com/plugins/visualize/"
	csp := fmt.Sprintf(
		"sandbox allow-scripts allow-forms allow-downloads allow-popups; "+
			"default-src 'none'; "+
			"script-src 'unsafe-inline' 'unsafe-eval' blob: %s %s; "+
			"style-src 'unsafe-inline' %s %s; "+
			"img-src data: blob: %s; "+
			"font-src data: %s; "+
			"media-src data: blob: %s; "+
			"connect-src %s; "+
			"frame-ancestors %s",
		prefixURL, viz, prefixURL, viz, prefixURL, prefixURL, prefixURL, connectSrc, frameAncestors,
	)
	h.Set("Content-Security-Policy", csp)
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Del("X-Frame-Options")
}

func (s *Server) serveWebPageStatic(w http.ResponseWriter, r *http.Request, rec store.WebPage, tok, sub string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if _, err := s.files.CheckPath(rec.Path); err != nil {
		http.Error(w, "forbidden path", http.StatusForbidden)
		return
	}
	rootReal, err := filepath.EvalSymlinks(rec.Path)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if _, err := s.files.CheckPath(rootReal); err != nil {
		http.Error(w, "forbidden path", http.StatusForbidden)
		return
	}
	st, err := os.Stat(rootReal)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	var targetFile string
	if !st.IsDir() {
		if sub != "" && sub != filepath.Base(rootReal) {
			http.NotFound(w, r)
			return
		}
		targetFile = rootReal
	} else {
		cleaned := path.Clean("/" + sub)
		if cleaned == "/" {
			cleaned = "/" + cmp.Or(rec.Entry, "index.html")
		}
		parts := strings.Split(strings.TrimPrefix(cleaned, "/"), "/")
		for _, part := range parts {
			if part == "" || part == "." || part == ".." || strings.HasPrefix(part, ".") {
				http.Error(w, "forbidden path", http.StatusForbidden)
				return
			}
		}
		cand := filepath.Join(append([]string{rootReal}, parts...)...)
		candReal, err := filepath.EvalSymlinks(cand)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		if candReal != rootReal && !pathsafe.Within(candReal, rootReal) {
			http.Error(w, "forbidden path", http.StatusForbidden)
			return
		}
		cst, err := os.Stat(candReal)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		if cst.IsDir() {
			idx := filepath.Join(candReal, cmp.Or(rec.Entry, "index.html"))
			idxReal, err := filepath.EvalSymlinks(idx)
			if err != nil {
				http.NotFound(w, r)
				return
			}
			if idxReal != rootReal && !pathsafe.Within(idxReal, rootReal) {
				http.Error(w, "forbidden path", http.StatusForbidden)
				return
			}
			ist, err := os.Stat(idxReal)
			if err != nil || ist.IsDir() {
				http.NotFound(w, r)
				return
			}
			targetFile = idxReal
		} else {
			targetFile = candReal
		}
	}
	if _, err := s.files.CheckPath(targetFile); err != nil {
		http.Error(w, "forbidden path", http.StatusForbidden)
		return
	}

	ext := strings.ToLower(filepath.Ext(targetFile))
	if ext == ".html" || ext == ".htm" {
		const maxStaticHTML = 8 << 20
		b, err := os.ReadFile(targetFile)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		if len(b) > maxStaticHTML {
			http.Error(w, "HTML file too large", http.StatusRequestEntityTooLarge)
			return
		}
		injected := injectWebPageRuntime(b, tok, r.URL.Query().Get("theme"), r.URL.Query().Get("layout"))
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "private, no-cache")
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = w.Write(injected)
		}
		return
	}

	ct := mime.TypeByExtension(ext)
	if ct == "" {
		ct = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "private, no-cache")
	http.ServeFile(w, r, targetFile)
}

func (s *Server) serveWebPageService(w http.ResponseWriter, r *http.Request, rec store.WebPage, tok, sub, prefixURL, hostOrigin string) {
	port, _ := s.resolveWebPagePort(r.Context(), rec)
	if port < 1 || port > 65535 {
		http.Error(w, "service has no active port", http.StatusBadGateway)
		return
	}
	if s.isOwnHTTPPort(r, port) {
		http.Error(w, "cannot proxy to Iridium's own HTTP listen port", http.StatusForbidden)
		return
	}
	upstream, _ := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", port))
	reqTheme := r.URL.Query().Get("theme")
	reqLayout := r.URL.Query().Get("layout")
	proxy := &httputil.ReverseProxy{
		FlushInterval: -1,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(upstream)
			pr.Out.Host = upstream.Host
			pr.Out.URL.Path = "/" + sub
			pr.Out.URL.RawPath = ""
			// Never forward Iridium cookies or auth headers to user/agent backend services.
			pr.Out.Header.Del("Cookie")
			pr.Out.Header.Del("Authorization")
			// Disable upstream compression for HTML navigation requests so theme shim injects cleanly.
			if strings.Contains(pr.In.Header.Get("Accept"), "text/html") {
				pr.Out.Header.Del("Accept-Encoding")
			}
		},
		ModifyResponse: func(resp *http.Response) error {
			resp.Header.Del("Set-Cookie")
			applyWebPageSandboxHeaders(resp.Header, prefixURL, hostOrigin, true)
			ct := strings.ToLower(resp.Header.Get("Content-Type"))
			if strings.Contains(ct, "text/html") && resp.Header.Get("Content-Encoding") == "" {
				body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
				_ = resp.Body.Close()
				if err != nil {
					return err
				}
				injected := injectWebPageRuntime(body, tok, reqTheme, reqLayout)
				resp.Body = io.NopCloser(bytes.NewReader(injected))
				resp.ContentLength = int64(len(injected))
				resp.Header.Set("Content-Length", strconv.Itoa(len(injected)))
			}
			return nil
		},
		ErrorHandler: func(rw http.ResponseWriter, _ *http.Request, err error) {
			applyWebPageSandboxHeaders(rw.Header(), prefixURL, hostOrigin, true)
			rw.Header().Set("Content-Type", "text/html; charset=utf-8")
			rw.WriteHeader(http.StatusBadGateway)
			_, _ = fmt.Fprintf(rw, `<!doctype html><meta charset="utf-8"><body style="margin:0;height:100dvh;display:grid;place-items:center;font-family:system-ui,sans-serif;color:#666;background:transparent"><div style="text-align:center;padding:16px"><div style="font-size:14px;font-weight:600;margin-bottom:6px">服务未响应 (127.0.0.1:%d)</div><div style="font-size:12px;opacity:.8">%s</div></div></body>`, port, err.Error())
		},
	}
	proxy.ServeHTTP(w, r)
}

func injectWebPageRuntime(doc []byte, tok, theme, layout string) []byte {
	if theme != "dark" && theme != "light" {
		theme = "light"
	}
	if layout != "phone" && layout != "desktop" {
		layout = "desktop"
	}
	base := "/w/" + tok
	shim := fmt.Sprintf(`<style data-ir-stage>
:root{color-scheme:light dark;--ir-paper:#fdfdfd;--ir-ink:#292929;--ir-ink-2:#666666;--ir-ink-3:#8c8c8c;--ir-fill:#f1f1f2;--ir-edge:rgba(0,0,0,.085);--ir-run:#2ea45f;--ir-need:#d98e2b;--ir-err:#d9483b}
:root[data-theme="dark"]{--ir-paper:#19191b;--ir-ink:#ededef;--ir-ink-2:#a8a8b0;--ir-ink-3:#7c7c85;--ir-fill:#252529;--ir-edge:rgba(255,255,255,.1);--ir-run:#3fc276;--ir-need:#e8a445;--ir-err:#eb6255}
html,body{min-height:100%%}
</style><script data-ir-stage>(()=>{const r=document.documentElement;window.__IR_BASE__=%q;const apply=(t,l,v)=>{if(t==="dark"||t==="light"){r.dataset.theme=t;r.style.colorScheme=t}if(l==="phone"||l==="desktop")r.dataset.layout=l;if(v&&typeof v==="object")for(const[k,val]of Object.entries(v))if(k.startsWith("--ir-")&&typeof val==="string")r.style.setProperty(k,val)};apply(%q,%q);addEventListener("message",e=>{const d=e.data;if(d&&d.type==="ir-stage-theme")apply(d.theme,d.layout,d.vars)})})()</script>`, base, theme, layout)

	start := bytes.TrimSpace(bytes.TrimPrefix(doc, []byte("\xef\xbb\xbf")))
	lower := bytes.ToLower(start[:min(len(start), 2048)])
	if !bytes.Contains(lower, []byte("<!doctype")) && !bytes.Contains(lower, []byte("<html")) {
		head := []byte(`<!doctype html><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">` + shim)
		return append(head, start...)
	}
	if idx := bytes.Index(bytes.ToLower(doc), []byte("</head>")); idx >= 0 {
		out := make([]byte, 0, len(doc)+len(shim))
		out = append(out, doc[:idx]...)
		out = append(out, shim...)
		out = append(out, doc[idx:]...)
		return out
	}
	return append(append([]byte{}, doc...), shim...)
}

// Keep prochost imported cleanly when resolving service states.
var _ = prochost.KindService
