// Package prochost manages standalone long-running processes on top of
// platform.Launcher, hold, and procmon, and exposes unified process-tree
// telemetry for managed services and externally supervised sources (agents,
// tunnels). It has no dependency on channels, sessions, or archiving.
package prochost

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kumoSleeping/iridium/internal/fault"
	"github.com/kumoSleeping/iridium/internal/hold"
	"github.com/kumoSleeping/iridium/internal/platform"
	"github.com/kumoSleeping/iridium/internal/procmon"
)

// DefaultUnitPrefix names units managed by prochost; tests override it with iridium-test-.
const DefaultUnitPrefix = "iridium-proc-"

// DefaultMaxLogBytes caps each log stream (out.log and err.log) before rotating to .1.
const DefaultMaxLogBytes int64 = 4 << 20

const (
	metaFile               = "meta.json"
	cidFile                = "cid"
	maxLogTail             = 64 << 10
	defaultTail            = 200
	defaultPoll            = 2 * time.Second
	defaultIdleHealthProbe = 30 * time.Second
	defaultHealthGrace     = 30 * time.Second
	defaultMaxHealthFails  = 3
	sourceSyncTTL          = 5 * time.Second
	stableRunAfter         = 30 * time.Second
	maxBackoff             = 30 * time.Second
)

var (
	ErrNotFound    = fault.New(fault.NoSuchProc, "prochost: process not found")
	ErrBadSpec     = fault.New(fault.BadRequest, "prochost: invalid spec")
	ErrReadOnly    = fault.New(fault.ReadOnlyProc, "prochost: external process cannot be modified here")
	ErrStopTimeout = fault.New(fault.StopTimeout, "prochost: process did not stop within timeout")
)

var validID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)

// Kind distinguishes managed services from externally supervised units.
type Kind string

const (
	KindSelf    Kind = "self"
	KindService Kind = "service"
	KindAgent   Kind = "agent"
	KindTunnel  Kind = "tunnel"
)

// RestartPolicy controls automatic restart of a managed service when it exits
// while the Iridium daemon is running (or on daemon startup if it died while down).
type RestartPolicy string

const (
	RestartNo        RestartPolicy = "no"
	RestartOnFailure RestartPolicy = "on-failure"
	RestartAlways    RestartPolicy = "always"
)

func normalizeRestart(p RestartPolicy) (RestartPolicy, error) {
	switch p {
	case "", RestartNo:
		return RestartNo, nil
	case RestartOnFailure:
		return RestartOnFailure, nil
	case RestartAlways:
		return RestartAlways, nil
	default:
		return "", fmt.Errorf("%w: unsupported restart policy %q (want no, on-failure, or always)", ErrBadSpec, p)
	}
}

// Source supplies externally supervised processes (agents, tunnels) to prochost
// without requiring those packages to import prochost.
type Source interface {
	Procs() []External
}

// SourceFunc adapts a function to Source.
type SourceFunc func() []External

func (f SourceFunc) Procs() []External { return f() }

// Options configures a Manager.
type Options struct {
	Dir                string                      // state directory holding per-service subdirs (required)
	Launcher           platform.Launcher           // unit launcher (required to run services)
	Exe                string                      // binary implementing `hold`; "" uses os.Executable()
	UnitPrefix         string                      // "" uses DefaultUnitPrefix
	BaseEnv            func() []string             // optional base environment; nil uses a safe minimal subset of os.Environ
	ResolveSecret      func(string) (string, bool) // optional secret resolver (values injected at launch, never written to meta.json)
	MaxLogBytes        int64                       // <=0 uses DefaultMaxLogBytes
	Logf               func(string, ...any)
	Poll               time.Duration // restart monitor cadence; 0 uses defaultPoll
	IdleHealthInterval time.Duration // background health probe cadence while viewer is inactive; 0 uses 30s
	HealthGrace        time.Duration // startup grace before failing health checks count toward restart; 0 uses 30s
	MaxHealthFails     int           // consecutive failed probes before auto-restart; <=0 uses 3
	Procmon            procmon.Options
}

// ServiceSpec defines or replaces a managed service.
type ServiceSpec struct {
	ID      string            `json:"id,omitempty"`
	Name    string            `json:"name"`
	Argv    []string          `json:"argv"`
	Cwd     string            `json:"cwd,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	Secrets []string          `json:"secrets,omitempty"`
	Mode    string            `json:"mode,omitempty"`   // "service" | "console"
	Health  string            `json:"health,omitempty"` // "" | "port" | "http:/path"
	StopCmd string            `json:"stopCmd,omitempty"`
	Restart RestartPolicy     `json:"restart,omitempty"`
	Port    int               `json:"port,omitempty"`
	Start   *bool             `json:"start,omitempty"`
}

// ServicePatch updates mutable fields of an existing managed service.
type ServicePatch struct {
	Name    *string           `json:"name,omitempty"`
	Argv    *[]string         `json:"argv,omitempty"`
	Cwd     *string           `json:"cwd,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	Secrets *[]string         `json:"secrets,omitempty"`
	Mode    *string           `json:"mode,omitempty"`
	Health  *string           `json:"health,omitempty"`
	StopCmd *string           `json:"stopCmd,omitempty"`
	Restart *RestartPolicy    `json:"restart,omitempty"`
	Port    *int              `json:"port,omitempty"`
}

// External describes a process supervised outside prochost (such as an agent
// session or cloudflared tunnel) registered for unified listing and telemetry.
type External struct {
	ID        string
	Name      string
	Kind      Kind
	Unit      string
	Dir       string
	Version   string
	Session   string
	Agent     string
	SelfOnly  bool
	PIDs      func() []int
	StateFn   func() string
	StartedAt int64
}

