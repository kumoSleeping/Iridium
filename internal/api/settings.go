package api

// Settings is GET /v1/internal/settings: the config file's fields the settings page edits (plan "运行",
// "网页"). PUT /v1/internal/settings takes a SettingsPatch and answers the whole again.
type Settings struct {
	// IdleReap: a hosted agent idle this long is stopped (its session stays), as "1h"; "0" never.
	IdleReap string `json:"idleReap"`
	// Modes: the approval mode a new session of each agent starts in; an agent left out starts in
	// its own default.
	Modes map[string]string `json:"modes"`
	// Lang: the user's language, as a web page's settings last set it ("zh", "en"; "" not yet):
	// hosted agents are told it from their next start.
	Lang string `json:"lang"`
	// Beta: Beta 更新, betas (b.1a2b3c4) offered as updates too, wherever the update is looked
	// for (config update.beta; kumo, 2026-12-09). Off: stable releases only.
	Beta bool `json:"beta"`
	// Sync: 同步更新, the linked Iridiums (their apps here) this one updates with, both ways (config
	// update.sync; docs/link.md "同步更新"); set by PUT internal/apps/{id}/sync, never here.
	Sync []string `json:"sync"`
	// LinkOrder: preferred display order of linked Iridiums (peer app IDs, or link IDs before
	// pairing), applied across settings, invite panels, role pickers, and file browser.
	LinkOrder []string `json:"linkOrder"`
	// LinkDirect: optional LAN/loopback direct-connection settings and current network snapshot.
	LinkDirect LinkDirectSettings `json:"linkDirect"`
}

// DirectNet identifies a network by default gateway MAC (lowercase aa:bb:cc:dd:ee:ff)
// or "if:<iface>" when an interface genuinely has no default gateway.
type DirectNet struct {
	GW   string `json:"gw"`
	Name string `json:"name,omitempty"`
	// If is the interface name for display; when multiple NICs share one gateway MAC it may contain
	// space-separated interface names.
	If    string   `json:"if,omitempty"`
	Addrs []string `json:"addrs,omitempty"`
	Auto  bool     `json:"auto,omitempty"` // true on Windows Private / Domain networks
}

// LinkDirectSettings is the direct-link section of Settings.
type LinkDirectSettings struct {
	On      bool        `json:"on"`
	Port    int         `json:"port,omitempty"`
	Nets    []DirectNet `json:"nets"`
	AnyNet  bool        `json:"anynet,omitempty"`
	Current []DirectNet `json:"current,omitempty"`
}

// LinkDirectPatch updates direct-link settings; absent fields are left unchanged.
type LinkDirectPatch struct {
	On     *bool        `json:"on,omitempty"`
	Nets   *[]DirectNet `json:"nets,omitempty"`
	AnyNet *bool        `json:"anynet,omitempty"`
}

// SyncSet is PUT /v1/internal/apps/{id}/sync: 同步更新 with that Iridium on or off, on both sides.
type SyncSet struct {
	On bool `json:"on"`
}

// SettingsPatch changes what it gives and nothing else. A mode "" goes back to the agent's own.
type SettingsPatch struct {
	IdleReap   *string           `json:"idleReap,omitempty"`
	Modes      map[string]string `json:"modes,omitempty"`
	Lang       *string           `json:"lang,omitempty"`
	Beta       *bool             `json:"beta,omitempty"`
	LinkOrder  *[]string         `json:"linkOrder,omitempty"`
	LinkDirect *LinkDirectPatch  `json:"linkDirect,omitempty"`
}
