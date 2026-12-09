//go:build !ios && !android

package app

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	appmcp "github.com/mslxl/natcatty/application/mcp"
	appsession "github.com/mslxl/natcatty/application/session"
	"github.com/mslxl/natcatty/domain/model"
	domainvault "github.com/mslxl/natcatty/domain/vault"
	nctruntime "github.com/mslxl/natcatty/internal/nct/runtime"
)

// The connect lifecycle is driven directly through Observe, and the grace
// period runs on a manually advanced clock. No test sleeps: every wait is on a
// recorded submission, a fired timer registration, or a hard test deadline.

type fakeOnConnectClock struct {
	mu         sync.Mutex
	now        time.Time
	timers     []*fakeOnConnectTimer
	registered chan time.Duration
}

type fakeOnConnectTimer struct {
	deadline time.Time
	ch       chan time.Time
}

func newFakeOnConnectClock() *fakeOnConnectClock {
	return &fakeOnConnectClock{
		now:        time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC),
		registered: make(chan time.Duration, 16),
	}
}

func (c *fakeOnConnectClock) After(delay time.Duration) <-chan time.Time {
	ch := make(chan time.Time, 1)
	c.mu.Lock()
	c.timers = append(c.timers, &fakeOnConnectTimer{deadline: c.now.Add(delay), ch: ch})
	c.mu.Unlock()
	select {
	case c.registered <- delay:
	default:
	}
	return ch
}

func (c *fakeOnConnectClock) Advance(delta time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(delta)
	fired := make([]*fakeOnConnectTimer, 0, len(c.timers))
	remaining := c.timers[:0]
	for _, timer := range c.timers {
		if timer.deadline.After(c.now) {
			remaining = append(remaining, timer)
			continue
		}
		fired = append(fired, timer)
	}
	c.timers = remaining
	at := c.now
	c.mu.Unlock()
	for _, timer := range fired {
		timer.ch <- at
	}
}

func (c *fakeOnConnectClock) awaitRegistrations(t *testing.T, count int) {
	t.Helper()
	for index := 0; index < count; index++ {
		select {
		case <-c.registered:
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for %d grace-period registrations", count)
		}
	}
}

type fakeOnConnectVault struct {
	mu      sync.Mutex
	scripts []domainvault.Snippet
	byID    map[string]domainvault.Snippet
	hosts   []model.HostID
}

func (v *fakeOnConnectVault) HostConnectScripts(_ context.Context, hostID model.HostID) (
	[]string, []domainvault.Snippet, error) {

	v.mu.Lock()
	defer v.mu.Unlock()
	v.hosts = append(v.hosts, hostID)
	return nil, append([]domainvault.Snippet(nil), v.scripts...), nil
}

func (v *fakeOnConnectVault) GetScript(_ context.Context, id string) (domainvault.Snippet, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	script, ok := v.byID[id]
	if !ok {
		return domainvault.Snippet{}, errors.New("script not found")
	}
	return script, nil
}

type fakeOnConnectSubmission struct {
	request nctruntime.SubmitRequest
	run     nctruntime.Run
}

type fakeOnConnectRunner struct {
	mu          sync.Mutex
	next        int
	submissions []fakeOnConnectSubmission
	results     map[string]chan nctruntime.Run
	stops       []string
	submitted   chan fakeOnConnectSubmission
	stopped     chan string
}

func newFakeOnConnectRunner() *fakeOnConnectRunner {
	return &fakeOnConnectRunner{
		results:   map[string]chan nctruntime.Run{},
		submitted: make(chan fakeOnConnectSubmission, 32),
		stopped:   make(chan string, 32),
	}
}

func (r *fakeOnConnectRunner) Submit(_ context.Context,
	request nctruntime.SubmitRequest) (nctruntime.Run, error) {

	r.mu.Lock()
	r.next++
	run := nctruntime.Run{
		ID: fmt.Sprintf("run-%d", r.next), SessionID: request.SessionID,
		ScriptID: request.ScriptID, Status: nctruntime.StatusRunning,
	}
	r.results[run.ID] = make(chan nctruntime.Run, 1)
	submission := fakeOnConnectSubmission{request: request, run: run}
	r.submissions = append(r.submissions, submission)
	r.mu.Unlock()
	r.submitted <- submission
	return run, nil
}

