// Package access is what the interactive terminals may do: everything, every
// terminal alike (the user, 2026-11-08), Claude as any other agent; what an app or login may use
// is its Perms (agents and folders, internal/server/perms.go).
package access

import (
	"cmp"
	"errors"
	"slices"
	"strings"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/fault"
)

// Need is the right a refusal lacks (docs/access.md "拒绝"; kumo, 2026-12-15).
type Need int

const (
	NeedRule   Need = iota // none: a rule that holds for everyone
	NeedLogin              // a login: this machine's ir or window speaks as no one
	NeedPerson             // a person, in person: not an agent's ir
	NeedHost               // this machine's own ir or window
	NeedMember             // one of the channel's people
	NeedGroups             // the channel's folder group given (User[Guild] of it)
	NeedUser               // User: every folder group
	NeedAdmin              // Admin
	NeedBash               // Member
	NeedICU                // Computer Use: of a computer, its roster's own; of the host, NeedBash
	NeedShared             // the channel's folder group shared with the caller's Link
	NeedOwner              // the computer's owner
)

// Denied is a refusal for access; the server answers 403 with its text. Where it is made, What,
// Need and Rule say what was refused and why; the server (Server.deny) fills Lacks, As and Grant
// from the caller, so every refusal reads the same:
//
//	<What> is refused: it needs <Lacks>; <Rule>. You act here as <As>; <Grant>.
type Denied struct {
	What string // the act refused: "adding an existing session to a channel"
	Need Need   // the right it lacks
	Rule string // the rule, where Need alone does not tell it

	Lacks string // Need in words, at this Iridium: "Member on otae"
	As    string // whom the caller acts as here: "kumo of Kumo-2 through its Link, with User"
	Grant string // who can grant it, and where

	// Asks: the computer (its ID) whose owner is asked to let this through as it is told; AsksFor
	// the person it is for ("<node>/<login>").
	Asks, AsksFor string

	// Kind: its cause in the register, where it is not no_permission alone.
	Kind *fault.Kind

	// Said: a refusal as another Iridium told it, whole (its own As and Grant in it).
	Said string

	of *Denied // the refusal this one tells for a caller (For): errors.Is of it
}

// Told is a refusal another Iridium told, its words whole.
func Told(text string) *Denied { return &Denied{Said: text} }

func (d *Denied) Error() string {
	if d.Said != "" {
		return d.Said
	}
	var b strings.Builder
	b.WriteString(upper(cmp.Or(d.What, "this")))
	b.WriteString(" is refused")
	why := d.Rule
	if d.Lacks != "" {
		why = "it needs " + d.Lacks + join("; ", d.Rule)
	}
	if why != "" {
		b.WriteString(": " + why)
	}
	b.WriteString(".")
	if d.As != "" {
		b.WriteString(" You act here as " + d.As + join("; ", d.Grant) + ".")
	} else if d.Grant != "" {
		b.WriteString(" " + upper(d.Grant) + ".")
	}
	return b.String()
}

// Fault is why, as the register has it: Kind, else no_permission.
func (d *Denied) Fault() *fault.Kind { return cmp.Or(d.Kind, fault.NoPermission) }

// Told reports whether d is told for a caller already (For), or another Iridium's (Said).
func (d *Denied) Told() bool { return d.Said != "" || d.As != "" }

// For is d told for one caller: lacks, as and grant filled. It is d by errors.Is.
func (d *Denied) For(lacks, as, grant string) *Denied {
	c := *d
	c.Lacks, c.As, c.Grant = lacks, as, grant
	c.of = d.base()
	return &c
}

// Because is d with its rule said for this case.
func (d *Denied) Because(rule string) *Denied {
	c := *d
	c.Rule = rule
	c.of = d.base()
	return &c
}

// Doing is d with the act refused named (where it was made for many).
func (d *Denied) Doing(what string) *Denied {
	c := *d
	c.What = what
	c.of = d.base()
	return &c
}

func (d *Denied) base() *Denied {
	if d.of != nil {
		return d.of
	}
	return d
}

// Is: d was told from target (For, Doing).
func (d *Denied) Is(target error) bool {
	t, ok := target.(*Denied)
	return ok && d.of != nil && t == d.of
}

// IsDenied reports whether err is (or wraps) a Denied.
func IsDenied(err error) bool {
	var d *Denied
	return errors.As(err, &d)
}

// ErrManage refuses managing this Iridium (its settings, roster, roles…) to one not an admin.
var ErrManage = &Denied{What: "managing this", Need: NeedAdmin}

// A bound pair (docs/link.md "账号绑定") is one person on each machine: its grant there is the
// higher of what that machine gives each of the two logins.

// Grant is a machine's grant to a login (store.Access, api.MachineGrant).
type Grant = api.MachineGrant

// Higher is one person's grant of the two a machine gives it: each right either gives, the
// groups of both.
func Higher(a, b Grant) Grant {
	out := Grant{Admin: a.Admin || b.Admin, Bash: a.Bash || b.Bash, ICU: a.ICU || b.ICU, All: a.All || b.All, ShareLink: a.ShareLink || b.ShareLink}
	switch {
	case slices.Contains(a.Harness, api.AllHarness) || slices.Contains(b.Harness, api.AllHarness):
		out.Harness = []string{api.AllHarness}
	default:
		out.Harness = slices.Clone(a.Harness)
		for _, k := range b.Harness {
			if !slices.Contains(out.Harness, k) {
				out.Harness = append(out.Harness, k)
			}
		}
	}
	if !out.All {
		out.Guilds = slices.Clone(a.Guilds)
		for _, g := range b.Guilds {
			if !slices.Contains(out.Guilds, g) {
				out.Guilds = append(out.Guilds, g)
			}
		}
		slices.Sort(out.Guilds)
	}
	return out
}

// FromHost is a host grant as a Link roster has it: the Master's is Member, the others keep
// their Admin/Bash/ShareLink role without leaking local folder groups or Harness onto the Link.
// Which folder groups and Harnesses cross a Link is configured exclusively on the Link's own
// member rows (link:<id>).
func FromHost(master bool, g Grant) Grant {
	if master {
		return Grant{Admin: true, Bash: true, ShareLink: true}
	}
	return Grant{Admin: g.Admin, Bash: g.Bash, ShareLink: g.ShareLink}
}

// ToHost is a Link roster grant as the host has it: the member's own folder groups and Harness
// (never admin or bash), excluding any folder groups the peer declined.
func ToHost(g Grant, declined []int64) Grant {
	h := slices.Clone(g.Harness)
	if g.All {
		return Grant{All: true, Harness: h}
	}
	var out []int64
	for _, x := range g.Guilds {
		if !slices.Contains(declined, x) {
			out = append(out, x)
		}
	}
	return Grant{Guilds: out, Harness: h}
}

// Tier names a grant's tier as the page does: master, admin, user, guilds, "" none (#206).
func Tier(master bool, g Grant) string {
	switch {
	case master:
		return "master"
	case g.Admin || g.Bash:
		return "admin"
	case g.All:
		return "user"
	case len(g.Guilds) > 0:
		return "guilds"
	}
	return ""
}

func join(sep, s string) string {
	if s == "" {
		return ""
	}
	return sep + s
}

func upper(s string) string {
	if s == "" || s[0] < 'a' || s[0] > 'z' {
		return s
	}
	return string(s[0]-'a'+'A') + s[1:]
}
