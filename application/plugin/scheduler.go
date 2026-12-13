package plugin

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
	"sync"
	"time"

	domainplugin "github.com/mslxl/natcatty/domain/plugin"
)

// The scheduler is host-initiated. A plugin registers one declared command
// plus an opaque payload and an interval; the host dispatches the reserved
// schedule payload while the app runs. The host assigns no product meaning to
// the payload, persists it byte-for-byte, and never records it in audit. Jobs
// belong to their plugin: register, cancel, and list operate only on the
// caller's own jobs.

// SchedulerStore persists one plugin's jobs. A nil store keeps jobs for the
// life of the process.
type SchedulerStore interface {
	Load(ctx context.Context, pluginID string) ([]domainplugin.ScheduledJob, error)
	Save(ctx context.Context, pluginID string, jobs []domainplugin.ScheduledJob) error
}

// SchedulerJobDeleter removes one plugin's persisted jobs. An uninstall
// forgets every job even when the store cannot delete yet; the next install
// with a fresh id does not inherit them.
type SchedulerJobDeleter interface {
	Delete(ctx context.Context, pluginID string) error
}

// SchedulerDeps wires the store, clock, dispatch, and plugin liveness.
type SchedulerDeps struct {
	Store SchedulerStore
	Audit AuditSink
	Now   func() time.Time
	// Dispatch runs one reserved payload on a live plugin fiber.
	Dispatch func(ctx context.Context, ref PluginRef, payload string) error
	// Resolve returns the live active fiber for a plugin id. A disabled or
	// unloaded plugin resolves false and its jobs do not run.
	Resolve func(pluginID string) (PluginRef, bool)
	// ValidateTarget proves a target id is one of the plugin's own declared
	// contributions. The service layer supplies it so a job can never name a
	// host command, another plugin's View, or an arbitrary string.
	ValidateTarget func(ctx context.Context, ref PluginRef, targetKind, target string) error
	// RunView opens or focuses one declared View for a view-target job. The
	// opaque payload is handed to the View as restore data; the host assigns no
	// meaning to it.
	RunView func(ctx context.Context, ref PluginRef, viewID, payload string) error
	// Allowed reports whether a plugin still holds the scheduler capability.
	// A revoked grant stops future runs without deleting the schedule.
	Allowed func(ref PluginRef) bool
	Limits  ServiceLimits
	// TickInterval is the cadence of the background loop and the grace within
	// which the newest due occurrence counts as on time rather than missed.
	TickInterval time.Duration
}

// Scheduler owns every plugin's timer jobs. It is safe for concurrent use.
type Scheduler struct {
	store          SchedulerStore
	audit          AuditSink
	now            func() time.Time
	dispatch       func(context.Context, PluginRef, string) error
	resolve        func(string) (PluginRef, bool)
	validateTarget func(context.Context, PluginRef, string, string) error
	runView        func(context.Context, PluginRef, string, string) error
	allowed        func(PluginRef) bool
	limits         ServiceLimits
	tick           time.Duration

	// tickMu serializes registration, cancellation, and one tick's
	// read-modify-write of a plugin's job list.
	tickMu sync.Mutex
	mu     sync.Mutex
	jobs   map[string][]domainplugin.ScheduledJob
	loaded map[string]bool
	stop   context.CancelFunc
	done   chan struct{}
}

// NewScheduler returns a scheduler over the supplied ports.
func NewScheduler(deps SchedulerDeps) *Scheduler {
	now := deps.Now
	if now == nil {
		now = time.Now
	}
	audit := deps.Audit
	if audit == nil {
		audit = NopAudit{}
	}
	limits := deps.Limits.normalize()
	tick := deps.TickInterval
	if tick <= 0 {
		tick = limits.SchedulerMinInterval
	}
	return &Scheduler{
		store:          deps.Store,
		audit:          audit,
		now:            now,
		dispatch:       deps.Dispatch,
		resolve:        deps.Resolve,
		validateTarget: deps.ValidateTarget,
		runView:        deps.RunView,
		allowed:        deps.Allowed,
		limits:         limits,
		tick:           tick,
		jobs:           make(map[string][]domainplugin.ScheduledJob),
		loaded:         make(map[string]bool),
	}
}

