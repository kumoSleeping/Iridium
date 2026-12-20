package desktop

import (
	"cmp"
	"encoding/json"
	"maps"
	"net/url"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/kumoSleeping/iridium/internal/computer/join"
	"github.com/kumoSleeping/iridium/internal/version"
)

// ConsoleProcSample mirrors procmon.Sample for #console telemetry.
type ConsoleProcSample struct {
	At           int64   `json:"at"`
	CPUPercent   float64 `json:"cpuPercent"`
	MemBytes     uint64  `json:"memBytes"`
	ReadBPS      uint64  `json:"readBps"`
	WriteBPS     uint64  `json:"writeBps"`
	PhysReadBPS  uint64  `json:"physReadBps,omitempty"`
	PhysWriteBPS uint64  `json:"physWriteBps,omitempty"`
	Procs        int     `json:"procs"`
}

// ConsoleProcTarget mirrors procmon.TargetSnapshot.
type ConsoleProcTarget struct {
	ID        string              `json:"id"`
	Name      string              `json:"name"`
	Kind      string              `json:"kind"`
	State     string              `json:"state"`
	AutoStart bool                `json:"autoStart,omitempty"`
	Restart   string              `json:"restart,omitempty"`
	Cron      string              `json:"cron,omitempty"`
	Latest    ConsoleProcSample   `json:"latest"`
	History   []ConsoleProcSample `json:"history"`
}

// ConsoleProcSnapshot mirrors procmon.Snapshot.
type ConsoleProcSnapshot struct {
	At      int64               `json:"at"`
	Total   ConsoleProcSample   `json:"total"`
	History []ConsoleProcSample `json:"history"`
	Targets []ConsoleProcTarget `json:"targets"`
}

type ConsoleShellMod struct {
	On       bool     `json:"on"`
	Exec     bool     `json:"exec"`
	AllRoots bool     `json:"allRoots"`
	Roots    []string `json:"roots"`
}

type ConsoleICUMod struct {
	On           bool   `json:"on"`
	ActiveWindow string `json:"activeWindow,omitempty"`
	TCCOk        bool   `json:"tccOk"`
}

type ConsoleAgentMod struct {
	On          bool     `json:"on"`
	Picked      []string `json:"picked"`
	ActiveTurns int      `json:"activeTurns,omitempty"`
}

type ConsoleWebMod struct {
	On        bool   `json:"on"`
	Addr      string `json:"addr,omitempty"`
	PublicOn  bool   `json:"publicOn"`
	PublicURL string `json:"publicUrl,omitempty"`
}

type ConsoleMods struct {
	Shell ConsoleShellMod `json:"shell"`
	ICU   ConsoleICUMod   `json:"icu"`
	Agent ConsoleAgentMod `json:"agent"`
	Web   ConsoleWebMod   `json:"web"`
}

type ConsoleAgent struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Color string `json:"color,omitempty"`
	Ready bool   `json:"ready"`
}

type ConsoleShortcuts struct {
	Global   string `json:"global,omitempty"`
	Previous string `json:"previous"`
	Next     string `json:"next"`
	Digits   string `json:"digits"`
}

type ConsoleUpdate struct {
	Available  string `json:"available,omitempty"`
	Updating   bool   `json:"updating,omitempty"`
	Pct        *int   `json:"pct,omitempty"`
	Error      string `json:"error,omitempty"`
	Notice     string `json:"notice,omitempty"`
	CanRestart bool   `json:"canRestart,omitempty"`
	Beta       *bool  `json:"beta,omitempty"`
}

type ConsolePrefs struct {
	Theme           string           `json:"theme"`
	Fun             bool             `json:"fun"`
	Lang            string           `json:"lang"`
	Tint            string           `json:"tint"`
	RailTint        string           `json:"railTint"`
	FaceRim         string           `json:"faceRim"`
	Zoom            float64          `json:"zoom"`
	RailAt       string           `json:"railAt"`
	RailTilt     string           `json:"railTilt"`
	DND          bool             `json:"dnd"`
	HideDock        bool             `json:"hideDock"`
	MenuBarIcon     bool             `json:"menuBarIcon"`
	MenuBarBadge    string           `json:"menuBarBadge"`
	Shortcuts       ConsoleShortcuts `json:"shortcuts"`
	Update          ConsoleUpdate    `json:"update"`
}

