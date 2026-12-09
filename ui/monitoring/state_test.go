package monitoring

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	appmonitor "github.com/mslxl/natcatty/application/monitor"
	"github.com/mslxl/natcatty/domain/model"
	domainmonitor "github.com/mslxl/natcatty/domain/monitor"
	domainpreferences "github.com/mslxl/natcatty/domain/preferences"
	domainvault "github.com/mslxl/natcatty/domain/vault"
	"github.com/mslxl/natcatty/ui/locales"
)

type fakeHosts struct {
	items []domainvault.Host
	err   error
	calls int
}

func (f *fakeHosts) List(context.Context) ([]domainvault.Host, error) {
	f.calls++
	return append([]domainvault.Host(nil), f.items...), f.err
}

type fakePrefs struct {
	mu       sync.Mutex
	settings domainpreferences.Settings
	updates  int
	err      error
}

func newFakePrefs(monitor domainpreferences.Monitor) *fakePrefs {
	p := &fakePrefs{}
	p.settings.Monitor = domainpreferences.NormalizeMonitor(monitor)
	return p
}

func (p *fakePrefs) Settings() domainpreferences.Settings {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.settings
}

func (p *fakePrefs) Update(change func(*domainpreferences.Settings)) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.err != nil {
		return p.err
	}
	change(&p.settings)
	p.settings.Monitor = domainpreferences.NormalizeMonitor(p.settings.Monitor)
	p.updates++
	return nil
}

type fakeStart struct {
	panel    string
	hosts    []domainvault.Host
	interval time.Duration
}

type fakeService struct {
	mu       sync.Mutex
	starts   []fakeStart
	stops    []string
	stopped  int
	snapshot domainmonitor.Snapshot
	startErr error
	closed   bool
}

func newFakeService() *fakeService {
	return &fakeService{snapshot: domainmonitor.Snapshot{
		Hosts:     make(map[string]domainmonitor.HostState),
		Running:   make(map[string]bool),
		StartedAt: make(map[string]time.Time),
	}}
}

func (f *fakeService) Start(panel string, hosts []domainvault.Host, interval time.Duration) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.startErr != nil {
		return f.startErr
	}
	f.starts = append(f.starts, fakeStart{
		panel: panel, hosts: append([]domainvault.Host(nil), hosts...), interval: interval,
	})
	f.snapshot.Running[panel] = true
	return nil
}

func (f *fakeService) Stop(panel string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stops = append(f.stops, panel)
	delete(f.snapshot.Running, panel)
}

func (f *fakeService) StopAll() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stopped++
	f.snapshot.Running = make(map[string]bool)
}

func (f *fakeService) Snapshot() domainmonitor.Snapshot {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.snapshot
	out.Hosts = make(map[string]domainmonitor.HostState, len(f.snapshot.Hosts))
	for id, state := range f.snapshot.Hosts {
		state.Points = domainmonitor.ClonePoints(state.Points)
		out.Hosts[id] = state
	}
	return out
}

func (f *fakeService) Subscribe(func()) func() { return func() {} }

func (f *fakeService) lastStart(t *testing.T) fakeStart {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.starts) == 0 {
		t.Fatal("the service was never started")
	}
	return f.starts[len(f.starts)-1]
}

func testHost(id, label, hostname, group string, tags ...string) domainvault.Host {
	return domainvault.Host{
		ID:       model.HostID(id),
		Label:    label,
		Hostname: hostname,
		Group:    group,
		Tags:     tags,
	}
}

func liveSnapshot(now time.Time, hosts ...domainvault.Host) domainmonitor.Snapshot {
	snapshot := domainmonitor.Snapshot{
		TakenAt:   now,
		Hosts:     make(map[string]domainmonitor.HostState, len(hosts)),
		Running:   make(map[string]bool),
		StartedAt: make(map[string]time.Time),
	}
	for index, host := range hosts {
		sample := domainmonitor.Sample{
			At: now, CPU: 42 + float64(index), Memory: 33, Disk: 51,
			Rx: 1 << 20, Tx: 4096, Latency: 12,
			GPUs: []domainmonitor.GPU{{Utilization: 35}},
		}
		snapshot.Hosts[string(host.ID)] = domainmonitor.HostState{
			HostID: string(host.ID),
			Status: domainmonitor.StatusLive,
			At:     now,
			Sample: sample,
			Points: []domainmonitor.Point{
				{At: now.Add(-4 * time.Second), CPU: 40, Memory: 31, Disk: 50, Rx: 1 << 19, Tx: 2048},
				{At: now, CPU: sample.CPU, Memory: sample.Memory, Disk: sample.Disk, Rx: sample.Rx, Tx: sample.Tx},
			},
		}
	}
	return snapshot
}

