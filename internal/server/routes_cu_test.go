package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"io"
	"math/rand"
	"net/http"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cu "github.com/kumoSleeping/iridium/icu"
	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/config"
	"github.com/kumoSleeping/iridium/internal/cuhost"
	"github.com/kumoSleeping/iridium/internal/gate"
	serverlink "github.com/kumoSleeping/iridium/internal/link"
	"github.com/kumoSleeping/iridium/internal/macright"
	"github.com/kumoSleeping/iridium/internal/place"
	"github.com/kumoSleeping/iridium/internal/store"
)

const cuEndpoint = "/v1/internal/cu/run"

// The destination decides support. Never send a host command to a Lite Bash connection.
func TestCUHost(t *testing.T) {
	t.Parallel()
	l := start(t)
	var cap api.CUCap
	l.want(200, "socket", "GET", "/v1/internal/cu/cap", nil, &cap)
	if cap.OS != runtime.GOOS || cap.Supported != cu.Supported() {
		t.Fatalf("capability: %+v", cap)
	}
	refs := []string{place.At("laptop", l.s.ownName())}
	if !cap.Supported {
		refs = append(refs, "", place.At("", l.s.ownName()))
	}
	for _, ref := range refs {
		var e api.Error
		l.want(501, "socket", "POST", cuEndpoint, api.CURun{Computer: ref, Script: "status"}, &e)
		if e.Code != "cu_not_supported" {
			t.Fatalf("computer %q: %+v", ref, e)
		}
	}
}

// A synthetic display that never accesses the test machine's screen or input.
type cuScreen struct {
	cu.Backend
	img *image.RGBA
}

func (b cuScreen) Displays() ([]cu.Display, error) {
	size := b.img.Bounds().Size()
	return []cu.Display{{Main: true, LogicalW: float64(size.X), LogicalH: float64(size.Y), Scale: 1}}, nil
}

func (b cuScreen) Capture(context.Context, cu.Display) (image.Image, error) { return b.img, nil }

func cuDisplay(img *image.RGBA) func(*Server, config.Config, string) {
	return func(s *Server, _ config.Config, _ string) {
		s.cu.host = cuhost.NewWith(func() (cu.Backend, error) { return cuScreen{img: img}, nil }, nil)
	}
}

func TestCUScriptSession(t *testing.T) {
	t.Parallel()
	img := image.NewRGBA(image.Rect(0, 0, 800, 500))
	draw.Draw(img, img.Bounds(), image.White, image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(60, 60, 180, 100), image.Black, image.Point{}, draw.Src)
	l := startWith(t, cuDisplay(img))
	call := func(as, session, script string) api.CUResult {
		t.Helper()
		var out api.CUResult
		l.want(200, as, "POST", cuEndpoint, api.CURun{
			Computer: place.At("", l.s.ownName()), Script: script, Session: session, Format: "jpg",
		}, &out)
		return out
	}
	// An invalid target aborts the script and returns the last usable image.
	f := call("socket", "one", "shot\nclick Z99\nshot")
	if f.OK || f.Error == "" || f.MIME != "image/jpeg" || f.MarkedBase64 == "" || f.RawBase64 != "" || len(f.Marks) == 0 {
		t.Fatalf("stopped script: %q, marks=%d, mime=%s", f.Text, len(f.Marks), f.MIME)
	}
	target := "resolve " + f.Marks[0].Label
	got := call("socket", "one", target)
	if !got.OK || !strings.Contains(got.Text, "screen=") || got.MarkedBase64 != "" {
		t.Fatalf("resolve: %q", got.Text)
	}
	if other := call("socket", "two", target); other.OK || other.MarkedBase64 != "" {
		t.Fatal("another session resolved the previous frame")
	}
	if other := call("bare", "one", "zoom A"); other.OK || other.MarkedBase64 != "" {
		t.Fatal("another caller obtained the previous frame")
	}
	got = call("socket", "one", "zoom A")
	if !got.OK || got.OutW <= 0 || got.OutW >= f.OutW || got.OutH <= 0 || got.OutH >= f.OutH {
		t.Fatalf("zoom: %dx%d, %q", got.OutW, got.OutH, got.Text)
	}
}

