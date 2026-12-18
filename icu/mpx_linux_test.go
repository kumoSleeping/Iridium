//go:build linux

package icu

import (
	"os"
	"strings"
	"testing"

	"github.com/jezek/xgb"
	x "github.com/jezek/xgb/xproto"
)

func TestX11MPXCreateAndCleanup(t *testing.T) {
	if os.Getenv("DISPLAY") == "" {
		t.Skip("no DISPLAY set")
	}
	c, err := xgb.NewConn()
	if err != nil {
		t.Skipf("cannot open X11 display: %v", err)
	}
	defer c.Close()
	root := x.Setup(c).DefaultScreen(c).Root

	mpx, err := openXMPX(c, root)
	if err != nil {
		t.Skipf("MPX unavailable on this X server: %v", err)
	}
	if mpx.masterPtr == 0 || mpx.masterPtr == 2 || mpx.xtestPtr == 0 {
		t.Fatalf("unexpected MPX IDs: master=%d xtestPtr=%d xtestKbd=%d", mpx.masterPtr, mpx.xtestPtr, mpx.xtestKbd)
	}
	if err := mpx.move(120, 120); err != nil {
		t.Fatalf("mpx.move: %v", err)
	}
	if err := mpx.button(120, 120, 1, true); err != nil {
		t.Fatalf("mpx.button down: %v", err)
	}
	if err := mpx.button(120, 120, 1, false); err != nil {
		t.Fatalf("mpx.button up: %v", err)
	}

	mpx.Close()

	devs, err := mpx.queryDevices()
	if err != nil {
		t.Fatalf("queryDevices after Close: %v", err)
	}
	for _, d := range devs {
		if strings.HasPrefix(d.name, mpxMasterName+" ") {
			t.Fatalf("leftover MPX device after Close: id=%d name=%q", d.id, d.name)
		}
	}
}
