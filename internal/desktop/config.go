package desktop

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"github.com/kumoSleeping/iridium/internal/iraddr"
	"github.com/kumoSleeping/iridium/internal/version"
)

// Server is a page in the desktop app.
type Server struct {
	URL string `json:"url"`
	// Local: this computer's own Iridium (local.go).
	Local bool `json:"local,omitempty"`
	// LoggedIn: the window was logged in to it (its cookie there); till its page says otherwise,
	// it is opened at once, not the app's login page.
	LoggedIn bool `json:"loggedIn,omitempty"`
	// Who the window is there (its page tells, irapp.ts), for the app's own page: name, face (a
	// data: URL).
	Name   string `json:"name,omitempty"`
	Avatar string `json:"avatar,omitempty"`
	// Title: the name it goes by in this app (kumo, 2026-11-22: one person, several Iridiums, a
	// window each), given at the top left of its page; its windows' titles, the picker's row, the
	// tray's. The app's alone: the Iridium knows nothing of it. "": its address.
	Title string `json:"title,omitempty"`
	// Face: the Iridium's own (GET /v1/internal/face, a data: URL), what stands for it in the list.
	Face string `json:"face,omitempty"`
	// Local desktop reminder policies for this server:
	// ApprovalReminder: "" / "popup" (corner popup + badge), "badge", "silent"
	// MentionReminder: "" / "notification" (native OS notification + badge), "badge", "silent"
	ApprovalReminder string `json:"approvalReminder,omitempty"`
	MentionReminder  string `json:"mentionReminder,omitempty"`
}

// Config is the app's own, kept on this computer: the Iridiums in its list and how it shows
// them.
type Config struct {
	Servers []Server `json:"servers"`
	Current string   `json:"current,omitempty"` // the one in the window

	Theme string `json:"theme,omitempty"` // "dark" or "light", as the Iridium's page last was
	// Fun and Lang: 风味装饰 and the language, the app's alone as the theme is, every Iridium's
	// page in it the same (otae-c, 2026-12-07); Lang "": each page its own (the browser's).
	Fun  bool   `json:"fun,omitempty"`
	Lang string `json:"lang,omitempty"`
	// Tint: 颜色 (web/src/tint.ts), the pages' dock key, grip and line, the app's as Fun is: "ink"
	// 黑白, "wave" 流动, a tag's colour; "": never chosen, each page its own.
	Tint string `json:"tint,omitempty"`
	// FaceRim: 头像框 (web/src/frame.ts, kumo #507), the rim round the Iridium shown in the rail: ""
	// the theme's (white by day, black at night), else a tag's colour (railFrame).
	FaceRim string `json:"faceRim,omitempty"`
	// RailTint: 侧栏 (web/src/railtint.ts, kumo #564), the rail's own ground, apart from 颜色 so
	// that every look of before can be had again: "ink" 黑白, as it was (light by day, dark at night),
	// "" or "wave" 流动 (railTint), a tag's colour (tint.go railGround).
	RailTint string `json:"railTint,omitempty"`
	Beta     *bool  `json:"beta,omitempty"` // nil follows the running build until the user chooses a channel
	// SidebarW: the pages' sidebar width, the app's alone (otae-c, 2026-12-07: it was each
	// Iridium's, and changed as one switched); 0: each page its own.
	SidebarW int `json:"sidebarW,omitempty"`
	// HideLocal: 此电脑 not in the picker's list (the tray's 此电脑 › 隐藏; kumo, 2026-11-23).
	HideLocal bool `json:"hideLocal,omitempty"`
	// LoginItemGone: the login item a former 登录时打开 left was taken away (dropLoginItem).
	LoginItemGone bool    `json:"loginItemGone,omitempty"`
	Zoom          float64 `json:"zoom,omitempty"` // the window's, as last set (⌘= ⌘- ⌘0); 0: 1
	// Frame: the one window's place and size, before Windows: read once into its first.
	Frame Frame `json:"frame,omitzero"`
	// Windows: the windows with a rail as last left open (kumo #185), in the order they were made:
	// each one's place and size and the Iridium it showed, opened again at the next start.
	Windows []WinPlace `json:"windows,omitempty"`
	// FrontWindow: which of Windows was used last, in front at the next start.
	FrontWindow int   `json:"frontWindow,omitempty"`
	HubFrame    Frame `json:"hubFrame,omitzero"` // the standalone inbox/favorites window's place and size
	// NoServer: no Iridium of this computer's own (ir server off, ir start --no-server).
	NoServer        bool      `json:"noServer,omitempty"`
	DoNotDisturb    bool      `json:"doNotDisturb,omitempty"`
	HideDock        bool      `json:"hideDock,omitempty"`
	HideMenuBarIcon bool      `json:"hideMenuBarIcon,omitempty"`
	MenuBarBadge    string    `json:"menuBarBadge,omitempty"` // "" / "number", "dot", or "off"
	RailTilt        string    `json:"railTilt,omitempty"`     // left, straight, right (default)
	RailAt          string    `json:"railAt,omitempty"`       // where the rail is: left (""), top
	RailHidden      bool      `json:"railHidden,omitempty"`   // the rail put away, a key at the window's top left to bring it back
	HubPinned       bool      `json:"hubPinned,omitempty"`
	Shortcuts       Shortcuts `json:"shortcuts,omitzero"`
	// RailMixed: the rail is the list in its order, this computer's where it was added or dragged
	// to (kumo, 2026-12-15). A file from before had the rail put it first whatever the list said:
	// read once, it is moved there (migrateRail), as it was seen.
	RailMixed bool `json:"railMixed,omitempty"`
}

