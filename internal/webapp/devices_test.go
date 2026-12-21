package webapp

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/kumoSleeping/iridium/internal/gate"
)

// device is a browser's key as its page keeps it (WebCrypto, not extractable): here the private
// half in the test alone.
type device struct {
	key *ecdsa.PrivateKey
	pub string // PKIX, base64url
	id  string // its login's ID, once logged in
}

func newDevice(t *testing.T) *device {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(&k.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	return &device{key: k, pub: base64.RawURLEncoding.EncodeToString(der)}
}

// sign is the signature WebCrypto gives (r‖s, 32 bytes each) of msg.
func (d *device) sign(t *testing.T, msg []byte) string {
	t.Helper()
	h := sha256.Sum256(msg)
	r, s, err := ecdsa.Sign(rand.Reader, d.key, h[:])
	if err != nil {
		t.Fatal(err)
	}
	out := make([]byte, 64)
	r.FillBytes(out[:32])
	s.FillBytes(out[32:])
	return base64.RawURLEncoding.EncodeToString(out)
}

// challenge asks a nonce for d.
func (h *harness) challenge(d *device) string {
	h.t.Helper()
	w := h.do(req{method: "POST", path: "/_ir/api/device/challenge", body: challengeRequest{Device: d.id}, noCookie: true})
	wantStatus(h.t, w, http.StatusOK)
	return decode[map[string]string](h.t, w)["nonce"]
}

// renew is the page getting its next cookie by d's key, no cookie sent.
func (h *harness) renew(d *device) *httptest.ResponseRecorder {
	h.t.Helper()
	n := h.challenge(d)
	return h.do(req{method: "POST", path: "/_ir/api/device/renew", noCookie: true,
		body: renewRequest{Device: d.id, Nonce: n, Signature: d.sign(h.t, proofMessage(testOrigin, d.id, n))}})
}

// sessionID is the device's login cookie names now.
func (h *harness) sessionID(cookie string) string {
	h.w.mu.Lock()
	defer h.w.mu.Unlock()
	return h.w.st.byHash[gate.HashSecret(cookie)]
}

// A device's key: its cookie is renewed by proof alone; a copied cookie dies with its time and
// cannot be renewed; signatures are one use and for this device and origin only; 锁定 ends it
// all at once; the key holds across a restart.
func TestDeviceKey(t *testing.T) {
	h := newHarness(t, testOrigin)
	wantStatus(t, h.join(nil, h.setupToken(), ptr("kumo")), http.StatusOK)
	d := h.dev
	me, _ := h.whoami()
	copied := h.cookie // taken out of the browser by an extension

	// The page renews ahead: a new cookie; the copied one still till its own end, then not.
	h.clock.Advance(CookieTTL / 2)
	wantStatus(t, h.renew(d), http.StatusOK)
	fresh := h.cookie
	if fresh == copied {
		t.Fatal("the same cookie again")
	}
	h.cookie = copied
	if _, code := h.whoami(); code != http.StatusOK {
		t.Fatalf("the cookie before, in its time: %d", code)
	}
	h.clock.Advance(CookieTTL/2 + time.Second)
	if _, code := h.whoami(); code != http.StatusUnauthorized {
		t.Fatalf("a copied cookie past its time: %d", code)
	}
	// Who has the cookie alone renews nothing: another key's signature, none, a replay.
	thief := newDevice(t)
	thief.id = d.id
	wantStatus(t, h.renew(thief), http.StatusForbidden)
	n := h.challenge(d)
	sig := d.sign(t, proofMessage(testOrigin, d.id, n))
	good := renewRequest{Device: d.id, Nonce: n, Signature: sig}
	wantStatus(t, h.do(req{method: "POST", path: "/_ir/api/device/renew", noCookie: true, body: good}), http.StatusOK)
	wantStatus(t, h.do(req{method: "POST", path: "/_ir/api/device/renew", noCookie: true, body: good}), http.StatusForbidden) // replayed
	n = h.challenge(d)
	wantStatus(t, h.do(req{method: "POST", path: "/_ir/api/device/renew", noCookie: true,
		body: renewRequest{Device: d.id, Nonce: n, Signature: d.sign(t, proofMessage("https://evil.test", d.id, n))}}), http.StatusForbidden)
	n = h.challenge(d)
	h.clock.Advance(challengeTTL)
	wantStatus(t, h.do(req{method: "POST", path: "/_ir/api/device/renew", noCookie: true,
		body: renewRequest{Device: d.id, Nonce: n, Signature: d.sign(t, proofMessage(testOrigin, d.id, n))}}), http.StatusForbidden) // stale

	// Across a restart: the cookie stands, and the key renews.
	wantStatus(t, h.renew(d), http.StatusOK)
	h.open(testOrigin)
	if got, code := h.whoami(); code != http.StatusOK || got.ID != me.ID {
		t.Fatalf("after a restart: %d", code)
	}
	h.clock.Advance(CookieTTL)
	wantStatus(t, h.renew(d), http.StatusOK)

	// 锁定: its open stream ends now, its cookie is refused, its key renews nothing.
	r := httptest.NewRequest("GET", "/v1/internal/events", nil)
	r.Host = "ir.example.com"
	r.AddCookie(&http.Cookie{Name: CookieName, Value: h.cookie})
	streaming, ended := make(chan struct{}), make(chan struct{})
	go h.chain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(streaming)
		<-r.Context().Done()
		close(ended)
	})).ServeHTTP(httptest.NewRecorder(), r)
	<-streaming
	if err := h.w.LockDevice(me.ID, d.id); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ended:
	case <-time.After(2 * time.Second):
		t.Fatal("a locked device's stream left open")
	}
	if _, code := h.whoami(); code != http.StatusUnauthorized {
		t.Fatalf("a locked device's cookie: %d", code)
	}
	wantStatus(t, h.renew(d), http.StatusForbidden)
	if err := h.w.LockDevice(me.ID, d.id); err != ErrNoDevice {
		t.Fatalf("locked twice: %v", err)
	}
	h.noSecretsLogged()
}

