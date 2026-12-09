package runtime

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mslxl/natcatty/internal/nct/screen"
)

// fakeScreenHost is a fake Session host with the screen surface: it seeds each
// run from a scripted viewport and keeps the real buffer/wait manager behind
// it, so these tests exercise the supervisor-to-worker wire end to end without
// sleeping for output.
type fakeScreenHost struct {
	writes  chan writeEvent
	screens *screen.Manager
	seed    string
	state   screen.State
	text    screen.Text
	waiting chan struct{}
	onWrite func(writeEvent)

	mu          sync.Mutex
	began       []string
	invalidated []string
	consumed    []int
	getTextArgs []rowWindow
}

type rowWindow struct {
	start int
	end   int
}

func newFakeScreenHost(seed string, state screen.State) *fakeScreenHost {
	return &fakeScreenHost{
		writes:  make(chan writeEvent, 8),
		screens: screen.NewManager(nil, nil),
		seed:    seed,
		state:   state,
		waiting: make(chan struct{}, 8),
	}
}

func (h *fakeScreenHost) Write(sessionID string, data []byte) error {
	event := writeEvent{session: sessionID, data: string(data)}
	h.writes <- event
	if h.onWrite != nil {
		h.onWrite(event)
	}
	return nil
}

func (h *fakeScreenHost) BeginRun(sessionID string) (screen.State, error) {
	h.mu.Lock()
	h.began = append(h.began, sessionID)
	h.mu.Unlock()
	h.screens.Buffer(sessionID).Seed(h.seed, "", "")
	return h.state, nil
}

func (h *fakeScreenHost) OutputLength(sessionID string) int {
	return h.screens.Buffer(sessionID).Len()
}

func (h *fakeScreenHost) InvalidateStartupSeed(sessionID string) {
	h.mu.Lock()
	h.invalidated = append(h.invalidated, sessionID)
	h.mu.Unlock()
	h.screens.Buffer(sessionID).InvalidateStartupSeed()
}

func (h *fakeScreenHost) ConsumeThroughAbsolute(sessionID string, absolute int) {
	h.mu.Lock()
	h.consumed = append(h.consumed, absolute)
	h.mu.Unlock()
	h.screens.Buffer(sessionID).ConsumeThroughAbsolute(absolute)
}

func (h *fakeScreenHost) Wait(ctx context.Context, sessionID string,
	request screen.WaitRequest) (screen.WaitResult, error) {
	select {
	case h.waiting <- struct{}{}:
	default:
	}
	return h.screens.Wait(ctx, sessionID, request)
}

func (h *fakeScreenHost) GetText(sessionID string, startRow, endRow int) (screen.Text, error) {
	h.mu.Lock()
	h.getTextArgs = append(h.getTextArgs, rowWindow{start: startRow, end: endRow})
	h.mu.Unlock()
	return h.text, nil
}

func (h *fakeScreenHost) CloseSession(sessionID string) {
	h.screens.Remove(sessionID)
}

func runLogs(t *testing.T, instance *Runtime, sessionID string) []string {
	t.Helper()
	runs := instance.Runs(sessionID)
	if len(runs) == 0 {
		t.Fatalf("no runs for %s", sessionID)
	}
	messages := make([]string, len(runs[0].Logs))
	for index, entry := range runs[0].Logs {
		messages[index] = entry.Message
	}
	return messages
}

func requireLogs(t *testing.T, instance *Runtime, sessionID string, want ...string) {
	t.Helper()
	got := runLogs(t, instance, sessionID)
	if len(got) != len(want) {
		t.Fatalf("logs = %#v, want %#v", got, want)
	}
	for index := range want {
		if got[index] != want[index] {
			t.Fatalf("log %d = %q, want %q", index, got[index], want[index])
		}
	}
}

func TestScriptWaitsOnSeededViewport(t *testing.T) {
	host := newFakeScreenHost("hello\nworld", screen.State{Rows: 24, Cols: 80, CurrentRow: 1})
	instance := newRuntime(t, host, Options{})

	run := submit(t, instance, "session-a", `
		await nct.log(nct.screen.rows + "x" + nct.screen.cols + "@" + nct.screen.currentRow);
		await nct.log(await nct.screen.waitForText("world"));
	`)
	if event := awaitEvent(t, instance.Events(), run.ID); event.Status != StatusCompleted {
		t.Fatalf("event = %#v", event)
	}
	requireLogs(t, instance, "session-a", "24x80@1", "world")
	if len(host.began) != 1 || host.began[0] != "session-a" {
		t.Fatalf("BeginRun calls = %#v", host.began)
	}
}

