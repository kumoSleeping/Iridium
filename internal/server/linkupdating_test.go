package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/ident"
	"github.com/kumoSleeping/iridium/internal/store"
)

func postWeb(t *testing.T, l *live, path string, body any) (int, http.Header, string) {
	t.Helper()
	b, _ := json.Marshal(body)
	req, err := http.NewRequest(http.MethodPost, l.base+path, bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", l.base)
	if !strings.HasPrefix(path, "/v1/internal/") {
		req.Header.Set("Satori-Platform", "iridium")
		req.Header.Set("Satori-User-ID", l.s.meID())
	}
	resp, err := l.web.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, string(raw)
}

// A peer about to restart notifies all open peer connections (including inbound-only links with no
// public URL), closes them cleanly, and the receiver reports Updating=true and 503 node_updating
// until it reconnects; an ordinary disconnect without notice stays plain offline (409 offline).
func TestLinkUpdatingNoticeAndForwardErrors(t *testing.T) {
	t.Parallel()
	a, b := start(t), start(t)
	// Inbound-only link: A dials B with no public URL of its own; B cannot dial A.
	pairLink(t, a, b)

	for end := time.Now().Add(15 * time.Second); !b.s.nodeOnline(a.s.self) || !a.s.nodeOnline(b.s.self); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("links not up: B->A %v, A->B %v", b.s.nodeOnline(a.s.self), a.s.nodeOnline(b.s.self))
		}
	}

	// A prepares to restart for an update (just like cmd/iridium/main.go: PrepareLinkRestart then
	// stop): notifies B over the open yamux session, stops outbound redials, and closes it.
	a.s.PrepareLinkRestart()

	for end := time.Now().Add(5 * time.Second); !b.s.nodeUpdating(a.s.self); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("B did not mark A updating: online=%v updating=%v", b.s.nodeOnline(a.s.self), b.s.nodeUpdating(a.s.self))
		}
	}

	// Verify /v1/internal/apps reports Online=false, Updating=true on App, and the inbound
	// transport link view reports Connected=false, Updating=true.
	var apps api.Apps
	b.want(200, "web", "GET", "/v1/internal/apps", nil, &apps)
	var gotApp *api.App
	for i := range apps.Apps {
		if apps.Apps[i].ID == a.s.self {
			gotApp = &apps.Apps[i]
			break
		}
	}
	if gotApp == nil || gotApp.Online || !gotApp.Updating {
		t.Fatalf("App for A = %+v, want Online=false Updating=true", gotApp)
	}
	var gotLink *api.ServerLink
	for _, lv := range b.s.links.List() {
		if lv.App == a.s.self {
			v := lv
			gotLink = &v
			break
		}
	}
	if gotLink == nil || gotLink.Connected || !gotLink.Updating {
		t.Fatalf("ServerLink for A = %+v, want Connected=false Updating=true", gotLink)
	}

	// Verify publicApps also preserves Updating.
	pub := publicApps(apps, b.s.self)
	var gotPub *api.App
	for i := range pub.Apps {
		if pub.Apps[i].ID == a.s.self {
			gotPub = &pub.Apps[i]
			break
		}
	}
	if gotPub == nil || gotPub.Online || !gotPub.Updating {
		t.Fatalf("publicApps App for A = %+v, want Online=false Updating=true", gotPub)
	}

	// Verify nodeRowsFor carries the same updating state in the same frame as cached offline rows.
	var nrUpdating api.NodeRows
	if err := json.Unmarshal(b.s.nodeRowsFor(caller{Identity: b.s.gate().Host()}), &nrUpdating); err != nil {
		t.Fatalf("unmarshal nodeRowsFor(updating): %v", err)
	}
	if nrUpdating.Nodes[a.s.self] != api.NodeStateUpdating {
		t.Fatalf("nodeRowsFor(updating).Nodes[%s] = %q, want %q", a.s.self, nrUpdating.Nodes[a.s.self], api.NodeStateUpdating)
	}

	// Forwarded upload & Satori message.create must return 503 node_updating with Retry-After: 1.
	code, hdr, body := postWeb(t, b, "/v1/internal/sessions/"+url.PathEscape(a.s.self+"/ch1")+"/uploads", api.NewUpload{Name: "a.txt", Size: 5})
	if code != http.StatusServiceUnavailable || hdr.Get("Retry-After") != "1" || !strings.Contains(body, `"node_updating"`) {
		t.Fatalf("upload while updating: status=%d retry=%q body=%s", code, hdr.Get("Retry-After"), body)
	}
	code, hdr, body = postWeb(t, b, "/v1/message.create", map[string]any{"channel_id": a.s.self + "/ch1", "content": "hi"})
	if code != http.StatusServiceUnavailable || hdr.Get("Retry-After") != "1" || !strings.Contains(body, `"node_updating"`) {
		t.Fatalf("message.create while updating: status=%d retry=%q body=%s", code, hdr.Get("Retry-After"), body)
	}

	// Once A comes back up, B clears Updating immediately on reconnect.
	a.s.restarting.Store(false)
	a.s.links.Start()
	for end := time.Now().Add(15 * time.Second); !b.s.nodeOnline(a.s.self) || b.s.nodeUpdating(a.s.self); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("A did not reconnect cleanly: online=%v updating=%v", b.s.nodeOnline(a.s.self), b.s.nodeUpdating(a.s.self))
		}
	}
	var nrOnline api.NodeRows
	if err := json.Unmarshal(b.s.nodeRowsFor(caller{Identity: b.s.gate().Host()}), &nrOnline); err != nil {
		t.Fatalf("unmarshal nodeRowsFor(online): %v", err)
	}
	if nrOnline.Nodes[a.s.self] != api.NodeStateOnline {
		t.Fatalf("nodeRowsFor(online).Nodes[%s] = %q, want %q", a.s.self, nrOnline.Nodes[a.s.self], api.NodeStateOnline)
	}

	// Compare with an ordinary disconnect (no PrepareLinkRestart): C stops silently, D must see
	// Updating=false and 409 offline.
	c, d := start(t), start(t)
	pairLink(t, c, d)
	for end := time.Now().Add(15 * time.Second); !d.s.nodeOnline(c.s.self); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("D->C never came up")
		}
	}
	c.stop()
	for end := time.Now().Add(15 * time.Second); d.s.nodeOnline(c.s.self); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("D->C stayed online after stop")
		}
	}
	if d.s.nodeUpdating(c.s.self) {
		t.Fatal("ordinary disconnect marked C as updating")
	}
	var nrOffline api.NodeRows
	if err := json.Unmarshal(d.s.nodeRowsFor(caller{Identity: d.s.gate().Host()}), &nrOffline); err != nil {
		t.Fatalf("unmarshal nodeRowsFor(offline): %v", err)
	}
	if nrOffline.Nodes[c.s.self] != api.NodeStateOffline {
		t.Fatalf("nodeRowsFor(offline).Nodes[%s] = %q, want %q", c.s.self, nrOffline.Nodes[c.s.self], api.NodeStateOffline)
	}
	code, _, body = postWeb(t, d, "/v1/internal/sessions/"+url.PathEscape(c.s.self+"/ch1")+"/uploads", api.NewUpload{Name: "a.txt", Size: 5})
	if code != http.StatusConflict || !strings.Contains(body, `"node_offline"`) {
		t.Fatalf("upload while plain offline: status=%d body=%s", code, body)
	}
}

