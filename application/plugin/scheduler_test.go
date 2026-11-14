package plugin_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	appplugin "github.com/mslxl/natcatty/application/plugin"
	domainplugin "github.com/mslxl/natcatty/domain/plugin"
)

type schedulerStoreStub struct {
	mu      sync.Mutex
	jobs    map[string][]domainplugin.ScheduledJob
	saves   int
	deleted []string
}

func newSchedulerStoreStub() *schedulerStoreStub {
	return &schedulerStoreStub{jobs: make(map[string][]domainplugin.ScheduledJob)}
}

func (s *schedulerStoreStub) Load(_ context.Context,
	pluginID string) ([]domainplugin.ScheduledJob, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]domainplugin.ScheduledJob(nil), s.jobs[pluginID]...), nil
}

func (s *schedulerStoreStub) Save(_ context.Context, pluginID string,
	jobs []domainplugin.ScheduledJob) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.jobs[pluginID] = append([]domainplugin.ScheduledJob(nil), jobs...)
	s.saves++
	return nil
}

func (s *schedulerStoreStub) saveCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saves
}

func (s *schedulerStoreStub) Delete(_ context.Context, pluginID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.jobs, pluginID)
	s.deleted = append(s.deleted, pluginID)
	return nil
}

func (s *schedulerStoreStub) deletedIDs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.deleted...)
}

type schedulerHarness struct {
	scheduler *appplugin.Scheduler
	store     *schedulerStoreStub
	audit     *recordingAudit
	ref       appplugin.PluginRef

	mu          sync.Mutex
	now         time.Time
	resolve     bool
	dispatches  []domainplugin.ScheduleJobCommand
	dispatchErr error
}

func schedulerTestLimits() appplugin.ServiceLimits {
	limits := appplugin.DefaultServiceLimits()
	limits.SchedulerJobs = 4
	limits.SchedulerPayloadBytes = 256
	limits.SchedulerMinInterval = time.Minute
	limits.SchedulerCatchUpLimit = 8
	return limits
}

func newSchedulerHarness(t *testing.T, limits appplugin.ServiceLimits) *schedulerHarness {
	t.Helper()
	harness := &schedulerHarness{
		store:   newSchedulerStoreStub(),
		audit:   &recordingAudit{},
		ref:     appplugin.PluginRef{ID: "acme.services", Name: "Acme Services", Version: "1.0.0", Source: domainplugin.SourceLocalFile},
		now:     time.Date(2026, 11, 12, 9, 0, 0, 0, time.UTC),
		resolve: true,
	}
	harness.scheduler = harness.newScheduler(limits)
	return harness
}

func (h *schedulerHarness) newScheduler(limits appplugin.ServiceLimits) *appplugin.Scheduler {
	return appplugin.NewScheduler(appplugin.SchedulerDeps{
		Store: h.store,
		Audit: h.audit,
		Now:   func() time.Time { return h.currentTime() },
		Dispatch: func(_ context.Context, ref appplugin.PluginRef, payload string) error {
			request, ok := domainplugin.ParseScheduleJobCommand(payload)
			if !ok {
				return errors.New("scheduler dispatch payload is malformed")
			}
			if ref.ID != h.ref.ID {
				return errors.New("scheduler dispatched to the wrong plugin")
			}
			h.mu.Lock()
			h.dispatches = append(h.dispatches, request)
			err := h.dispatchErr
			h.mu.Unlock()
			return err
		},
		Resolve: func(pluginID string) (appplugin.PluginRef, bool) {
			h.mu.Lock()
			defer h.mu.Unlock()
			if !h.resolve || pluginID != h.ref.ID {
				return appplugin.PluginRef{}, false
			}
			return h.ref, true
		},
		Limits:       limits,
		TickInterval: time.Second,
	})
}

func (h *schedulerHarness) currentTime() time.Time {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.now
}

func (h *schedulerHarness) advance(delta time.Duration) {
	h.mu.Lock()
	h.now = h.now.Add(delta)
	h.mu.Unlock()
}

func (h *schedulerHarness) setResolve(value bool) {
	h.mu.Lock()
	h.resolve = value
	h.mu.Unlock()
}

func (h *schedulerHarness) takeDispatches() []domainplugin.ScheduleJobCommand {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := append([]domainplugin.ScheduleJobCommand(nil), h.dispatches...)
	h.dispatches = nil
	return out
}

func (h *schedulerHarness) dispatchCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.dispatches)
}

func (h *schedulerHarness) tick(t *testing.T) {
	t.Helper()
	h.scheduler.Tick(context.Background())
}

func TestSchedulerDispatchesOnScheduleAndCancels(t *testing.T) {
	harness := newSchedulerHarness(t, schedulerTestLimits())
	const payload = "opaque payload: \"quoted\" \n unicode-α"
	job, err := harness.scheduler.Register(context.Background(), harness.ref,
		"refresh", payload, time.Minute, harness.currentTime(), domainplugin.MissedRunSkip)
	if err != nil {
		t.Fatalf("Register: %v", err)
	}
	if job.ID == "" || job.Payload != payload || job.NextRun.IsZero() {
		t.Fatalf("registered job = %+v", job)
	}

	harness.tick(t)
	dispatches := harness.takeDispatches()
	if len(dispatches) != 1 {
		t.Fatalf("first tick dispatches = %d, want 1", len(dispatches))
	}
	first := dispatches[0]
	if first.JobID != job.ID || first.Command != "refresh" || first.Payload != payload ||
		first.Kind != domainplugin.ScheduleJobKind {
		t.Fatalf("dispatch = %+v", first)
	}

	harness.advance(30 * time.Second)
	harness.tick(t)
	if got := harness.dispatchCount(); got != 0 {
		t.Fatalf("early tick dispatches = %d, want 0", got)
	}
	harness.advance(30 * time.Second)
	harness.tick(t)
	if got := len(harness.takeDispatches()); got != 1 {
		t.Fatalf("on-schedule tick dispatches = %d, want 1", got)
	}

	if err := harness.scheduler.Cancel(context.Background(), harness.ref.ID, job.ID); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	harness.advance(5 * time.Minute)
	harness.tick(t)
	if got := harness.dispatchCount(); got != 0 {
		t.Fatalf("cancelled job dispatches = %d, want 0", got)
	}
	jobs, err := harness.scheduler.List(context.Background(), harness.ref.ID)
	if err != nil || len(jobs) != 0 {
		t.Fatalf("List after cancel = %+v, %v", jobs, err)
	}
	if err := harness.scheduler.Cancel(context.Background(), harness.ref.ID, job.ID); err == nil {
		t.Fatal("cancelling a missing job succeeded")
	}

	harness.audit.mu.Lock()
	defer harness.audit.mu.Unlock()
	found := map[string]bool{}
	var auditText strings.Builder
	for _, event := range harness.audit.events {
		if event.Event != domainplugin.AuditSchedule {
			continue
		}
		found[event.Reason] = true
		encoded, _ := json.Marshal(event)
		auditText.Write(encoded)
	}
	for _, reason := range []string{
		"scheduler.register:ok", "scheduler.run:ok", "scheduler.cancel:ok",
	} {
		if !found[reason] {
			t.Fatalf("missing schedule audit %q in %v", reason, found)
		}
	}
	if strings.Contains(auditText.String(), payload) {
		t.Fatalf("scheduler audit leaked the opaque payload: %s", auditText.String())
	}
}

