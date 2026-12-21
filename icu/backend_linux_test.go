//go:build linux

package icu

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/jezek/xgb"
	x "github.com/jezek/xgb/xproto"
)

// A VNC display can advertise a different depth and stride than the client.
// The image must still have the same pixels at the same click coordinates.
func TestX11WindowPixels(t *testing.T) {
	for _, tc := range []struct {
		name       string
		rgb        [3]uint32
		bpp, order byte
		raw        []byte
	}{
		{"RGB565 with row padding", [3]uint32{0xf800, 0x7e0, 31}, 16, x.ImageOrderLSBFirst, []byte{0, 248, 12, 13, 31, 0, 14, 15}},
		{"BGRX", [3]uint32{0xff0000, 0xff00, 0xff}, 32, x.ImageOrderLSBFirst, []byte{0, 0, 255, 23, 255, 0, 0, 25}},
		{"big endian RGB", [3]uint32{0xff0000, 0xff00, 0xff}, 24, x.ImageOrderMSBFirst, []byte{255, 0, 0, 21, 0, 0, 255, 25}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := x.Format{BitsPerPixel: tc.bpp, ScanlinePad: 32}
			v := x.VisualInfo{Class: x.VisualClassTrueColor, RedMask: tc.rgb[0], GreenMask: tc.rgb[1], BlueMask: tc.rgb[2]}
			got, err := decodeXImage(tc.raw, 1, 2, f, v, tc.order)
			if err != nil {
				t.Fatal(err)
			}
			if got := got.RGBAAt(0, 0); got != (color.RGBA{R: 255, A: 255}) {
				t.Fatalf("pixel(0,0) = %+v, want red", got)
			}
			if got := got.RGBAAt(0, 1); got != (color.RGBA{B: 255, A: 255}) {
				t.Fatalf("pixel(0,1) = %+v, want blue", got)
			}
		})
	}
}

func TestSameX11ClientAndCompositePopup(t *testing.T) {
	const mask = uint32(0x001fffff)
	if !sameX11Client(0x02400001, 0x0240009a, mask) {
		t.Fatal("expected windows from same X11 client base to match")
	}
	if sameX11Client(0x02400001, 0x02600001, mask) {
		t.Fatal("expected windows from different X11 client bases not to match")
	}

	dst := image.NewRGBA(image.Rect(0, 0, 100, 80))
	for i := 0; i < len(dst.Pix); i += 4 {
		dst.Pix[i+2] = 255 // solid blue parent
		dst.Pix[i+3] = 255
	}
	popup := image.NewRGBA(image.Rect(0, 0, 40, 50))
	for i := 0; i < len(popup.Pix); i += 4 {
		popup.Pix[i+0] = 255 // solid red popup
		popup.Pix[i+3] = 255
	}

	if !compositePopupImage(dst, 100, 200, popup, 170, 250) {
		t.Fatal("expected overlapping popup to composite")
	}
	if got := dst.RGBAAt(10, 10); got != (color.RGBA{B: 255, A: 255}) {
		t.Fatalf("untouched parent pixel = %+v, want blue", got)
	}
	if got := dst.RGBAAt(80, 60); got != (color.RGBA{R: 255, A: 255}) {
		t.Fatalf("overlaid popup pixel = %+v, want red", got)
	}
}

