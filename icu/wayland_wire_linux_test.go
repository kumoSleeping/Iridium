//go:build linux

package icu

import (
	"encoding/binary"
	"io"
	"net"
	"path/filepath"
	"testing"
)

func TestWaylandTransientSeatProtocol(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "wayland-test")
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: sock, Net: "unix"})
	if err != nil {
		t.Fatalf("listen unix: %v", err)
	}
	defer ln.Close()

	var sawMove, sawBtn, sawFrame bool
	done := make(chan struct{})
	go func() {
		defer close(done)
		c, err := ln.AcceptUnix()
		if err != nil {
			return
		}
		defer c.Close()

		writeEv := func(obj uint32, op uint16, payload []byte) {
			buf := make([]byte, 8+len(payload))
			binary.LittleEndian.PutUint32(buf[0:4], obj)
			binary.LittleEndian.PutUint32(buf[4:8], uint32(len(buf))<<16|uint32(op))
			copy(buf[8:], payload)
			_, _ = c.Write(buf)
		}

		var regID, seatMgrID, vptrID uint32
		for {
			var hdr [8]byte
			if _, err := io.ReadFull(c, hdr[:]); err != nil {
				return
			}
			obj := binary.LittleEndian.Uint32(hdr[0:4])
			word := binary.LittleEndian.Uint32(hdr[4:8])
			sz := int(word >> 16)
			op := uint16(word & 0xffff)
			var payload []byte
			if sz > 8 {
				payload = make([]byte, sz-8)
				if _, err := io.ReadFull(c, payload); err != nil {
					return
				}
			}
			switch {
			case obj == wlDisplayID && op == wlDisplayGetRegistry:
				regID = binary.LittleEndian.Uint32(payload[0:4])
			case obj == wlDisplayID && op == wlDisplaySync:
				cbID := binary.LittleEndian.Uint32(payload[0:4])
				// Advertise both transient seat manager and virtual pointer manager.
				for i, name := range []string{"ext_transient_seat_manager_v1", "zwlr_virtual_pointer_manager_v1"} {
					var p []byte
					p = binary.LittleEndian.AppendUint32(p, uint32(i+10))
					p = wlAppendString(p, name)
					p = binary.LittleEndian.AppendUint32(p, 1)
					writeEv(regID, wlRegistryGlobal, p)
				}
				writeEv(cbID, wlCallbackDone, make([]byte, 4))
			case obj == regID && op == wlRegistryBind:
				gname := binary.LittleEndian.Uint32(payload[0:4])
				newID := binary.LittleEndian.Uint32(payload[len(payload)-4:])
				if gname == 10 {
					seatMgrID = newID
				}
			case obj == seatMgrID && op == wlTransientSeatCreate:
				seatHandle := binary.LittleEndian.Uint32(payload[0:4])
				var p [4]byte
				binary.LittleEndian.PutUint32(p[:], 99) // global name of transient wl_seat
				writeEv(seatHandle, wlTransientSeatEventReady, p[:])
			case op == wlVPtrCreate && len(payload) == 8 && vptrID == 0:
				vptrID = binary.LittleEndian.Uint32(payload[4:8])
			case obj == vptrID && op == wlVPtrMotionAbs:
				sawMove = true
			case obj == vptrID && op == wlVPtrButton:
				sawBtn = true
			case obj == vptrID && op == wlVPtrFrame:
				sawFrame = true
			}
		}
	}()

	ptr, err := openWLTransientPointer(sock, 1920, 1080)
	if err != nil {
		t.Fatalf("openWLTransientPointer: %v", err)
	}
	if err := ptr.MoveAbs(300, 400); err != nil {
		t.Fatalf("MoveAbs: %v", err)
	}
	if err := ptr.Button(ButtonLeft, true); err != nil {
		t.Fatalf("Button down: %v", err)
	}
	if err := ptr.Button(ButtonLeft, false); err != nil {
		t.Fatalf("Button up: %v", err)
	}
	_ = ptr.Close()
	<-done

	if !sawMove || !sawBtn || !sawFrame {
		t.Fatalf("expected move/btn/frame events, got move=%v btn=%v frame=%v", sawMove, sawBtn, sawFrame)
	}
}