// A linked agent sends its person's login to the provider. The response
// carries both images in one request, including when larger than 4 MiB.
func TestCULink(t *testing.T) {
	t.Parallel()
	img := image.NewRGBA(image.Rect(0, 0, 1280, 800))
	_, _ = rand.New(rand.NewSource(1)).Read(img.Pix)
	for i := 3; i < len(img.Pix); i += 4 {
		img.Pix[i] = 255
	}
	provider, client := startWith(t, cuDisplay(img)), start(t)
	_, node := pairBoth(t, provider, client)
	ch := client.create(200, "web", api.NewSession{Agent: api.AgentClaude, Cwd: atHost(client.work), Text: "first"})
	client.waitReply("web", ch, "ok: first")
	as := "agent-in:" + client.agentOf(ch)
	req := api.CURun{Computer: place.At("", client.s.nodeName(node)), Script: "shot", Raw: true, Format: "png"}
	var body string
	if code := client.do(as, "POST", cuEndpoint, req, &body); code != http.StatusOK {
		t.Fatalf("linked capture: %d %.200s", code, body)
	}
	var out api.CUResult
	if err := json.Unmarshal([]byte(body), &out); err != nil || !out.OK || len(body) <= 4<<20 || out.MIME != "image/png" {
		t.Fatalf("linked capture: %d bytes, error %v, %q", len(body), err, out.Error)
	}
	for _, enc := range []string{out.MarkedBase64, out.RawBase64} {
		buf, err := base64.StdEncoding.DecodeString(enc)
		if err != nil {
			t.Fatal(err)
		}
		got, _, err := image.Decode(bytes.NewReader(buf))
		if err != nil || got.Bounds() != img.Bounds() {
			t.Fatalf("incomplete linked screenshot: %v", err)
		}
	}
	lid, _ := provider.s.links.Of(client.s.self)
	// Calling a Lite Bash computer returns 501 listing available Link hosts and clarifying scripts are unsupported.
	var unsup api.Error
	client.want(http.StatusNotImplemented, as, "POST", cuEndpoint, api.CURun{Computer: place.At("laptop", client.s.ownName()), Script: "windows"}, &unsup)
	wantHost := place.At(place.Host, client.s.nodeName(node))
	if unsup.Code != "cu_not_supported" || !strings.Contains(unsup.Message, wantHost) || !strings.Contains(unsup.Message, "Lite Bash") {
		t.Fatalf("expected 501 with available Link host %q, got %+v", wantHost, unsup)
	}
	provider.want(200, "socket", "PUT", grantPath("link:"+lid, client.s.personID(client.s.meID())), api.MachineGrant{All: true, Harness: []string{"*"}}, nil)
	if code := client.do(as, "POST", cuEndpoint, req, nil); code != http.StatusForbidden {
		t.Fatalf("after revoking Bash: %d", code)
	}
}

// An agent running elsewhere must use the login that called its turn. A
// grant to a different person on the same node does not travel with it.
func TestCUCallingNode(t *testing.T) {
	t.Parallel()
	r := newFarRig(t)
	r.b.s.cu.host = cuhost.NewWith(func() (cu.Backend, error) { return cuScreen{}, nil }, nil)
	req := api.CURun{Computer: "host@Bravo", Script: "version"}
	r.call(r.kumo)
	code, raw := r.ir("POST", cuEndpoint, req)
	r.done(r.kumo)
	var out api.CUResult
	if code != 200 || json.Unmarshal([]byte(raw), &out) != nil || !out.OK {
		t.Fatalf("calling node's host: %d %.200s", code, raw)
	}
	r.call(r.guest)
	defer r.done(r.guest)
	if code, _ := r.ir("POST", cuEndpoint, req); code != http.StatusForbidden {
		t.Fatalf("guest turn: %d", code)
	}
}

type liveTestScreen struct {
	cu.Backend
	mu  sync.Mutex
	img *image.RGBA
}

func (b *liveTestScreen) Displays() ([]cu.Display, error) {
	b.mu.Lock()
	size := b.img.Bounds().Size()
	b.mu.Unlock()
	return []cu.Display{{Main: true, LogicalW: float64(size.X), LogicalH: float64(size.Y), Scale: 1}}, nil
}

