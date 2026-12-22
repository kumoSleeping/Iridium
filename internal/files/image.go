package files

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/gif" // registers the GIF decoder
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp" // registers the WebP decoder

	"github.com/kumoSleeping/iridium/internal/agent"
)

const (
	ThumbSide = 1024 // a thumbnail's longest side, by default
	// maxPixels bounds what a decode may take: about 400 MB of RGBA.
	maxPixels = 100_000_000
	// Small images already within the side are served as they are.
	thumbAsIs = 512 << 10
	// What Claude takes (the Messages API): at most 5 MB an image, base64, and 8000 px a side;
	// past 1568 px it scales the image down itself. Copies are made at that.
	claudeMaxBytes = 5 << 20 * 3 / 4
	claudeMaxSide  = 8000
	claudeSide     = 1568
)

type thumbResult struct {
	path string
	typ  string
}

type thumbFlightCall struct {
	done chan struct{}
	res  thumbResult
	err  error
}

type thumbSingleflight struct {
	mu    sync.Mutex
	calls map[string]*thumbFlightCall
}

func (g *thumbSingleflight) Do(key string, fn func() (thumbResult, error)) (thumbResult, error) {
	g.mu.Lock()
	if g.calls == nil {
		g.calls = make(map[string]*thumbFlightCall)
	}
	if c, ok := g.calls[key]; ok {
		g.mu.Unlock()
		<-c.done
		return c.res, c.err
	}
	c := &thumbFlightCall{done: make(chan struct{})}
	g.calls[key] = c
	g.mu.Unlock()

	defer func() {
		g.mu.Lock()
		delete(g.calls, key)
		g.mu.Unlock()
		close(c.done)
	}()
	c.res, c.err = fn()
	return c.res, c.err
}

// Thumb serves the thumbnail of the image at path (checked by the caller), its longest side at
// most side: made once, kept in the state directory by path, size, modification time and side.
// An SVG is served as it is, under the sandbox CSP. Asked for under the file's modification time
// (?v=, ms since the epoch, as its FileRef has it), the answer is kept for good: the file changed
// is another address.
func (s *Service) Thumb(w http.ResponseWriter, r *http.Request, path string, side int) {
	st, err := os.Stat(path)
	if err != nil {
		code := http.StatusInternalServerError
		if os.IsNotExist(err) {
			code = http.StatusNotFound
		}
		http.Error(w, err.Error(), code)
		return
	}
	if r.URL.Query().Get("v") == strconv.FormatInt(st.ModTime().UnixMilli(), 10) {
		r = r.WithContext(context.WithValue(r.Context(), keptKey{}, true))
	}
	typ := typeByName(path)
	if typ == "" {
		if dir := s.thumbsDir(); dir != "" {
			if out, otyp, ok := lookupCachedThumb(dir, path, st, side); ok {
				s.serve(w, r, out, otyp, false)
				return
			}
		}
		typ = sniff(path)
	}
	if baseType(typ) == "image/svg+xml" {
		s.serve(w, r, path, typ, false)
		return
	}
	if strings.HasPrefix(baseType(typ), "video/") {
		out, err := s.videoThumbFile(r.Context(), path, side)
		if err != nil {
			code := http.StatusInternalServerError
			if err == ErrNotImage {
				code = http.StatusUnsupportedMediaType
			}
			http.Error(w, err.Error(), code)
			return
		}
		s.serve(w, r, out, "image/jpeg", false)
		return
	}
	out, otyp, err := s.thumbFileInfo(path, st, side)
	if err != nil {
		code := http.StatusInternalServerError
		if err == ErrNotImage {
			code = http.StatusUnsupportedMediaType
		}
		http.Error(w, err.Error(), code)
		return
	}
	s.serve(w, r, out, otyp, false)
}

func (s *Service) thumbsDir() string {
	if s.o.ThumbsDir != nil {
		return s.o.ThumbsDir()
	}
	return filepath.Join(s.o.State, "thumbs")
}

