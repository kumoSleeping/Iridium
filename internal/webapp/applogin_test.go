package webapp

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kumoSleeping/iridium/internal/gate"
)

type appStartReply struct {
	ID, Code, URL string
	Number        int
	OneKey        bool
}

type appPollReply struct {
	Status, Ticket, Name string
	Seen                 bool
}

// number is what request id's new device shows (0: no such request).
func (h *harness) number(id string) int {
	h.w.apps.mu.Lock()
	defer h.w.apps.mu.Unlock()
	if l, ok := h.w.apps.m[id]; ok {
		return l.number
	}
	return 0
}

// startApp is the app's first step: no cookie, no Origin (not a page); from the browser's network.
func (h *harness) startApp(name, secret string) appStartReply { return h.startAppAt("", name, secret) }

// startAppAt is startApp from remote ("": the browser's network).
func (h *harness) startAppAt(remote, name, secret string) appStartReply {
	h.t.Helper()
	v := sha256.Sum256([]byte(secret))
	w := h.do(req{method: "POST", path: "/_ir/api/app/start", noCookie: true, header: map[string]string{"Origin": "", "Sec-Fetch-Site": ""}, remote: remote,
		body: appStartRequest{Name: name, Verifier: base64.RawURLEncoding.EncodeToString(v[:])}})
	wantStatus(h.t, w, http.StatusOK)
	return decode[appStartReply](h.t, w)
}

func (h *harness) pollApp(id, secret string) (appPollReply, int) {
	h.t.Helper()
	w := h.do(req{method: "POST", path: "/_ir/api/app/poll", noCookie: true, header: map[string]string{"Origin": "", "Sec-Fetch-Site": ""},
		body: appPollRequest{ID: id, Secret: secret}})
	if w.Code != http.StatusOK {
		return appPollReply{}, w.Code
	}
	return decode[appPollReply](h.t, w), w.Code
}