func (r *fakeOnConnectRunner) Wait(ctx context.Context, runID string) (nctruntime.Run, error) {
	r.mu.Lock()
	result := r.results[runID]
	r.mu.Unlock()
	if result == nil {
		return nctruntime.Run{}, nctruntime.ErrNotFound
	}
	select {
	case run := <-result:
		return run, nil
	case <-ctx.Done():
		return nctruntime.Run{}, ctx.Err()
	}
}

func (r *fakeOnConnectRunner) Stop(runID string) error {
	r.mu.Lock()
	r.stops = append(r.stops, runID)
	r.mu.Unlock()
	select {
	case r.stopped <- runID:
	default:
	}
	return nil
}

func (r *fakeOnConnectRunner) complete(t *testing.T,
	submission fakeOnConnectSubmission, status nctruntime.Status) {

	t.Helper()
	r.mu.Lock()
	result := r.results[submission.run.ID]
	r.mu.Unlock()
	if result == nil {
		t.Fatalf("run %s has no result channel", submission.run.ID)
	}
	result <- nctruntime.Run{
		ID: submission.run.ID, SessionID: submission.run.SessionID, Status: status,
	}
}

func (r *fakeOnConnectRunner) nextSubmission(t *testing.T) fakeOnConnectSubmission {
	t.Helper()
	select {
	case submission := <-r.submitted:
		return submission
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for a trigger submission")
		return fakeOnConnectSubmission{}
	}
}

func (r *fakeOnConnectRunner) awaitStop(t *testing.T) string {
	t.Helper()
	select {
	case runID := <-r.stopped:
		return runID
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for the trigger batch to stop its run")
		return ""
	}
}

func (r *fakeOnConnectRunner) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.submissions)
}

func onConnectScript(id string) domainvault.Snippet {
	return domainvault.Snippet{
		ID:       id,
		Label:    id,
		Command:  "await nct.log(" + fmt.Sprintf("%q", id) + ");",
		Kind:     domainvault.SnippetKindScript,
		Language: domainvault.ScriptLanguageJavaScript,
		Trigger:  domainvault.ScriptTriggerOnConnect,
	}
}

func activeConnectEvent(sessionID, hostID string, manual bool) scriptConnectEvent {
	return scriptConnectEvent{
		SessionID: sessionID, HostID: hostID,
		Status:          appsession.StatusRunning,
		Connection:      appsession.ConnectionStatusActive,
		ManualReconnect: manual,
	}
}

func reconnectingEvent(sessionID, hostID string) scriptConnectEvent {
	return scriptConnectEvent{
		SessionID: sessionID, HostID: hostID,
		Status:     appsession.StatusRunning,
		Connection: appsession.ConnectionStatusReconnecting,
	}
}

func TestOnConnectTriggersRunSequenceAfterGrace(t *testing.T) {
	clock := newFakeOnConnectClock()
	vault := &fakeOnConnectVault{scripts: []domainvault.Snippet{
		onConnectScript("global"), onConnectScript("group"), onConnectScript("host"),
	}}
	runner := newFakeOnConnectRunner()
	triggers := newOnConnectTriggers(runner, vault,
		func() appmcp.Mode { return appmcp.ModeConfirm },
		onConnectOptions{Clock: clock})

	triggers.Observe(activeConnectEvent("session-1", "host-1", false))
	clock.awaitRegistrations(t, 1)
	if got := runner.count(); got != 0 {
		t.Fatalf("submissions before the grace period = %d, want 0", got)
	}

	clock.Advance(onConnectGrace)

	first := runner.nextSubmission(t)
	if first.request.ScriptID != "global" {
		t.Fatalf("first script = %q, want global", first.request.ScriptID)
	}
	if first.request.SessionID != "session-1" || first.request.HostID != "host-1" {
		t.Fatalf("first request = %#v", first.request)
	}
	if first.request.Observer {
		t.Fatal("confirm-mode trigger run was marked observer")
	}
	runner.complete(t, first, nctruntime.StatusCompleted)

	second := runner.nextSubmission(t)
	if second.request.ScriptID != "group" {
		t.Fatalf("second script = %q, want group", second.request.ScriptID)
	}
	runner.complete(t, second, nctruntime.StatusCompleted)

	third := runner.nextSubmission(t)
	if third.request.ScriptID != "host" {
		t.Fatalf("third script = %q, want host", third.request.ScriptID)
	}

	vault.mu.Lock()
	hosts := append([]model.HostID(nil), vault.hosts...)
	vault.mu.Unlock()
	if len(hosts) != 1 || hosts[0] != "host-1" {
		t.Fatalf("resolved hosts = %v, want [host-1]", hosts)
	}
}