func thumbCacheBase(dir, path string, st os.FileInfo, side int, made string) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%d\x00%d\x00%d%s", path, st.Size(), st.ModTime().UnixNano(), side, made)))
	return filepath.Join(dir, hex.EncodeToString(sum[:16]))
}

func cachedThumbAt(base string) (string, string, bool) {
	for _, ext := range []string{".jpg", ".png"} {
		if fi, err := os.Lstat(base + ext); err == nil && fi.Mode().IsRegular() {
			if ext == ".jpg" {
				return base + ext, "image/jpeg", true
			}
			return base + ext, "image/png", true
		}
	}
	return "", "", false
}

func lookupCachedThumb(dir, path string, st os.FileInfo, side int) (string, string, bool) {
	// A WebP's kept ones made before its tones were read aright (webpTones) are not used again.
	if strings.EqualFold(filepath.Ext(path), ".webp") {
		return cachedThumbAt(thumbCacheBase(dir, path, st, side, "\x00tones"))
	}
	if p, typ, ok := cachedThumbAt(thumbCacheBase(dir, path, st, side, "")); ok {
		return p, typ, true
	}
	return cachedThumbAt(thumbCacheBase(dir, path, st, side, "\x00tones"))
}

func (s *Service) thumbFile(path string, side int) (string, string, error) {
	st, err := os.Stat(path)
	if err != nil {
		return "", "", err
	}
	return s.thumbFileInfo(path, st, side)
}

func (s *Service) thumbFileInfo(path string, st os.FileInfo, side int) (string, string, error) {
	dir := s.thumbsDir()
	if dir == "" {
		return "", "", errors.New("invalid thumbnail cache directory")
	}
	// Fast path: check cached thumbnail on disk before opening or decoding the source file.
	if out, typ, ok := lookupCachedThumb(dir, path, st, side); ok {
		return out, typ, nil
	}
	if typeByName(path) == "" && baseType(sniff(path)) == "image/svg+xml" {
		return path, "image/svg+xml", nil
	}
	flightKey := fmt.Sprintf("%s\x00%s\x00%d\x00%d\x00%d", dir, path, st.Size(), st.ModTime().UnixNano(), side)
	res, err := s.thumbFlight.Do(flightKey, func() (thumbResult, error) {
		if out, typ, ok := lookupCachedThumb(dir, path, st, side); ok {
			return thumbResult{out, typ}, nil
		}
		f, err := os.Open(path)
		if err != nil {
			return thumbResult{}, err
		}
		defer f.Close()
		cfg, format, ok := checkedImage(f)
		if !ok {
			return thumbResult{}, ErrNotImage
		}
		if max(cfg.Width, cfg.Height) <= side && st.Size() <= thumbAsIs {
			return thumbResult{path, "image/" + format}, nil
		}
		made := ""
		if format == "webp" {
			made = "\x00tones"
		}
		base := thumbCacheBase(dir, path, st, side, made)
		if out, typ, ok := cachedThumbAt(base); ok {
			return thumbResult{out, typ}, nil
		}
		img, err := scaled(f, format, side)
		if err != nil {
			return thumbResult{}, err
		}
		var buf bytes.Buffer
		ext, typ := ".png", "image/png"
		if img.Opaque() {
			ext, typ = ".jpg", "image/jpeg"
			err = jpeg.Encode(&buf, img, &jpeg.Options{Quality: 82})
		} else {
			err = png.Encode(&buf, img)
		}
		if err != nil {
			return thumbResult{}, err
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return thumbResult{}, err
		}
		tmp, err := os.CreateTemp(dir, ".thumb-*")
		if err != nil {
			return thumbResult{}, err
		}
		_, err = tmp.Write(buf.Bytes())
		if cerr := tmp.Close(); err == nil {
			err = cerr
		}
		if err == nil {
			err = os.Rename(tmp.Name(), base+ext)
		}
		if err != nil {
			os.Remove(tmp.Name())
			return thumbResult{}, err
		}
		return thumbResult{base + ext, typ}, nil
	})
	if err != nil {
		return "", "", err
	}
	return res.path, res.typ, nil
}