func TestStateLoadsPanelsSearchSortAndPersistsColumns(t *testing.T) {
	now := time.Date(2026, 10, 25, 12, 0, 0, 0, time.UTC)
	prefs := newFakePrefs(domainpreferences.Monitor{
		Panels: []domainpreferences.MonitorPanel{{
			ID: "ops", Name: "Operations", HostIDs: []string{"h2", "h1"},
			View: domainpreferences.MonitorViewList, Interval: 10,
			Range: 15, Sort: domainpreferences.MonitorSortManual,
		}},
	})
	hosts := &fakeHosts{items: []domainvault.Host{
		testHost("h1", "Alpha", "alpha.example", "prod", "web"),
		testHost("h2", "Beta", "beta.example", "dev", "db"),
	}}
	service := newFakeService()
	state := NewState(service, hosts, prefs, nil, WithClock(func() time.Time { return now }))
	defer state.Close()
	state.Activate()

	if hosts.calls != 1 {
		t.Fatalf("Host list calls = %d, want 1", hosts.calls)
	}
	order := state.DisplayHosts()
	if len(order) != 2 || string(order[0].ID) != "h2" || string(order[1].ID) != "h1" {
		t.Fatalf("manual order = %v, want [h2 h1]", hostIDs(order))
	}
	if len(service.starts) != 0 {
		t.Fatal("opening the surface connected before Start, unlike the original")
	}
	state.Start()
	start := service.lastStart(t)
	if start.panel != "ops" || start.interval != 10*time.Second || len(start.hosts) != 2 {
		t.Fatalf("start = %+v, want panel ops at 10s with two Hosts", start)
	}
	if !state.Running() {
		t.Fatal("the active panel is not running after Activate")
	}

	state.SetSearch("db")
	if got := hostIDs(state.DisplayHosts()); len(got) != 1 || got[0] != "h2" {
		t.Fatalf("search db = %v, want [h2]", got)
	}
	state.SetSearch("alpha")
	if got := hostIDs(state.DisplayHosts()); len(got) != 1 || got[0] != "h1" {
		t.Fatalf("search alpha = %v, want [h1]", got)
	}
	state.SetSearch("")

	state.UpdatePanelSort(domainpreferences.MonitorSortName)
	if got := hostIDs(state.DisplayHosts()); len(got) != 2 || got[0] != "h1" || got[1] != "h2" {
		t.Fatalf("name order = %v, want [h1 h2]", got)
	}
	state.SetColumnVisible("cpu", false)
	state.SetColumnWidth("host", state.Width("host")+20)

	stored := prefs.Settings().Monitor
	if len(stored.Panels) != 1 || stored.Panels[0].Sort != domainpreferences.MonitorSortName {
		t.Fatalf("persisted panel = %+v, want name sort", stored.Panels)
	}
	if len(stored.HiddenColumns) != 1 || stored.HiddenColumns[0] != "cpu" {
		t.Fatalf("persisted hidden columns = %v, want [cpu]", stored.HiddenColumns)
	}
	if width := stored.ColumnWidths["host"]; width != 240 {
		t.Fatalf("persisted host width = %d, want 240", width)
	}

	reloaded := NewState(service, hosts, prefs, nil, WithClock(func() time.Time { return now }))
	defer reloaded.Close()
	reloaded.Activate()
	if !reloaded.Hidden("cpu") || reloaded.Width("host") != 240 {
		t.Fatalf("reloaded columns: hidden(cpu)=%v host=%d", reloaded.Hidden("cpu"), reloaded.Width("host"))
	}
	if panel, ok := reloaded.ActivePanel(); !ok || panel.Sort != domainpreferences.MonitorSortName {
		t.Fatalf("reloaded panel = %+v, want name sort", panel)
	}
	if got := hostIDs(reloaded.DisplayHosts()); len(got) != 2 || got[0] != "h1" {
		t.Fatalf("reloaded order = %v, want [h1 h2]", got)
	}
}