func TestOnConnectTriggersCancelStopsBatch(t *testing.T) {
	clock := newFakeOnConnectClock()
	vault := &fakeOnConnectVault{scripts: []domainvault.Snippet{
		onConnectScript("one"), onConnectScript("two"), onConnectScript("three"),
	}}
	runner := newFakeOnConnectRunner()
	triggers := newOnConnectTriggers(runner, vault, nil, onConnectOptions{Clock: clock})

	triggers.Observe(activeConnectEvent("session-1", "host-1", false))
	clock.awaitRegistrations(t, 1)
	clock.Advance(onConnectGrace)
	first := runner.nextSubmission(t)

	triggers.Cancel("session-1")
	if stopped := runner.awaitStop(t); stopped != first.run.ID {
		t.Fatalf("stopped run = %q, want %q", stopped, first.run.ID)
	}
	// The first run's Wait returns through the cancelled batch context; no
	// later script is submitted.
	deadline := time.After(150 * time.Millisecond)
	for {
		select {
		case submission := <-runner.submitted:
			t.Fatalf("script %q was submitted after Cancel", submission.request.ScriptID)
		case <-deadline:
			return
		}
	}
}

func TestOnConnectTriggersReconnectDuringGraceCancelsSequence(t *testing.T) {
	clock := newFakeOnConnectClock()
	vault := &fakeOnConnectVault{scripts: []domainvault.Snippet{onConnectScript("setup")}}
	runner := newFakeOnConnectRunner()
	triggers := newOnConnectTriggers(runner, vault, nil, onConnectOptions{Clock: clock})

	triggers.Observe(activeConnectEvent("session-1", "host-1", false))
	clock.awaitRegistrations(t, 1)

	// The transport drops before the grace elapses; an automatic reconnect
	// follows. The pending sequence must not run against the replacement.
	triggers.Observe(reconnectingEvent("session-1", "host-1"))
	clock.Advance(onConnectGrace)
	triggers.Observe(activeConnectEvent("session-1", "host-1", false))

	deadline := time.After(150 * time.Millisecond)
	for {
		select {
		case submission := <-runner.submitted:
			t.Fatalf("script %q ran after a reconnect during grace", submission.request.ScriptID)
		case <-deadline:
			return
		}
	}
}

func TestOnConnectTriggersAutoReconnectSuppressesAndManualReruns(t *testing.T) {
	clock := newFakeOnConnectClock()
	vault := &fakeOnConnectVault{scripts: []domainvault.Snippet{onConnectScript("setup")}}
	runner := newFakeOnConnectRunner()
	triggers := newOnConnectTriggers(runner, vault,
		func() appmcp.Mode { return appmcp.ModeAuto }, onConnectOptions{Clock: clock})

	triggers.Observe(activeConnectEvent("session-1", "host-1", false))
	clock.awaitRegistrations(t, 1)
	clock.Advance(onConnectGrace)
	first := runner.nextSubmission(t)
	runner.complete(t, first, nctruntime.StatusCompleted)

	// An automatic reconnect is the same connection decision: no replay.
	triggers.Observe(reconnectingEvent("session-1", "host-1"))
	triggers.Observe(activeConnectEvent("session-1", "host-1", false))
	if got := runner.count(); got != 1 {
		t.Fatalf("automatic reconnect ran the sequence again: %d submissions", got)
	}

	// A manual reconnect resets the consumed state and runs it again.
	triggers.Observe(reconnectingEvent("session-1", "host-1"))
	triggers.Observe(activeConnectEvent("session-1", "host-1", true))
	clock.awaitRegistrations(t, 1)
	clock.Advance(onConnectGrace)
	second := runner.nextSubmission(t)
	if second.request.ScriptID != "setup" {
		t.Fatalf("manual reconnect script = %q, want setup", second.request.ScriptID)
	}
}

func TestOnConnectTriggersFreshDisconnectResetsState(t *testing.T) {
	clock := newFakeOnConnectClock()
	vault := &fakeOnConnectVault{scripts: []domainvault.Snippet{onConnectScript("setup")}}
	runner := newFakeOnConnectRunner()
	triggers := newOnConnectTriggers(runner, vault, nil, onConnectOptions{Clock: clock})

	triggers.Observe(activeConnectEvent("session-1", "host-1", false))
	clock.awaitRegistrations(t, 1)
	clock.Advance(onConnectGrace)
	first := runner.nextSubmission(t)
	runner.complete(t, first, nctruntime.StatusCompleted)

	triggers.Observe(scriptConnectEvent{
		SessionID: "session-1", Status: appsession.StatusClosed,
		Connection: appsession.ConnectionStatusActive,
	})
	triggers.Observe(activeConnectEvent("session-1", "host-1", false))
	clock.awaitRegistrations(t, 1)
	clock.Advance(onConnectGrace)
	second := runner.nextSubmission(t)
	if second.request.ScriptID != "setup" {
		t.Fatalf("fresh-disconnect script = %q, want setup", second.request.ScriptID)
	}
}