func TestAppLogin(t *testing.T) {
	h := newHarness(t, testOrigin)
	a := &authenticator{t: t, origin: testOrigin}
	wantStatus(t, h.join(a, h.setupToken(), ptr("Kumo")), http.StatusOK)
	me, _ := h.whoami()
	browser := h.cookie

	s := h.startApp("kumo-mac", "the app's secret")
	if !strings.HasPrefix(s.URL, testOrigin+"/_ir/app?id=") || len(s.Code) != 7 {
		t.Fatalf("start: %+v", s)
	}
	h.secrets = append(h.secrets, s.ID)
	if p, _ := h.pollApp(s.ID, "the app's secret"); p.Status != "pending" {
		t.Fatalf("poll before the answer: %+v", p)
	}
	// Who has the id alone (it is in the browser's address bar) gets nothing.
	if _, code := h.pollApp(s.ID, "a guess"); code != http.StatusNotFound {
		t.Fatalf("poll with a wrong secret: %d", code)
	}
	// The page: logged in, from this site.
	h.cookie = ""
	wantStatus(t, h.do(req{method: "POST", path: "/_ir/api/app/info", body: appIDRequest{ID: s.ID}}), http.StatusUnauthorized)
	h.cookie = browser
	wantStatus(t, h.do(req{method: "POST", path: "/_ir/api/app/answer", body: appIDRequest{ID: s.ID, Allow: true, Pick: h.number(s.ID)},
		header: map[string]string{"Origin": "https://evil.test", "Sec-Fetch-Site": "cross-site"}}), http.StatusForbidden)
	// The app's, from the browser's network: 允许 alone, no numbers.
	info := decode[map[string]any](t, h.do(req{method: "POST", path: "/_ir/api/app/info", body: appIDRequest{ID: s.ID}}))
	if info["name"] != "kumo-mac" || info["code"] != nil || info["choices"] != nil {
		t.Fatalf("info: %v", info)
	}
	wantStatus(t, h.do(req{method: "POST", path: "/_ir/api/app/answer", body: appIDRequest{ID: s.ID, Allow: true}}), http.StatusOK)
	wantStatus(t, h.do(req{method: "POST", path: "/_ir/api/app/answer", body: appIDRequest{ID: s.ID, Allow: false}}), http.StatusConflict)

	p, _ := h.pollApp(s.ID, "the app's secret")
	if p.Status != "allowed" || p.Ticket == "" || p.Name != "Kumo" {
		t.Fatalf("poll after allowing: %+v", p)
	}
	h.secrets = append(h.secrets, p.Ticket)
	if _, code := h.pollApp(s.ID, "the app's secret"); code != http.StatusNotFound {
		t.Fatalf("a second ticket: %d", code)
	}

	// The app's web view: no cookie of its own yet; its page (served at /_ir/app/finish) makes
	// its key and posts the ticket: the same login.
	h.cookie = ""
	wantStatus(t, h.do(req{path: "/_ir/app/finish?ticket=" + p.Ticket}), http.StatusOK)
	app := newDevice(t)
	w := h.do(req{method: "POST", path: "/_ir/api/app/finish", body: appFinishRequest{Ticket: p.Ticket, Key: app.pub}})
	wantStatus(t, w, http.StatusOK)
	app.id = decode[map[string]any](t, w)["device"].(string)
	if h.cookie == "" || h.cookie == browser {
		t.Fatalf("finish: cookie set %v", h.cookie != "")
	}
	if c := w.Result().Cookies()[0]; c.MaxAge != int(CookieTTL/time.Second) || c.SameSite != http.SameSiteLaxMode {
		t.Fatalf("the app's cookie lasts %ds, SameSite %v (Lax: sent as the app's own page opens this site)", c.MaxAge, c.SameSite)
	}
	// Days on, its key gets it the next cookie: still in.
	h.clock.Advance(3 * 24 * time.Hour)
	if _, code := h.whoami(); code != http.StatusUnauthorized {
		t.Fatalf("the app's cookie after days: %d", code)
	}
	wantStatus(t, h.renew(app), http.StatusOK)
	if got, code := h.whoami(); code != http.StatusOK || got.Login != me.Login {
		t.Fatalf("the app is %+v (%d), want %s", got, code, me.Login)
	}
	if d := h.w.Devices(me.Login, ""); len(d) != 2 || !slices.ContainsFunc(d, func(x DeviceInfo) bool { return x.Via == ViaDevice && x.App && x.Platform == "kumo-mac" }) {
		t.Fatalf("devices: %+v", d)
	}
	// Once only.
	appCookie := h.cookie
	h.cookie = ""
	wantStatus(t, h.do(req{method: "POST", path: "/_ir/api/app/finish", body: appFinishRequest{Ticket: p.Ticket, Key: newDevice(t).pub}}), http.StatusForbidden)
	if h.cookie != "" {
		t.Fatal("a ticket used twice")
	}
	h.cookie = appCookie
	h.noSecretsLogged()
}