// Check dimensions before allocating storage for file bytes or decoded pixels.
func checkedImage(f *os.File) (image.Config, string, bool) {
	cfg, format, err := image.DecodeConfig(f)
	ok := err == nil && (format == "png" || format == "jpeg" || format == "gif" || format == "webp") &&
		cfg.Width > 0 && cfg.Height > 0 && cfg.Width <= maxPixels/cfg.Height
	return cfg, format, ok
}

// scaled decodes the first frame directly from the file, turns it upright by
// its EXIF orientation and scales it to fit side (never up).
func scaled(f *os.File, format string, side int) (*image.RGBA, error) {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	src, _, err := image.Decode(f)
	if err != nil {
		return nil, ErrNotImage
	}
	src = webpTones(src, format)
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if l := max(w, h); l > side {
		w, h = max(1, w*side/l), max(1, h*side/l)
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, b, draw.Src, nil)
	if format == "jpeg" {
		dst = orient(dst, jpegOrientation(f))
	}
	return dst, nil
}

// ForAgent returns the original image if it fits the shared limits, scaling it
// down otherwise. Unsupported or undecodable files go by path only.
func ForAgent(path string) (agent.Image, bool) {
	f, err := os.Open(path)
	if err != nil {
		return agent.Image{}, false
	}
	defer f.Close()
	cfg, format, ok := checkedImage(f)
	if !ok {
		return agent.Image{}, false
	}
	st, err := f.Stat()
	if err != nil {
		return agent.Image{}, false
	}
	if st.Size() <= claudeMaxBytes && max(cfg.Width, cfg.Height) <= claudeMaxSide {
		data := make([]byte, st.Size())
		if _, err := f.ReadAt(data, 0); err != nil {
			return agent.Image{}, false
		}
		return agent.Image{MediaType: "image/" + format, Data: data}, true
	}
	img, err := scaled(f, format, claudeSide)
	if err != nil {
		return agent.Image{}, false
	}
	var buf bytes.Buffer
	if !img.Opaque() && png.Encode(&buf, img) == nil && buf.Len() <= claudeMaxBytes {
		return agent.Image{MediaType: "image/png", Data: buf.Bytes()}, true
	}
	// JPEG has no alpha: on white.
	flat := image.NewRGBA(img.Bounds())
	draw.Draw(flat, flat.Bounds(), &image.Uniform{color.White}, image.Point{}, draw.Src)
	draw.Draw(flat, flat.Bounds(), img, image.Point{}, draw.Over)
	buf.Reset()
	if jpeg.Encode(&buf, flat, &jpeg.Options{Quality: 85}) != nil || buf.Len() > claudeMaxBytes {
		return agent.Image{}, false
	}
	return agent.Image{MediaType: "image/jpeg", Data: buf.Bytes()}, true
}

// orient applies an EXIF orientation (1–8).
func orient(src *image.RGBA, o int) *image.RGBA {
	if o < 2 || o > 8 {
		return src
	}
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	dw, dh := w, h
	if o >= 5 {
		dw, dh = h, w
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for y := 0; y < dh; y++ {
		for x := 0; x < dw; x++ {
			var sx, sy int
			switch o {
			case 2:
				sx, sy = w-1-x, y
			case 3:
				sx, sy = w-1-x, h-1-y
			case 4:
				sx, sy = x, h-1-y
			case 5:
				sx, sy = y, x
			case 6: // rotate 90° clockwise
				sx, sy = y, h-1-x
			case 7:
				sx, sy = w-1-y, h-1-x
			case 8: // rotate 90° counter-clockwise
				sx, sy = w-1-y, x
			}
			dst.SetRGBA(x, y, src.RGBAAt(sx, sy))
		}
	}
	return dst
}

// imageSize is the size of the image at path as its header says, upright (a JPEG's EXIF
// orientation 5–8 turns it a quarter); 0, 0 when it does not tell. It reads the head of the file,
// not the whole.
func imageSize(path string) (int, int) {
	f, err := os.Open(path)
	if err != nil {
		return 0, 0
	}
	defer f.Close()
	cfg, format, err := image.DecodeConfig(f)
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return 0, 0
	}
	if format == "jpeg" && jpegOrientation(f) >= 5 {
		return cfg.Height, cfg.Width
	}
	return cfg.Width, cfg.Height
}

