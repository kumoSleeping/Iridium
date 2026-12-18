package icu

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/coder/websocket"
)

func TestCDPTransparentCaptureAndInput(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 100, 60))
	img.Set(10, 10, color.RGBA{R: 200, G: 50, B: 80, A: 255})
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatal(err)
	}
	pngB64 := base64.StdEncoding.EncodeToString(pngBuf.Bytes())

	var mu sync.Mutex
	var methods []string
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/json/list":
			wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/devtools/page/1"
			_ = json.NewEncoder(w).Encode([]cdpTarget{{
				ID: "1", Type: "page", Title: "Demo Electron App", WebSocketDebuggerURL: wsURL,
			}})
		case "/devtools/page/1":
			conn, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			defer conn.Close(websocket.StatusNormalClosure, "")
			for {
				_, data, err := conn.Read(r.Context())
				if err != nil {
					return
				}
				var req struct {
					ID     int    `json:"id"`
					Method string `json:"method"`
				}
				if err := json.Unmarshal(data, &req); err != nil {
					return
				}
				mu.Lock()
				methods = append(methods, req.Method)
				mu.Unlock()
				var res any = map[string]any{}
				if req.Method == "Page.captureScreenshot" {
					res = map[string]any{"data": pngB64}
				}
				rep, _ := json.Marshal(map[string]any{"id": req.ID, "result": res})
				if err := conn.Write(r.Context(), websocket.MessageText, rep); err != nil {
					return
				}
			}
		}
	}))
	defer srv.Close()

	t.Setenv("ICU_CDP_URL", srv.URL)
	win := Window{ID: 42, PID: 999, App: "Electron", Title: "Demo Electron App", OriginX: 100, OriginY: 50, LogicalW: 100, LogicalH: 60}

	got, ok, err := cdpCaptureWindow(context.Background(), win)
	if err != nil || !ok || got.Bounds().Dx() != 100 {
		t.Fatalf("cdpCaptureWindow: ok=%v err=%v img=%v", ok, err, got)
	}

	in, ok := openCDPInput(context.Background(), win, nil)
	if !ok {
		t.Fatalf("openCDPInput failed")
	}
	defer in.Done()
	if err := in.Move(FloatPoint{X: 120, Y: 70}); err != nil {
		t.Fatalf("Move: %v", err)
	}
	if err := in.MouseButton(FloatPoint{X: 120, Y: 70}, ButtonLeft, true, 1); err != nil {
		t.Fatalf("MouseButton down: %v", err)
	}
	if err := in.MouseButton(FloatPoint{X: 120, Y: 70}, ButtonLeft, false, 1); err != nil {
		t.Fatalf("MouseButton up: %v", err)
	}
	if err := in.TypeText("hello 世界", false); err != nil {
		t.Fatalf("TypeText: %v", err)
	}
	if err := in.PressKey([]Modifier{ModCtrl}, "l"); err != nil {
		t.Fatalf("PressKey: %v", err)
	}
	if r, ok := in.(InputMethodReporter); !ok || r.LastInputMethod() != "cdp" {
		t.Fatalf("expected input_method cdp")
	}

	mu.Lock()
	defer mu.Unlock()
	if len(methods) < 6 {
		t.Fatalf("expected >=6 CDP calls, got %v", methods)
	}
}
