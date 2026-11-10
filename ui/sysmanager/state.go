// Package sysmanager renders and drives the System manager surface. State
// owns Host selection, tab demand, search, ordering, refresh intervals, and
// the confirmation that gates every destructive action; the view localizes
// every message through the catalogs.
package sysmanager

import (
	"context"
	"errors"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	appsysmanager "github.com/mslxl/natcatty/application/sysmanager"
	domainplugin "github.com/mslxl/natcatty/domain/plugin"
	domainpreferences "github.com/mslxl/natcatty/domain/preferences"
	domainvault "github.com/mslxl/natcatty/domain/vault"
)

// Service is the system-manager use-case seam. application/sysmanager.Service
// implements it; tests provide a fake.
type Service interface {
	Start(host domainvault.Host, tab appsysmanager.Tab, interval time.Duration) error
	Stop()
	Refresh()
	Snapshot() appsysmanager.Snapshot
	Subscribe(func()) func()
	Signal(ctx context.Context, host domainvault.Host, pid int, signal string) (appsysmanager.ActionResult, error)
	ServiceAction(ctx context.Context, host domainvault.Host, unit string,
		action appsysmanager.ServiceAction, scope appsysmanager.Scope) (appsysmanager.ActionResult, error)
	// RunPending executes an already-confirmed action through the shared
	// implementation, so the desktop and the phone open the same lease and run
	// the same command.
	RunPending(ctx context.Context, pending appsysmanager.PendingAction) (appsysmanager.ActionResult, error)
}

// ExtendedService is the ticket-46 action seam. It is separate from Service so
// the core surface's fakes and self-test stay valid; application/sysmanager's
// Service implements both.
type ExtendedService interface {
	TmuxCreate(ctx context.Context, host domainvault.Host, name string) (appsysmanager.ActionResult, error)
	TmuxKill(ctx context.Context, host domainvault.Host, name string) (appsysmanager.ActionResult, error)
	ContainerAction(ctx context.Context, host domainvault.Host,
		runtime appsysmanager.ContainerRuntime, id string,
		action appsysmanager.DockerAction) (appsysmanager.ActionResult, error)
	ContainerInspect(ctx context.Context, host domainvault.Host,
		runtime appsysmanager.ContainerRuntime, id string) (appsysmanager.DockerDocument, error)
	ContainerLogs(ctx context.Context, host domainvault.Host,
		runtime appsysmanager.ContainerRuntime, id string, tail int) (appsysmanager.DockerDocument, error)
	// SetContainerRuntime selects the engine the Docker tab samples.
	SetContainerRuntime(runtime appsysmanager.ContainerRuntime)
	// SetKubernetesNamespace selects the namespace the Kubernetes tab lists.
	SetKubernetesNamespace(namespace string) error
}

// TerminalOpener opens a Session Tab against host and delivers command to it.
// The app wires it to the shell; opening runs on the UI thread, so it must not
// block on the network.
type TerminalOpener func(host domainvault.Host, command string) error

// Hosts is the Vault Host list the surface draws from.
type Hosts interface {
	List(context.Context) ([]domainvault.Host, error)
}

// Preferences is the existing settings store. Refresh intervals live in its
// own group so each tab's cadence survives a restart.
type Preferences interface {
	Settings() domainpreferences.Settings
	Update(func(*domainpreferences.Settings)) error
}

// Problem identifies a surface-level failure the view localizes.
type Problem string

const (
	ProblemNone       Problem = ""
	ProblemLoadHosts  Problem = "load_hosts"
	ProblemSave       Problem = "save"
	ProblemStart      Problem = "start"
	ProblemNoHost     Problem = "no_host"
	ProblemActionData Problem = "action_data"
	ProblemInternal   Problem = "internal"
	ProblemAttach     Problem = "attach"
	ProblemDocument   Problem = "document"
)

// Origin identifies where a confirmed signal came from, so the confirmation
// can name the process or the listening socket. The value and its constants
// live in the shared application package, so the phone's confirmation names
// the same target.
type Origin = appsysmanager.Origin

const (
	OriginProcess = appsysmanager.OriginProcess
	OriginPort    = appsysmanager.OriginPort
)

// PendingAction is one destructive command awaiting confirmation. Requesting
// it does not run anything; only ConfirmPending opens a lease. The type lives
// in the shared application package.
type PendingAction = appsysmanager.PendingAction

// State is the System manager surface's window-scoped state. It is mutated on
// the UI thread; sampler snapshots and action outcomes cross threads under mu.
type State struct {
	service    Service
	extended   ExtendedService
	extensions Extensions
	terminal   TerminalOpener
	hosts      Hosts
	prefs      Preferences
	redraw     func()
	now        func() time.Time

	// surface is which host surface this state drives. The manager follows
	// its selected Host; the side panel keeps the Host captured at open.
	surface domainplugin.PanelSurface

	hostItems []domainvault.Host
	hostByID  map[string]domainvault.Host
	hostID    string
	tab       appsysmanager.Tab
	// sideHost is the Host the side panel last asked for, so a Session's
	// frames do not look it up again.
	sideHost string
	// revealTab keeps the chosen tab visible when the strip overflows.
	revealTab bool
	// stripWidth is the window content width of the last frame. A narrower
	// window scrolls the strip again so the active tab stays whole after a
	// resize, not only after the user picks another tab.
	stripWidth float32
	// compact marks the side panel's System tool, whose tables keep only the
	// columns its narrow width holds.
	compact  bool
	settings domainpreferences.SysManager
	search   string
	problem  Problem
	loadErr  error
	active   bool

	pending          *PendingAction
	actionCancel     context.CancelFunc
	actionBusy       bool
	actionResult     appsysmanager.ActionResult
	actionErr        error
	actionDone       bool
	panelActionLabel string

	snapshot appsysmanager.Snapshot
	table    ui.ListState
	sort     ui.SortOrder
	selected int
	// rows cache the current tab's filtered and sorted view for one frame.
	// rowKey runs once per row, so it must not rebuild the whole list.
	processRows   []appsysmanager.Process
	portRows      []appsysmanager.Port
	serviceRows   []appsysmanager.Unit
	sessionRows   []appsysmanager.TmuxSession
	containerRows []appsysmanager.Container
	imageRows     []appsysmanager.Image
	podRows       []appsysmanager.Pod

	// containerRuntime is the engine the user chose; empty means the first
	// engine detected on the Host. kubernetesNamespace is empty until the
	// user picks one, which lets the Host's kubeconfig choose.
	containerRuntime    appsysmanager.ContainerRuntime
	kubernetesNamespace string

	tmuxName     string
	dockerView   int
	document     appsysmanager.DockerDocument
	documentOn   bool
	documentBusy bool
	documentErr  error
	documentGen  uint64
	docCancel    context.CancelFunc

	mu               sync.Mutex
	outcomes         []actionOutcome
	docOutcomes      []documentOutcome
	unsubscribe      func()
	panelUnsubscribe func()
	closed           bool
}