func TestSchedulerRecordsRunFailureWithoutPayload(t *testing.T) {
	harness := newSchedulerHarness(t, schedulerTestLimits())
	harness.mu.Lock()
	harness.dispatchErr = errors.New("fiber is gone")
	harness.mu.Unlock()
	const payload = "opaque failure payload"
	if _, err := harness.scheduler.Register(context.Background(), harness.ref,
		"refresh", payload, time.Minute, harness.currentTime(), domainplugin.MissedRunSkip); err != nil {
		t.Fatalf("Register: %v", err)
	}
	harness.advance(time.Minute)
	harness.tick(t)

	harness.audit.mu.Lock()
	defer harness.audit.mu.Unlock()
	var auditText strings.Builder
	failed := false
	for _, event := range harness.audit.events {
		if event.Event != domainplugin.AuditSchedule {
			continue
		}
		encoded, _ := json.Marshal(event)
		auditText.Write(encoded)
		if event.Reason == "scheduler.run:fault" {
			failed = true
		}
	}
	if !failed {
		t.Fatalf("missing scheduler.run:fault audit in %s", auditText.String())
	}
	if strings.Contains(auditText.String(), payload) {
		t.Fatalf("scheduler audit leaked the opaque payload: %s", auditText.String())
	}
}

func TestSchedulerMissedRunPolicies(t *testing.T) {
	tests := []struct {
		policy string
		want   int
	}{
		{domainplugin.MissedRunSkip, 0},
		{domainplugin.MissedRunOnce, 1},
		{domainplugin.MissedRunCatchUp, 6},
	}
	for _, test := range tests {
		t.Run(test.policy, func(t *testing.T) {
			harness := newSchedulerHarness(t, schedulerTestLimits())
			start := harness.currentTime()
			job, err := harness.scheduler.Register(context.Background(), harness.ref,
				"refresh", "payload", time.Minute, start, test.policy)
			if err != nil {
				t.Fatalf("Register: %v", err)
			}
			// Five missed occurrences plus the one due at the fifth minute,
			// which is now outside the one-second tick grace.
			harness.advance(5*time.Minute + 2*time.Second)
			harness.tick(t)
			if got := len(harness.takeDispatches()); got != test.want {
				t.Fatalf("missed-run %s dispatches = %d, want %d", test.policy, got, test.want)
			}
			jobs, err := harness.scheduler.List(context.Background(), harness.ref.ID)
			if err != nil || len(jobs) != 1 {
				t.Fatalf("List = %+v, %v", jobs, err)
			}
			if wantNext := start.Add(6 * time.Minute); !jobs[0].NextRun.Equal(wantNext) {
				t.Fatalf("next run = %s, want %s", jobs[0].NextRun, wantNext)
			}
			if jobs[0].MissedRun != test.policy || jobs[0].ID != job.ID {
				t.Fatalf("job after tick = %+v", jobs[0])
			}
			// The next occurrence is on time and runs exactly once.
			harness.advance(58 * time.Second)
			harness.tick(t)
			if got := len(harness.takeDispatches()); got != 1 {
				t.Fatalf("next on-time tick dispatches = %d, want 1", got)
			}
		})
	}
}

// TestSchedulerPayloadAtLimitAndClockCorrections covers the exact payload
// boundary and a wall clock that moves backward and then forward. A backward
// jump must not run or re-anchor a job; the first forward tick inside the grace
// window runs it once with the opaque payload intact.
func TestSchedulerPayloadAtLimitAndClockCorrections(t *testing.T) {
	limits := schedulerTestLimits()
	harness := newSchedulerHarness(t, limits)
	ctx := context.Background()
	atLimit := strings.Repeat("x", limits.SchedulerPayloadBytes)
	start := harness.currentTime().Add(time.Minute)
	job, err := harness.scheduler.Register(ctx, harness.ref, "refresh", atLimit,
		time.Minute, start, domainplugin.MissedRunSkip)
	if err != nil {
		t.Fatalf("Register at the payload limit: %v", err)
	}
	if _, err := harness.scheduler.Register(ctx, harness.ref, "refresh",
		atLimit+"x", time.Minute, start, domainplugin.MissedRunSkip); err == nil ||
		!strings.Contains(err.Error(), "payload") {
		t.Fatalf("payload one byte over the limit error = %v", err)
	}

	// Moving backward: no dispatch, and NextRun is not re-anchored.
	harness.advance(-10 * time.Minute)
	harness.tick(t)
	if got := harness.dispatchCount(); got != 0 {
		t.Fatalf("backward clock dispatches = %d, want 0", got)
	}
	jobs, err := harness.scheduler.List(ctx, harness.ref.ID)
	if err != nil || len(jobs) != 1 || !jobs[0].NextRun.Equal(start) {
		t.Fatalf("backward clock jobs = %+v, %v", jobs, err)
	}

	// Moving forward to 500ms after the due time (inside the tick grace): one
	// dispatch carrying exactly the limit-sized payload.
	harness.advance(11*time.Minute + 500*time.Millisecond)
	harness.tick(t)
	dispatches := harness.takeDispatches()
	if len(dispatches) != 1 {
		t.Fatalf("forward clock dispatches = %d, want 1", len(dispatches))
	}
	if dispatches[0].JobID != job.ID || dispatches[0].Command != "refresh" ||
		dispatches[0].Payload != atLimit {
		t.Fatalf("forward dispatch = %+v", dispatches[0])
	}
	jobs, err = harness.scheduler.List(ctx, harness.ref.ID)
	if err != nil || len(jobs) != 1 || !jobs[0].NextRun.Equal(start.Add(time.Minute)) {
		t.Fatalf("forward clock next run = %+v, %v", jobs, err)
	}
}