type ConsolePeer struct {
	URL              string   `json:"url"`
	Name             string   `json:"name"`
	Title            string   `json:"title,omitempty"`
	Host             string   `json:"host,omitempty"`
	Face             string   `json:"face,omitempty"`
	RTT              int      `json:"rtt,omitempty"`
	Online           bool     `json:"online,omitempty"`
	LoggedIn         bool     `json:"loggedIn,omitempty"`
	UserName         string   `json:"userName,omitempty"`
	UserAvatar       string   `json:"userAvatar,omitempty"`
	Computer         string   `json:"computer,omitempty"`
	NameNote         string   `json:"nameNote,omitempty"`
	AlwaysAllow      bool     `json:"alwaysAllow,omitempty"`
	Roots            []string `json:"roots"`
	ApprovalReminder string   `json:"approvalReminder,omitempty"`
	MentionReminder  string   `json:"mentionReminder,omitempty"`
	Shell            bool     `json:"shell"`
	Exec             bool     `json:"exec"`
	ICU              bool     `json:"icu"`
	Agent            bool     `json:"agent"`
}

// ConsoleState is the payload pushed to mygo://localhost (#console and #prefs).
type ConsoleState struct {
	Host    string               `json:"host"`
	Version string               `json:"version"`
	OS      string               `json:"os,omitempty"`
	Theme   string               `json:"theme,omitempty"`
	Lang    string               `json:"lang,omitempty"`
	Mod     ConsoleMods          `json:"mod"`
	Agents  []ConsoleAgent       `json:"agents"`
	Peers   []ConsolePeer        `json:"peers"`
	Proc    *ConsoleProcSnapshot `json:"proc,omitempty"`
	Prefs   *ConsolePrefs        `json:"prefs,omitempty"`
}

// consoleMem holds transient console UI state and the procmon telemetry provider.
// Module and per-peer toggles are persisted directly in app.json (Config) so the runtime
// service and future starts follow them identically.
type consoleMem struct {
	mu          sync.Mutex
	publicOn    bool
	noticeText  string
	noticeUntil time.Time
	procFn      func() *ConsoleProcSnapshot
}

func defaultConsoleAgents() []ConsoleAgent {
	return []ConsoleAgent{
		{ID: "claude", Name: "Claude", Color: "#d97757", Ready: true},
		{ID: "codex", Name: "Codex", Color: "#10a37f", Ready: true},
		{ID: "pi", Name: "pi", Color: "#6366f1", Ready: true},
		{ID: "dsh", Name: "DSH", Color: "#3b82f6", Ready: true},
		{ID: "agy", Name: "Antigravity", Color: "#8b5cf6", Ready: true},
		{ID: "opencode", Name: "OpenCode", Color: "#0e7490", Ready: true},
	}
}

func localAddrHost(c Config) string {
	if l := c.local(); l != nil {
		if u, err := url.Parse(l.URL); err == nil && u.Host != "" {
			return u.Host
		}
	}
	return "127.0.0.1:7810"
}

func deriveShellSummary(c Config) (execOn, allRoots bool, roots []string) {
	execOn = true
	allRoots = true
	roots = []string{}
	for _, s := range c.Servers {
		if s.Local {
			continue
		}
		if s.NoShell {
			execOn = false
		}
		if len(s.Roots) > 0 {
			allRoots = false
			for _, r := range s.Roots {
				if !slices.Contains(roots, r) {
					roots = append(roots, r)
				}
			}
		}
	}
	return execOn, allRoots, roots
}