// 续签: RenewDevice resets a device's expiry to a full SessionTTL (180 days) from now, restores
// expired devices within KeepExpired so their existing key works again without signing in anew,
// updates CookieUntil for local logins, and refuses unbound browser sessions.
func TestRenewDevice(t *testing.T) {
	h := newHarness(t, testOrigin)
	wantStatus(t, h.join(nil, h.setupToken(), ptr("kumo")), http.StatusOK)
	d := h.dev
	me, _ := h.whoami()

	// Active device after 50 days: renewed directly to a full 180 days from now.
	h.clock.Advance(50 * 24 * time.Hour)
	until, err := h.w.RenewDevice(me.ID, d.id)
	if err != nil || !until.Equal(h.clock.Now().Add(SessionTTL)) {
		t.Fatalf("renew active: %v %v", until, err)
	}

	// Expired device (within KeepExpired): device proof gets 403 expired; admin renewal restores it.
	h.clock.Advance(SessionTTL + time.Minute)
	w := h.renew(d)
	if r := decode[renewReply](t, w); w.Code != http.StatusForbidden || r.Code != "expired" || r.Name != "kumo" {
		t.Fatalf("expired: %d %+v", w.Code, r)
	}
	if list := h.w.Devices(me.ID, ""); len(list) != 1 || !list[0].Expired {
		t.Fatalf("expired in list: %+v", list)
	}
	until, err = h.w.RenewDevice(me.ID, d.id)
	if err != nil || !until.Equal(h.clock.Now().Add(SessionTTL)) {
		t.Fatalf("renew expired: %v %v", until, err)
	}
	wantStatus(t, h.renew(d), http.StatusOK)
	if got, code := h.whoami(); code != http.StatusOK || got.ID != me.ID {
		t.Fatalf("back online after renew: %d", code)
	}
	if list := h.w.Devices(me.ID, ""); len(list) != 1 || list[0].Expired || !list[0].ExpiresAt.Equal(h.clock.Now().Add(SessionTTL)) {
		t.Fatalf("devices after renew: %+v", list)
	}

	// Unbound browser session: cannot be renewed.
	h.cookie = ""
	link, _ := h.w.IssueLink(me.ID)
	w = h.do(req{method: "POST", path: "/_ir/api/join/enter", body: joinRequest{Token: tokenOf(t, link.URL)}})
	wantStatus(t, w, http.StatusOK)
	unboundID, _ := decode[map[string]any](t, w)["device"].(string)
	if _, err := h.w.RenewDevice(me.ID, unboundID); err != ErrUnboundDevice {
		t.Fatalf("renew unbound: %v", err)
	}

	// Local login (ViaLocal): renewal extends both ExpiresAt and CookieUntil.
	localTok, localSess, err := h.w.LocalDevice(me.ID, "host · ir")
	if err != nil {
		t.Fatal(err)
	}
	h.clock.Advance(SessionTTL + time.Minute)
	if _, ok := h.w.LocalSession(localTok); ok {
		t.Fatal("expired local session still valid")
	}
	if _, err := h.w.RenewDevice(me.ID, localSess.ID); err != nil {
		t.Fatalf("renew local: %v", err)
	}
	if _, ok := h.w.LocalSession(localTok); !ok {
		t.Fatal("renewed local session not valid")
	}

	// Past KeepExpired: gone, ErrNoDevice.
	h.clock.Advance(SessionTTL + KeepExpired + time.Minute)
	if _, err := h.w.RenewDevice(me.ID, d.id); err != ErrNoDevice {
		t.Fatalf("renew past KeepExpired: %v", err)
	}
	h.noSecretsLogged()
}

