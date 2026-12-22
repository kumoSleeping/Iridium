package procmon

import (
	"bytes"
	"os"
	"strconv"
	"strings"
)

var pageSize = uint64(os.Getpagesize())

type statInfo struct {
	start, cpuNS, rssPages uint64
	ppid                   int
}

func parseStat(stat []byte) (st statInfo, ok bool) {
	// comm can itself contain spaces, parentheses and newlines.
	end := bytes.LastIndexByte(stat, ')')
	if end < 0 {
		return st, false
	}
	fields := bytes.Fields(stat[end+1:]) // starts at field 3 (state)
	if len(fields) < 22 || fields[0][0] == 'Z' || fields[0][0] == 'X' {
		return st, false
	}
	ppid, e0 := strconv.Atoi(string(fields[1]))
	user, e1 := strconv.ParseUint(string(fields[11]), 10, 64)
	system, e2 := strconv.ParseUint(string(fields[12]), 10, 64)
	start, e3 := strconv.ParseUint(string(fields[19]), 10, 64)
	if e0 != nil || e1 != nil || e2 != nil || e3 != nil {
		return st, false
	}
	rssPages, _ := strconv.ParseUint(string(fields[21]), 10, 64)
	return statInfo{
		start:    start,
		cpuNS:    (user + system) * 10_000_000, // Linux /proc exports USER_HZ (100 ticks/s).
		rssPages: rssPages,
		ppid:     ppid,
	}, true
}

func readStat(dir string) (statInfo, bool) {
	stat, err := os.ReadFile(dir + "/stat")
	if err != nil {
		return statInfo{}, false
	}
	return parseStat(stat)
}

func readPSS(dir string) (uint64, bool) {
	data, err := os.ReadFile(dir + "/smaps_rollup")
	if err != nil {
		return 0, false
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		if rest, cut := strings.CutPrefix(line, "Pss:"); cut {
			fields := strings.Fields(rest)
			if len(fields) > 0 {
				if kb, err := strconv.ParseUint(fields[0], 10, 64); err == nil && kb > 0 {
					return kb * 1024, true
				}
			}
			break
		}
	}
	return 0, false
}

type processReader struct {
	wantTree bool
	stats    map[int]statInfo
	children map[int][]int
}

// Take one single-pass /proc snapshot for descendant discovery across all targets,
// avoiding O(threads) /proc/<pid>/task/<tid>/children scans and working even on
// kernels compiled without CONFIG_PROC_CHILDREN.
func (r *processReader) list() {
	entries, err := os.ReadDir("/proc")
	r.stats = make(map[int]statInfo, len(entries))
	r.children = make(map[int][]int)
	if err != nil {
		return
	}
	for _, de := range entries {
		name := de.Name()
		if len(name) == 0 || name[0] < '1' || name[0] > '9' {
			continue
		}
		pid, err := strconv.Atoi(name)
		if err != nil || pid <= 0 {
			continue
		}
		st, ok := readStat("/proc/" + name)
		if !ok {
			continue
		}
		r.stats[pid] = st
		if st.ppid > 0 {
			r.children[st.ppid] = append(r.children[st.ppid], pid)
		}
	}
}

func (r *processReader) read(pid int) (c counters, ok bool) {
	if r.wantTree && r.children == nil {
		r.list()
	}
	dir := "/proc/" + strconv.Itoa(pid)
	st, found := r.stats[pid]
	if !found {
		st, ok = readStat(dir)
		if !ok {
			return c, false
		}
	}
	c.start = st.start
	c.cpuNS = st.cpuNS
	if pss, hasPSS := readPSS(dir); hasPSS {
		c.mem = pss
	} else {
		c.mem = st.rssPages * pageSize
	}

	if data, err := os.ReadFile(dir + "/io"); err == nil {
		for line := range strings.SplitSeq(string(data), "\n") {
			key, value, _ := strings.Cut(line, ": ")
			n, _ := strconv.ParseUint(value, 10, 64)
			switch key {
			case "rchar":
				c.read = n
			case "wchar":
				c.write = n
			case "read_bytes":
				c.physRead = n
			case "write_bytes":
				c.physWrite = n
			}
		}
		c.hasIO = true
	}
	if r.wantTree {
		c.children = r.children[pid]
	}
	return c, true
}
