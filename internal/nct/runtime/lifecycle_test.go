package runtime

// The twelve run-lifecycle scenarios the wayfinder prototype settled
// (.scratch/mcp-completion/prototypes/06-run-lifecycle). They drive the real
// supervisor and worker over a fake Session host; a fake clock pins every
// start and end timestamp so no assertion depends on wall-clock time. No test
// sleeps: synchronization is through host-write channels, terminal events, and
// run-record waits.

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeClock is a manually advanced clock for StartedAt/EndedAt assertions.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock(now time.Time) *fakeClock { return &fakeClock{now: now} }

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(delta time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(delta)
	c.mu.Unlock()
}

type waitOutcome struct {
	run Run
	err error
}

func startWait(instance *Runtime, runID string) <-chan waitOutcome {
	outcome := make(chan waitOutcome, 1)
	go func() {
		run, err := instance.Wait(context.Background(), runID)
		outcome <- waitOutcome{run: run, err: err}
	}()
	return outcome
}

func requireWait(t *testing.T, outcome <-chan waitOutcome) waitOutcome {
	t.Helper()
	select {
	case result := <-outcome:
		if result.err != nil {
			t.Fatalf("Wait: %v", result.err)
		}
		return result
	case <-time.After(20 * time.Second):
		t.Fatal("timed out waiting for the run")
		return waitOutcome{}
	}
}

// awaitLog polls the run record for one log line. It checks a real condition
// every cadence and fails on a hard deadline.
func awaitLog(t *testing.T, instance *Runtime, runID, want string) {
	t.Helper()
	deadline := time.After(20 * time.Second)
	ticker := time.NewTicker(2 * time.Millisecond)
	defer ticker.Stop()
	for {
		if run, ok := instance.Lookup(runID); ok {
			for _, entry := range run.Logs {
				if entry.Message == want {
					return
				}
			}
		}
		select {
		case <-deadline:
			t.Fatalf("timed out waiting for log %q on %s", want, runID)
		case <-ticker.C:
		}
	}
}

func holdHost(data string, writes int) (*fakeHost, chan struct{}) {
	release := make(chan struct{})
	return &fakeHost{
		writes: make(chan writeEvent, writes),
		before: func(event writeEvent) {
			if event.data == data {
				<-release
			}
		},
	}, release
}

func requireStatus(t *testing.T, instance *Runtime, runID string, want Status) {
	t.Helper()
	run, ok := instance.Lookup(runID)
	if !ok {
		t.Fatalf("run %s has no record", runID)
	}
	if run.Status != want {
		t.Fatalf("run %s status = %s, want %s", runID, run.Status, want)
	}
}

// 1. async basic: submit returns while the worker runs; completion is listed.
func TestScenarioAsyncBasic(t *testing.T) {
	base := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	clock := newFakeClock(base)
	host := &fakeHost{writes: make(chan writeEvent, 4)}
	instance := newRuntime(t, host, Options{Now: clock.Now})

	run := submit(t, instance, "s1", `await nct.screen.send("async");`)
	awaitWrite(t, host.writes, "async")
	clock.Advance(5 * time.Second)
	event := awaitEvent(t, instance.Events(), run.ID)
	if event.Status != StatusCompleted {
		t.Fatalf("event = %#v", event)
	}
	records := instance.Runs("s1")
	if len(records) != 1 || records[0].Status != StatusCompleted {
		t.Fatalf("records = %#v", records)
	}
	if !records[0].StartedAt.Equal(base) || !records[0].EndedAt.Equal(base.Add(5*time.Second)) {
		t.Fatalf("timestamps = %v..%v", records[0].StartedAt, records[0].EndedAt)
	}
}

