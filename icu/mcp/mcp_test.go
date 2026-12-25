package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"strings"
	"testing"

	"github.com/kumoSleeping/iridium/icu"
)

type fakeBackend struct{ img image.Image }

func (f fakeBackend) Permissions() icu.Permissions {
	return icu.Permissions{ScreenRecording: true, Accessibility: true}
}

func (f fakeBackend) Displays() ([]icu.Display, error) {
	b := f.img.Bounds()
	return []icu.Display{{Main: true, LogicalW: float64(b.Dx()), LogicalH: float64(b.Dy()), PixelW: b.Dx(), PixelH: b.Dy(), Scale: 1}}, nil
}

func (f fakeBackend) Capture(context.Context, icu.Display) (image.Image, error) { return f.img, nil }
func (f fakeBackend) Input(icu.Window, *icu.Cursor) (icu.Input, error)          { return nil, nil }

func TestMCPServeInitListAndShot(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 120, 80))
	for y := 10; y < 30; y++ {
		for x := 10; x < 50; x++ {
			img.Set(x, y, color.RGBA{R: 40, G: 120, B: 220, A: 255})
		}
	}
	srv := &Server{
		Open:       func() (icu.Backend, error) { return fakeBackend{img: img}, nil },
		SessionDir: t.TempDir(),
		Version:    "test",
	}
	in := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05"}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"icu","arguments":{"script":"shot"}}}`,
	}, "\n") + "\n"
	var out bytes.Buffer
	if err := srv.Serve(context.Background(), strings.NewReader(in), &out); err != nil {
		t.Fatalf("Serve: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected 3 responses, got %d: %s", len(lines), out.String())
	}
	var shotResp struct {
		Result struct {
			IsError bool `json:"isError"`
			Content []struct {
				Type     string `json:"type"`
				Text     string `json:"text"`
				MimeType string `json:"mimeType"`
				Data     string `json:"data"`
			} `json:"content"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[2]), &shotResp); err != nil {
		t.Fatalf("unmarshal shot response: %v", err)
	}
	if shotResp.Result.IsError {
		t.Fatalf("shot failed: %+v", shotResp.Result)
	}
	var sawText, sawImage bool
	for _, c := range shotResp.Result.Content {
		if c.Type == "text" && c.Text != "" {
			sawText = true
		}
		if c.Type == "image" && c.Data != "" && strings.HasPrefix(c.MimeType, "image/") {
			sawImage = true
		}
	}
	if !sawText || !sawImage {
		t.Fatalf("expected text+image blocks, got %+v", shotResp.Result.Content)
	}
}