func (b *liveTestScreen) Capture(context.Context, cu.Display) (image.Image, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	cp := image.NewRGBA(b.img.Bounds())
	copy(cp.Pix, b.img.Pix)
	return cp, nil
}

func (b *liveTestScreen) setPatch(r image.Rectangle, c color.RGBA) {
	b.mu.Lock()
	defer b.mu.Unlock()
	draw.Draw(b.img, r, &image.Uniform{C: c}, image.Point{}, draw.Src)
}

func readOneCUPacket(t *testing.T, rd io.Reader) (api.CUStreamHeader, [][]byte) {
	t.Helper()
	var lenBuf [4]byte
	if _, err := io.ReadFull(rd, lenBuf[:]); err != nil {
		t.Fatalf("read packet header len: %v", err)
	}
	hdrLen := binary.BigEndian.Uint32(lenBuf[:])
	hdrBytes := make([]byte, hdrLen)
	if _, err := io.ReadFull(rd, hdrBytes); err != nil {
		t.Fatalf("read packet header: %v", err)
	}
	var hdr api.CUStreamHeader
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil {
		t.Fatalf("unmarshal header: %v", err)
	}
	slices := make([][]byte, len(hdr.Patches))
	for i, p := range hdr.Patches {
		buf := make([]byte, p.Len)
		if _, err := io.ReadFull(rd, buf); err != nil {
			t.Fatalf("read patch %d: %v", i, err)
		}
		slices[i] = buf
	}
	return hdr, slices
}

// openCUStream opens l's live view with query as its page: the packets, and the way to leave it.
func openCUStream(t *testing.T, l *live, query string) (packets io.Reader, leave func()) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	req, _ := http.NewRequestWithContext(ctx, "GET", l.base+"/v1/internal/cu/stream?"+query, nil)
	req.Header.Set("Cookie", pageCookie(l.s))
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("stream %s: err=%v resp=%v", query, err, resp)
	}
	return resp.Body, func() { cancel(); resp.Body.Close() }
}

// wantFullFrame reads the first packet of a viewer: the whole screen, the colour of its top left
// corner given back.
func wantFullFrame(t *testing.T, packets io.Reader) (api.CUStreamHeader, color.RGBA) {
	t.Helper()
	hdr, patches := readOneCUPacket(t, packets)
	if hdr.Kind != "full" || len(patches) != 1 {
		t.Fatalf("the first packet is not a full frame: %+v", hdr)
	}
	return hdr, decodePatchRGB(t, patches[0])
}

// waitPatch reads until a change of the screen comes as a patch.
func waitPatch(t *testing.T, packets io.Reader) {
	t.Helper()
	for {
		hdr, patches := readOneCUPacket(t, packets)
		if hdr.Kind != "patch" {
			continue
		}
		if len(patches) == 0 {
			t.Fatalf("an empty patch: %+v", hdr)
		}
		decodePatchRGB(t, patches[0])
		return
	}
}

// waitCUAsleep waits until l's host captures no more, nobody watching it.
func waitCUAsleep(t *testing.T, l *live) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		state, _ := l.s.cu.host.State()
		if state == "sleeping" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("nobody watches, the screen is still captured: %s", state)
		}
	}
}

// Every viewer of the live view gets the whole screen first, one coming later too, then what
// changes as patches; the screen is captured no more once they all left.
func TestCULiveStream(t *testing.T) {
	t.Parallel()
	img := image.NewRGBA(image.Rect(0, 0, 640, 400))
	draw.Draw(img, img.Bounds(), &image.Uniform{C: color.RGBA{245, 245, 245, 255}}, image.Point{}, draw.Src)
	scr := &liveTestScreen{img: img}
	l := startWith(t, func(s *Server, _ config.Config, _ string) {
		s.cu.host = cuhost.NewWith(func() (cu.Backend, error) { return scr, nil }, nil)
	})
	var hosts []api.CUHostInfo
	l.want(200, "socket", "GET", "/v1/internal/cu/hosts", nil, &hosts)
	if len(hosts) == 0 || !hosts[0].Local || !hosts[0].Supported {
		t.Fatalf("expected local supported host, got %+v", hosts)
	}
	first, leaveFirst := openCUStream(t, l, "tier=mini")
	wantFullFrame(t, first)
	second, leaveSecond := openCUStream(t, l, "tier=mini")
	wantFullFrame(t, second)
	scr.setPatch(image.Rect(64, 64, 160, 128), color.RGBA{20, 120, 240, 255})
	l.s.cu.host.NotifyProducers()
	waitPatch(t, first)
	waitPatch(t, second)
	leaveFirst()
	leaveSecond()
	waitCUAsleep(t, l)
}

