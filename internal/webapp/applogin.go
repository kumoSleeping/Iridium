package webapp

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/kumoSleeping/iridium/internal/gate"
)

// 添加设备 (docs/web.md "添加设备"): a device not logged in is let in by a logged-in device of a
// login, which sees what asks (its browser, rough place, a short code) and allows it. The desktop
// app logs in so too (docs/app.md "登录"): its web view has no passkey, and the system's browser,
// where the person is logged in, allows it. No QR code (kumo, 2026-12-02): a browser's request is
// found by its code, typed on the logged-in device (POST /_ir/api/app/code {code} → {id}).
// Allowing is number matching (kumo, 2026-12-08), as an authenticator's prompt: the new device
// shows a two-digit number (a browser's once its code has been typed), the logged-in device three
// (it and two others, shuffled); the one picked must be it, else the request is turned down. The
// desktop app's request is allowed by one key (kumo, 2026-12-08: the app is at hand) when the
// browser allowing it is on the app's network (its client key, gate.ClientKey): the app opened
// it there. From another network it is matched as any other (oneKey), and the app shows its
// number once the page offers them (poll seen): one asking as an app from elsewhere gets no
// one-key yes.
//
//  1. The new device asks: POST /_ir/api/app/start {name, verifier} (the desktop app, its
//     computer's name) or {device: true, verifier} (a browser's login page) → {id, code, number, url};
//     verifier is the SHA-256 (base64url) of a secret only the asking page or app holds.
//  2. url (/_ir/app?id=…) is opened on a logged-in device (its code typed at /_ir/app, or the app
//     opening the system's browser); there the person sees what asks and three numbers (info
//     {choices}; none for the app's on its network: one key), and picks the one the new device
//     shows (answer {id, allow: true, pick}) or turns it down ({id, allow: false}): POST
//     /_ir/api/app/info, /_ir/api/app/answer, with the cookie. A wrong pick turns it down (403
//     wrong_number). A device that came in so itself does not allow another (ViaDevice).
//  3. The new device polls POST /_ir/api/app/poll {id, secret}: once allowed it gets a ticket, once;
//     pending, seen says its code has been typed, or (the app's) numbers offered: its page or the
//     app shows its number then.
//  4. It posts POST /_ir/api/app/finish {ticket, key} (the desktop app's web view from the page at
//     GET /_ir/app/finish?ticket=…): a device's login of the login that allowed it, its key bound,
//     its cookie set.
//
// Who knows the id alone (it is in the address bar) gets nothing: the ticket needs the secret,
// and the finish needs the ticket. One allowed request admits one device. A request is pending
// AppLoginTTL at most, a ticket AppTicketTTL; both are in memory only.
const (
	AppLoginTTL  = 10 * time.Minute
	AppTicketTTL = 2 * time.Minute
	maxAppLogins = 200
	maxAppPerKey = 5 // pending at once from one client
)

type appLogin struct {
	name     string // the computer's, as the desktop app says; "" a browser's
	app      bool   // the desktop app's
	cli      bool   // ir at a terminal's (ir login)
	platform string // the asking browser ("Mac · Chrome"), as it said
	place    string // its country (placeOf)
	device   string // what its browser said it is (deviceOfBrowser)
	client   string // its client key (gate.ClientKey)
	verifier []byte // SHA-256 of the asker's secret
	code     string // shown on the new device, typed on the logged-in one (a browser's)
	number   int    // shown on the new device, picked on the logged-in one
	choices  [3]int // number and two others, shuffled: what the logged-in device offers
	seen     bool   // its code typed on a logged-in device; the app's: numbers offered for it
	expires  time.Time

	answered bool
	allowed  bool
	login    string // the login that allowed it
	ticket   string // HashSecret of the ticket, once handed out
}

type appLogins struct {
	mu sync.Mutex
	m  map[string]*appLogin // by id
}

func (a *appLogins) pruneLocked(now time.Time) {
	for id, l := range a.m {
		if !now.Before(l.expires) {
			delete(a.m, id)
		}
	}
}

// codeAlphabet: no 0/O, 1/I/L.
const codeAlphabet = "23456789ABCDEFGHJKMNPQRSTUVWXYZ"

func newCode() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	out := make([]byte, 0, 7)
	for i, c := range b {
		if i == 3 {
			out = append(out, '-')
		}
		out = append(out, codeAlphabet[int(c)%len(codeAlphabet)])
	}
	return string(out)
}

// randN is a random number in [0, n).
func randN(n int) int {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return int(binary.BigEndian.Uint64(b[:]) % uint64(n))
}