type actionOutcome struct {
	result appsysmanager.ActionResult
	err    error
	label  string
}

type documentOutcome struct {
	gen      uint64
	document appsysmanager.DockerDocument
	err      error
}

// Option customizes a State.
func WithRedrawRequest(fn func()) Option {
	return func(s *State) { s.redraw = fn }
}

// WithClock replaces the source of time.
func WithClock(now func() time.Time) Option {
	return func(s *State) {
		if now != nil {
			s.now = now
		}
	}
}

// WithTerminalOpener wires tmux attach to the shell's Session opener.
func WithTerminalOpener(open TerminalOpener) Option {
	return func(s *State) { s.terminal = open }
}

// Option customizes a State.
type Option func(*State)

// NewState returns a System manager surface over its ports.
func NewState(service Service, hosts Hosts, prefs Preferences, opts ...Option) *State {
	s := &State{
		service:  service,
		hosts:    hosts,
		prefs:    prefs,
		now:      time.Now,
		tab:      appsysmanager.TabOverview,
		surface:  domainplugin.PanelSurfaceManager,
		settings: domainpreferences.DefaultSysManager(),
		hostByID: make(map[string]domainvault.Host),
		selected: -1,
		sort:     ui.SortOrder{Column: "cpu", Descending: true},
		snapshot: appsysmanager.Snapshot{Tabs: make(map[appsysmanager.Tab]appsysmanager.TabState)},
	}
	for _, opt := range opts {
		opt(s)
	}
	s.table.Sort = &s.sort
	s.table.Selected = &s.selected
	s.table.Key = s.rowKey
	s.table.Label = s.rowLabel
	if service != nil {
		s.unsubscribe = service.Subscribe(func() { s.requestRedraw() })
		if extended, ok := service.(ExtendedService); ok {
			s.extended = extended
		}
	}
	if s.extensions != nil {
		s.panelUnsubscribe = s.extensions.Subscribe(func() { s.requestRedraw() })
	}
	return s
}

// Close releases the runtime subscription and stops sampling and any running
// action. The app closes the service separately.
func (s *State) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	unsubscribe := s.unsubscribe
	s.unsubscribe = nil
	panelUnsubscribe := s.panelUnsubscribe
	s.panelUnsubscribe = nil
	s.mu.Unlock()
	if unsubscribe != nil {
		unsubscribe()
	}
	if panelUnsubscribe != nil {
		panelUnsubscribe()
	}
	if s.extensions != nil {
		s.extensions.DeactivatePanel(s.surface)
	}
	s.CancelPending()
	s.CloseDocument()
	if s.service != nil {
		s.service.Stop()
	}
	s.active = false
}

// Activate reloads the settings and Vault Hosts, then starts the active tab.
// The shell calls it when the surface becomes visible.
func (s *State) Activate() {
	s.active = true
	s.revealTab = true
	s.clearFinishedAction()
	s.reload()
	s.startActive()
	s.requestRedraw()
}

// Deactivate stops sampling and any pending action. The shell calls it when
// another surface shows.
func (s *State) Deactivate() {
	s.active = false
	s.CancelPending()
	s.CloseDocument()
	if s.service != nil {
		s.service.Stop()
	}
	if s.extensions != nil {
		s.extensions.DeactivatePanel(s.surface)
	}
	s.requestRedraw()
}

func (s *State) reload() {
	if s.prefs != nil {
		s.settings = domainpreferences.NormalizeSysManager(s.prefs.Settings().SysManager)
	} else {
		s.settings = domainpreferences.DefaultSysManager()
	}
	if s.hosts == nil {
		return
	}
	items, err := s.hosts.List(context.Background())
	s.hostItems = items
	s.hostByID = make(map[string]domainvault.Host, len(items))
	for _, host := range items {
		s.hostByID[string(host.ID)] = host
	}
	s.loadErr = err
	if err != nil {
		s.problem = ProblemLoadHosts
	} else if s.problem == ProblemLoadHosts {
		s.problem = ProblemNone
	}
	if _, ok := s.hostByID[s.hostID]; !ok {
		s.hostID = ""
		// The side tool stays on the Host captured when it opened. A Host the
		// Vault no longer has shows nothing instead of silently retargeting to
		// the first Host in the list.
		if s.surface != domainplugin.PanelSurfaceSide && len(items) > 0 {
			s.hostID = string(items[0].ID)
		}
	}
}

func (s *State) startActive() {
	if !s.active {
		if s.extensions != nil {
			s.extensions.DeactivatePanel(s.surface)
		}
		return
	}
	if s.tab == appsysmanager.TabExtensions {
		// The host-owned tab never runs a remote command and never shares the
		// built-in sampler. Leaving it stops the built-in tab within a tick.
		if s.service != nil {
			s.service.Stop()
		}
		s.syncExtensions()
		return
	}
	if s.extensions != nil {
		s.extensions.DeactivatePanel(s.surface)
	}
	if s.service == nil {
		return
	}
	host, ok := s.CurrentHost()
	if !ok {
		s.service.Stop()
		return
	}
	interval := time.Duration(s.settings.Interval(preferenceTab(s.tab))) * time.Second
	if err := s.service.Start(host, s.tab, interval); err != nil {
		s.problem = ProblemStart
	}
}

// Flush copies the service's runtime snapshot and applies completed action
// outcomes. The view calls it every frame.
func (s *State) Flush() {
	if s.service != nil {
		s.snapshot = s.service.Snapshot()
	}
	s.reconcileScope()
	s.mu.Lock()
	outcomes := s.outcomes
	s.outcomes = nil
	docOutcomes := s.docOutcomes
	s.docOutcomes = nil
	s.mu.Unlock()
	for _, outcome := range docOutcomes {
		if outcome.gen != s.documentGen || !s.documentOn {
			// A document closed or replaced while its reply was in flight
			// must not reappear under the next container.
			continue
		}
		s.documentBusy = false
		s.documentErr = outcome.err
		if outcome.err == nil {
			s.document = outcome.document
		}
	}
	for _, outcome := range outcomes {
		s.actionBusy = false
		s.actionCancel = nil
		s.actionDone = true
		s.actionResult = outcome.result
		s.actionErr = outcome.err
		if outcome.label != "" {
			s.panelActionLabel = outcome.label
		}
		if outcome.err == nil && s.service != nil {
			// A successful signal or unit action changes the data the tab
			// shows, so ask for a fresh sample instead of waiting a cadence.
			if s.tab != appsysmanager.TabExtensions {
				s.service.Refresh()
			}
		}
	}
	s.Prepare()
}

