// Package core owns the per-Host system-manager use cases: probing the
// remote command inventory, sampling the overview, processes, listening
// ports, and systemd services, and running the confirmed destructive actions.
//
// The remote commands are fixed POSIX shell templates; a user cannot extend
// them. Every command runs through a Connection lease opened by the injected
// Connector, so the same host-key trust decision a Session uses gates every
// sample and action. The package is pure Go: it imports no adapter and no UI.
package core

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	domainmonitor "github.com/mslxl/natcatty/domain/monitor"
	domainvault "github.com/mslxl/natcatty/domain/vault"
)

// Tab is one independently refreshed surface.
type Tab string

const (
	TabOverview   Tab = "overview"
	TabProcesses  Tab = "processes"
	TabPorts      Tab = "ports"
	TabServices   Tab = "services"
	TabTmux       Tab = "tmux"
	TabDocker     Tab = "docker"
	TabKubernetes Tab = "kubernetes"
	TabGPU        Tab = "gpu"
	// TabExtensions is the host-owned Extensions tab. It is not a remote
	// sampler: its data comes from plugin sections, so this package never
	// builds a command for it and never probes capabilities for it.
	TabExtensions Tab = "extensions"
)

// Tabs lists ticket 45's core tabs in display order. Ticket 46 extends the
// surface with ExtendedTabs; keeping the core list stable lets the core
// self-test and its callers enumerate exactly what they cover.
var Tabs = []Tab{TabOverview, TabProcesses, TabPorts, TabServices}

// ExtendedTabs lists every tab in the original's default display order. The
// Kubernetes tab is detected separately and is offered only when kubectl is
// present on the Host.
var ExtendedTabs = []Tab{
	TabOverview, TabProcesses, TabPorts, TabServices, TabTmux, TabDocker,
	TabKubernetes, TabGPU, TabExtensions,
}

// SnapshotCollectors lists the built-in collectors the Host snapshot service
// may run, in canonical order. Extensions is not one of them.
var SnapshotCollectors = []Tab{
	TabOverview, TabProcesses, TabPorts, TabServices, TabTmux, TabDocker, TabGPU,
}

// IsSnapshotCollector reports whether tab is one of the fixed collectors the
// Host snapshot service exposes.
func IsSnapshotCollector(tab Tab) bool {
	for _, collector := range SnapshotCollectors {
		if collector == tab {
			return true
		}
	}
	return false
}

// DefaultInterval returns the original's refresh cadence for tab: three
// seconds for overview, processes, ports, tmux, and GPU, and five for
// services, the container list, and Kubernetes.
func DefaultInterval(tab Tab) time.Duration {
	if tab == TabServices || tab == TabDocker || tab == TabKubernetes {
		return 5 * time.Second
	}
	return 3 * time.Second
}

// Status is a tab's sampling state. It never carries display text; the
// surface localizes each value.
type Status string

const (
	// StatusIdle is a tab that has not sampled yet.
	StatusIdle Status = "idle"
	// StatusConnecting is a tab whose transport or capability probe is
	// under way.
	StatusConnecting Status = "connecting"
	// StatusLive is a tab whose last sample succeeded.
	StatusLive Status = "live"
	// StatusLogin is a Host whose credentials or host key were refused.
	StatusLogin Status = "login"
	// StatusError is a recoverable failure; the tab retries.
	StatusError Status = "error"
	// StatusUnsupported is an operating system the manager cannot inspect.
	StatusUnsupported Status = "unsupported"
	// StatusUnavailable is a typed degraded state for a missing remote
	// command. The other tabs keep working.
	StatusUnavailable Status = "unavailable"
)

// Reason classifies a status for localized display.
type Reason string

const (
	ReasonNone             Reason = ""
	ReasonHostKey          Reason = "host_key"
	ReasonAuth             Reason = "auth"
	ReasonNetwork          Reason = "network"
	ReasonTimeout          Reason = "timeout"
	ReasonOS               Reason = "os"
	ReasonCancelled        Reason = "cancelled"
	ReasonInternal         Reason = "internal"
	ReasonPermission       Reason = "permission"
	ReasonUnsupported      Reason = "unsupported"
	ReasonMissingProcesses Reason = "missing_processes"
	ReasonMissingPorts     Reason = "missing_ports"
	ReasonMissingSystemctl Reason = "missing_systemctl"
	ReasonMissingTmux      Reason = "missing_tmux"
	ReasonMissingDocker    Reason = "missing_docker"
	ReasonDockerDaemon     Reason = "docker_daemon"
	// ReasonMissingContainerRuntime is a Host with none of docker, podman, or
	// nerdctl installed.
	ReasonMissingContainerRuntime Reason = "missing_container_runtime"
	// ReasonContainerDaemon is an unreachable podman or nerdctl daemon.
	ReasonContainerDaemon Reason = "container_daemon"
	ReasonMissingKubectl  Reason = "missing_kubectl"
	// ReasonKubernetesForbidden is a cluster that refused a list without a
	// transport or authentication failure.
	ReasonKubernetesForbidden Reason = "kubernetes_forbidden"
	// ReasonClusterUnreachable is a kubeconfig context whose API server did
	// not answer.
	ReasonClusterUnreachable Reason = "cluster_unreachable"
)

