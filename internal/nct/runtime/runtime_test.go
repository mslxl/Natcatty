package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/mslxl/natcatty/internal/nct/worker"
)

// TestMain turns the test binary into a real worker when the supervisor
// re-executes it with the hidden argument, mirroring how main dispatches
// worker mode before the desktop app starts.
func TestMain(m *testing.M) {
	if os.Getenv("NATCATTY_TEST_WORKER_BLOCK") == "1" {
		// The start-limit test needs a process that starts but never reports a
		// heartbeat. A long timer keeps the Go runtime from declaring a
		// deadlock before the supervisor kills it.
		<-time.After(time.Hour)
		os.Exit(0)
	}
	if os.Getenv("NATCATTY_TEST_WORKER_CRASH") == "1" {
		os.Exit(3)
	}
	if worker.IsInvocation(os.Args) {
		os.Exit(worker.Main(context.Background(), os.Stdin, os.Stdout))
	}
	os.Exit(m.Run())
}

type writeEvent struct {
	session string
	data    string
}

// fakeHost records Session writes and can block one write so a test can hold a
// run open deterministically.
type fakeHost struct {
	writes      chan writeEvent
	before      func(writeEvent)
	logs        chan string
	disconnects chan string
	meta        SessionMetadata
}

func (h *fakeHost) Write(sessionID string, data []byte) error {
	event := writeEvent{session: sessionID, data: string(data)}
	h.writes <- event
	if h.before != nil {
		h.before(event)
	}
	return nil
}

func (h *fakeHost) Metadata(string) (SessionMetadata, error) {
	return h.meta, nil
}

func (h *fakeHost) StartLog(_, path string) (string, error) {
	if h.logs != nil {
		h.logs <- "start:" + path
	}
	return path, nil
}

func (h *fakeHost) StopLog(string) error {
	if h.logs != nil {
		h.logs <- "stop"
	}
	return nil
}

func (h *fakeHost) Disconnect(string) error {
	if h.disconnects != nil {
		h.disconnects <- "closed"
	}
	return nil
}

func newRuntime(t *testing.T, host Host, opts Options) *Runtime {
	t.Helper()
	opts.Host = host
	instance := New(opts)
	t.Cleanup(instance.Close)
	return instance
}

func submit(t *testing.T, instance *Runtime, sessionID, source string) Run {
	t.Helper()
	run, err := instance.Submit(context.Background(), SubmitRequest{
		ScriptID: "script-" + sessionID, SnippetID: "script-" + sessionID,
		SessionID: sessionID, ScriptLabel: "test script",
		Language: "javascript", Source: source,
	})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	return run
}

func awaitWrite(t *testing.T, writes <-chan writeEvent, want string) writeEvent {
	t.Helper()
	select {
	case event := <-writes:
		if event.data != want {
			t.Fatalf("write = %q, want %q", event.data, want)
		}
		return event
	case <-time.After(20 * time.Second):
		t.Fatalf("timed out waiting for write %q", want)
		return writeEvent{}
	}
}

func awaitString(t *testing.T, values <-chan string) string {
	t.Helper()
	select {
	case value := <-values:
		return value
	case <-time.After(20 * time.Second):
		t.Fatal("timed out waiting for a host call")
		return ""
	}
}

func awaitEvent(t *testing.T, events <-chan Event, runID string) Event {
	t.Helper()
	return awaitEvents(t, events, runID)[runID]
}

// awaitEvents collects one terminal event per run id without discarding an
// event that belongs to a later assertion. Runs on different workers can reach
// the channel in any order.
func awaitEvents(t *testing.T, events <-chan Event, runIDs ...string) map[string]Event {
	t.Helper()
	wanted := make(map[string]bool, len(runIDs))
	for _, id := range runIDs {
		wanted[id] = true
	}
	got := make(map[string]Event, len(runIDs))
	timeout := time.After(20 * time.Second)
	for len(got) < len(wanted) {
		select {
		case event := <-events:
			if wanted[event.RunID] {
				got[event.RunID] = event
			}
		case <-timeout:
			t.Fatalf("timed out waiting for runs %v; got %#v", runIDs, got)
		}
	}
	return got
}

