//go:build linux

package icu

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"time"
)

// Pure-Go Wayland wire client implementing just enough of wl_display,
// wl_registry, ext_transient_seat_manager_v1, ext_transient_seat_v1, and
// zwlr_virtual_pointer_manager_v1 / zwlr_virtual_pointer_v1 to drive an
// independent virtual cursor without touching the user's primary seat0.
type wlClient struct {
	conn    *net.UnixConn
	nextID  uint32
	globals map[string]wlGlobal
}

type wlGlobal struct {
	name    uint32
	version uint32
}

const (
	wlDisplayID uint32 = 1

	// wl_display requests
	wlDisplaySync        uint16 = 0
	wlDisplayGetRegistry uint16 = 1

	// wl_registry requests & events
	wlRegistryBind   uint16 = 0
	wlRegistryGlobal uint16 = 0

	// wl_callback events
	wlCallbackDone uint16 = 0

	// ext_transient_seat_manager_v1 requests
	wlTransientSeatCreate  uint16 = 0
	wlTransientSeatDestroy uint16 = 1

	// ext_transient_seat_v1 events
	wlTransientSeatEventReady  uint16 = 0
	wlTransientSeatEventDenied uint16 = 1

	// zwlr_virtual_pointer_manager_v1 requests
	wlVPtrCreate uint16 = 0

	// zwlr_virtual_pointer_v1 requests
	wlVPtrMotionAbs uint16 = 1
	wlVPtrButton    uint16 = 2
	wlVPtrAxis      uint16 = 3
	wlVPtrFrame     uint16 = 4
	wlVPtrDestroy   uint16 = 8

	// Linux input event button codes (linux/input-event-codes.h)
	linuxBtnLeft   uint32 = 0x110
	linuxBtnRight  uint32 = 0x111
	linuxBtnMiddle uint32 = 0x112
)

func waylandSocketPath() (string, error) {
	disp := hostEnv("WAYLAND_DISPLAY")
	if disp == "" {
		return "", errors.New("WAYLAND_DISPLAY is not set")
	}
	if filepath.IsAbs(disp) {
		return disp, nil
	}
	dir := hostEnv("XDG_RUNTIME_DIR")
	if dir == "" {
		return "", errors.New("XDG_RUNTIME_DIR is not set")
	}
	return filepath.Join(dir, disp), nil
}

func dialWayland(sockPath string) (*wlClient, error) {
	c, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: sockPath, Net: "unix"})
	if err != nil {
		return nil, err
	}
	w := &wlClient{conn: c, nextID: 2, globals: map[string]wlGlobal{}}
	if err := w.discoverGlobals(); err != nil {
		_ = c.Close()
		return nil, err
	}
	return w, nil
}

func (w *wlClient) Close() error {
	if w != nil && w.conn != nil {
		return w.conn.Close()
	}
	return nil
}

func (w *wlClient) allocID() uint32 {
	id := w.nextID
	w.nextID++
	return id
}

func wlPad4(n int) int { return (n + 3) &^ 3 }

func wlAppendString(dst []byte, s string) []byte {
	n := uint32(len(s) + 1)
	dst = binary.LittleEndian.AppendUint32(dst, n)
	dst = append(dst, s...)
	dst = append(dst, 0)
	for len(dst)%4 != 0 {
		dst = append(dst, 0)
	}
	return dst
}

func (w *wlClient) sendMsg(objID uint32, opcode uint16, payload []byte) error {
	size := 8 + len(payload)
	if size > 0xffff {
		return fmt.Errorf("wayland message too large: %d", size)
	}
	buf := make([]byte, size)
	binary.LittleEndian.PutUint32(buf[0:4], objID)
	binary.LittleEndian.PutUint32(buf[4:8], uint32(size)<<16|uint32(opcode))
	copy(buf[8:], payload)
	_, err := w.conn.Write(buf)
	return err
}

func (w *wlClient) readEvent(timeout time.Duration) (objID uint32, opcode uint16, payload []byte, err error) {
	_ = w.conn.SetReadDeadline(time.Now().Add(timeout))
	var hdr [8]byte
	if _, err = io.ReadFull(w.conn, hdr[:]); err != nil {
		return 0, 0, nil, err
	}
	objID = binary.LittleEndian.Uint32(hdr[0:4])
	word := binary.LittleEndian.Uint32(hdr[4:8])
	size := int(word >> 16)
	opcode = uint16(word & 0xffff)
	if size < 8 {
		return 0, 0, nil, fmt.Errorf("corrupt wayland event size %d", size)
	}
	if size > 8 {
		payload = make([]byte, size-8)
		if _, err = io.ReadFull(w.conn, payload); err != nil {
			return 0, 0, nil, err
		}
	}
	return objID, opcode, payload, nil
}