func TestX11PopupOverlayAndIsolatedClick(t *testing.T) {
	xvfbPath, err := exec.LookPath("Xvfb")
	if err != nil {
		t.Skip("Xvfb not installed")
	}
	slot := -1
	for n := 61; n <= 97; n++ {
		if _, err := os.Stat(fmt.Sprintf("/tmp/.X%d-lock", n)); os.IsNotExist(err) {
			if _, err := os.Stat(fmt.Sprintf("/tmp/.X11-unix/X%d", n)); os.IsNotExist(err) {
				slot = n
				break
			}
		}
	}
	if slot < 0 {
		t.Skip("no free Xvfb display slot")
	}
	testDisp := fmt.Sprintf(":%d", slot)
	cmd := exec.Command(xvfbPath, testDisp, "-screen", "0", "800x600x24", "-nolisten", "tcp", "+extension", "Composite")
	if err := cmd.Start(); err != nil {
		t.Skipf("start Xvfb: %v", err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	})

	var clientConn *xgb.Conn
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if c, err := xgb.NewConnDisplay(testDisp); err == nil {
			clientConn = c
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if clientConn == nil {
		t.Skipf("Xvfb %s did not become ready", testDisp)
	}
	defer clientConn.Close()

	t.Setenv("DISPLAY", testDisp)
	t.Setenv("XAUTHORITY", "")
	t.Setenv("WAYLAND_DISPLAY", "")

	sc := x.Setup(clientConn).DefaultScreen(clientConn)
	root := sc.Root

	parentID, err := x.NewWindowId(clientConn)
	if err != nil {
		t.Fatal(err)
	}
	if err := x.CreateWindowChecked(
		clientConn, sc.RootDepth, parentID, root,
		100, 120, 240, 180, 0,
		x.WindowClassInputOutput, sc.RootVisual,
		x.CwBackPixel|x.CwEventMask,
		[]uint32{0x0000ff, x.EventMaskExposure},
	).Check(); err != nil {
		t.Fatal(err)
	}
	_ = x.ChangePropertyChecked(clientConn, x.PropModeReplace, parentID, x.AtomWmName, x.AtomString, 8, uint32(len("PopupHost")), []byte("PopupHost")).Check()
	if err := x.MapWindowChecked(clientConn, parentID).Check(); err != nil {
		t.Fatal(err)
	}

	popupID, err := x.NewWindowId(clientConn)
	if err != nil {
		t.Fatal(err)
	}
	if err := x.CreateWindowChecked(
		clientConn, sc.RootDepth, popupID, root,
		160, 170, 90, 70, 0,
		x.WindowClassInputOutput, sc.RootVisual,
		x.CwBackPixel|x.CwOverrideRedirect|x.CwEventMask,
		[]uint32{0xff0000, 1, x.EventMaskExposure},
	).Check(); err != nil {
		t.Fatal(err)
	}
	if err := x.MapWindowChecked(clientConn, popupID).Check(); err != nil {
		t.Fatal(err)
	}

	// Park Virtual core pointer at (25, 35) to verify 0px movement.
	if err := x.WarpPointerChecked(clientConn, x.WindowNone, root, 0, 0, 0, 0, 25, 35).Check(); err != nil {
		t.Fatal(err)
	}

	nb, err := NewNativeBackend()
	if err != nil {
		t.Fatal(err)
	}
	xb := nb.(*xDesktop)
	defer xb.Close()

	winMeta, err := xb.window(parentID)
	if err != nil {
		t.Fatal(err)
	}
	img, err := xb.CaptureWindow(context.Background(), winMeta)
	if err != nil {
		t.Fatal(err)
	}
	rgba := img.(*image.RGBA)
	if got := rgba.RGBAAt(10, 10); got.B < 200 || got.R > 20 {
		t.Fatalf("parent region pixel = %+v, want blue", got)
	}
	if got := rgba.RGBAAt(80, 70); got.R < 200 || got.B > 20 {
		t.Fatalf("override-redirect popup pixel was not overlaid onto CaptureWindow: got %+v, want red", got)
	}

	in, err := xb.Input(winMeta, false)
	if err != nil {
		t.Fatal(err)
	}
	clickPt := FloatPoint{X: 190, Y: 195}
	if err := in.MouseButton(clickPt, ButtonLeft, true, 1); err != nil {
		t.Fatal(err)
	}
	if err := in.MouseButton(clickPt, ButtonLeft, false, 1); err != nil {
		t.Fatal(err)
	}
	if got := in.(*xInput).LastInputMethod(); got != "mpx_xtest" {
		t.Fatalf("LastInputMethod = %q, want mpx_xtest", got)
	}

	coreNow, err := x.QueryPointer(clientConn, root).Reply()
	if err != nil {
		t.Fatal(err)
	}
	if coreNow.RootX != 25 || coreNow.RootY != 35 {
		t.Fatalf("Virtual core pointer moved from (25,35) to (%d,%d)", coreNow.RootX, coreNow.RootY)
	}

	xin := in.(*xInput)
	if got := xin.popupWindowAt(190, 195); got != popupID {
		t.Fatalf("popupWindowAt(190,195) = %d, want popupID %d", got, popupID)
	}
	if w, lx, ly, err := xin.at(190, 195); err != nil || w != popupID || lx != 30 || ly != 25 {
		t.Fatalf("xin.at(190,195) = (win=%d, %d, %d, %v), want (win=%d, 30, 25, nil)", w, lx, ly, err, popupID)
	}
}