// A device logged in before device keys keeps its long cookie till its page binds a key: then
// short cookies, 180 days from then, the long one good no more. Nobody is logged out by the change.
func TestLegacyBindsKey(t *testing.T) {
	h := newHarness(t, testOrigin)
	wantStatus(t, h.join(nil, h.setupToken(), ptr("kumo")), http.StatusOK)
	me, _ := h.whoami()
	old := gate.NewSecret()
	h.secrets = append(h.secrets, old)
	now := h.clock.Now()
	// Its ID as store migration 53 gave it.
	h.store.Apply(Change{Sessions: []Session{{ID: "h" + gate.HashSecret(old)[:9], Hash: gate.HashSecret(old), Login: me.ID, CreatedAt: now.Add(-100 * 24 * time.Hour),
		LastSeenAt: now, ExpiresAt: now.Add(80 * 24 * time.Hour)}}})
	h.open(testOrigin)
	h.cookie = old
	s := decode[sessionReply](t, h.do(req{path: "/_ir/api/session"}))
	if !s.Authenticated || s.Device == nil || !s.Device.Legacy || s.Device.Bound {
		t.Fatalf("a device from before: %+v %+v", s, s.Device)
	}
	h.clock.Advance(40 * 24 * time.Hour) // its own long life, not the new one
	if _, code := h.whoami(); code != http.StatusOK {
		t.Fatalf("a device from before, in its time: %d", code)
	}
	d := newDevice(t)
	w := h.do(req{method: "POST", path: "/_ir/api/device/bind", body: bindKeyRequest{Key: d.pub}})
	wantStatus(t, w, http.StatusOK)
	d.id = decode[renewReply](t, w).Device
	if h.cookie == old {
		t.Fatal("no new cookie")
	}
	wantStatus(t, h.do(req{method: "POST", path: "/_ir/api/device/bind", body: bindKeyRequest{Key: newDevice(t).pub}}), http.StatusConflict)
	bound := h.cookie
	h.cookie = old
	if _, code := h.whoami(); code != http.StatusUnauthorized {
		t.Fatalf("the long cookie after binding: %d", code)
	}
	h.cookie = bound
	h.clock.Advance(CookieTTL)
	wantStatus(t, h.renew(d), http.StatusOK)
	list := h.w.Devices(me.ID, h.sessionID(h.cookie))
	i := slices.IndexFunc(list, func(x DeviceInfo) bool { return x.Current })
	if i < 0 || !list[i].Bound || list[i].Legacy || !list[i].ExpiresAt.Equal(h.clock.Now().Add(SessionTTL-CookieTTL)) {
		t.Fatalf("devices: %+v", list)
	}
	// A device logged in without a key (未绑定) may not bind one later: its cookie is all it has.
	h.cookie = ""
	link, _ := h.w.IssueLink(me.ID)
	wantStatus(t, h.do(req{method: "POST", path: "/_ir/api/join/enter", body: joinRequest{Token: tokenOf(t, link.URL)}}), http.StatusOK)
	wantStatus(t, h.do(req{method: "POST", path: "/_ir/api/device/bind", body: bindKeyRequest{Key: newDevice(t).pub}}), http.StatusConflict)
}
