package desktop

import (
	"runtime"
	"strconv"
	"sync"
	"time"

	"github.com/egoist/mygo"
	mui "github.com/egoist/mygo/ui"
)

// The tray's menu on Windows and macOS (otae-c, 2026-12-07: the system's menu, not Iridium's
// look): a flyout at the tray's icon, drawn as the rail's menus are (the pages' greys, an item
// under the pointer lifted, a check where one is on), from the same items drawMenu builds. A
// submenu's items are put under it, set in. Linux's tray tells no clicks: its menu stays the
// system's.

var trayFly struct {
	sync.Mutex
	win   *mygo.Window
	items []*mygo.MenuItem
	pal   railPalette
}

// iconCheck: lucide Check, an item that is on.
var iconCheck = mui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.25" stroke-linecap="round" stroke-linejoin="round"><path d="M20 6 9 17l-5-5"/></svg>`))

// showTrayMenu shows the tray's menu (items) at t, on the main thread; made once, then shown again.
func (u *ui) showTrayMenu(t *mygo.Tray, items []*mygo.MenuItem) {
	c, _ := loadConfig()
	pal := railDay
	if railDark(c) {
		pal = railNight
	}
	trayFly.Lock()
	trayFly.items, trayFly.pal = items, pal
	w := trayFly.win
	trayFly.Unlock()
	if w == nil {
		w = mygo.NewFlyout(mygo.FlyoutOptions{
			Tray: t, Placement: mygo.PlacementTopEnd, Gap: 6, FitContent: true, MinWidth: 150, MaxWidth: 280,
			Focusable: true, Shadow: true, Hidden: true, CornerRadius: 8,
			Content: mui.View(func(c *mui.Context) { trayMenuView(c) }),
		})
		// Closed as a menu is (a press elsewhere, Escape): kept, hidden, for the next time; closed
		// for good as the app quits (kept, it would cancel the quit).
		w.OnClose(func(e *mygo.CloseEvent) {
			u.mu.Lock()
			quitting := u.quitting
			u.mu.Unlock()
			if quitting {
				return
			}
			e.PreventDefault()
			go w.Hide()
		})
		trayFly.Lock()
		trayFly.win = w
		trayFly.Unlock()
	}
	// On Windows at the pointer, as the system's tray menus open (otae-c #1089: placed by the icon's
	// rect it opened far from it, the icon in the overflow of hidden icons); its size known from the
	// last time it showed, else placed again once it has one.
	atPointer := runtime.GOOS == "windows"
	pt := mygo.Point{}
	if atPointer {
		pt = mygo.Screen.CursorScreenPoint()
		placeAt(w, pt)
	}
	w.Show()
	w.Focus()
	if atPointer {
		go func() {
			time.Sleep(40 * time.Millisecond)
			placeAt(w, pt)
		}()
	}
}

// placeAt puts w with its bottom-right corner at pt, as a menu opens up and to the left of the
// pointer on a taskbar at the bottom right; kept in the work area of pt's display, and off pt where
// that pushes it over (a taskbar at the top or the left: below or right of it).
func placeAt(w *mygo.Window, pt mygo.Point) {
	b := w.Bounds()
	if b.Width <= 1 || b.Height <= 1 {
		return
	}
	wa := mygo.Screen.DisplayNearestPoint(pt).WorkArea
	x, y := pt.X-b.Width, pt.Y-b.Height
	if x < wa.X {
		x = pt.X
	}
	if y < wa.Y {
		y = pt.Y
	}
	x = max(wa.X, min(x, wa.X+wa.Width-b.Width))
	y = max(wa.Y, min(y, wa.Y+wa.Height-b.Height))
	if x != b.X || y != b.Y {
		w.SetPosition(x, y)
	}
}

// hideTrayMenu puts the tray's menu away (an item chosen).
func hideTrayMenu() {
	trayFly.Lock()
	w := trayFly.win
	trayFly.Unlock()
	if w != nil {
		w.Hide()
	}
}

// trayMenuView draws the tray's menu.
func trayMenuView(c *mui.Context) {
	trayFly.Lock()
	items, p := trayFly.items, trayFly.pal
	trayFly.Unlock()
	c.SetTheme(p.theme())
	// As small as the system's menus (otae-c #1089: it was larger than they are).
	mui.Column(c).Background(p.menu).Padding(4, 4, 4, 4).Gap(0).TextColor(p.ink).Children(func() {
		for i, it := range items {
			trayItem(c.Key(i), it, p, 0)
		}
	})
}

// trayItem draws one item of the tray's menu, its submenu's under it, set in by depth.
func trayItem(c *mui.Context, it *mygo.MenuItem, p railPalette, depth int) {
	if it == nil || it.Hidden {
		return
	}
	if it.Type == mygo.MenuItemSeparator {
		mui.Box(c).Height(1).Background(p.edge).Margin(3, 6, 3, 6)
		return
	}
	// A heading: an item that does nothing and has nothing under it (服务器, 授权操作, the version).
	if it.Click == nil && len(it.Submenu) == 0 {
		mui.Row(c).Height(24).PaddingX(8).AlignItems(mui.Center).Children(func() {
			mui.Text(c, it.Label).FontSize(11).TextColor(p.ink3)
		})
		return
	}
	row := mui.Row(c).Height(26).PaddingX(8).Radius(4).AlignItems(mui.Center).Gap(6)
	off := it.Disabled
	if row.Hovered() && !off && it.Click != nil {
		row.Background(p.picked)
	}
	row.Children(func() {
		if depth > 0 {
			mui.Box(c).Width(float32(depth) * 14)
		}
		// A column for a check only where an item can have one.
		if it.Type == mygo.MenuItemCheckbox {
			check := mui.Box(c).Size(14, 14)
			if it.Checked {
				check.TextColor(p.ink2).Children(func() { mui.Icon(c, iconCheck).Size(14, 14) })
			}
		}
		// 待办 (traytodo.go): an amber dot, the word, the count at the right in amber, as the
		// sidebar's 待办 key has it.
		if it.ID == "todo" {
			amber := mui.RGBA(todoAmber.R, todoAmber.G, todoAmber.B, 1)
			mui.Box(c).Size(7, 7).Radius(3.5).Background(amber).Shrink(0)
			mui.Text(c, say("待办")).FontSize(12)
			mui.Box(c).Grow(1).MinWidth(16)
			n := todoN()
			s := strconv.Itoa(n)
			if n > 99 {
				s = "99+"
			}
			mui.Row(c).Height(16).MinWidth(16).PaddingX(4).Radius(8).Background(amber).AlignItems(mui.Center).Justify(mui.Center).Shrink(0).Children(func() {
				mui.Text(c, s).FontSize(10).Bold().TextColor(mui.RGBA(255, 255, 255, 0.92))
			})
			return
		}
		label := mui.Text(c, it.Label).FontSize(12)
		if off {
			label.TextColor(p.ink3)
		}
	})
	if !off && it.Click != nil {
		row.Cursor(mui.CursorPointer)
		if row.Clicked() {
			if it.Type == mygo.MenuItemCheckbox {
				it.Checked = !it.Checked
			}
			click := it.Click
			go func() {
				hideTrayMenu()
				// The menu gone first: what it does may show a window, which the flyout's
				// closing would otherwise take the keyboard back from.
				time.Sleep(30 * time.Millisecond)
				click(it, nil)
			}()
		}
	}
	for i, sub := range it.Submenu {
		trayItem(c.Key(i), sub, p, depth+1)
	}
}
