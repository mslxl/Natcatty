package runtime

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mslxl/natcatty/internal/nct/worker"
)

// fakeScheduler is a deterministic stand-in for time.AfterFunc. Advance moves
// the virtual clock and fires every timer that became due, so watchdog tests
// never sleep.
type fakeScheduler struct {
	mu      sync.Mutex
	now     time.Time
	timers  []*fakeTimer
	armed   chan struct{}
	changed chan struct{}
}

type fakeTimer struct {
	at      time.Time
	fn      func()
	stopped atomic.Bool
	notify  func()
}

func (t *fakeTimer) Stop() bool {
	if t.stopped.Swap(true) {
		return false
	}
	if t.notify != nil {
		t.notify()
	}
	return true
}

func newFakeScheduler() *fakeScheduler {
	return &fakeScheduler{
		armed:   make(chan struct{}, 4096),
		changed: make(chan struct{}, 4096),
	}
}

func signal(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

func (s *fakeScheduler) AfterFunc(delay time.Duration, fn func()) Timer {
	s.mu.Lock()
	timer := &fakeTimer{
		at:     s.now.Add(delay),
		fn:     fn,
		notify: func() { signal(s.changed) },
	}
	s.timers = append(s.timers, timer)
	s.mu.Unlock()
	signal(s.armed)
	signal(s.changed)
	return timer
}

// activeTimers counts scheduled timers that were neither stopped nor fired.
func (s *fakeScheduler) activeTimers() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	count := 0
	for _, timer := range s.timers {
		if !timer.stopped.Load() {
			count++
		}
	}
	return count
}

// waitNoActive blocks until every watchdog is disarmed. It uses a channel, not
// a polling delay, so the test reacts as soon as idle stops the stall timer.
func (s *fakeScheduler) waitNoActive(t *testing.T) {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		if s.activeTimers() == 0 {
			return
		}
		select {
		case <-s.changed:
		case <-deadline:
			t.Fatalf("watchdog stayed armed; %d timers active", s.activeTimers())
		}
	}
}

func (s *fakeScheduler) Advance(delay time.Duration) {
	s.mu.Lock()
	s.now = s.now.Add(delay)
	due := make([]*fakeTimer, 0, len(s.timers))
	remaining := s.timers[:0]
	for _, timer := range s.timers {
		if timer.stopped.Load() {
			continue
		}
		if !timer.at.After(s.now) {
			due = append(due, timer)
			continue
		}
		remaining = append(remaining, timer)
	}
	s.timers = remaining
	s.mu.Unlock()
	for _, timer := range due {
		timer.fn()
	}
}

// waitArmed blocks until at least one watchdog timer was scheduled. It is a
// test deadline, not a synchronization delay.
func (s *fakeScheduler) waitArmed(t *testing.T) {
	t.Helper()
	select {
	case <-s.armed:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for a watchdog timer")
	}
}

func newSafeRuntime(t *testing.T, host Host, opts Options) (*Runtime, *fakeScheduler) {
	t.Helper()
	scheduler := newFakeScheduler()
	opts.Host = host
	opts.Schedule = scheduler.AfterFunc
	instance := New(opts)
	t.Cleanup(instance.Close)
	return instance, scheduler
}

func blockingWorker(ctx context.Context) (*exec.Cmd, error) {
	executable, err := os.Executable()
	if err != nil {
		return nil, err
	}
	command := exec.CommandContext(ctx, executable)
	command.Env = append(os.Environ(), "NATCATTY_TEST_WORKER_BLOCK=1")
	return command, nil
}

func crashingWorker(ctx context.Context) (*exec.Cmd, error) {
	executable, err := os.Executable()
	if err != nil {
		return nil, err
	}
	command := exec.CommandContext(ctx, executable)
	command.Env = append(os.Environ(), "NATCATTY_TEST_WORKER_CRASH=1")
	return command, nil
}

// TestStallWatchdogFailsRunawayLoop proves a synchronous loop that never
// yields fails with the exact timeout message once the fake clock passes the
// 1 s window.
func TestStallWatchdogFailsRunawayLoop(t *testing.T) {
	host := &fakeHost{writes: make(chan writeEvent, 8)}
	instance, scheduler := newSafeRuntime(t, host, Options{})

	run := submit(t, instance, "session-a", `while (true) {}`)
	scheduler.waitArmed(t) // start timeout
	scheduler.waitArmed(t) // stall watchdog, after the first heartbeat
	scheduler.Advance(DefaultStallTimeout + DefaultHeartbeatInterval + time.Millisecond)

	event := awaitEvent(t, instance.Events(), run.ID)
	if event.Status != StatusFailed || event.Error != ScriptExecutionTimeout {
		t.Fatalf("event = %#v, want %q", event, ScriptExecutionTimeout)
	}
}