// 添加设备: a browser's login page asks; a device logged in otherwise allows it; one that came in
// so allows no other.
func TestAddDevice(t *testing.T) {
	h := newHarness(t, testOrigin)
	h.ua = uaWindows
	wantStatus(t, h.join(nil, h.setupToken(), ptr("Kumo")), http.StatusOK)
	issued := h.cookie
	me, _ := h.whoami()

	// The new browser (a phone): no cookie, its page asks with its secret.
	h.cookie, h.ua = "", uaIPhone
	v := sha256.Sum256([]byte("page secret"))
	w := h.do(req{method: "POST", path: "/_ir/api/app/start", body: appStartRequest{Device: true, Verifier: base64.RawURLEncoding.EncodeToString(v[:])}})
	wantStatus(t, w, http.StatusOK)
	st := decode[map[string]any](t, w)
	id := st["id"].(string)
	if _, qr := st["qr"]; qr || len(st["code"].(string)) != 7 {
		t.Fatalf("start: %v", st)
	}
	h.secrets = append(h.secrets, id)

	// The logged-in browser types the code it shows (as typed: lower case, a space for the dash),
	// and has its id; a code that names none is a failure.
	h.cookie, h.ua = issued, uaWindows
	typed := strings.ToLower(strings.Replace(st["code"].(string), "-", " ", 1))
	if got := decode[map[string]string](t, h.do(req{method: "POST", path: "/_ir/api/app/code", body: map[string]string{"code": typed}})); got["id"] != id {
		t.Fatalf("by its code: %v", got)
	}
	// Typed: the new device's page is told so (it shows its number then).
	if p, _ := h.pollApp(id, "page secret"); p.Status != "pending" || !p.Seen {
		t.Fatalf("poll once its code is typed: %+v", p)
	}
	wantStatus(t, h.do(req{method: "POST", path: "/_ir/api/app/code", body: map[string]string{"code": "000-000"}}), http.StatusNotFound)
	// Not logged in, nothing.
	h.cookie = ""
	wantStatus(t, h.do(req{method: "POST", path: "/_ir/api/app/code", body: map[string]string{"code": typed}}), http.StatusUnauthorized)
	h.cookie = issued
	info := decode[map[string]any](t, h.do(req{method: "POST", path: "/_ir/api/app/info", body: appIDRequest{ID: id}}))
	if info["platform"] != "iPhone · Safari" || info["app"] != false || info["code"] != nil || len(info["choices"].([]any)) != 3 {
		t.Fatalf("info: %v", info)
	}
	wantStatus(t, h.do(req{method: "POST", path: "/_ir/api/app/answer", body: appIDRequest{ID: id, Allow: true, Pick: h.number(id)}}), http.StatusOK)

	h.cookie, h.ua = "", uaIPhone
	p, _ := h.pollApp(id, "page secret")
	if p.Status != "allowed" {
		t.Fatalf("poll: %+v", p)
	}
	phone := newDevice(t)
	w = h.do(req{method: "POST", path: "/_ir/api/app/finish", body: appFinishRequest{Ticket: p.Ticket, Key: phone.pub}})
	wantStatus(t, w, http.StatusOK)
	added := h.cookie
	if got, _ := h.whoami(); got.Login != me.Login {
		t.Fatalf("the phone is %+v", got)
	}
	d := h.w.Devices(me.Login, h.sessionID(added))
	if len(d) != 2 || !slices.ContainsFunc(d, func(x DeviceInfo) bool {
		return x.Current && x.Via == ViaDevice && x.Platform == "iPhone · Safari" && x.Device == DevicePhone && x.Bound
	}) {
		t.Fatalf("devices: %+v", d)
	}

	// The phone, come in so, allows no other device.
	h.cookie, h.ua = "", uaWindows
	w = h.do(req{method: "POST", path: "/_ir/api/app/start", body: appStartRequest{Device: true, Verifier: base64.RawURLEncoding.EncodeToString(v[:])}})
	other := decode[map[string]any](t, w)["id"].(string)
	h.cookie = added
	wantStatus(t, h.do(req{method: "POST", path: "/_ir/api/app/info", body: appIDRequest{ID: other}}), http.StatusForbidden)
	wantStatus(t, h.do(req{method: "POST", path: "/_ir/api/app/answer", body: appIDRequest{ID: other, Allow: true, Pick: h.number(other)}}), http.StatusForbidden)
	if p, _ := h.pollApp(other, "page secret"); p.Status != "pending" {
		t.Fatalf("allowed by an added device: %+v", p)
	}
	// The one issued may.
	h.cookie = issued
	wantStatus(t, h.do(req{method: "POST", path: "/_ir/api/app/answer", body: appIDRequest{ID: other, Allow: true, Pick: h.number(other)}}), http.StatusOK)

	// One client holds a few at once at most: asking past that drops its oldest, never refused
	// (a login page shown again and again; kumo, 2026-12-02), and never counted a failure.
	h.cookie = ""
	var first string
	for i := 0; i < 4*maxAppPerKey; i++ {
		w := h.do(req{method: "POST", path: "/_ir/api/app/start", body: appStartRequest{Device: true, Verifier: base64.RawURLEncoding.EncodeToString(v[:])}})
		wantStatus(t, w, http.StatusOK)
		if i == 0 {
			first = decode[map[string]any](t, w)["id"].(string)
		}
		h.clock.Advance(time.Second)
	}
	if _, code := h.pollApp(first, "page secret"); code != http.StatusNotFound {
		t.Fatalf("the oldest kept: %d", code)
	}
	h.w.apps.mu.Lock()
	n := 0
	for _, x := range h.w.apps.m {
		if !x.answered && !x.app {
			n++
		}
	}
	h.w.apps.mu.Unlock()
	if n > maxAppPerKey {
		t.Fatalf("%d pending", n)
	}
	h.noSecretsLogged()
}