// Entry is the unified view of a managed or registered process.
type Entry struct {
	ID              string            `json:"id"`
	Name            string            `json:"name"`
	Kind            Kind              `json:"kind"`
	State           string            `json:"state"`
	Unit            string            `json:"unit,omitempty"`
	Dir             string            `json:"dir,omitempty"`
	Version         string            `json:"version,omitempty"`
	Argv            []string          `json:"argv,omitempty"`
	Cwd             string            `json:"cwd,omitempty"`
	Env             map[string]string `json:"env,omitempty"`
	Secrets         []string          `json:"secrets,omitempty"`
	Mode            string            `json:"mode,omitempty"`
	Health          string            `json:"health,omitempty"`
	HealthState     string            `json:"healthState,omitempty"`
	StopCmd         string            `json:"stopCmd,omitempty"`
	Restart         RestartPolicy     `json:"restart,omitempty"`
	Port            int               `json:"port,omitempty"`
	Web             bool              `json:"web,omitempty"` // the port answers / with a page
	RestartRequired bool              `json:"restartRequired,omitempty"`
	PID             int               `json:"pid,omitempty"`
	ExitCode        *int              `json:"exitCode,omitempty"`
	Signal          string            `json:"signal,omitempty"`
	StartedAt       int64             `json:"startedAt,omitempty"`
	UpdatedAt       int64             `json:"updatedAt,omitempty"`
	Session         string            `json:"session,omitempty"`
	Agent           string            `json:"agent,omitempty"`
	Latest          procmon.Sample    `json:"latest"`
	History         []procmon.Sample  `json:"history,omitempty"`
}

// Snapshot aggregates process-tree totals and all entries.
type Snapshot struct {
	At      int64            `json:"at"`
	Total   procmon.Sample   `json:"total"`
	History []procmon.Sample `json:"history,omitempty"`
	Procs   []Entry          `json:"procs"`
}

type serviceMeta struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Argv        []string          `json:"argv"`
	Cwd         string            `json:"cwd,omitempty"`
	Env         map[string]string `json:"env,omitempty"`
	Secrets     []string          `json:"secrets,omitempty"`
	Mode        string            `json:"mode,omitempty"`
	Health      string            `json:"health,omitempty"`
	StopCmd     string            `json:"stopCmd,omitempty"`
	Restart     RestartPolicy     `json:"restart"`
	Port        int               `json:"port,omitempty"`
	WantRunning bool              `json:"wantRunning"`
	CreatedAt   int64             `json:"createdAt"`
	UpdatedAt   int64             `json:"updatedAt"`
	StartedAt   int64             `json:"startedAt,omitempty"`
}

type serviceState struct {
	meta            serviceMeta
	dir             string
	unit            string
	state           string // "running", "starting", "stopped", "failed"
	healthState     string // "", "starting", "healthy", "unhealthy"
	restartRequired bool
	exitCode        *int
	signal          string
	fails           int
	healthFails     int
	lastProbe       time.Time
	web             bool      // what the port last answered: a page or not
	webPort         int       // the port that answer is of; 0 asks again (each start)
	webAsked        time.Time // when a port that was slow to answer was last asked
	nextRestart     time.Time
	opMu            sync.Mutex // serializes start/stop/restart/delete for this service
}

// Manager supervises registered services and exposes unified procmon telemetry.
type Manager struct {
	o   Options
	exe string
	reg *procmon.Registry

	mu        sync.Mutex
	services  map[string]*serviceState
	externals map[string]External // current materialized externals from sources
	sources   map[string]Source
	lastSync  time.Time

	active      atomic.Bool
	activeMu    sync.Mutex
	activeTimer *time.Timer

	stopOnce sync.Once
	stopCh   chan struct{}
	doneCh   chan struct{}
	started  bool
}

// New constructs a Manager and loads any persisted services from o.Dir.
func New(o Options) (*Manager, error) {
	if o.Dir == "" {
		return nil, fmt.Errorf("%w: dir is required", ErrBadSpec)
	}
	if o.UnitPrefix == "" {
		o.UnitPrefix = DefaultUnitPrefix
	}
	if o.Poll <= 0 {
		o.Poll = defaultPoll
	}
	if o.IdleHealthInterval <= 0 {
		o.IdleHealthInterval = defaultIdleHealthProbe
	}
	if o.HealthGrace <= 0 {
		o.HealthGrace = defaultHealthGrace
	}
	if o.MaxHealthFails <= 0 {
		o.MaxHealthFails = defaultMaxHealthFails
	}
	if o.MaxLogBytes <= 0 {
		o.MaxLogBytes = DefaultMaxLogBytes
	}
	exe := o.Exe
	if exe == "" {
		p, err := os.Executable()
		if err == nil {
			if real, rerr := filepath.EvalSymlinks(p); rerr == nil {
				p = real
			}
			exe = p
		}
	}
	if err := os.MkdirAll(o.Dir, 0o700); err != nil {
		return nil, err
	}
	m := &Manager{
		o:         o,
		exe:       exe,
		reg:       procmon.NewRegistry(o.Procmon),
		services:  make(map[string]*serviceState),
		externals: make(map[string]External),
		sources:   make(map[string]Source),
		stopCh:    make(chan struct{}),
		doneCh:    make(chan struct{}),
	}
	if err := m.loadPersisted(); err != nil {
		return nil, err
	}
	return m, nil
}

// AddSource attaches a named Source of external processes and immediately syncs it.
func (m *Manager) AddSource(name string, src Source) {
	if name == "" || src == nil {
		return
	}
	m.mu.Lock()
	m.sources[name] = src
	m.mu.Unlock()
	m.SyncSources()
}

// SyncSources refreshes external entries from all registered Sources and updates procmon targets.
func (m *Manager) SyncSources() {
	m.mu.Lock()
	srcs := make([]Source, 0, len(m.sources))
	for _, s := range m.sources {
		srcs = append(srcs, s)
	}
	m.mu.Unlock()

	next := make(map[string]External)
	for _, s := range srcs {
		for _, ext := range s.Procs() {
			if ext.ID == "" {
				continue
			}
			next[ext.ID] = ext
		}
	}

	m.mu.Lock()
	prev := m.externals
	m.externals = next
	m.lastSync = time.Now()
	m.mu.Unlock()

	for id := range prev {
		if _, keep := next[id]; !keep {
			m.reg.RemoveTarget(id)
		}
	}
	for id, ext := range next {
		kind := procmon.KindInternal
		if ext.Kind == KindService {
			kind = procmon.KindService
		}
		m.reg.SetTarget(procmon.TargetSpec{
			ID:       id,
			Name:     cmp.Or(ext.Name, id),
			Kind:     kind,
			PIDs:     ext.PIDs,
			SelfOnly: ext.SelfOnly,
		})
	}
}