// newNumbers is a request's number (10–99) and the three offered for it: it and two others, all
// different, in a random order.
func newNumbers() (int, [3]int) {
	var c [3]int
	for i := 0; i < len(c); {
		if c[i] = 10 + randN(90); !slices.Contains(c[:i], c[i]) {
			i++
		}
	}
	number := c[0]
	for i := len(c) - 1; i > 0; i-- {
		j := randN(i + 1)
		c[i], c[j] = c[j], c[i]
	}
	return number, c
}

type appStartRequest struct {
	Name     string `json:"name"`
	Device   bool   `json:"device"` // a browser's login page, not the desktop app
	Verifier string `json:"verifier"`
	// CLI: ir at a terminal (ir login), not the desktop app: name is its computer's.
	CLI bool `json:"cli,omitempty"`
}

// apiAppStart: the app's first step; open to anyone (as pairing is), bounded in number.
func (w *Web) apiAppStart(rw http.ResponseWriter, r *http.Request, key string) {
	if w.tries.blocked(key, w.now()) {
		writeJSON(rw, http.StatusTooManyRequests, apiError{"too_many"})
		return
	}
	var req appStartRequest
	if !decodeJSON(rw, r, &req) {
		return
	}
	v, err := base64.RawURLEncoding.DecodeString(req.Verifier)
	name := strings.TrimSpace(req.Name)
	if req.Device {
		name = ""
	}
	control := func(r rune) bool { return r < 0x20 || r == 0x7f }
	if err != nil || len(v) != sha256.Size || (name == "") != req.Device || req.CLI && req.Device || utf8.RuneCountInString(name) > 40 || strings.ContainsFunc(name, control) {
		writeJSON(rw, http.StatusBadRequest, apiError{"bad_request"})
		return
	}
	now := w.now()
	w.apps.mu.Lock()
	w.apps.pruneLocked(now)
	// A client at its bound has its oldest asked request dropped for this one, not refused: a login
	// page shown again and again (a reload, its key pressed back and forth) asks each time, and
	// was told 尝试太多次 (kumo, 2026-12-02). Only one of them is ever shown.
	mine, oldest := 0, ""
	for id, x := range w.apps.m {
		if x.client == key && !x.answered {
			mine++
			if oldest == "" || x.expires.Before(w.apps.m[oldest].expires) {
				oldest = id
			}
		}
	}
	if mine >= maxAppPerKey {
		delete(w.apps.m, oldest)
	}
	if len(w.apps.m) >= maxAppLogins {
		w.apps.mu.Unlock()
		w.failed(rw, key, "device login", http.StatusTooManyRequests, "too_many", errors.New("too many pending"))
		return
	}
	id := gate.NewSecret()
	// A code typed names one request: none pending has it already.
	code := newCode()
	for taken := true; taken; {
		taken = false
		for _, x := range w.apps.m {
			if x.code == code {
				taken, code = true, newCode()
				break
			}
		}
	}
	number, choices := newNumbers()
	l := &appLogin{name: name, app: !req.Device && !req.CLI, cli: req.CLI, platform: platformOf(r.UserAgent()), place: w.placeOf(r), device: deviceOfBrowser(r),
		client: key, verifier: v, code: code, number: number, choices: choices, expires: now.Add(AppLoginTTL)}
	if l.app {
		l.platform, l.device = name, DeviceComputer
	}
	if l.cli {
		l.platform, l.device = name+" · ir", DeviceComputer
	}
	w.apps.m[id] = l
	w.apps.mu.Unlock()
	w.log.Info("webapp: device login asked", "name", name, "platform", l.platform, "client", key)
	url := w.requestOrigin(r) + "/_ir/app?id=" + id
	// join: an issued link the app's own window opens logs it in by this request too (join/enter
	// {app}), no browser (docs/app.md "登录"); an app that does not see it goes by the browser.
	// oneKey: the app shows no number till poll says seen (its browser allows it by one key).
	writeJSON(rw, http.StatusOK, map[string]any{"id": id, "code": l.code, "number": l.number, "url": url, "expires": l.expires, "join": l.app, "oneKey": l.app})
}

// matched: l is allowed by picking its number, as one from client (gate.ClientKey) answers it: all
// but the desktop app's, which is allowed by one key from its own network (the browser it opened).
func (l *appLogin) matched(client string) bool {
	return !l.app || client != l.client
}

// takeAppJoin is the desktop app's request j names, taken (it admits one device), if j's secret is
// the one it was asked with and nobody has answered it; nil otherwise.
func (w *Web) takeAppJoin(j appJoin, now time.Time) *appLogin {
	sum := sha256.Sum256([]byte(j.Secret))
	w.apps.mu.Lock()
	defer w.apps.mu.Unlock()
	w.apps.pruneLocked(now)
	l, ok := w.apps.m[j.ID]
	if !ok || !l.app || l.answered || subtle.ConstantTimeCompare(sum[:], l.verifier) != 1 {
		return nil
	}
	delete(w.apps.m, j.ID)
	return l
}