// reconcileScope aligns the service's sampling scope with the active Host's
// probe. The probe is authoritative about which engines and tools exist, so a
// runtime the Host lacks is replaced by the first one it has, and the
// Kubernetes tab disappears when kubectl is absent.
func (s *State) reconcileScope() {
	if s.snapshot.CapabilitiesHost != s.hostID {
		return
	}
	runtimes := s.snapshot.Capabilities.ContainerRuntimes()
	effective := s.containerRuntime
	if !containsContainerRuntime(runtimes, effective) {
		effective = ""
		if len(runtimes) > 0 {
			effective = runtimes[0]
		}
	}
	if effective == "" {
		effective = appsysmanager.RuntimeDocker
	}
	if s.extended != nil && effective != s.snapshot.ContainerRuntime {
		s.extended.SetContainerRuntime(effective)
	}
	s.snapshot.ContainerRuntime = effective
	if s.tab == appsysmanager.TabKubernetes && !s.snapshot.Capabilities.HasKubectl {
		s.tab = appsysmanager.TabOverview
		s.selected = -1
		s.search = ""
		s.closeDocument()
		s.startActive()
	}
}

func containsContainerRuntime(runtimes []appsysmanager.ContainerRuntime,
	runtime appsysmanager.ContainerRuntime) bool {
	for _, candidate := range runtimes {
		if candidate == runtime {
			return true
		}
	}
	return false
}

// Prepare rebuilds the current tab's displayed rows. Call it once per frame
// before rendering, after Flush and after a search or sort change.
func (s *State) Prepare() {
	query := strings.ToLower(strings.TrimSpace(s.search))
	s.processRows = s.prepareProcesses(query)
	s.portRows = s.preparePorts(query)
	s.serviceRows = s.prepareServices(query)
	s.sessionRows = s.prepareSessions(query)
	s.containerRows = s.prepareContainers(query)
	s.imageRows = s.prepareImages(query)
	s.podRows = s.preparePods(query)
	switch s.tab {
	case appsysmanager.TabProcesses:
		if s.selected >= len(s.processRows) {
			s.selected = -1
		}
	case appsysmanager.TabPorts:
		if s.selected >= len(s.portRows) {
			s.selected = -1
		}
	case appsysmanager.TabServices:
		if s.selected >= len(s.serviceRows) {
			s.selected = -1
		}
	case appsysmanager.TabTmux:
		if s.selected >= len(s.sessionRows) {
			s.selected = -1
		}
	case appsysmanager.TabDocker:
		limit := len(s.containerRows)
		if s.dockerView == 1 {
			limit = len(s.imageRows)
		}
		if s.selected >= limit {
			s.selected = -1
		}
	case appsysmanager.TabKubernetes:
		if s.selected >= len(s.podRows) {
			s.selected = -1
		}
	}
}

// Snapshot returns the latest runtime snapshot.
func (s *State) Snapshot() appsysmanager.Snapshot { return s.snapshot }

// TabState returns one tab's latest state, or an idle state.
func (s *State) TabState(tab appsysmanager.Tab) appsysmanager.TabState {
	if state, ok := s.snapshot.Tabs[tab]; ok {
		return state
	}
	return appsysmanager.TabState{Tab: tab, Status: appsysmanager.StatusIdle}
}

// Hosts returns the Vault Hosts the surface knows.
func (s *State) Hosts() []domainvault.Host { return s.hostItems }

// CurrentHost returns the selected Host.
func (s *State) CurrentHost() (domainvault.Host, bool) {
	host, ok := s.hostByID[s.hostID]
	return host, ok
}

// HostID returns the selected Host's ID.
func (s *State) HostID() string { return s.hostID }

// HostLabel returns a Host's display label, falling back to its hostname and
// then its id.
func (s *State) HostLabel(host domainvault.Host) string {
	if label := strings.TrimSpace(host.Label); label != "" {
		return label
	}
	if host.Hostname != "" {
		return host.Hostname
	}
	return string(host.ID)
}

// SetHost displays another Host and re-targets sampling. Samples from the
// previous Host are discarded by the service.
func (s *State) SetHost(id string) {
	if id == s.hostID {
		return
	}
	if _, ok := s.hostByID[id]; !ok {
		return
	}
	s.hostID = id
	s.selected = -1
	s.problem = ProblemNone
	// The engine choice and namespace belong to one Host. Clearing the engine
	// lets the new Host's probe choose the first one it actually has.
	s.containerRuntime = ""
	s.kubernetesNamespace = ""
	s.closeDocument()
	s.clearFinishedAction()
	s.startActive()
	s.requestRedraw()
}

// Tab returns the active tab.
func (s *State) Tab() appsysmanager.Tab { return s.tab }

// AllTabs returns every known tab in the original display order.
func (s *State) AllTabs() []appsysmanager.Tab {
	return append([]appsysmanager.Tab(nil), appsysmanager.ExtendedTabs...)
}

// Tabs returns the visible tabs in the persisted order. A tab the active Host
// cannot support is dropped; the Kubernetes tab stays while it is active so a
// just-started probe does not make the strip and the body disagree.
func (s *State) Tabs() []appsysmanager.Tab {
	visible := s.settings.VisibleTabs()
	tabs := make([]appsysmanager.Tab, 0, len(visible))
	for _, tab := range visible {
		candidate := appsysmanager.Tab(tab)
		if !s.TabAvailable(candidate) && candidate != s.tab {
			continue
		}
		tabs = append(tabs, candidate)
	}
	if len(tabs) == 0 {
		return []appsysmanager.Tab{appsysmanager.TabOverview}
	}
	return tabs
}

// TabVisible reports whether tab is shown in the strip. The overview is
// always visible; a tab the active Host cannot support is not.
func (s *State) TabVisible(tab appsysmanager.Tab) bool {
	if !s.TabAvailable(tab) && tab != s.tab {
		return false
	}
	return s.settings.Visible(domainpreferences.SysManagerTab(tab))
}

// TabAvailable reports whether tab can be offered for the active Host.
// Kubernetes is offered only once the probe has seen kubectl, which is how the
// original hides the tab for a Host without it. The other tabs stay in the
// strip and report their own unavailable state, as before.
func (s *State) TabAvailable(tab appsysmanager.Tab) bool {
	if tab != appsysmanager.TabKubernetes {
		return true
	}
	if s.snapshot.CapabilitiesHost != s.hostID {
		return false
	}
	return s.snapshot.Capabilities.HasKubectl
}

// TabIndex returns the active tab's position in the visible strip.
func (s *State) TabIndex() int {
	for index, candidate := range s.Tabs() {
		if candidate == s.tab {
			return index
		}
	}
	return 0
}