// TestSchedulerForgetPurgesJobsAndReinstallStartsClean covers the uninstall
// purge seam: Forget drops memory, the loaded marker, and the persisted file,
// so a reinstall cannot inherit a previous install's timers or quota.
func TestSchedulerForgetPurgesJobsAndReinstallStartsClean(t *testing.T) {
	limits := schedulerTestLimits()
	limits.SchedulerJobs = 1
	harness := newSchedulerHarness(t, limits)
	ctx := context.Background()
	first, err := harness.scheduler.Register(ctx, harness.ref, "refresh", "payload",
		time.Minute, harness.currentTime().Add(time.Minute), domainplugin.MissedRunSkip)
	if err != nil {
		t.Fatalf("Register: %v", err)
	}
	if err := harness.scheduler.Forget(ctx, harness.ref.ID); err != nil {
		t.Fatalf("Forget: %v", err)
	}
	if deleted := harness.store.deletedIDs(); len(deleted) != 1 ||
		deleted[0] != harness.ref.ID {
		t.Fatalf("deleted stores = %+v, want %s", deleted, harness.ref.ID)
	}
	jobs, err := harness.scheduler.List(ctx, harness.ref.ID)
	if err != nil || len(jobs) != 0 {
		t.Fatalf("List after Forget = %+v, %v", jobs, err)
	}
	// A fresh Load must not resurrect the purged jobs from the store or from
	// the scheduler's own loaded marker.
	if err := harness.scheduler.Load(ctx, harness.ref.ID); err != nil {
		t.Fatalf("Load after Forget: %v", err)
	}
	if jobs, err = harness.scheduler.List(ctx, harness.ref.ID); err != nil || len(jobs) != 0 {
		t.Fatalf("reloaded jobs after Forget = %+v, %v", jobs, err)
	}
	second, err := harness.scheduler.Register(ctx, harness.ref, "refresh", "new",
		time.Minute, harness.currentTime().Add(time.Minute), domainplugin.MissedRunSkip)
	if err != nil {
		t.Fatalf("Register after Forget: %v", err)
	}
	if second.ID == "" || second.ID == first.ID {
		t.Fatalf("reinstall job id = %q, previous %q", second.ID, first.ID)
	}
}

// TestSchedulerScopesIdenticalJobIDsPerPlugin preloads two plugins with the
// same persisted job id. Listing, cancelling, and running stay scoped to the
// owning plugin, so one plugin can never see or cancel another's job.
func TestSchedulerScopesIdenticalJobIDsPerPlugin(t *testing.T) {
	now := time.Date(2026, 11, 12, 9, 0, 0, 0, time.UTC)
	next := now.Add(time.Minute)
	const sharedID = "job-shared"
	store := newSchedulerStoreStub()
	store.jobs["acme.one"] = []domainplugin.ScheduledJob{{
		ID: sharedID, PluginID: "acme.one", Command: "refresh", Payload: "one",
		IntervalMS: int64(time.Minute / time.Millisecond),
		MissedRun:  domainplugin.MissedRunSkip, NextRun: next, CreatedAt: now,
	}}
	store.jobs["acme.two"] = []domainplugin.ScheduledJob{{
		ID: sharedID, PluginID: "acme.two", Command: "refresh", Payload: "two",
		IntervalMS: int64(time.Minute / time.Millisecond),
		MissedRun:  domainplugin.MissedRunSkip, NextRun: next, CreatedAt: now,
	}}
	refs := map[string]appplugin.PluginRef{
		"acme.one": {ID: "acme.one", Name: "One", Version: "1.0.0",
			Source: domainplugin.SourceLocalFile},
		"acme.two": {ID: "acme.two", Name: "Two", Version: "1.0.0",
			Source: domainplugin.SourceLocalFile},
	}
	clockMu := sync.Mutex{}
	clock := now
	var dispatchedMu sync.Mutex
	var dispatched []string
	audit := &recordingAudit{}
	scheduler := appplugin.NewScheduler(appplugin.SchedulerDeps{
		Store: store,
		Audit: audit,
		Now: func() time.Time {
			clockMu.Lock()
			defer clockMu.Unlock()
			return clock
		},
		Dispatch: func(_ context.Context, ref appplugin.PluginRef, _ string) error {
			dispatchedMu.Lock()
			dispatched = append(dispatched, ref.ID)
			dispatchedMu.Unlock()
			return nil
		},
		Resolve: func(pluginID string) (appplugin.PluginRef, bool) {
			ref, ok := refs[pluginID]
			return ref, ok
		},
		Limits:       schedulerTestLimits(),
		TickInterval: time.Second,
	})
	ctx := context.Background()
	for _, id := range []string{"acme.one", "acme.two"} {
		if err := scheduler.Load(ctx, id); err != nil {
			t.Fatalf("Load %s: %v", id, err)
		}
		jobs, err := scheduler.List(ctx, id)
		if err != nil || len(jobs) != 1 || jobs[0].ID != sharedID ||
			jobs[0].PluginID != id {
			t.Fatalf("List %s = %+v, %v", id, jobs, err)
		}
	}
	if err := scheduler.Cancel(ctx, "acme.one", sharedID); err != nil {
		t.Fatalf("Cancel acme.one/%s: %v", sharedID, err)
	}
	if jobs, err := scheduler.List(ctx, "acme.one"); err != nil || len(jobs) != 0 {
		t.Fatalf("acme.one after cancel = %+v, %v", jobs, err)
	}
	if jobs, err := scheduler.List(ctx, "acme.two"); err != nil || len(jobs) != 1 ||
		jobs[0].ID != sharedID {
		t.Fatalf("acme.two after the other plugin's cancel = %+v, %v", jobs, err)
	}

	clockMu.Lock()
	clock = next.Add(500 * time.Millisecond)
	clockMu.Unlock()
	scheduler.Tick(ctx)
	dispatchedMu.Lock()
	defer dispatchedMu.Unlock()
	if len(dispatched) != 1 || dispatched[0] != "acme.two" {
		t.Fatalf("same-id dispatches = %+v, want only acme.two", dispatched)
	}
}

