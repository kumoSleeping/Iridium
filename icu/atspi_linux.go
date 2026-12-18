//go:build linux

package icu

import (
	"errors"
	"math"
	"os"
	"strings"
	"sync"

	"github.com/godbus/dbus/v5"
)

const (
	atspiBusName      = "org.a11y.Bus"
	atspiBusPath      = dbus.ObjectPath("/org/a11y/bus")
	atspiRegistryName = "org.a11y.atspi.Registry"
	atspiRootPath     = dbus.ObjectPath("/org/a11y/atspi/accessible/root")

	atspiIfaceAccessible   = "org.a11y.atspi.Accessible"
	atspiIfaceComponent    = "org.a11y.atspi.Component"
	atspiIfaceAction       = "org.a11y.atspi.Action"
	atspiIfaceEditableText = "org.a11y.atspi.EditableText"
	atspiIfaceText         = "org.a11y.atspi.Text"

	atspiCoordScreen uint32 = 0
	atspiCoordWindow uint32 = 1
)

// atspiRef is the D-Bus (so) struct identifying one accessible object.
type atspiRef struct {
	Bus  string
	Path dbus.ObjectPath
}

type atspiClient struct {
	conn *dbus.Conn
}

var (
	atspiWakeOnce sync.Once
)

func wakeATSPISession(session *dbus.Conn) {
	atspiWakeOnce.Do(func() {
		obj := session.Object(atspiBusName, atspiBusPath)
		// Wake lazy Chromium/Electron/GTK accessibility trees.
		// Ignore errors: at-spi2-core 2.62+ removed ScreenReaderEnabled in favor of desktop settings.
		_ = obj.Call("org.freedesktop.DBus.Properties.Set", 0, "org.a11y.Status", "IsEnabled", dbus.MakeVariant(true)).Err
		_ = obj.Call("org.freedesktop.DBus.Properties.Set", 0, "org.a11y.Status", "ScreenReaderEnabled", dbus.MakeVariant(true)).Err
	})
}

func openATSPI() (*atspiClient, error) {
	addr := strings.TrimSpace(hostEnv("AT_SPI_BUS_ADDRESS"))
	if addr == "" {
		session, err := dbus.SessionBusPrivate()
		if bus := hostEnv("DBUS_SESSION_BUS_ADDRESS"); bus != "" && bus != os.Getenv("DBUS_SESSION_BUS_ADDRESS") {
			session, err = dbus.Dial(bus) // the desktop's own bus, not this process's
		}
		if err != nil {
			return nil, err
		}
		if err := session.Auth(nil); err != nil {
			_ = session.Close()
			return nil, err
		}
		if err := session.Hello(); err != nil {
			_ = session.Close()
			return nil, err
		}
		defer session.Close()

		wakeATSPISession(session)

		if err := session.Object(atspiBusName, atspiBusPath).Call("org.a11y.Bus.GetAddress", 0).Store(&addr); err != nil {
			return nil, err
		}
	}
	if addr == "" {
		return nil, errors.New("empty AT-SPI2 bus address")
	}
	a11y, err := dbus.Dial(addr)
	if err != nil {
		return nil, err
	}
	if err := a11y.Auth(nil); err != nil {
		_ = a11y.Close()
		return nil, err
	}
	if err := a11y.Hello(); err != nil {
		_ = a11y.Close()
		return nil, err
	}
	return &atspiClient{conn: a11y}, nil
}

func (a *atspiClient) Close() error {
	if a != nil && a.conn != nil {
		return a.conn.Close()
	}
	return nil
}

func (a *atspiClient) getChildren(ref atspiRef) ([]atspiRef, error) {
	var children []atspiRef
	obj := a.conn.Object(ref.Bus, ref.Path)
	if err := obj.Call(atspiIfaceAccessible+".GetChildren", 0).Store(&children); err != nil {
		return nil, err
	}
	return children, nil
}

