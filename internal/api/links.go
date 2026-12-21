package api

import "slices"

// ServerLink is a Link from this Iridium out to another one, B (docs/link.md), as listed (GET
// /v1/internal/serverlinks, and Apps.Links): never its TOKEN.
type ServerLink struct {
	Confirm string            `json:"confirm,omitempty"`
	On      bool              `json:"on"`
	ID      string            `json:"id"`
	Name    string            `json:"name"`
	URL     string            `json:"url"`
	Offered []ServerLinkOffer `json:"offered"`
	// App: B as an app here (its logins: who spoke there); "" none yet.
	App string `json:"app,omitempty"`
	// Connected: its event stream to B is up now; Updating: B is restarting for an update while
	// disconnected; Path is "direct" or "public" when connected, Latency is the latest RTT in
	// milliseconds (0 if unmeasured); Error: why the last try failed.
	Connected bool       `json:"connected"`
	Updating  bool       `json:"updating,omitempty"`
	Path      string     `json:"path,omitempty"`
	Latency   int64      `json:"latency,omitempty"`
	Via       *DirectVia `json:"via,omitempty"`
	Error     string     `json:"error,omitempty"`
	// Pairing: it has no TOKEN yet: "asking" (B not asked yet), "pending" (a person at B is to
	// allow it: Code is what both sides show), "denied", "expired", "refused" (Error says why).
	Pairing string `json:"pairing,omitempty"`
	Code    string `json:"code,omitempty"`
	// Refusal: B's code for a pairing it refused ("name_taken": As is another's there).
	Refusal string `json:"refusal,omitempty"`
	// As: this Iridium's name at B, what it pairs by.
	As string `json:"as,omitempty"`
	// Taken: B is no app here yet, Name being another app's here (one a link removed left, say):
	// never taken over; that app renamed or removed, B is made at the next dial.
	Taken bool `json:"taken,omitempty"`
	// TakenOwn: that other is this Iridium's own name (PUT internal/name renames it).
	TakenOwn bool `json:"takenOwn,omitempty"`
	// Declined: folder groups B declined (不接受此共享): not shared.
	Declined []int64 `json:"declined,omitempty"`
}

// ServerLinkOffer is an agent offered to B: a login of this Iridium's app there (Login: its ID
// there), answered here by a kind of agent (never a role: kumo, 2026-12-06), working
// in Cwd ("" the channel's own folder). State, how the login stands at B: "ok" approved,
// "pending" waiting for a person there, "" not asked yet, else why it failed.
type ServerLinkOffer struct {
	Login string `json:"login"`
	Agent Agent  `json:"agent,omitempty"`
	Cwd   string `json:"cwd,omitempty"`
	State string `json:"state,omitempty"`
}

// NewServerLink is POST /v1/internal/serverlinks: B's address (URL).
// Token, the TOKEN of an app made at B by hand; none, it pairs at B: a person there allows it by
// the code both sides show, named As there ("" this Iridium's own name).
type NewServerLink struct {
	V     int        `json:"v,omitempty"`
	Back  *LinkScope `json:"back,omitempty"`
	Name  string     `json:"name,omitempty"`
	URL   string     `json:"url"`
	Token string     `json:"token,omitempty"`
	As    string     `json:"as,omitempty"`
	// Users: optional initial access grants for peer logins applied when pairing finishes (#186, #190).
	// Coexists with the confirmer auto-getting Admin; if the confirmer is listed, their entry wins.
	Users []MachineMember `json:"users,omitempty"`
}

// ServerLinkPatch is PATCH /v1/internal/serverlinks/{id}: what is changed of a link (absent:
// as it is).
type ServerLinkPatch struct {
	On *bool `json:"on,omitempty"`
	// Declined: those B declined made these (an Admin clearing one re-enables it).
	Declined *[]int64 `json:"declined,omitempty"`
}

type LinkAccess struct {
	OS      string      `json:"os,omitempty"` // darwin | linux | windows
	Offered []string    `json:"offered"`
	Folders []LinkGroup `json:"folders,omitempty"`
	On      bool        `json:"on"`
	All     bool        `json:"all"`
	Groups  []int64     `json:"groups"`
	// Declined: folder groups this one declined (Link.Declined): not shared.
	Declined []int64         `json:"declined,omitempty"`
	Users    []MachineMember `json:"users"`
}

// Shares: group g is shared on this Link: on, and g one of its groups, or all shared and g not
// declined (不接受此共享). Used by the receiving node on its cached snapshot (supports both new
// ceilingless providers sending All=true and legacy providers sending explicit Groups).
func (a LinkAccess) Shares(g int64) bool {
	return a.On && g != 0 && (a.All && !slices.Contains(a.Declined, g) || slices.Contains(a.Groups, g))
}

// LinkScope marks a two-way Link pairing request or confirmation (non-nil means share back).
type LinkScope struct{}

// ConfirmLink answers a private confirmation. An admin grants a return Link
// only with an explicit Back ({}). Omitted or null means receive only.
// Later and non-admin confirmations leave any proposed return for approval.
type ConfirmLink struct {
	Later bool       `json:"later,omitempty"`
	Code  string     `json:"code"`
	Back  *LinkScope `json:"back,omitempty"`
}

// LinkGroup is a folder group as a Link shows it to the other node: its avatar (a path at the
// node that shares it, made one of the receiving node's as it reaches a page there) and its
// folder colour, as the sidebar draws it.
type LinkGroup struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Avatar string `json:"avatar,omitempty"`
	Color  Color  `json:"color,omitempty"`
}
type LinkConfirmation struct {
	Login string     `json:"login"`
	Name  string     `json:"name"`
	By    PairLogin  `json:"by"`
	Back  *LinkScope `json:"back,omitempty"`
	Admin bool       `json:"admin"`
}

// DirectVia identifies the local interface and address/prefix carrying a direct Link connection.
type DirectVia struct {
	// If is always the single interface name carrying this connection.
	If   string `json:"if,omitempty"`
	Addr string `json:"addr"`
}