func TestStateCreatesPanelValidatesAndOpensTerminal(t *testing.T) {
	now := time.Date(2026, 10, 25, 12, 0, 0, 0, time.UTC)
	prefs := newFakePrefs(domainpreferences.DefaultMonitor())
	hosts := &fakeHosts{items: []domainvault.Host{
		testHost("h1", "Alpha", "alpha.example", "prod"),
		testHost("h2", "Beta", "beta.example", "dev"),
	}}
	service := newFakeService()
	var opened []string
	state := NewState(service, hosts, prefs, func(host domainvault.Host) error {
		opened = append(opened, string(host.ID))
		return nil
	}, WithClock(func() time.Time { return now }))
	defer state.Close()
	state.Activate()

	state.BeginCreatePanel()
	state.Form().Name = "   "
	state.SavePanel()
	if state.Problem() != ProblemNameRequired {
		t.Fatalf("empty name problem = %q, want name_required", state.Problem())
	}
	if !state.Editing() {
		t.Fatal("the editor closed after an invalid save")
	}

	form := state.Form()
	form.ID = "panel-lab"
	form.Name = "Lab"
	form.Description = "  staging  "
	form.Interval = "10"
	form.Range = "15"
	form.View = domainpreferences.MonitorViewCharts
	form.Sort = domainpreferences.MonitorSortName
	state.ToggleFormHost("h1")
	state.ToggleFormHost("h2")
	state.MoveFormHost("h2", -1)
	state.SavePanel()

	if state.Editing() {
		t.Fatal("the editor stayed open after a valid save")
	}
	panel, ok := state.ActivePanel()
	if !ok {
		t.Fatal("the new panel is not active")
	}
	if panel.Name != "Lab" || panel.Description != "staging" ||
		panel.Interval != 10 || panel.Range != 15 ||
		panel.View != domainpreferences.MonitorViewCharts ||
		panel.Sort != domainpreferences.MonitorSortName {
		t.Fatalf("saved panel = %+v", panel)
	}
	if len(panel.HostIDs) != 2 || panel.HostIDs[0] != "h2" || panel.HostIDs[1] != "h1" {
		t.Fatalf("saved Host order = %v, want [h2 h1]", panel.HostIDs)
	}
	if len(service.starts) != 0 {
		t.Fatal("saving a panel connected before Start, unlike the original")
	}
	state.Start()
	start := service.lastStart(t)
	if start.panel != "panel-lab" || start.interval != 10*time.Second {
		t.Fatalf("start = %+v, want panel-lab at 10s", start)
	}
	if len(prefs.Settings().Monitor.Panels) != 1 {
		t.Fatalf("persisted panels = %+v", prefs.Settings().Monitor.Panels)
	}

	state.BeginCreatePanel()
	state.Form().ID = "panel-other"
	state.Form().Name = "lab"
	state.ToggleFormHost("h1")
	state.SavePanel()
	if state.Problem() != ProblemDuplicateName {
		t.Fatalf("duplicate name problem = %q, want duplicate_name", state.Problem())
	}
	state.CancelEdit()

	state.OpenHost("h1")
	if len(opened) != 1 || opened[0] != "h1" {
		t.Fatalf("opened = %v, want [h1]", opened)
	}
	state.OpenHost("missing")
	if state.Problem() != ProblemOpenTerminal {
		t.Fatalf("missing Host problem = %q, want open_terminal", state.Problem())
	}
}