func (a *atspiClient) getParent(ref atspiRef) (atspiRef, bool) {
	v, err := a.conn.Object(ref.Bus, ref.Path).GetProperty(atspiIfaceAccessible + ".Parent")
	if err != nil {
		return atspiRef{}, false
	}
	switch p := v.Value().(type) {
	case atspiRef:
		if p.Bus == "" || p.Path == "" || p.Path == "/org/a11y/atspi/null" {
			return atspiRef{}, false
		}
		return p, true
	case []any:
		if len(p) == 2 {
			bus, ok1 := p[0].(string)
			path, ok2 := p[1].(dbus.ObjectPath)
			if ok1 && ok2 && bus != "" && path != "" && path != "/org/a11y/atspi/null" {
				return atspiRef{Bus: bus, Path: path}, true
			}
		}
	}
	return atspiRef{}, false
}

func (a *atspiClient) getName(ref atspiRef) string {
	v, err := a.conn.Object(ref.Bus, ref.Path).GetProperty(atspiIfaceAccessible + ".Name")
	if err != nil {
		return ""
	}
	s, _ := v.Value().(string)
	return s
}

func (a *atspiClient) getRoleName(ref atspiRef) string {
	var role string
	if err := a.conn.Object(ref.Bus, ref.Path).Call(atspiIfaceAccessible+".GetRoleName", 0).Store(&role); err != nil {
		return ""
	}
	return strings.ToLower(role)
}

func (a *atspiClient) getInterfaces(ref atspiRef) []string {
	var ifaces []string
	_ = a.conn.Object(ref.Bus, ref.Path).Call(atspiIfaceAccessible+".GetInterfaces", 0).Store(&ifaces)
	return ifaces
}

func (a *atspiClient) hasInterface(ref atspiRef, want string) bool {
	for _, s := range a.getInterfaces(ref) {
		if s == want {
			return true
		}
	}
	return false
}

func (a *atspiClient) busPID(busName string) int32 {
	var pid uint32
	if err := a.conn.BusObject().Call("org.freedesktop.DBus.GetConnectionUnixProcessID", 0, busName).Store(&pid); err != nil {
		return 0
	}
	return int32(pid)
}

type atspiExtents struct {
	X, Y, W, H int32
}

func (a *atspiClient) getExtents(ref atspiRef, coord uint32) (atspiExtents, bool) {
	var ext atspiExtents
	if err := a.conn.Object(ref.Bus, ref.Path).Call(atspiIfaceComponent+".GetExtents", 0, coord).Store(&ext); err != nil {
		return atspiExtents{}, false
	}
	return ext, true
}

func (a *atspiClient) accessibleAtPoint(ref atspiRef, x, y int32, coord uint32) (atspiRef, bool) {
	var out atspiRef
	if err := a.conn.Object(ref.Bus, ref.Path).Call(atspiIfaceComponent+".GetAccessibleAtPoint", 0, x, y, coord).Store(&out); err != nil {
		return atspiRef{}, false
	}
	if out.Bus == "" || out.Path == "" || out.Path == "/org/a11y/atspi/null" {
		return atspiRef{}, false
	}
	return out, true
}

// Windows lists accessible top-level application frames via AT-SPI2.
// Used on Wayland where X11 EWMH window lists are unavailable.
func (a *atspiClient) Windows() ([]Window, error) {
	apps, err := a.getChildren(atspiRef{Bus: atspiRegistryName, Path: atspiRootPath})
	if err != nil {
		return nil, err
	}
	var out []Window
	var seq uint32 = 1
	for _, app := range apps {
		appName := a.getName(app)
		pid := a.busPID(app.Bus)
		wins, err := a.getChildren(app)
		if err != nil {
			continue
		}
		for _, w := range wins {
			ext, ok := a.getExtents(w, atspiCoordScreen)
			if !ok || ext.W < 40 || ext.H < 40 {
				// On Wayland, screen extents may be (0,0,W,H) or window-relative.
				ext, ok = a.getExtents(w, atspiCoordWindow)
				if !ok || ext.W < 40 || ext.H < 40 {
					continue
				}
			}
			out = append(out, Window{
				ID:       seq,
				PID:      pid,
				App:      appName,
				Title:    a.getName(w),
				OriginX:  float64(ext.X),
				OriginY:  float64(ext.Y),
				LogicalW: float64(ext.W),
				LogicalH: float64(ext.H),
				PixelW:   int(ext.W),
				PixelH:   int(ext.H),
				Scale:    1,
			})
			seq++
		}
	}
	return out, nil
}

