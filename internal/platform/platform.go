// Package platform is what differs by operating system: how a holder is started away from the
// daemon, stopped and looked at: systemd on Linux, a supervisor
// of each holder's own on macOS (Detached).
package platform

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"time"
)

// Unit is one holder to run away from the daemon, so restarting the daemon leaves it running.
type Unit struct {
	Name string   // unique while it runs: iridium-hold-<session>; tests use iridium-test-*
	Argv []string // the holder's command line, absolute path first
	// Runs after the holder ends, however it ends, with EXIT_CODE and EXIT_STATUS set as systemd
	// sets them for ExecStopPost.
	StopPost []string
	// How long a stop may take before everything left in the unit is killed.
	StopTimeout time.Duration
	// Work is what it runs, where that is work people start and not Iridium's own (the tunnel).
	Work Work
	// For is whose work it is, any name that is the same for all of a person's: all work here is
	// shared out among people first, then among one person's units.
	For string
}

// Work is the kind of work a unit runs. All of it runs in one group that leaves the machine a
// reserve (package reserve), and where the CPU does not suffice each person with work has an equal
// part of what the group has, each of their units an equal part of theirs; what one leaves idle
// the others have. The group, a person's and a unit's are, by system:
//
//   - Linux: systemd slices and the unit's cgroup (Systemd). Memory out, the kernel kills an
//     agent's processes before a service's, a service's before the daemon and the tunnel.
//   - Windows: job objects one in another (Detached). Memory out, a process in them is given no
//     more, and mostly ends by it.
//   - macOS has no such group: work runs at a lower priority than the rest, and Iridium ends the
//     largest of its processes where all of it has too much memory (Detached). Linux without
//     systemd: the priority alone.
type Work int

const (
	WorkNone    Work = iota // Iridium's own: outside the slice
	WorkAgent               // an agent, a command line, a probe
	WorkService             // a managed process (package prochost)
)

// groupKey is name as part of a unit's, a slice's or a job's name.
func groupKey(name string) string {
	h := sha256.Sum256([]byte(name))
	return hex.EncodeToString(h[:4])
}

// Limits are the most all work together may use, 0 for no limit; or a machine's size.
type Limits struct {
	Memory int64 // bytes
	CPU    int   // cores
}

// Limiter is a Launcher that holds all work together to Limits.
type Limiter interface {
	// Limit sets l for what runs now and what starts later.
	Limit(ctx context.Context, l Limits) error
	// Machine is the machine's size, 0 for what work here cannot be limited in.
	Machine() Limits
}

// Scoper is a Launcher that can put a program the daemon itself starts (a terminal's) in with the
// work, where it is counted and held to the Limits as the rest is.
type Scoper interface {
	// Scope is the command line that runs u.Argv as unit u.Name: the same process, its terminal and
	// its environment its own. What u.Argv leaves running stays in the unit. StopPost and StopTimeout
	// are not for it.
	Scope(u Unit) []string
}

// State is what the platform knows of a unit. Exists is false once it is gone.
type State struct {
	Exists  bool
	Active  string // systemd's ActiveState: active, activating, deactivating, failed...
	MainPID int
}

// Launcher starts, stops and looks at holder units.
type Launcher interface {
	// Start returns once the holder runs. A unit of the same name must not exist.
	Start(ctx context.Context, u Unit) error
	// Stop asks the holder to end: SIGTERM, which closes the agent's stdin. It does not wait.
	Stop(ctx context.Context, name string) error
	// Kill sends sig to the holder alone (main) or to every process of the unit.
	Kill(ctx context.Context, name string, sig string, main bool) error
	State(ctx context.Context, name string) (State, error)
	// List names the units whose name starts with prefix.
	List(ctx context.Context, prefix string) ([]string, error)
	// Where says how unit name is run and where what it wrote is: for a holder that never came up
	// (session's start).
	Where(name string) string
}
