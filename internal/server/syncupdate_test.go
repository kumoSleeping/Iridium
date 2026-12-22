package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kumoSleeping/iridium/internal/sessions"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/config"
	"github.com/kumoSleeping/iridium/internal/update"
)

// 同步更新 (docs/link.md "同步更新"): turned at one Iridium, it is on or off at both; the other not
// reached, turning it on changes neither (节点离线), turning it off this one's half all the same.
// Each one's releases followed are the other's.
func TestSyncUpdate(t *testing.T) {
	t.Parallel()
	a, b := start(t), start(t)
	pairBoth(t, a, b)
	at := func(l *live, other *live) bool {
		return slices.Contains(l.s.settingsFor(caller{}).Sync, other.s.self)
	}
	set := func(code int, on bool) {
		t.Helper()
		a.want(code, "web", "PUT", "/v1/internal/apps/"+b.s.self+"/sync", api.SyncSet{On: on}, nil)
	}
	set(200, true)
	if !at(a, b) || !at(b, a) {
		t.Fatalf("on: at A %v, at B %v", at(a, b), at(b, a))
	}
	for end := time.Now().Add(10 * time.Second); len(a.s.Follow()) == 0 || len(b.s.Follow()) == 0; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("followed: A %v, B %v", a.s.Follow(), b.s.Follow())
		}
	}
	set(200, false)
	if at(a, b) || at(b, a) {
		t.Fatalf("off: at A %v, at B %v", at(a, b), at(b, a))
	}
	set(200, true)
	b.stop()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if id, ok := a.s.linkc.Of(b.s.self); ok && !a.s.linkc.Online(id) {
			break
		}
		if time.Now().After(end) {
			t.Fatal("B still online at A")
		}
	}
	set(200, false) // off: this one's half
	if at(a, b) {
		t.Fatal("off with B away: still on at A")
	}
	set(409, true) // on: neither
	if at(a, b) {
		t.Fatal("on with B away: on at A")
	}
}

// A target is trusted only from a linked Iridium itself, and only while sync is on here.
func TestSyncUpdateNotice(t *testing.T) {
	t.Parallel()
	a, b := start(t), start(t)
	pairBoth(t, a, b)
	link, ok := a.s.links.ByApp(b.s.self)
	if !ok {
		t.Fatal("missing link from A to B")
	}
	const target = "b.1234567"
	report := func(want int, v string, headers http.Header) {
		t.Helper()
		var reply api.Error
		if got := b.doWith(link.Token, "POST", syncUpdatePath, syncUpdateNotice{Version: v}, &reply, headers); got != want {
			t.Fatalf("notice: got %d, want %d (%+v)", got, want, reply)
		}
	}
	report(http.StatusConflict, target, nil)
	toggle := func(on bool) {
		t.Helper()
		b.want(200, "web", "PUT", "/v1/internal/apps/"+a.s.self+"/sync", api.SyncSet{On: on}, nil)
	}
	toggle(true)
	if slices.Contains(b.s.Follow(), target) {
		t.Fatal("accepted a target while sync was off")
	}
	report(http.StatusForbidden, target, http.Header{HeaderLogin: {"claude"}})
	report(http.StatusBadRequest, "v1.2.1-dev.3+g1234567", nil)
	report(http.StatusNoContent, target, nil)
	if !slices.Contains(b.s.Follow(), target) {
		t.Fatalf("target was not followed: %v", b.s.Follow())
	}
	toggle(false)
	toggle(true)
	if slices.Contains(b.s.Follow(), target) {
		t.Fatal("turning sync back on revived a discarded target")
	}
}