// Load reads one plugin's persisted jobs once. A nil store leaves the in-memory
// set unchanged, so a host without persistence still runs jobs it registered.
func (s *Scheduler) Load(ctx context.Context, pluginID string) error {
	if s == nil || pluginID == "" {
		return nil
	}
	s.mu.Lock()
	if s.loaded[pluginID] || s.store == nil {
		s.loaded[pluginID] = true
		s.mu.Unlock()
		return nil
	}
	s.mu.Unlock()
	jobs, err := s.store.Load(ctx, pluginID)
	if err != nil {
		return err
	}
	s.mu.Lock()
	if !s.loaded[pluginID] {
		s.jobs[pluginID] = jobs
		s.loaded[pluginID] = true
	}
	s.mu.Unlock()
	return nil
}

// Start loads every supplied plugin and begins the background loop. It is
// idempotent; Stop ends the loop.
func (s *Scheduler) Start(ctx context.Context, pluginIDs []string) {
	if s == nil {
		return
	}
	for _, id := range pluginIDs {
		_ = s.Load(ctx, id)
	}
	s.mu.Lock()
	if s.stop != nil {
		s.mu.Unlock()
		return
	}
	loopCtx, cancel := context.WithCancel(ctx)
	s.stop = cancel
	s.done = make(chan struct{})
	done := s.done
	s.mu.Unlock()
	go func() {
		defer close(done)
		ticker := time.NewTicker(s.tick)
		defer ticker.Stop()
		for {
			select {
			case <-loopCtx.Done():
				return
			case <-ticker.C:
				s.Tick(loopCtx)
			}
		}
	}()
}

// Stop ends the background loop.
func (s *Scheduler) Stop() {
	if s == nil {
		return
	}
	s.mu.Lock()
	cancel := s.stop
	done := s.done
	s.stop = nil
	s.done = nil
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}

// Register adds one command-target job for the calling plugin.
func (s *Scheduler) Register(ctx context.Context, ref PluginRef, command, payload string,
	interval time.Duration, start time.Time, missedRun string) (domainplugin.ScheduledJob, error) {
	return s.RegisterTarget(ctx, ref, domainplugin.ScheduleTargetCommand, command,
		payload, interval, start, missedRun)
}