func TestSchedulerQuotaValidationAndOwnership(t *testing.T) {
	limits := schedulerTestLimits()
	limits.SchedulerJobs = 2
	harness := newSchedulerHarness(t, limits)
	fixture := newServiceFixture(t, defaultServiceLimits(), func(deps *appplugin.ServiceDeps) {
		deps.Scheduler = harness.scheduler
	})
	fixture.grant(domainplugin.PermissionSchedulerJobs, domainplugin.Scope{})
	ctx := context.Background()
	first, err := fixture.session.SchedulerRegister(ctx, "refresh", "one", time.Minute, time.Time{}, "")
	if err != nil {
		t.Fatalf("SchedulerRegister first: %v", err)
	}
	if _, err := fixture.session.SchedulerRegister(ctx, "refresh", "two", time.Minute, time.Time{}, ""); err != nil {
		t.Fatalf("SchedulerRegister second: %v", err)
	}
	_, err = fixture.session.SchedulerRegister(ctx, "refresh", "three", time.Minute, time.Time{}, "")
	if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeLimit {
		t.Fatalf("quota code = %q, want limit", code)
	}
	for _, bad := range []struct {
		command  string
		payload  string
		interval time.Duration
		missed   string
		code     string
	}{
		{"not a command", "x", time.Minute, "", appplugin.ServiceCodeInvalid},
		{"refresh", strings.Repeat("x", 300), time.Minute, "", appplugin.ServiceCodeLimit},
		{"refresh", "x", time.Second, "", appplugin.ServiceCodeInvalid},
		{"refresh", "x", time.Minute, "sometimes", appplugin.ServiceCodeInvalid},
	} {
		_, err := fixture.session.SchedulerRegister(ctx, bad.command, bad.payload,
			bad.interval, time.Time{}, bad.missed)
		if code := serviceErrorCode(t, err); code != bad.code {
			t.Fatalf("register %+v code = %q, want %s", bad, code, bad.code)
		}
	}

	// Another plugin may not list or cancel the first plugin's job.
	otherRef := appplugin.PluginRef{ID: "acme.other", Name: "Other", Version: "1.0.0",
		Source: domainplugin.SourceLocalFile}
	fixture.authority.Grant(appplugin.SubjectForRef(otherRef), domainplugin.PermissionGrant{
		Permission: domainplugin.PermissionSchedulerJobs, GrantedAt: *fixture.now,
	})
	other := fixture.host.Open(otherRef,
		domainplugin.NewFiberID("installed", otherRef.ID, 7), nil)
	if other == nil {
		t.Fatal("opening the second plugin session failed")
	}
	other.BindHandles(appplugin.NewHandleTable(appplugin.MaxHandles))
	otherJobs, err := other.SchedulerList(ctx)
	if err != nil || len(otherJobs) != 0 {
		t.Fatalf("other plugin List = %+v, %v", otherJobs, err)
	}
	if err := other.SchedulerCancel(ctx, first.ID); err == nil {
		t.Fatal("another plugin cancelled the job")
	} else if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeNotFound {
		t.Fatalf("cross-plugin cancel code = %q, want not-found", code)
	}
	jobs, err := fixture.session.SchedulerList(ctx)
	if err != nil || len(jobs) != 2 {
		t.Fatalf("owner List after cross-plugin cancel = %+v, %v", jobs, err)
	}
	// The quota is per plugin: the second plugin has its own allowance.
	if _, err := other.SchedulerRegister(ctx, "refresh", "other", time.Minute,
		time.Time{}, ""); err != nil {
		t.Fatalf("second plugin register: %v", err)
	}
}

func TestSchedulerPersistsJobsAcrossRestart(t *testing.T) {
	limits := schedulerTestLimits()
	harness := newSchedulerHarness(t, limits)
	start := harness.currentTime().Add(30 * time.Second)
	const payload = "round-trip \"payload\" \n with α"
	job, err := harness.scheduler.Register(context.Background(), harness.ref,
		"refresh", payload, 2*time.Minute, start, domainplugin.MissedRunCatchUp)
	if err != nil {
		t.Fatalf("Register: %v", err)
	}
	if harness.store.saveCount() == 0 {
		t.Fatal("registration did not persist")
	}

	restarted := harness.newScheduler(limits)
	// A restarted host loads each installed plugin's persisted jobs, as
	// Start does; Tick alone must not invent jobs the host never loaded.
	if err := restarted.Load(context.Background(), harness.ref.ID); err != nil {
		t.Fatalf("Load after restart: %v", err)
	}
	harness.advance(30 * time.Second)
	restarted.Tick(context.Background())
	dispatches := harness.takeDispatches()
	if len(dispatches) != 1 || dispatches[0].JobID != job.ID ||
		dispatches[0].Command != "refresh" || dispatches[0].Payload != payload {
		t.Fatalf("dispatches after restart = %+v", dispatches)
	}
	jobs, err := restarted.List(context.Background(), harness.ref.ID)
	if err != nil || len(jobs) != 1 {
		t.Fatalf("List after restart = %+v, %v", jobs, err)
	}
	restored := jobs[0]
	if restored.ID != job.ID || restored.Payload != payload ||
		restored.IntervalMS != job.IntervalMS || restored.MissedRun != job.MissedRun ||
		restored.CreatedAt != job.CreatedAt {
		t.Fatalf("restored job = %+v, want %+v", restored, job)
	}
	if !restored.NextRun.Equal(start.Add(2 * time.Minute)) {
		t.Fatalf("restored next run = %s, want %s",
			restored.NextRun, start.Add(2*time.Minute))
	}
}