func TestScriptWaitForPromptUsesStartupPrompt(t *testing.T) {
	host := newFakeScreenHost("login banner\nroot# ", screen.State{Rows: 24, Cols: 80})
	instance := newRuntime(t, host, Options{})

	run := submit(t, instance, "session-a", `
		await nct.log(String(await nct.screen.waitForPrompt()));
	`)
	if event := awaitEvent(t, instance.Events(), run.ID); event.Status != StatusCompleted {
		t.Fatalf("event = %#v", event)
	}
	requireLogs(t, instance, "session-a", "0")
}

func TestScriptWaitForAnyAndRegex(t *testing.T) {
	host := newFakeScreenHost("alpha\nbeta", screen.State{Rows: 24, Cols: 80})
	instance := newRuntime(t, host, Options{})

	anyRun := submit(t, instance, "session-any", `
		await nct.log(String(await nct.screen.waitForAny(["nope", "beta"])));
	`)
	if event := awaitEvent(t, instance.Events(), anyRun.ID); event.Status != StatusCompleted {
		t.Fatalf("any event = %#v", event)
	}
	requireLogs(t, instance, "session-any", "1")

	regexRun := submit(t, instance, "session-regex", `
		await nct.log(await nct.screen.waitForRegex("alpha.*beta"));
	`)
	if event := awaitEvent(t, instance.Events(), regexRun.ID); event.Status != StatusCompleted {
		t.Fatalf("regex event = %#v", event)
	}
	requireLogs(t, instance, "session-regex", "alpha\nbeta")
}

func TestScriptGetTextRefreshesScreenMetrics(t *testing.T) {
	host := newFakeScreenHost("seeded", screen.State{Rows: 30, Cols: 100, CurrentRow: 2})
	host.text = screen.Text{Text: "line0\nline1\nline2", Rows: 30, Cols: 100, CurrentRow: 2}
	instance := newRuntime(t, host, Options{})

	run := submit(t, instance, "session-a", `
		await nct.log(await nct.screen.getText(0, 0));
		await nct.log(nct.screen.rows + "x" + nct.screen.cols + "@" + nct.screen.currentRow);
	`)
	if event := awaitEvent(t, instance.Events(), run.ID); event.Status != StatusCompleted {
		t.Fatalf("event = %#v", event)
	}
	requireLogs(t, instance, "session-a", "line0\nline1\nline2", "30x100@2")
	if len(host.getTextArgs) != 1 || host.getTextArgs[0] != (rowWindow{start: 0, end: 0}) {
		t.Fatalf("getText window = %#v, want rows 0..0", host.getTextArgs)
	}
}

func TestScriptSendLineKeepsOutputArrivingWithThePrompt(t *testing.T) {
	host := newFakeScreenHost("old screen", screen.State{Rows: 24, Cols: 80})
	host.onWrite = func(event writeEvent) {
		if event.data == "run\r" {
			host.screens.Append(event.session, []byte("fresh output"))
		}
	}
	instance := newRuntime(t, host, Options{})

	run := submit(t, instance, "session-a", `
		await nct.screen.sendLine("run");
		await nct.log(await nct.screen.waitForText("fresh output"));
	`)
	awaitWrite(t, host.writes, "run\r")
	if event := awaitEvent(t, instance.Events(), run.ID); event.Status != StatusCompleted {
		t.Fatalf("event = %#v", event)
	}
	requireLogs(t, instance, "session-a", "fresh output")
	// Seeding normalizes the viewport to end with a newline, so the pre-send
	// length is the seed plus that newline.
	if len(host.consumed) != 1 || host.consumed[0] != len("old screen\n") {
		t.Fatalf("consume-through values = %#v, want the pre-send length", host.consumed)
	}
}

func TestScriptWaitTimeoutWithoutDialogAborts(t *testing.T) {
	host := newFakeScreenHost("", screen.State{Rows: 24, Cols: 80})
	instance := newRuntime(t, host, Options{})

	run := submit(t, instance, "session-a", `await nct.screen.waitForText("never", 0);`)
	event := awaitEvent(t, instance.Events(), run.ID)
	if event.Status != StatusFailed || !strings.Contains(event.Error, "Script stopped by user") {
		t.Fatalf("event = %#v, want an abort", event)
	}
}

func TestStopSettlesPendingWait(t *testing.T) {
	host := newFakeScreenHost("", screen.State{Rows: 24, Cols: 80})
	instance := newRuntime(t, host, Options{})

	run := submit(t, instance, "session-a", `await nct.screen.waitForText("never", 60000);`)
	select {
	case <-host.waiting:
	case <-time.After(20 * time.Second):
		t.Fatal("the script never issued its wait")
	}
	if err := instance.Stop(run.ID); err != nil {
		t.Fatalf("stop: %v", err)
	}
	event := awaitEvent(t, instance.Events(), run.ID)
	if event.Status != StatusFailed || event.Error != "Stopped by user" {
		t.Fatalf("event = %#v, want the stop to settle the wait", event)
	}
}
