package daemon

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

// The entry is this process's, how far it is with it, till it leaves; one of a process that is
// gone, its number another's since, is none.
func TestEntry(t *testing.T) {
	state := t.TempDir()
	if _, ok := Read(state); ok {
		t.Error("an entry of none")
	}
	o := Enter(state, "v1", true)
	if e, ok := Read(state); !ok || e.PID != os.Getpid() || e.Version != "v1" || e.Phase != Starting || !e.Managed {
		t.Errorf("starting: %+v %v", e, ok)
	}
	o.Phase(Serving)
	o.Phase(Stopping)
	o.Phase(Serving) // told late: it is stopping
	e, _ := Read(state)
	if e.Phase != Stopping || e.Since.Before(e.Started) {
		t.Errorf("stopping: %+v", e)
	}
	e.Process++
	b, _ := json.Marshal(e)
	if err := os.WriteFile(entryFile(state), b, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := Read(state); ok {
		t.Error("another process's entry taken for it")
	}
	o.Leave()
	if _, err := os.Stat(entryFile(state)); err == nil {
		t.Error("left, its entry still there")
	}
}

// A daemon asked where it stands writes it down; the oldest files go.
func TestAskDump(t *testing.T) {
	state := t.TempDir()
	for range stacksKept + 2 {
		Dump(state)
		time.Sleep(2 * time.Millisecond) // a file each
	}
	DumpOnAsk(state)
	p := AskDump(state, os.Getpid(), 10*time.Second)
	if b, err := os.ReadFile(p); err != nil || !strings.Contains(string(b), "TestAskDump") {
		t.Errorf("%q: %v", p, err)
	}
	if n := len(stacksFiles(state)); n > stacksKept {
		t.Errorf("%d files kept", n)
	}
}