// jpegOrientation is a JPEG's EXIF orientation tag; 1 when there is none.
func jpegOrientation(src io.ReaderAt) int {
	var header [4]byte
	if _, err := src.ReadAt(header[:2], 0); err != nil || header[0] != 0xFF || header[1] != 0xD8 {
		return 1
	}
	for off := int64(2); ; {
		if _, err := src.ReadAt(header[:], off); err != nil || header[0] != 0xFF || header[1] == 0xDA || header[1] == 0xD9 {
			return 1
		}
		size := int(binary.BigEndian.Uint16(header[2:]))
		if size < 2 {
			return 1
		}
		start := off + 4
		off += int64(2 + size)
		if header[1] != 0xE1 || size <= 16 {
			continue
		}
		seg := make([]byte, size-2)
		if _, err := src.ReadAt(seg, start); err != nil {
			return 1
		}
		if string(seg[:6]) == "Exif\x00\x00" {
			t := seg[6:]
			var bo binary.ByteOrder = binary.BigEndian
			if string(t[:2]) == "II" {
				bo = binary.LittleEndian
			}
			ifd := int(bo.Uint32(t[4:]))
			if ifd < 8 || ifd > len(t)-2 {
				return 1
			}
			for k, n := 0, int(bo.Uint16(t[ifd:])); k < n; k++ {
				e := ifd + 2 + 12*k
				if e+12 > len(t) {
					return 1
				}
				if bo.Uint16(t[e:]) == 0x0112 {
					if v := int(bo.Uint16(t[e+8:])); v >= 1 && v <= 8 {
						return v
					}
					return 1
				}
			}
			return 1
		}
	}
}

func hexToBase64(h string) (string, error) {
	b, err := hex.DecodeString(h)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(b), nil
}

// webpTones gives a lossy WebP its own tones: its luma and chroma are of the narrow range (16 to
// 235, 16 to 240; BT.601), and the decoder hands them over as an image.YCbCr, which Go reads as
// of the whole range: white came out 235, black 16, a screenshot greyer than it is (kumo,
// 2026-11-25). Any other image is given back as it is.
func webpTones(img image.Image, format string) image.Image {
	if format != "webp" {
		return img
	}
	var y *image.YCbCr
	var alpha []uint8
	var astride int
	switch v := img.(type) {
	case *image.YCbCr:
		y = v
	case *image.NYCbCrA:
		y, alpha, astride = &v.YCbCr, v.A, v.AStride
	default:
		return img
	}
	b := y.Rect
	out := image.NewNRGBA(b)
	clamp := func(v int32) uint8 {
		if v < 0 {
			return 0
		}
		if v > 255 {
			return 255
		}
		return uint8(v)
	}
	for py := b.Min.Y; py < b.Max.Y; py++ {
		for px := b.Min.X; px < b.Max.X; px++ {
			yy := (int32(y.Y[y.YOffset(px, py)]) - 16) * 76309
			ci := y.COffset(px, py)
			cb, cr := int32(y.Cb[ci])-128, int32(y.Cr[ci])-128
			o := out.PixOffset(px, py)
			out.Pix[o] = clamp((yy + 104597*cr + 1<<15) >> 16)
			out.Pix[o+1] = clamp((yy - 25675*cb - 53279*cr + 1<<15) >> 16)
			out.Pix[o+2] = clamp((yy + 132201*cb + 1<<15) >> 16)
			out.Pix[o+3] = 255
			if alpha != nil {
				out.Pix[o+3] = alpha[(py-b.Min.Y)*astride+(px-b.Min.X)]
			}
		}
	}
	return out
}