// SetTab displays another visible tab and starts its sampling.
func (s *State) SetTab(tab appsysmanager.Tab) {
	if !s.TabVisible(tab) || tab == s.tab {
		return
	}
	known := false
	for _, candidate := range appsysmanager.ExtendedTabs {
		if candidate == tab {
			known = true
		}
	}
	if !known {
		return
	}
	s.revealTab = true
	s.tab = tab
	s.selected = -1
	s.search = ""
	s.closeDocument()
	if s.problem == ProblemAttach || s.problem == ProblemDocument {
		s.problem = ProblemNone
	}
	s.clearFinishedAction()
	s.startActive()
	s.requestRedraw()
}

// SetTabVisible shows or hides a tab and persists the layout. Hiding the
// active tab moves to the nearest visible one; the overview cannot be hidden.
func (s *State) SetTabVisible(tab appsysmanager.Tab, visible bool) error {
	if s.TabVisible(tab) == visible {
		return nil
	}
	next := s.settings.WithTabHidden(domainpreferences.SysManagerTab(tab), !visible)
	if !s.saveLayout(next) {
		return errors.New("sysmanager: could not save the tab layout")
	}
	s.settings = next
	s.revealTab = true
	if s.ensureActiveVisible() {
		// Hiding the active tab moved to another tab, so start it and stop
		// whatever the hidden tab was sampling.
		s.startActive()
	}
	s.requestRedraw()
	return nil
}

// MoveTab moves the active tab one place earlier (delta < 0) or later in the
// persisted order. A move past either edge changes nothing.
func (s *State) MoveTab(delta int) bool {
	if delta == 0 {
		return false
	}
	step := 1
	if delta < 0 {
		step = -1
	}
	next := s.settings
	changed := false
	for range absInt(delta) {
		moved := next.MoveTab(domainpreferences.SysManagerTab(s.tab), step)
		if sameTabOrder(moved.Order(), next.Order()) {
			break
		}
		next = moved
		changed = true
	}
	if !changed {
		return false
	}
	if !s.saveLayout(next) {
		return false
	}
	s.settings = next
	s.revealTab = true
	s.requestRedraw()
	return true
}

func (s *State) saveLayout(next domainpreferences.SysManager) bool {
	if s.prefs == nil {
		return true
	}
	if err := s.prefs.Update(func(settings *domainpreferences.Settings) {
		settings.SysManager = next
	}); err != nil {
		s.problem = ProblemSave
		s.requestRedraw()
		return false
	}
	if s.problem == ProblemSave {
		s.problem = ProblemNone
	}
	return true
}

// ensureActiveVisible moves the active tab to the first visible tab when it
// was hidden and reports whether it moved.
func (s *State) ensureActiveVisible() bool {
	if s.TabVisible(s.tab) {
		return false
	}
	tabs := s.Tabs()
	s.tab = tabs[0]
	s.selected = -1
	s.search = ""
	s.closeDocument()
	return true
}

func absInt(value int) int {
	if value < 0 {
		return -value
	}
	return value
}

func sameTabOrder(left, right []domainpreferences.SysManagerTab) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}

// clearFinishedAction drops a completed notice when the user changes tab or
// Host, so a result cannot look like it belongs to another target. A running
// action keeps its notice until it finishes.
func (s *State) clearFinishedAction() {
	if s.actionBusy {
		return
	}
	s.actionDone = false
	s.actionResult = appsysmanager.ActionResult{}
	s.actionErr = nil
}

// Search returns the active tab's filter text.
func (s *State) Search() string { return s.search }

// SetSearch replaces the filter text.
func (s *State) SetSearch(value string) {
	if value == s.search {
		return
	}
	s.search = value
	s.Prepare()
	s.requestRedraw()
}

// Settings returns the active refresh configuration.
func (s *State) Settings() domainpreferences.SysManager { return s.settings }

// Interval returns the active tab's cadence in seconds.
func (s *State) Interval() int { return s.settings.Interval(preferenceTab(s.tab)) }

// SetInterval persists the active tab's cadence and restarts sampling with it.
func (s *State) SetInterval(seconds int) {
	valid := false
	for _, choice := range domainpreferences.SysManagerIntervalChoices {
		if choice == seconds {
			valid = true
		}
	}
	if !valid || seconds == s.settings.Interval(preferenceTab(s.tab)) {
		return
	}
	next := s.settings.WithInterval(preferenceTab(s.tab), seconds)
	if s.prefs != nil {
		if err := s.prefs.Update(func(settings *domainpreferences.Settings) {
			settings.SysManager = next
		}); err != nil {
			s.problem = ProblemSave
			s.requestRedraw()
			return
		}
	}
	s.settings = next
	if s.problem == ProblemSave {
		s.problem = ProblemNone
	}
	s.startActive()
	s.requestRedraw()
}

// Refresh asks for an immediate sample.
func (s *State) Refresh() {
	if _, ok := s.CurrentHost(); !ok {
		s.problem = ProblemNoHost
		s.requestRedraw()
		return
	}
	if s.tab == appsysmanager.TabExtensions {
		if s.extensions != nil {
			host, _ := s.CurrentHost()
			s.extensions.RefreshPanel(s.surface, string(host.ID))
		}
		s.requestRedraw()
		return
	}
	if s.service == nil {
		return
	}
	s.service.Refresh()
	s.requestRedraw()
}

// Problem returns the current surface failure, if any.
func (s *State) Problem() Problem { return s.problem }

// LoadingError returns the Host list failure, if any.
func (s *State) LoadingError() error { return s.loadErr }

// Pending returns the action awaiting confirmation.
func (s *State) Pending() (PendingAction, bool) {
	if s.pending == nil {
		return PendingAction{}, false
	}
	return *s.pending, true
}

// RequestSignal prepares a process signal. No command runs until
// ConfirmPending; CancelPending discards it.
func (s *State) RequestSignal(pid int, signal string) error {
	if s.actionBusy {
		return errors.New("sysmanager: an action is already running")
	}
	command, err := appsysmanager.SignalCommand(pid, signal)
	if err != nil {
		return err
	}
	host, err := s.actionHost()
	if err != nil {
		return err
	}
	s.pending = &PendingAction{
		Kind:    appsysmanager.ActionSignal,
		Origin:  OriginProcess,
		Host:    host,
		PID:     pid,
		Signal:  strings.ToUpper(signal),
		Command: command,
	}
	s.actionDone = false
	s.requestRedraw()
	return nil
}

// RequestPortTerminate prepares SIGTERM for the process that owns port. A
// port without an attributed PID cannot be acted on.
func (s *State) RequestPortTerminate(port appsysmanager.Port) error {
	if s.actionBusy {
		return errors.New("sysmanager: an action is already running")
	}
	if port.PID <= 0 {
		return errors.New("sysmanager: the port has no process owner")
	}
	command, err := appsysmanager.SignalCommand(port.PID, "TERM")
	if err != nil {
		return err
	}
	host, err := s.actionHost()
	if err != nil {
		return err
	}
	s.pending = &PendingAction{
		Kind:     appsysmanager.ActionSignal,
		Origin:   OriginPort,
		Host:     host,
		PID:      port.PID,
		Signal:   "TERM",
		Command:  command,
		Address:  port.Address,
		Port:     port.Port,
		Protocol: port.Protocol,
	}
	s.actionDone = false
	s.requestRedraw()
	return nil
}