// The live view of a linked host is for a login that may use that host: refused once its right
// is taken.
func TestCULiveStreamLink(t *testing.T) {
	t.Parallel()
	img := image.NewRGBA(image.Rect(0, 0, 640, 400))
	draw.Draw(img, img.Bounds(), &image.Uniform{C: color.RGBA{220, 235, 250, 255}}, image.Point{}, draw.Src)
	provider := startWith(t, cuDisplay(img))
	client := start(t)
	_, node := pairBoth(t, provider, client)
	query := "tier=mini&computer=" + place.At(place.Host, client.s.nodeName(node))
	packets, leave := openCUStream(t, client, query)
	wantFullFrame(t, packets)
	leave()
	waitCUAsleep(t, provider) // what is still given on to one who watches is given to a second too
	lid, _ := provider.s.links.Of(client.s.self)
	provider.want(200, "socket", "PUT", grantPath("link:"+lid, client.s.personID(client.s.meID())), api.MachineGrant{All: true, Harness: []string{"*"}}, nil)
	client.want(http.StatusForbidden, "web", "GET", "/v1/internal/cu/stream?"+query, nil, nil)
}

type inputTestInput struct {
	clicks *atomic.Int64
	lastPt *cu.FloatPoint
	mu     *sync.Mutex
}

func (i inputTestInput) Point(cu.FloatPoint, bool)                {}
func (i inputTestInput) Hold([]cu.Modifier)                       {}
func (i inputTestInput) Done()                                    {}
func (i inputTestInput) Move(cu.FloatPoint) error                 { return nil }
func (i inputTestInput) DragMove(cu.FloatPoint, cu.Button) error  { return nil }
func (i inputTestInput) Scroll(cu.FloatPoint, int, int) error     { return nil }
func (i inputTestInput) TypeText(string, bool) error              { return nil }
func (i inputTestInput) PressKey([]cu.Modifier, cu.KeyCode) error { return nil }
func (i inputTestInput) PinchZoom(cu.FloatPoint, int) error       { return nil }
func (i inputTestInput) MouseButton(pt cu.FloatPoint, _ cu.Button, down bool, _ int) error {
	if down {
		i.clicks.Add(1)
		i.mu.Lock()
		*i.lastPt = pt
		i.mu.Unlock()
	}
	return nil
}

type inputTestScreen struct {
	cuScreen
	clicks atomic.Int64
	mu     sync.Mutex
	lastPt cu.FloatPoint
}

func (b *inputTestScreen) Input(cu.Window, *cu.Cursor) (cu.Input, error) {
	return inputTestInput{clicks: &b.clicks, lastPt: &b.lastPt, mu: &b.mu}, nil
}

func TestCUInputLocalAndLink(t *testing.T) {
	t.Parallel()
	img := image.NewRGBA(image.Rect(0, 0, 1000, 600))
	scr := &inputTestScreen{cuScreen: cuScreen{img: img}}
	provider := startWith(t, func(s *Server, _ config.Config, _ string) {
		s.cu.host = cuhost.NewWith(func() (cu.Backend, error) { return scr, nil }, nil)
	})
	client := start(t)
	_, node := pairBoth(t, provider, client)

	var localRes api.CUInputResult
	provider.want(200, "web", "POST", "/v1/internal/cu/input", api.CUInput{
		Kind: "click", X: 0.4, Y: 0.5, Button: "left", Count: 1,
	}, &localRes)
	if !localRes.OK || scr.clicks.Load() != 1 {
		t.Fatalf("local cu/input failed: %+v clicks=%d", localRes, scr.clicks.Load())
	}

	hostRef := place.At(place.Host, client.s.nodeName(node))
	var linkRes api.CUInputResult
	client.want(200, "web", "POST", "/v1/internal/cu/input", api.CUInput{
		Computer: hostRef, Kind: "click", X: 0.8, Y: 0.25, Button: "right", Count: 1,
	}, &linkRes)
	scr.mu.Lock()
	pt := scr.lastPt
	scr.mu.Unlock()
	if !linkRes.OK || scr.clicks.Load() != 2 || pt.X != 800 || pt.Y != 150 {
		t.Fatalf("linked cu/input failed: %+v clicks=%d pt=%v", linkRes, scr.clicks.Load(), pt)
	}
}

