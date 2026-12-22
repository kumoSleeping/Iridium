package procmon

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const defaultCgroupRoot = "/sys/fs/cgroup"

type cgroupCounters struct {
	cpuNS, mem          uint64
	physRead, physWrite uint64
	hasIO               bool
	procs               int
}

func (s *Sample) addCgroup(c cgroupCounters, previous map[string]cgroupCounters, key string, seconds float64) {
	s.Procs += c.procs
	s.MemBytes += c.mem
	prev, ok := previous[key]
	if seconds <= 0 || !ok {
		return
	}
	if c.cpuNS > prev.cpuNS {
		s.CPUPercent += float64(c.cpuNS-prev.cpuNS) * 100 / (seconds * 1e9)
	}
	if c.hasIO && prev.hasIO {
		r := rate(c.physRead, prev.physRead, seconds)
		w := rate(c.physWrite, prev.physWrite, seconds)
		s.ReadBPS += r
		s.WriteBPS += w
		s.PhysReadBPS += r
		s.PhysWriteBPS += w
	}
}

// readCgroupDir reads Linux cgroup v2 counters (memory.current, cpu.stat, io.stat, pids.current)
// from dir. Pure file I/O so tests can exercise it against fixture directories on any OS.
func readCgroupDir(dir string) (c cgroupCounters, ok bool) {
	if dir == "" {
		return cgroupCounters{}, false
	}
	if raw, err := os.ReadFile(filepath.Join(dir, "memory.current")); err == nil {
		if n, perr := strconv.ParseUint(strings.TrimSpace(string(raw)), 10, 64); perr == nil {
			c.mem = n
			ok = true
		}
	}
	if raw, err := os.ReadFile(filepath.Join(dir, "cpu.stat")); err == nil {
		for line := range strings.SplitSeq(string(raw), "\n") {
			if rest, cut := strings.CutPrefix(strings.TrimSpace(line), "usage_usec "); cut {
				if usec, perr := strconv.ParseUint(strings.TrimSpace(rest), 10, 64); perr == nil {
					c.cpuNS = usec * 1000
					ok = true
				}
				break
			}
		}
	}
	if !ok {
		return cgroupCounters{}, false
	}
	if raw, err := os.ReadFile(filepath.Join(dir, "pids.current")); err == nil {
		if n, perr := strconv.Atoi(strings.TrimSpace(string(raw))); perr == nil && n >= 0 {
			c.procs = n
		}
	} else if raw, err := os.ReadFile(filepath.Join(dir, "cgroup.procs")); err == nil {
		for line := range strings.SplitSeq(string(raw), "\n") {
			if strings.TrimSpace(line) != "" {
				c.procs++
			}
		}
	}
	if raw, err := os.ReadFile(filepath.Join(dir, "io.stat")); err == nil {
		for line := range strings.SplitSeq(string(raw), "\n") {
			for field := range strings.FieldsSeq(line) {
				if v, cut := strings.CutPrefix(field, "rbytes="); cut {
					if n, perr := strconv.ParseUint(v, 10, 64); perr == nil {
						c.physRead += n
						c.hasIO = true
					}
				} else if v, cut := strings.CutPrefix(field, "wbytes="); cut {
					if n, perr := strconv.ParseUint(v, 10, 64); perr == nil {
						c.physWrite += n
						c.hasIO = true
					}
				}
			}
		}
	}
	return c, true
}

func isHexContainerID(s string) bool {
	if len(s) < 12 || len(s) > 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if !((ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f') || (ch >= 'A' && ch <= 'F')) {
			return false
		}
	}
	return true
}

// ResolveContainerCgroup locates a Docker/containerd cgroup v2 directory under root
// ("" uses /sys/fs/cgroup) for container ID cid.
func ResolveContainerCgroup(root, cid string) string {
	cid = strings.ToLower(strings.TrimSpace(cid))
	if !isHexContainerID(cid) {
		return ""
	}
	if root == "" {
		root = defaultCgroupRoot
	}
	candidates := []string{
		filepath.Join(root, "system.slice", "docker-"+cid+".scope"),
		filepath.Join(root, "docker", cid),
	}
	for _, p := range candidates {
		if st, err := os.Stat(p); err == nil && st.IsDir() {
			return p
		}
	}
	if len(cid) < 64 {
		for _, pat := range []string{
			filepath.Join(root, "system.slice", "docker-"+cid+"*.scope"),
			filepath.Join(root, "docker", cid+"*"),
		} {
			matches, _ := filepath.Glob(pat)
			for _, m := range matches {
				if st, err := os.Stat(m); err == nil && st.IsDir() {
					return m
				}
			}
		}
	}
	return ""
}

// ResolveCgroupTarget resolves either an absolute cgroup v2 directory path or a hex container ID.
func ResolveCgroupTarget(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if filepath.IsAbs(raw) {
		if st, err := os.Stat(raw); err == nil && st.IsDir() {
			return raw
		}
		return ""
	}
	return ResolveContainerCgroup("", raw)
}