// Error is a typed application failure. The surface maps Reason to a
// localized message; Detail stays a developer diagnostic.
type Error struct {
	Reason Reason
	Cause  error
}

func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	if e.Cause != nil {
		return e.Cause.Error()
	}
	return string(e.Reason)
}

func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// ExecResult is one remote command's reply.
type ExecResult struct {
	Stdout          string
	Stderr          string
	ExitCode        int
	HasExitCode     bool
	SSHResponseTime time.Duration
}

// Connector opens one channel-capable lease to a Host. The implementation
// must run the shared host-key trust path before returning.
type Connector interface {
	Open(ctx context.Context, host domainvault.Host) (Connection, error)
}

// Connection is a leased transport used only for exec commands.
type Connection interface {
	Exec(ctx context.Context, command string) (ExecResult, error)
	Close() error
}

// Capabilities is the probed remote command inventory.
type Capabilities struct {
	OS           string
	HasPs        bool
	HasTop       bool
	HasSs        bool
	HasNetstat   bool
	HasLsof      bool
	HasSystemctl bool
	HasTmux      bool
	HasDocker    bool
	HasPodman    bool
	HasNerdctl   bool
	HasKubectl   bool
	HasNvidiaSmi bool
	HasNpuSmi    bool
}

// Available reports whether tab can run for these capabilities, and the
// typed reason when it cannot.
func (c Capabilities) Available(tab Tab) (bool, Reason) {
	switch tab {
	case TabOverview:
		if c.OS == "linux" || c.OS == "darwin" {
			return true, ReasonNone
		}
		return false, ReasonOS
	case TabProcesses:
		if c.HasPs || c.HasTop {
			return true, ReasonNone
		}
		return false, ReasonMissingProcesses
	case TabPorts:
		if c.HasSs || c.HasNetstat || c.HasLsof {
			return true, ReasonNone
		}
		return false, ReasonMissingPorts
	case TabServices:
		if c.HasSystemctl {
			return true, ReasonNone
		}
		return false, ReasonMissingSystemctl
	case TabTmux:
		if c.HasTmux {
			return true, ReasonNone
		}
		return false, ReasonMissingTmux
	case TabDocker:
		// Any detected container engine keeps the tab; a Host with only
		// Docker behaves exactly as it did before the runtime switcher.
		if len(c.ContainerRuntimes()) > 0 {
			return true, ReasonNone
		}
		return false, ReasonMissingContainerRuntime
	case TabKubernetes:
		if c.HasKubectl {
			return true, ReasonNone
		}
		return false, ReasonMissingKubectl
	case TabGPU:
		// A Host without a GPU is a normal, live empty state rather than an
		// unavailable tab; only an operating system this probe cannot read
		// makes the tab unsupported.
		if c.OS == "linux" || c.OS == "darwin" {
			return true, ReasonNone
		}
		return false, ReasonOS
	}
	return false, ReasonInternal
}

// Overview is the summary fields the original showed for a Host.
type Overview struct {
	Hostname      string    `json:"hostname"`
	OSName        string    `json:"os_name"`
	KernelRelease string    `json:"kernel_release"`
	UptimeSeconds float64   `json:"uptime_seconds"`
	LoadAverage   []float64 `json:"load_average"`
	Cores         int       `json:"cores"`
	// CPUPercent is NaN until a second Linux counter reading establishes a
	// delta; macOS reports a direct percentage.
	CPUPercent float64 `json:"cpu_percent"`
	// CPUPerCore is one utilization percentage per logical core, index 0
	// being C1. It is empty when the Host reports no per-core counters, and
	// an entry is NaN until a second reading establishes its delta.
	CPUPerCore  []float64 `json:"cpu_per_core,omitempty"`
	MemUsedMB   float64   `json:"mem_used_mb"`
	MemTotalMB  float64   `json:"mem_total_mb"`
	SwapUsedMB  float64   `json:"swap_used_mb"`
	SwapTotalMB float64   `json:"swap_total_mb"`
	DiskUsedGB  float64   `json:"disk_used_gb"`
	DiskTotalGB float64   `json:"disk_total_gb"`
	domainmonitor.OverviewDetails
	SSHResponseTime time.Duration
	TopProcesses    []Process
	History         []OverviewPoint
}

type OverviewPoint struct {
	domainmonitor.Point
	GPUUsage map[string]float64
}

// Process is one row of the process list.
type Process struct {
	PID        int     `json:"pid"`
	PPID       int     `json:"ppid"`
	User       string  `json:"user"`
	Stat       string  `json:"stat"`
	CPUPercent float64 `json:"cpu_percent"`
	MemPercent float64 `json:"mem_percent"`
	RSSKB      int64   `json:"rss_kb"`
	VSZKB      int64   `json:"vsz_kb"`
	Elapsed    string  `json:"elapsed"`
	Command    string  `json:"command"`
}