// RegisterTarget adds one job whose target is a declared command or View of
// the calling plugin. A view target is validated against the plugin's own
// contributions and run by opening or focusing that View with the opaque
// payload as data.
func (s *Scheduler) RegisterTarget(ctx context.Context, ref PluginRef,
	targetKind, target, payload string, interval time.Duration, start time.Time,
	missedRun string) (domainplugin.ScheduledJob, error) {
	if s == nil {
		return domainplugin.ScheduledJob{}, ErrServiceUnavailable
	}
	targetKind = strings.TrimSpace(targetKind)
	if targetKind == "" {
		targetKind = domainplugin.ScheduleTargetCommand
	}
	target = strings.TrimSpace(target)
	s.tickMu.Lock()
	defer s.tickMu.Unlock()
	if ref.ID == "" || !domainplugin.ValidScheduleTargetKind(targetKind) {
		return domainplugin.ScheduledJob{}, workspaceInvalid("target kind must be command or view")
	}
	if target == "" {
		return domainplugin.ScheduledJob{}, workspaceInvalid("target must be a declared contribution id")
	}
	if targetKind == domainplugin.ScheduleTargetCommand &&
		!domainplugin.ValidScheduleCommand(target) {
		return domainplugin.ScheduledJob{}, workspaceInvalid("command must be a declared command id")
	}
	if targetKind == domainplugin.ScheduleTargetView {
		if s.runView == nil {
			return domainplugin.ScheduledJob{}, workspaceInvalid("view targets are not supported by this host")
		}
		if s.validateTarget != nil {
			if err := s.validateTarget(ctx, ref, targetKind, target); err != nil {
				return domainplugin.ScheduledJob{}, workspaceInvalid("%v", err)
			}
		}
	} else if s.validateTarget != nil {
		if err := s.validateTarget(ctx, ref, targetKind, target); err != nil {
			return domainplugin.ScheduledJob{}, workspaceInvalid("%v", err)
		}
	}
	if len(payload) > s.limits.SchedulerPayloadBytes {
		return domainplugin.ScheduledJob{}, workspaceLimit("payload must not exceed %d bytes",
			s.limits.SchedulerPayloadBytes)
	}
	if interval < s.limits.SchedulerMinInterval {
		return domainplugin.ScheduledJob{}, workspaceInvalid("interval must be at least %s",
			s.limits.SchedulerMinInterval)
	}
	if missedRun == "" {
		missedRun = domainplugin.MissedRunSkip
	}
	if !domainplugin.ValidMissedRunPolicy(missedRun) {
		return domainplugin.ScheduledJob{}, workspaceInvalid("missed-run policy must be skip, run-once, or catch-up")
	}
	if err := s.Load(ctx, ref.ID); err != nil {
		return domainplugin.ScheduledJob{}, err
	}
	now := s.now().UTC()
	if start.IsZero() {
		start = now.Add(interval)
	}
	token, err := newScheduleID()
	if err != nil {
		return domainplugin.ScheduledJob{}, err
	}
	job := domainplugin.ScheduledJob{
		ID:         token,
		PluginID:   ref.ID,
		TargetKind: targetKind,
		Command:    target,
		Payload:    payload,
		IntervalMS: interval.Milliseconds(),
		MissedRun:  missedRun,
		NextRun:    start.UTC(),
		CreatedAt:  now,
	}
	s.mu.Lock()
	jobs := s.jobs[ref.ID]
	if len(jobs) >= s.limits.SchedulerJobs {
		s.mu.Unlock()
		return domainplugin.ScheduledJob{}, workspaceLimit("scheduler job quota of %d reached",
			s.limits.SchedulerJobs)
	}
	jobs = append(jobs, job)
	s.jobs[ref.ID] = jobs
	s.mu.Unlock()
	if err := s.save(ctx, ref.ID); err != nil {
		s.mu.Lock()
		s.jobs[ref.ID] = withoutJob(s.jobs[ref.ID], job.ID)
		s.mu.Unlock()
		return domainplugin.ScheduledJob{}, err
	}
	s.record(ref.ID, "register", ServiceCodeOK)
	return job, nil
}

// Cancel removes one job owned by pluginID.
func (s *Scheduler) Cancel(ctx context.Context, pluginID, jobID string) error {
	if s == nil {
		return ErrServiceUnavailable
	}
	s.tickMu.Lock()
	defer s.tickMu.Unlock()
	if err := s.Load(ctx, pluginID); err != nil {
		return err
	}
	s.mu.Lock()
	jobs := s.jobs[pluginID]
	found := false
	for _, job := range jobs {
		if job.ID == jobID {
			found = true
			break
		}
	}
	if found {
		s.jobs[pluginID] = withoutJob(jobs, jobID)
	}
	s.mu.Unlock()
	if !found {
		return workspaceNotFound("scheduler job %q does not exist", jobID)
	}
	if err := s.save(ctx, pluginID); err != nil {
		return err
	}
	s.record(pluginID, "cancel", ServiceCodeOK)
	return nil
}

// Forget drops one plugin's jobs and removes its persisted job file. An
// uninstall calls it so a reinstall never inherits another install's timers.
func (s *Scheduler) Forget(ctx context.Context, pluginID string) error {
	if s == nil || pluginID == "" {
		return nil
	}
	s.tickMu.Lock()
	defer s.tickMu.Unlock()
	s.mu.Lock()
	delete(s.jobs, pluginID)
	delete(s.loaded, pluginID)
	s.mu.Unlock()
	deleter, ok := s.store.(SchedulerJobDeleter)
	if !ok {
		return nil
	}
	if err := deleter.Delete(ctx, pluginID); err != nil {
		return err
	}
	return nil
}

