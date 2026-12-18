//go:build linux

package icu

import (
	"errors"
	"strings"

	"github.com/jezek/xgb"
	x "github.com/jezek/xgb/xproto"
	"github.com/jezek/xgb/xtest"
)

const (
	xiOpWarpPointer     = 41
	xiOpChangeHierarchy = 43
	xiOpQueryVersion    = 47
	xiOpQueryDevice     = 48

	xiUseMasterPointer  = 1
	xiUseMasterKeyboard = 2
	xiUseSlavePointer   = 3
	xiUseSlaveKeyboard  = 4

	xiAddMaster    = 1
	xiRemoveMaster = 2
	xiFloating     = 2 // XI2.h: XIAttachToMaster=1, XIFloating=2

	mpxMasterName = "ir-cu"
)

// xMPX drives a dedicated XInput2 master pointer/keyboard pair through its
// auto-created XTEST slave devices, delivering real non-send_event input
// without /dev/uinput or root and without moving the user's primary cursor.
type xMPX struct {
	c             *xgb.Conn
	root          x.Window
	xiMajor       byte
	masterPtr     uint16
	xtestPtr      byte
	xtestKbd      byte
	createdMaster bool
}

type xiDeviceInfo struct {
	id         uint16
	use        uint16
	attachment uint16
	name       string
}

func openXMPX(c *xgb.Conn, root x.Window) (*xMPX, error) {
	if err := xtest.Init(c); err != nil {
		return nil, err
	}
	ext, err := x.QueryExtension(c, uint16(len("XInputExtension")), "XInputExtension").Reply()
	if err != nil || ext == nil || !ext.Present {
		return nil, errors.New("XInput2 extension unavailable")
	}
	m := &xMPX{c: c, root: root, xiMajor: ext.MajorOpcode}
	if err := m.queryVersion(); err != nil {
		return nil, err
	}
	if err := m.ensureMaster(); err != nil {
		return nil, err
	}
	return m, nil
}

func (m *xMPX) Close() {
	if m == nil || !m.createdMaster || m.masterPtr == 0 {
		return
	}
	_ = m.removeMaster(m.masterPtr)
	m.masterPtr = 0
	m.createdMaster = false
}

func (m *xMPX) queryVersion() error {
	buf := make([]byte, 8)
	buf[0] = m.xiMajor
	buf[1] = xiOpQueryVersion
	xgb.Put16(buf[2:], 2)
	xgb.Put16(buf[4:], 2) // major 2
	xgb.Put16(buf[6:], 2) // minor 2
	cookie := m.c.NewCookie(true, true)
	m.c.NewRequest(buf, cookie)
	rep, err := cookie.Reply()
	if err != nil || len(rep) < 12 {
		return errors.New("XIQueryVersion failed")
	}
	if xgb.Get16(rep[8:]) < 2 {
		return errors.New("XInput2 < 2.0")
	}
	return nil
}

func (m *xMPX) queryDevices() ([]xiDeviceInfo, error) {
	buf := make([]byte, 8)
	buf[0] = m.xiMajor
	buf[1] = xiOpQueryDevice
	xgb.Put16(buf[2:], 2)
	xgb.Put16(buf[4:], 0) // XIAllDevices
	cookie := m.c.NewCookie(true, true)
	m.c.NewRequest(buf, cookie)
	rep, err := cookie.Reply()
	if err != nil || len(rep) < 32 {
		return nil, errors.New("XIQueryDevice failed")
	}
	n := int(xgb.Get16(rep[8:]))
	b := 32
	out := make([]xiDeviceInfo, 0, n)
	for i := 0; i < n && b+12 <= len(rep); i++ {
		id := xgb.Get16(rep[b:])
		use := xgb.Get16(rep[b+2:])
		att := xgb.Get16(rep[b+4:])
		ncls := int(xgb.Get16(rep[b+6:]))
		nlen := int(xgb.Get16(rep[b+8:]))
		b += 12
		if b+nlen > len(rep) {
			break
		}
		name := string(rep[b : b+nlen])
		b += (nlen + 3) &^ 3
		for j := 0; j < ncls && b+4 <= len(rep); j++ {
			clen := int(xgb.Get16(rep[b+2:])) * 4
			if clen < 4 || b+clen > len(rep) {
				b = len(rep)
				break
			}
			b += clen
		}
		out = append(out, xiDeviceInfo{id: id, use: use, attachment: att, name: name})
	}
	return out, nil
}