// Port is one listening socket. PID is zero when the collector could not
// attribute it; ProcessName is then empty too.
type Port struct {
	Protocol    string `json:"protocol"`
	Address     string `json:"address"`
	Port        int    `json:"port"`
	PID         int    `json:"pid"`
	ProcessName string `json:"process_name"`
}

// Unit is one systemd unit.
type Unit struct {
	Name        string `json:"name"`
	LoadState   string `json:"load_state"`
	ActiveState string `json:"active_state"`
	SubState    string `json:"sub_state"`
	Description string `json:"description"`
	Scope       string `json:"scope"`
}

// TmuxSession is one tmux session.
type TmuxSession struct {
	Name     string `json:"name"`
	Windows  int    `json:"windows"`
	Attached bool   `json:"attached"`
	// Created is the Unix creation timestamp; zero when the reply used the
	// plain list format, which does not include it.
	Created int64 `json:"created"`
}

// Container is one Docker container from `docker ps -a`.
type Container struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Image     string `json:"image"`
	State     string `json:"state"`
	Status    string `json:"status"`
	Ports     string `json:"ports"`
	CreatedAt string `json:"created_at"`
}

// Image is one Docker image from `docker images`.
type Image struct {
	ID         string `json:"id"`
	Repository string `json:"repository"`
	Tag        string `json:"tag"`
	Size       string `json:"size"`
	CreatedAt  string `json:"created_at"`
	Digest     string `json:"digest"`
}

// Name is the repository and tag as one display value. A dangling image has
// no repository, so its id identifies it instead of Docker's "<none>" text.
func (i Image) Name() string {
	if i.Repository != "" && i.Repository != "<none>" {
		if i.Tag != "" && i.Tag != "<none>" {
			return i.Repository + ":" + i.Tag
		}
		return i.Repository
	}
	return i.ID
}

// Pod is one Kubernetes pod from `kubectl get pods -o json`. The Host's own
// kubeconfig supplies the cluster; the manager stores no cluster credential.
type Pod struct {
	Name       string
	Namespace  string
	Status     string
	Restarts   int
	Age        string
	Containers []string
	// RunningContainers lists the containers with a running state, in the
	// pod's declared order. The first one is the terminal target.
	RunningContainers []string
}

// TerminalContainer returns the container a terminal should exec into: the
// first running container, otherwise the pod's first declared container. An
// empty result lets kubectl choose its default.
func (p Pod) TerminalContainer() string {
	if len(p.RunningContainers) > 0 {
		return p.RunningContainers[0]
	}
	if len(p.Containers) > 0 {
		return p.Containers[0]
	}
	return ""
}

// Kubernetes is one Host's pod inventory and namespace scope. An empty
// Namespaces slice can mean the cluster forbids listing them; Pods still
// carries the current namespace's rows.
type Kubernetes struct {
	Namespaces []string
	Pods       []Pod
	// Namespace is the namespace the listed pods belong to; empty when no
	// pod reported one, in which case the Host's kubeconfig decides.
	Namespace string
}

// GPUDevice is one NVIDIA device from nvidia-smi. A metric the driver does
// not report is NaN, so the surface can render a dash instead of a zero.
type GPUDevice struct {
	Vendor             string  `json:"vendor"`
	Index              int     `json:"index"`
	UUID               string  `json:"uuid"`
	Name               string  `json:"name"`
	UtilizationPercent float64 `json:"utilization_percent"`
	MemoryUsedMB       float64 `json:"memory_used_mb"`
	MemoryTotalMB      float64 `json:"memory_total_mb"`
	TemperatureC       float64 `json:"temperature_c"`
	PowerDrawW         float64 `json:"power_draw_w"`
	PowerLimitW        float64 `json:"power_limit_w"`
	FanPercent         float64 `json:"fan_percent"`
	DriverVersion      string  `json:"driver_version"`
}

// GPUInfo is one Host's accelerator inventory. An empty Devices slice is the
// normal state on a Host without a GPU.
type GPUInfo struct {
	Devices       []GPUDevice `json:"devices"`
	DriverVersion string      `json:"driver_version"`
}

// DocumentKind names a read-only Docker output view.
type DocumentKind string

const (
	DocumentInspect DocumentKind = "inspect"
	DocumentLogs    DocumentKind = "logs"
)

// DockerDocument is a bounded inspect or log reply for the surface.
type DockerDocument struct {
	Kind        DocumentKind
	ContainerID string
	Text        string
	Truncated   bool
}

// TabState is one tab's latest sample and status.
type TabState struct {
	Tab        Tab
	Status     Status
	Reason     Reason
	Detail     string
	At         time.Time
	Latency    time.Duration
	Overview   Overview
	Processes  []Process
	Ports      []Port
	Services   []Unit
	Sessions   []TmuxSession
	Containers []Container
	Images     []Image
	Kubernetes Kubernetes
	GPU        GPUInfo
}