// List returns one plugin's jobs in registration order.
func (s *Scheduler) List(ctx context.Context, pluginID string) ([]domainplugin.ScheduledJob, error) {
	if s == nil {
		return nil, ErrServiceUnavailable
	}
	if err := s.Load(ctx, pluginID); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]domainplugin.ScheduledJob(nil), s.jobs[pluginID]...), nil
}

// Tick advances every job whose next occurrence is due. It is the deterministic
// seam tests drive without the background loop.
func (s *Scheduler) Tick(ctx context.Context) {
	if s == nil {
		return
	}
	s.mu.Lock()
	pluginIDs := make([]string, 0, len(s.jobs))
	for pluginID := range s.jobs {
		pluginIDs = append(pluginIDs, pluginID)
	}
	s.mu.Unlock()
	for _, pluginID := range pluginIDs {
		if err := s.Load(ctx, pluginID); err != nil {
			continue
		}
		s.tickPlugin(ctx, pluginID)
	}
}

func (s *Scheduler) tickPlugin(ctx context.Context, pluginID string) {
	s.tickMu.Lock()
	defer s.tickMu.Unlock()
	ref, runnable := s.resolvePlugin(pluginID)
	now := s.now().UTC()
	s.mu.Lock()
	jobs := append([]domainplugin.ScheduledJob(nil), s.jobs[pluginID]...)
	s.mu.Unlock()
	changed := false
	for index := range jobs {
		job := &jobs[index]
		interval := time.Duration(job.IntervalMS) * time.Millisecond
		if job.NextRun.IsZero() || interval <= 0 || now.Before(job.NextRun) {
			continue
		}
		runs := dueRuns(job, now, interval, s.tick, s.limits.SchedulerCatchUpLimit)
		job.NextRun = firstFutureOccurrence(job.NextRun, interval, now)
		changed = true
		if !runnable {
			// A disabled or unloaded plugin runs no jobs. Its schedule still
			// advances so a later enable does not replay a flood.
			continue
		}
		if s.allowed != nil && !s.allowed(ref) {
			// A revoked scheduler capability stops future runs without
			// deleting the schedule. Re-granting resumes the cadence.
			for run := 0; run < runs; run++ {
				s.record(pluginID, "run", ServiceCodeDenied)
			}
			continue
		}
		targetKind := jobTargetKind(job)
		if targetKind == domainplugin.ScheduleTargetView {
			if s.runView == nil {
				s.record(pluginID, "run", ServiceCodeFault)
				continue
			}
			for run := 0; run < runs; run++ {
				result := ServiceCodeOK
				if err := s.runView(ctx, ref, job.Command, job.Payload); err != nil {
					result = ServiceCodeFault
				}
				s.record(pluginID, "run", result)
			}
			continue
		}
		if s.dispatch == nil {
			s.record(pluginID, "run", ServiceCodeFault)
			continue
		}
		payload := domainplugin.EncodeScheduleJobCommand(domainplugin.ScheduleJobCommand{
			JobID: job.ID, Command: job.Command, Payload: job.Payload,
		})
		for run := 0; run < runs; run++ {
			err := s.dispatch(ctx, ref, payload)
			result := ServiceCodeOK
			if err != nil {
				result = ServiceCodeFault
			}
			s.record(pluginID, "run", result)
		}
	}
	if changed {
		s.mu.Lock()
		s.jobs[pluginID] = jobs
		s.mu.Unlock()
		_ = s.save(ctx, pluginID)
	}
}

// jobTargetKind returns the effective target kind. Legacy jobs without a
// stored kind are command jobs.
func jobTargetKind(job *domainplugin.ScheduledJob) string {
	if job == nil || job.TargetKind == "" {
		return domainplugin.ScheduleTargetCommand
	}
	return job.TargetKind
}