// 2. wait basic: a waiter observes the terminal status.
func TestScenarioWaitBasic(t *testing.T) {
	base := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	clock := newFakeClock(base)
	host := &fakeHost{writes: make(chan writeEvent, 4)}
	instance := newRuntime(t, host, Options{Now: clock.Now})

	run := submit(t, instance, "s1", `await nct.screen.send("waited");`)
	outcome := startWait(instance, run.ID)
	awaitWrite(t, host.writes, "waited")
	clock.Advance(time.Second)
	result := requireWait(t, outcome)
	if result.run.Status != StatusCompleted || !result.run.EndedAt.Equal(base.Add(time.Second)) {
		t.Fatalf("waited run = %#v", result.run)
	}
}

// 3. pause is immediate; only screen.send/sendLine block. A log issued while
// paused is recorded; the next send waits for resume.
func TestScenarioPauseOnlySendsBlock(t *testing.T) {
	base := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	clock := newFakeClock(base)
	host, release := holdHost("hold", 8)
	instance := newRuntime(t, host, Options{Now: clock.Now})

	run := submit(t, instance, "s1", `
		await nct.screen.send("hold");
		await nct.log("logged while paused");
		await nct.screen.send("gated");
	`)
	awaitWrite(t, host.writes, "hold")

	if err := instance.Pause(run.ID); err != nil {
		t.Fatalf("pause: %v", err)
	}
	requireStatus(t, instance, run.ID, StatusPaused)

	close(release)
	// Logging is not gated, so the line lands while the run is still paused.
	awaitLog(t, instance, run.ID, "logged while paused")
	requireStatus(t, instance, run.ID, StatusPaused)

	// The send after the log is held at the pause point.
	select {
	case event := <-host.writes:
		t.Fatalf("write %#v reached the Session while paused", event)
	case <-time.After(150 * time.Millisecond):
	}

	if err := instance.Resume(run.ID); err != nil {
		t.Fatalf("resume: %v", err)
	}
	requireStatus(t, instance, run.ID, StatusRunning)
	awaitWrite(t, host.writes, "gated")
	if event := awaitEvent(t, instance.Events(), run.ID); event.Status != StatusCompleted {
		t.Fatalf("event = %#v", event)
	}
}

// 4. pausing a queued run is rejected: it has no record yet.
func TestScenarioPauseQueuedRejected(t *testing.T) {
	base := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	clock := newFakeClock(base)
	host, release := holdHost("one", 8)
	instance := newRuntime(t, host, Options{Now: clock.Now})

	first := submit(t, instance, "s1", `await nct.screen.send("one");`)
	awaitWrite(t, host.writes, "one")
	queued := submit(t, instance, "s1", `await nct.screen.send("two");`)
	if err := instance.Pause(queued.ID); err != ErrConflict {
		t.Fatalf("Pause(queued) = %v, want ErrConflict", err)
	}

	outcome := startWait(instance, queued.ID)
	close(release)
	awaitWrite(t, host.writes, "two")
	if event := awaitEvent(t, instance.Events(), first.ID); event.Status != StatusCompleted {
		t.Fatalf("first event = %#v", event)
	}
	if result := requireWait(t, outcome); result.run.Status != StatusCompleted {
		t.Fatalf("queued run = %#v", result.run)
	}
}

// 5. stopping a queued run invalidates it with no record; a waiter sees a
// successful cancellation.
func TestScenarioStopQueuedInvalidates(t *testing.T) {
	base := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	clock := newFakeClock(base)
	host, release := holdHost("one", 8)
	instance := newRuntime(t, host, Options{Now: clock.Now})

	first := submit(t, instance, "s1", `await nct.screen.send("one");`)
	awaitWrite(t, host.writes, "one")
	queued := submit(t, instance, "s1", `await nct.screen.send("two");`)
	outcome := startWait(instance, queued.ID)

	if err := instance.Stop(queued.ID); err != nil {
		t.Fatalf("Stop(queued): %v", err)
	}
	if _, ok := instance.Lookup(queued.ID); ok {
		t.Fatal("a stopped queued run kept a record")
	}
	result := requireWait(t, outcome)
	if !result.run.Invalidated {
		t.Fatalf("waited cancelled run = %#v, want invalidated", result.run)
	}
	for _, record := range instance.Runs("s1") {
		if record.ID == queued.ID {
			t.Fatal("a stopped queued run was listed")
		}
	}

	close(release)
	awaitEvent(t, instance.Events(), first.ID)
}