// TestStateOneSecondRefreshSamplesOnlyWhileVisible proves the one-second
// choice is offered, samples at one second while the surface is visible, and
// is stopped rather than stacked when the surface is left.
func TestStateOneSecondRefreshSamplesOnlyWhileVisible(t *testing.T) {
	now := time.Date(2026, 10, 25, 12, 0, 0, 0, time.UTC)
	prefs := newFakePrefs(domainpreferences.Monitor{
		Panels: []domainpreferences.MonitorPanel{{
			ID: "ops", Name: "Ops", HostIDs: []string{"h1"},
			View: domainpreferences.MonitorViewList, Interval: 1,
			Range: 30, Sort: domainpreferences.MonitorSortManual,
		}},
	})
	service := newFakeService()
	state := NewState(service, &fakeHosts{items: []domainvault.Host{
		testHost("h1", "Alpha", "alpha.example", ""),
	}}, prefs, nil, WithClock(func() time.Time { return now }))
	defer state.Close()

	offered := false
	for _, choice := range IntervalChoices() {
		if choice == 1 {
			offered = true
		}
	}
	if !offered {
		t.Fatalf("IntervalChoices = %v, want one second", IntervalChoices())
	}

	state.Activate()
	state.Start()
	if got := service.lastStart(t).interval; got != time.Second {
		t.Fatalf("start interval = %v, want 1s", got)
	}

	service.mu.Lock()
	starts, stops := len(service.starts), len(service.stops)
	service.mu.Unlock()
	if starts != 1 || stops != 0 {
		t.Fatalf("after Start: starts=%d stops=%d, want 1/0", starts, stops)
	}

	state.Deactivate()
	if state.Running() {
		t.Fatal("Deactivate left the one-second sampler running")
	}
	state.Activate()
	if got := service.lastStart(t).interval; got != time.Second {
		t.Fatalf("resumed interval = %v, want 1s", got)
	}
	service.mu.Lock()
	starts, stops = len(service.starts), len(service.stops)
	service.mu.Unlock()
	if starts != 2 || stops != 1 {
		t.Fatalf("after leaving and returning: starts=%d stops=%d, want 2/1", starts, stops)
	}
}

// TestStatePartitionAlertsSurfaceOnlyAboveTheThreshold proves a partition over
// the capacity threshold raises the existing alert surface on every affected
// Host, and that a hidden panel raises none.
func TestStatePartitionAlertsSurfaceOnlyAboveTheThreshold(t *testing.T) {
	now := time.Date(2026, 10, 25, 12, 0, 0, 0, time.UTC)
	alpha := testHost("h1", "Alpha", "alpha.example", "")
	beta := testHost("h2", "Beta", "beta.example", "")
	prefs := newFakePrefs(domainpreferences.Monitor{
		Panels: []domainpreferences.MonitorPanel{{
			ID: "ops", Name: "Ops", HostIDs: []string{"h1", "h2"},
			View: domainpreferences.MonitorViewList, Interval: 5,
			Range: 30, Sort: domainpreferences.MonitorSortManual,
		}},
	})
	service := newFakeService()
	state := NewState(service, &fakeHosts{items: []domainvault.Host{alpha, beta}},
		prefs, nil, WithClock(func() time.Time { return now }))
	defer state.Close()
	state.Activate()
	state.Start()

	snapshot := liveSnapshot(now, alpha, beta)
	first := snapshot.Hosts["h1"]
	first.Sample.Disks = []domainmonitor.Disk{
		{MountPoint: "/var", Percent: 81},
		{MountPoint: "/", Percent: 91},
	}
	snapshot.Hosts["h1"] = first
	second := snapshot.Hosts["h2"]
	second.Sample.Disks = []domainmonitor.Disk{
		{MountPoint: "/", Percent: 88},
		{MountPoint: "/data", Percent: 40},
	}
	snapshot.Hosts["h2"] = second
	service.mu.Lock()
	service.snapshot = snapshot
	service.mu.Unlock()
	state.Flush()

	alerts := state.PartitionAlerts()
	want := []PartitionAlert{
		{Host: "Alpha", Disk: domainmonitor.Disk{MountPoint: "/", Percent: 91}},
		{Host: "Beta", Disk: domainmonitor.Disk{MountPoint: "/", Percent: 88}},
		{Host: "Alpha", Disk: domainmonitor.Disk{MountPoint: "/var", Percent: 81}},
	}
	if len(alerts) != len(want) {
		t.Fatalf("alerts = %+v, want %+v", alerts, want)
	}
	for index := range want {
		if alerts[index].Host != want[index].Host ||
			alerts[index].Disk.MountPoint != want[index].Disk.MountPoint {
			t.Fatalf("alerts[%d] = %+v, want %+v", index, alerts[index], want[index])
		}
	}

	state.Deactivate()
	if got := state.PartitionAlerts(); len(got) != 0 {
		t.Fatalf("hidden-panel alerts = %+v, want none", got)
	}
}