func pairBothNamed(t *testing.T, a, b *live, linkName, asName string) string {
	t.Helper()
	a.s.linkOrigin = a.base
	var made serverlink.View
	a.want(200, "socket", "POST", "/v1/internal/serverlinks", serverlink.NewLink{
		Name: linkName, URL: b.base, As: asName,
		Users: []api.MachineMember{{Who: b.s.self + "/*", All: true, Harness: []string{"*"}}},
	}, &made)
	deadline := time.Now().Add(10 * time.Second)
	for {
		var ns api.Needs
		b.want(200, "socket", "GET", "/v1/internal/needs", nil, &ns)
		i := slices.IndexFunc(ns.Pending, func(n api.Need) bool { return n.Kind == api.NeedAppJoin && n.Name == asName })
		if i >= 0 {
			b.want(200, "socket", "POST", "/v1/internal/needs/"+ns.Pending[i].ID, api.NeedAnswer{Allow: true}, nil)
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no pairing need %q at B", asName)
		}
		time.Sleep(20 * time.Millisecond)
	}
	for deadline = time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		bToA, bOk := b.s.linkc.Of(a.s.self)
		aToB, aOk := a.s.linkc.Of(b.s.self)
		if bOk && b.s.linkc.Online(bToA) && aOk && a.s.linkc.Online(aToB) && a.s.far.Remote(b.s.self).Online() {
			grant := store.Access{Admin: true, Bash: true, All: true, Harness: []string{"*"}}
			grantPeer := func(provider, peer *live) {
				lid, ok := provider.s.links.Of(peer.s.self)
				if !ok {
					return
				}
				for _, login := range []string{gate.HostID, peer.s.meID()} {
					if login == "" {
						continue
					}
					if err := provider.s.st.ChangeAccess("link:"+lid, peer.s.personID(login), "", &grant); err != nil {
						t.Fatal(err)
					}
				}
				provider.s.publishLinkAccess(lid)
			}
			grantPeer(a, b)
			grantPeer(b, a)
			return a.s.self
		}
	}
	t.Fatalf("timed out waiting for pair %q/%q to come online", linkName, asName)
	return ""
}

// The linked hosts offered for Computer Use are those that can: in the list, and in the words that
// tell an agent where it may go instead.
func TestCUHostsOfLinks(t *testing.T) {
	t.Parallel()
	img := image.NewRGBA(image.Rect(0, 0, 640, 400))
	supported := startWith(t, cuDisplay(img))
	noScreen := func(s *Server, _ config.Config, _ string) {
		s.cu.host = cuhost.NewWith(nil, func() bool { return false })
	}
	unsupported, client := startWith(t, noScreen), startWith(t, noScreen)
	supNode := pairBothNamed(t, supported, client, "SupPeer", "mac-node")
	unsupNode := pairBothNamed(t, unsupported, client, "UnsupPeer", "box-node")
	supName, unsupName := client.s.nodeName(supNode), client.s.nodeName(unsupNode)

	// Both have told the client that its login may use them.
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		var apps api.Apps
		client.want(200, "web", "GET", "/v1/internal/apps", nil, &apps)
		granted := 0
		for _, x := range apps.Apps {
			if (x.ID == supNode || x.ID == unsupNode) && x.LinkGrant != nil && x.LinkGrant.Bash {
				granted++
			}
		}
		if granted == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the grants did not arrive: %+v", apps.Apps)
		}
	}
	var hosts []api.CUHostInfo
	client.want(200, "web", "GET", "/v1/internal/cu/hosts", nil, &hosts)
	if len(hosts) != 1 || hosts[0].Name != supName || hosts[0].OS != runtime.GOOS || !hosts[0].Supported || hosts[0].Local {
		t.Fatalf("expected only supported link %q with os=%q, got %+v", supName, runtime.GOOS, hosts)
	}
	var e api.Error
	client.want(http.StatusNotImplemented, "web", "POST", cuEndpoint, api.CURun{Script: "status"}, &e)
	if !strings.Contains(e.Message, place.At(place.Host, supName)) || strings.Contains(e.Message, unsupName) {
		t.Fatalf("where it may go instead: %+v", e)
	}
}