// TestScriptRunWritesSessionBytesAndLogs is the seam-2 proof: the real
// supervisor re-executes the test binary, the worker runs the source through
// the engine, and the bytes and logs reach the fake Session host.
func TestScriptRunWritesSessionBytesAndLogs(t *testing.T) {
	host := &fakeHost{writes: make(chan writeEvent, 8)}
	instance := newRuntime(t, host, Options{})

	run := submit(t, instance, "session-a", `
		await nct.screen.send("hello");
		await nct.screen.sendLine("line");
		await nct.log("script log");
		console.log("console log");
	`)
	awaitWrite(t, host.writes, "hello")
	awaitWrite(t, host.writes, "line\r")
	event := awaitEvent(t, instance.Events(), run.ID)
	if event.Status != StatusCompleted {
		t.Fatalf("event = %#v, want completed", event)
	}

	records := instance.Runs("session-a")
	if len(records) != 1 {
		t.Fatalf("runs = %#v, want one record", records)
	}
	record := records[0]
	if record.Status != StatusCompleted || record.ScriptID != "script-session-a" ||
		record.ScriptLabel != "test script" || record.Kind != "script" {
		t.Fatalf("record = %#v", record)
	}
	if len(record.Logs) != 2 || record.Logs[0].Message != "script log" ||
		record.Logs[1].Message != "console log" {
		t.Fatalf("logs = %#v", record.Logs)
	}
}

// TestPerSessionFIFOAndQueuedRunsAreNotListed holds the first run open, proves
// a second run is queued and invisible, then lets the queue drain in order.
func TestPerSessionFIFOAndQueuedRunsAreNotListed(t *testing.T) {
	release := make(chan struct{})
	host := &fakeHost{
		writes: make(chan writeEvent),
		before: func(event writeEvent) {
			if event.data == "one" {
				<-release
			}
		},
	}
	instance := newRuntime(t, host, Options{})

	first := submit(t, instance, "session-a", `await nct.screen.send("one");`)
	awaitWrite(t, host.writes, "one")

	second := submit(t, instance, "session-a", `await nct.screen.send("two");`)
	if queued, ok := instance.Lookup(second.ID); !ok || queued.Status != StatusQueued {
		t.Fatalf("second run = %#v, want queued", queued)
	}
	if records := instance.Runs(""); len(records) != 1 || records[0].ID != first.ID {
		t.Fatalf("runs = %#v, want only the active run", records)
	}
	if err := instance.Stop(second.ID); err != nil {
		t.Fatalf("stop queued run: %v", err)
	}
	if _, ok := instance.Lookup(second.ID); ok {
		t.Fatal("a stopped queued run kept a record")
	}

	third := submit(t, instance, "session-a", `await nct.screen.send("three");`)
	fourth := submit(t, instance, "session-a", `await nct.screen.send("four");`)
	close(release)

	awaitWrite(t, host.writes, "three")
	awaitWrite(t, host.writes, "four")
	for runID, event := range awaitEvents(t, instance.Events(), first.ID, third.ID, fourth.ID) {
		if event.Status != StatusCompleted {
			t.Fatalf("run %s event = %#v", runID, event)
		}
	}
	if records := instance.Runs("session-a"); len(records) != 3 {
		t.Fatalf("records = %d, want 3 (queued run was invalidated)", len(records))
	}
}

// TestParallelSessionsRunIndependently proves two Sessions do not serialise:
// both writes arrive before either run is released.
func TestParallelSessionsRunIndependently(t *testing.T) {
	release := make(chan struct{})
	host := &fakeHost{
		writes: make(chan writeEvent),
		before: func(writeEvent) { <-release },
	}
	instance := newRuntime(t, host, Options{})

	first := submit(t, instance, "session-a", `await nct.screen.send("a");`)
	second := submit(t, instance, "session-b", `await nct.screen.send("b");`)
	// Both runs reach their host write before either is released; the arrival
	// order across two workers is not significant.
	var writes []writeEvent
	for len(writes) < 2 {
		select {
		case event := <-host.writes:
			writes = append(writes, event)
		case <-time.After(20 * time.Second):
			t.Fatalf("timed out waiting for both writes; got %#v", writes)
		}
	}
	bySession := map[string]string{}
	for _, event := range writes {
		bySession[event.session] = event.data
	}
	if bySession["session-a"] != "a" || bySession["session-b"] != "b" {
		t.Fatalf("writes = %#v", bySession)
	}
	close(release)
	for runID, event := range awaitEvents(t, instance.Events(), first.ID, second.ID) {
		if event.Status != StatusCompleted {
			t.Fatalf("run %s event = %#v", runID, event)
		}
	}
}

