package cli

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kumoSleeping/iridium/internal/api"
	cu "github.com/kumoSleeping/iridium/icu"
	"github.com/kumoSleeping/iridium/internal/passthrough"
)

func toolWorkspace(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("TMPDIR", dir)
	t.Setenv("IRIDIUM_SESSION", "test")
	t.Setenv("IRIDIUM_URL", "")
	t.Setenv("DSH_IRIDIUM_URL", "")
}

func testPNGBytes(t *testing.T) []byte {
	t.Helper()
	src := image.NewRGBA(image.Rect(0, 0, 16, 12))
	red := color.RGBA{255, 0, 0, 255}
	for y := 0; y < 12; y++ {
		for x := 0; x < 16; x++ {
			src.SetRGBA(x, y, red)
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, src); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// icu tool returns compressed screenshot by default and skips it when NoImage is true.
func TestICUToolImageAndNoImage(t *testing.T) {
	pngB64 := base64.StdEncoding.EncodeToString(testPNGBytes(t))
	call := func(req api.CURun) (api.CUResult, error) {
		if req.Computer != "host@mac" || req.Script != "shot --window 42" {
			t.Fatalf("unexpected CURun: %+v", req)
		}
		return api.CUResult{OK: true, Text: "completed=1/1", MarkedBase64: pngB64, MIME: "image/png", OutW: 16, OutH: 12}, nil
	}

	res, err := runICUWith(passthrough.Request{Op: passthrough.ToolICU, Computer: "host@mac", Script: "shot --window 42"}, call)
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != "completed=1/1" || res.Image == "" {
		t.Fatalf("expected text and image: %+v", res)
	}
	if res.MIME != "image/webp" && res.MIME != "image/jpeg" {
		t.Fatalf("expected compressed webp/jpeg, got %q", res.MIME)
	}

	resNoImg, err := runICUWith(passthrough.Request{Op: passthrough.ToolICU, Computer: "host@mac", Script: "shot --window 42", NoImage: true}, call)
	if err != nil {
		t.Fatal(err)
	}
	if resNoImg.Text != "completed=1/1" || resNoImg.Image != "" {
		t.Fatalf("expected text only with NoImage: %+v", resNoImg)
	}
}

// see tool returns compressed images (and supports crop on a single image).
func TestSeeToolAndCrop(t *testing.T) {
	raw := testPNGBytes(t)
	load := func(p string) ([]byte, error) { return raw, nil }

	res, err := runSeeTool(passthrough.Request{Op: passthrough.ToolSee, Paths: []string{"a.png"}, Crop: "2,2,8,6"}, load)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Content) != 2 || res.Content[0].Type != "text" || res.Content[1].Type != "image" {
		t.Fatalf("unexpected content: %+v", res.Content)
	}
	if !strings.Contains(*res.Content[0].Text, "crop 2,2,8,6 from 16x12 -> 8x6") {
		t.Fatalf("unexpected summary: %q", *res.Content[0].Text)
	}
	if res.Content[1].MIME != "image/webp" && res.Content[1].MIME != "image/jpeg" {
		t.Fatalf("unexpected mime: %q", res.Content[1].MIME)
	}
	decoded, err := base64.StdEncoding.DecodeString(res.Content[1].Data)
	if err != nil || len(decoded) == 0 {
		t.Fatalf("invalid base64 image: %v", err)
	}

	// crop with multiple paths must be rejected.
	if _, err := runSeeTool(passthrough.Request{Op: passthrough.ToolSee, Paths: []string{"a.png", "b.png"}, Crop: "0,0,4,4"}, load); err == nil {
		t.Fatal("expected error for crop with multiple paths")
	}

	// out-of-bounds crop must be rejected.
	if _, err := runSeeTool(passthrough.Request{Op: passthrough.ToolSee, Paths: []string{"a.png"}, Crop: "100,100,4,4"}, load); err == nil {
		t.Fatal("expected error for out-of-bounds crop")
	}
}

// MCP server forwards session credentials cleanly for remote see and icu calls.
func TestMCPAtComputer(t *testing.T) {
	toolWorkspace(t)
	const credential = "irs_test"
	raw := testPNGBytes(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+credential || r.Header.Get(headerLocalLogin) != "" || r.Header.Get(headerSession) != "" {
			t.Error("wrong caller on", r.URL.Path)
			http.Error(w, "forbidden", 403)
			return
		}
		switch r.URL.Path {
		case "/v1/internal/files/tool":
			var req passthrough.FileRequest
			if json.NewDecoder(r.Body).Decode(&req) != nil || req.Path != "/@ir/host@mac/tmp/a.png" {
				t.Errorf("unexpected file request: %+v", req)
			}
			json.NewEncoder(w).Encode(passthrough.FileReply{Data: raw})
		case "/v1/internal/cu/run":
			var req api.CURun
			if json.NewDecoder(r.Body).Decode(&req) != nil || req.Computer != "host@mac" || req.Script != "shot" {
				t.Errorf("unexpected cu request: %+v", req)
			}
			json.NewEncoder(w).Encode(api.CUResult{OK: true, Text: "shot ok", MarkedBase64: base64.StdEncoding.EncodeToString(raw), MIME: "image/png"})
		default:
			t.Errorf("unexpected route: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	t.Setenv("IRIDIUM_URL", server.URL)
	t.Setenv("IRIDIUM_TOKEN", credential)

	in := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"see","arguments":{"paths":["/@ir/host@mac/tmp/a.png"]}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"icu","arguments":{"computer":"host@mac","script":"shot"}}}`,
	}, "\n") + "\n"
	var out bytes.Buffer
	if err := runFile([]string{"mcp"}, strings.NewReader(in), &out); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("got %d lines, want 2:\n%s", len(lines), out.String())
	}
	for i, line := range lines {
		var resp struct {
			Result struct {
				IsError bool                `json:"isError"`
				Content []passthrough.Block `json:"content"`
			} `json:"result"`
		}
		if err := json.Unmarshal([]byte(line), &resp); err != nil {
			t.Fatalf("line %d decode: %v", i, err)
		}
		if resp.Result.IsError || len(resp.Result.Content) < 2 || resp.Result.Content[1].Type != "image" {
			t.Fatalf("line %d unexpected result: %s", i, line)
		}
	}
}

// ir icu CLI prints text and saves screenshot when --save is given (never injects into a turn).
func TestICUCLISaveAndNoImage(t *testing.T) {
	pngB64 := base64.StdEncoding.EncodeToString(testPNGBytes(t))
	call := func(req api.CURun) (api.CUResult, error) {
		return api.CUResult{OK: true, Text: "completed=1/1", MarkedBase64: pngB64, MIME: "image/png", OutW: 16, OutH: 12}, nil
	}
	savePath := filepath.Join(t.TempDir(), "shot.png")
	o, err := parseICUArgs([]string{"--save", savePath, "host@mac", "shot", "--window", "42"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := runICUCLIWith(o, call, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "screenshot saved to "+savePath) {
		t.Fatalf("unexpected out: %q", out.String())
	}
	if _, err := os.Stat(savePath); err != nil {
		t.Fatalf("expected saved file: %v", err)
	}

	o2, err := parseICUArgs([]string{"--no-image", "host@mac", "shot"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := runICUCLIWith(o2, call, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "skipped (--no-image)") {
		t.Fatalf("unexpected out: %q", out.String())
	}
}

// ir see CLI inspects/crops/saves images locally without injecting into a turn.
func TestSeeCLICropAndSave(t *testing.T) {
	raw := testPNGBytes(t)
	crop, err := cu.ParseCrop("0,0,8,6")
	if err != nil {
		t.Fatal(err)
	}
	savePath := filepath.Join(t.TempDir(), "cropped.webp")
	var out bytes.Buffer
	err = runSeeCLIWith([]string{"pic.png"}, &crop, 1600, 82, savePath,
		func(p string) ([]byte, error) { return raw, nil },
		&out,
	)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "saved pic.png -> "+savePath) || !strings.Contains(out.String(), "16x12 -> 8x6") {
		t.Fatalf("unexpected stdout: %q", out.String())
	}
	if st, err := os.Stat(savePath); err != nil || st.Size() == 0 {
		t.Fatalf("expected saved cropped image: err=%v", err)
	}
}

// Under IRIDIUM_AGENT=agy, icu/see MCP calls steer images into the active turn and omit image
// blocks from the MCP response so agy sees pixels in 1 round without offloading.
func TestSteerImagesForAgy(t *testing.T) {
	rawB64 := base64.StdEncoding.EncodeToString(testPNGBytes(t))
	var got api.InjectImages
	injectOK := func(in api.InjectImages) (api.InjectImagesResult, error) {
		got = in
		return api.InjectImagesResult{OK: true, Injected: true}, nil
	}

	// icu result: steers screenshot and strips Image from MCP result.
	icuIn := passthrough.Result{Text: "completed=1/1", MIME: "image/webp", Image: "data:image/webp;base64," + rawB64}
	icuOut := steerImagesForAgy(passthrough.ToolICU, icuIn, injectOK)
	if got.Tag != passthrough.ToolICU || len(got.Images) != 1 || got.Images[0].MIME != "image/webp" {
		t.Fatalf("unexpected icu inject: %+v", got)
	}
	if icuOut.Image != "" || !strings.Contains(icuOut.Text, "screenshot attached to this turn") {
		t.Fatalf("expected text-only icu result after steer: %+v", icuOut)
	}

	// see result: steers multi-image Content blocks and leaves only text blocks.
	got = api.InjectImages{}
	seeIn := passthrough.Result{Content: []passthrough.Block{
		passthrough.TextBlock("a.png (16x12 webp, 1 KB)"),
		{Type: "image", MIME: "image/webp", Data: rawB64},
		{Type: "image", MIME: "image/png", Data: rawB64},
	}}
	seeOut := steerImagesForAgy(passthrough.ToolSee, seeIn, injectOK)
	if got.Tag != passthrough.ToolSee || len(got.Images) != 2 {
		t.Fatalf("unexpected see inject: %+v", got)
	}
	for _, b := range seeOut.Content {
		if b.Type == "image" {
			t.Fatalf("expected image blocks stripped after steer: %+v", seeOut.Content)
		}
	}

	// Fallback: if session is not running (Injected: false), keep original MCP image result intact.
	fallback := steerImagesForAgy(passthrough.ToolICU, icuIn, func(api.InjectImages) (api.InjectImagesResult, error) {
		return api.InjectImagesResult{OK: true, Injected: false}, nil
	})
	if fallback.Image != icuIn.Image {
		t.Fatalf("expected original image kept on fallback: %+v", fallback)
	}
}