// linkRestartKey persists both delivery deadlines and unexpired updating windows across a local
// restart, and falls back to decoding the legacy map[string]time.Time format.
func TestLinkRestartKeyUpdatingAndLegacy(t *testing.T) {
	t.Parallel()
	l := start(t)
	l.s.links.MarkUpdating("peer-a")
	l.s.PrepareLinkRestart()

	raw := l.s.st.Kept(linkRestartKey)
	if raw == "" {
		t.Fatal("linkRestartKey not written")
	}
	var saved linkRestartState
	if err := json.Unmarshal([]byte(raw), &saved); err != nil {
		t.Fatalf("unmarshal linkRestartState: %v", err)
	}
	if saved.Updating["peer-a"].IsZero() {
		t.Fatalf("updating deadline missing: %+v", saved)
	}

	// Simulate fresh restart: restore via loadFar on a clean links manager state.
	l.s.links.Close()
	if l.s.links.PeerUpdating("peer-a") {
		t.Fatal("expected updating cleared after Close")
	}
	l.s.loadFar()
	if !l.s.links.PeerUpdating("peer-a") {
		t.Fatal("loadFar did not restore updating deadline from linkRestartKey")
	}

	// Legacy format fallback: bare map[string]time.Time decodes without error.
	legacy, _ := json.Marshal(map[string]time.Time{"peer-old": time.Now().Add(30 * time.Second)})
	if err := l.s.st.Keep(linkRestartKey, string(legacy)); err != nil {
		t.Fatal(err)
	}
	l.s.loadFar()
	if l.s.links.PeerUpdating("peer-old") {
		t.Fatal("legacy deadlines map must not mark updating")
	}
}