// Snapshot is the service's publication to the surface. Slices and maps are
// copies; a reader may not mutate service state.
type Snapshot struct {
	HostID string
	Active Tab
	// CapabilitiesHost names the Host the cached probe belongs to. A surface
	// uses it to tell an unprobed Host from one that genuinely lacks a tool.
	CapabilitiesHost    string
	Capabilities        Capabilities
	ContainerRuntime    ContainerRuntime
	KubernetesNamespace string
	Tabs                map[Tab]TabState
}

// ServiceAction is a systemd unit action the manager may run.
type ServiceAction string

const (
	ServiceStart   ServiceAction = "start"
	ServiceStop    ServiceAction = "stop"
	ServiceRestart ServiceAction = "restart"
)

// Scope is a unit's systemd scope.
type Scope string

const (
	ScopeSystem Scope = "system"
	ScopeUser   Scope = "user"
)

// ActionKind identifies a confirmed destructive action.
type ActionKind string

const (
	ActionSignal        ActionKind = "signal"
	ActionServiceAction ActionKind = "service"
	ActionTmuxCreate    ActionKind = "tmux_create"
	ActionTmuxKill      ActionKind = "tmux_kill"
	ActionDockerStart   ActionKind = "docker_start"
	ActionDockerStop    ActionKind = "docker_stop"
	ActionDockerRemove  ActionKind = "docker_remove"
	ActionDockerInspect ActionKind = "docker_inspect"
	ActionDockerLogs    ActionKind = "docker_logs"
	// ActionPanel is one plugin action dispatched from its own Extensions
	// section. The plugin performs the effect through its own permissions.
	ActionPanel ActionKind = "panel"
)

// ActionResult reports the command that ran and its reply.
type ActionResult struct {
	Kind        ActionKind
	Command     string
	Stdout      string
	Stderr      string
	ExitCode    int
	HasExitCode bool
}

// Option customizes a Service.
type Option func(*Service)

// WithClock replaces the source of time. Tests use it for stable samples.
func WithClock(now func() time.Time) Option {
	return func(s *Service) {
		if now != nil {
			s.now = now
		}
	}
}

// Service samples one Host's active tab off the UI thread and runs confirmed
// actions. Start, Stop, Refresh, and Snapshot are called on the UI thread;
// sampling and action goroutines publish through the lock.
type Service struct {
	connector Connector
	now       func() time.Time

	ctx    context.Context
	cancel context.CancelFunc

	mu        sync.Mutex
	host      domainvault.Host
	active    Tab
	interval  time.Duration
	caps      Capabilities
	capsHost  string
	runtime   ContainerRuntime
	namespace string
	tabs      map[Tab]TabState
	runCancel context.CancelFunc
	gen       uint64
	listeners map[int]func()
	nextID    int
	closed    bool
	runs      sync.WaitGroup
	actions   sync.WaitGroup
}

// NewService returns a system-manager service over connector.
func NewService(connector Connector, opts ...Option) *Service {
	ctx, cancel := context.WithCancel(context.Background())
	service := &Service{
		connector: connector,
		now:       time.Now,
		ctx:       ctx,
		cancel:    cancel,
		runtime:   RuntimeDocker,
		tabs:      make(map[Tab]TabState),
		listeners: make(map[int]func()),
	}
	for _, opt := range opts {
		opt(service)
	}
	return service
}

// Subscribe adds a redraw listener and returns its unsubscribe function. The
// listener runs outside the service lock and must not block.
func (s *Service) Subscribe(fn func()) func() {
	if fn == nil {
		return func() {}
	}
	s.mu.Lock()
	id := s.nextID
	s.nextID++
	s.listeners[id] = fn
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		delete(s.listeners, id)
		s.mu.Unlock()
	}
}

// Start samples host's tab at interval. It replaces the previous demand; a
// Host change clears the cached tab data so one Host's rows never show under
// another. An interval at or below zero uses tab's default.
func (s *Service) Start(host domainvault.Host, tab Tab, interval time.Duration) error {
	if s.connector == nil {
		return ErrNoConnector
	}
	if string(host.ID) == "" {
		return ErrNoHost
	}
	if tab == TabExtensions {
		return ErrPanelTab
	}
	if interval <= 0 {
		interval = DefaultInterval(tab)
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrClosed
	}
	if string(s.host.ID) != string(host.ID) {
		// A Host switch must never show the previous Host's rows under the
		// new name, and its capability probe does not carry over.
		s.tabs = make(map[Tab]TabState)
		s.caps = Capabilities{}
		s.capsHost = ""
		// Namespaces and contexts belong to one cluster; the next sample
		// resolves them from the new Host's kubeconfig.
		s.namespace = ""
	}
	s.host = host
	s.active = tab
	s.interval = interval
	s.restartLocked()
	s.mu.Unlock()
	s.notify()
	return nil
}

