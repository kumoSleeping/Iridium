package procmon

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestOverlappingTreesAndPIDReuse(t *testing.T) {
	r := NewRegistry(Options{HistorySize: 2})
	r.SetTarget(TargetSpec{ID: "a", RootPID: 1})
	r.SetTarget(TargetSpec{ID: "b", PIDs: func() []int { return []int{2, 2} }})
	processes := map[int]counters{
		1: {start: 1, mem: 100, children: []int{2}},
		2: {start: 2, mem: 200, hasIO: true, read: 10},
	}
	read := func(pid int) (counters, bool) { c, ok := processes[pid]; return c, ok }
	now := time.Unix(100, 0)
	r.collect(now, read)
	processes[2] = counters{start: 2, mem: 250, cpuNS: 1e9, hasIO: true, read: 210}
	r.collect(now.Add(2*time.Second), read)
	s := r.Snapshot()
	if s.Total.Procs != 2 || s.Total.MemBytes != 350 || s.Total.CPUPercent != 50 || s.Total.ReadBPS != 100 || s.Targets[0].Latest != s.Total || s.Targets[1].Latest.Procs != 1 {
		t.Fatalf("overlapping roots: %+v", s)
	}
	processes[2] = counters{start: 3, mem: 300, cpuNS: 2e9, hasIO: true, read: 800}
	r.collect(now.Add(4*time.Second), read)
	next := r.Snapshot()
	if next.Total.CPUPercent != 0 || next.Total.ReadBPS != 0 || next.Total.MemBytes != 400 || len(next.History) != 2 || next.History[0] != s.Total || next.History[1] != next.Total || s.History[0].MemBytes != 300 {
		t.Fatalf("PID reuse or history rotation: %+v", next)
	}
}

func TestInFlightSetTargetAndSub50msDebounce(t *testing.T) {
	r := NewRegistry(Options{HistorySize: 4})
	r.SetTarget(TargetSpec{ID: "svc", Name: "v1", RootPID: 1})

	now := time.Unix(200, 0)
	r.collect(now, func(pid int) (counters, bool) {
		// Simulate concurrent Snapshot -> SyncSources -> SetTarget while collect is reading /proc.
		r.SetTarget(TargetSpec{ID: "svc", Name: "v2", RootPID: 1})
		return counters{start: 1, mem: 1024, cpuNS: 1e9, hasIO: true, read: 100}, true
	})

	snap := r.Snapshot()
	if len(snap.Targets) != 1 || snap.Targets[0].Name != "v2" || len(snap.Targets[0].History) != 1 || snap.Targets[0].Latest.MemBytes != 1024 {
		t.Fatalf("concurrent SetTarget dropped in-flight sample: %+v", snap)
	}

	// Second normal sample at +2s produces 50% CPU and 200 B/s read.
	r.collect(now.Add(2*time.Second), func(int) (counters, bool) {
		return counters{start: 1, mem: 2048, cpuNS: 2e9, hasIO: true, read: 500}, true
	})
	// Sub-50ms sample (+10ms) must be ignored completely instead of pushing a bogus 0% valley.
	r.collect(now.Add(2*time.Second+10*time.Millisecond), func(int) (counters, bool) {
		return counters{start: 1, mem: 9999, cpuNS: 2e9, hasIO: true, read: 500}, true
	})

	snap2 := r.Snapshot()
	if len(snap2.History) != 2 || snap2.Total.CPUPercent != 50 || snap2.Total.ReadBPS != 200 || snap2.Total.MemBytes != 2048 {
		t.Fatalf("sub-50ms collect polluted history: %+v", snap2)
	}
}

func TestCgroupV2AndExtraMem(t *testing.T) {
	root := t.TempDir()
	cid := "591b698b2879c8f1d1596c34a41af1f36e53ba2d99c63a72088630a2f2a694ef"
	cgDir := filepath.Join(root, "system.slice", "docker-"+cid+".scope")
	if err := os.MkdirAll(cgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeCg := func(mem, usec, rbytes, wbytes, pids string) {
		t.Helper()
		_ = os.WriteFile(filepath.Join(cgDir, "memory.current"), []byte(mem+"\n"), 0o600)
		_ = os.WriteFile(filepath.Join(cgDir, "cpu.stat"), []byte("usage_usec "+usec+"\nuser_usec 10\n"), 0o600)
		_ = os.WriteFile(filepath.Join(cgDir, "io.stat"), []byte("8:0 rbytes="+rbytes+" wbytes="+wbytes+" rios=1 wios=1\n"), 0o600)
		_ = os.WriteFile(filepath.Join(cgDir, "pids.current"), []byte(pids+"\n"), 0o600)
	}
	writeCg("104857600", "1000000", "1000", "2000", "24")

	resolved := ResolveContainerCgroup(root, cid[:12])
	if resolved != cgDir {
		t.Fatalf("ResolveContainerCgroup(%q) = %q, want %q", cid[:12], resolved, cgDir)
	}

	r := NewRegistry(Options{HistorySize: 4})
	r.SetTarget(TargetSpec{
		ID:      "codex-a",
		Kind:    KindService,
		RootPID: 10,
		Cgroups: func() []string { return []string{resolved} },
	})
	r.SetTarget(TargetSpec{
		ID:       "ir:icu",
		Kind:     KindInternal,
		ExtraMem: func() uint64 { return 8 << 20 },
	})

	read := func(pid int) (counters, bool) {
		if pid == 10 {
			return counters{start: 1, mem: 4 << 20}, true
		}
		return counters{}, false
	}
	now := time.Unix(300, 0)
	r.collect(now, read)

	writeCg("209715200", "2000000", "5000", "10000", "25")
	r.collect(now.Add(2*time.Second), read)

	snap := r.Snapshot()
	// codex-a: 4 MiB client PID + 200 MiB cgroup = 204 MiB, 1 + 25 = 26 procs, 1s CPU over 2s = 50%, 2000 R / 4000 W B/s.
	var svc, icu TargetSnapshot
	for _, ts := range snap.Targets {
		switch ts.ID {
		case "codex-a":
			svc = ts
		case "ir:icu":
			icu = ts
		}
	}
	wantSvcMem := uint64(4<<20 + 209715200)
	if svc.Latest.MemBytes != wantSvcMem || svc.Latest.Procs != 26 || svc.Latest.CPUPercent != 50 || svc.Latest.ReadBPS != 2000 || svc.Latest.WriteBPS != 4000 {
		t.Fatalf("unexpected cgroup service sample: %+v", svc.Latest)
	}
	// ExtraMem is attributed to ir:icu without double-counting into Total.
	if icu.Latest.MemBytes != 8<<20 {
		t.Fatalf("unexpected ExtraMem sample: %+v", icu.Latest)
	}
	if snap.Total.MemBytes != wantSvcMem || snap.Total.Procs != 26 {
		t.Fatalf("unexpected total with cgroup + ExtraMem: %+v", snap.Total)
	}
}