// RequestServiceAction prepares a systemd unit action.
func (s *State) RequestServiceAction(unit string, action appsysmanager.ServiceAction,
	scope appsysmanager.Scope) error {
	if s.actionBusy {
		return errors.New("sysmanager: an action is already running")
	}
	command, err := appsysmanager.ServiceCommand(unit, action, scope)
	if err != nil {
		return err
	}
	host, err := s.actionHost()
	if err != nil {
		return err
	}
	s.pending = &PendingAction{
		Kind:    appsysmanager.ActionServiceAction,
		Host:    host,
		Unit:    unit,
		Action:  action,
		Scope:   scope,
		Command: command,
	}
	s.actionDone = false
	s.requestRedraw()
	return nil
}

// TmuxName returns the new-session name being edited.
func (s *State) TmuxName() string { return s.tmuxName }

// SetTmuxName replaces the new-session name.
func (s *State) SetTmuxName(value string) { s.tmuxName = value }

// CreateSession validates the typed name and creates a detached tmux
// session. Creating is not destructive, so it runs without a confirmation.
func (s *State) CreateSession() error {
	if s.actionBusy {
		return errors.New("sysmanager: an action is already running")
	}
	name := strings.TrimSpace(s.tmuxName)
	command, err := appsysmanager.TmuxCreateCommand(name)
	if err != nil {
		s.problem = ProblemActionData
		s.requestRedraw()
		return err
	}
	host, err := s.actionHost()
	if err != nil {
		return err
	}
	if s.extended == nil {
		s.problem = ProblemInternal
		s.requestRedraw()
		return errNoExtendedService
	}
	s.tmuxName = ""
	s.startAction(PendingAction{
		Kind:    appsysmanager.ActionTmuxCreate,
		Host:    host,
		Session: name,
		Command: command,
	})
	return nil
}

// RequestTmuxKill prepares killing a session. Nothing runs until
// ConfirmPending.
func (s *State) RequestTmuxKill(session string) error {
	if s.actionBusy {
		return errors.New("sysmanager: an action is already running")
	}
	command, err := appsysmanager.TmuxKillCommand(session)
	if err != nil {
		return err
	}
	host, err := s.actionHost()
	if err != nil {
		return err
	}
	s.pending = &PendingAction{
		Kind:    appsysmanager.ActionTmuxKill,
		Host:    host,
		Session: session,
		Command: command,
	}
	s.actionDone = false
	s.requestRedraw()
	return nil
}

// AttachSession opens a terminal Tab attached to session. The command is
// validated first; the opener runs on the UI thread and must not block.
func (s *State) AttachSession(session string) error {
	command, err := appsysmanager.TmuxAttachCommand(session)
	if err != nil {
		return err
	}
	host, err := s.actionHost()
	if err != nil {
		return err
	}
	if s.terminal == nil {
		s.problem = ProblemAttach
		s.requestRedraw()
		return errors.New("sysmanager: no terminal opener")
	}
	if err := s.terminal(host, command); err != nil {
		s.problem = ProblemAttach
		s.requestRedraw()
		return err
	}
	if s.problem == ProblemAttach {
		s.problem = ProblemNone
	}
	s.requestRedraw()
	return nil
}

// RequestDockerAction prepares a container start, stop, or force-remove on the
// selected engine.
func (s *State) RequestDockerAction(container appsysmanager.Container,
	action appsysmanager.DockerAction) error {
	if s.actionBusy {
		return errors.New("sysmanager: an action is already running")
	}
	runtime := s.ContainerRuntime()
	command, err := appsysmanager.ContainerActionCommand(runtime, container.ID, action)
	if err != nil {
		return err
	}
	kind, ok := appsysmanager.DockerActionKind(action)
	if !ok {
		return errors.New("sysmanager: unknown container action")
	}
	host, err := s.actionHost()
	if err != nil {
		return err
	}
	s.pending = &PendingAction{
		Kind:          kind,
		Host:          host,
		ContainerID:   container.ID,
		ContainerName: appsysmanager.ContainerDisplayName(container),
		DockerAction:  action,
		Runtime:       runtime,
		Command:       command,
	}
	s.actionDone = false
	s.requestRedraw()
	return nil
}

// DockerView returns 0 for containers and 1 for images.
func (s *State) DockerView() int { return s.dockerView }

// SetDockerView switches the Docker tab's list. The selection and any open
// document belong to the previous list, so both are cleared.
func (s *State) SetDockerView(view int) {
	if view != 0 && view != 1 {
		view = 0
	}
	if view == s.dockerView {
		return
	}
	s.dockerView = view
	s.selected = -1
	s.search = ""
	s.closeDocument()
	s.requestRedraw()
}

// InspectContainer loads a container's inspect output into the document
// panel. The read runs off the UI thread and is cancelled when the panel
// closes or the surface deactivates.
func (s *State) InspectContainer(container appsysmanager.Container) error {
	return s.loadDockerDocument(appsysmanager.DocumentInspect, container)
}

// ContainerLogs loads a bounded log tail into the document panel.
func (s *State) ContainerLogs(container appsysmanager.Container) error {
	return s.loadDockerDocument(appsysmanager.DocumentLogs, container)
}

func (s *State) loadDockerDocument(kind appsysmanager.DocumentKind,
	container appsysmanager.Container) error {
	if s.extended == nil {
		s.problem = ProblemInternal
		s.requestRedraw()
		return errNoExtendedService
	}
	runtime := s.ContainerRuntime()
	var err error
	switch kind {
	case appsysmanager.DocumentInspect:
		_, err = appsysmanager.ContainerInspectCommand(runtime, container.ID)
	default:
		_, err = appsysmanager.ContainerLogsCommand(runtime, container.ID,
			appsysmanager.DefaultDockerLogTail)
	}
	if err != nil {
		return err
	}
	host, err := s.actionHost()
	if err != nil {
		return err
	}
	s.closeDocument()
	s.documentGen++
	gen := s.documentGen
	s.document = appsysmanager.DockerDocument{Kind: kind, ContainerID: container.ID}
	s.documentOn = true
	s.documentBusy = true
	s.documentErr = nil
	ctx, cancel := context.WithCancel(context.Background())
	s.docCancel = cancel
	extended := s.extended
	id := container.ID
	go func() {
		var document appsysmanager.DockerDocument
		var loadErr error
		if kind == appsysmanager.DocumentInspect {
			document, loadErr = extended.ContainerInspect(ctx, host, runtime, id)
		} else {
			document, loadErr = extended.ContainerLogs(ctx, host, runtime, id,
				appsysmanager.DefaultDockerLogTail)
		}
		cancel()
		s.mu.Lock()
		if !s.closed {
			s.docOutcomes = append(s.docOutcomes, documentOutcome{
				gen: gen, document: document, err: loadErr,
			})
		}
		s.mu.Unlock()
		s.requestRedraw()
	}()
	s.requestRedraw()
	return nil
}

