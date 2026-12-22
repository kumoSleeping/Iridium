// Package procmon samples registered process trees without starting helpers.
package procmon

import (
	"context"
	"maps"
	"slices"
	"sync"
	"time"
)

type Kind string

const (
	KindInternal Kind = "internal"
	KindService  Kind = "service"
)

type TargetSpec struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Kind      Kind            `json:"kind"`
	RootPID   int             `json:"rootPid,omitempty"`
	PIDs      func() []int    `json:"-"`
	Cgroups   func() []string `json:"-"`
	ExtraMem  func() uint64   `json:"-"`
	SelfOnly  bool            `json:"-"`
	State     string          `json:"state,omitempty"`
	AutoStart bool            `json:"autoStart,omitempty"`
	Restart   string          `json:"restart,omitempty"`
	Cron      string          `json:"cron,omitempty"`
}

// Sample uses Unix milliseconds and bytes per second. One saturated CPU is
// 100%. A target includes all descendants. Total counts shared PIDs once.
type Sample struct {
	At           int64   `json:"at"`
	CPUPercent   float64 `json:"cpuPercent"`
	MemBytes     uint64  `json:"memBytes"`
	ReadBPS      uint64  `json:"readBps"`
	WriteBPS     uint64  `json:"writeBps"`
	PhysReadBPS  uint64  `json:"physReadBps,omitempty"`
	PhysWriteBPS uint64  `json:"physWriteBps,omitempty"`
	Procs        int     `json:"procs"`
}

type TargetSnapshot struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Kind      Kind     `json:"kind"`
	State     string   `json:"state"`
	AutoStart bool     `json:"autoStart,omitempty"`
	Restart   string   `json:"restart,omitempty"`
	Cron      string   `json:"cron,omitempty"`
	Latest    Sample   `json:"latest"`
	History   []Sample `json:"history"`
}

type Snapshot struct {
	At      int64            `json:"at"`
	Total   Sample           `json:"total"`
	History []Sample         `json:"history"`
	Targets []TargetSnapshot `json:"targets"`
}

type Options struct {
	HistorySize                int
	FastInterval, SlowInterval time.Duration
}

type history struct {
	points []Sample
	next   int
}

func (h *history) push(s Sample, limit int) {
	if len(h.points) < limit {
		h.points = append(h.points, s)
		return
	}
	h.points[h.next] = s
	h.next = (h.next + 1) % limit
}

func (h history) copy() []Sample {
	out := make([]Sample, 0, len(h.points))
	out = append(out, h.points[h.next:]...)
	return append(out, h.points[:h.next]...)
}

type target struct {
	spec    TargetSpec
	history history
}

// Registry has one sampling goroutine. Neither native calls nor dynamic PID
// callbacks run under the lock used by Snapshot and SetTarget.
type Registry struct {
	opts                    Options
	mu                      sync.Mutex
	targets                 map[string]*target
	total                   history
	active, started, closed bool
	wake                    chan struct{}
	stop                    chan struct{}
	done                    chan struct{}
	// Owned by the sampling goroutine.
	prev        map[int]counters
	prevCgroups map[string]cgroupCounters
	last        time.Time
}

func NewRegistry(opts Options) *Registry {
	if opts.HistorySize <= 0 {
		opts.HistorySize = 60
	}
	if opts.FastInterval <= 0 {
		opts.FastInterval = 2 * time.Second
	}
	if opts.SlowInterval <= 0 {
		opts.SlowInterval = 15 * time.Second
	}
	return &Registry{opts: opts, targets: make(map[string]*target), wake: make(chan struct{}, 1), stop: make(chan struct{}), done: make(chan struct{})}
}

func (r *Registry) SetTarget(spec TargetSpec) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if old := r.targets[spec.ID]; old != nil {
		old.spec = spec
		return
	}
	r.targets[spec.ID] = &target{spec: spec}
}

func (r *Registry) RemoveTarget(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.targets, id)
}

func (r *Registry) SetActive(fast bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.active == fast {
		return
	}
	r.active = fast
	if r.started {
		select {
		case r.wake <- struct{}{}:
		default:
		}
	}
}

func (r *Registry) interval() time.Duration {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.active {
		return r.opts.FastInterval
	}
	return r.opts.SlowInterval
}

func (r *Registry) needsTree() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, t := range r.targets {
		if !t.spec.SelfOnly && (t.spec.RootPID > 0 || t.spec.PIDs != nil) {
			return true
		}
	}
	return false
}

// Start is idempotent. A stopped registry cannot be restarted.
func (r *Registry) Start(ctx context.Context) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.started || r.closed {
		return
	}
	r.started = true
	go func() {
		defer close(r.done)
		if ctx.Err() != nil {
			return
		}
		sample := func() {
			reader := processReader{wantTree: r.needsTree()}
			r.collect(time.Now(), reader.read)
		}
		sample()
		timer := time.NewTimer(r.interval())
		defer timer.Stop()
		drainReset := func(d time.Duration) {
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(d)
		}
		for {
			select {
			case <-ctx.Done():
				return
			case <-r.stop:
				return
			case <-r.wake:
				if r.interval() == r.opts.FastInterval && time.Since(r.last) >= 500*time.Millisecond {
					sample()
				}
				drainReset(max(0, max(50*time.Millisecond, r.interval())-time.Since(r.last)))
				continue
			case <-timer.C:
				if ctx.Err() != nil {
					return
				}
				sample()
			}
			drainReset(r.interval())
		}
	}()
}

