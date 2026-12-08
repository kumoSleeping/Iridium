package desktop

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/satori"
	"github.com/kumoSleeping/iridium/internal/update"
)

// An Iridium's side read over its stream as it is told, its rows' faces fetched once and given
// to the pages as data: URLs; its stream gone, it is told down, its rows kept.
func TestSideStream(t *testing.T) {
	t.Setenv("IR_APP_CONFIG", filepath.Join(t.TempDir(), "app.json"))
	was := pageCookies
	pageCookies = func(string) string { return "" }
	t.Cleanup(func() { pageCookies = was })
	var pic bytes.Buffer
	_ = png.Encode(&pic, image.NewRGBA(image.Rect(0, 0, 8, 8)))
	faces := 0
	told := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/internal/face" { // the Iridium's own face, for the rail
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(pic.Bytes())
			return
		}
		if strings.HasSuffix(r.URL.Path, "/avatar") {
			faces++
			_, _ = w.Write(pic.Bytes())
			return
		}
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		_, b, err := ws.Read(r.Context())
		var id struct {
			Op   int             `json:"op"`
			Body satori.Identify `json:"body"`
		}
		if err != nil || json.Unmarshal(b, &id) != nil || id.Op != satori.OpIdentify || !slices.Contains(id.Body.Watch, "side") {
			t.Errorf("identify: %s", b)
			return
		}
		row := api.SideRow{ID: "c1", Title: "接入 QQ 机器人", Face: "/v1/internal/channels/c1/avatar?of=channel&v=1", UpdatedAt: 1}
		side := api.Side{Needs: []api.SideRow{}, Done: []api.SideRow{row}, Running: []api.SideRow{}, Favs: []api.SideRow{row}}
		msg, _ := json.Marshal(map[string]any{"op": satori.OpState, "body": map[string]any{"type": "state", "data": map[string]any{"key": "side", "value": side}}})
		_ = ws.Write(r.Context(), websocket.MessageText, msg)
		<-told
	}))
	defer srv.Close()
	if _, err := updateConfig(func(c *Config) { c.Servers = append(c.Servers, Server{URL: srv.URL, LoggedIn: true, Title: "霓虹"}) }); err != nil {
		t.Fatal(err)
	}
	u := &ui{upd: newSelfUpdate(update.Options{}, false, func() {}, func() {}, t.Logf)}
	facesAt.Lock()
	facesAt.t = time.Time{} // none fetched lately
	facesAt.Unlock()
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	done := make(chan error, 1)
	go func() { done <- u.sideStream(ctx, srv.URL) }()
	got := func() []sideServer {
		c, _ := loadConfig()
		return sidePayload(c, u.railOrder(c))
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		p := got()
		if len(p) == 1 && p[0].Side != nil && len(p[0].Side.Favs) == 1 && strings.HasPrefix(p[0].Side.Favs[0].Face, "data:image/") {
			if !p[0].Up || p[0].Title != "霓虹" || !strings.HasPrefix(p[0].Side.Done[0].Face, "data:image/") {
				t.Errorf("payload: %+v", p[0])
			}
			break
		}
		if time.Now().After(deadline) {
			select {
			case err := <-done:
				t.Fatalf("payload: %+v; stream: %v", p, err)
			default:
			}
			t.Fatalf("payload: %+v", p)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if faces != 1 {
		t.Errorf("the face fetched %d times, once wanted", faces)
	}
	// Its stream up, the Iridium's own face had for the rail (otae-c #577: one added kept its
	// letter till the app started again).
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if c, _ := loadConfig(); strings.HasPrefix(c.server(srv.URL).Face, "data:image/") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the Iridium's face never had")
		}
	}
	close(told)
	<-done
	sideFeed.Lock()
	at := sideFeed.sides[srv.URL]
	sideFeed.Unlock()
	if len(at.Side.Favs) != 1 {
		t.Errorf("rows lost as the stream ended: %+v", at)
	}
}

// Reordering the favorites shown keeps those not shown (archived, not seen) where they were.
func TestFavReorder(t *testing.T) {
	have := []string{"a", "x", "b", "c"}
	if got := favReorder(have, []string{"c", "a", "b"}); !slices.Equal(got, []string{"c", "x", "a", "b"}) {
		t.Errorf("got %v", got)
	}
	if got := favReorder(have, []string{"b", "gone", "a"}); !slices.Equal(got, []string{"b", "x", "a", "c"}) {
		t.Errorf("one no longer there: %v", got)
	}
}

// An Iridium this computer is not lent to (授权操作 off) is in the rail all the same: its side
// is read and given to the pages (otae-c, 2026-12-07: its page lost its own favorites).
func TestSidePayloadNotLent(t *testing.T) {
	t.Setenv("IR_APP_CONFIG", filepath.Join(t.TempDir(), "app.json"))
	c := Config{Servers: []Server{{URL: "https://ir-test.example", LoggedIn: true, Off: true}}}
	u := &ui{}
	if p := sidePayload(c, u.railOrder(c)); len(p) != 1 || p[0].URL != "https://ir-test.example" {
		t.Fatalf("payload: %+v", p)
	}
}