// CloseDocument cancels a read and hides the document panel.
func (s *State) CloseDocument() {
	if !s.documentOn && s.docCancel == nil {
		return
	}
	s.closeDocument()
	s.requestRedraw()
}

func (s *State) closeDocument() {
	s.documentGen++
	if s.docCancel != nil {
		s.docCancel()
		s.docCancel = nil
	}
	s.documentOn = false
	s.documentBusy = false
	s.documentErr = nil
	s.document = appsysmanager.DockerDocument{}
}

// Document returns the open document and whether the panel is shown.
func (s *State) Document() (appsysmanager.DockerDocument, bool) {
	return s.document, s.documentOn
}

// DocumentBusy reports whether a document read is in flight.
func (s *State) DocumentBusy() bool { return s.documentOn && s.documentBusy }

// DocumentError returns a document read's failure.
func (s *State) DocumentError() error { return s.documentErr }

func (s *State) actionHost() (domainvault.Host, error) {
	host, ok := s.CurrentHost()
	if !ok {
		s.problem = ProblemNoHost
		return domainvault.Host{}, errors.New("sysmanager: no Host selected")
	}
	if s.service == nil {
		s.problem = ProblemInternal
		return domainvault.Host{}, errors.New("sysmanager: no service")
	}
	return host, nil
}

var errNoExtendedService = errors.New("sysmanager: extended actions are unavailable")

// ConfirmPending runs the pending command off the UI thread. It is the only
// path from a confirmation to the remote command.
func (s *State) ConfirmPending() {
	pending := s.pending
	if pending == nil {
		return
	}
	s.pending = nil
	if pending.Kind == appsysmanager.ActionPanel {
		if pending.Panel == nil {
			return
		}
		request := *pending.Panel
		request.Confirmed = true
		s.startPanelAction(request, pending.PanelActionLabel)
		return
	}
	s.startAction(*pending)
}

// startAction runs one validated action off the UI thread and publishes its
// outcome to Flush. Nothing here touches the UI.
func (s *State) startAction(pending PendingAction) {
	s.actionBusy = true
	s.actionDone = false
	s.actionErr = nil
	s.actionResult = appsysmanager.ActionResult{Kind: pending.Kind, Command: pending.Command}
	ctx, cancel := context.WithCancel(context.Background())
	s.actionCancel = cancel
	service := s.service
	go func() {
		var result appsysmanager.ActionResult
		var err error
		if service == nil {
			err = errors.New("sysmanager: no service")
		} else {
			// The shared implementation owns the kind switch and opens the
			// same trusted lease the phone's confirmed action uses.
			result, err = service.RunPending(ctx, pending)
		}
		cancel()
		s.mu.Lock()
		if !s.closed {
			s.outcomes = append(s.outcomes, actionOutcome{result: result, err: err})
		}
		s.mu.Unlock()
		s.requestRedraw()
	}()
	s.requestRedraw()
}

// CancelPending discards a confirmation, or cancels a running action. Either
// way no new command starts.
func (s *State) CancelPending() {
	if s.pending != nil {
		s.pending = nil
		s.requestRedraw()
	}
	if s.actionCancel != nil {
		s.actionCancel()
	}
}

// ActionBusy reports whether a confirmed command is in flight.
func (s *State) ActionBusy() bool { return s.actionBusy }

// ActionDone reports whether an action finished since the surface opened.
func (s *State) ActionDone() bool { return s.actionDone }

// ActionError returns the last action's failure.
func (s *State) ActionError() error { return s.actionErr }

// ActionResult returns the last action's result.
func (s *State) ActionResult() (appsysmanager.ActionResult, bool) {
	return s.actionResult, s.actionDone
}

// ActionCommand returns the last action's exact command.
func (s *State) ActionCommand() string { return s.actionResult.Command }

// DisplayProcesses returns the active Host's processes after search and the
// table's sort. Prepare refreshes the rows once per frame.
func (s *State) DisplayProcesses() []appsysmanager.Process { return s.processRows }

func (s *State) prepareProcesses(query string) []appsysmanager.Process {
	state := s.TabState(appsysmanager.TabProcesses)
	rows := make([]appsysmanager.Process, 0, len(state.Processes))
	for _, process := range state.Processes {
		if query != "" && !processMatches(process, query) {
			continue
		}
		rows = append(rows, process)
	}
	order := s.sort
	column := order.Column
	if column == "" {
		column = "cpu"
	}
	sort.SliceStable(rows, func(i, j int) bool {
		left, right := rows[i], rows[j]
		comparison := 0
		switch column {
		case "pid":
			comparison = compareInt(left.PID, right.PID)
		case "user":
			comparison = strings.Compare(strings.ToLower(left.User), strings.ToLower(right.User))
		case "mem":
			comparison = compareFloat(left.MemPercent, right.MemPercent)
		case "command":
			comparison = strings.Compare(strings.ToLower(left.Command), strings.ToLower(right.Command))
		default:
			comparison = compareFloat(left.CPUPercent, right.CPUPercent)
		}
		if comparison == 0 {
			return left.PID < right.PID
		}
		if order.Descending {
			return comparison > 0
		}
		return comparison < 0
	})
	return rows
}

func compareInt(left, right int) int {
	switch {
	case left < right:
		return -1
	case left > right:
		return 1
	default:
		return 0
	}
}

func compareFloat(left, right float64) int {
	switch {
	case left < right:
		return -1
	case left > right:
		return 1
	default:
		return 0
	}
}

func processMatches(process appsysmanager.Process, query string) bool {
	fields := []string{strconv.Itoa(process.PID), process.User, process.Stat, process.Command}
	for _, field := range fields {
		if strings.Contains(strings.ToLower(field), query) {
			return true
		}
	}
	return false
}

// DisplayPorts returns the active Host's listening sockets after search.
func (s *State) DisplayPorts() []appsysmanager.Port { return s.portRows }