func TestAppLoginDeniedAndExpired(t *testing.T) {
	h := newHarness(t, testOrigin)
	a := &authenticator{t: t, origin: testOrigin}
	wantStatus(t, h.join(a, h.setupToken(), ptr("Kumo")), http.StatusOK)

	s := h.startApp("other", "s1")
	wantStatus(t, h.do(req{method: "POST", path: "/_ir/api/app/answer", body: appIDRequest{ID: s.ID, Allow: false}}), http.StatusOK)
	if p, _ := h.pollApp(s.ID, "s1"); p.Status != "denied" || p.Ticket != "" {
		t.Fatalf("denied: %+v", p)
	}
	if _, code := h.pollApp(s.ID, "s1"); code != http.StatusNotFound {
		t.Fatalf("after denied: %d", code)
	}

	s = h.startApp("late", "s2")
	h.clock.Advance(AppLoginTTL)
	wantStatus(t, h.renew(h.dev), http.StatusOK) // the browser's next cookie
	if _, code := h.pollApp(s.ID, "s2"); code != http.StatusNotFound {
		t.Fatalf("expired: %d", code)
	}
	wantStatus(t, h.do(req{method: "POST", path: "/_ir/api/app/answer", body: appIDRequest{ID: s.ID, Allow: true, Pick: h.number(s.ID)}}), http.StatusNotFound)

	// A ticket not used in time is gone.
	s = h.startApp("slow", "s3")
	wantStatus(t, h.do(req{method: "POST", path: "/_ir/api/app/answer", body: appIDRequest{ID: s.ID, Allow: true, Pick: h.number(s.ID)}}), http.StatusOK)
	p, _ := h.pollApp(s.ID, "s3")
	h.clock.Advance(AppTicketTTL)
	h.cookie = ""
	wantStatus(t, h.do(req{method: "POST", path: "/_ir/api/app/finish", body: appFinishRequest{Ticket: p.Ticket}}), http.StatusForbidden)
	if h.cookie != "" {
		t.Fatal("a late ticket logged in")
	}

	// Bad starts.
	for _, body := range []appStartRequest{{Name: "x", Verifier: "short"}, {Name: "", Verifier: base64.RawURLEncoding.EncodeToString(make([]byte, 32))}, {Name: "a\nb", Verifier: base64.RawURLEncoding.EncodeToString(make([]byte, 32))}} {
		wantStatus(t, h.do(req{method: "POST", path: "/_ir/api/app/start", noCookie: true, body: body}), http.StatusBadRequest)
	}
}