func (m *xMPX) addMaster(name string) error {
	nameBytes := []byte(name)
	paddedName := (len(nameBytes) + 3) &^ 3
	changeBytes := 8 + paddedName
	totalBytes := 8 + changeBytes
	buf := make([]byte, totalBytes)
	buf[0] = m.xiMajor
	buf[1] = xiOpChangeHierarchy
	xgb.Put16(buf[2:], uint16(totalBytes/4))
	buf[4] = 1 // num_changes
	// XIAddMasterInfo
	xgb.Put16(buf[8:], xiAddMaster)
	xgb.Put16(buf[10:], uint16(changeBytes/4))
	xgb.Put16(buf[12:], uint16(len(nameBytes)))
	buf[14] = 0 // send_core = false (do not interfere with core pointer)
	buf[15] = 1 // enable = true
	copy(buf[16:], nameBytes)

	cookie := m.c.NewCookie(true, false)
	m.c.NewRequest(buf, cookie)
	return cookie.Check()
}

func (m *xMPX) removeMaster(deviceID uint16) error {
	buf := make([]byte, 20)
	buf[0] = m.xiMajor
	buf[1] = xiOpChangeHierarchy
	xgb.Put16(buf[2:], 5)
	buf[4] = 1 // num_changes
	xgb.Put16(buf[8:], xiRemoveMaster)
	xgb.Put16(buf[10:], 3)
	xgb.Put16(buf[12:], deviceID)
	buf[14] = xiFloating
	cookie := m.c.NewCookie(true, false)
	m.c.NewRequest(buf, cookie)
	return cookie.Check()
}

func (m *xMPX) ensureMaster() error {
	find := func() (uint16, byte, byte, bool) {
		devs, err := m.queryDevices()
		if err != nil {
			return 0, 0, 0, false
		}
		var mptr, mkbd uint16
		for _, d := range devs {
			if d.use == xiUseMasterPointer && d.name == mpxMasterName+" pointer" {
				mptr = d.id
			}
			if d.use == xiUseMasterKeyboard && d.name == mpxMasterName+" keyboard" {
				mkbd = d.id
			}
		}
		if mptr == 0 || mptr == 2 {
			return 0, 0, 0, false
		}
		var xptr, xkbd byte
		for _, d := range devs {
			if d.id >= 256 {
				continue
			}
			if d.use == xiUseSlavePointer && d.attachment == mptr && strings.Contains(d.name, "XTEST") {
				xptr = byte(d.id)
			}
			if d.use == xiUseSlaveKeyboard && (d.attachment == mkbd || mkbd == 0) && strings.Contains(d.name, "XTEST") && strings.HasPrefix(d.name, mpxMasterName) {
				xkbd = byte(d.id)
			}
		}
		return mptr, xptr, xkbd, xptr != 0
	}

	if mptr, xptr, xkbd, ok := find(); ok {
		m.masterPtr, m.xtestPtr, m.xtestKbd = mptr, xptr, xkbd
		return nil
	}
	if err := m.addMaster(mpxMasterName); err != nil {
		return err
	}
	mptr, xptr, xkbd, ok := find()
	if !ok {
		return errors.New("MPX master created without XTEST slave pointer")
	}
	m.masterPtr, m.xtestPtr, m.xtestKbd = mptr, xptr, xkbd
	m.createdMaster = true
	return nil
}

func (m *xMPX) warp(rx, ry int16) error {
	if m == nil || m.masterPtr == 0 || m.masterPtr == 2 {
		return errors.New("MPX master pointer not initialized")
	}
	buf := make([]byte, 36)
	buf[0] = m.xiMajor
	buf[1] = xiOpWarpPointer
	xgb.Put16(buf[2:], 9)
	xgb.Put32(buf[4:], 0)               // src_win = None
	xgb.Put32(buf[8:], uint32(m.root))  // dst_win = root
	xgb.Put32(buf[24:], uint32(int32(rx)<<16))
	xgb.Put32(buf[28:], uint32(int32(ry)<<16))
	xgb.Put16(buf[32:], m.masterPtr)
	cookie := m.c.NewCookie(true, false)
	m.c.NewRequest(buf, cookie)
	return cookie.Check()
}

func (m *xMPX) move(rx, ry int16) error {
	if err := m.warp(rx, ry); err != nil {
		return err
	}
	return xtest.FakeInputChecked(m.c, x.MotionNotify, 0, x.TimeCurrentTime, m.root, rx, ry, m.xtestPtr).Check()
}

func (m *xMPX) button(rx, ry int16, btn byte, down bool) error {
	if err := m.warp(rx, ry); err != nil {
		return err
	}
	kind := byte(x.ButtonPress)
	if !down {
		kind = x.ButtonRelease
	}
	return xtest.FakeInputChecked(m.c, kind, btn, x.TimeCurrentTime, m.root, rx, ry, m.xtestPtr).Check()
}

func (m *xMPX) key(code x.Keycode, down bool) error {
	if m == nil || m.xtestKbd == 0 {
		return errors.New("MPX XTEST keyboard unavailable")
	}
	kind := byte(x.KeyPress)
	if !down {
		kind = x.KeyRelease
	}
	return xtest.FakeInputChecked(m.c, kind, byte(code), x.TimeCurrentTime, m.root, 0, 0, m.xtestKbd).Check()
}