func (s *State) preparePorts(query string) []appsysmanager.Port {
	state := s.TabState(appsysmanager.TabPorts)
	rows := make([]appsysmanager.Port, 0, len(state.Ports))
	for _, port := range state.Ports {
		if query != "" {
			fields := []string{strconv.Itoa(port.Port), port.Protocol, port.Address,
				port.ProcessName, strconv.Itoa(port.PID)}
			matched := false
			for _, field := range fields {
				if strings.Contains(strings.ToLower(field), query) {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		rows = append(rows, port)
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].Port != rows[j].Port {
			return rows[i].Port < rows[j].Port
		}
		return rows[i].Protocol < rows[j].Protocol
	})
	return rows
}

// DisplayServices returns the active Host's units after search. The service
// layer already orders failed units first.
func (s *State) DisplayServices() []appsysmanager.Unit { return s.serviceRows }

func (s *State) prepareServices(query string) []appsysmanager.Unit {
	state := s.TabState(appsysmanager.TabServices)
	rows := make([]appsysmanager.Unit, 0, len(state.Services))
	for _, unit := range state.Services {
		if query != "" {
			fields := []string{unit.Name, unit.Description, unit.Scope,
				unit.ActiveState, unit.SubState}
			matched := false
			for _, field := range fields {
				if strings.Contains(strings.ToLower(field), query) {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		rows = append(rows, unit)
	}
	return rows
}

// SelectRow chooses a displayed row for the action bar, or -1 to clear it.
func (s *State) SelectRow(index int) {
	if index < -1 {
		index = -1
	}
	s.selected = index
	s.requestRedraw()
}

// SelectedProcess returns the process the table has chosen.
func (s *State) SelectedProcess() (appsysmanager.Process, bool) {
	if s.selected < 0 || s.selected >= len(s.processRows) {
		return appsysmanager.Process{}, false
	}
	return s.processRows[s.selected], true
}

// SelectedPort returns the listening socket the table has chosen.
func (s *State) SelectedPort() (appsysmanager.Port, bool) {
	if s.selected < 0 || s.selected >= len(s.portRows) {
		return appsysmanager.Port{}, false
	}
	return s.portRows[s.selected], true
}

// SelectedService returns the unit the table has chosen.
func (s *State) SelectedService() (appsysmanager.Unit, bool) {
	if s.selected < 0 || s.selected >= len(s.serviceRows) {
		return appsysmanager.Unit{}, false
	}
	return s.serviceRows[s.selected], true
}

// DisplaySessions returns the active Host's tmux sessions after search.
func (s *State) DisplaySessions() []appsysmanager.TmuxSession { return s.sessionRows }

func (s *State) prepareSessions(query string) []appsysmanager.TmuxSession {
	state := s.TabState(appsysmanager.TabTmux)
	rows := make([]appsysmanager.TmuxSession, 0, len(state.Sessions))
	for _, session := range state.Sessions {
		if query != "" && !strings.Contains(strings.ToLower(session.Name), query) {
			continue
		}
		rows = append(rows, session)
	}
	sort.SliceStable(rows, func(i, j int) bool {
		return strings.ToLower(rows[i].Name) < strings.ToLower(rows[j].Name)
	})
	return rows
}

// DisplayContainers returns the Docker containers after search.
func (s *State) DisplayContainers() []appsysmanager.Container { return s.containerRows }

func (s *State) prepareContainers(query string) []appsysmanager.Container {
	state := s.TabState(appsysmanager.TabDocker)
	rows := make([]appsysmanager.Container, 0, len(state.Containers))
	for _, container := range state.Containers {
		if query != "" {
			fields := []string{container.ID, container.Name, container.Image,
				container.State, container.Status, container.Ports}
			matched := false
			for _, field := range fields {
				if strings.Contains(strings.ToLower(field), query) {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		rows = append(rows, container)
	}
	sort.SliceStable(rows, func(i, j int) bool {
		return strings.ToLower(appsysmanager.ContainerDisplayName(rows[i])) <
			strings.ToLower(appsysmanager.ContainerDisplayName(rows[j]))
	})
	return rows
}

// DisplayImages returns the Docker images after search.
func (s *State) DisplayImages() []appsysmanager.Image { return s.imageRows }

func (s *State) prepareImages(query string) []appsysmanager.Image {
	state := s.TabState(appsysmanager.TabDocker)
	rows := make([]appsysmanager.Image, 0, len(state.Images))
	for _, image := range state.Images {
		if query != "" {
			fields := []string{image.ID, image.Repository, image.Tag,
				image.Name(), image.Size}
			matched := false
			for _, field := range fields {
				if strings.Contains(strings.ToLower(field), query) {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		rows = append(rows, image)
	}
	sort.SliceStable(rows, func(i, j int) bool {
		return strings.ToLower(rows[i].Name()) < strings.ToLower(rows[j].Name())
	})
	return rows
}

// SelectedSession returns the tmux session the table has chosen.
func (s *State) SelectedSession() (appsysmanager.TmuxSession, bool) {
	if s.selected < 0 || s.selected >= len(s.sessionRows) {
		return appsysmanager.TmuxSession{}, false
	}
	return s.sessionRows[s.selected], true
}

// SelectedContainer returns the container the table has chosen.
func (s *State) SelectedContainer() (appsysmanager.Container, bool) {
	if s.dockerView != 0 || s.selected < 0 || s.selected >= len(s.containerRows) {
		return appsysmanager.Container{}, false
	}
	return s.containerRows[s.selected], true
}

// SelectedImage returns the image the table has chosen.
func (s *State) SelectedImage() (appsysmanager.Image, bool) {
	if s.dockerView != 1 || s.selected < 0 || s.selected >= len(s.imageRows) {
		return appsysmanager.Image{}, false
	}
	return s.imageRows[s.selected], true
}

// DisplayPods returns the Kubernetes pods after search.
func (s *State) DisplayPods() []appsysmanager.Pod { return s.podRows }

func (s *State) preparePods(query string) []appsysmanager.Pod {
	state := s.TabState(appsysmanager.TabKubernetes)
	rows := make([]appsysmanager.Pod, 0, len(state.Kubernetes.Pods))
	for _, pod := range state.Kubernetes.Pods {
		if query != "" {
			fields := []string{pod.Name, pod.Namespace, pod.Status, pod.Age}
			fields = append(fields, pod.Containers...)
			matched := false
			for _, field := range fields {
				if strings.Contains(strings.ToLower(field), query) {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		rows = append(rows, pod)
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if left, right := strings.ToLower(rows[i].Namespace), strings.ToLower(rows[j].Namespace); left != right {
			return left < right
		}
		return strings.ToLower(rows[i].Name) < strings.ToLower(rows[j].Name)
	})
	return rows
}

// KubernetesNamespaces returns the namespaces the last sample listed. A
// cluster that forbids listing them leaves this empty while pods still load.
func (s *State) KubernetesNamespaces() []string {
	return append([]string(nil), s.TabState(appsysmanager.TabKubernetes).Kubernetes.Namespaces...)
}

// KubernetesNamespace returns the selected namespace; empty means the Host's
// kubeconfig decides. When no choice is stored, the sample's pod namespace is
// shown so the switcher reflects what kubectl actually listed.
func (s *State) KubernetesNamespace() string {
	if s.kubernetesNamespace != "" {
		return s.kubernetesNamespace
	}
	return s.TabState(appsysmanager.TabKubernetes).Kubernetes.Namespace
}

// SetKubernetesNamespace selects the namespace to list. An empty value returns
// to the Host's kubeconfig choice.
func (s *State) SetKubernetesNamespace(namespace string) error {
	if namespace == s.kubernetesNamespace {
		return nil
	}
	if s.extended == nil {
		s.problem = ProblemInternal
		s.requestRedraw()
		return errNoExtendedService
	}
	if err := s.extended.SetKubernetesNamespace(namespace); err != nil {
		return err
	}
	s.kubernetesNamespace = namespace
	s.selected = -1
	s.closeDocument()
	s.requestRedraw()
	return nil
}

// SelectedPod returns the pod the table has chosen.
func (s *State) SelectedPod() (appsysmanager.Pod, bool) {
	if s.selected < 0 || s.selected >= len(s.podRows) {
		return appsysmanager.Pod{}, false
	}
	return s.podRows[s.selected], true
}

// AttachPod opens a terminal Tab executing into the pod's first running
// container. The command is built here so the terminal receives one validated
// line; kubectl reads the Host's own kubeconfig, so no credential is stored.
func (s *State) AttachPod(pod appsysmanager.Pod) error {
	command, err := appsysmanager.KubectlExecCommand(pod.Namespace, pod.Name,
		pod.TerminalContainer())
	if err != nil {
		s.problem = ProblemActionData
		s.requestRedraw()
		return err
	}
	host, err := s.actionHost()
	if err != nil {
		return err
	}
	if s.terminal == nil {
		s.problem = ProblemAttach
		s.requestRedraw()
		return errors.New("sysmanager: no terminal opener")
	}
	if err := s.terminal(host, command); err != nil {
		s.problem = ProblemAttach
		s.requestRedraw()
		return err
	}
	if s.problem == ProblemAttach {
		s.problem = ProblemNone
	}
	s.requestRedraw()
	return nil
}

// AvailableContainerRuntimes returns the engines the switcher offers, taken
// from the active Host's probe. Before that probe replies it offers the
// engine the service is sampling, so the control never shows an empty list.
func (s *State) AvailableContainerRuntimes() []appsysmanager.ContainerRuntime {
	if s.snapshot.CapabilitiesHost == s.hostID {
		if runtimes := s.snapshot.Capabilities.ContainerRuntimes(); len(runtimes) > 0 {
			return runtimes
		}
	}
	if s.snapshot.ContainerRuntime != "" {
		return []appsysmanager.ContainerRuntime{s.snapshot.ContainerRuntime}
	}
	return []appsysmanager.ContainerRuntime{appsysmanager.RuntimeDocker}
}

// ContainerRuntime returns the engine the Docker tab samples: the user's
// choice when the Host has it, otherwise the Host's first detected engine.
func (s *State) ContainerRuntime() appsysmanager.ContainerRuntime {
	runtimes := s.AvailableContainerRuntimes()
	if containsContainerRuntime(runtimes, s.containerRuntime) {
		return s.containerRuntime
	}
	if len(runtimes) > 0 {
		return runtimes[0]
	}
	return appsysmanager.RuntimeDocker
}

// SetContainerRuntime switches the Docker tab to another engine. The cached
// list, the selection, and any open document belong to the previous engine.
func (s *State) SetContainerRuntime(runtime appsysmanager.ContainerRuntime) {
	runtime = appsysmanager.NormalizeContainerRuntime(runtime)
	if !containsContainerRuntime(s.AvailableContainerRuntimes(), runtime) {
		return
	}
	if runtime == s.ContainerRuntime() && runtime == s.snapshot.ContainerRuntime {
		return
	}
	s.containerRuntime = runtime
	if s.extended != nil {
		s.extended.SetContainerRuntime(runtime)
	}
	s.snapshot.ContainerRuntime = runtime
	s.selected = -1
	s.closeDocument()
	s.requestRedraw()
}

func (s *State) rowKey(row int) any {
	switch s.tab {
	case appsysmanager.TabProcesses:
		if row >= 0 && row < len(s.processRows) {
			return "p:" + strconv.Itoa(s.processRows[row].PID)
		}
	case appsysmanager.TabPorts:
		if row >= 0 && row < len(s.portRows) {
			port := s.portRows[row]
			return "l:" + port.Protocol + ":" + port.Address + ":" +
				strconv.Itoa(port.Port) + ":" + strconv.Itoa(port.PID)
		}
	case appsysmanager.TabServices:
		if row >= 0 && row < len(s.serviceRows) {
			return "u:" + s.serviceRows[row].Scope + ":" + s.serviceRows[row].Name
		}
	case appsysmanager.TabTmux:
		if row >= 0 && row < len(s.sessionRows) {
			return "t:" + s.sessionRows[row].Name
		}
	case appsysmanager.TabDocker:
		if s.dockerView == 1 {
			if row >= 0 && row < len(s.imageRows) {
				return "i:" + s.imageRows[row].ID
			}
		} else if row >= 0 && row < len(s.containerRows) {
			return "c:" + s.containerRows[row].ID
		}
	case appsysmanager.TabKubernetes:
		if row >= 0 && row < len(s.podRows) {
			pod := s.podRows[row]
			return "k:" + pod.Namespace + "/" + pod.Name
		}
	}
	return row
}

func (s *State) rowLabel(row int) string {
	switch s.tab {
	case appsysmanager.TabProcesses:
		if row >= 0 && row < len(s.processRows) {
			return "PID " + strconv.Itoa(s.processRows[row].PID) + " " + s.processRows[row].Command
		}
	case appsysmanager.TabPorts:
		if row >= 0 && row < len(s.portRows) {
			port := s.portRows[row]
			return port.Protocol + " " + port.Address + ":" + strconv.Itoa(port.Port)
		}
	case appsysmanager.TabServices:
		if row >= 0 && row < len(s.serviceRows) {
			return s.serviceRows[row].Name
		}
	case appsysmanager.TabTmux:
		if row >= 0 && row < len(s.sessionRows) {
			return s.sessionRows[row].Name
		}
	case appsysmanager.TabDocker:
		if s.dockerView == 1 {
			if row >= 0 && row < len(s.imageRows) {
				return s.imageRows[row].Name()
			}
		} else if row >= 0 && row < len(s.containerRows) {
			return appsysmanager.ContainerDisplayName(s.containerRows[row])
		}
	case appsysmanager.TabKubernetes:
		if row >= 0 && row < len(s.podRows) {
			return s.podRows[row].Name
		}
	}
	return ""
}

func (s *State) requestRedraw() {
	if s.redraw != nil {
		s.redraw()
	}
}

func preferenceTab(tab appsysmanager.Tab) domainpreferences.SysManagerTab {
	return domainpreferences.SysManagerTab(tab)
}