func (m *Manager) syncSourcesIfStale(maxAge time.Duration) {
	m.mu.Lock()
	stale := m.lastSync.IsZero() || time.Since(m.lastSync) >= maxAge
	m.mu.Unlock()
	if stale {
		m.SyncSources()
	}
}

// Start begins procmon sampling and the service monitor loop.
func (m *Manager) Start(ctx context.Context) {
	m.mu.Lock()
	if m.started {
		m.mu.Unlock()
		return
	}
	m.started = true
	m.mu.Unlock()

	m.SyncSources()
	m.reconcileAll(ctx)
	m.reg.Start(ctx)
	go func() {
		defer close(m.doneCh)
		t := time.NewTicker(m.o.Poll)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-m.stopCh:
				return
			case <-t.C:
				m.reconcileAll(ctx)
			}
		}
	}()
}

// Close stops sampling and monitoring without terminating detached managed services.
func (m *Manager) Close() {
	m.stopOnce.Do(func() {
		close(m.stopCh)
	})
	m.activeMu.Lock()
	if m.activeTimer != nil {
		m.activeTimer.Stop()
		m.activeTimer = nil
	}
	m.activeMu.Unlock()
	m.reg.Close()
	m.mu.Lock()
	started := m.started
	m.mu.Unlock()
	if started {
		<-m.doneCh
	}
}

// TouchActive switches procmon sampling and health probes to active mode for d, then returns to idle.
func (m *Manager) TouchActive(d time.Duration) {
	if d <= 0 {
		d = 10 * time.Second
	}
	m.active.Store(true)
	m.reg.SetActive(true)
	m.activeMu.Lock()
	defer m.activeMu.Unlock()
	if m.activeTimer != nil {
		m.activeTimer.Stop()
	}
	m.activeTimer = time.AfterFunc(d, func() {
		m.active.Store(false)
		m.reg.SetActive(false)
	})
}

// UpsertService creates or replaces a managed service and optionally starts it.
func (m *Manager) UpsertService(ctx context.Context, spec ServiceSpec) (Entry, error) {
	if m.o.Launcher == nil {
		return Entry{}, fmt.Errorf("%w: launcher unavailable", ErrBadSpec)
	}
	id := strings.TrimSpace(spec.ID)
	if id == "" {
		id = newServiceID()
	}
	if !validID.MatchString(id) || id == "tunnel" {
		return Entry{}, fmt.Errorf("%w: invalid id %q", ErrBadSpec, id)
	}
	if len(spec.Argv) == 0 || strings.TrimSpace(spec.Argv[0]) == "" {
		return Entry{}, fmt.Errorf("%w: argv is required", ErrBadSpec)
	}
	restart, err := normalizeRestart(spec.Restart)
	if err != nil {
		return Entry{}, err
	}
	if spec.Port < 0 || spec.Port > 65535 {
		return Entry{}, fmt.Errorf("%w: invalid port %d", ErrBadSpec, spec.Port)
	}
	cwd := strings.TrimSpace(spec.Cwd)
	if cwd != "" {
		st, err := os.Stat(cwd)
		if err != nil || !st.IsDir() {
			return Entry{}, fmt.Errorf("%w: cwd %q is not a directory", ErrBadSpec, cwd)
		}
	}
	name := strings.TrimSpace(spec.Name)
	if name == "" {
		name = id
	}
	wantStart := true
	if spec.Start != nil {
		wantStart = *spec.Start
	}

	now := time.Now().UnixMilli()
	m.mu.Lock()
	ss, existed := m.services[id]
	if !existed {
		ss = &serviceState{
			dir:   filepath.Join(m.o.Dir, id),
			unit:  m.o.UnitPrefix + id,
			state: "stopped",
			meta: serviceMeta{
				ID:        id,
				CreatedAt: now,
			},
		}
		m.services[id] = ss
	}
	m.mu.Unlock()

	ss.opMu.Lock()
	defer ss.opMu.Unlock()

	if existed && wantStart {
		if err := m.stopServiceLocked(ctx, ss); err != nil {
			return m.entryOfService(ss), err
		}
	}

	mode := normalizeMode(spec.Mode)
	health := strings.TrimSpace(spec.Health)
	stopCmd := strings.TrimSpace(spec.StopCmd)
	secrets := cleanSecrets(spec.Secrets)

	runningNow := existed && !wantStart && hold.Alive(ss.dir)
	m.mu.Lock()
	runtimeChanged := existed && (!slices.Equal(ss.meta.Argv, spec.Argv) || ss.meta.Cwd != cwd || ss.meta.Port != spec.Port || !maps.Equal(ss.meta.Env, spec.Env) || ss.meta.Mode != mode || ss.meta.Health != health || ss.meta.StopCmd != stopCmd || !slices.Equal(ss.meta.Secrets, secrets))
	ss.meta.Name = name
	ss.meta.Argv = slices.Clone(spec.Argv)
	ss.meta.Cwd = cwd
	ss.meta.Env = cloneMap(spec.Env)
	ss.meta.Secrets = secrets
	ss.meta.Mode = mode
	ss.meta.Health = health
	ss.meta.StopCmd = stopCmd
	ss.meta.Restart = restart
	ss.meta.Port = spec.Port
	ss.meta.UpdatedAt = now
	if wantStart {
		ss.meta.WantRunning = true
		ss.restartRequired = false
		ss.fails = 0
		ss.nextRestart = time.Time{}
	} else if runningNow {
		// Service is still running with previous runtime spec: preserve WantRunning
		// and mark restartRequired so callers know config changes take effect on restart.
		if runtimeChanged {
			ss.restartRequired = true
		}
	} else {
		ss.meta.WantRunning = false
		ss.restartRequired = false
	}
	meta := ss.meta
	m.mu.Unlock()

	if err := saveMeta(ss.dir, meta); err != nil {
		return Entry{}, err
	}
	m.syncServiceTarget(ss)

	if wantStart {
		if err := m.startServiceLocked(ctx, ss); err != nil {
			return m.entryOfService(ss), err
		}
	}
	return m.entryOfService(ss), nil
}