// SetContainerRuntime selects the container engine the Docker tab samples and
// the confirmed actions run. An unknown value falls back to Docker. A Host
// without the selected engine is degraded by its own probe, not by a silent
// substitution here.
func (s *Service) SetContainerRuntime(runtime ContainerRuntime) {
	runtime = NormalizeContainerRuntime(runtime)
	s.mu.Lock()
	if s.closed || s.runtime == runtime {
		s.mu.Unlock()
		return
	}
	s.runtime = runtime
	// The cached list belongs to the previous engine.
	delete(s.tabs, TabDocker)
	restart := s.active == TabDocker && string(s.host.ID) != ""
	if restart {
		s.restartLocked()
	}
	s.mu.Unlock()
	if restart {
		s.notify()
	}
}

// ContainerRuntime returns the selected container engine.
func (s *Service) ContainerRuntime() ContainerRuntime {
	s.mu.Lock()
	defer s.mu.Unlock()
	return NormalizeContainerRuntime(s.runtime)
}

// SetKubernetesNamespace selects the namespace the Kubernetes tab lists. An
// empty value lets kubectl use the namespace from the Host's kubeconfig.
func (s *Service) SetKubernetesNamespace(namespace string) error {
	if namespace != "" {
		safe, err := sanitizeKubernetesNamespace(namespace)
		if err != nil {
			return err
		}
		namespace = safe
	}
	s.mu.Lock()
	if s.closed || s.namespace == namespace {
		s.mu.Unlock()
		return nil
	}
	s.namespace = namespace
	delete(s.tabs, TabKubernetes)
	restart := s.active == TabKubernetes && string(s.host.ID) != ""
	if restart {
		s.restartLocked()
	}
	s.mu.Unlock()
	if restart {
		s.notify()
	}
	return nil
}

// KubernetesNamespace returns the selected namespace; empty means the Host's
// kubeconfig decides it.
func (s *Service) KubernetesNamespace() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.namespace
}

// Stop ends sampling but keeps the cached samples for the next activation.
func (s *Service) Stop() {
	s.mu.Lock()
	if s.runCancel != nil {
		s.runCancel()
		s.runCancel = nil
	}
	s.mu.Unlock()
}

// Refresh restarts the active tab immediately.
func (s *Service) Refresh() {
	s.mu.Lock()
	if s.closed || string(s.host.ID) == "" {
		s.mu.Unlock()
		return
	}
	s.restartLocked()
	s.mu.Unlock()
	s.notify()
}

// restartLocked cancels the current sampler and starts one for the stored
// demand. The caller holds s.mu.
func (s *Service) restartLocked() {
	if s.runCancel != nil {
		s.runCancel()
		s.runCancel = nil
	}
	tab := s.active
	state, ok := s.tabs[tab]
	if !ok {
		state = TabState{Tab: tab, Status: StatusConnecting, Reason: ReasonNone, At: s.now()}
	} else if state.Status != StatusLive {
		// Keep a live sample visible while the retry runs; a degraded or
		// failed tab shows that it is checking again.
		state.Status = StatusConnecting
		state.Reason = ReasonNone
		state.Detail = ""
		state.At = s.now()
	}
	s.tabs[tab] = state
	ctx, cancel := context.WithCancel(s.ctx)
	s.runCancel = cancel
	s.gen++
	gen := s.gen
	host := s.host
	interval := s.interval
	s.runs.Add(1)
	go s.run(ctx, host, tab, interval, gen)
}

// Close stops sampling, cancels actions, and releases listeners. It is safe
// to call more than once.
func (s *Service) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	if s.runCancel != nil {
		s.runCancel()
		s.runCancel = nil
	}
	s.listeners = make(map[int]func())
	s.mu.Unlock()
	s.cancel()
}

// Snapshot returns an immutable copy of the current state.
func (s *Service) Snapshot() Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	snapshot := Snapshot{
		HostID:              string(s.host.ID),
		Active:              s.active,
		CapabilitiesHost:    s.capsHost,
		Capabilities:        s.caps,
		ContainerRuntime:    NormalizeContainerRuntime(s.runtime),
		KubernetesNamespace: s.namespace,
		Tabs:                make(map[Tab]TabState, len(s.tabs)),
	}
	for tab, state := range s.tabs {
		state.Processes = append([]Process(nil), state.Processes...)
		state.Ports = append([]Port(nil), state.Ports...)
		state.Services = append([]Unit(nil), state.Services...)
		state.Sessions = append([]TmuxSession(nil), state.Sessions...)
		state.Containers = append([]Container(nil), state.Containers...)
		state.Images = append([]Image(nil), state.Images...)
		state.Kubernetes.Namespaces = append([]string(nil), state.Kubernetes.Namespaces...)
		state.Kubernetes.Pods = append([]Pod(nil), state.Kubernetes.Pods...)
		for index := range state.Kubernetes.Pods {
			state.Kubernetes.Pods[index].Containers =
				append([]string(nil), state.Kubernetes.Pods[index].Containers...)
			state.Kubernetes.Pods[index].RunningContainers =
				append([]string(nil), state.Kubernetes.Pods[index].RunningContainers...)
		}
		state.GPU.Devices = append([]GPUDevice(nil), state.GPU.Devices...)
		state.Overview.LoadAverage = slices.Clone(state.Overview.LoadAverage)
		state.Overview.CPUPerCore = slices.Clone(state.Overview.CPUPerCore)
		state.Overview.Disks = slices.Clone(state.Overview.Disks)
		state.Overview.DiskIO = slices.Clone(state.Overview.DiskIO)
		state.Overview.Interfaces = slices.Clone(state.Overview.Interfaces)
		state.Overview.GPUs = slices.Clone(state.Overview.GPUs)
		state.Overview.TopProcesses = slices.Clone(state.Overview.TopProcesses)
		state.Overview.History = slices.Clone(state.Overview.History)
		for i := range state.Overview.History {
			state.Overview.History[i].GPUUsage = maps.Clone(state.Overview.History[i].GPUUsage)
		}
		snapshot.Tabs[tab] = state
	}
	return snapshot
}

