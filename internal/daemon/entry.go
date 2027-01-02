// Package daemon is what a daemon (iridium serve) leaves in its state directory for the runtime that
// keeps it up (internal/desktop; docs/app.md "保活"): its entry (daemon.json), which says who holds
// the directory and how far it is, and the stacks it writes when it is asked where it stands. Read
// from the disk: a daemon that hangs can be asked nothing.
package daemon

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/kumoSleeping/iridium/internal/platform"
)

// How far a daemon is.
const (
	Starting = "starting" // it has the directory; the store opens, the upgrade steps run
	Serving  = "serving"
	Stopping = "stopping" // it ends, or hands over to the next one
)

// Entry is the daemon that holds a state directory.
type Entry struct {
	PID     int       `json:"pid"`
	Started time.Time `json:"started"`
	Version string    `json:"version"`
	Phase   string    `json:"phase"`
	Since   time.Time `json:"since"` // in Phase since
	// Managed: a runtime started it. Else a person did, in a terminal: no runtime's to end.
	Managed bool `json:"managed"`
	// Process tells PID from another process given its number later (platform.ProcessStart).
	Process uint64 `json:"process"`
}

// LockFile is the file a daemon has locked for as long as it holds the state directory.
func LockFile(state string) string { return filepath.Join(state, "daemon.lock") }

func entryFile(state string) string { return filepath.Join(state, "daemon.json") }

// Own is this process's entry, kept as it goes on.
type Own struct {
	mu   sync.Mutex
	path string
	e    Entry
}

// Enter writes this process's entry in state, which it has just locked: starting.
func Enter(state, version string, managed bool) *Own {
	now := time.Now()
	o := &Own{path: entryFile(state), e: Entry{PID: os.Getpid(), Started: now, Version: version, Phase: Starting, Since: now, Managed: managed}}
	var err error
	if o.e.Process, err = platform.ProcessStart(o.e.PID); err != nil {
		log.Printf("daemon: this process's start: %v", err)
	}
	o.write()
	return o
}

// Phase says how far it is now. Stopping is the last.
func (o *Own) Phase(p string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.e.Phase == p || o.e.Phase == Stopping {
		return
	}
	o.e.Phase, o.e.Since = p, time.Now()
	o.write()
}

func (o *Own) write() {
	b, err := json.Marshal(o.e)
	if err == nil {
		err = os.WriteFile(o.path, b, 0o600)
	}
	if err != nil {
		log.Printf("daemon: %s: %v", o.path, err)
	}
}

// Leave takes the entry away: it lets the directory go with no one after it.
func (o *Own) Leave() {
	o.mu.Lock()
	defer o.mu.Unlock()
	_ = os.Remove(o.path)
}

// Read is the entry in state of a daemon that still runs; false: none.
func Read(state string) (Entry, bool) {
	var e Entry
	b, err := os.ReadFile(entryFile(state))
	if err != nil || json.Unmarshal(b, &e) != nil || e.PID <= 0 {
		return Entry{}, false
	}
	if at, err := platform.ProcessStart(e.PID); err != nil || at != e.Process {
		return Entry{}, false
	}
	return e, true
}