// The update button starts all synced downloads before the initiating node can restart.
func TestSyncUpdateParallel(t *testing.T) {
	t.Parallel()
	const current, next, schema = "v1.2.0", "v1.2.1", 7
	const releases = "/repos/test/iridium/releases"
	releaseDownloads := make(chan struct{})
	release := sync.OnceFunc(func() { close(releaseDownloads) })
	defer release()
	type node struct {
		live     *live
		look     chan struct{}
		download chan struct{}
	}
	newNode := func() node {
		t.Helper()
		look, download := make(chan struct{}, 1), make(chan struct{}, 1)
		source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			tag := func(v string, day int) map[string]any {
				return map[string]any{"tag_name": v, "published_at": fmt.Sprintf("2026-01-%02dT00:00:00Z", day),
					"body": fmt.Sprintf("%s\n<!-- iridium:schema %d -->", update.NotesEnd, schema),
					"assets": []any{map[string]any{"name": "iridium-" + runtime.GOOS + "-" + runtime.GOARCH,
						"browser_download_url": "http://" + r.Host + "/binary", "digest": "sha256:" + strings.Repeat("0", 64)}}}
			}
			switch r.URL.Path {
			case releases:
				_ = json.NewEncoder(w).Encode([]any{tag(next, 2), tag(current, 1)})
			case releases + "/latest", releases + "/tags/" + next:
				_ = json.NewEncoder(w).Encode(tag(next, 2))
			case releases + "/tags/" + current:
				_ = json.NewEncoder(w).Encode(tag(current, 1))
			case "/binary":
				select {
				case download <- struct{}{}:
				default:
				}
				select {
				case <-releaseDownloads:
				case <-r.Context().Done():
				}
				// The contract is that the downloads overlap, without replacing any binaries.
				http.Error(w, "end of test download", http.StatusServiceUnavailable)
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(source.Close)
		exe := filepath.Join(t.TempDir(), "iridium")
		l := startWith(t, func(s *Server, _ config.Config, _ string) {
			s.Updater = update.New(update.Options{
				Source: "github:test/iridium", GitHubAPI: source.URL, Current: current, Exe: exe, Schema: schema,
				Follow: func() []string {
					v := s.Follow()
					select {
					case look <- struct{}{}:
					default:
					}
					return v
				},
			})
		})
		return node{l, look, download}
	}
	a, b, c := newNode(), newNode(), newNode()
	pairBoth(t, a.live, b.live)
	pairBoth(t, c.live, a.live)
	for _, n := range []node{b, c} {
		a.live.want(200, "web", "PUT", "/v1/internal/apps/"+n.live.s.self+"/sync", api.SyncSet{On: true}, nil)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	wait := func(up <-chan struct{}, what string) {
		t.Helper()
		select {
		case <-up:
		case <-ctx.Done():
			t.Fatalf("timed out waiting for %s", what)
		}
	}
	for _, n := range []node{b, c} {
		done := make(chan struct{})
		go func() {
			defer close(done)
			n.live.s.Updater.Auto(ctx, func() time.Duration { return 0 })
		}()
		t.Cleanup(func() { <-done })
		wait(n.look, "peer's initial update check")
	}

	result := make(chan error, 1)
	go func() {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://ir/v1/internal/update", nil)
		if err == nil {
			var resp *http.Response
			resp, err = a.live.sock.Do(req)
			if err == nil {
				resp.Body.Close()
				if resp.StatusCode != http.StatusBadGateway {
					err = fmt.Errorf("manual update HTTP %d, want 502 after the download is released", resp.StatusCode)
				}
			}
		}
		result <- err
	}()
	wait(a.download, "initiator download")
	wait(b.download, "first peer download")
	wait(c.download, "second peer download")
	select {
	case err := <-result:
		t.Fatalf("manual update finished before its download was released: %v", err)
	default:
	}
	// Let the fake downloads return and wait for the manual update response.
	release()
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("manual update did not finish")
	}
}

// Turned at the Iridium a Link was dialed to (no link of its own to the other): it reaches the one
// that dialed by the sessions connection that one dialed, and it is on or off at both (2026-12-16:
// it was 节点离线 there).
func TestSyncUpdateDialedSide(t *testing.T) {
	t.Parallel()
	a, b := start(t), start(t)
	rm := pairLink(t, a, b)
	// One way (B allowed it offering nothing back): no link of B's own to A.
	if id, ok := b.s.linkc.Of(rm.App); ok {
		if err := b.s.links.Remove(id); err != nil {
			t.Fatal(err)
		}
	}
	for end := time.Now().Add(10 * time.Second); !rm.Online(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("A's sessions connection gone with B's link")
		}
	}
	at := func(l *live, other string) bool { return slices.Contains(l.s.settingsFor(caller{}).Sync, other) }
	b.want(200, "web", "PUT", "/v1/internal/apps/"+rm.App+"/sync", api.SyncSet{On: true}, nil)
	if !at(b, rm.App) || !at(a, b.s.self) {
		t.Fatalf("on: at B %v, at A %v (%v)", at(b, rm.App), at(a, b.s.self), a.s.settingsFor(caller{}).Sync)
	}
	b.want(200, "web", "PUT", "/v1/internal/apps/"+rm.App+"/sync", api.SyncSet{On: false}, nil)
	if at(b, rm.App) || at(a, b.s.self) {
		t.Fatalf("off: at B %v, at A %v", at(b, rm.App), at(a, b.s.self))
	}
}

// The dialing Iridium of a version without PeerSync: turning it on is told as that (409 older),
// not as 节点离线; off, this one's half all the same.
func TestSyncUpdateDialedOlder(t *testing.T) {
	t.Parallel()
	a, b := start(t), start(t)
	rm := pairLink(t, a, b)
	if id, ok := b.s.linkc.Of(rm.App); ok {
		if err := b.s.links.Remove(id); err != nil {
			t.Fatal(err)
		}
	}
	a.s.links.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	old := oldQuotaPeer{t: t, in: make(chan sessions.Msg, 1), ready: make(chan struct{})}
	old.in <- sessions.Msg{Hello: &sessions.Hello{Node: a.s.self, Wire: sessions.WireNow, Methods: []string{"PeerUsage"}}}
	done := make(chan error, 1)
	go func() { done <- rm.Attach(ctx, old) }()
	select {
	case <-old.ready:
	case err := <-done:
		t.Fatalf("old connection: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	var e api.Error
	if code := b.do("web", "PUT", "/v1/internal/apps/"+rm.App+"/sync", api.SyncSet{On: true}, &e); code != 409 || e.Code != "peer_old" {
		t.Fatalf("on with an older A: %d %+v", code, e)
	}
	b.want(200, "web", "PUT", "/v1/internal/apps/"+rm.App+"/sync", api.SyncSet{On: false}, nil)
	cancel()
	<-done
}