// TestHostWaitIsNotAStall proves the idle notification disarms the watchdog
// while JavaScript waits for a host call, so advancing past the stall window
// cannot fail the run.
func TestHostWaitIsNotAStall(t *testing.T) {
	release := make(chan struct{})
	host := &fakeHost{
		writes: make(chan writeEvent, 8),
		before: func(writeEvent) { <-release },
	}
	instance, scheduler := newSafeRuntime(t, host, Options{})

	run := submit(t, instance, "session-a", `await nct.screen.send("hold");`)
	awaitWrite(t, host.writes, "hold")
	// The engine waited on the host call and reported idle, so both the start
	// and stall watchdogs are disarmed.
	scheduler.waitNoActive(t)
	scheduler.Advance(2 * (DefaultStallTimeout + DefaultHeartbeatInterval))
	close(release)

	event := awaitEvent(t, instance.Events(), run.ID)
	if event.Status != StatusCompleted {
		t.Fatalf("event = %#v, want completed after a long host wait", event)
	}
}

// TestSleepIsNotAStall proves nct.sleep reports idle, so advancing the stall
// clock while the timer is pending cannot fail the run.
func TestSleepIsNotAStall(t *testing.T) {
	host := &fakeHost{writes: make(chan writeEvent, 8)}
	instance, scheduler := newSafeRuntime(t, host, Options{})

	run := submit(t, instance, "session-a", `
		await nct.sleep(200);
		await nct.screen.send("awake");
	`)
	scheduler.waitArmed(t) // start timeout
	scheduler.waitArmed(t) // stall watchdog, after the first heartbeat
	scheduler.waitNoActive(t)
	scheduler.Advance(2 * (DefaultStallTimeout + DefaultHeartbeatInterval))

	event := awaitEvent(t, instance.Events(), run.ID)
	if event.Status != StatusCompleted {
		t.Fatalf("event = %#v, want completed after a sleep", event)
	}
}

// TestStartLimitFailsWorkerThatNeverBeats proves a worker that starts but
// never reports JavaScript running fails at the 10 s start limit.
func TestStartLimitFailsWorkerThatNeverBeats(t *testing.T) {
	host := &fakeHost{writes: make(chan writeEvent, 8)}
	instance, scheduler := newSafeRuntime(t, host, Options{Command: blockingWorker})

	run := submit(t, instance, "session-a", `await nct.log("never");`)
	scheduler.waitArmed(t)
	scheduler.Advance(DefaultStartTimeout + time.Millisecond)

	event := awaitEvent(t, instance.Events(), run.ID)
	if event.Status != StatusFailed || event.Error != workerStartTimeoutMessage {
		t.Fatalf("event = %#v, want %q", event, workerStartTimeoutMessage)
	}
}

// TestWorkerCrashFailsOnlyItsRun proves a crashed worker does not wedge the
// app or the Session: its run fails and the next run on the same Session runs.
func TestWorkerCrashFailsOnlyItsRun(t *testing.T) {
	host := &fakeHost{writes: make(chan writeEvent, 8)}
	var spawned atomic.Int64
	instance, _ := newSafeRuntime(t, host, Options{
		Command: func(ctx context.Context) (*exec.Cmd, error) {
			if spawned.Add(1) == 1 {
				return crashingWorker(ctx)
			}
			return worker.Command(ctx)
		},
	})

	first := submit(t, instance, "session-a", `await nct.log("first");`)
	if event := awaitEvent(t, instance.Events(), first.ID); event.Status != StatusFailed {
		t.Fatalf("first event = %#v, want failed", event)
	}

	second := submit(t, instance, "session-a", `await nct.screen.send("second");`)
	awaitWrite(t, host.writes, "second")
	if event := awaitEvent(t, instance.Events(), second.ID); event.Status != StatusCompleted {
		t.Fatalf("second event = %#v, want completed", event)
	}
}

// TestMemoryLimitSurfacesAsFailedRun proves the 64 MiB cap is a failed run,
// not an app crash.
func TestMemoryLimitSurfacesAsFailedRun(t *testing.T) {
	host := &fakeHost{writes: make(chan writeEvent, 8)}
	instance, _ := newSafeRuntime(t, host, Options{})

	run := submit(t, instance, "session-a", `
		let keep = [];
		while (true) {
			keep.push(new Array(4096).fill(0));
		}
	`)
	event := awaitEvent(t, instance.Events(), run.ID)
	if event.Status != StatusFailed || !strings.Contains(event.Error, "64 MiB") {
		t.Fatalf("event = %#v, want the 64 MiB memory failure", event)
	}
}