// consoleState builds the current ConsoleState for #console and #prefs (pre-injected on open and pushed on updates).
func (u *ui) consoleState(c Config) ConsoleState {
	u.console.mu.Lock()
	publicOn := u.console.publicOn
	procFn := u.console.procFn
	notice := ""
	if time.Now().Before(u.console.noticeUntil) {
		notice = u.console.noticeText
	}
	u.console.mu.Unlock()

	u.mu.Lock()
	notes := maps.Clone(u.nameNote)
	u.mu.Unlock()

	rec, running := RuntimeRecord()
	execOn, allRoots, roots := deriveShellSummary(c)
	icuWin := ""
	if running && rec.ICUState == "running" {
		icuWin = rec.ICUTarget
	}

	mod := ConsoleMods{
		Shell: ConsoleShellMod{
			On:       !c.ShellModOff,
			Exec:     execOn,
			AllRoots: allRoots,
			Roots:    roots,
		},
		ICU: ConsoleICUMod{
			On:           c.icuEnabled(),
			ActiveWindow: icuWin,
			TCCOk:        tccGranted(),
		},
		Agent: ConsoleAgentMod{
			On:     c.AgentOn || c.ServerMode == "link",
			Picked: c.pickedAgents(),
		},
		Web: ConsoleWebMod{
			On:       c.serverOn(),
			Addr:     localAddrHost(c),
			PublicOn: publicOn,
		},
	}

	peers := make([]ConsolePeer, 0, len(c.Servers))
	for _, s := range c.Servers {
		if s.Local {
			continue
		}
		link := rec.Links[s.URL]
		online := link.Up || strings.HasPrefix(rec.Joins[s.URL], "已连接") || strings.HasPrefix(rec.Joins[s.URL], "可访问")
		rtt := int(link.RTT)
		if !online {
			rtt = 0
		}
		peerRoots := s.Roots
		if peerRoots == nil {
			peerRoots = []string{}
		} else {
			peerRoots = slices.Clone(peerRoots)
		}
		peers = append(peers, ConsolePeer{
			URL:              s.URL,
			Name:             s.label(),
			Title:            s.Title,
			Host:             hostOf(s.URL),
			Face:             s.Face,
			RTT:              rtt,
			Online:           online,
			LoggedIn:         s.LoggedIn,
			UserName:         s.Name,
			UserAvatar:       s.Avatar,
			Computer:         s.computerName(),
			NameNote:         notes[s.URL],
			AlwaysAllow:      s.AlwaysAllow,
			Roots:            peerRoots,
			ApprovalReminder: cmp.Or(s.ApprovalReminder, "popup"),
			MentionReminder:  cmp.Or(s.MentionReminder, "notification"),
			Shell:            !s.Off && !c.ShellModOff,
			Exec:             !s.NoShell,
			ICU:              c.icuEnabled() && s.CU,
			Agent:            c.AgentOn && s.Link,
		})
	}

	var proc *ConsoleProcSnapshot
	if procFn != nil {
		proc = procFn()
	}

	theme := c.Theme
	if theme != "dark" && theme != "light" {
		theme = "auto"
	}
	sc := c.Shortcuts.effective()
	upd := ConsoleUpdate{CanRestart: true}
	if version.Tagged() {
		beta := c.betaOn()
		upd.Beta = &beta
	}
	if u.upd != nil {
		v := u.upd.view()
		switch v.Phase {
		case "ready":
			upd.Available = version.Short(v.Version)
		case "downloading":
			pct := v.Pct
			upd.Pct = &pct
		case "applying":
			upd.Updating = true
			if v.Pct >= 0 {
				pct := v.Pct
				upd.Pct = &pct
			}
		case "failed":
			upd.Error = v.Error
		default:
			upd.Notice = notice
		}
	} else if notice != "" {
		upd.Notice = notice
	}

	prefs := &ConsolePrefs{
		Theme:           theme,
		Fun:             c.Fun,
		Lang:            c.Lang,
		Tint:            c.Tint,
		RailTint:        c.railTint(),
		FaceRim:         c.FaceRim,
		Zoom:            zoomOf(c),
		RailAt:       c.railAt(),
		RailTilt:     c.railTilt(),
		DND:          c.DoNotDisturb,
		HideDock:        c.HideDock,
		MenuBarIcon:     !c.HideMenuBarIcon,
		MenuBarBadge:    cmp.Or(c.MenuBarBadge, "number"),
		Shortcuts: ConsoleShortcuts{
			Global:   sc.Global,
			Previous: sc.Previous,
			Next:     sc.Next,
			Digits:   sc.Digits,
		},
		Update: upd,
	}

	return ConsoleState{
		Host:    join.MachineName(),
		Version: version.Short(version.Version),
		OS:      runtime.GOOS,
		Theme:   theme,
		Lang:    c.Lang,
		Mod:     mod,
		Agents:  defaultConsoleAgents(),
		Peers:   peers,
		Proc:    proc,
		Prefs:   prefs,
	}
}

func (u *ui) pushConsole(p *mygo.Page, c Config) {
	if p == nil {
		return
	}
	reply(p, map[string]any{
		"console": u.consoleState(c),
		"theme":   c.Theme,
		"lang":    c.Lang,
	})
}

func (u *ui) pushAllConsoles(c Config) {
	for _, hp := range u.openConsolePages() {
		if p := hp.page(); p != nil {
			u.pushConsole(p, c)
		}
	}
}

func (u *ui) setConsoleUpdateNotice(text string, d time.Duration) {
	u.console.mu.Lock()
	u.console.noticeText = text
	u.console.noticeUntil = time.Now().Add(d)
	u.console.mu.Unlock()
}

// consoleAction handles ir:console:* messages from mygo://localhost/#console.
func (u *ui) consoleAction(p *mygo.Page, arg string) {
	sub, body, _ := strings.Cut(arg, ":")
	switch sub {
	case "hello":
		c, _ := loadConfig()
		u.pushConsole(p, c)
		u.tellChrome(p)
	case "tcc":
		showAccessibility()
	case "pickfolder":
		go u.consolePickFolder(p)
	case "mod":
		go u.consoleSetMod(p, body)
	case "peer":
		go u.consoleSetPeer(p, body)
	}
}

