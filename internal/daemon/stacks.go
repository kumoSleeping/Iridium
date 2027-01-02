package daemon

import (
	"log"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"time"

	"github.com/kumoSleeping/iridium/internal/platform"
)

// stacksKept is how many of the stacks' files stay in a state directory.
const stacksKept = 10

func stacksFiles(state string) []string {
	l, _ := filepath.Glob(filepath.Join(state, "stacks-*.txt"))
	slices.Sort(l) // by their times
	return l
}

// DumpOnAsk writes the stacks (Dump) each time this process is asked to: by its runtime when it
// hangs (AskDump), or by hand (kill -USR1 <pid>, at its own machine only): for a session that stays
// at work after its turn ended, to see what it waits on.
func DumpOnAsk(state string) {
	c := make(chan os.Signal, 1)
	platform.NotifyStacks(c)
	go func() {
		for range c {
			Dump(state)
		}
	}()
}

// Dump writes where every goroutine of this process stands to stacks-<time>.txt in state.
func Dump(state string) {
	buf := make([]byte, 16<<20)
	buf = buf[:runtime.Stack(buf, true)]
	path := filepath.Join(state, "stacks-"+time.Now().Format("20060102-150405.000")+".txt")
	// Whole at once: who asked ends this process when the file is there.
	err := os.WriteFile(path+".tmp", buf, 0o600)
	if err == nil {
		err = os.Rename(path+".tmp", path)
	}
	if err != nil {
		log.Printf("stacks: %v", err)
		return
	}
	log.Printf("stacks: written to %s", path)
	if l := stacksFiles(state); len(l) > stacksKept {
		for _, p := range l[:len(l)-stacksKept] {
			_ = os.Remove(p)
		}
	}
}

// AskDump asks the daemon that runs as process pid on state for its stacks and waits for them, no
// longer than wait; it gives their file, "" if none came (the whole process stands still).
func AskDump(state string, pid int, wait time.Duration) string {
	before := stacksFiles(state)
	if err := platform.AskStacks(pid); err != nil {
		return ""
	}
	for end := time.Now().Add(wait); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if l := stacksFiles(state); len(l) > 0 && !slices.Contains(before, l[len(l)-1]) {
			return l[len(l)-1]
		}
	}
	return ""
}