// TestDynamicCodeBanSurfacesAsFailedRun proves eval and the Function
// constructor reject the run with an EvalError.
func TestDynamicCodeBanSurfacesAsFailedRun(t *testing.T) {
	host := &fakeHost{writes: make(chan writeEvent, 8)}
	instance, _ := newSafeRuntime(t, host, Options{})

	run := submit(t, instance, "session-a", `eval("1 + 1");`)
	event := awaitEvent(t, instance.Events(), run.ID)
	if event.Status != StatusFailed || !strings.Contains(event.Error, "EvalError") {
		t.Fatalf("event = %#v, want an EvalError failure", event)
	}
}

// TestCatastrophicRegexFailsRun proves a backtracking regular expression that
// never returns is killed by the stall watchdog instead of hanging the app.
func TestCatastrophicRegexFailsRun(t *testing.T) {
	host := &fakeHost{writes: make(chan writeEvent, 8)}
	instance, scheduler := newSafeRuntime(t, host, Options{})

	source := `/^(?=(a+)+$)/.test("` + strings.Repeat("a", 40) + `b");`
	run := submit(t, instance, "session-a", source)
	scheduler.waitArmed(t) // start timeout
	scheduler.waitArmed(t) // stall watchdog
	scheduler.Advance(DefaultStallTimeout + DefaultHeartbeatInterval + time.Millisecond)

	event := awaitEvent(t, instance.Events(), run.ID)
	if event.Status != StatusFailed || event.Error != ScriptExecutionTimeout {
		t.Fatalf("event = %#v, want %q", event, ScriptExecutionTimeout)
	}
}

// TestStopKillsBusyLoopAndReleasesQueue proves stop terminates a worker stuck
// in JavaScript and lets the Session's next run start.
func TestStopKillsBusyLoopAndReleasesQueue(t *testing.T) {
	host := &fakeHost{writes: make(chan writeEvent, 8)}
	instance, scheduler := newSafeRuntime(t, host, Options{})

	first := submit(t, instance, "session-a", `while (true) {}`)
	scheduler.waitArmed(t) // start timeout
	scheduler.waitArmed(t) // JS is running
	if err := instance.Stop(first.ID); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	event := awaitEvent(t, instance.Events(), first.ID)
	if event.Status != StatusFailed || event.Error != "Stopped by user" {
		t.Fatalf("event = %#v", event)
	}

	next := submit(t, instance, "session-a", `await nct.screen.send("next");`)
	awaitWrite(t, host.writes, "next")
	if event := awaitEvent(t, instance.Events(), next.ID); event.Status != StatusCompleted {
		t.Fatalf("next event = %#v", event)
	}
}

// TestPendingRPCsBoundary proves 128 outstanding host calls are allowed and
// the 129th fails the run with a typed limit message.
func TestPendingRPCsBoundary(t *testing.T) {
	release := make(chan struct{})
	host := &fakeHost{
		writes: make(chan writeEvent, 512),
		before: func(writeEvent) { <-release },
	}
	instance, _ := newSafeRuntime(t, host, Options{})

	// Awaited calls settle as they go, so 128 of them complete normally.
	allowed := submit(t, instance, "session-a", `
		const pending = [];
		for (let index = 0; index < 128; index++) {
			pending.push(nct.log("ok"));
		}
		await Promise.all(pending);
	`)
	if event := awaitEvent(t, instance.Events(), allowed.ID); event.Status != StatusCompleted {
		t.Fatalf("128 settled calls event = %#v, want completed", event)
	}

	// 129 writes that never receive a response stay outstanding: the 129th
	// host call fails the run at the cap.
	denied := submit(t, instance, "session-a", `
		for (let index = 0; index < 129; index++) {
			nct.screen.send("too many");
		}
	`)
	event := awaitEvent(t, instance.Events(), denied.ID)
	close(release)
	if event.Status != StatusFailed || event.Error != "Script exceeded the 128 pending RPC limit." {
		t.Fatalf("129 pending event = %#v", event)
	}
}

// TestLogNotificationLimitFailsRun proves the 512-log cap fails the run at its
// boundary through the real worker path.
func TestLogNotificationLimitFailsRun(t *testing.T) {
	host := &fakeHost{writes: make(chan writeEvent, 8)}
	instance, _ := newSafeRuntime(t, host, Options{})

	run := submit(t, instance, "session-a", `
		for (let index = 0; index < 513; index++) {
			await nct.log("line");
		}
	`)
	event := awaitEvent(t, instance.Events(), run.ID)
	if event.Status != StatusFailed || event.Error != "Script exceeded the 512 log notification limit." {
		t.Fatalf("event = %#v, want the 512 log notification failure", event)
	}
}