func (r *Registry) Close() {
	r.mu.Lock()
	if !r.closed {
		close(r.stop)
		r.closed = true
	}
	started := r.started
	r.mu.Unlock()
	if started {
		<-r.done
	}
}

func (r *Registry) Snapshot() Snapshot {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := Snapshot{History: r.total.copy(), Targets: make([]TargetSnapshot, 0, len(r.targets))}
	if n := len(s.History); n > 0 {
		s.Total = s.History[n-1]
		s.At = s.Total.At
	}
	for _, id := range slices.Sorted(maps.Keys(r.targets)) {
		t := r.targets[id]
		spec := t.spec
		ts := TargetSnapshot{ID: id, Name: spec.Name, Kind: spec.Kind, State: spec.State, AutoStart: spec.AutoStart, Restart: spec.Restart, Cron: spec.Cron, History: t.history.copy()}
		if n := len(ts.History); n > 0 {
			ts.Latest = ts.History[n-1]
		}
		if ts.State == "" {
			ts.State = "stopped"
			if ts.Latest.Procs > 0 {
				ts.State = "running"
			}
		}
		s.Targets = append(s.Targets, ts)
	}
	return s
}

type counters struct {
	start, cpuNS, mem                uint64
	read, write, physRead, physWrite uint64
	hasIO                            bool
	children                         []int
}

func rate(now, prev uint64, seconds float64) uint64 {
	if now <= prev {
		return 0
	}
	return uint64(float64(now-prev) / seconds)
}

func (s *Sample) add(c counters, previous map[int]counters, pid int, seconds float64) {
	prev, ok := previous[pid]
	s.Procs++
	s.MemBytes += c.mem
	if seconds <= 0 || !ok || c.start != prev.start {
		return
	}
	if c.cpuNS > prev.cpuNS {
		s.CPUPercent += float64(c.cpuNS-prev.cpuNS) * 100 / (seconds * 1e9)
	}
	if c.hasIO && prev.hasIO {
		s.ReadBPS += rate(c.read, prev.read, seconds)
		s.WriteBPS += rate(c.write, prev.write, seconds)
		s.PhysReadBPS += rate(c.physRead, prev.physRead, seconds)
		s.PhysWriteBPS += rate(c.physWrite, prev.physWrite, seconds)
	}
}

func (r *Registry) collect(now time.Time, read func(int) (counters, bool)) {
	if !r.last.IsZero() && now.Sub(r.last) < 50*time.Millisecond {
		return
	}
	type targetJob struct {
		t    *target
		spec TargetSpec
	}
	r.mu.Lock()
	jobs := make(map[string]targetJob, len(r.targets))
	for id, t := range r.targets {
		jobs[id] = targetJob{t: t, spec: t.spec}
	}
	r.mu.Unlock()

	elapsed := 0.0
	if !r.last.IsZero() {
		elapsed = now.Sub(r.last).Seconds()
	}
	total := Sample{At: now.UnixMilli()}
	samples := make(map[string]Sample, len(jobs))
	current := make(map[int]counters)
	currentCgroups := make(map[string]cgroupCounters)
	for id, j := range jobs {
		spec := j.spec
		s := Sample{At: total.At}
		queue := []int{spec.RootPID}
		if spec.PIDs != nil {
			queue = append(queue, spec.PIDs()...)
		}
		seen := make(map[int]bool)
		for len(queue) > 0 {
			pid := queue[0]
			queue = queue[1:]
			if pid <= 0 || seen[pid] {
				continue
			}
			seen[pid] = true
			c, ok := current[pid]
			if !ok {
				c, ok = read(pid)
				if !ok {
					continue
				}
				current[pid] = c
				total.add(c, r.prev, pid, elapsed)
			}
			s.add(c, r.prev, pid, elapsed)
			if !spec.SelfOnly {
				queue = append(queue, c.children...)
			}
		}
		if spec.Cgroups != nil {
			seenCg := make(map[string]bool)
			for _, raw := range spec.Cgroups() {
				cgDir := ResolveCgroupTarget(raw)
				if cgDir == "" || seenCg[cgDir] {
					continue
				}
				seenCg[cgDir] = true
				cg, ok := currentCgroups[cgDir]
				if !ok {
					cg, ok = readCgroupDir(cgDir)
					if !ok {
						continue
					}
					currentCgroups[cgDir] = cg
					total.addCgroup(cg, r.prevCgroups, cgDir, elapsed)
				}
				s.addCgroup(cg, r.prevCgroups, cgDir, elapsed)
			}
		}
		if spec.ExtraMem != nil {
			s.MemBytes += spec.ExtraMem()
		}
		samples[id] = s
	}
	r.prev, r.prevCgroups, r.last = current, currentCgroups, now
	r.mu.Lock()
	defer r.mu.Unlock()
	r.total.push(total, r.opts.HistorySize)
	for id, j := range jobs {
		if r.targets[id] == j.t {
			j.t.history.push(samples[id], r.opts.HistorySize)
		}
	}
}