// PatchService updates mutable config fields on an existing managed service.
// Runtime changes (argv, cwd, env, port) on a running service set RestartRequired
// until the service is restarted.
func (m *Manager) PatchService(ctx context.Context, id string, patch ServicePatch) (Entry, error) {
	ss, err := m.getService(id)
	if err != nil {
		return Entry{}, err
	}
	ss.opMu.Lock()
	defer ss.opMu.Unlock()

	m.mu.Lock()
	meta := ss.meta
	m.mu.Unlock()

	runtimeChanged := false
	if patch.Name != nil {
		if n := strings.TrimSpace(*patch.Name); n != "" {
			meta.Name = n
		}
	}
	if patch.Argv != nil {
		if len(*patch.Argv) == 0 || strings.TrimSpace((*patch.Argv)[0]) == "" {
			return Entry{}, fmt.Errorf("%w: argv cannot be empty", ErrBadSpec)
		}
		if !slices.Equal(meta.Argv, *patch.Argv) {
			runtimeChanged = true
		}
		meta.Argv = slices.Clone(*patch.Argv)
	}
	if patch.Cwd != nil {
		cwd := strings.TrimSpace(*patch.Cwd)
		if cwd != "" {
			st, err := os.Stat(cwd)
			if err != nil || !st.IsDir() {
				return Entry{}, fmt.Errorf("%w: cwd %q is not a directory", ErrBadSpec, cwd)
			}
		}
		if meta.Cwd != cwd {
			runtimeChanged = true
		}
		meta.Cwd = cwd
	}
	if patch.Env != nil {
		if !maps.Equal(meta.Env, patch.Env) {
			runtimeChanged = true
		}
		meta.Env = cloneMap(patch.Env)
	}
	if patch.Secrets != nil {
		next := cleanSecrets(*patch.Secrets)
		if !slices.Equal(meta.Secrets, next) {
			runtimeChanged = true
		}
		meta.Secrets = next
	}
	if patch.Mode != nil {
		nm := normalizeMode(*patch.Mode)
		if meta.Mode != nm {
			runtimeChanged = true
		}
		meta.Mode = nm
	}
	if patch.Health != nil {
		nh := strings.TrimSpace(*patch.Health)
		if meta.Health != nh {
			runtimeChanged = true
		}
		meta.Health = nh
	}
	if patch.StopCmd != nil {
		ns := strings.TrimSpace(*patch.StopCmd)
		if meta.StopCmd != ns {
			runtimeChanged = true
		}
		meta.StopCmd = ns
	}
	if patch.Restart != nil {
		r, err := normalizeRestart(*patch.Restart)
		if err != nil {
			return Entry{}, err
		}
		meta.Restart = r
	}
	if patch.Port != nil {
		if *patch.Port < 0 || *patch.Port > 65535 {
			return Entry{}, fmt.Errorf("%w: invalid port %d", ErrBadSpec, *patch.Port)
		}
		if meta.Port != *patch.Port {
			runtimeChanged = true
		}
		meta.Port = *patch.Port
	}
	meta.UpdatedAt = time.Now().UnixMilli()

	if err := saveMeta(ss.dir, meta); err != nil {
		return Entry{}, err
	}
	running := hold.Alive(ss.dir)
	m.mu.Lock()
	ss.meta = meta
	if running && runtimeChanged {
		ss.restartRequired = true
	}
	m.mu.Unlock()
	m.syncServiceTarget(ss)
	return m.entryOfService(ss), nil
}

// StartService starts a stopped or failed managed service.
func (m *Manager) StartService(ctx context.Context, id string) (Entry, error) {
	ss, err := m.getService(id)
	if err != nil {
		return Entry{}, err
	}
	ss.opMu.Lock()
	defer ss.opMu.Unlock()

	if err := m.startServiceLocked(ctx, ss); err != nil {
		return m.entryOfService(ss), err
	}
	return m.entryOfService(ss), nil
}

// StopService stops a running managed service and disables auto-restart until started again.
func (m *Manager) StopService(ctx context.Context, id string) (Entry, error) {
	ss, err := m.getService(id)
	if err != nil {
		return Entry{}, err
	}
	ss.opMu.Lock()
	defer ss.opMu.Unlock()

	if err := m.stopServiceLocked(ctx, ss); err != nil {
		return m.entryOfService(ss), err
	}
	return m.entryOfService(ss), nil
}

// RestartService stops (if running) and starts a managed service with its latest config.
func (m *Manager) RestartService(ctx context.Context, id string) (Entry, error) {
	ss, err := m.getService(id)
	if err != nil {
		return Entry{}, err
	}
	ss.opMu.Lock()
	defer ss.opMu.Unlock()

	if err := m.stopServiceLocked(ctx, ss); err != nil {
		return m.entryOfService(ss), err
	}
	if err := m.startServiceLocked(ctx, ss); err != nil {
		return m.entryOfService(ss), err
	}
	return m.entryOfService(ss), nil
}

// DeleteService stops and removes a managed service and its directory.
// If the process cannot be stopped, the directory is preserved and an error is returned.
func (m *Manager) DeleteService(ctx context.Context, id string) error {
	ss, err := m.getService(id)
	if err != nil {
		return err
	}
	ss.opMu.Lock()
	defer ss.opMu.Unlock()

	if err := m.stopServiceLocked(ctx, ss); err != nil {
		return err
	}

	m.mu.Lock()
	delete(m.services, id)
	m.mu.Unlock()
	m.reg.RemoveTarget(id)

	return os.RemoveAll(ss.dir)
}