func TestSchedulerSkipsUnloadedPluginsAndAdvancesTheirSchedule(t *testing.T) {
	harness := newSchedulerHarness(t, schedulerTestLimits())
	start := harness.currentTime()
	harness.setResolve(false)
	if _, err := harness.scheduler.Register(context.Background(), harness.ref,
		"refresh", "payload", time.Minute, start, domainplugin.MissedRunSkip); err != nil {
		t.Fatalf("Register: %v", err)
	}
	harness.advance(2 * time.Minute)
	harness.tick(t)
	if got := harness.dispatchCount(); got != 0 {
		t.Fatalf("unloaded plugin dispatches = %d, want 0", got)
	}
	jobs, err := harness.scheduler.List(context.Background(), harness.ref.ID)
	if err != nil || len(jobs) != 1 {
		t.Fatalf("List = %+v, %v", jobs, err)
	}
	if want := start.Add(3 * time.Minute); !jobs[0].NextRun.Equal(want) {
		t.Fatalf("unloaded next run = %s, want %s", jobs[0].NextRun, want)
	}
	// Re-enabling does not replay the skipped occurrences; the next future
	// occurrence runs normally.
	harness.setResolve(true)
	harness.tick(t)
	if got := harness.dispatchCount(); got != 0 {
		t.Fatalf("re-enabled plugin replayed a skipped occurrence: %d", got)
	}
	harness.advance(time.Minute)
	harness.tick(t)
	if got := len(harness.takeDispatches()); got != 1 {
		t.Fatalf("re-enabled on-time dispatches = %d, want 1", got)
	}
}