// dueRuns returns how many dispatches one due job performs now: one for the
// newest occurrence when it is within the tick grace, plus the missed-run
// policy's allowance for older occurrences.
func dueRuns(job *domainplugin.ScheduledJob, now time.Time,
	interval, grace time.Duration, catchUpLimit int) int {
	elapsed := now.Sub(job.NextRun)
	count := int(elapsed/interval) + 1
	latest := job.NextRun.Add(time.Duration(count-1) * interval)
	onTime := now.Sub(latest) <= grace
	missed := count
	if onTime {
		missed = count - 1
	}
	switch job.MissedRun {
	case domainplugin.MissedRunSkip:
		if onTime {
			return 1
		}
		return 0
	case domainplugin.MissedRunOnce:
		if onTime && missed == 0 {
			return 1
		}
		return 1
	case domainplugin.MissedRunCatchUp:
		runs := 1
		if !onTime {
			runs = 0
		}
		runs += missed
		if runs > catchUpLimit {
			runs = catchUpLimit
		}
		if runs < 0 {
			runs = 0
		}
		return runs
	default:
		return 1
	}
}

// firstFutureOccurrence returns the first scheduled time strictly after now.
// The occurrence at now has just been dispatched, so it is not a future one.
func firstFutureOccurrence(next time.Time, interval time.Duration, now time.Time) time.Time {
	if now.Before(next) {
		return next
	}
	steps := now.Sub(next)/interval + 1
	return next.Add(steps * interval)
}

func (s *Scheduler) resolvePlugin(pluginID string) (PluginRef, bool) {
	if s.resolve == nil {
		return PluginRef{}, false
	}
	return s.resolve(pluginID)
}

func (s *Scheduler) save(ctx context.Context, pluginID string) error {
	if s.store == nil {
		return nil
	}
	s.mu.Lock()
	jobs := append([]domainplugin.ScheduledJob(nil), s.jobs[pluginID]...)
	s.mu.Unlock()
	return s.store.Save(ctx, pluginID, jobs)
}

func (s *Scheduler) record(pluginID, action, result string) {
	if s.audit == nil {
		return
	}
	s.audit.Record(domainplugin.AuditEvent{
		Time:     s.now().UTC(),
		Event:    domainplugin.AuditSchedule,
		PluginID: pluginID,
		Reason:   domainplugin.ServiceAuditReason(ServiceScheduler, action, result),
	})
}

// schedulerError converts a scheduler validation or store failure into a typed
// service error. The scheduler has no permission of its own: every operation
// is confined to the calling plugin's own jobs.
func schedulerError(method string, err error) error {
	if err == nil {
		return nil
	}
	return serviceError(ServiceScheduler, method, "", domainplugin.Scope{}, err)
}

// SchedulerRegister registers one command-target job for the calling plugin.
func (s *ServiceSession) SchedulerRegister(ctx context.Context, command, payload string,
	interval time.Duration, start time.Time, missedRun string) (domainplugin.ScheduledJob, error) {
	return s.SchedulerRegisterTarget(ctx, domainplugin.ScheduleTargetCommand, command,
		payload, interval, start, missedRun)
}

// SchedulerAuthorize is the pre-authorization method for scheduler.jobs. It
// validates nothing about a particular job, shows the host-rendered consent
// with the plugin, schedule, target, and payload size, and adds a grant. It
// never registers a job; registration is a separate data path that fails with
// consent-required until a covering grant exists.
func (s *ServiceSession) SchedulerAuthorize(ctx context.Context,
	targetKind, target, payload string, interval time.Duration) (domainplugin.PermissionGrant, error) {
	if s == nil || s.host == nil || s.host.scheduler == nil {
		return domainplugin.PermissionGrant{}, schedulerError("authorize",
			&workspaceFailure{Code: ServiceCodeFault,
				Problem: "scheduler is not configured", Cause: ErrServiceUnavailable})
	}
	kind := strings.TrimSpace(targetKind)
	if kind == "" {
		kind = domainplugin.ScheduleTargetCommand
	}
	return s.authorizeGrant(ctx, ServiceScheduler, "authorize",
		domainplugin.PermissionSchedulerJobs, domainplugin.Scope{},
		domainplugin.GrantOriginConsent, domainplugin.ConsentRiskSchedule,
		"scheduler.authorize",
		schedulerConsentDetails(kind, target, payload, interval)...)
}