// 命令行: ir at a terminal asks as the desktop app does (cli); allowed, its device's login is
// bound to its key, is let to what the chat uses alone, and allows no device.
func TestCLILogin(t *testing.T) {
	h := newHarness(t, testOrigin)
	h.w.cfg.Chat = func(r *http.Request) bool { return r.URL.Path == "/v1/internal/whoami" }
	wantStatus(t, h.join(nil, h.setupToken(), ptr("Kumo")), http.StatusOK)
	me, _ := h.whoami()
	browser := h.cookie

	ask := func(secret string) appPollReply {
		t.Helper()
		v := sha256.Sum256([]byte(secret))
		w := h.do(req{method: "POST", path: "/_ir/api/app/start", noCookie: true, header: map[string]string{"Origin": "", "Sec-Fetch-Site": ""},
			body: appStartRequest{Name: "box", CLI: true, Verifier: base64.RawURLEncoding.EncodeToString(v[:])}})
		wantStatus(t, w, http.StatusOK)
		s := decode[appStartReply](t, w)
		h.secrets = append(h.secrets, s.ID)
		h.cookie = browser
		if info := decode[map[string]any](t, h.do(req{method: "POST", path: "/_ir/api/app/info", body: appIDRequest{ID: s.ID}})); info["cli"] != true || info["app"] != false || info["name"] != "box" {
			t.Fatalf("info: %v", info)
		}
		wantStatus(t, h.do(req{method: "POST", path: "/_ir/api/app/answer", body: appIDRequest{ID: s.ID, Allow: true, Pick: h.number(s.ID)}}), http.StatusOK)
		p, _ := h.pollApp(s.ID, secret)
		if p.Status != "allowed" || p.Ticket == "" {
			t.Fatalf("poll: %+v", p)
		}
		h.secrets = append(h.secrets, p.Ticket)
		h.cookie = ""
		return p
	}
	// No key, no login: a terminal's is its key's.
	p := ask("one")
	wantStatus(t, h.do(req{method: "POST", path: "/_ir/api/app/finish", body: appFinishRequest{Ticket: p.Ticket}}), http.StatusBadRequest)
	if h.cookie != "" {
		t.Fatal("a terminal's login with no key")
	}
	p = ask("two")
	cli := newDevice(t)
	w := h.do(req{method: "POST", path: "/_ir/api/app/finish", body: appFinishRequest{Ticket: p.Ticket, Key: cli.pub}})
	wantStatus(t, w, http.StatusOK)
	cli.id = decode[map[string]any](t, w)["device"].(string)
	if d := h.w.Devices(me.Login, ""); len(d) != 2 || !slices.ContainsFunc(d, func(x DeviceInfo) bool {
		return x.ID == cli.id && x.Via == ViaCLI && !x.App && x.Platform == "box · ir"
	}) {
		t.Fatalf("devices: %+v", d)
	}
	// What the chat uses, as the login; nothing else.
	if got, code := h.whoami(); code != http.StatusOK || got.Login != me.Login {
		t.Fatalf("the chat's route: %+v (%d)", got, code)
	}
	wantStatus(t, h.do(req{path: "/v1/internal/needs"}), http.StatusForbidden)
	wantStatus(t, h.do(req{method: "POST", path: "/v1/internal/invites", body: map[string]any{}}), http.StatusForbidden)
	// It allows no device.
	v := sha256.Sum256([]byte("three"))
	s := decode[appStartReply](t, h.do(req{method: "POST", path: "/_ir/api/app/start", noCookie: true, header: map[string]string{"Origin": "", "Sec-Fetch-Site": ""},
		body: appStartRequest{Name: "other", CLI: true, Verifier: base64.RawURLEncoding.EncodeToString(v[:])}}))
	wantStatus(t, h.do(req{method: "POST", path: "/_ir/api/app/answer", body: appIDRequest{ID: s.ID, Allow: true, Pick: h.number(s.ID)}}), http.StatusForbidden)
	// Its key gets it the next cookie.
	h.clock.Advance(time.Hour)
	if _, code := h.whoami(); code != http.StatusUnauthorized {
		t.Fatalf("its cookie after an hour: %d", code)
	}
	wantStatus(t, h.renew(cli), http.StatusOK)
	if _, code := h.whoami(); code != http.StatusOK {
		t.Fatalf("after its key's proof: %d", code)
	}
	h.noSecretsLogged()
}

