package desktop

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"time"
)

// Record is what one iridium process here runs, kept on disk for iridium status: the window, or
// the runtime. One file each (<config dir>/Iridium/run/<pid>.json), gone when it ends;
// one whose process is gone is taken as ended.
type Record struct {
	Kind   string `json:"kind"`             // "runtime" or "window"
	Server string `json:"server,omitempty"` // the runtime's: this computer's Iridium's state
	// ServerPID, Exe: the runtime's server's process, and its own binary (the service's): one
	// started after it ended without a word (the service restarted) takes its server over, and
	// the app puts its own binary in Exe's place (local.go takeOver).
	ServerPID int       `json:"serverPid,omitempty"`
	Exe       string    `json:"exe,omitempty"`
	PID       int       `json:"pid"`
	Since     time.Time `json:"since"`
}

// RuntimeLog is the runtime's log where it has no terminal (Windows: the logon task's, or one
// started apart): runtime.log beside the settings, emptied past 8 MB; nil if it cannot be opened.
func RuntimeLog() *os.File {
	p, err := configPath()
	if err != nil || os.MkdirAll(filepath.Dir(p), 0o700) != nil {
		return nil
	}
	p = filepath.Join(filepath.Dir(p), "runtime.log")
	flag := os.O_CREATE | os.O_APPEND | os.O_WRONLY
	if fi, err := os.Stat(p); err == nil && fi.Size() > 8<<20 {
		flag |= os.O_TRUNC
	}
	f, err := os.OpenFile(p, flag, 0o600)
	if err != nil {
		return nil
	}
	return f
}

func runDir() (string, error) {
	p, err := configPath()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(p), "run"), nil
}

// save writes the record.
func (r *Record) save() {
	if r.PID == 0 {
		r.PID, r.Since = os.Getpid(), time.Now()
	}
	d, err := runDir()
	if err != nil || os.MkdirAll(d, 0o700) != nil {
		return
	}
	b, _ := json.Marshal(r)
	p := filepath.Join(d, strconv.Itoa(r.PID)+".json")
	if os.WriteFile(p+".tmp", b, 0o600) == nil {
		_ = replaceAppFile(p+".tmp", p)
	}
}

func (r *Record) remove() {
	if d, err := runDir(); err == nil && r.PID != 0 {
		_ = os.Remove(filepath.Join(d, strconv.Itoa(r.PID)+".json"))
	}
}

// Running are the records of the iridium processes here that run, oldest first; those of ended
// ones are removed.
func Running() []Record {
	d, err := runDir()
	if err != nil {
		return nil
	}
	ents, _ := os.ReadDir(d)
	var out []Record
	for _, e := range ents {
		p := filepath.Join(d, e.Name())
		var r Record
		b, err := readAppFile(p)
		if err != nil || json.Unmarshal(b, &r) != nil || r.PID == 0 {
			continue
		}
		if !alive(r.PID) {
			_ = os.Remove(p)
			continue
		}
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Since.Before(out[j].Since) })
	return out
}