func TestOnConnectTriggersSessionsRunIndependently(t *testing.T) {
	clock := newFakeOnConnectClock()
	vault := &fakeOnConnectVault{scripts: []domainvault.Snippet{onConnectScript("setup")}}
	runner := newFakeOnConnectRunner()
	triggers := newOnConnectTriggers(runner, vault, nil, onConnectOptions{Clock: clock})

	triggers.Observe(activeConnectEvent("session-1", "host-1", false))
	triggers.Observe(activeConnectEvent("session-2", "host-2", false))
	clock.awaitRegistrations(t, 2)
	clock.Advance(onConnectGrace)

	seen := map[string]bool{}
	for index := 0; index < 2; index++ {
		submission := runner.nextSubmission(t)
		seen[submission.request.SessionID] = true
	}
	if !seen["session-1"] || !seen["session-2"] {
		t.Fatalf("submissions = %v, want both Sessions", seen)
	}
}

func TestOnConnectTriggersUseStoredPermissionMode(t *testing.T) {
	clock := newFakeOnConnectClock()
	vault := &fakeOnConnectVault{scripts: []domainvault.Snippet{onConnectScript("setup")}}
	runner := newFakeOnConnectRunner()
	triggers := newOnConnectTriggers(runner, vault,
		func() appmcp.Mode { return appmcp.ModeObserver },
		onConnectOptions{Clock: clock})

	triggers.Observe(activeConnectEvent("session-1", "host-1", false))
	clock.awaitRegistrations(t, 1)
	clock.Advance(onConnectGrace)
	submission := runner.nextSubmission(t)
	if !submission.request.Observer {
		t.Fatal("observer-mode trigger run was not marked observer")
	}
}

func TestOnConnectTriggersAppendPendingRunAfterConnect(t *testing.T) {
	clock := newFakeOnConnectClock()
	pending := onConnectScript("pending")
	vault := &fakeOnConnectVault{
		scripts: []domainvault.Snippet{onConnectScript("global")},
		byID:    map[string]domainvault.Snippet{"pending": pending},
	}
	runner := newFakeOnConnectRunner()
	triggers := newOnConnectTriggers(runner, vault, nil, onConnectOptions{Clock: clock})

	triggers.QueueRunAfterConnect("session-1", "pending")
	triggers.Observe(activeConnectEvent("session-1", "host-1", false))
	clock.awaitRegistrations(t, 1)
	clock.Advance(onConnectGrace)

	first := runner.nextSubmission(t)
	if first.request.ScriptID != "global" {
		t.Fatalf("first script = %q, want global", first.request.ScriptID)
	}
	runner.complete(t, first, nctruntime.StatusCompleted)
	second := runner.nextSubmission(t)
	if second.request.ScriptID != "pending" {
		t.Fatalf("appended script = %q, want pending", second.request.ScriptID)
	}
}

func TestOnConnectTriggersPendingDoesNotDuplicateResolvedScript(t *testing.T) {
	clock := newFakeOnConnectClock()
	vault := &fakeOnConnectVault{
		scripts: []domainvault.Snippet{onConnectScript("global")},
		byID:    map[string]domainvault.Snippet{"global": onConnectScript("global")},
	}
	runner := newFakeOnConnectRunner()
	triggers := newOnConnectTriggers(runner, vault, nil, onConnectOptions{Clock: clock})

	triggers.QueueRunAfterConnect("session-1", "global")
	triggers.Observe(activeConnectEvent("session-1", "host-1", false))
	clock.awaitRegistrations(t, 1)
	clock.Advance(onConnectGrace)

	first := runner.nextSubmission(t)
	runner.complete(t, first, nctruntime.StatusCompleted)
	deadline := time.After(150 * time.Millisecond)
	for {
		select {
		case submission := <-runner.submitted:
			t.Fatalf("duplicate script %q was submitted", submission.request.ScriptID)
		case <-deadline:
			return
		}
	}
}