func decodePatchRGB(t *testing.T, jpg []byte) color.RGBA {
	t.Helper()
	im, err := jpeg.Decode(bytes.NewReader(jpg))
	if err != nil {
		t.Fatalf("decode jpeg: %v", err)
	}
	r, g, b, _ := im.At(im.Bounds().Min.X+10, im.Bounds().Min.Y+10).RGBA()
	return color.RGBA{R: uint8(r >> 8), G: uint8(g >> 8), B: uint8(b >> 8), A: 255}
}

// windowScreen is a screen with one window (77), red.
type windowScreen struct{ *liveTestScreen }

func (windowScreen) Windows() ([]cu.Window, error) {
	return []cu.Window{{ID: 77, LogicalW: 320, LogicalH: 200}}, nil
}

func (windowScreen) CaptureWindow(context.Context, cu.Window) (image.Image, error) {
	img := image.NewRGBA(image.Rect(0, 0, 320, 200))
	draw.Draw(img, img.Bounds(), &image.Uniform{C: color.RGBA{240, 20, 20, 255}}, image.Point{}, draw.Src)
	return img, nil
}

// The live view of a linked host, for several here: each gets its frames, one leaving takes
// nothing from the others, and that host captures no more once all left. A computer named goes
// before the channel's own, with none of the channel's window; a linked Iridium's channel is
// seen there.
func TestCULiveStreamLinkViewers(t *testing.T) {
	t.Parallel()
	img := image.NewRGBA(image.Rect(0, 0, 640, 400))
	draw.Draw(img, img.Bounds(), &image.Uniform{C: color.RGBA{20, 100, 230, 255}}, image.Point{}, draw.Src)
	scr := &liveTestScreen{img: img}
	provider := startWith(t, func(s *Server, _ config.Config, _ string) {
		s.cu.host = cuhost.NewWith(func() (cu.Backend, error) { return windowScreen{scr}, nil }, nil)
	})
	client := start(t)
	_, node := pairBoth(t, provider, client)
	hostRef := place.At(place.Host, client.s.nodeName(node))
	blue := func(c color.RGBA) bool { return c.B > 180 && c.R < 80 }

	// An agent of this channel worked in a window of the client's own host; the other has one of
	// that number too.
	if err := client.s.ch.Create(store.Channel{ID: "local-ch"}); err != nil {
		t.Fatal(err)
	}
	if _, err := client.s.ch.Join("local-ch", "local-agent", nil, "Agent", false); err != nil {
		t.Fatal(err)
	}
	client.s.recordCUActivity(caller{session: "local-agent"}, api.CURun{Script: "shot"}, place.At(place.Host, client.s.ownName()), api.CUResult{OK: true, WindowID: 77})
	first, leaveFirst := openCUStream(t, client, "channel=local-ch&computer="+hostRef+"&tier=mini")
	if hdr, c := wantFullFrame(t, first); !blue(c) || hdr.WindowID != 0 {
		t.Fatalf("not the linked host's screen: %+v %+v", hdr, c)
	}
	second, leaveSecond := openCUStream(t, client, "computer="+hostRef+"&tier=mini")
	wantFullFrame(t, second)

	scr.setPatch(image.Rect(64, 64, 160, 128), color.RGBA{20, 220, 80, 255})
	provider.s.cu.host.NotifyProducers()
	waitPatch(t, first)
	waitPatch(t, second)
	leaveFirst()
	scr.setPatch(image.Rect(192, 64, 288, 128), color.RGBA{240, 220, 20, 255})
	provider.s.cu.host.NotifyProducers()
	waitPatch(t, second)
	leaveSecond()
	waitCUAsleep(t, provider)

	far, _ := openCUStream(t, client, "channel="+node+"/ch-far&tier=mini")
	if _, c := wantFullFrame(t, far); !blue(c) {
		t.Fatalf("a linked Iridium's channel: %+v", c)
	}
}