// findWindow locates the AT-SPI2 top-level window matching win (by PID and
// best match on title or geometry).
func (a *atspiClient) findWindow(win Window) (atspiRef, bool) {
	apps, err := a.getChildren(atspiRef{Bus: atspiRegistryName, Path: atspiRootPath})
	if err != nil {
		return atspiRef{}, false
	}
	var fallback atspiRef
	for _, app := range apps {
		if win.PID > 0 {
			if pid := a.busPID(app.Bus); pid != 0 && pid != win.PID {
				continue
			}
		} else if win.App != "" && !strings.EqualFold(a.getName(app), win.App) {
			continue
		}
		wins, err := a.getChildren(app)
		if err != nil {
			continue
		}
		for _, w := range wins {
			title := a.getName(w)
			if win.Title != "" && title == win.Title {
				return w, true
			}
			if ext, ok := a.getExtents(w, atspiCoordScreen); ok {
				if math.Abs(float64(ext.W)-win.LogicalW) <= 8 && math.Abs(float64(ext.H)-win.LogicalH) <= 8 {
					return w, true
				}
			}
			if fallback.Bus == "" {
				fallback = w
			}
		}
	}
	return fallback, fallback.Bus != ""
}

// deepestAtPoint walks down via GetAccessibleAtPoint to the deepest child under pt.
func (a *atspiClient) deepestAtPoint(winRef atspiRef, win Window, pt FloatPoint) (atspiRef, bool) {
	sx, sy := int32(math.Round(pt.X)), int32(math.Round(pt.Y))
	wx, wy := int32(math.Round(pt.X-win.OriginX)), int32(math.Round(pt.Y-win.OriginY))

	coord := atspiCoordScreen
	cx, cy := sx, sy
	cur, ok := a.accessibleAtPoint(winRef, cx, cy, coord)
	if !ok {
		coord = atspiCoordWindow
		cx, cy = wx, wy
		cur, ok = a.accessibleAtPoint(winRef, cx, cy, coord)
		if !ok {
			return atspiRef{}, false
		}
	}
	for depth := 0; depth < 16; depth++ {
		next, ok := a.accessibleAtPoint(cur, cx, cy, coord)
		if !ok || (next.Bus == cur.Bus && next.Path == cur.Path) {
			break
		}
		cur = next
	}
	return cur, true
}

var atspiWholeRoles = map[string]bool{
	"application": true, "frame": true, "window": true, "dialog": true,
	"panel": true, "filler": true, "scroll pane": true, "document web": true,
	"document frame": true, "viewport": true, "layered pane": true,
}

var atspiTextRoles = map[string]bool{
	"entry": true, "text": true, "password text": true, "combo box": true,
}

var atspiControlRoles = map[string]bool{
	"push button": true, "toggle button": true, "check box": true, "radio button": true,
	"link": true, "menu item": true, "check menu item": true, "radio menu item": true,
	"menu": true, "page tab": true, "list item": true, "tree item": true, "table cell": true,
}