// Logs returns the tail of stdout and/or stderr logs for any registered process.
func (m *Manager) Logs(id string, tailLines int, stream string) (out, errLog, dir string, err error) {
	if tailLines <= 0 {
		tailLines = defaultTail
	}
	dir, err = m.dirFor(id)
	if err != nil {
		return "", "", "", err
	}
	switch strings.ToLower(strings.TrimSpace(stream)) {
	case "", "all":
		out = readRotatedTail(filepath.Join(dir, hold.FileOutLog), maxLogTail, tailLines)
		errLog = readRotatedTail(filepath.Join(dir, hold.FileErrLog), maxLogTail, tailLines)
	case "out", "stdout":
		out = readRotatedTail(filepath.Join(dir, hold.FileOutLog), maxLogTail, tailLines)
	case "err", "stderr":
		errLog = readRotatedTail(filepath.Join(dir, hold.FileErrLog), maxLogTail, tailLines)
	default:
		return "", "", "", fmt.Errorf("%w: invalid stream %q", ErrBadSpec, stream)
	}
	return out, errLog, dir, nil
}

// Snapshot returns the unified view of all managed services and registered external units.
func (m *Manager) Snapshot(ctx context.Context, withHistory bool) Snapshot {
	_ = ctx
	m.syncSourcesIfStale(sourceSyncTTL)
	pm := m.reg.Snapshot()
	byID := make(map[string]procmon.TargetSnapshot, len(pm.Targets))
	for _, t := range pm.Targets {
		byID[t.ID] = t
	}

	m.mu.Lock()
	svcs := make([]*serviceState, 0, len(m.services))
	for _, ss := range m.services {
		svcs = append(svcs, ss)
	}
	exts := make([]External, 0, len(m.externals))
	for _, ext := range m.externals {
		exts = append(exts, ext)
	}
	m.mu.Unlock()

	procs := make([]Entry, 0, len(svcs)+len(exts))
	for _, ss := range svcs {
		e := m.entryOfService(ss)
		if ts, ok := byID[ss.meta.ID]; ok {
			if e.State == "running" || e.State == "starting" {
				e.Latest = ts.Latest
			}
			if withHistory {
				e.History = ts.History
			}
		}
		procs = append(procs, e)
	}
	for _, ext := range exts {
		e := m.entryOfExternal(ext)
		if ts, ok := byID[ext.ID]; ok {
			e.Latest = ts.Latest
			if withHistory {
				e.History = ts.History
			}
		}
		procs = append(procs, e)
	}

	kindRank := func(k Kind) int {
		switch k {
		case KindSelf:
			return 0
		case KindService:
			return 1
		case KindAgent:
			return 2
		default:
			return 3
		}
	}
	slices.SortFunc(procs, func(a, b Entry) int {
		return cmp.Or(
			cmp.Compare(kindRank(a.Kind), kindRank(b.Kind)),
			cmp.Compare(a.Name, b.Name),
			cmp.Compare(a.ID, b.ID),
		)
	})

	snap := Snapshot{
		At:    cmp.Or(pm.At, time.Now().UnixMilli()),
		Total: pm.Total,
		Procs: procs,
	}
	if withHistory {
		snap.History = pm.History
	}
	return snap
}

// Get returns a single Entry by ID.
func (m *Manager) Get(ctx context.Context, id string, withHistory bool) (Entry, error) {
	snap := m.Snapshot(ctx, withHistory)
	for _, p := range snap.Procs {
		if p.ID == id {
			return p, nil
		}
	}
	return Entry{}, ErrNotFound
}

func (m *Manager) dirFor(id string) (string, error) {
	lookup := func() (string, bool) {
		m.mu.Lock()
		defer m.mu.Unlock()
		if ss, ok := m.services[id]; ok {
			return ss.dir, true
		}
		if ext, ok := m.externals[id]; ok {
			return ext.Dir, true
		}
		return "", false
	}
	dir, ok := lookup()
	if !ok {
		m.SyncSources()
		dir, ok = lookup()
	}
	if !ok || dir == "" {
		return "", ErrNotFound
	}
	return dir, nil
}

func (m *Manager) getService(id string) (*serviceState, error) {
	m.mu.Lock()
	if ss, ok := m.services[id]; ok {
		m.mu.Unlock()
		return ss, nil
	}
	if _, ok := m.externals[id]; ok {
		m.mu.Unlock()
		return nil, ErrReadOnly
	}
	m.mu.Unlock()

	m.syncSourcesIfStale(sourceSyncTTL)
	m.mu.Lock()
	defer m.mu.Unlock()
	if ss, ok := m.services[id]; ok {
		return ss, nil
	}
	if _, ok := m.externals[id]; ok {
		return nil, ErrReadOnly
	}
	return nil, ErrNotFound
}

func (m *Manager) loadPersisted() error {
	entries, err := os.ReadDir(m.o.Dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, de := range entries {
		if !de.IsDir() {
			continue
		}
		dir := filepath.Join(m.o.Dir, de.Name())
		b, err := os.ReadFile(filepath.Join(dir, metaFile))
		if err != nil {
			continue
		}
		var meta serviceMeta
		if err := json.Unmarshal(b, &meta); err != nil || meta.ID == "" {
			continue
		}
		if meta.Restart == "" {
			meta.Restart = RestartNo
		}
		ss := &serviceState{
			meta:  meta,
			dir:   dir,
			unit:  m.o.UnitPrefix + meta.ID,
			state: "stopped",
		}
		m.services[meta.ID] = ss
		m.syncServiceTarget(ss)
	}
	return nil
}

func (m *Manager) syncServiceTarget(ss *serviceState) {
	m.mu.Lock()
	id, name, dir, cwd, argv, restart := ss.meta.ID, ss.meta.Name, ss.dir, ss.meta.Cwd, slices.Clone(ss.meta.Argv), ss.meta.Restart
	m.mu.Unlock()
	cidFiles := serviceCIDCandidates(dir, cwd, id, argv)
	m.reg.SetTarget(procmon.TargetSpec{
		ID:      id,
		Name:    name,
		Kind:    procmon.KindService,
		Restart: string(restart),
		PIDs: func() []int {
			return hold.LivePIDs(dir)
		},
		Cgroups: func() []string {
			if !hold.Alive(dir) {
				return nil
			}
			return readContainerIDs(cidFiles)
		},
	})
}

func serviceCIDCandidates(dir, cwd, id string, argv []string) []string {
	out := []string{filepath.Join(dir, cidFile)}
	add := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" {
			return
		}
		if !filepath.IsAbs(p) && cwd != "" {
			p = filepath.Join(cwd, p)
		}
		if !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	for i := 0; i < len(argv); i++ {
		arg := argv[i]
		if v, ok := strings.CutPrefix(arg, "--cidfile="); ok {
			add(v)
		} else if arg == "--cidfile" && i+1 < len(argv) {
			add(argv[i+1])
			i++
		}
	}
	if cwd != "" {
		if id != "" {
			add(filepath.Join(cwd, id+".cid"))
		}
		add(filepath.Join(cwd, cidFile))
	}
	return out
}

