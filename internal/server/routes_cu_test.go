package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/draw"
	"math/rand"
	"net/http"
	"runtime"
	"strings"
	"testing"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/config"
	cu "github.com/kumoSleeping/iridium/icu"
	"github.com/kumoSleeping/iridium/internal/place"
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
		s.cu.open, s.cu.ready = func() (cu.Backend, error) { return cuScreen{img: img}, nil }, nil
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
	r.b.s.cu.open, r.b.s.cu.ready = func() (cu.Backend, error) { return cuScreen{}, nil }, nil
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