func TestStateReportsTooManyHostsAndStopsOnDeactivate(t *testing.T) {
	now := time.Date(2026, 10, 25, 12, 0, 0, 0, time.UTC)
	prefs := newFakePrefs(domainpreferences.Monitor{
		Panels: []domainpreferences.MonitorPanel{{
			ID: "ops", Name: "Ops", HostIDs: []string{"h1"},
			View: domainpreferences.MonitorViewList, Interval: 5,
			Range: 30, Sort: domainpreferences.MonitorSortManual,
		}},
	})
	service := newFakeService()
	service.startErr = appmonitor.ErrTooManyHosts
	state := NewState(service, &fakeHosts{items: []domainvault.Host{
		testHost("h1", "Alpha", "alpha.example", ""),
	}}, prefs, nil, WithClock(func() time.Time { return now }))
	defer state.Close()
	state.Activate()
	state.Start()
	if state.Problem() != ProblemTooManyHosts {
		t.Fatalf("problem = %q, want too_many_hosts", state.Problem())
	}
	if state.Running() {
		t.Fatal("a panel whose start failed reports running")
	}

	service.startErr = nil
	state.Start()
	if !state.Running() {
		t.Fatal("the panel did not start after the cap cleared")
	}
	state.Deactivate()
	if state.Running() {
		t.Fatal("Deactivate left the panel running")
	}
	service.mu.Lock()
	stops := append([]string(nil), service.stops...)
	service.mu.Unlock()
	if len(stops) == 0 || stops[len(stops)-1] != "ops" {
		t.Fatalf("stops = %v, want ops", stops)
	}
}