func readContainerIDs(paths []string) []string {
	var out []string
	for _, p := range paths {
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		v := strings.TrimSpace(string(raw))
		if v != "" && !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}

func (m *Manager) startServiceLocked(ctx context.Context, ss *serviceState) error {
	if m.o.Launcher == nil {
		return fmt.Errorf("%w: launcher unavailable", ErrBadSpec)
	}
	if m.exe == "" {
		return fmt.Errorf("%w: executable path unavailable", ErrBadSpec)
	}
	// If the holder lock is already held, the service is already running.
	if hold.Alive(ss.dir) {
		m.mu.Lock()
		ss.state = "running"
		ss.meta.WantRunning = true
		meta := ss.meta
		m.mu.Unlock()
		_ = saveMeta(ss.dir, meta)
		return nil
	}
	// Also check if the launcher still tracks a dying unit before reusing its name.
	if us, err := m.o.Launcher.State(ctx, ss.unit); err == nil && us.Exists {
		m.mu.Lock()
		ss.state = "running"
		ss.meta.WantRunning = true
		meta := ss.meta
		m.mu.Unlock()
		_ = saveMeta(ss.dir, meta)
		return nil
	}

	m.mu.Lock()
	meta := ss.meta
	ss.state = "starting"
	if meta.Health != "" {
		ss.healthState = "starting"
	} else {
		ss.healthState = ""
	}
	ss.healthFails = 0
	ss.lastProbe = time.Time{}
	ss.webPort = 0
	ss.webAsked = time.Time{}
	ss.exitCode = nil
	ss.signal = ""
	m.mu.Unlock()

	_ = os.Remove(filepath.Join(ss.dir, cidFile))

	isConsole := normalizeMode(meta.Mode) == "console"
	hspec := hold.Spec{
		Argv:        slices.Clone(meta.Argv),
		Env:         m.buildEnv(meta.ID, ss.dir, meta.Env, meta.Secrets, meta.Port),
		Cwd:         meta.Cwd,
		StopGraceMS: int(hold.DefaultStopGrace.Milliseconds()),
		DirectTerm:  !isConsole && meta.StopCmd == "",
		StopCmd:     meta.StopCmd,
		MaxLogBytes: m.o.MaxLogBytes,
	}
	if _, err := hold.Launch(ctx, hold.LaunchOptions{
		Launcher:  m.o.Launcher,
		Unit:      ss.unit,
		Exe:       m.exe,
		Dir:       ss.dir,
		Spec:      hspec,
		Wait:      3 * time.Second,
		WaitInput: isConsole,
	}); err != nil {
		m.mu.Lock()
		ss.state = "failed"
		m.mu.Unlock()
		return err
	}

	now := time.Now().UnixMilli()
	ex, _ := hold.ReadExit(ss.dir)
	m.mu.Lock()
	ss.meta.WantRunning = true
	ss.meta.StartedAt = now
	ss.meta.UpdatedAt = now
	ss.restartRequired = false
	if ex != nil && !hold.Alive(ss.dir) {
		ss.applyExitLocked(ex)
	} else {
		ss.state = "running"
	}
	meta = ss.meta
	m.mu.Unlock()
	_ = saveMeta(ss.dir, meta)
	m.syncServiceTarget(ss)
	return nil
}

func (m *Manager) stopServiceLocked(ctx context.Context, ss *serviceState) error {
	m.mu.Lock()
	ss.meta.WantRunning = false
	ss.meta.UpdatedAt = time.Now().UnixMilli()
	ss.fails = 0
	ss.healthFails = 0
	ss.lastProbe = time.Time{}
	ss.healthState = ""
	ss.nextRestart = time.Time{}
	meta := ss.meta
	m.mu.Unlock()
	_ = saveMeta(ss.dir, meta)

	if err := m.stopUnitLocked(ctx, ss); err != nil {
		return err
	}

	m.mu.Lock()
	ss.state = "stopped"
	ss.restartRequired = false
	m.mu.Unlock()
	return nil
}

func (m *Manager) stopUnitLocked(ctx context.Context, ss *serviceState) error {
	if m.o.Launcher == nil {
		return nil
	}
	alive := hold.Alive(ss.dir)
	if !alive {
		if us, err := m.o.Launcher.State(ctx, ss.unit); err == nil && us.Exists {
			alive = true
		}
	}
	if !alive {
		return nil
	}
	if err := m.o.Launcher.Stop(ctx, ss.unit); err != nil {
		return err
	}
	gone, err := m.waitUnitGone(ctx, ss, hold.DefaultStopGrace+3*time.Second)
	if err != nil {
		return err
	}
	if !gone {
		hold.KillGroup(ss.dir)
		_ = m.o.Launcher.Kill(ctx, ss.unit, "KILL", false)
		gone, err = m.waitUnitGone(ctx, ss, 2*time.Second)
		if err != nil {
			return err
		}
		if !gone {
			return fmt.Errorf("%w: %s", ErrStopTimeout, ss.meta.ID)
		}
	}
	return nil
}

func (m *Manager) waitUnitGone(ctx context.Context, ss *serviceState, timeout time.Duration) (bool, error) {
	deadline := time.Now().Add(timeout)
	for {
		if !hold.Alive(ss.dir) {
			if us, err := m.o.Launcher.State(ctx, ss.unit); err != nil || !us.Exists {
				return true, nil
			}
		}
		if time.Now().After(deadline) {
			return false, nil
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(40 * time.Millisecond):
		}
	}
}

func (m *Manager) reconcileAll(ctx context.Context) {
	if m.o.Launcher == nil {
		return
	}
	m.mu.Lock()
	var svcs []*serviceState
	for _, ss := range m.services {
		// Only poll services that want to run or were thought running: zero idle work.
		if ss.meta.WantRunning || ss.state == "running" || ss.state == "starting" {
			svcs = append(svcs, ss)
		}
	}
	m.mu.Unlock()

	now := time.Now()
	for _, ss := range svcs {
		if !ss.opMu.TryLock() {
			continue
		}
		m.reconcileOneLocked(ctx, ss, now)
		ss.opMu.Unlock()
	}
}

func (m *Manager) reconcileOneLocked(ctx context.Context, ss *serviceState, now time.Time) {
	// Fast in-process lock check (zero systemctl subprocess overhead).
	if hold.Alive(ss.dir) {
		m.mu.Lock()
		port := ss.meta.Port
		health := ss.meta.Health
		prevHealth := ss.healthState
		lastProbe := ss.lastProbe
		startedAt := ss.meta.StartedAt
		want := ss.meta.WantRunning
		policy := ss.meta.Restart
		nextAt := ss.nextRestart
		m.mu.Unlock()

		hs := prevHealth
		probedNow := false
		if health == "" {
			hs = ""
		} else if m.active.Load() || lastProbe.IsZero() || now.Sub(lastProbe) >= m.o.IdleHealthInterval {
			hs = probeHealth(ctx, port, health)
			probedNow = true
		}

		needHealthRestart := false
		m.mu.Lock()
		ss.state = "running"
		if health == "" {
			ss.healthState = ""
			ss.healthFails = 0
		} else if probedNow {
			ss.lastProbe = now
			if hs == "healthy" {
				ss.healthState = "healthy"
				ss.healthFails = 0
			} else {
				inGrace := prevHealth != "healthy" && startedAt > 0 && now.Sub(time.UnixMilli(startedAt)) < m.o.HealthGrace
				if inGrace {
					ss.healthState = "starting"
					ss.healthFails = 0
				} else {
					ss.healthState = "unhealthy"
					ss.healthFails++
					if want && (policy == RestartAlways || policy == RestartOnFailure) && ss.healthFails >= m.o.MaxHealthFails && (nextAt.IsZero() || !now.Before(nextAt)) {
						ss.fails++
						delay := min(time.Second<<min(ss.fails-1, 5), maxBackoff)
						ss.nextRestart = now.Add(delay)
						ss.healthFails = 0
						ss.lastProbe = time.Time{}
						needHealthRestart = true
					}
				}
			}
		}
		if !needHealthRestart && startedAt > 0 && now.Sub(time.UnixMilli(startedAt)) >= stableRunAfter && (health == "" || ss.healthState == "healthy") {
			ss.fails = 0
		}
		m.mu.Unlock()

		if needHealthRestart {
			if m.o.Logf != nil {
				m.o.Logf("prochost: service %s unhealthy for %d probes; restarting", ss.meta.ID, m.o.MaxHealthFails)
			}
			if err := m.stopUnitLocked(ctx, ss); err != nil {
				if m.o.Logf != nil {
					m.o.Logf("prochost: stop unhealthy %s: %v", ss.meta.ID, err)
				}
				return
			}
			if err := m.startServiceLocked(ctx, ss); err != nil && m.o.Logf != nil {
				m.o.Logf("prochost: restart unhealthy %s: %v", ss.meta.ID, err)
			}
			return
		}
		m.askWeb(ctx, ss, now)
		return
	}

	ex, _ := hold.ReadExit(ss.dir)
	m.mu.Lock()
	want := ss.meta.WantRunning
	policy := ss.meta.Restart
	nextAt := ss.nextRestart
	if ex != nil {
		ss.applyExitLocked(ex)
	} else if !want {
		ss.state = "stopped"
	}
	failed := ex == nil || ex.Signal != nil || ex.Code == nil || *ex.Code != 0
	shouldRestart := want && (policy == RestartAlways || (policy == RestartOnFailure && failed))
	if !shouldRestart {
		if want {
			ss.meta.WantRunning = false
			ss.restartRequired = false
			meta := ss.meta
			m.mu.Unlock()
			_ = saveMeta(ss.dir, meta)
			return
		}
		m.mu.Unlock()
		return
	}
	if !nextAt.IsZero() && now.Before(nextAt) {
		m.mu.Unlock()
		return
	}
	ss.fails++
	delay := min(time.Second<<min(ss.fails-1, 5), maxBackoff)
	ss.nextRestart = now.Add(delay)
	m.mu.Unlock()

	if err := m.startServiceLocked(ctx, ss); err != nil && m.o.Logf != nil {
		m.o.Logf("prochost: restart %s: %v", ss.meta.ID, err)
	}
}

func (ss *serviceState) applyExitLocked(ex *hold.Exit) {
	if ex.Code != nil {
		c := *ex.Code
		ss.exitCode = &c
	} else {
		ss.exitCode = nil
	}
	if ex.Signal != nil {
		ss.signal = *ex.Signal
	} else {
		ss.signal = ""
	}
	if ss.signal != "" || (ss.exitCode != nil && *ss.exitCode != 0) {
		ss.state = "failed"
	} else {
		ss.state = "stopped"
	}
}

func (m *Manager) entryOfService(ss *serviceState) Entry {
	m.mu.Lock()
	meta := ss.meta
	st := ss.state
	hs := ss.healthState
	web := ss.web
	dirty := ss.restartRequired
	code := ss.exitCode
	sig := ss.signal
	dir := ss.dir
	unit := ss.unit
	m.mu.Unlock()

	pid := 0
	if hold.Alive(dir) {
		st = "running"
		pid = hold.ReadPID(dir)
	} else if st == "running" || st == "starting" {
		if ex, _ := hold.ReadExit(dir); ex != nil {
			if ex.Code != nil {
				c := *ex.Code
				code = &c
			}
			if ex.Signal != nil {
				sig = *ex.Signal
			}
			if sig != "" || (code != nil && *code != 0) {
				st = "failed"
			} else {
				st = "stopped"
			}
		} else {
			st = "stopped"
		}
	}
	if st == "" {
		st = "stopped"
	}
	return Entry{
		ID:              meta.ID,
		Name:            meta.Name,
		Kind:            KindService,
		State:           st,
		Unit:            unit,
		Dir:             dir,
		Argv:            slices.Clone(meta.Argv),
		Cwd:             meta.Cwd,
		Env:             cloneMap(meta.Env),
		Secrets:         slices.Clone(meta.Secrets),
		Mode:            normalizeMode(meta.Mode),
		Health:          meta.Health,
		HealthState:     hs,
		StopCmd:         meta.StopCmd,
		Restart:         meta.Restart,
		Port:            meta.Port,
		Web:             web && meta.Port > 0,
		RestartRequired: dirty && st == "running",
		PID:             pid,
		ExitCode:        code,
		Signal:          sig,
		StartedAt:       meta.StartedAt,
		UpdatedAt:       meta.UpdatedAt,
	}
}

func (m *Manager) entryOfExternal(ext External) Entry {
	pid := 0
	if ext.PIDs != nil {
		if pids := ext.PIDs(); len(pids) > 0 {
			pid = pids[0]
		}
	}
	st := ""
	if ext.StateFn != nil {
		st = ext.StateFn()
	}
	if st == "" {
		if pid > 0 {
			st = "running"
		} else {
			st = "stopped"
		}
	}
	return Entry{
		ID:        ext.ID,
		Name:      cmp.Or(ext.Name, ext.ID),
		Kind:      ext.Kind,
		State:     st,
		Unit:      ext.Unit,
		Dir:       ext.Dir,
		Version:   ext.Version,
		PID:       pid,
		StartedAt: ext.StartedAt,
		Session:   ext.Session,
		Agent:     ext.Agent,
	}
}

// safeEnvKeys are baseline non-secret environment variables passed to managed services
// by default so daemon secrets/tokens are never dumped into spec.json.
var safeEnvKeys = map[string]bool{
	"PATH": true, "HOME": true, "USER": true, "LOGNAME": true, "SHELL": true,
	"LANG": true, "TERM": true, "TZ": true, "TMPDIR": true,
	"SYSTEMROOT": true, "COMSPEC": true, "TEMP": true, "TMP": true,
	"USERPROFILE": true, "PATHEXT": true, "HOMEDRIVE": true, "HOMEPATH": true,
}

func defaultServiceEnv() []string {
	var out []string
	for _, kv := range os.Environ() {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		ku := strings.ToUpper(k)
		if safeEnvKeys[ku] || strings.HasPrefix(ku, "LC_") || strings.HasPrefix(ku, "XDG_") {
			out = append(out, kv)
		}
	}
	return out
}

func normalizeMode(m string) string {
	if strings.EqualFold(strings.TrimSpace(m), "console") {
		return "console"
	}
	return "service"
}

func cleanSecrets(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}

func (m *Manager) buildEnv(id, dir string, extra map[string]string, secrets []string, port int) []string {
	var base []string
	if m.o.BaseEnv != nil {
		base = m.o.BaseEnv()
	} else {
		base = defaultServiceEnv()
	}
	kv := make(map[string]string, len(base)+len(extra)+len(secrets)+3)
	for _, e := range base {
		if k, v, ok := strings.Cut(e, "="); ok {
			kv[k] = v
		}
	}
	if id != "" {
		kv["IRIDIUM_PROC_ID"] = id
	}
	if dir != "" {
		kv["IRIDIUM_PROC_DIR"] = dir
	}
	if port > 0 {
		kv["PORT"] = fmt.Sprintf("%d", port)
	}
	for k, v := range extra {
		if strings.TrimSpace(k) != "" {
			kv[k] = v
		}
	}
	if m.o.ResolveSecret != nil {
		for _, name := range secrets {
			if val, ok := m.o.ResolveSecret(name); ok {
				kv[name] = val
			}
		}
	}
	keys := make([]string, 0, len(kv))
	for k := range kv {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+kv[k])
	}
	return out
}

