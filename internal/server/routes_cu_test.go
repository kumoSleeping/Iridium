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
	provider.want(200, "socket", "PUT", grantPath("link:"+lid, client.s.personID(client.s.meID())), api.MachineGrant{All: true}, nil)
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
	mu       sync.Mutex
	img      *image.RGBA
	captures atomic.Int64
}

func (b *liveTestScreen) Displays() ([]cu.Display, error) {
	b.mu.Lock()
	size := b.img.Bounds().Size()
	b.mu.Unlock()
	return []cu.Display{{Main: true, LogicalW: float64(size.X), LogicalH: float64(size.Y), Scale: 1}}, nil
}

func (b *liveTestScreen) Capture(context.Context, cu.Display) (image.Image, error) {
	b.captures.Add(1)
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

// Verifies single-producer fan-out, dirty-tile delta patching, channel activity
// recording, and clean producer shutdown when all viewers disconnect.
func TestCULiveStreamDeltaAndFanout(t *testing.T) {
	t.Parallel()
	img := image.NewRGBA(image.Rect(0, 0, 640, 400))
	draw.Draw(img, img.Bounds(), &image.Uniform{C: color.RGBA{245, 245, 245, 255}}, image.Point{}, draw.Src)
	scr := &liveTestScreen{img: img}
	l := startWith(t, func(s *Server, _ config.Config, _ string) {
		s.cu.host = cuhost.NewWith(func() (cu.Backend, error) { return scr, nil }, nil)
	})

	// 1. Hosts endpoint reports local host supported.
	var hosts []api.CUHostInfo
	l.want(200, "socket", "GET", "/v1/internal/cu/hosts", nil, &hosts)
	if len(hosts) == 0 || !hosts[0].Local || !hosts[0].Supported {
		t.Fatalf("expected local supported host, got %+v", hosts)
	}

	// 2. Open two concurrent viewers on the same tier -> single producer, both get full keyframe.
	ctx1, cancel1 := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel1()
	req1, _ := http.NewRequestWithContext(ctx1, "GET", l.base+"/v1/internal/cu/stream?tier=mini", nil)
	req1.Header.Set("Cookie", pageCookie(l.s))
	resp1, err := http.DefaultClient.Do(req1)
	if err != nil || resp1.StatusCode != 200 {
		t.Fatalf("stream1: err=%v status=%v", err, resp1)
	}
	defer resp1.Body.Close()

	h1, p1 := readOneCUPacket(t, resp1.Body)
	if h1.Kind != "full" || len(p1) != 1 || h1.W != 480 {
		t.Fatalf("stream1 first packet: %+v", h1)
	}
	if _, err := jpeg.Decode(bytes.NewReader(p1[0])); err != nil {
		t.Fatalf("stream1 invalid jpeg: %v", err)
	}

	ctx2, cancel2 := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel2()
	req2, _ := http.NewRequestWithContext(ctx2, "GET", l.base+"/v1/internal/cu/stream?tier=mini", nil)
	req2.Header.Set("Cookie", pageCookie(l.s))
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil || resp2.StatusCode != 200 {
		t.Fatalf("stream2: err=%v status=%v", err, resp2)
	}
	defer resp2.Body.Close()
	h2, _ := readOneCUPacket(t, resp2.Body)
	if h2.Kind != "full" || h2.W != 480 {
		t.Fatalf("stream2 late-join packet should be full keyframe: %+v", h2)
	}

	// Verify only 1 producer exists for 2 subscribers.
	prodCount := l.s.cu.host.ProducerCount()
	if prodCount != 1 {
		t.Fatalf("expected 1 shared producer for 2 viewers, got %d", prodCount)
	}

	// 3. Mutate a localized region -> subscriber receives a compact dirty patch.
	scr.setPatch(image.Rect(64, 64, 160, 128), color.RGBA{20, 120, 240, 255})
	l.s.cu.host.NotifyProducers()
	var patchHdr api.CUStreamHeader
	var patchSlices [][]byte
	for range 4 {
		patchHdr, patchSlices = readOneCUPacket(t, resp1.Body)
		if patchHdr.Kind == "patch" {
			break
		}
	}
	if patchHdr.Kind != "patch" || len(patchSlices) == 0 {
		t.Fatalf("expected dirty patch after localized change, got %+v", patchHdr)
	}
	if _, err := jpeg.Decode(bytes.NewReader(patchSlices[0])); err != nil {
		t.Fatalf("patch jpeg decode: %v", err)
	}

	// 4. Close both viewers -> producer tears down cleanly and stops capturing.
	cancel1()
	cancel2()
	resp1.Body.Close()
	resp2.Body.Close()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		prodCount = l.s.cu.host.ProducerCount()
		if prodCount == 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if prodCount != 0 {
		t.Fatalf("producer leaked after all viewers closed: %d", prodCount)
	}
}

// Verifies binary live stream forwarding across a Link pair and permission enforcement.
func TestCULiveStreamLink(t *testing.T) {
	t.Parallel()
	img := image.NewRGBA(image.Rect(0, 0, 640, 400))
	draw.Draw(img, img.Bounds(), &image.Uniform{C: color.RGBA{220, 235, 250, 255}}, image.Point{}, draw.Src)
	provider := startWith(t, cuDisplay(img))
	client := start(t)
	_, node := pairBoth(t, provider, client)

	hostRef := place.At(place.Host, client.s.nodeName(node))
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", client.base+"/v1/internal/cu/stream?computer="+hostRef+"&tier=mini", nil)
	req.Header.Set("Cookie", pageCookie(client.s))
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("linked stream: err=%v resp=%v", err, resp)
	}
	defer resp.Body.Close()
	hdr, slices := readOneCUPacket(t, resp.Body)
	if hdr.Kind != "full" || len(slices) != 1 || hdr.W != 480 {
		t.Fatalf("unexpected linked stream packet: %+v", hdr)
	}
	if _, err := jpeg.Decode(bytes.NewReader(slices[0])); err != nil {
		t.Fatalf("linked stream invalid jpeg: %v", err)
	}
	cancel()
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

func (b *inputTestScreen) Input(cu.Window, bool) (cu.Input, error) {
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

func TestCUInputValidatesKindBeforeUsable(t *testing.T) {
	t.Parallel()
	l := startWith(t, func(s *Server, _ config.Config, _ string) {
		s.cu.host = cuhost.NewWith(nil, func() bool { return false })
	})
	l.want(http.StatusBadRequest, "web", "POST", "/v1/internal/cu/input", api.CUInput{}, nil)
	l.want(http.StatusNotImplemented, "web", "POST", "/v1/internal/cu/input", api.CUInput{Kind: "click"}, nil)
}

func pairBothNamed(t *testing.T, a, b *live, linkName, asName string) string {
	t.Helper()
	a.s.linkOrigin = a.base
	var made serverlink.View
	a.want(200, "socket", "POST", "/v1/internal/serverlinks", serverlink.NewLink{
		Name: linkName, URL: b.base, As: asName,
		Offered: []serverlink.OfferState{{Login: "claude", Agent: api.AgentClaude}},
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
			grant := store.Access{Admin: true, Bash: true, All: true}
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

func TestCUHostsProbesAndFiltersLinks(t *testing.T) {
	t.Parallel()
	img := image.NewRGBA(image.Rect(0, 0, 640, 400))
	draw.Draw(img, img.Bounds(), &image.Uniform{C: color.RGBA{40, 120, 220, 255}}, image.Point{}, draw.Src)

	supported := startWith(t, cuDisplay(img))
	unsupported := startWith(t, func(s *Server, _ config.Config, _ string) {
		s.cu.host = cuhost.NewWith(nil, func() bool { return false })
	})
	client := startWith(t, func(s *Server, _ config.Config, _ string) {
		s.cu.host = cuhost.NewWith(nil, func() bool { return false })
	})

	supNode := pairBothNamed(t, supported, client, "SupPeer", "mac-node")
	unsupNode := pairBothNamed(t, unsupported, client, "UnsupPeer", "box-node")
	supName := client.s.nodeName(supNode)
	unsupName := client.s.nodeName(unsupNode)

	webCaller := caller{App: client.s.self, Login: client.s.meID()}
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if client.s.receivedNodeAdmin(webCaller, supNode) == nil && client.s.receivedNodeAdmin(webCaller, unsupNode) == nil {
			break
		}
	}

	var hosts []api.CUHostInfo
	client.want(200, "web", "GET", "/v1/internal/cu/hosts", nil, &hosts)
	if len(hosts) != 1 || hosts[0].Name != supName || hosts[0].OS != runtime.GOOS || !hosts[0].Supported || hosts[0].Local {
		t.Fatalf("expected only supported link %q with os=%q, got %+v", supName, runtime.GOOS, hosts)
	}

	// Unsupported peer must also be excluded from cuAvailableHosts hints once cached.
	hints := client.s.cuAvailableHosts(caller{App: client.s.self, Login: client.s.meID()})
	for _, h := range hints {
		if strings.Contains(h, unsupName) {
			t.Fatalf("expected unsupported link %q excluded from hints, got %+v", unsupName, hints)
		}
	}
	if _, known := client.s.cu.live.cachedLinkCUSupported(unsupNode); !known {
		t.Fatalf("expected unsupported link probe cached for %q", unsupNode)
	}
	if sup, known := client.s.cu.live.cachedLinkCUSupported(supNode); !known || !sup {
		t.Fatalf("expected supported link probe cached for %q (got sup=%v known=%v)", supNode, sup, known)
	}

	// A second immediate request stays filtered via cache.
	var hosts2 []api.CUHostInfo
	client.want(200, "web", "GET", "/v1/internal/cu/hosts", nil, &hosts2)
	if len(hosts2) != 1 || hosts2[0].Name != supName {
		t.Fatalf("expected cached supported link %q, got %+v", supName, hosts2)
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

func TestCULiveStreamLinkFanoutSeedAndFarChannel(t *testing.T) {
	t.Parallel()
	img := image.NewRGBA(image.Rect(0, 0, 640, 400))
	draw.Draw(img, img.Bounds(), &image.Uniform{C: color.RGBA{20, 100, 230, 255}}, image.Point{}, draw.Src)
	scr := &liveTestScreen{img: img}
	provider := startWith(t, func(s *Server, _ config.Config, _ string) {
		s.cu.host = cuhost.NewWith(func() (cu.Backend, error) { return scr, nil }, nil)
	})
	client := start(t)
	_, node := pairBoth(t, provider, client)
	hostRef := place.At(place.Host, client.s.nodeName(node))

	// Record a local channel bound to client's own host and a specific window ID.
	client.s.cu.live.mu.Lock()
	client.s.cu.live.ensureInitLocked()
	client.s.cu.live.channels["local-ch"] = &cuChannelRecord{
		state: api.CULiveState{Channel: "local-ch", Active: true, Host: place.At(place.Host, client.s.ownName()), WindowID: 77},
	}
	client.s.cu.live.mu.Unlock()

	// Viewer 1 requests local-ch while explicitly overriding computer=host@<provider>.
	// It must stream directly from provider without inheriting local-ch's windowID 77.
	ctx1, cancel1 := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel1()
	req1, _ := http.NewRequestWithContext(ctx1, "GET", client.base+"/v1/internal/cu/stream?channel=local-ch&computer="+hostRef+"&tier=mini", nil)
	req1.Header.Set("Cookie", pageCookie(client.s))
	resp1, err := http.DefaultClient.Do(req1)
	if err != nil || resp1.StatusCode != 200 {
		t.Fatalf("viewer1: err=%v resp=%v", err, resp1)
	}
	defer resp1.Body.Close()
	h1, p1 := readOneCUPacket(t, resp1.Body)
	if h1.Kind != "full" || len(p1) != 1 || h1.W != 480 {
		t.Fatalf("viewer1 first packet: %+v", h1)
	}
	rgb1 := decodePatchRGB(t, p1[0])
	if rgb1.R > rgb1.B {
		t.Fatalf("viewer1 got wrong local red seed frame instead of provider blue frame: %+v", rgb1)
	}

	// Viewer 2 opens the same linked host/tier -> shares 1 relay on client.
	ctx2, cancel2 := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel2()
	req2, _ := http.NewRequestWithContext(ctx2, "GET", client.base+"/v1/internal/cu/stream?computer="+hostRef+"&tier=mini", nil)
	req2.Header.Set("Cookie", pageCookie(client.s))
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil || resp2.StatusCode != 200 {
		t.Fatalf("viewer2: err=%v resp=%v", err, resp2)
	}
	defer resp2.Body.Close()
	h2, _ := readOneCUPacket(t, resp2.Body)
	if h2.Kind != "full" || h2.W != 480 {
		t.Fatalf("viewer2 late-join packet should be full: %+v", h2)
	}
	if got := client.s.cu.live.relayCount(); got != 1 {
		t.Fatalf("expected 1 shared relay for 2 viewers, got %d", got)
	}
	if got := provider.s.cu.host.ProducerCount(); got != 1 {
		t.Fatalf("expected 1 producer on provider, got %d", got)
	}

	// Patch propagates to both viewers.
	scr.setPatch(image.Rect(64, 64, 160, 128), color.RGBA{20, 220, 80, 255})
	provider.s.cu.host.NotifyProducers()
	waitPatch := func(rd io.Reader, name string) {
		t.Helper()
		for range 6 {
			hdr, _ := readOneCUPacket(t, rd)
			if hdr.Kind == "patch" {
				return
			}
		}
		t.Fatalf("%s did not receive dirty patch", name)
	}
	waitPatch(resp1.Body, "viewer1")
	waitPatch(resp2.Body, "viewer2")

	// Closing viewer 1 must keep viewer 2 alive.
	cancel1()
	_ = resp1.Body.Close()
	scr.setPatch(image.Rect(192, 64, 288, 128), color.RGBA{240, 220, 20, 255})
	provider.s.cu.host.NotifyProducers()
	waitPatch(resp2.Body, "viewer2-after-v1-close")

	// Closing viewer 2 tears down client relay and provider producer.
	cancel2()
	_ = resp2.Body.Close()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if client.s.cu.live.relayCount() == 0 && provider.s.cu.host.ProducerCount() == 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if client.s.cu.live.relayCount() != 0 || provider.s.cu.host.ProducerCount() != 0 {
		t.Fatalf("relay/producer leaked: relays=%d producers=%d", client.s.cu.live.relayCount(), provider.s.cu.host.ProducerCount())
	}

	// Cross-Link channel ID without explicit computer routes directly to provider.
	ctx3, cancel3 := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel3()
	farCh := node + "/ch-far"
	req3, _ := http.NewRequestWithContext(ctx3, "GET", client.base+"/v1/internal/cu/stream?channel="+farCh+"&tier=mini", nil)
	req3.Header.Set("Cookie", pageCookie(client.s))
	resp3, err := http.DefaultClient.Do(req3)
	if err != nil || resp3.StatusCode != 200 {
		t.Fatalf("far channel stream: err=%v resp=%v", err, resp3)
	}
	defer resp3.Body.Close()
	h3, p3 := readOneCUPacket(t, resp3.Body)
	if h3.Kind != "full" || len(p3) != 1 || h3.W != 480 {
		t.Fatalf("far channel first packet: %+v", h3)
	}
}

func TestCUPacketParserAndRelayOverflowResync(t *testing.T) {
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
	if len(got) != 2 || got[0].kind != "full" || got[1].kind != "patch" {
		t.Fatalf("unexpected parsed packets: %+v", got)
	}

	bad := make([]byte, 4)
	binary.BigEndian.PutUint32(bad, cuRelayMaxHeaderBytes+1)
	if _, perr := parser.push(bad); perr == nil {
		t.Fatal("expected invalid header length error")
	}

	// Verify relay sets deltaOverflow beyond cap and requests resync on late join.
	r := &cuRelay{
		subs:     map[*cuRelaySub]struct{}{},
		resyncCh: make(chan struct{}, 1),
	}
	r.broadcast(cuRelayPacket{kind: "full", wire: fullWire})
	for range cuRelayMaxDeltas + 1 {
		r.broadcast(cuRelayPacket{kind: "patch", wire: patchWire})
	}
	late := newCURelaySub()
	if !r.attach(late) {
		t.Fatal("attach failed")
	}
	select {
	case <-r.resyncCh:
	default:
		t.Fatal("expected resync signal when late viewer attaches after delta overflow")
	}
}

func TestCULiveStreamNeverSeedsMarkedSnapshotAcrossTiers(t *testing.T) {
	t.Parallel()
	img := image.NewRGBA(image.Rect(0, 0, 640, 400))
	draw.Draw(img, img.Bounds(), &image.Uniform{C: color.RGBA{20, 100, 230, 255}}, image.Point{}, draw.Src)
	scr := &liveTestScreen{img: img}
	l := startWith(t, func(s *Server, _ config.Config, _ string) {
		s.cu.host = cuhost.NewWith(func() (cu.Backend, error) { return scr, nil }, nil)
	})

	// Record channel activity via a real channel member session with a distinct red
	// marked screenshot (simulating an annotated agent shot). Preview streams must
	// record the channel state yet never emit the marked image.
	if err := l.s.ch.Create(store.Channel{ID: "ch-cu"}); err != nil {
		t.Fatal(err)
	}
	if _, err := l.s.ch.Join("ch-cu", "sess-cu", nil, "Agent", false); err != nil {
		t.Fatal(err)
	}
	red := image.NewRGBA(image.Rect(0, 0, 320, 200))
	draw.Draw(red, red.Bounds(), &image.Uniform{C: color.RGBA{240, 20, 20, 255}}, image.Point{}, draw.Src)
	var redBuf bytes.Buffer
	if err := jpeg.Encode(&redBuf, red, &jpeg.Options{Quality: 85}); err != nil {
		t.Fatal(err)
	}
	l.s.recordCUActivity(caller{session: "sess-cu"}, api.CURun{Script: "shot"}, place.At(place.Host, l.s.ownName()), api.CUResult{
		OK:           true,
		MarkedBase64: base64.StdEncoding.EncodeToString(redBuf.Bytes()),
	})
	st, ok := l.s.cu.live.channelSnapshot("ch-cu")
	if !ok || !st.Active || st.Seq != 1 || len(st.Actions) != 1 {
		t.Fatalf("expected recorded channel activity metadata, got ok=%v st=%+v", ok, st)
	}

	checkAllTiers := func(wantColor string, check func(color.RGBA) bool) {
		t.Helper()
		for _, tc := range []struct {
			tier  string
			wantW int
		}{
			{"mini", 480},
			{"large", 640},
			{"high", 640},
		} {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			req, _ := http.NewRequestWithContext(ctx, "GET", l.base+"/v1/internal/cu/stream?channel=ch-cu&tier="+tc.tier, nil)
			req.Header.Set("Cookie", pageCookie(l.s))
			resp, err := http.DefaultClient.Do(req)
			if err != nil || resp.StatusCode != 200 {
				cancel()
				t.Fatalf("tier=%s: err=%v resp=%v", tc.tier, err, resp)
			}
			hdr, patches := readOneCUPacket(t, resp.Body)
			cancel()
			_ = resp.Body.Close()
			if hdr.Kind != "full" || len(patches) != 1 || hdr.W != tc.wantW {
				t.Fatalf("tier=%s: unexpected first packet: %+v", tc.tier, hdr)
			}
			rgb := decodePatchRGB(t, patches[0])
			if !check(rgb) {
				t.Fatalf("tier=%s: expected %s live frame, got %+v", tc.tier, wantColor, rgb)
			}
		}
	}

	// All tiers (mini, large, high) must stream the same clean live blue screen.
	checkAllTiers("blue", func(c color.RGBA) bool { return c.B > 180 && c.R < 80 })

	// After the real screen changes to green, all tiers must reflect the same live green screen.
	scr.setPatch(image.Rect(0, 0, 640, 400), color.RGBA{20, 210, 80, 255})
	l.s.cu.host.NotifyProducers()
	checkAllTiers("green", func(c color.RGBA) bool { return c.G > 160 && c.R < 80 })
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
func (m *multiDisplayScreen) Input(cu.Window, bool) (cu.Input, error) {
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

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", l.base+"/v1/internal/cu/stream?channel=ch-vd&tier=large", nil)
	req.Header.Set("Cookie", pageCookie(l.s))
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("stream err=%v resp=%v", err, resp)
	}
	defer resp.Body.Close()
	hdr, patches := readOneCUPacket(t, resp.Body)
	if hdr.DisplayID != 42 || len(patches) != 1 {
		t.Fatalf("expected displayId=42 packet, got %+v", hdr)
	}
	rgb := decodePatchRGB(t, patches[0])
	if rgb.G < 160 || rgb.R > 80 {
		t.Fatalf("expected virtual display green frame, got %+v", rgb)
	}
}