// Who opens the live view of a linked host after more changes than are kept for it sees the
// screen as it is now.
func TestCULinkedLateViewer(t *testing.T) {
	t.Parallel()
	img := image.NewRGBA(image.Rect(0, 0, 640, 400))
	scr := &liveTestScreen{img: img}
	provider := startWith(t, func(s *Server, _ config.Config, _ string) {
		s.cu.host = cuhost.NewWith(func() (cu.Backend, error) { return scr, nil }, nil)
	})
	client := start(t)
	_, node := pairBoth(t, provider, client)
	query := "tier=mini&computer=" + place.At(place.Host, client.s.nodeName(node))
	corner := image.Rect(0, 0, 96, 64)
	first, _ := openCUStream(t, client, query)
	wantFullFrame(t, first)
	for i := range cuRelayMaxDeltas + 1 {
		scr.setPatch(corner, color.RGBA{uint8(255 * (i % 2)), 20, 20, 255})
		provider.s.cu.host.NotifyProducers()
		waitPatch(t, first)
	}
	scr.setPatch(corner, color.RGBA{20, 220, 80, 255})
	provider.s.cu.host.NotifyProducers()
	waitPatch(t, first)
	late, _ := openCUStream(t, client, query)
	if _, c := wantFullFrame(t, late); c.G < 160 || c.R > 80 {
		t.Fatalf("the late viewer sees an old screen: %+v", c)
	}
}

// The packets of a live view come over a Link cut anywhere: each is given on whole, one saying a
// header too large ends it.
func TestCUPacketParser(t *testing.T) {
	t.Parallel()
	fullWire, err := cuhost.EncodePacket(api.CUStreamHeader{Seq: 1, Kind: "full", MIME: "image/jpeg", W: 16, H: 16}, cu.DeltaPatch{X: 0, Y: 0, W: 16, H: 16, Data: []byte("abc")})
	if err != nil {
		t.Fatal(err)
	}
	patchWire, err := cuhost.EncodePacket(api.CUStreamHeader{Seq: 2, Kind: "patch", MIME: "image/jpeg", W: 16, H: 16}, cu.DeltaPatch{X: 0, Y: 0, W: 8, H: 8, Data: []byte("xy")})
	if err != nil {
		t.Fatal(err)
	}

	var parser cuPacketParser
	combined := append(append([]byte(nil), fullWire...), patchWire...)
	var got []cuRelayPacket
	for i := range combined {
		pkts, perr := parser.push(combined[i : i+1])
		if perr != nil {
			t.Fatal(perr)
		}
		got = append(got, pkts...)
	}
	if len(got) != 2 || got[0].kind != "full" || !bytes.Equal(got[0].wire, fullWire) || got[1].kind != "patch" || !bytes.Equal(got[1].wire, patchWire) {
		t.Fatalf("unexpected parsed packets: %+v", got)
	}

	bad := make([]byte, 4)
	binary.BigEndian.PutUint32(bad, cuRelayMaxHeaderBytes+1)
	if _, perr := parser.push(bad); perr == nil {
		t.Fatal("expected invalid header length error")
	}
}

type multiDisplayScreen struct {
	displays []cu.Display
	colors   map[uint32]color.RGBA
}

func (m *multiDisplayScreen) Permissions() cu.Permissions {
	return cu.Permissions{ScreenRecording: true, Accessibility: true}
}
func (m *multiDisplayScreen) Displays() ([]cu.Display, error) { return m.displays, nil }
func (m *multiDisplayScreen) Capture(_ context.Context, d cu.Display) (image.Image, error) {
	img := image.NewRGBA(image.Rect(0, 0, 320, 200))
	draw.Draw(img, img.Bounds(), &image.Uniform{C: m.colors[d.ID]}, image.Point{}, draw.Src)
	return img, nil
}
func (m *multiDisplayScreen) Input(cu.Window, *cu.Cursor) (cu.Input, error) {
	return nil, errors.New("unsupported")
}