func saveMeta(dir string, meta serviceMeta) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, metaFile+".tmp")
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, metaFile))
}

func newServiceID() string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return "p-" + hex.EncodeToString(b[:])
}

func cloneMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// readRotatedTail reads up to maxBytes across path+".1" (if needed) and path, then returns the last maxLines lines.
func readRotatedTail(path string, maxBytes int64, maxLines int) string {
	cur := readTailBytes(path, maxBytes)
	var combined []byte
	if int64(len(cur)) < maxBytes {
		prev := readTailBytes(path+".1", maxBytes-int64(len(cur)))
		if len(prev) > 0 {
			combined = append(prev, cur...)
		} else {
			combined = cur
		}
	} else {
		combined = cur
	}
	if len(combined) == 0 {
		return ""
	}
	if maxLines > 0 {
		lines := bytes.Split(combined, []byte{'\n'})
		if len(lines) > maxLines {
			lines = lines[len(lines)-maxLines:]
			combined = bytes.Join(lines, []byte{'\n'})
		}
	}
	return string(combined)
}

func readTailBytes(path string, maxBytes int64) []byte {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.Size() == 0 {
		return nil
	}
	size := st.Size()
	start := int64(0)
	if size > maxBytes {
		start = size - maxBytes
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return nil
	}
	b, err := io.ReadAll(io.LimitReader(f, maxBytes))
	if err != nil {
		return nil
	}
	if start > 0 {
		if idx := bytes.IndexByte(b, '\n'); idx >= 0 {
			b = b[idx+1:]
		}
	}
	return b
}