// 6. stopping an active run fails it with the user-stop message.
func TestScenarioStopActive(t *testing.T) {
	base := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	clock := newFakeClock(base)
	host, release := holdHost("one", 8)
	instance := newRuntime(t, host, Options{Now: clock.Now})

	run := submit(t, instance, "s1", `await nct.screen.send("one");`)
	awaitWrite(t, host.writes, "one")
	outcome := startWait(instance, run.ID)
	if err := instance.Stop(run.ID); err != nil {
		t.Fatalf("Stop(active): %v", err)
	}
	result := requireWait(t, outcome)
	if result.run.Status != StatusFailed || result.run.Error != "Stopped by user" {
		t.Fatalf("stopped run = %#v", result.run)
	}
	close(release)
}

// 7. per-Session FIFO: one active run, the rest start in submission order.
func TestScenarioPerSessionFIFO(t *testing.T) {
	base := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	clock := newFakeClock(base)
	host, release := holdHost("one", 8)
	instance := newRuntime(t, host, Options{Now: clock.Now})

	first := submit(t, instance, "s1", `await nct.screen.send("one");`)
	awaitWrite(t, host.writes, "one")
	second := submit(t, instance, "s1", `await nct.screen.send("two");`)
	third := submit(t, instance, "s1", `await nct.screen.send("three");`)
	if len(instance.Runs("s1")) != 1 {
		t.Fatalf("active records = %d, want 1", len(instance.Runs("s1")))
	}

	close(release)
	// Host writes arrive in start order.
	awaitWrite(t, host.writes, "two")
	awaitWrite(t, host.writes, "three")
	for runID, event := range awaitEvents(t, instance.Events(),
		first.ID, second.ID, third.ID) {
		if event.Status != StatusCompleted {
			t.Fatalf("run %s event = %#v", runID, event)
		}
	}
}

