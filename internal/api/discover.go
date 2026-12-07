package api

// Workspace is a folder group (Satori's guild): the folder sessions are in, made as the first goes
// there (the user, 2026-11-08: no workspaces made by hand); a session's Workspace 0 is none (未归类:
// one with no folder).
type Workspace struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Path string `json:"path"`
	// Only: it holds only the sessions right in its folder (/, a home, a drive's root at another
	// machine, one split before splitting went, 2026-12-01: kept so), none in a folder under it.
	Only bool `json:"only,omitempty"`
	// Folders: the other folders given it (a worktree, say), held as its own is.
	Folders []string `json:"folders,omitempty"`
	// Gone: its folder, on this machine, is not on disk (docs/workspaces.md: its channels still
	// listed, only 移除 offered; made again, it is back).
	Gone bool `json:"gone,omitempty"`
}

// FolderGroup is a folder set apart in its workspace (分组, docs/workspaces.md): its path as
// grouped, its name. Its colour, pin and order are its FolderMark's.
type FolderGroup struct {
	Path string `json:"path"`
	Name string `json:"name"`
	Gone bool   `json:"gone,omitempty"` // as Workspace's
}

// NewWorkspace sets a folder apart as a workspace (POST /v1/internal/guilds). Name "": the
// folder's. Merge: the workspaces in it become its groups (else 409 has_workspaces).
type NewWorkspace struct {
	Path  string `json:"path"`
	Name  string `json:"name,omitempty"`
	Merge bool   `json:"merge,omitempty"`
}

// WorkspaceFolder is one folder of a workspace's (POST /v1/internal/guilds/{id}/folders), or a
// group's (POST /v1/internal/groups, Name "" the folder's).
type WorkspaceFolder struct {
	Path string `json:"path"`
	Name string `json:"name,omitempty"`
}

// ScratchDir is the scratch folder's name in a computer's home: ~/Iridium, %USERPROFILE%\Iridium.
const ScratchDir = "Iridium"

// Guilds is the carried state "guilds": the folder groups in the order they were dragged to (those
// never dragged after them, newest last), those with no session shown too; and the folders marked
// by hand.
type Guilds struct {
	Guilds  []Workspace   `json:"guilds"`
	Groups  []FolderGroup `json:"groups"`
	Folders []FolderMark  `json:"folders"`
}

// FolderMark is what was put on a workspace's or a group's folder by hand, by its path as grouped
// (Session's cwd, or "<machine>:<cwd>"): its colour tag; Order, the key a group was dragged to
// among its workspace's groups, else it goes by when it was set (none is pinned: otae-c,
// 2026-12-07).
// Satori's channel.list gives each folder sessions are in as a category channel (folder:<path>)
// with its mark in _data.
type FolderMark struct {
	Path  string  `json:"path"`
	Color Color   `json:"color,omitempty"`
	Order float64 `json:"order,omitempty"`
}

// FolderPatch marks a folder (Satori's channel.update of its category, _data); a field left out
// stays. Color "" takes the tag off (a folder here only: an absolute path); Order 0 the key.
type FolderPatch struct {
	Color *Color   `json:"color,omitempty"`
	Order *float64 `json:"order,omitempty"`
}

// GuildPatch changes a folder group (PATCH /v1/internal/guilds/{id}); a field left out stays.
// Position: its place among the groups, 0 first (as the carried "guilds" lists them).
type GuildPatch struct {
	Name     *string `json:"name,omitempty"`
	Position *int    `json:"position,omitempty"`
}

// SessionPatch changes what lies over a session; a field left out stays. Name "" takes the name
// off. Workspace is refused: a session or channel is listed by its folder, never moved
// (docs/workspaces.md). Color "" takes the
// colour tag off. ByAgent: Name is the session's agent's (ir rename from a session), which does
// not replace a name the user gave (409) and is cleaned as a title line is. Order: the key it was
// dragged to among those beside it (Session.Order); 0 takes it off. Archived archives (or brings
// back) the sessions hung under it too, all the way down. Detach takes it out from under its
// launcher: it goes in its own folder's group, put there by hand, so it is Own from now on.
type SessionPatch struct {
	Name    *string `json:"name,omitempty"`
	ByAgent bool    `json:"byAgent,omitempty"`
	// By: who asks it (agent:<session>, or a person's ID), set by the server, never read from a
	// request: a channel keeps who named it.
	By        string   `json:"-"`
	Pinned    *bool    `json:"pinned,omitempty"`
	Archived  *bool    `json:"archived,omitempty"`
	Workspace *int64   `json:"workspace,omitempty"`
	Color     *Color   `json:"color,omitempty"`
	Order     *float64 `json:"order,omitempty"`
	Detach    *bool    `json:"detach,omitempty"`
}

// Folders is one folder's subfolders for the picker: names only, no hidden ones, sorted. Parent
// is "" at the top of what may be listed.
type Folders struct {
	Path    string   `json:"path"`
	Parent  string   `json:"parent,omitempty"`
	Folders []string `json:"folders"`
}

// NewFolder makes folder Name in Path, a place (名字:路径; no prefix: the caller's own place). A
// computer's paths are '/'-separated, as GET /v1/internal/folders gives them.
type NewFolder struct {
	Path string `json:"path"`
	Name string `json:"name"`
	// Machine: deprecated (before 0.3), Path's computer apart; write Path as 名字:路径.
	Machine string `json:"machine,omitempty"`
}

// FolderReply is the folder made.
type FolderReply struct {
	Path string `json:"path"`
}