// SchedulerRegisterTarget registers one job for the calling plugin. It never
// prompts: without a covering scheduler.jobs grant the data path returns
// consent-required and the guest calls SchedulerAuthorize first.
func (s *ServiceSession) SchedulerRegisterTarget(ctx context.Context,
	targetKind, target, payload string, interval time.Duration, start time.Time,
	missedRun string) (domainplugin.ScheduledJob, error) {
	if s == nil || s.host == nil || s.host.scheduler == nil {
		return domainplugin.ScheduledJob{}, schedulerError("register",
			&workspaceFailure{Code: ServiceCodeFault,
				Problem: "scheduler is not configured", Cause: ErrServiceUnavailable})
	}
	if _, err := s.requireScope(ServiceScheduler, "register",
		domainplugin.PermissionSchedulerJobs, domainplugin.Scope{}); err != nil {
		return domainplugin.ScheduledJob{}, err
	}
	kind := strings.TrimSpace(targetKind)
	if kind == "" {
		kind = domainplugin.ScheduleTargetCommand
	}
	job, err := s.host.scheduler.RegisterTarget(ctx, s.ref, kind, target, payload,
		interval, start, missedRun)
	if err != nil {
		return domainplugin.ScheduledJob{}, schedulerError("register", err)
	}
	return job, nil
}

// schedulerConsentDetails renders the host consent rows for one scheduler
// grant request. The payload itself is represented by its size; consent may
// show schedule, target, and size, and audit never records payload data.
func schedulerConsentDetails(kind, target, payload string,
	interval time.Duration) []domainplugin.ConsentDetail {
	return []domainplugin.ConsentDetail{
		{Name: "Schedule", Value: "every " + interval.String()},
		{Name: "Target", Value: kind + " " + strings.TrimSpace(target)},
		{Name: "Payload", Value: fmt.Sprintf("%d bytes", len(payload))},
		{Name: "Payload handling", Value: "stored opaquely, never written to audit"},
	}
}

// SchedulerList returns the calling plugin's own jobs.
func (s *ServiceSession) SchedulerList(ctx context.Context) ([]domainplugin.ScheduledJob, error) {
	if s == nil || s.host == nil || s.host.scheduler == nil {
		return nil, schedulerError("list",
			&workspaceFailure{Code: ServiceCodeFault,
				Problem: "scheduler is not configured", Cause: ErrServiceUnavailable})
	}
	jobs, err := s.host.scheduler.List(ctx, s.ref.ID)
	if err != nil {
		return nil, schedulerError("list", err)
	}
	return jobs, nil
}

// SchedulerCancel removes one of the calling plugin's own jobs.
func (s *ServiceSession) SchedulerCancel(ctx context.Context, jobID string) error {
	if s == nil || s.host == nil || s.host.scheduler == nil {
		return schedulerError("cancel",
			&workspaceFailure{Code: ServiceCodeFault,
				Problem: "scheduler is not configured", Cause: ErrServiceUnavailable})
	}
	if err := s.host.scheduler.Cancel(ctx, s.ref.ID, jobID); err != nil {
		return schedulerError("cancel", err)
	}
	return nil
}

func withoutJob(jobs []domainplugin.ScheduledJob, jobID string) []domainplugin.ScheduledJob {
	out := jobs[:0]
	for _, job := range jobs {
		if job.ID != jobID {
			out = append(out, job)
		}
	}
	return out
}

func newScheduleID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return "job-" + hex.EncodeToString(raw[:]), nil
}