// mark makes s the desktop app's that asked by l (none: as it is), as app/finish does.
func (l *appLogin) mark(s *Session) {
	if l == nil {
		return
	}
	s.App, s.Platform, s.Device = true, l.platform, l.device
}

type appPollRequest struct {
	ID     string `json:"id"`
	Secret string `json:"secret"`
}

// apiAppPoll: the app waiting; only it has the secret.
func (w *Web) apiAppPoll(rw http.ResponseWriter, r *http.Request, key string) {
	var req appPollRequest
	if !decodeJSON(rw, r, &req) {
		return
	}
	sum := sha256.Sum256([]byte(req.Secret))
	now := w.now()
	w.apps.mu.Lock()
	defer w.apps.mu.Unlock()
	w.apps.pruneLocked(now)
	l, ok := w.apps.m[req.ID]
	if !ok || subtle.ConstantTimeCompare(sum[:], l.verifier) != 1 {
		writeJSON(rw, http.StatusNotFound, apiError{"expired"})
		return
	}
	switch {
	case !l.answered:
		writeJSON(rw, http.StatusOK, map[string]any{"status": "pending", "seen": l.seen})
	case !l.allowed:
		delete(w.apps.m, req.ID)
		writeJSON(rw, http.StatusOK, map[string]string{"status": "denied"})
	case l.ticket != "":
		writeJSON(rw, http.StatusNotFound, apiError{"expired"}) // handed out already
	default:
		t := gate.NewSecret()
		l.ticket = gate.HashSecret(t)
		l.expires = now.Add(AppTicketTTL)
		name := ""
		if info, ok := w.core.Endpoint(l.login); ok {
			name = info.Name
		}
		writeJSON(rw, http.StatusOK, map[string]string{"status": "allowed", "ticket": t, "name": name})
	}
}

type appFinishRequest struct {
	Ticket string `json:"ticket"`
	Key    string `json:"key,omitempty"` // the device's key (joinRequest.Key)
}

// apiAppFinish: the new device, with its ticket, logged in as the login that allowed it (via
// ViaDevice), its key bound.
func (w *Web) apiAppFinish(rw http.ResponseWriter, r *http.Request, key string) {
	var req appFinishRequest
	if !decodeJSON(rw, r, &req) {
		return
	}
	pub, err := parseDeviceKey(req.Key)
	if err != nil {
		writeJSON(rw, http.StatusBadRequest, apiError{"bad_key"})
		return
	}
	now := w.now()
	var found *appLogin
	if gate.WellFormedSecret(req.Ticket) {
		h := gate.HashSecret(req.Ticket)
		w.apps.mu.Lock()
		w.apps.pruneLocked(now)
		for id, l := range w.apps.m {
			if l.ticket != "" && subtle.ConstantTimeCompare([]byte(l.ticket), []byte(h)) == 1 {
				found = l
				delete(w.apps.m, id)
				break
			}
		}
		w.apps.mu.Unlock()
	}
	if found == nil {
		w.failed(rw, key, "device login", http.StatusForbidden, "expired", errors.New("no such ticket"))
		return
	}
	w.mu.Lock()
	info, live := w.core.Endpoint(found.login)
	if !live || info.Kind != gate.KindPanel {
		w.mu.Unlock()
		writeJSON(rw, http.StatusForbidden, apiError{"expired"})
		return
	}
	via := ViaDevice
	if found.cli {
		if len(pub) == 0 {
			w.mu.Unlock()
			writeJSON(rw, http.StatusBadRequest, apiError{"bad_key"}) // a terminal's login is its key's
			return
		}
		via = ViaCLI
	}
	token, s := w.newSessionLocked(found.login, via, nil, pub, r, now)
	s.App, s.Platform, s.Place, s.Device = found.app, found.platform, found.place, found.device
	err = w.commitLocked(Change{Sessions: []Session{s}})
	w.mu.Unlock()
	if err != nil {
		writeJSON(rw, http.StatusInternalServerError, apiError{"internal"})
		return
	}
	w.core.Seen(found.login)
	w.log.Info("webapp: device added", "endpoint", found.login, "name", info.Name, "device", s.ID, "app", found.app, "bound", len(pub) > 0, "client", key)
	if w.cfg.OnPasskey != nil {
		w.cfg.OnPasskey(found.login)
	}
	w.setCookie(rw, r, token, s, now)
	writeJSON(rw, http.StatusOK, map[string]any{"ok": true, "name": info.Name, "device": s.ID})
}

// approves: s may allow another device: not one that came in by another's allowing (添加设备),
// nor the desktop app's from before (it came so), nor a local login (this machine's alone).
func (s Session) approves() bool {
	return s.Via != ViaDevice && s.Via != ViaCLI && s.Via != ViaLocal && !(s.Via == "" && s.App)
}