// PressAt invokes the primary AT-SPI2 Action on the control under pt in win.
func (a *atspiClient) PressAt(win Window, pt FloatPoint) (bool, error) {
	winRef, ok := a.findWindow(win)
	if !ok {
		return false, nil
	}
	el, ok := a.deepestAtPoint(winRef, win, pt)
	if !ok {
		return false, nil
	}
	limit := win.LogicalW * win.LogicalH / 4
	cur := el
	var candidate atspiRef
	var candAction int32 = -1
	for depth := 0; depth < 6; depth++ {
		role := a.getRoleName(cur)
		if atspiWholeRoles[role] || atspiTextRoles[role] {
			break
		}
		if ext, ok := a.getExtents(cur, atspiCoordScreen); ok && ext.W > 0 && ext.H > 0 {
			if float64(ext.W)*float64(ext.H) > limit {
				break
			}
		}
		if a.hasInterface(cur, atspiIfaceAction) {
			if idx, ok := a.pickAction(cur); ok {
				if atspiControlRoles[role] {
					candidate, candAction = cur, idx
					break
				}
				if candidate.Bus == "" {
					candidate, candAction = cur, idx
				}
			}
		}
		parent, ok := a.getParent(cur)
		if !ok {
			break
		}
		cur = parent
	}
	if candidate.Bus == "" || candAction < 0 {
		return false, nil
	}
	if a.hasInterface(candidate, atspiIfaceComponent) {
		_ = a.conn.Object(candidate.Bus, candidate.Path).Call(atspiIfaceComponent+".ScrollTo", 0, uint32(0)).Err
	}
	var done bool
	if err := a.conn.Object(candidate.Bus, candidate.Path).Call(atspiIfaceAction+".DoAction", 0, candAction).Store(&done); err != nil || !done {
		return false, nil
	}
	return true, nil
}

type atspiActionDesc struct {
	Name        string
	Description string
	KeyBinding  string
}

func (a *atspiClient) pickAction(ref atspiRef) (int32, bool) {
	var actions []atspiActionDesc
	if err := a.conn.Object(ref.Bus, ref.Path).Call(atspiIfaceAction+".GetActions", 0).Store(&actions); err == nil && len(actions) > 0 {
		for i, act := range actions {
			n := strings.ToLower(act.Name)
			if n == "click" || n == "press" || n == "activate" || n == "toggle" || n == "jump" || n == "open" {
				return int32(i), true
			}
		}
		return 0, true
	}
	v, err := a.conn.Object(ref.Bus, ref.Path).GetProperty(atspiIfaceAction + ".NActions")
	if err == nil {
		if n, ok := v.Value().(int32); ok && n > 0 {
			return 0, true
		}
	}
	return -1, false
}

// TypeAt writes text directly into the AT-SPI2 EditableText control under pt,
// solving GTK/Qt/Chromium/Wayland background typing without keyboard events.
func (a *atspiClient) TypeAt(win Window, pt FloatPoint, text string) (bool, error) {
	if text == "" {
		return false, nil
	}
	winRef, ok := a.findWindow(win)
	if !ok {
		return false, nil
	}
	el, ok := a.deepestAtPoint(winRef, win, pt)
	if !ok {
		return false, nil
	}
	cur := el
	for depth := 0; depth < 6; depth++ {
		if a.hasInterface(cur, atspiIfaceEditableText) {
			pos := int32(0)
			if a.hasInterface(cur, atspiIfaceText) {
				if v, err := a.conn.Object(cur.Bus, cur.Path).GetProperty(atspiIfaceText + ".CaretOffset"); err == nil {
					if c, ok := v.Value().(int32); ok && c >= 0 {
						pos = c
					}
				}
			}
			var inserted bool
			if err := a.conn.Object(cur.Bus, cur.Path).Call(atspiIfaceEditableText+".InsertText", 0, pos, text, int32(len(text))).Store(&inserted); err == nil && inserted {
				return true, nil
			}
			var setOK bool
			if err := a.conn.Object(cur.Bus, cur.Path).Call(atspiIfaceEditableText+".SetTextContents", 0, text).Store(&setOK); err == nil && setOK {
				return true, nil
			}
			return false, nil
		}
		role := a.getRoleName(cur)
		if atspiWholeRoles[role] {
			break
		}
		parent, ok := a.getParent(cur)
		if !ok {
			break
		}
		cur = parent
	}
	return false, nil
}