func TestCUStreamInheritsChannelDisplayID(t *testing.T) {
	t.Parallel()
	scr := &multiDisplayScreen{
		displays: []cu.Display{
			{Index: 0, ID: 1, Main: true, LogicalW: 1440, LogicalH: 900, PixelW: 1440, PixelH: 900, Scale: 1},
			{Index: 1, ID: 42, Main: false, OriginX: 1440, LogicalW: 1600, LogicalH: 1000, PixelW: 1600, PixelH: 1000, Scale: 1},
		},
		colors: map[uint32]color.RGBA{
			1:  {R: 230, G: 30, B: 30, A: 255},
			42: {R: 30, G: 210, B: 70, A: 255},
		},
	}
	l := startWith(t, func(s *Server, _ config.Config, _ string) {
		s.cu.host = cuhost.NewWith(func() (cu.Backend, error) { return scr, nil }, nil)
	})
	if err := l.s.ch.Create(store.Channel{ID: "ch-vd"}); err != nil {
		t.Fatal(err)
	}
	if _, err := l.s.ch.Join("ch-vd", "sess-vd", nil, "Agent", false); err != nil {
		t.Fatal(err)
	}
	l.s.recordCUActivity(caller{session: "sess-vd"}, api.CURun{Script: "shot --vdisplay"}, place.At(place.Host, l.s.ownName()), api.CUResult{
		OK:        true,
		Target:    "Display 2",
		DisplayID: 42,
	})

	packets, _ := openCUStream(t, l, "channel=ch-vd&tier=large")
	if hdr, c := wantFullFrame(t, packets); hdr.DisplayID != 42 || c.G < 160 || c.R > 80 {
		t.Fatalf("not the agent's display: %+v %+v", hdr, c)
	}
}

// A call macOS turns down names the right that is missing, and the person at that computer is
// asked for it by the name of who called: an agent of a linked Iridium as that one names it, its
// face read through this one, whatever the call itself says; a person by theirs.
func TestCUMissingRight(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var by []api.CUBy
	provider, client := startWith(t, func(s *Server, _ config.Config, _ string) {
		s.cu.host = cuhost.NewWith(func() (cu.Backend, error) { return nil, errors.New(cu.NoScreenRight) }, nil)
		n := 0
		s.cu.host.Missing = func() []macright.Key { n++; return macright.Keys[n%2:] } // another each time: asked anew
		s.cu.host.Ask = func(b *api.CUBy, _ []macright.Key) bool {
			mu.Lock()
			defer mu.Unlock()
			by = append(by, *b)
			return true
		}
	}), start(t)
	_, node := pairBoth(t, provider, client)
	ch := client.create(200, "web", api.NewSession{Agent: api.AgentClaude, Cwd: atHost(client.work), Text: "first"})
	client.waitReply("web", ch, "ok: first")
	agent := client.agentOf(ch)
	var out api.CUResult
	req := api.CURun{Computer: place.At("", client.s.nodeName(node)), Script: "shot", By: &api.CUBy{Name: "someone else"}}
	client.want(200, "agent-in:"+agent, "POST", cuEndpoint, req, &out)
	if out.OK || !strings.Contains(out.Error, "Screen Recording") || !strings.Contains(out.Error, "now asks") {
		t.Fatalf("the error: %+v", out)
	}
	provider.want(200, "web", "POST", cuEndpoint, api.CURun{Script: "shot"}, &out)
	if len(by) != 2 {
		t.Fatalf("asked %d times: %+v", len(by), by)
	}
	if want := client.s.ch.Shown(agent); by[0].Name != want || by[0].Agent != api.AgentClaude || by[0].Node != client.s.ownName() {
		t.Errorf("a linked agent: %+v, not %q at %q", by[0], want, client.s.ownName())
	}
	if f := by[0].Face; f != "" && !strings.HasPrefix(f, "/v1/internal/nodes/") {
		t.Errorf("a linked agent's face is not had here: %q", f)
	}
	if by[1].Name == "" || by[1].Name == by[0].Name || by[1].Agent != "" {
		t.Errorf("a person: %+v", by[1])
	}
}