func (w *wlClient) discoverGlobals() error {
	regID := w.allocID()
	cbID := w.allocID()

	var p [4]byte
	binary.LittleEndian.PutUint32(p[:], regID)
	if err := w.sendMsg(wlDisplayID, wlDisplayGetRegistry, p[:]); err != nil {
		return err
	}
	binary.LittleEndian.PutUint32(p[:], cbID)
	if err := w.sendMsg(wlDisplayID, wlDisplaySync, p[:]); err != nil {
		return err
	}
	for {
		obj, op, payload, err := w.readEvent(1500 * time.Millisecond)
		if err != nil {
			return err
		}
		if obj == regID && op == wlRegistryGlobal && len(payload) >= 12 {
			name := binary.LittleEndian.Uint32(payload[0:4])
			slen := int(binary.LittleEndian.Uint32(payload[4:8]))
			padded := wlPad4(slen)
			if 8+padded+4 <= len(payload) && slen > 0 {
				iface := string(payload[8 : 8+slen-1])
				ver := binary.LittleEndian.Uint32(payload[8+padded : 8+padded+4])
				w.globals[iface] = wlGlobal{name: name, version: ver}
			}
		}
		if obj == cbID && op == wlCallbackDone {
			return nil
		}
	}
}

func (w *wlClient) bindGlobal(regID uint32, iface string, maxVer uint32) (uint32, error) {
	g, ok := w.globals[iface]
	if !ok {
		return 0, fmt.Errorf("wayland global %s not advertised by compositor", iface)
	}
	ver := g.version
	if ver > maxVer {
		ver = maxVer
	}
	id := w.allocID()
	var buf []byte
	buf = binary.LittleEndian.AppendUint32(buf, g.name)
	buf = wlAppendString(buf, iface)
	buf = binary.LittleEndian.AppendUint32(buf, ver)
	buf = binary.LittleEndian.AppendUint32(buf, id)
	if err := w.sendMsg(regID, wlRegistryBind, buf); err != nil {
		return 0, err
	}
	return id, nil
}

// wlTransientPointer owns an independent transient wl_seat and a wlr virtual
// pointer bound strictly to that seat, never touching the user's seat0 cursor.
type wlTransientPointer struct {
	wl      *wlClient
	seatObj uint32
	vptrID  uint32
	width   uint32
	height  uint32
}

func openWLTransientPointer(sockPath string, width, height uint32) (*wlTransientPointer, error) {
	wl, err := dialWayland(sockPath)
	if err != nil {
		return nil, err
	}
	if _, ok := wl.globals["ext_transient_seat_manager_v1"]; !ok {
		_ = wl.Close()
		return nil, errors.New("compositor does not advertise ext_transient_seat_manager_v1")
	}
	if _, ok := wl.globals["zwlr_virtual_pointer_manager_v1"]; !ok {
		_ = wl.Close()
		return nil, errors.New("compositor does not advertise zwlr_virtual_pointer_manager_v1")
	}

	regID := wl.allocID()
	var rp [4]byte
	binary.LittleEndian.PutUint32(rp[:], regID)
	if err := wl.sendMsg(wlDisplayID, wlDisplayGetRegistry, rp[:]); err != nil {
		_ = wl.Close()
		return nil, err
	}

	mgrID, err := wl.bindGlobal(regID, "ext_transient_seat_manager_v1", 1)
	if err != nil {
		_ = wl.Close()
		return nil, err
	}
	vptrMgrID, err := wl.bindGlobal(regID, "zwlr_virtual_pointer_manager_v1", 2)
	if err != nil {
		_ = wl.Close()
		return nil, err
	}

	// Create transient seat and wait for ready(global_name) or denied.
	seatHandle := wl.allocID()
	var sp [4]byte
	binary.LittleEndian.PutUint32(sp[:], seatHandle)
	if err := wl.sendMsg(mgrID, wlTransientSeatCreate, sp[:]); err != nil {
		_ = wl.Close()
		return nil, err
	}

	var seatGlobal uint32
	for {
		obj, op, payload, err := wl.readEvent(1500 * time.Millisecond)
		if err != nil {
			_ = wl.Close()
			return nil, fmt.Errorf("waiting for transient seat: %w", err)
		}
		if obj == seatHandle {
			if op == wlTransientSeatEventDenied {
				_ = wl.Close()
				return nil, errors.New("compositor denied transient seat creation")
			}
			if op == wlTransientSeatEventReady && len(payload) >= 4 {
				seatGlobal = binary.LittleEndian.Uint32(payload[0:4])
				break
			}
		}
	}

	// Bind the newly created transient wl_seat by its global name.
	seatID := wl.allocID()
	var bindBuf []byte
	bindBuf = binary.LittleEndian.AppendUint32(bindBuf, seatGlobal)
	bindBuf = wlAppendString(bindBuf, "wl_seat")
	bindBuf = binary.LittleEndian.AppendUint32(bindBuf, 1)
	bindBuf = binary.LittleEndian.AppendUint32(bindBuf, seatID)
	if err := wl.sendMsg(regID, wlRegistryBind, bindBuf); err != nil {
		_ = wl.Close()
		return nil, err
	}

	// Create virtual pointer bound specifically to the transient seat.
	vptrID := wl.allocID()
	var vpBuf [8]byte
	binary.LittleEndian.PutUint32(vpBuf[0:4], seatID)
	binary.LittleEndian.PutUint32(vpBuf[4:8], vptrID)
	if err := wl.sendMsg(vptrMgrID, wlVPtrCreate, vpBuf[:]); err != nil {
		_ = wl.Close()
		return nil, err
	}
	if width == 0 {
		width = 1920
	}
	if height == 0 {
		height = 1080
	}
	return &wlTransientPointer{wl: wl, seatObj: seatHandle, vptrID: vptrID, width: width, height: height}, nil
}