// Number matching: the logged-in device is offered three different numbers, the new device's
// among them; the right one picked allows, a wrong one (or none) turns the request down.
func TestAppLoginNumber(t *testing.T) {
	for range 2000 {
		n, c := newNumbers()
		if !slices.Contains(c[:], n) || c[0] == c[1] || c[1] == c[2] || c[0] == c[2] {
			t.Fatalf("numbers: %d %v", n, c)
		}
		for _, x := range c {
			if x < 10 || x > 99 {
				t.Fatalf("out of range: %v", c)
			}
		}
	}

	h := newHarness(t, testOrigin)
	a := &authenticator{t: t, origin: testOrigin}
	wantStatus(t, h.join(a, h.setupToken(), ptr("Kumo")), http.StatusOK)
	browser := h.cookie
	info := func(id string) []int {
		return decode[struct{ Choices []int }](t, h.do(req{method: "POST", path: "/_ir/api/app/info", body: appIDRequest{ID: id}})).Choices
	}

	// The app's from another network than the browser's: matched as any other.
	const elsewhere = "203.0.113.9:5000"
	// The right one: allowed.
	s := h.startAppAt(elsewhere, "right", "s1")
	h.secrets = append(h.secrets, s.ID)
	if s.Number < 10 || s.Number > 99 || !slices.Contains(info(s.ID), s.Number) {
		t.Fatalf("start %+v, offered %v", s, info(s.ID))
	}
	h.cookie = browser
	wantStatus(t, h.do(req{method: "POST", path: "/_ir/api/app/answer", body: appIDRequest{ID: s.ID, Allow: true, Pick: s.Number}}), http.StatusOK)
	if p, _ := h.pollApp(s.ID, "s1"); p.Status != "allowed" || p.Ticket == "" {
		t.Fatalf("right pick: %+v", p)
	}

	// A wrong one of those offered: turned down, and gone; no second try.
	s = h.startAppAt(elsewhere, "wrong", "s2")
	h.secrets = append(h.secrets, s.ID)
	wrong := 0
	for _, x := range info(s.ID) {
		if x != s.Number {
			wrong = x
		}
	}
	w := h.do(req{method: "POST", path: "/_ir/api/app/answer", body: appIDRequest{ID: s.ID, Allow: true, Pick: wrong}})
	wantStatus(t, w, http.StatusForbidden)
	if e := decode[apiError](t, w); e.Code != "wrong_number" {
		t.Fatalf("wrong pick: %+v", e)
	}
	wantStatus(t, h.do(req{method: "POST", path: "/_ir/api/app/answer", body: appIDRequest{ID: s.ID, Allow: true, Pick: s.Number}}), http.StatusConflict)
	if p, _ := h.pollApp(s.ID, "s2"); p.Status != "denied" || p.Ticket != "" {
		t.Fatalf("after a wrong pick: %+v", p)
	}
	if _, code := h.pollApp(s.ID, "s2"); code != http.StatusNotFound {
		t.Fatalf("a wrong pick's request kept: %d", code)
	}

	// Allowed with no number picked (a page from before): turned down too.
	s = h.startAppAt(elsewhere, "none", "s3")
	h.secrets = append(h.secrets, s.ID)
	wantStatus(t, h.do(req{method: "POST", path: "/_ir/api/app/answer", body: appIDRequest{ID: s.ID, Allow: true}}), http.StatusForbidden)
	if p, _ := h.pollApp(s.ID, "s3"); p.Status != "denied" {
		t.Fatalf("no pick: %+v", p)
	}
}