func TestViewRendersListChartsEditorAndNarrowWindow(t *testing.T) {
	now := time.Date(2026, 10, 25, 12, 0, 0, 0, time.UTC)
	hosts := []domainvault.Host{
		testHost("h1", "Alpha", "alpha.example", "prod", "web"),
		testHost("h2", "Beta", "beta.example", "dev", "db"),
	}
	prefs := newFakePrefs(domainpreferences.Monitor{
		Panels: []domainpreferences.MonitorPanel{{
			ID: "ops", Name: "Operations", HostIDs: []string{"h1", "h2"},
			View: domainpreferences.MonitorViewList, Interval: 5,
			Range: 30, Sort: domainpreferences.MonitorSortManual,
		}},
	})
	service := newFakeService()
	service.snapshot = liveSnapshot(now, hosts...)
	service.snapshot.Running["ops"] = true
	service.snapshot.StartedAt["ops"] = now.Add(-time.Minute)

	state := NewState(service, &fakeHosts{items: hosts}, prefs, nil,
		WithClock(func() time.Time { return now }))
	defer state.Close()
	state.Activate()

	m := locales.In("en")
	tester := ui.NewTester(View(state), 1100, 720)
	tester.SetLocale("en")
	tester.Frame()
	if tester.HasText(m.MonitoringStop()) || !tester.HasText(m.MonitoringStatusStopped()) {
		t.Fatalf("a panel that was never started shows as running: %v", tester.Texts())
	}
	state.Start()
	tester.Frame()
	for _, want := range []string{
		"Alpha", "alpha.example", m.MonitoringCpu(), m.MonitoringMemory(),
		m.MonitoringStatusLive(), m.MonitoringOpenTerminal(), "42.0%", "12 ms",
	} {
		if !tester.HasText(want) {
			t.Errorf("list view does not show %q; texts: %v", want, tester.Texts())
		}
	}

	// The header's controls stay inside the window at both supported sizes
	// and in both writing systems.
	for _, size := range []struct{ width, height int }{{1100, 720}, {720, 480}} {
		for _, locale := range []string{"en", "zh-CN"} {
			lm := locales.In(locale)
			tester.SetSize(size.width, size.height)
			tester.SetLocale(locale)
			tester.Frame()
			for _, label := range []string{lm.MonitoringNewPanel(), lm.MonitoringEditPanel(), lm.MonitoringStop()} {
				rect, ok := tester.Find(label)
				if !ok || rect.W <= 0 || rect.H <= 0 {
					t.Fatalf("%dx%d %s: header control %q is missing: %v",
						size.width, size.height, locale, label, tester.Texts())
				}
				if rect.X < 0 || rect.Y < 0 ||
					rect.X+rect.W > float32(size.width) ||
					rect.Y+rect.H > float32(size.height) {
					t.Fatalf("%dx%d %s: header control %q is clipped: %+v",
						size.width, size.height, locale, label, rect)
				}
			}
		}
	}
	tester.SetSize(1100, 720)
	tester.SetLocale("en")
	tester.Frame()

	state.UpdatePanelView(domainpreferences.MonitorViewCharts)
	tester.Frame()
	for _, want := range []string{"Alpha", "Beta", m.MonitoringCpu(), m.MonitoringPartitions(), "1.0 MiB/s"} {
		if !tester.HasText(want) {
			t.Errorf("charts view does not show %q; texts: %v", want, tester.Texts())
		}
	}

	state.OpenDetail("h1")
	tester.Frame()
	if !tester.HasText(m.MonitoringSystem()) || !tester.HasText(m.MonitoringDownload()) {
		t.Errorf("the detail panel is missing; texts: %v", tester.Texts())
	}
	state.CloseDetail()

	state.BeginCreatePanel()
	state.Form().Name = "Staging"
	tester.Frame()
	if !tester.HasText(m.MonitoringSave()) || !tester.HasText(m.MonitoringSelectedCount(0)) {
		t.Errorf("editor missing; texts: %v", tester.Texts())
	}
	state.BeginPickHosts()
	tester.Frame()
	if !tester.HasText("Beta") || !tester.HasText(m.MonitoringDone()) {
		t.Errorf("the picker does not list the Vault Hosts; texts: %v", tester.Texts())
	}
	state.CancelEdit()

	state.RequestDeletePanel()
	tester.Frame()
	if !tester.HasText(m.MonitoringDeleteConfirm("Operations")) {
		t.Errorf("delete asks for no confirmation; texts: %v", tester.Texts())
	}
	state.CancelDeletePanel()

	tester.SetLocale("zh-CN")
	state.UpdatePanelView(domainpreferences.MonitorViewList)
	tester.Frame()
	if !tester.HasText(locales.In("zh-CN").MonitoringStatusLive()) {
		t.Errorf("zh-CN list missing; texts: %v", tester.Texts())
	}
}

// TestStateKeepsAndRendersEveryGPU is the two-GPU view contract: the state
// exposes both devices and the detail panel gives each one its own row.
func TestStateKeepsAndRendersEveryGPU(t *testing.T) {
	now := time.Date(2026, 10, 25, 12, 0, 0, 0, time.UTC)
	hosts := []domainvault.Host{testHost("h1", "Alpha", "alpha.example", "prod", "web")}
	prefs := newFakePrefs(domainpreferences.Monitor{
		Panels: []domainpreferences.MonitorPanel{{
			ID: "ops", Name: "Operations", HostIDs: []string{"h1"},
			View: domainpreferences.MonitorViewList, Interval: 5,
			Range: 30, Sort: domainpreferences.MonitorSortManual,
		}},
	})
	service := newFakeService()
	service.snapshot = liveSnapshot(now, hosts...)
	service.snapshot.Running["ops"] = true
	service.snapshot.StartedAt["ops"] = now.Add(-time.Minute)
	state := service.snapshot.Hosts["h1"]
	state.Sample.GPUs = []domainmonitor.GPU{
		{Utilization: 42, MemUsedMB: 1024, MemTotalMB: 8192, Name: "NVIDIA GeForce RTX 4090"},
		{Utilization: 18, MemUsedMB: 512, MemTotalMB: 40960, Name: "NVIDIA A100-SXM4-40GB"},
	}
	service.snapshot.Hosts["h1"] = state

	monitorState := NewState(service, &fakeHosts{items: hosts}, prefs, nil,
		WithClock(func() time.Time { return now }))
	defer monitorState.Close()
	monitorState.Activate()
	monitorState.Start()
	monitorState.Flush()

	if got := monitorState.HostState("h1").Sample.GPUs; len(got) != 2 {
		t.Fatalf("state kept %d GPUs, want 2: %+v", len(got), got)
	}

	tester := ui.NewTester(View(monitorState), 1100, 720)
	tester.SetLocale("en")
	monitorState.OpenDetail("h1")
	tester.Frame()
	for _, want := range []string{
		"NVIDIA GeForce RTX 4090", "NVIDIA A100-SXM4-40GB", "42.0%", "18.0%",
	} {
		if !tester.HasText(want) {
			t.Errorf("the detail panel does not show %q; texts: %v", want, tester.Texts())
		}
	}
}