func (p *wlTransientPointer) Close() error {
	if p == nil || p.wl == nil {
		return nil
	}
	_ = p.wl.sendMsg(p.vptrID, wlVPtrDestroy, nil)
	_ = p.wl.sendMsg(p.seatObj, wlTransientSeatDestroy, nil)
	return p.wl.Close()
}

func wlTimeMS() uint32 {
	return uint32(time.Now().UnixMilli())
}

func (p *wlTransientPointer) MoveAbs(x, y uint32) error {
	var buf [20]byte
	binary.LittleEndian.PutUint32(buf[0:4], wlTimeMS())
	binary.LittleEndian.PutUint32(buf[4:8], x)
	binary.LittleEndian.PutUint32(buf[8:12], y)
	binary.LittleEndian.PutUint32(buf[12:16], p.width)
	binary.LittleEndian.PutUint32(buf[16:20], p.height)
	if err := p.wl.sendMsg(p.vptrID, wlVPtrMotionAbs, buf[:]); err != nil {
		return err
	}
	return p.wl.sendMsg(p.vptrID, wlVPtrFrame, nil)
}

func (p *wlTransientPointer) Button(btn Button, down bool) error {
	code := linuxBtnLeft
	switch btn {
	case ButtonRight:
		code = linuxBtnRight
	case ButtonMiddle:
		code = linuxBtnMiddle
	}
	state := uint32(0)
	if down {
		state = 1
	}
	var buf [12]byte
	binary.LittleEndian.PutUint32(buf[0:4], wlTimeMS())
	binary.LittleEndian.PutUint32(buf[4:8], code)
	binary.LittleEndian.PutUint32(buf[8:12], state)
	if err := p.wl.sendMsg(p.vptrID, wlVPtrButton, buf[:]); err != nil {
		return err
	}
	return p.wl.sendMsg(p.vptrID, wlVPtrFrame, nil)
}

func (p *wlTransientPointer) Scroll(dx, dy int) error {
	sendAxis := func(axis uint32, ticks int) error {
		if ticks == 0 {
			return nil
		}
		// Wayland fixed 24.8: 15px per wheel tick; positive dy = scroll up = negative axis value.
		val := int32(ticks * 15 * 256)
		var buf [12]byte
		binary.LittleEndian.PutUint32(buf[0:4], wlTimeMS())
		binary.LittleEndian.PutUint32(buf[4:8], axis)
		binary.LittleEndian.PutUint32(buf[8:12], uint32(val))
		if err := p.wl.sendMsg(p.vptrID, wlVPtrAxis, buf[:]); err != nil {
			return err
		}
		return p.wl.sendMsg(p.vptrID, wlVPtrFrame, nil)
	}
	if err := sendAxis(0, -dy); err != nil {
		return err
	}
	return sendAxis(1, dx)
}
