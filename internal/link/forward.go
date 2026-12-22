package link

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"

	"github.com/kumoSleeping/iridium/internal/satori"
)

const maxForwardRetryBody = 64 << 10

// HeaderSession names, on a request this Iridium sends on to B (Forward), the session B's agent
// it is of, by B's ID for it: the header the local ir names its session by (server.HeaderSession).
const HeaderSession = "X-Iridium-Session"

// CallbackHeader carries the per-terminal random secret issued by B on POST internal/terms/run so
// nested ir inside A's Link terminal can prove it belongs to that live terminal.
const CallbackHeader = "X-Iridium-Link-Callback"

// Forward serves r at B of link id, as B's session's agent (session: B's ID for it): r's method,
// path, query and body, with this Iridium's TOKEN for B and HeaderSession alone, B's answer
// into w. False: no such link (nothing written).
func (m *Manager) Forward(w http.ResponseWriter, r *http.Request, id, session string, sameTurn func() bool) bool {
	l, ok := m.get(id)
	if !ok {
		return false
	}
	to, err := url.Parse(l.addr())
	if err != nil || to.Host == "" {
		return false
	}
	began := time.Now()
	transport := m.hc.Transport
	if sameTurn != nil && forwardReadOnly(r.Method, r.URL.Path) {
		var okBody bool
		r, okBody = bufferForwardBody(r, maxForwardRetryBody)
		if okBody {
			transport = turnRead{transport, func() bool {
				now, ok := m.get(id)
				return ok && now.On && now.App == l.App && now.Token == l.Token && now.addr() == l.addr() && sameTurn()
			}}
		}
	}
	p := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(to)
			// Nothing of the caller here but the body's kind and the login it speaks as (B's, as
			// B's meta told it): B's own TOKEN, and whose agent.
			h := http.Header{}
			for _, k := range []string{"Content-Type", "Accept", "Accept-Encoding", satori.HeaderPlatform, satori.HeaderUser, CallbackHeader, HopsHeader} {
				if v := pr.In.Header.Values(k); len(v) > 0 {
					h[k] = v
				}
			}
			h.Set("Authorization", "Bearer "+l.Token)
			h.Set(HeaderSession, session)
			pr.Out.Header = h
		},
		Transport: transport,
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			m.logf("link %s: an agent's ir sent on (%s %s, session %s, after %s): %v", id, r.Method, r.URL.Path, session, time.Since(began).Round(time.Millisecond), err)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`{"code":"unreachable","message":"the Iridium this turn was called from is not reached"}`))
		},
	}
	p.ServeHTTP(w, r)
	return true
}

func forwardReadOnly(method, path string) bool {
	switch method {
	case http.MethodGet, http.MethodHead:
		return true
	case http.MethodPost:
		sub, ok := strings.CutPrefix(path, "/v1/")
		if !ok {
			return false
		}
		return sub == "meta" ||
			strings.HasPrefix(sub, "internal/block.") ||
			(!strings.HasPrefix(sub, "internal/") && (strings.HasSuffix(sub, ".get") || strings.HasSuffix(sub, ".list")))
	default:
		return false
	}
}

func bufferForwardBody(r *http.Request, limit int64) (*http.Request, bool) {
	if r.Body == nil || r.Body == http.NoBody {
		out := r.Clone(r.Context())
		out.Body = http.NoBody
		out.GetBody = func() (io.ReadCloser, error) { return http.NoBody, nil }
		out.ContentLength = 0
		return out, true
	}
	if r.ContentLength > limit {
		return r, false
	}
	orig := r.Body
	buf, err := io.ReadAll(io.LimitReader(orig, limit+1))
	if err != nil {
		_ = orig.Close()
		out := r.Clone(r.Context())
		out.Body = io.NopCloser(errReader{err})
		return out, false
	}
	if int64(len(buf)) > limit {
		out := r.Clone(r.Context())
		out.Body = readCloser{Reader: io.MultiReader(bytes.NewReader(buf), orig), Closer: orig}
		return out, false
	}
	_ = orig.Close()
	out := r.Clone(r.Context())
	out.Body = io.NopCloser(bytes.NewReader(buf))
	out.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(buf)), nil
	}
	out.ContentLength = int64(len(buf))
	return out, true
}

type errReader struct{ err error }

func (e errReader) Read([]byte) (int, error) { return 0, e.err }

type readCloser struct {
	io.Reader
	io.Closer
}

// Retry before sending headers only. Once the response has started it
// belongs to the caller, including streamed files. Never replay a write.
type turnRead struct {
	next    http.RoundTripper
	current func() bool
}

func (t turnRead) RoundTrip(req *http.Request) (*http.Response, error) {
	next := t.next
	if next == nil {
		next = http.DefaultTransport
	}
	for attempt := 0; ; attempt++ {
		clone := req.Clone(req.Context())
		if req.GetBody != nil {
			body, err := req.GetBody()
			if err != nil {
				return nil, err
			}
			clone.Body = body
		}
		res, err := next.RoundTrip(clone)
		if attempt == 2 || (err == nil && res.StatusCode != http.StatusBadGateway && res.StatusCode != http.StatusServiceUnavailable && res.StatusCode != http.StatusGatewayTimeout) {
			return res, err
		}
		if !t.current() {
			return res, err
		}
		select {
		case <-req.Context().Done():
			if res != nil {
				res.Body.Close()
			}
			return nil, req.Context().Err()
		case <-time.After(time.Duration(attempt+1) * 250 * time.Millisecond):
		}
		if !t.current() {
			return res, err
		}
		if res != nil {
			res.Body.Close()
		}
	}
}