func hostIDs(hosts []domainvault.Host) []string {
	out := make([]string, 0, len(hosts))
	for _, host := range hosts {
		out = append(out, string(host.ID))
	}
	return out
}

// TestStateRunsMultiplePanelsConcurrentlyAndKeepsRunningAcrossSwitch proves
// Monitoring follows the original Netcatty runtime model: starting panel A,
// switching to panel B, and starting panel B keeps both running, Stop stops
// only the active panel, Activate does not restart unchanged running panels,
// and StopAll stops every panel.
func TestStateRunsMultiplePanelsConcurrentlyAndKeepsRunningAcrossSwitch(t *testing.T) {
	now := time.Date(2026, 10, 25, 12, 0, 0, 0, time.UTC)
	prefs := newFakePrefs(domainpreferences.Monitor{
		Panels: []domainpreferences.MonitorPanel{
			{
				ID: "ops", Name: "Operations", HostIDs: []string{"h1"},
				View: domainpreferences.MonitorViewList, Interval: 5,
				Range: 15, Sort: domainpreferences.MonitorSortManual,
			},
			{
				ID: "dev", Name: "Staging", HostIDs: []string{"h2"},
				View: domainpreferences.MonitorViewList, Interval: 10,
				Range: 15, Sort: domainpreferences.MonitorSortManual,
			},
		},
	})
	hosts := &fakeHosts{items: []domainvault.Host{
		testHost("h1", "Alpha", "alpha.example", "prod"),
		testHost("h2", "Beta", "beta.example", "dev"),
	}}
	service := newFakeService()
	state := NewState(service, hosts, prefs, nil, WithClock(func() time.Time { return now }))
	defer state.Close()
	state.Activate()

	if state.RunningCount() != 0 {
		t.Fatalf("initial RunningCount = %d, want 0", state.RunningCount())
	}
	state.Start()
	if !state.Running() || state.RunningCount() != 1 {
		t.Fatalf("after starting ops: Running=%v RunningCount=%d, want true/1", state.Running(), state.RunningCount())
	}

	// Switching to dev leaves ops running in the background.
	state.SetPanel("dev")
	if state.Running() {
		t.Fatal("dev reports running before Start")
	}
	if state.RunningCount() != 1 || !state.AnyStarted() {
		t.Fatalf("after switching to dev: RunningCount=%d AnyStarted=%v, want 1/true",
			state.RunningCount(), state.AnyStarted())
	}
	service.mu.Lock()
	stopsAfterSwitch := len(service.stops)
	service.mu.Unlock()
	if stopsAfterSwitch != 0 {
		t.Fatalf("SetPanel stopped a running panel: stops=%v", service.stops)
	}

	// Starting dev runs both concurrently.
	state.Start()
	if !state.Running() || state.RunningCount() != 2 {
		t.Fatalf("after starting dev: Running=%v RunningCount=%d, want true/2", state.Running(), state.RunningCount())
	}

	// Re-entering Monitoring (Activate) without Host/config changes does not
	// restart either running panel.
	service.mu.Lock()
	startsBeforeReactivate := len(service.starts)
	service.mu.Unlock()
	state.Activate()
	service.mu.Lock()
	startsAfterReactivate := len(service.starts)
	service.mu.Unlock()
	if startsAfterReactivate != startsBeforeReactivate {
		t.Fatalf("Activate restarted unchanged running panels: starts %d -> %d",
			startsBeforeReactivate, startsAfterReactivate)
	}

	// Stopping dev leaves ops running.
	state.Stop()
	if state.Running() || state.RunningCount() != 1 || !state.AnyStarted() {
		t.Fatalf("after stopping dev: Running=%v RunningCount=%d AnyStarted=%v, want false/1/true",
			state.Running(), state.RunningCount(), state.AnyStarted())
	}

	// StopAll stops the remaining panel.
	state.StopAll()
	if state.RunningCount() != 0 || state.AnyStarted() {
		t.Fatalf("after StopAll: RunningCount=%d AnyStarted=%v, want 0/false",
			state.RunningCount(), state.AnyStarted())
	}
}

