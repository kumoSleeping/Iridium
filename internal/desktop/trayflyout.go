package desktop

import (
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
	w.Show()
	w.Focus()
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