// TestNotificationCountersAtBoundaries pins the exact allowance and the typed
// failure for both notification budgets.
func TestNotificationCountersAtBoundaries(t *testing.T) {
	instance := New(Options{Host: &fakeHost{writes: make(chan writeEvent, 1)}})
	t.Cleanup(instance.Close)

	run := &Run{ID: "run-counters", SessionID: "session-a", Status: StatusRunning}
	instance.mu.Lock()
	instance.runs[run.ID] = run
	instance.mu.Unlock()

	for index := 0; index < DefaultLogLimit; index++ {
		if err := instance.admitNotification(run.ID, true); err != nil {
			t.Fatalf("log %d: %v", index, err)
		}
	}
	var logLimit *NotificationLimitError
	if err := instance.admitNotification(run.ID, true); !errors.As(err, &logLimit) ||
		logLimit.Limit != DefaultLogLimit || logLimit.Kind != "log notification" {
		t.Fatalf("log boundary error = %v, want the typed 512 limit", err)
	}

	other := &Run{ID: "run-total", SessionID: "session-b", Status: StatusRunning}
	instance.mu.Lock()
	instance.runs[other.ID] = other
	instance.mu.Unlock()
	for index := 0; index < DefaultNotificationLimit; index++ {
		if err := instance.admitNotification(other.ID, false); err != nil {
			t.Fatalf("notification %d: %v", index, err)
		}
	}
	var totalLimit *NotificationLimitError
	if err := instance.admitNotification(other.ID, false); !errors.As(err, &totalLimit) ||
		totalLimit.Limit != DefaultNotificationLimit || totalLimit.Kind != "notification" {
		t.Fatalf("total boundary error = %v, want the typed 20000 limit", err)
	}
}

// TestStopSettlesPendingDialogsAndSnapshots pins the contract later tickets
// use: stop resolves every pending capability exactly once.
func TestStopSettlesPendingDialogsAndSnapshots(t *testing.T) {
	instance := New(Options{Host: &fakeHost{writes: make(chan writeEvent, 1)}})
	t.Cleanup(instance.Close)

	run := &Run{ID: "run-settle", SessionID: "session-a", Status: StatusRunning}
	instance.mu.Lock()
	instance.runs[run.ID] = run
	instance.sessions[run.SessionID] = &sessionQueue{active: run}
	instance.mu.Unlock()

	settled := make(chan string, 2)
	instance.RegisterPendingSettlement(run.ID, func() { settled <- "dialog" })
	instance.RegisterPendingSettlement(run.ID, func() { settled <- "snapshot" })
	if err := instance.Stop(run.ID); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	got := map[string]bool{}
	for len(got) < 2 {
		select {
		case name := <-settled:
			got[name] = true
		case <-time.After(5 * time.Second):
			t.Fatalf("settled = %#v, want dialog and snapshot", got)
		}
	}

	late := make(chan struct{})
	instance.RegisterPendingSettlement(run.ID, func() { close(late) })
	select {
	case <-late:
	default:
		t.Fatal("a settlement registered after a terminal run did not settle immediately")
	}
}

// TestAuthorizeChecksOwnershipAndGeneration pins the per-call checks the app
// enforces on an untrusted worker.
func TestAuthorizeChecksOwnershipAndGeneration(t *testing.T) {
	instance := New(Options{Host: &fakeHost{writes: make(chan writeEvent, 1)}})
	t.Cleanup(instance.Close)
	run := &Run{
		ID: "run-auth", SessionID: "session-a", Status: StatusRunning,
		token: "secret", generation: 0,
	}
	instance.mu.Lock()
	instance.runs[run.ID] = run
	instance.mu.Unlock()

	if err := instance.authorize(run, run.ID, run.token); err != nil {
		t.Fatalf("authorize(owned) = %v", err)
	}
	if err := instance.authorize(run, "run-other", run.token); err == nil {
		t.Fatal("authorize accepted another run id")
	}
	if err := instance.authorize(run, run.ID, "wrong"); err == nil {
		t.Fatal("authorize accepted a wrong token")
	}

	instance.mu.Lock()
	instance.generations[run.SessionID] = 1
	instance.mu.Unlock()
	if err := instance.authorize(run, run.ID, run.token); err == nil ||
		!strings.Contains(err.Error(), "generation") {
		t.Fatalf("authorize(stale generation) = %v", err)
	}
}