type appIDRequest struct {
	ID    string `json:"id"`
	Allow bool   `json:"allow"`
	Pick  int    `json:"pick,omitempty"` // the number picked, to allow
}

// appAsked is the pending request a logged-in browser names, and the answer it sends; when it
// is not (not logged in, no such request) it has answered.
func (w *Web) appAsked(rw http.ResponseWriter, r *http.Request) (sess Session, l *appLogin, req appIDRequest, ok bool) {
	sess, ok = w.identify(r, w.now())
	if !ok {
		writeJSON(rw, http.StatusUnauthorized, apiError{"unauthenticated"})
		return
	}
	if !sess.approves() {
		ok = false
		writeJSON(rw, http.StatusForbidden, apiError{"added_device"})
		return
	}
	if ok = decodeJSON(rw, r, &req); !ok {
		return
	}
	w.apps.mu.Lock()
	w.apps.pruneLocked(w.now())
	l, ok = w.apps.m[req.ID]
	w.apps.mu.Unlock()
	if !ok {
		writeJSON(rw, http.StatusNotFound, apiError{"expired"})
	}
	return sess, l, req, ok
}

// codeKey is a short code as typed: its letters and digits alone, upper case ("3y4 tnp" is 3Y4-TNP).
func codeKey(s string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(s) {
		if (r >= '0' && r <= '9') || (r >= 'A' && r <= 'Z') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// apiAppCode: a logged-in device types the code a new device shows (添加设备 has no QR code; kumo,
// 2026-12-02: a computer's browser cannot scan one) and gets its request's id, for /_ir/app?id=….
// A code that names none is a failure, counted as a wrong passkey is (limiter.go): ~7·10⁸ codes,
// each 10 minutes, 20 tries a client.
func (w *Web) apiAppCode(rw http.ResponseWriter, r *http.Request, key string) {
	sess, ok := w.identify(r, w.now())
	if !ok {
		writeJSON(rw, http.StatusUnauthorized, apiError{"unauthenticated"})
		return
	}
	if !sess.approves() {
		writeJSON(rw, http.StatusForbidden, apiError{"added_device"})
		return
	}
	var req struct {
		Code string `json:"code"`
	}
	if !decodeJSON(rw, r, &req) {
		return
	}
	want := codeKey(req.Code)
	w.apps.mu.Lock()
	w.apps.pruneLocked(w.now())
	id := ""
	for k, l := range w.apps.m {
		if !l.app && !l.answered && want != "" && codeKey(l.code) == want {
			id, l.seen = k, true
			break
		}
	}
	w.apps.mu.Unlock()
	if id == "" {
		w.failed(rw, key, "device code", http.StatusNotFound, "no_such_code", nil)
		return
	}
	writeJSON(rw, http.StatusOK, map[string]string{"id": id})
}

// apiAppInfo: what the browser shows before the person answers: three numbers to pick from, or
// none (the app's, from its network: 允许 alone).
func (w *Web) apiAppInfo(rw http.ResponseWriter, r *http.Request, key string) {
	_, l, _, ok := w.appAsked(rw, r)
	if !ok {
		return
	}
	w.apps.mu.Lock()
	reply := map[string]any{"name": l.name, "app": l.app, "cli": l.cli, "platform": l.platform, "place": l.place, "answered": l.answered}
	if l.matched(key) {
		reply["choices"] = l.choices
		l.seen = l.seen || l.app // the app shows its number now
	}
	w.apps.mu.Unlock()
	writeJSON(rw, http.StatusOK, reply)
}

// apiAppAnswer: the person allows the app (as their login), picking the number it shows (not the
// app's from its network: matched), or turns it down; once. A wrong number picked turns it down
// too: the new device asks again.
func (w *Web) apiAppAnswer(rw http.ResponseWriter, r *http.Request, key string) {
	sess, l, req, ok := w.appAsked(rw, r)
	if !ok {
		return
	}
	w.apps.mu.Lock()
	if l.answered {
		w.apps.mu.Unlock()
		writeJSON(rw, http.StatusConflict, apiError{"answered"})
		return
	}
	wrong := req.Allow && l.matched(key) && req.Pick != l.number
	allow := req.Allow && !wrong
	l.answered, l.allowed, l.login = true, allow, sess.Login
	w.apps.mu.Unlock()
	w.log.Info("webapp: device login answered", "endpoint", sess.Login, "by", sess.ID, "allowed", allow, "wrong", wrong, "computer", l.name, "client", key)
	if wrong {
		writeJSON(rw, http.StatusForbidden, apiError{"wrong_number"})
		return
	}
	writeJSON(rw, http.StatusOK, map[string]bool{"ok": true})
}
