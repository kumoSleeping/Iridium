package files

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestServePDFAndSVGAndMediaPathCSP(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	s := New(Options{State: filepath.Join(dir, "state")})

	pdfPath := filepath.Join(dir, "doc.pdf")
	if err := os.WriteFile(pdfPath, []byte("%PDF-1.4\n%%EOF\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	s.ServeFile(w, httptest.NewRequest(http.MethodGet, "/files/doc.pdf", nil), pdfPath)
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "application/pdf" {
		t.Fatalf("pdf ServeFile: %d %q", w.Code, w.Header().Get("Content-Type"))
	}
	if csp := w.Header().Get("Content-Security-Policy"); strings.Contains(csp, "sandbox") || !strings.Contains(csp, "frame-ancestors 'self'") {
		t.Fatalf("pdf CSP should allow same-origin iframe viewer without sandbox: %q", csp)
	}
	if disp := w.Header().Get("Content-Disposition"); !strings.HasPrefix(disp, "inline") {
		t.Fatalf("pdf Content-Disposition: %q", disp)
	}

	svgPath := filepath.Join(dir, "icon.svg")
	if err := os.WriteFile(svgPath, []byte(`<svg xmlns="http://www.w3.org/2000/svg"></svg>`), 0o600); err != nil {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	s.ServeFile(w, httptest.NewRequest(http.MethodGet, "/files/icon.svg", nil), svgPath)
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "image/svg+xml" {
		t.Fatalf("svg ServeFile: %d %q", w.Code, w.Header().Get("Content-Type"))
	}
	if csp := w.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "sandbox") {
		t.Fatalf("svg CSP must keep sandbox: %q", csp)
	}

	// ServePathContent (file browser) allows inline PDF (pdfCSP), sandboxed SVG, and sandboxed video/audio.
	now := time.Now()
	cases := []struct {
		name     string
		query    string
		wantType string
		wantDisp string
		wantSand bool
	}{
		{"a.pdf", "", "application/pdf", "inline", false},
		{"a.pdf", "?download=1", "application/octet-stream", "attachment", true},
		{"a.svg", "", "image/svg+xml", "inline", true},
		{"clip.mp4", "", "video/mp4", "inline", true},
		{"song.mp3", "", "audio/mpeg", "inline", true},
		{"voice.m4a", "", "audio/mp4", "inline", true},
	}
	for _, tc := range cases {
		rec := httptest.NewRecorder()
		ServePathContent(rec, httptest.NewRequest(http.MethodGet, "/content"+tc.query, nil), tc.name, now, bytes.NewReader([]byte("dummy")))
		if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != tc.wantType {
			t.Errorf("%s%s: code=%d type=%q want %q", tc.name, tc.query, rec.Code, rec.Header().Get("Content-Type"), tc.wantType)
		}
		if !strings.HasPrefix(rec.Header().Get("Content-Disposition"), tc.wantDisp) {
			t.Errorf("%s%s: disp=%q want %q", tc.name, tc.query, rec.Header().Get("Content-Disposition"), tc.wantDisp)
		}
		hasSand := strings.Contains(rec.Header().Get("Content-Security-Policy"), "sandbox")
		if hasSand != tc.wantSand {
			t.Errorf("%s%s: csp=%q sandbox=%v want %v", tc.name, tc.query, rec.Header().Get("Content-Security-Policy"), hasSand, tc.wantSand)
		}
	}
}

func TestMediaPreviewCompressionAndVideoThumb(t *testing.T) {
	if !hasFFmpeg() {
		t.Skip("ffmpeg not installed")
	}
	dir := t.TempDir()
	state := filepath.Join(dir, "state")
	s := New(Options{State: state})

	// 1. Generate a noisy high-bitrate 1080p MP4 (> 512 KB) to verify strong video compression + poster thumb.
	videoPath := filepath.Join(dir, "big.mp4")
	cmd := exec.Command(ffmpegPath(),
		"-nostdin", "-y", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc2=size=1920x1080:rate=30:duration=2",
		"-f", "lavfi", "-i", "sine=frequency=440:duration=2",
		"-c:v", "libx264", "-preset", "ultrafast", "-crf", "14",
		"-c:a", "aac", "-b:a", "192k",
		videoPath,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("generate test video: %v (%s)", err, out)
	}
	vst, err := os.Stat(videoPath)
	if err != nil {
		t.Fatal(err)
	}
	if vst.Size() <= videoTranscodeMin {
		t.Fatalf("test video too small (%d bytes) to exercise transcode threshold", vst.Size())
	}

	vQuery := "?preview=media&v=" + strconv.FormatInt(vst.ModTime().UnixMilli(), 10)
	w := httptest.NewRecorder()
	s.ServeFile(w, httptest.NewRequest(http.MethodGet, "/files/big.mp4"+vQuery, nil), videoPath)
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "video/mp4" {
		t.Fatalf("video preview: %d %q", w.Code, w.Header().Get("Content-Type"))
	}
	if w.Body.Len() == 0 || int64(w.Body.Len()) >= vst.Size()/2 {
		t.Fatalf("expected strong video compression (<50%% of %d), got %d bytes", vst.Size(), w.Body.Len())
	}
	if !strings.Contains(w.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("versioned media preview should be immutable: %q", w.Header().Get("Cache-Control"))
	}

	// Range request hits cached compressed file cleanly.
	wr := httptest.NewRecorder()
	rreq := httptest.NewRequest(http.MethodGet, "/files/big.mp4"+vQuery, nil)
	rreq.Header.Set("Range", "bytes=0-1023")
	s.ServeFile(wr, rreq, videoPath)
	if wr.Code != http.StatusPartialContent || wr.Body.Len() != 1024 {
		t.Fatalf("video preview range: %d len=%d", wr.Code, wr.Body.Len())
	}

	// Download always returns the original lossless bytes.
	wd := httptest.NewRecorder()
	s.ServeFile(wd, httptest.NewRequest(http.MethodGet, "/files/big.mp4?download", nil), videoPath)
	if wd.Code != http.StatusOK || int64(wd.Body.Len()) != vst.Size() {
		t.Fatalf("video download: %d len=%d want %d", wd.Code, wd.Body.Len(), vst.Size())
	}

	// Video poster thumbnail returns a valid JPEG.
	wt := httptest.NewRecorder()
	s.Thumb(wt, httptest.NewRequest(http.MethodGet, "/files/big.mp4/thumb?size=512", nil), videoPath, 512)
	if wt.Code != http.StatusOK || wt.Header().Get("Content-Type") != "image/jpeg" || !bytes.HasPrefix(wt.Body.Bytes(), []byte{0xff, 0xd8}) {
		t.Fatalf("video thumb: %d %q len=%d", wt.Code, wt.Header().Get("Content-Type"), wt.Body.Len())
	}

	// 2. Generate an uncompressed WAV (~500 KB) and verify strong audio compression to M4A.
	wavPath := filepath.Join(dir, "voice.wav")
	acmd := exec.Command(ffmpegPath(),
		"-nostdin", "-y", "-loglevel", "error",
		"-f", "lavfi", "-i", "sine=frequency=523:duration=3",
		wavPath,
	)
	if out, err := acmd.CombinedOutput(); err != nil {
		t.Fatalf("generate test wav: %v (%s)", err, out)
	}
	ast, err := os.Stat(wavPath)
	if err != nil {
		t.Fatal(err)
	}
	wa := httptest.NewRecorder()
	s.ServeFile(wa, httptest.NewRequest(http.MethodGet, "/files/voice.wav?preview=media", nil), wavPath)
	if wa.Code != http.StatusOK || wa.Header().Get("Content-Type") != "audio/mp4" {
		t.Fatalf("audio preview: %d %q", wa.Code, wa.Header().Get("Content-Type"))
	}
	if wa.Body.Len() == 0 || int64(wa.Body.Len()) >= ast.Size()/4 {
		t.Fatalf("expected strong audio compression (<25%% of %d), got %d bytes", ast.Size(), wa.Body.Len())
	}
}