func TestSchedulerRunsWhileStartedAndStopsCleanly(t *testing.T) {
	harness := newSchedulerHarness(t, schedulerTestLimits())
	if _, err := harness.scheduler.Register(context.Background(), harness.ref,
		"refresh", "payload", time.Minute, harness.currentTime(), domainplugin.MissedRunSkip); err != nil {
		t.Fatalf("Register: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	harness.scheduler.Start(ctx, []string{harness.ref.ID})
	harness.scheduler.Start(ctx, []string{harness.ref.ID})
	waitForProcessCondition(t, "the background scheduler dispatch", func() bool {
		return harness.dispatchCount() > 0
	})
	harness.scheduler.Stop()
	count := harness.dispatchCount()
	harness.scheduler.Stop()
	if got := harness.dispatchCount(); got != count {
		t.Fatalf("dispatches changed after Stop: %d then %d", count, got)
	}
}

type schedulerViewRun struct {
	ref     appplugin.PluginRef
	view    string
	payload string
}

// schedulerTargetHarness exercises the target-kind, View routing, and runtime
// authorization seams of the scheduler without a container.
type schedulerTargetHarness struct {
	scheduler *appplugin.Scheduler
	ref       appplugin.PluginRef
	declared  map[string]bool

	mu         sync.Mutex
	now        time.Time
	allowed    bool
	viewRuns   []schedulerViewRun
	dispatches []domainplugin.ScheduleJobCommand
	runViewErr error
	audit      *recordingAudit
}

func newSchedulerTargetHarness(t *testing.T) *schedulerTargetHarness {
	t.Helper()
	harness := &schedulerTargetHarness{
		ref:      appplugin.PluginRef{ID: "acme.targets", Name: "Acme Targets", Version: "1.0.0", Source: domainplugin.SourceLocalFile},
		declared: map[string]bool{"command:refresh": true, "view:panel": true},
		now:      time.Date(2026, 11, 12, 9, 0, 0, 0, time.UTC),
		allowed:  true,
		audit:    &recordingAudit{},
	}
	harness.scheduler = appplugin.NewScheduler(appplugin.SchedulerDeps{
		Audit: harness.audit,
		Now:   harness.currentTime,
		Dispatch: func(_ context.Context, ref appplugin.PluginRef, payload string) error {
			request, ok := domainplugin.ParseScheduleJobCommand(payload)
			if !ok || ref.ID != harness.ref.ID {
				return errors.New("malformed or misdirected scheduler dispatch")
			}
			harness.mu.Lock()
			harness.dispatches = append(harness.dispatches, request)
			harness.mu.Unlock()
			return nil
		},
		Resolve: func(pluginID string) (appplugin.PluginRef, bool) {
			return harness.ref, pluginID == harness.ref.ID
		},
		ValidateTarget: func(_ context.Context, _ appplugin.PluginRef,
			targetKind, target string) error {
			if !harness.declared[targetKind+":"+target] {
				return errors.New("target is not a declared contribution")
			}
			return nil
		},
		RunView: func(_ context.Context, ref appplugin.PluginRef, view, payload string) error {
			harness.mu.Lock()
			defer harness.mu.Unlock()
			harness.viewRuns = append(harness.viewRuns, schedulerViewRun{
				ref: ref, view: view, payload: payload,
			})
			return harness.runViewErr
		},
		Allowed: func(ref appplugin.PluginRef) bool {
			harness.mu.Lock()
			defer harness.mu.Unlock()
			return harness.allowed && ref.ID == harness.ref.ID
		},
		Limits:       schedulerTestLimits(),
		TickInterval: time.Second,
	})
	return harness
}

func (h *schedulerTargetHarness) currentTime() time.Time {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.now
}

func (h *schedulerTargetHarness) advance(delta time.Duration) {
	h.mu.Lock()
	h.now = h.now.Add(delta)
	h.mu.Unlock()
}

func (h *schedulerTargetHarness) setAllowed(value bool) {
	h.mu.Lock()
	h.allowed = value
	h.mu.Unlock()
}

func (h *schedulerTargetHarness) counts() (views int, dispatches int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.viewRuns), len(h.dispatches)
}

func TestSchedulerRoutesViewAndCommandTargetsAndValidatesDeclarations(t *testing.T) {
	harness := newSchedulerTargetHarness(t)
	ctx := context.Background()
	const payload = "opaque view payload"
	viewJob, err := harness.scheduler.RegisterTarget(ctx, harness.ref,
		domainplugin.ScheduleTargetView, "panel", payload, time.Minute,
		harness.currentTime(), domainplugin.MissedRunSkip)
	if err != nil {
		t.Fatalf("RegisterTarget view: %v", err)
	}
	if viewJob.TargetKind != domainplugin.ScheduleTargetView || viewJob.Command != "panel" {
		t.Fatalf("view job = %+v", viewJob)
	}
	commandJob, err := harness.scheduler.RegisterTarget(ctx, harness.ref,
		"", "refresh", "", time.Minute, harness.currentTime(), domainplugin.MissedRunSkip)
	if err != nil {
		t.Fatalf("RegisterTarget command: %v", err)
	}
	if commandJob.TargetKind != domainplugin.ScheduleTargetCommand {
		t.Fatalf("default target kind = %q, want command", commandJob.TargetKind)
	}
	for _, bad := range []struct {
		kind   string
		target string
	}{
		{"view", "ghost"},
		{"command", "ghost"},
		{"menu", "panel"},
	} {
		if _, err := harness.scheduler.RegisterTarget(ctx, harness.ref, bad.kind,
			bad.target, "", time.Minute, harness.currentTime(), ""); err == nil {
			t.Fatalf("RegisterTarget(%q, %q) accepted an undeclared target", bad.kind, bad.target)
		}
	}

	harness.scheduler.Tick(ctx)
	views, dispatches := harness.counts()
	if views != 1 || dispatches != 1 {
		t.Fatalf("tick counts = views %d, dispatches %d, want 1/1", views, dispatches)
	}
	harness.mu.Lock()
	run := harness.viewRuns[0]
	dispatch := harness.dispatches[0]
	harness.mu.Unlock()
	if run.view != "panel" || run.payload != payload || run.ref.ID != harness.ref.ID {
		t.Fatalf("view run = %+v", run)
	}
	if dispatch.JobID != commandJob.ID || dispatch.Command != "refresh" {
		t.Fatalf("command dispatch = %+v", dispatch)
	}

	// A revoked capability stops future runs without deleting the schedule.
	harness.setAllowed(false)
	harness.advance(2 * time.Minute)
	harness.scheduler.Tick(ctx)
	if views, dispatches := harness.counts(); views != 1 || dispatches != 1 {
		t.Fatalf("revoked tick counts = %d/%d, want unchanged", views, dispatches)
	}
	jobs, err := harness.scheduler.List(ctx, harness.ref.ID)
	if err != nil || len(jobs) != 2 {
		t.Fatalf("List after revoked tick = %+v, %v", jobs, err)
	}
	harness.audit.mu.Lock()
	var denied, leaked bool
	for _, event := range harness.audit.events {
		if event.Reason == "scheduler.run:denied" {
			denied = true
		}
		encoded, _ := json.Marshal(event)
		if strings.Contains(string(encoded), payload) {
			leaked = true
		}
	}
	harness.audit.mu.Unlock()
	if !denied {
		t.Fatal("a revoked run was not audited as denied")
	}
	if leaked {
		t.Fatal("scheduler audit leaked the view payload")
	}
}

func TestSchedulerRegisterTargetRequiresConsentNamingPluginScheduleTargetAndPayload(t *testing.T) {
	consent := &consentStub{decision: domainplugin.ConsentDecision{Allow: true}}
	targets := newSchedulerTargetHarness(t)
	fixture := newServiceFixture(t, defaultServiceLimits(), func(deps *appplugin.ServiceDeps) {
		deps.Scheduler = targets.scheduler
		deps.Consent = consent
	})
	ctx := context.Background()
	const payload = "schedule payload marker"
	// Consent is the pre-authorization step; registration itself never prompts.
	if _, err := fixture.session.SchedulerAuthorize(ctx,
		domainplugin.ScheduleTargetView, "panel", payload, 2*time.Minute); err != nil {
		t.Fatalf("SchedulerAuthorize: %v", err)
	}
	job, err := fixture.session.SchedulerRegisterTarget(ctx,
		domainplugin.ScheduleTargetView, "panel", payload, 2*time.Minute, time.Time{}, "")
	if err != nil {
		t.Fatalf("SchedulerRegisterTarget: %v", err)
	}
	if job.TargetKind != domainplugin.ScheduleTargetView || job.Command != "panel" ||
		job.Payload != payload {
		t.Fatalf("job = %+v", job)
	}
	requests := consent.snapshot()
	if len(requests) != 1 {
		t.Fatalf("consent prompts = %d, want 1", len(requests))
	}
	request := requests[0]
	if request.Permission != domainplugin.PermissionSchedulerJobs ||
		request.Risk != domainplugin.ConsentRiskSchedule ||
		request.PluginID != fixture.ref.ID ||
		request.Origin != domainplugin.GrantOriginConsent {
		t.Fatalf("consent request = %+v", request)
	}
	joined := ""
	for _, detail := range request.Details {
		joined += detail.Name + "=" + detail.Value + "\n"
	}
	for _, want := range []string{
		"plugin " + fixture.ref.ID,
		"every 2m0s",
		"view panel",
		"23 bytes",
		"never written to audit",
	} {
		if want == "plugin "+fixture.ref.ID {
			// The plugin identity is on the request itself.
			if request.PluginName != "Acme Services" {
				t.Fatalf("consent plugin name = %q", request.PluginName)
			}
			continue
		}
		if !strings.Contains(joined, want) {
			t.Fatalf("consent details %q missing %q", joined, want)
		}
	}
	// The payload itself may appear in the consent surface, but never in audit.
	requestsAgain := consent.snapshot()
	if len(requestsAgain) != 1 {
		t.Fatalf("a second register re-prompted: %d requests", len(requestsAgain))
	}
	fixture.audit.mu.Lock()
	for _, event := range fixture.audit.events {
		encoded, _ := json.Marshal(event)
		if strings.Contains(string(encoded), payload) {
			fixture.audit.mu.Unlock()
			t.Fatal("consent audit leaked the payload")
		}
	}
	fixture.audit.mu.Unlock()
}

func TestSchedulerRegisterConsentDenialAndTimeoutAddNoGrant(t *testing.T) {
	for _, test := range []struct {
		name    string
		consent domainplugin.ConsentPrompter
		code    string
	}{
		{"deny", &consentStub{}, appplugin.ServiceCodeDenied},
		{"timeout", timeoutConsent{}, appplugin.ServiceCodeDenied},
	} {
		t.Run(test.name, func(t *testing.T) {
			targets := newSchedulerTargetHarness(t)
			fixture := newServiceFixture(t, defaultServiceLimits(), func(deps *appplugin.ServiceDeps) {
				deps.Scheduler = targets.scheduler
				deps.Consent = test.consent
				limits := defaultServiceLimits()
				limits.ConsentTimeout = 20 * time.Millisecond
				deps.Limits = limits
			})
			ctx := context.Background()
			if _, err := fixture.session.SchedulerAuthorize(ctx, domainplugin.ScheduleTargetCommand,
				"refresh", "payload", time.Minute); err == nil {
				t.Fatal("denied or timed-out authorization succeeded")
			} else if code := serviceErrorCode(t, err); code != test.code {
				t.Fatalf("authorize code = %q, want %s", code, test.code)
			}
			if grants := fixture.authority.GrantsFor(appplugin.SubjectForRef(fixture.ref),
				domainplugin.PermissionSchedulerJobs); len(grants) != 0 {
				t.Fatalf("denied consent added %d grants", len(grants))
			}
			if _, err := fixture.session.SchedulerRegister(ctx,
				"refresh", "payload", time.Minute, time.Time{}, ""); err == nil {
				t.Fatal("registration succeeded without a covering grant")
			} else if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeConsentRequired {
				t.Fatalf("register after denial code = %q, want consent-required", code)
			}
			jobs, err := targets.scheduler.List(ctx, fixture.ref.ID)
			if err != nil || len(jobs) != 0 {
				t.Fatalf("jobs after denial = %+v, %v", jobs, err)
			}
		})
	}
}

// TestSchedulerRegisterRequiresPriorAuthorizationAndRevocation covers the
// two-step consent contract: register is a data path that reports
// consent-required without prompting, authorize prompts and adds the grant,
// and revoking that grant returns registration to consent-required.
func TestSchedulerRegisterRequiresPriorAuthorizationAndRevocation(t *testing.T) {
	consent := &consentStub{decision: domainplugin.ConsentDecision{Allow: true}}
	targets := newSchedulerTargetHarness(t)
	fixture := newServiceFixture(t, defaultServiceLimits(), func(deps *appplugin.ServiceDeps) {
		deps.Scheduler = targets.scheduler
		deps.Consent = consent
	})
	ctx := context.Background()

	if _, err := fixture.session.SchedulerRegister(ctx,
		"refresh", "payload", time.Minute, time.Time{}, ""); err == nil {
		t.Fatal("register without a grant succeeded")
	} else if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeConsentRequired {
		t.Fatalf("register without a grant code = %q, want consent-required", code)
	}
	if prompts := len(consent.snapshot()); prompts != 0 {
		t.Fatalf("register prompted %d times, want 0", prompts)
	}
	if jobs, err := targets.scheduler.List(ctx, fixture.ref.ID); err != nil || len(jobs) != 0 {
		t.Fatalf("register without a grant created jobs: %+v, %v", jobs, err)
	}

	grant, err := fixture.session.SchedulerAuthorize(ctx,
		domainplugin.ScheduleTargetCommand, "refresh", "payload", time.Minute)
	if err != nil {
		t.Fatalf("SchedulerAuthorize: %v", err)
	}
	if grant.Permission != domainplugin.PermissionSchedulerJobs {
		t.Fatalf("authorize grant = %+v", grant)
	}
	if prompts := len(consent.snapshot()); prompts != 1 {
		t.Fatalf("authorize prompts = %d, want 1", prompts)
	}

	job, err := fixture.session.SchedulerRegister(ctx,
		"refresh", "payload", time.Minute, time.Time{}, "")
	if err != nil {
		t.Fatalf("register after authorize: %v", err)
	}
	if job.ID == "" {
		t.Fatal("register after authorize returned no job")
	}
	if prompts := len(consent.snapshot()); prompts != 1 {
		t.Fatalf("register re-prompted: %d prompts", prompts)
	}

	fixture.authority.RevokeGrant(appplugin.SubjectForRef(fixture.ref), grant.ID)
	if _, err := fixture.session.SchedulerRegister(ctx,
		"refresh", "second", time.Minute, time.Time{}, ""); err == nil {
		t.Fatal("register succeeded after the grant was revoked")
	} else if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeConsentRequired {
		t.Fatalf("register after revoke code = %q, want consent-required", code)
	}
	if prompts := len(consent.snapshot()); prompts != 1 {
		t.Fatalf("register after revoke prompted %d times, want no prompt", prompts)
	}
}

// TestManagerUninstallPurgesSchedulerJobs covers the uninstall/purge seam:
// forgetting the jobs happens only after the package record is removed, drops
// the in-memory and persisted sets, and a reinstall starts with no timers.
func TestManagerUninstallPurgesSchedulerJobs(t *testing.T) {
	manifest := managerManifest("acme.schedulerpurge",
		[]string{"commands", "scheduler.jobs"}, nil, nil)
	store := newSchedulerStoreStub()
	manager, _, validator, _ := managerFixture(t, manifest, nil, nil,
		&recordingAudit{}, appplugin.WithSchedulerStore(store))
	record := installForManager(t, manager, validator)
	ctx := context.Background()
	if err := manager.Enable(ctx, record.ID, []domainplugin.PermissionDecision{
		{Permission: domainplugin.PermissionCommands, Allow: true},
		{Permission: domainplugin.PermissionSchedulerJobs, Allow: true},
	}); err != nil {
		t.Fatalf("Enable: %v", err)
	}
	ref := appplugin.PluginRef{ID: manifest.ID, Name: manifest.Name,
		Version: manifest.Version, Source: domainplugin.SourceLocalFile}
	if _, err := manager.Scheduler().RegisterTarget(ctx, ref,
		domainplugin.ScheduleTargetCommand, "run", "payload", time.Minute,
		time.Time{}, domainplugin.MissedRunSkip); err != nil {
		t.Fatalf("RegisterTarget: %v", err)
	}
	if store.saveCount() == 0 {
		t.Fatal("registration did not persist")
	}
	if err := manager.Uninstall(ctx, record.ID, true); err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	if deleted := store.deletedIDs(); len(deleted) != 1 || deleted[0] != record.ID {
		t.Fatalf("purged scheduler stores = %+v, want %s", deleted, record.ID)
	}
	jobs, err := manager.Scheduler().List(ctx, record.ID)
	if err != nil || len(jobs) != 0 {
		t.Fatalf("jobs after uninstall = %+v, %v", jobs, err)
	}
	if loaded, err := store.Load(ctx, record.ID); err != nil || len(loaded) != 0 {
		t.Fatalf("persisted jobs after uninstall = %+v, %v", loaded, err)
	}
	// A reinstall over the same id starts clean and the quota is reusable.
	record = installForManager(t, manager, validator)
	if err := manager.Enable(ctx, record.ID, []domainplugin.PermissionDecision{
		{Permission: domainplugin.PermissionCommands, Allow: true},
		{Permission: domainplugin.PermissionSchedulerJobs, Allow: true},
	}); err != nil {
		t.Fatalf("Enable after reinstall: %v", err)
	}
	jobs, err = manager.Scheduler().List(ctx, record.ID)
	if err != nil || len(jobs) != 0 {
		t.Fatalf("jobs after reinstall = %+v, %v", jobs, err)
	}
	if _, err := manager.Scheduler().RegisterTarget(ctx, ref,
		domainplugin.ScheduleTargetCommand, "run", "new", time.Minute,
		time.Time{}, domainplugin.MissedRunSkip); err != nil {
		t.Fatalf("RegisterTarget after reinstall: %v", err)
	}
}

func TestManagerSchedulerValidatesDeclaredContributionsAndRunsViews(t *testing.T) {
	manifest := managerManifest("acme.schedulehost",
		[]string{"commands", "views", "scheduler.jobs"}, nil, nil)
	manifest.Contributions.Views = []domainplugin.ViewContribution{{
		ID: "panel", Title: "Panel",
		Placements: []domainplugin.Placement{domainplugin.PlacementPane},
	}}
	viewHost := &fakeViewHost{}
	audit := &recordingAudit{}
	manager, _, validator, _ := managerFixture(t, manifest, nil, nil, audit,
		appplugin.WithViewHost(viewHost))
	record := installForManager(t, manager, validator)
	if err := manager.Enable(context.Background(), record.ID,
		[]domainplugin.PermissionDecision{
			{Permission: domainplugin.PermissionCommands, Allow: true},
			{Permission: domainplugin.PermissionViews, Allow: true},
			{Permission: domainplugin.PermissionSchedulerJobs, Allow: true},
		}); err != nil {
		t.Fatalf("Enable: %v", err)
	}
	ref := appplugin.PluginRef{ID: manifest.ID, Source: domainplugin.SourceLocalFile}
	ctx := context.Background()
	scheduler := manager.Scheduler()
	if _, err := scheduler.RegisterTarget(ctx, ref, "view", "ghost", "", time.Minute,
		time.Time{}, ""); err == nil {
		t.Fatal("an undeclared View target was accepted")
	}
	if _, err := scheduler.RegisterTarget(ctx, ref, "command", "ghost", "", time.Minute,
		time.Time{}, ""); err == nil {
		t.Fatal("an undeclared command target was accepted")
	}
	start := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	job, err := scheduler.RegisterTarget(ctx, ref, "view", "panel", "view-data",
		time.Minute, start, domainplugin.MissedRunSkip)
	if err != nil {
		t.Fatalf("RegisterTarget view: %v", err)
	}
	if job.TargetKind != domainplugin.ScheduleTargetView {
		t.Fatalf("view job = %+v", job)
	}
	scheduler.Tick(ctx)
	if len(viewHost.opens) != 1 {
		t.Fatalf("view opens = %d, want 1", len(viewHost.opens))
	}
	open := viewHost.opens[0]
	if open.ViewID != domainplugin.QualifiedViewID(manifest.ID, "panel") ||
		open.Placement != string(domainplugin.PlacementPane) ||
		open.Mode != "focus-existing" || string(open.State) != "view-data" {
		t.Fatalf("view open request = %+v", open)
	}
	if viewHost.openCallers[0].ID != manifest.ID {
		t.Fatalf("view open caller = %+v", viewHost.openCallers[0])
	}

	// Revoking scheduler.jobs in the authority stops the next run while the
	// schedule itself stays registered.
	if _, err := scheduler.RegisterTarget(ctx, ref, "view", "panel", "second",
		time.Minute, start, domainplugin.MissedRunSkip); err != nil {
		t.Fatalf("second RegisterTarget view: %v", err)
	}
	manager.Authority().Revoke(appplugin.SubjectForRef(ref),
		domainplugin.PermissionSchedulerJobs)
	scheduler.Tick(ctx)
	if len(viewHost.opens) != 1 {
		t.Fatalf("view opens after revocation = %d, want 1", len(viewHost.opens))
	}
	jobs, err := scheduler.List(ctx, manifest.ID)
	if err != nil || len(jobs) != 2 {
		t.Fatalf("jobs after revocation = %+v, %v", jobs, err)
	}
	foundDenied := false
	audit.mu.Lock()
	for _, event := range audit.events {
		if event.Reason == "scheduler.run:denied" {
			foundDenied = true
		}
	}
	audit.mu.Unlock()
	if !foundDenied {
		t.Fatal("revoked scheduler run was not audited as denied")
	}
}