// A restart restores a peer's updating window while a login here is bound to one there: what the
// peer's change starts waits for the gate (it crashed the server, its identities unreadable yet).
func TestRestartWhilePeerUpdating(t *testing.T) {
	r := newRestartRig(t)
	l, stop := r.up()
	here := l.s.personID(l.s.meID())
	stop()
	if err := r.st.PutBind(store.Bind{Here: here, Peer: "peer-a", There: ident.PersonOf("peer-a", "u_there"), State: store.BindBound}); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(linkRestartState{Updating: map[string]time.Time{"peer-a": time.Now().Add(time.Minute)}})
	if err := r.st.Keep(linkRestartKey, string(raw)); err != nil {
		t.Fatal(err)
	}
	l, _ = r.up()
	if !l.s.links.PeerUpdating("peer-a") {
		t.Fatal("the peer's updating window was not restored")
	}
}

// While the old process is still alive after PrepareLinkRestart (or POST internal/update/runtime?prepare=1),
// an immediate peer redial receives 503 starting instead of reattaching and clearing updating.
func TestLinkPeerRedialDuringRestartStaysUpdating(t *testing.T) {
	t.Parallel()
	a, b := start(t), start(t)
	pairBoth(t, a, b)

	for end := time.Now().Add(15 * time.Second); !b.s.nodeOnline(a.s.self) || !a.s.nodeOnline(b.s.self); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("links not up: B->A %v, A->B %v", b.s.nodeOnline(a.s.self), a.s.nodeOnline(b.s.self))
		}
	}

	// Trigger prepare via the local runtime socket endpoint (runtime fallback before stop/kill).
	if code := a.do("bare", "POST", "/v1/internal/update/runtime?prepare=1&pid="+strconv.Itoa(os.Getpid()), nil, nil); code != http.StatusNoContent {
		t.Fatalf("POST internal/update/runtime?prepare=1 = %d, want 204", code)
	}

	for end := time.Now().Add(5 * time.Second); !b.s.nodeUpdating(a.s.self); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("B did not enter updating: online=%v updating=%v", b.s.nodeOnline(a.s.self), b.s.nodeUpdating(a.s.self))
		}
	}

	// Outgoing ServerLink for A in /v1/internal/apps reports Connected=false, Updating=true.
	var apps api.Apps
	b.want(200, "web", "GET", "/v1/internal/apps", nil, &apps)
	var gotLink *api.ServerLink
	for i := range apps.Links {
		if apps.Links[i].App == a.s.self {
			gotLink = &apps.Links[i]
			break
		}
	}
	if gotLink == nil || gotLink.Connected || !gotLink.Updating {
		t.Fatalf("ServerLink for A = %+v, want Connected=false Updating=true", gotLink)
	}

	// Direct peer dial to A must receive 503 starting with Retry-After: 1.
	linkA, ok := b.s.links.ByApp(a.s.self)
	if !ok {
		t.Fatal("B has no link to A")
	}
	req, _ := http.NewRequest(http.MethodGet, a.base+"/v1/internal/link/peer", nil)
	req.Header.Set("Authorization", "Bearer "+linkA.Token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable || resp.Header.Get("Retry-After") != "1" {
		t.Fatalf("peer dial during restart: status=%d retry=%q, want 503 Retry-After: 1", resp.StatusCode, resp.Header.Get("Retry-After"))
	}

	// Give B's drivePeer time to attempt at least one 1s redial against the still-alive A.
	time.Sleep(1200 * time.Millisecond)
	if b.s.nodeOnline(a.s.self) || !b.s.nodeUpdating(a.s.self) {
		t.Fatalf("after redial during restart: online=%v updating=%v, want false/true", b.s.nodeOnline(a.s.self), b.s.nodeUpdating(a.s.self))
	}
}