// TestStopRunningRunFailsWithUserErrorAndReleasesQueue covers the active stop
// path: the run is failed with the original message and the Session's next
// queued run starts.
func TestStopRunningRunFailsWithUserErrorAndReleasesQueue(t *testing.T) {
	release := make(chan struct{})
	host := &fakeHost{
		writes: make(chan writeEvent),
		before: func(event writeEvent) {
			if event.data == "one" {
				<-release
			}
		},
	}
	instance := newRuntime(t, host, Options{})

	first := submit(t, instance, "session-a", `await nct.screen.send("one");`)
	awaitWrite(t, host.writes, "one")
	if err := instance.Stop(first.ID); err != nil {
		t.Fatalf("stop: %v", err)
	}
	event := awaitEvent(t, instance.Events(), first.ID)
	if event.Status != StatusFailed || event.Error != "Stopped by user" {
		t.Fatalf("event = %#v", event)
	}

	next := submit(t, instance, "session-a", `await nct.screen.send("two");`)
	close(release)
	awaitWrite(t, host.writes, "two")
	if event := awaitEvent(t, instance.Events(), next.ID); event.Status != StatusCompleted {
		t.Fatalf("next event = %#v", event)
	}
}

// TestStopUnknownAndTerminalRunErrors pins the run-control error contract.
func TestStopUnknownAndTerminalRunErrors(t *testing.T) {
	host := &fakeHost{writes: make(chan writeEvent, 4)}
	instance := newRuntime(t, host, Options{})

	if err := instance.Stop("missing"); err != ErrNotFound {
		t.Fatalf("Stop(missing) = %v, want ErrNotFound", err)
	}
	run := submit(t, instance, "session-a", `await nct.screen.send("done");`)
	awaitWrite(t, host.writes, "done")
	awaitEvent(t, instance.Events(), run.ID)
	if err := instance.Stop(run.ID); err != ErrConflict {
		t.Fatalf("Stop(completed) = %v, want ErrConflict", err)
	}
}

// TestScriptErrorFailsTheRun proves a script exception is the run's error and
// leaves the Session queue usable.
func TestScriptErrorFailsTheRun(t *testing.T) {
	host := &fakeHost{writes: make(chan writeEvent, 4)}
	instance := newRuntime(t, host, Options{})

	run := submit(t, instance, "session-a", `throw new Error("boom");`)
	event := awaitEvent(t, instance.Events(), run.ID)
	if event.Status != StatusFailed || !strings.Contains(event.Error, "boom") {
		t.Fatalf("event = %#v", event)
	}
	records := instance.Runs("session-a")
	if len(records) != 1 || records[0].Status != StatusFailed ||
		!strings.Contains(records[0].Error, "boom") {
		t.Fatalf("records = %#v", records)
	}
}

// TestSessionClosedFailsActiveAndInvalidatesQueued covers the lifecycle port.
func TestSessionClosedFailsActiveAndInvalidatesQueued(t *testing.T) {
	release := make(chan struct{})
	host := &fakeHost{
		writes: make(chan writeEvent),
		before: func(event writeEvent) {
			if event.data == "one" {
				<-release
			}
		},
	}
	instance := newRuntime(t, host, Options{})

	active := submit(t, instance, "session-a", `await nct.screen.send("one");`)
	awaitWrite(t, host.writes, "one")
	queued := submit(t, instance, "session-a", `await nct.screen.send("two");`)
	instance.SessionClosed("session-a")
	event := awaitEvent(t, instance.Events(), active.ID)
	if event.Status != StatusFailed || event.Error != "Session disconnected" {
		t.Fatalf("event = %#v", event)
	}
	if _, ok := instance.Lookup(queued.ID); ok {
		t.Fatal("a queued run survived SessionClosed")
	}
	close(release)
}

// TestRunsAreNewestFirstAndRetentionKeepsNewest200 pins the listing order and
// the terminal-record bound without spawning workers.
func TestRunsAreNewestFirstAndRetentionKeepsNewest200(t *testing.T) {
	base := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	instance := New(Options{Now: func() time.Time { return base }})
	t.Cleanup(instance.Close)

	instance.mu.Lock()
	for index := 0; index < 205; index++ {
		run := &Run{
			ID:        fmt.Sprintf("run-%03d", index),
			SessionID: "session-a",
			Status:    StatusCompleted,
			StartedAt: base.Add(time.Duration(index) * time.Second),
			EndedAt:   base.Add(time.Duration(index) * time.Second),
		}
		instance.runs[run.ID] = run
		instance.markTerminalLocked(run)
	}
	instance.mu.Unlock()

	if _, ok := instance.Lookup("run-004"); ok {
		t.Fatal("retention kept an old terminal run")

	}
	if _, ok := instance.Lookup("run-005"); !ok {
		t.Fatal("retention dropped a run inside the newest 200")
	}
	records := instance.Runs("")
	if len(records) != terminalRunLimit {
		t.Fatalf("runs = %d, want %d", len(records), terminalRunLimit)
	}
	if records[0].ID != "run-204" || records[len(records)-1].ID != "run-005" {
		t.Fatalf("order = %s..%s, want newest first", records[0].ID, records[len(records)-1].ID)
	}
}