// TestHostListFillsWideWindowAndFitsWithoutUnexpectedOverflow proves the List
// view adapts its columns to the viewport: filling a wide window edge-to-edge
// (instead of stopping at the fixed column sum) and fitting inside a standard
// narrower window without overflowing horizontally.
func TestHostListFillsWideWindowAndFitsWithoutUnexpectedOverflow(t *testing.T) {
	now := time.Date(2026, 10, 25, 12, 0, 0, 0, time.UTC)
	hosts := []domainvault.Host{
		testHost("h1", "Alpha", "alpha.example", "prod", "web"),
	}
	prefs := newFakePrefs(domainpreferences.Monitor{
		Panels: []domainpreferences.MonitorPanel{{
			ID: "ops", Name: "Operations", HostIDs: []string{"h1"},
			View: domainpreferences.MonitorViewList, Interval: 5,
			Range: 30, Sort: domainpreferences.MonitorSortManual,
		}},
	})
	service := newFakeService()
	service.snapshot = liveSnapshot(now, hosts...)
	service.snapshot.Running["ops"] = true
	service.snapshot.StartedAt["ops"] = now.Add(-time.Minute)

	state := NewState(service, &fakeHosts{items: hosts}, prefs, nil,
		WithClock(func() time.Time { return now }))
	defer state.Close()
	state.Activate()
	state.Start()

	m := locales.In("en")
	tester := ui.NewTester(View(state), 2000, 720)
	tester.SetLocale("en")
	tester.Frame()
	tester.Frame()

	// Wide window (2000 DIPs > 1650 DIP default sum): the trailing terminal
	// action must reach near the right edge of the 2000-DIP viewport rather
	// than stopping at ~1610 DIPs.
	wideBtn, ok := tester.Find(m.MonitoringOpenTerminal())
	if !ok || wideBtn.W <= 0 {
		t.Fatalf("wide list lacks terminal button: %v", tester.Texts())
	}
	if wideBtn.X+wideBtn.W < 1900 || wideBtn.X+wideBtn.W > 2000 {
		t.Fatalf("wide list did not fill 2000-DIP viewport: terminal button = %+v", wideBtn)
	}

	// Narrow window (540 DIPs, like a compact desktop pane): rows wrap their
	// columns inside the FillWidth card instead of omitting columns or
	// overflowing horizontally, so every visible column stays inside 0..540.
	tester.SetSize(540, 720)
	tester.Frame()
	tester.Frame()
	narrowBtn, ok := tester.Find(m.MonitoringOpenTerminal())
	if !ok || narrowBtn.W <= 0 {
		t.Fatalf("540-DIP list lacks terminal button: %v", tester.Texts())
	}
	if narrowBtn.X < 440 || narrowBtn.X+narrowBtn.W > 540 {
		t.Fatalf("540-DIP list overflowed or failed to fill viewport: terminal button = %+v", narrowBtn)
	}
	for _, want := range []string{
		"Alpha", m.MonitoringStatusLive(), m.MonitoringLatency(), m.MonitoringTags(),
		m.MonitoringNotes(), m.MonitoringCpu(), m.MonitoringMemory(),
		m.MonitoringPartitions(), m.MonitoringNetwork(), m.MonitoringUpdated(),
	} {
		rect, found := tester.Find(want)
		if !found || rect.W <= 0 {
			t.Fatalf("540-DIP wrapped list omitted %q: %v", want, tester.Texts())
		}
		if rect.X < 0 || rect.X+rect.W > 540.5 {
			t.Fatalf("540-DIP wrapped list clipped %q outside 0..540: %+v", want, rect)
		}
	}
}