// The desktop app's login is one key from a browser on its network (kumo, 2026-12-08: the app is
// at hand); from elsewhere its number is to be picked, and the app is told to show it (seen). The
// others (ir at a terminal, a browser's) are matched from anywhere.
func TestAppLoginOneKey(t *testing.T) {
	h := newHarness(t, testOrigin)
	a := &authenticator{t: t, origin: testOrigin}
	wantStatus(t, h.join(a, h.setupToken(), ptr("Kumo")), http.StatusOK)
	info := func(id, remote string) map[string]any {
		return decode[map[string]any](t, h.do(req{method: "POST", path: "/_ir/api/app/info", body: appIDRequest{ID: id}, remote: remote}))
	}
	answer := func(id string, pick int, remote string) int {
		return h.do(req{method: "POST", path: "/_ir/api/app/answer", body: appIDRequest{ID: id, Allow: true, Pick: pick}, remote: remote}).Code
	}

	// From the app's network: no numbers, 允许 alone; the app shows none.
	s := h.startApp("kumo-mac", "s1")
	h.secrets = append(h.secrets, s.ID)
	if !s.OneKey || s.Number == 0 {
		t.Fatalf("start: %+v", s)
	}
	if i := info(s.ID, ""); i["choices"] != nil || i["app"] != true {
		t.Fatalf("info: %v", i)
	}
	if p, _ := h.pollApp(s.ID, "s1"); p.Status != "pending" || p.Seen {
		t.Fatalf("poll: %+v", p)
	}
	if code := answer(s.ID, 0, ""); code != http.StatusOK {
		t.Fatalf("one key: %d", code)
	}
	p, _ := h.pollApp(s.ID, "s1")
	if p.Status != "allowed" || p.Ticket == "" {
		t.Fatalf("after one key: %+v", p)
	}
	h.secrets = append(h.secrets, p.Ticket)

	// From another network than the app's: three numbers, the app told (seen); no pick, or a
	// wrong one, turns it down.
	for _, pick := range []string{"none", "wrong", "right"} {
		s := h.startAppAt("203.0.113.9:5000", "kumo-mac", "s-"+pick)
		h.secrets = append(h.secrets, s.ID)
		c := info(s.ID, "")["choices"]
		if c == nil || !slices.Contains(c.([]any), any(float64(s.Number))) {
			t.Fatalf("%s: choices %v", pick, c)
		}
		if p, _ := h.pollApp(s.ID, "s-"+pick); p.Status != "pending" || !p.Seen {
			t.Fatalf("%s: poll %+v: the app not told to show its number", pick, p)
		}
		n, want := 0, http.StatusForbidden
		switch pick {
		case "wrong":
			n = s.Number%89 + 10 // another two-digit number
			if n == s.Number {
				n++
			}
		case "right":
			n, want = s.Number, http.StatusOK
		}
		if code := answer(s.ID, n, ""); code != want {
			t.Fatalf("%s: answer %d, want %d", pick, code, want)
		}
	}

	// ir at a terminal, from the browser's own network: still its number.
	v := sha256.Sum256([]byte("s-cli"))
	w := h.do(req{method: "POST", path: "/_ir/api/app/start", noCookie: true, header: map[string]string{"Origin": "", "Sec-Fetch-Site": ""},
		body: appStartRequest{Name: "kumo-mac", CLI: true, Verifier: base64.RawURLEncoding.EncodeToString(v[:])}})
	cli := decode[map[string]any](t, w)
	id := cli["id"].(string)
	h.secrets = append(h.secrets, id)
	if cli["oneKey"] != false || info(id, "")["choices"] == nil {
		t.Fatalf("cli: start %v", cli)
	}
	if code := answer(id, 0, ""); code != http.StatusForbidden {
		t.Fatalf("cli allowed with no number: %d", code)
	}
}