// TestScriptRunRemainingAPIsReachTheAppAndUpdateProgress runs the extended nct
// surface through the real worker: metadata and progress touch the run record,
// clear writes the reset sequence, and logging/disconnect reach the host.
func TestScriptRunRemainingAPIsReachTheAppAndUpdateProgress(t *testing.T) {
	host := &fakeHost{
		writes:      make(chan writeEvent, 8),
		logs:        make(chan string, 8),
		disconnects: make(chan string, 2),
		meta: SessionMetadata{
			Connected: true, Name: "Session A",
			Hostname: "host.example", Username: "alice",
		},
	}
	instance := newRuntime(t, host, Options{})

	run := submit(t, instance, "session-a", `
		await nct.screen.send(nct.session.name);
		await nct.screen.clear();
		await nct.session.startLog("/tmp/run.log");
		await nct.session.stopLog();
		await nct.session.disconnect();
		nct.progress.start("steps", 4);
		nct.progress.set(2, "half");
		nct.progress.step("more");
		nct.progress.done();
	`)
	awaitWrite(t, host.writes, "Session A")
	awaitWrite(t, host.writes, "\x1b[2J\x1b[H")
	if got := awaitString(t, host.logs); got != "start:/tmp/run.log" {
		t.Fatalf("startLog = %q", got)
	}
	if got := awaitString(t, host.logs); got != "stop" {
		t.Fatalf("stopLog = %q", got)
	}
	if got := awaitString(t, host.disconnects); got != "closed" {
		t.Fatalf("disconnect = %q", got)
	}
	event := awaitEvent(t, instance.Events(), run.ID)
	if event.Status != StatusCompleted {
		t.Fatalf("event = %#v, want completed", event)
	}

	records := instance.Runs("session-a")
	if len(records) != 1 {
		t.Fatalf("runs = %#v, want one", records)
	}
	record := records[0]
	if record.ProgressMode != "determinate" || record.ProgressLabel != "steps" ||
		record.ProgressTotal != 4 || record.ProgressCurrent != 4 ||
		record.StepIndex != 4 || record.TotalSteps != 4 ||
		record.ActivityLabel != "more" {
		t.Fatalf("progress record = %#v", record)
	}
}

// TestObserverModeBlocksWriteMethodsButAllowsTheRest pins the app-side observer
// enforcement. The five write methods are rejected before touching the host;
// metadata reads, stopLog, logging, and progress still run.
func TestObserverModeBlocksWriteMethodsButAllowsTheRest(t *testing.T) {
	host := &fakeHost{
		writes:      make(chan writeEvent, 4),
		logs:        make(chan string, 4),
		disconnects: make(chan string, 2),
	}
	instance := newRuntime(t, host, Options{})
	run := &Run{
		ID: "run-observer", SessionID: "session-a",
		Status: StatusRunning, Observer: true, ProgressMode: "activity",
	}
	instance.mu.Lock()
	instance.runs[run.ID] = run
	instance.mu.Unlock()

	for _, method := range []string{
		"screen.send", "screen.sendLine", "screen.clear",
		"session.startLog", "session.disconnect",
	} {
		_, err := instance.hostCall(run, method, json.RawMessage(`{"value":"x"}`))
		if err == nil || !strings.Contains(err.Error(),
			"Observer mode: "+method+" is disabled") {
			t.Fatalf("%s error = %v, want an observer block", method, err)
		}
	}
	select {
	case event := <-host.writes:
		t.Fatalf("an observer-blocked method wrote %#v", event)
	default:
	}
	select {
	case write := <-host.logs:
		t.Fatalf("an observer-blocked method logged %q", write)
	default:
	}
	select {
	case <-host.disconnects:
		t.Fatal("an observer-blocked method disconnected the Session")
	default:
	}

	for _, call := range []struct{ method, value string }{
		{"session.metadata", "name"},
		{"session.stopLog", ""},
		{"log", "allowed"},
		{"console.log", "allowed"},
		{"progress.step", `{"detail":"allowed"}`},
	} {
		if _, err := instance.hostCall(run, call.method, mustParams(t, call.value)); err != nil {
			t.Fatalf("%s = %v, want it allowed in observer mode", call.method, err)
		}
	}
	if record := instance.Runs("session-a"); len(record) != 1 ||
		record[0].ProgressCurrent != 1 {
		t.Fatalf("progress was not recorded in observer mode: %#v", record)
	}
}

func mustParams(t *testing.T, value string) json.RawMessage {
	t.Helper()
	encoded, err := json.Marshal(map[string]string{"value": value})
	if err != nil {
		t.Fatalf("marshal params: %v", err)
	}
	return encoded
}