// 8. a wait=true caller's deadline is caller-only: the run keeps running.
func TestScenarioCallerDeadlineKeepsRunRunning(t *testing.T) {
	base := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	clock := newFakeClock(base)
	host, release := holdHost("one", 8)
	instance := newRuntime(t, host, Options{Now: clock.Now})

	run := submit(t, instance, "s1", `await nct.screen.send("one");`)
	awaitWrite(t, host.writes, "one")

	ctx, cancel := context.WithCancel(context.Background())
	cancelled := make(chan error, 1)
	go func() {
		_, err := instance.Wait(ctx, run.ID)
		cancelled <- err
	}()
	cancel()
	select {
	case err := <-cancelled:
		if err != context.Canceled {
			t.Fatalf("Wait after cancel = %v, want context.Canceled", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("Wait did not return after the caller deadline")
	}
	requireStatus(t, instance, run.ID, StatusRunning)

	outcome := startWait(instance, run.ID)
	close(release)
	if result := requireWait(t, outcome); result.run.Status != StatusCompleted {
		t.Fatalf("run after caller deadline = %#v", result.run)
	}
}

// 9. a wait=false failure is visible only through the run record.
func TestScenarioAsyncFailureVisibleInList(t *testing.T) {
	base := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	clock := newFakeClock(base)
	host := &fakeHost{writes: make(chan writeEvent, 4)}
	instance := newRuntime(t, host, Options{Now: clock.Now})

	run := submit(t, instance, "s1", `throw new Error("boom");`)
	event := awaitEvent(t, instance.Events(), run.ID)
	if event.Status != StatusFailed || !strings.Contains(event.Error, "boom") {
		t.Fatalf("event = %#v", event)
	}
	records := instance.Runs("s1")
	if len(records) != 1 || records[0].Status != StatusFailed ||
		!strings.Contains(records[0].Error, "boom") {
		t.Fatalf("records = %#v", records)
	}
}

// 10. Session loss fails the active run and invalidates the queue.
func TestScenarioSessionLost(t *testing.T) {
	base := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	clock := newFakeClock(base)
	host, release := holdHost("one", 8)
	instance := newRuntime(t, host, Options{Now: clock.Now})

	active := submit(t, instance, "s1", `await nct.screen.send("one");`)
	awaitWrite(t, host.writes, "one")
	queued := submit(t, instance, "s1", `await nct.screen.send("two");`)
	activeWait := startWait(instance, active.ID)
	queuedWait := startWait(instance, queued.ID)

	instance.SessionClosed("s1")

	activeResult := requireWait(t, activeWait)
	if activeResult.run.Status != StatusFailed ||
		activeResult.run.Error != "Session disconnected" {
		t.Fatalf("active run = %#v", activeResult.run)
	}
	queuedResult := requireWait(t, queuedWait)
	if !queuedResult.run.Invalidated {
		t.Fatalf("queued run = %#v, want invalidated", queuedResult.run)
	}
	if _, ok := instance.Lookup(queued.ID); ok {
		t.Fatal("a queued run survived SessionClosed")
	}
	close(release)
}

// 11. Session replacement ends the old generation and the replacement starts
// with an empty queue.
func TestScenarioSessionReplaced(t *testing.T) {
	base := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	clock := newFakeClock(base)
	host, release := holdHost("one", 8)
	instance := newRuntime(t, host, Options{Now: clock.Now})

	oldActive := submit(t, instance, "s1", `await nct.screen.send("one");`)
	awaitWrite(t, host.writes, "one")
	oldQueued := submit(t, instance, "s1", `await nct.screen.send("stale");`)
	queuedWait := startWait(instance, oldQueued.ID)

	// A replacement ends the old Session; the new generation has no queue.
	instance.SessionClosed("s1")
	if result := requireWait(t, queuedWait); !result.run.Invalidated {
		t.Fatalf("old queued run = %#v, want invalidated", result.run)
	}

	replacement := submit(t, instance, "s1", `await nct.screen.send("fresh");`)
	awaitWrite(t, host.writes, "fresh")
	event := awaitEvent(t, instance.Events(), replacement.ID)
	if event.Status != StatusCompleted {
		t.Fatalf("replacement event = %#v", event)
	}
	if run, _ := instance.Lookup(oldActive.ID); run.Status != StatusFailed {
		t.Fatalf("old active run = %#v, want failed", run)
	}
	close(release)
}

// 12. Sessions run in parallel; pausing one does not stall the other.
func TestScenarioParallelSessions(t *testing.T) {
	base := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	clock := newFakeClock(base)
	releaseA := make(chan struct{})
	releaseB := make(chan struct{})
	host := &fakeHost{
		writes: make(chan writeEvent, 8),
		before: func(event writeEvent) {
			switch event.data {
			case "a":
				<-releaseA
			case "b":
				<-releaseB
			}
		},
	}
	instance := newRuntime(t, host, Options{Now: clock.Now})

	first := submit(t, instance, "s1", `await nct.screen.send("a");`)
	second := submit(t, instance, "s2", `await nct.screen.send("b");`)

	// Both reach the host without releasing either: the Sessions are parallel.
	seen := map[string]bool{}
	for len(seen) < 2 {
		select {
		case event := <-host.writes:
			seen[event.data] = true
		case <-time.After(20 * time.Second):
			t.Fatalf("timed out waiting for both Sessions; got %#v", seen)
		}
	}
	if !seen["a"] || !seen["b"] {
		t.Fatalf("writes = %#v", seen)
	}
	if err := instance.Pause(first.ID); err != nil {
		t.Fatalf("pause: %v", err)
	}
	requireStatus(t, instance, first.ID, StatusPaused)
	requireStatus(t, instance, second.ID, StatusRunning)
	if err := instance.Resume(first.ID); err != nil {
		t.Fatalf("resume: %v", err)
	}

	close(releaseA)
	close(releaseB)
	for runID, event := range awaitEvents(t, instance.Events(), first.ID, second.ID) {
		if event.Status != StatusCompleted {
			t.Fatalf("run %s event = %#v", runID, event)
		}
	}
}