func TestAppStartRequestOrigin(t *testing.T) {
	dir := t.TempDir()
	coreStore, err := gate.OpenJSONStore(filepath.Join(dir, "gate.json"))
	if err != nil {
		t.Fatal(err)
	}
	store, err := OpenJSONStore(filepath.Join(dir, "web.json"))
	if err != nil {
		t.Fatal(err)
	}
	g, err := gate.New(gate.Config{Self: testSelf, Store: coreStore})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { g.Close() })
	tok, err := AppToken(g, dir)
	if err != nil {
		t.Fatal(err)
	}
	w, err := New(Config{Public: true, Core: g, Token: tok, Store: store, StateDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { w.Close() })
	handler := w.Handler(http.NotFoundHandler(), http.NotFoundHandler())

	sum := sha256.Sum256([]byte("secret"))
	body, _ := json.Marshal(appStartRequest{Name: "pc", Verifier: base64.RawURLEncoding.EncodeToString(sum[:])})
	cases := []struct {
		name   string
		host   string
		header map[string]string
		want   string
	}{
		{"plain http host", "192.168.1.5:7810", nil, "http://192.168.1.5:7810/_ir/app?id="},
		{"http default port stripped", "192.168.1.5:80", nil, "http://192.168.1.5/_ir/app?id="},
		{"https host header", "iridium.taildf15d9.ts.net", map[string]string{"X-Forwarded-Proto": "https"}, "https://iridium.taildf15d9.ts.net/_ir/app?id="},
		{"forwarded host and default https port", "127.0.0.1:7810", map[string]string{"X-Forwarded-Proto": "https", "X-Forwarded-Host": "iridium.taildf15d9.ts.net:443, proxy"}, "https://iridium.taildf15d9.ts.net/_ir/app?id="},
		{"invalid forwarded host", "127.0.0.1:7810", map[string]string{"X-Forwarded-Host": "evil.example/path"}, "/_ir/app?id="},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "/_ir/api/app/start", bytes.NewReader(body))
			r.Host = tc.host
			r.RemoteAddr = "203.0.113.9:50000"
			r.Header.Set("Content-Type", "application/json")
			for k, v := range tc.header {
				r.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, r)
			wantStatus(t, rec, http.StatusOK)
			got := decode[appStartReply](t, rec)
			if !strings.HasPrefix(got.URL, tc.want) || got.ID == "" {
				t.Fatalf("url %q, want prefix %q", got.URL, tc.want)
			}
		})
	}

	// A configured public.origin wins over Host and X-Forwarded-Host.
	h := newHarness(t, testOrigin)
	r := httptest.NewRequest(http.MethodPost, "/_ir/api/app/start", bytes.NewReader(body))
	r.Host = "127.0.0.1:7810"
	r.RemoteAddr = "203.0.113.9:50000"
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Forwarded-Host", "other.example")
	rec := httptest.NewRecorder()
	h.h.ServeHTTP(rec, r)
	wantStatus(t, rec, http.StatusOK)
	if got := decode[appStartReply](t, rec); !strings.HasPrefix(got.URL, testOrigin+"/_ir/app?id=") {
		t.Fatalf("configured origin url %q, want prefix %q", got.URL, testOrigin+"/_ir/app?id=")
	}

	// When a passkey is bound to testOrigin (ir.example.com), /_ir/api/session reports
	// passkey=true on ir.example.com (directly or via X-Forwarded-Host) and passkey=false
	// when visited over a Tailscale IP or .ts.net hostname where that RP ID cannot work.
	wantStatus(t, h.join(&authenticator{t: t, origin: testOrigin}, h.setupToken(), ptr("mac")), http.StatusOK)
	h.bindPasskey(&authenticator{t: t, origin: testOrigin})
	checkPasskey := func(host, xfh string, want bool) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/_ir/api/session", nil)
		req.Host = host
		req.RemoteAddr = "100.64.1.9:50000"
		if xfh != "" {
			req.Header.Set("X-Forwarded-Host", xfh)
		}
		rw := httptest.NewRecorder()
		h.h.ServeHTTP(rw, req)
		wantStatus(t, rw, http.StatusOK)
		if got := decode[sessionReply](t, rw); got.Passkey != want {
			t.Fatalf("host=%q xfh=%q: Passkey=%v, want %v", host, xfh, got.Passkey, want)
		}
	}
	checkPasskey("ir.example.com", "", true)
	checkPasskey("127.0.0.1:7810", "ir.example.com", true)
	checkPasskey("100.64.1.2:7810", "", false)
	checkPasskey("iridium.taildf15d9.ts.net", "", false)
}