func (u *ui) consolePickFolder(p *mygo.Page) {
	dir, err := pickFolder(say("选择开放给远端的文件夹"))
	if err != nil || dir == "" {
		return
	}
	if c2, err := updateConfig(func(cfg *Config) {
		for i := range cfg.Servers {
			if !cfg.Servers[i].Local {
				if !slices.Contains(cfg.Servers[i].Roots, dir) {
					cfg.Servers[i].Roots = append(cfg.Servers[i].Roots, dir)
				}
			}
		}
	}); err == nil {
		u.joins.Sync(c2)
		u.pushConsole(p, c2)
		return
	}
	c, _ := loadConfig()
	u.pushConsole(p, c)
}

func (u *ui) consoleSetMod(p *mygo.Page, body string) {
	var req struct {
		Mod      string   `json:"mod"`
		On       *bool    `json:"on"`
		Exec     *bool    `json:"exec"`
		AllRoots *bool    `json:"allRoots"`
		Roots    []string `json:"roots"`
		Picked   []string `json:"picked"`
		PublicOn *bool    `json:"publicOn"`
	}
	if json.Unmarshal([]byte(body), &req) != nil {
		return
	}
	c, _ := loadConfig()
	switch req.Mod {
	case "shell":
		if c2, err := updateConfig(func(cfg *Config) {
			if req.On != nil {
				cfg.ShellModOff = !*req.On
			}
			for i := range cfg.Servers {
				if cfg.Servers[i].Local {
					continue
				}
				if req.Exec != nil {
					cfg.Servers[i].NoShell = !*req.Exec
				}
				if req.AllRoots != nil && *req.AllRoots {
					cfg.Servers[i].Roots = nil
				} else if req.Roots != nil {
					cfg.Servers[i].Roots = slices.Clone(req.Roots)
				}
			}
		}); err == nil {
			u.joins.Sync(c2)
			c = c2
		}
	case "icu":
		if c2, err := updateConfig(func(cfg *Config) {
			if req.On != nil {
				v := *req.On
				cfg.ICUOn = &v
			}
		}); err == nil {
			u.joins.Sync(c2)
			c = c2
		}
	case "agent":
		if c2, err := updateConfig(func(cfg *Config) {
			if req.On != nil {
				cfg.AgentOn = *req.On
				if !*req.On && cfg.ServerMode == "link" {
					cfg.ServerMode = "off"
				}
			}
			if req.Picked != nil {
				cfg.PickedAgents = slices.Clone(req.Picked)
			}
		}); err == nil {
			c = c2
		}
	case "web":
		if req.PublicOn != nil {
			u.console.mu.Lock()
			u.console.publicOn = *req.PublicOn
			u.console.mu.Unlock()
		}
		if req.On != nil {
			if *req.On {
				if err := SetServer(true); err == nil {
					if c2, _ := loadConfig(); c2.local() != nil {
						if st, _ := u.here.get(); st != localRunning {
							u.here.set(localStarting, nil)
						}
						go u.startLocal(c2.local().URL, appLog())
					}
				}
			} else {
				mode := "off"
				if c.AgentOn && slices.ContainsFunc(c.Servers, func(s Server) bool { return !s.Local && s.Link }) {
					mode = "link"
				}
				if err := SetServerMode(mode); err == nil {
					if l := c.local(); l != nil {
						u.leave(l.URL)
					}
				}
			}
		}
		c, _ = loadConfig()
	default:
		return
	}
	u.redraw()
	u.pushConsole(p, c)
}

func (u *ui) consoleSetPeer(p *mygo.Page, body string) {
	var req struct {
		URL string `json:"url"`
		Cap string `json:"cap"`
		On  bool   `json:"on"`
	}
	if json.Unmarshal([]byte(body), &req) != nil || req.URL == "" {
		return
	}
	c, _ := loadConfig()
	switch req.Cap {
	case "shell":
		if c2, err := updateConfig(func(cfg *Config) {
			if req.On {
				cfg.ShellModOff = false
			}
			if s := cfg.server(req.URL); s != nil && !s.Local {
				s.Off = !req.On
			}
		}); err == nil {
			u.joins.Sync(c2)
			c = c2
		}
	case "icu":
		if c2, err := updateConfig(func(cfg *Config) {
			if req.On {
				v := true
				cfg.ICUOn = &v
			}
			if s := cfg.server(req.URL); s != nil && !s.Local {
				s.CU = req.On
			}
		}); err == nil {
			u.joins.Sync(c2)
			c = c2
		}
	case "agent":
		if c2, err := updateConfig(func(cfg *Config) {
			if req.On {
				cfg.AgentOn = true
			}
			if s := cfg.server(req.URL); s != nil && !s.Local {
				s.Link = req.On
			}
		}); err == nil {
			c = c2
		}
	default:
		return
	}
	u.redraw()
	u.pushConsole(p, c)
}