func (c Config) betaOn() bool {
	if c.Beta != nil {
		return *c.Beta
	}
	return version.IsBeta(version.Version)
}

var cfgMu sync.Mutex

// configPath is the app's file: in the user's config directory, or IR_APP_CONFIG (tests).
func configPath() (string, error) {
	if p := os.Getenv("IR_APP_CONFIG"); p != "" {
		return p, nil
	}
	d, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "Iridium", "app.json"), nil
}

func loadConfig() (Config, error) {
	var c Config
	p, err := configPath()
	if err != nil {
		return c, err
	}
	b, err := readAppFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		c.RailMixed = true
		return c, nil
	}
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return c, err
	}
	c.migrateRail()
	c.migrateFrame()
	if c.RailAt == "right" { // no rail at the right (kumo #303): at the left
		c.RailAt = ""
	}
	return c, nil
}

// migrateFrame makes the one frame of before the first window's; the next save leaves it out.
func (c *Config) migrateFrame() {
	if len(c.Windows) == 0 && c.Frame.W > 0 {
		c.Windows = []WinPlace{{Frame: c.Frame, Server: c.Current}}
	}
	c.Frame = Frame{}
}

// WinPlace is a window with a rail as it was left: where, how large, showing which Iridium ("":
// the app's own page).
type WinPlace struct {
	Frame  Frame  `json:"frame,omitzero"`
	Server string `json:"server,omitempty"`
}

// migrateRail puts this computer's Iridium first in a list from before RailMixed, where the rail
// showed it; the next save keeps it so, and from then on the list's order is the rail's.
func (c *Config) migrateRail() {
	if c.RailMixed {
		return
	}
	c.RailMixed = true
	if i := slices.IndexFunc(c.Servers, func(s Server) bool { return s.Local }); i > 0 {
		l := c.Servers[i]
		c.Servers = slices.Insert(slices.Delete(c.Servers, i, i+1), 0, l)
	}
}

func saveConfig(c Config) error {
	p, err := configPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(c, "", "  ")
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	return replaceAppFile(tmp, p)
}

// update changes the config on disk under its lock.
func updateConfig(f func(*Config)) (Config, error) {
	cfgMu.Lock()
	defer cfgMu.Unlock()
	c, err := loadConfig()
	if err != nil {
		return c, err
	}
	f(&c)
	return c, saveConfig(c)
}

// exists: has the app's file been written yet? Not: the app's first start.
func configExists() bool {
	p, err := configPath()
	if err != nil {
		return false
	}
	_, err = os.Stat(p)
	return err == nil
}

// setLocal has this computer's Iridium at address in the list, after the others when it is new
// (the rail is the list's order: the one added first is first); shown says it is the one in the
// window. An address it had before (its public address turned on or off) is replaced in place.
func (c *Config) setLocal(address string, shown bool) {
	if l := c.local(); l != nil {
		if c.Current == l.URL {
			c.Current = address
		}
		l.URL = address
		// Another entry at that address would be the same one twice: 移除 on either took both.
		c.Servers = slices.DeleteFunc(c.Servers, func(s Server) bool { return !s.Local && s.URL == address })
	} else {
		c.Servers = append(slices.DeleteFunc(c.Servers, func(s Server) bool { return s.URL == address }), Server{URL: address, Local: true})
	}
	if shown {
		c.Current = address
	}
}

// local is this computer's own Iridium in the list; nil: not there.
func (c *Config) local() *Server {
	for i := range c.Servers {
		if c.Servers[i].Local {
			return &c.Servers[i]
		}
	}
	return nil
}

// add puts address in the list (once) and makes it the one shown.
func (c *Config) add(address string) {
	if !slices.ContainsFunc(c.Servers, func(s Server) bool { return s.URL == address }) {
		c.Servers = append(c.Servers, Server{URL: address})
	}
	c.Current = address
}

// current is the address shown in the window: the chosen one, else the first.
func (c *Config) current() string {
	if c.Current != "" && slices.ContainsFunc(c.Servers, func(s Server) bool { return s.URL == c.Current }) {
		return c.Current
	}
	if len(c.Servers) > 0 {
		return c.Servers[0].URL
	}
	return ""
}

// normalize is an address as the list keeps one.
func normalize(s string) (string, error) { return iraddr.Address(s) }

// label is s as the app's lists say it: its name here, else its address.
func (s Server) label() string {
	if s.Title != "" {
		return s.Title
	}
	return hostOf(s.URL)
}

func (c *Config) remove(address string) {
	c.Servers = slices.DeleteFunc(c.Servers, func(s Server) bool { return s.URL == address })
	if c.Current == address {
		c.Current = ""
	}
}

// server is address's entry, for changing in place; nil: not in the list.
func (c *Config) server(address string) *Server {
	for i := range c.Servers {
		if c.Servers[i].URL == address {
			return &c.Servers[i]
		}
	}
	return nil
}

// Frame is a window's place and size.
type Frame struct {
	X, Y, W, H int
}

// defaultFrame is a window's first size, in the middle of the main screen.
var defaultFrame = Frame{W: 1260, H: 800}

// or is f, or d where f is too small for a window with a rail.
func (f Frame) or(d Frame) Frame {
	if f.W < 420 || f.H < 480 {
		return d
	}
	return f
}