func (s *Service) run(ctx context.Context, host domainvault.Host, tab Tab, interval time.Duration, gen uint64) {
	defer s.runs.Done()

	var (
		connection Connection
		previous   overviewCounters
		details    domainmonitor.OverviewSampler
		failures   int
	)
	defer func() { closeConnection(&connection) }()

	for {
		if ctx.Err() != nil {
			return
		}
		stop, err := s.sampleOnce(ctx, host, tab, gen, &connection, &previous, &details)
		if ctx.Err() != nil {
			return
		}
		if stop {
			return
		}
		delay := interval
		if err != nil {
			failures++
			if failures >= 2 && delay < interval*2 {
				delay = interval * 2
			}
			if delay > 6*interval {
				delay = 6 * interval
			}
		} else {
			failures = 0
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

// sampleOnce ensures trust and capabilities, then publishes one tab sample.
// stop reports a terminal state that retrying cannot change.
func (s *Service) sampleOnce(ctx context.Context, host domainvault.Host, tab Tab, gen uint64,
	connection *Connection, previous *overviewCounters, details *domainmonitor.OverviewSampler) (bool, error) {
	if *connection == nil {
		s.update(string(host.ID), tab, gen, func(state *TabState) {
			state.Status = StatusConnecting
			state.Reason = ReasonNone
			state.Detail = ""
			state.At = s.now()
		})
		opened, err := s.connector.Open(ctx, host)
		if err != nil {
			return s.fail(string(host.ID), tab, gen, err)
		}
		*connection = opened
	}
	caps, err := s.ensureCapabilities(ctx, host, *connection, gen, tab)
	if err != nil {
		closeConnection(connection)
		return s.fail(string(host.ID), tab, gen, err)
	}
	if ok, reason := caps.Available(tab); !ok {
		status := StatusUnavailable
		if reason == ReasonOS {
			status = StatusUnsupported
		}
		s.update(string(host.ID), tab, gen, func(state *TabState) {
			state.Status = status
			state.Reason = reason
			state.Detail = ""
			state.At = s.now()
		})
		return true, nil
	}

	runtime, namespace := s.sampleScope()
	command, err := commandFor(tab, runtime, namespace)
	if err != nil {
		return s.fail(string(host.ID), tab, gen, err)
	}
	started := s.now()
	result, err := (*connection).Exec(ctx, command)
	latency := s.now().Sub(started)
	if err != nil {
		closeConnection(connection)
		return s.fail(string(host.ID), tab, gen, err)
	}
	if result.HasExitCode && result.ExitCode != 0 && result.Stdout == "" {
		closeConnection(connection)
		return s.fail(string(host.ID), tab, gen, commandFailure(result, ""))
	}

	switch tab {
	case TabOverview:
		sample, parseErr := parseOverview(result.Stdout)
		if parseErr != nil {
			return s.fail(string(host.ID), tab, gen, parseErr)
		}
		overview := sample.overview
		overview.CPUPercent = sample.cpuPercent(*previous)
		overview.CPUPerCore = sample.perCorePercent(*previous)
		*previous = sample.counters()
		var diskOutput string
		if sample.mode == "linux" {
			diskCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			disk, diskErr := (*connection).Exec(diskCtx, domainmonitor.LinuxDiskCommand)
			cancel()
			if diskErr == nil {
				diskOutput = disk.Stdout
			}
		}
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		at := started.Add(latency)
		overview.OverviewDetails = details.Sample(result.Stdout, diskOutput, at)
		overview.SSHResponseTime = result.SSHResponseTime
		if len(overview.Disks) > 0 {
			used, total, _ := domainmonitor.AggregateDisks(overview.Disks)
			if total > 0 {
				overview.DiskUsedGB, overview.DiskTotalGB = used, total
			}
		}
		const trendSamples = 24
		point := OverviewPoint{Point: domainmonitor.Point{
			At: at, CPU: overview.CPUPercent,
			Memory: domainmonitor.PercentOf(overview.MemUsedMB, overview.MemTotalMB),
			Disk:   domainmonitor.PercentOf(overview.DiskUsedGB, overview.DiskTotalGB),
			Rx:     overview.Rx, Tx: overview.Tx,
		}}
		if len(overview.GPUs) > 0 {
			point.GPUUsage = make(map[string]float64, len(overview.GPUs))
			for _, gpu := range overview.GPUs {
				point.GPUUsage[gpu.ID] = gpu.Utilization
			}
		}
		s.update(string(host.ID), tab, gen, func(state *TabState) {
			history := state.Overview.History
			if len(history) == trendSamples {
				copy(history, history[1:])
				history = history[:trendSamples-1]
			}
			overview.History = append(history, point)
			state.Status = StatusLive
			state.Reason = ReasonNone
			state.Detail = ""
			state.At = s.now()
			state.Latency = latency
			state.Overview = overview
		})
	case TabProcesses:
		processes, parseErr := parseProcesses(result.Stdout)
		if parseErr != nil {
			return s.fail(string(host.ID), tab, gen, parseErr)
		}
		s.update(string(host.ID), tab, gen, func(state *TabState) {
			state.Status = StatusLive
			state.Reason = ReasonNone
			state.Detail = ""
			state.At = s.now()
			state.Latency = latency
			state.Processes = processes
		})
	case TabPorts:
		ports, parseErr := parsePorts(result.Stdout)
		if parseErr != nil {
			return s.fail(string(host.ID), tab, gen, parseErr)
		}
		s.update(string(host.ID), tab, gen, func(state *TabState) {
			state.Status = StatusLive
			state.Reason = ReasonNone
			state.Detail = ""
			state.At = s.now()
			state.Latency = latency
			state.Ports = ports
		})
	case TabServices:
		services, parseErr := parseServices(result.Stdout)
		if parseErr != nil {
			return s.fail(string(host.ID), tab, gen, parseErr)
		}
		s.update(string(host.ID), tab, gen, func(state *TabState) {
			state.Status = StatusLive
			state.Reason = ReasonNone
			state.Detail = ""
			state.At = s.now()
			state.Latency = latency
			state.Services = services
		})
	case TabTmux:
		sessions, parseErr := parseTmuxSessions(result.Stdout)
		if parseErr != nil {
			return s.fail(string(host.ID), tab, gen, parseErr)
		}
		s.update(string(host.ID), tab, gen, func(state *TabState) {
			state.Status = StatusLive
			state.Reason = ReasonNone
			state.Detail = ""
			state.At = s.now()
			state.Latency = latency
			state.Sessions = sessions
		})
	case TabDocker:
		containers, images, parseErr := parseContainerList(result.Stdout, runtime)
		if parseErr != nil {
			return s.fail(string(host.ID), tab, gen, parseErr)
		}
		s.update(string(host.ID), tab, gen, func(state *TabState) {
			state.Status = StatusLive
			state.Reason = ReasonNone
			state.Detail = ""
			state.At = s.now()
			state.Latency = latency
			state.Containers = containers
			state.Images = images
		})
	case TabKubernetes:
		inventory, parseErr := parseKubernetesList(result.Stdout, s.now())
		if parseErr != nil {
			// The namespace list can succeed while the selected namespace's
			// pods list is refused. Keep the namespaces that were listed so the
			// degraded state can still offer another namespace instead of
			// retrying the same forbidden request forever.
			if len(inventory.Namespaces) > 0 {
				s.update(string(host.ID), tab, gen, func(state *TabState) {
					state.Kubernetes.Namespaces = inventory.Namespaces
				})
			}
			return s.fail(string(host.ID), tab, gen, parseErr)
		}
		s.update(string(host.ID), tab, gen, func(state *TabState) {
			state.Status = StatusLive
			state.Reason = ReasonNone
			state.Detail = ""
			state.At = s.now()
			state.Latency = latency
			state.Kubernetes = inventory
		})
	case TabGPU:
		info, parseErr := parseGPU(result.Stdout)
		if parseErr != nil {
			return s.fail(string(host.ID), tab, gen, parseErr)
		}
		s.update(string(host.ID), tab, gen, func(state *TabState) {
			state.Status = StatusLive
			state.Reason = ReasonNone
			state.Detail = ""
			state.At = s.now()
			state.Latency = latency
			state.GPU = info
		})
	}
	return false, nil
}

// sampleScope returns the container engine and Kubernetes namespace the next
// sample must use. Both are set on the UI thread, so the sampler takes one
// consistent pair.
func (s *Service) sampleScope() (ContainerRuntime, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	runtime := NormalizeContainerRuntime(s.runtime)
	// The probe decides which engines exist. Until the surface has pushed the
	// effective choice, a Host whose first engine is podman or nerdctl must not
	// run a Docker command and flash a false daemon error. A stored choice wins
	// when the probe found it; otherwise the first detected engine is used.
	if s.capsHost == string(s.host.ID) && !s.caps.Offers(runtime) &&
		len(s.caps.ContainerRuntimes()) > 0 {
		runtime = s.caps.FirstContainerRuntime()
		s.runtime = runtime
	}
	return runtime, s.namespace
}

// fail records a typed failure and reports whether the run must stop.
func (s *Service) fail(hostID string, tab Tab, gen uint64, err error) (bool, error) {
	reason := failureReason(err)
	status := StatusError
	stop := false
	switch reason {
	case ReasonCancelled:
		return true, err
	case ReasonHostKey, ReasonAuth:
		status = StatusLogin
		stop = true
	case ReasonOS, ReasonMissingProcesses, ReasonMissingPorts, ReasonMissingSystemctl,
		ReasonMissingTmux, ReasonMissingDocker, ReasonDockerDaemon, ReasonPermission,
		ReasonMissingContainerRuntime, ReasonContainerDaemon, ReasonMissingKubectl,
		ReasonKubernetesForbidden:
		status = StatusUnavailable
		if reason == ReasonOS {
			status = StatusUnsupported
		}
		stop = true
	case ReasonTimeout, ReasonNetwork, ReasonClusterUnreachable:
		// A cluster that did not answer may come back; keep sampling so the
		// tab recovers without the user reopening it.
		status = StatusError
	default:
		status = StatusError
	}
	s.update(hostID, tab, gen, func(state *TabState) {
		state.Status = status
		state.Reason = reason
		state.Detail = err.Error()
		state.At = s.now()
	})
	return stop, err
}

func (s *Service) ensureCapabilities(ctx context.Context, host domainvault.Host,
	connection Connection, gen uint64, tab Tab) (Capabilities, error) {
	id := string(host.ID)
	s.mu.Lock()
	if s.capsHost == id {
		caps := s.caps
		s.mu.Unlock()
		return caps, nil
	}
	s.mu.Unlock()

	probeCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	result, err := connection.Exec(probeCtx, probeCommand())
	cancel()
	if err != nil {
		return Capabilities{}, err
	}
	caps := parseCapabilities(result.Stdout)
	s.mu.Lock()
	s.caps = caps
	s.capsHost = id
	s.mu.Unlock()
	return caps, nil
}

func (s *Service) update(hostID string, tab Tab, gen uint64, change func(*TabState)) {
	s.mu.Lock()
	if s.gen != gen || string(s.host.ID) != hostID {
		s.mu.Unlock()
		return
	}
	state, ok := s.tabs[tab]
	if !ok {
		state = TabState{Tab: tab}
	}
	change(&state)
	s.tabs[tab] = state
	s.mu.Unlock()
	s.notify()
}

func (s *Service) notify() {
	s.mu.Lock()
	listeners := make([]func(), 0, len(s.listeners))
	for _, listener := range s.listeners {
		listeners = append(listeners, listener)
	}
	s.mu.Unlock()
	for _, listener := range listeners {
		listener()
	}
}

func failureReason(err error) Reason {
	var typed *Error
	if errors.As(err, &typed) {
		return typed.Reason
	}
	if errors.Is(err, context.Canceled) {
		return ReasonCancelled
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return ReasonTimeout
	}
	return ReasonInternal
}

func commandFailure(result ExecResult, fallback string) error {
	detail := result.Stderr
	if detail == "" {
		detail = fallback
	}
	if detail == "" {
		detail = fmt.Sprintf("command exited with code %d", result.ExitCode)
	}
	reason := ReasonInternal
	lower := strings.ToLower(detail)
	switch {
	case strings.Contains(lower, "permission denied"),
		strings.Contains(lower, "operation not permitted"),
		strings.Contains(lower, "not authorized"):
		reason = ReasonPermission
	case strings.Contains(lower, "cannot connect to the docker daemon"),
		strings.Contains(lower, "is the docker daemon running"),
		strings.Contains(lower, "error during connect"):
		reason = ReasonDockerDaemon
	case isContainerDaemon(detail):
		reason = ReasonContainerDaemon
	case strings.Contains(lower, "command not found"),
		strings.Contains(lower, "no such file or directory"):
		switch {
		case strings.Contains(lower, "docker"):
			reason = ReasonMissingDocker
		case strings.Contains(lower, "podman"), strings.Contains(lower, "nerdctl"):
			reason = ReasonMissingContainerRuntime
		case strings.Contains(lower, "kubectl"):
			reason = ReasonMissingKubectl
		case strings.Contains(lower, "tmux"):
			reason = ReasonMissingTmux
		}
	}
	return &Error{Reason: reason, Cause: errors.New(detail)}
}

func closeConnection(connection *Connection) {
	if connection != nil && *connection != nil {
		_ = (*connection).Close()
		*connection = nil
	}
}

// ErrNoConnector is returned when a Service has no Connector.
var ErrNoConnector = errors.New("sysmanager: no connector")

// ErrNoHost is returned when Start has no Host.
var ErrNoHost = errors.New("sysmanager: no Host")

// ErrClosed is returned after Close.
var ErrClosed = errors.New("sysmanager: service is closed")

// ErrPanelTab is returned when the built-in sampler is asked for the
// host-owned Extensions tab. That tab has no remote command and no
// capability probe; its data comes from plugin sections.
var ErrPanelTab = errors.New("sysmanager: the Extensions tab is not a remote sampler")

// Valid reports whether value is a usable measurement.
func Valid(value float64) bool { return !math.IsNaN(value) && !math.IsInf(value, 0) }
