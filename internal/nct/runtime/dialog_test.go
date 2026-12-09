package runtime

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/mslxl/natcatty/internal/nct/dialog"
	"github.com/mslxl/natcatty/internal/nct/screen"
)

// fakeDialogHost is a Session host that also presents nct.dialog requests. It
// runs on the host-call goroutine; handle decides each answer.
type fakeDialogHost struct {
	*fakeHost
	handle   func(context.Context, dialog.Request) (dialog.Answer, error)
	requests chan dialog.Request
}

func (h *fakeDialogHost) ShowDialog(ctx context.Context,
	request dialog.Request) (dialog.Answer, error) {
	if h.requests != nil {
		h.requests <- request
	}
	if h.handle == nil {
		return dialog.Answer{}, nil
	}
	return h.handle(ctx, request)
}

// manualClock is the ticket-12 Clock seam advanced by the test.
type manualClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*manualTimer
}

type manualTimer struct {
	clock    *manualClock
	deadline time.Time
	ch       chan time.Time
	stopped  bool
	fired    bool
}

func newManualClock() *manualClock {
	return &manualClock{now: time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)}
}

func (c *manualClock) NewTimer(d time.Duration) screen.Timer {
	c.mu.Lock()
	defer c.mu.Unlock()
	timer := &manualTimer{clock: c, deadline: c.now.Add(d), ch: make(chan time.Time, 1)}
	c.timers = append(c.timers, timer)
	return timer
}

func (c *manualClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
	for _, timer := range c.timers {
		if timer.stopped || timer.fired || timer.deadline.After(c.now) {
			continue
		}
		timer.fired = true
		timer.ch <- c.now
	}
}

func (t *manualTimer) C() <-chan time.Time { return t.ch }

func (t *manualTimer) Stop() {
	t.clock.mu.Lock()
	t.stopped = true
	t.clock.mu.Unlock()
}

func dialogParams(t *testing.T, value string) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(map[string]string{"value": value})
	if err != nil {
		t.Fatalf("marshal params: %v", err)
	}
	return raw
}

// dialogRun installs a running run so dialogCall and Stop can use it without a
// worker process.
func dialogRun(instance *Runtime, id string) *Run {
	ctx, cancel := context.WithCancel(context.Background())
	run := &Run{
		ID: id, SessionID: "session-" + id, Status: StatusRunning,
		ctx: ctx, cancel: cancel, token: "token",
	}
	instance.mu.Lock()
	instance.runs[run.ID] = run
	instance.sessions[run.SessionID] = &sessionQueue{active: run}
	instance.mu.Unlock()
	return run
}

// TestScriptDialogReturnsUpstreamValues runs every dialog method through the
// real worker and the runtime bridge, proving the values JavaScript sees.
func TestScriptDialogReturnsUpstreamValues(t *testing.T) {
	host := &fakeDialogHost{
		fakeHost: &fakeHost{writes: make(chan writeEvent, 8)},
		handle: func(_ context.Context, request dialog.Request) (dialog.Answer, error) {
			switch request.Kind {
			case dialog.KindAlert, dialog.KindConfirm:
				return dialog.Answer{Confirmed: true}, nil
			case dialog.KindPrompt:
				return dialog.Answer{Confirmed: true, Text: "Alice"}, nil
			case dialog.KindForm:
				return dialog.Answer{Confirmed: true, Values: formValues(request)}, nil
			}
			return dialog.Answer{}, nil
		},
	}
	instance := newRuntime(t, host, Options{})
	run := submit(t, instance, "session-dialog", `
const alertResult = await nct.dialog.alert("hello");
await nct.log(typeof alertResult);
await nct.log(String(await nct.dialog.confirm("sure?")));
await nct.log(await nct.dialog.prompt("name?", "def"));
const form = await nct.dialog.form({
  message: "form",
  fields: [
    { type: "textarea", name: "note" },
    { type: "number", name: "count", min: 0, max: 10, step: 1, required: false },
    { type: "checkbox", name: "flag" },
    { type: "select", name: "pick", options: ["a", "b"] }
  ]
});
await nct.log(form.note);
await nct.log(String(form.count));
await nct.log(String(form.flag));
await nct.log(form.pick);
await nct.log(await nct.dialog.select("pick", ["x", "y"], "y"));
await nct.log(await nct.dialog.radio("pick", [{ label: "X", value: "x" }, { label: "Y", value: "y" }], "x"));
await nct.log(String(await nct.dialog.checkbox("ok?", true)));
`)

	event := awaitEvent(t, instance.Events(), run.ID)
	if event.Status != StatusCompleted {
		t.Fatalf("event = %#v, want completed", event)
	}
	record, _ := instance.Lookup(run.ID)
	want := []string{"undefined", "true", "Alice", "hi", "3", "true", "b", "y", "x", "true"}
	got := logMessages(record.Logs)
	if len(got) != len(want) {
		t.Fatalf("logs = %#v, want %#v", got, want)
	}
	for index := range want {
		if got[index] != want[index] {
			t.Fatalf("log %d = %q, want %q (all logs %#v)", index, got[index], want[index], got)
		}
	}
}

// formValues answers the direct form and the three convenience helpers.
func formValues(request dialog.Request) map[string]any {
	if request.Form == nil || len(request.Form.Fields) == 0 {
		return map[string]any{}
	}
	if request.Form.Message == "form" {
		return map[string]any{"note": "hi", "count": 3.0, "flag": true, "pick": "b"}
	}
	switch request.Form.Fields[0].Type {
	case dialog.FieldSelect:
		return map[string]any{"value": "y"}
	case dialog.FieldRadio:
		return map[string]any{"value": "x"}
	case dialog.FieldCheckbox:
		return map[string]any{"value": true}
	}
	return map[string]any{}
}

func logMessages(logs []LogEntry) []string {
	messages := make([]string, len(logs))
	for index, entry := range logs {
		messages[index] = entry.Message
	}
	return messages
}

// TestScriptDialogWithoutWindowReturnsDefaults runs the same surface with a
// host that has no dialog capability. Every call must return its upstream
// default without blocking.
func TestScriptDialogWithoutWindowReturnsDefaults(t *testing.T) {
	host := &fakeHost{writes: make(chan writeEvent, 8)}
	instance := newRuntime(t, host, Options{})
	run := submit(t, instance, "session-nowindow", `
await nct.log(String(await nct.dialog.confirm("x")));
await nct.log(await nct.dialog.prompt("x", "def"));
await nct.log(JSON.stringify(await nct.dialog.form({ message: "m", fields: [{ type: "checkbox", name: "flag" }] })));
await nct.log(await nct.dialog.select("x", ["a", "b"], "b"));
await nct.log(await nct.dialog.radio("x", ["a", "b"], "a"));
await nct.log(String(await nct.dialog.checkbox("x", true)));
`)

	event := awaitEvent(t, instance.Events(), run.ID)
	if event.Status != StatusCompleted {
		t.Fatalf("event = %#v, want completed", event)
	}
	record, _ := instance.Lookup(run.ID)
	// select, radio, and checkbox are form calls; form's no-renderer answer is
	// {}, so the helpers return the empty string or false.
	want := []string{"false", "def", "{}", "", "", "false"}
	got := logMessages(record.Logs)
	if len(got) != len(want) {
		t.Fatalf("logs = %#v, want %#v", got, want)
	}
	for index := range want {
		if got[index] != want[index] {
			t.Fatalf("log %d = %q, want %q", index, got[index], want[index])
		}
	}
}

// TestScriptInvalidFormSpecFailsTheRun proves upstream form validation runs
// before any window is consulted.
func TestScriptInvalidFormSpecFailsTheRun(t *testing.T) {
	host := &fakeHost{writes: make(chan writeEvent, 8)}
	instance := newRuntime(t, host, Options{})
	run := submit(t, instance, "session-invalid", `await nct.dialog.form({ fields: [] });`)
	event := awaitEvent(t, instance.Events(), run.ID)
	if event.Status != StatusFailed ||
		event.Error != "nct: dialog.form requires at least one field" {
		t.Fatalf("event = %#v, want the exact form validation failure", event)
	}
}

// TestDialogTimesOutOnFakeClock pins the exact 120 s timeout with a clock the
// test advances, never a sleep.
func TestDialogTimesOutOnFakeClock(t *testing.T) {
	clock := newManualClock()
	hold := make(chan struct{})
	defer close(hold)
	host := &fakeDialogHost{
		fakeHost: &fakeHost{writes: make(chan writeEvent, 1)},
		handle: func(context.Context, dialog.Request) (dialog.Answer, error) {
			<-hold
			return dialog.Answer{}, nil
		},
		requests: make(chan dialog.Request, 1),
	}
	instance := newRuntime(t, host, Options{Clock: clock})
	run := dialogRun(instance, "run-timeout")

	result := make(chan error, 1)
	go func() {
		_, err := instance.dialogCall(run, "dialog.confirm", dialogParams(t, `{"message":"hold"}`))
		result <- err
	}()

	select {
	case <-host.requests:
	case <-time.After(5 * time.Second):
		t.Fatal("dialog host never received the request")
	}
	clock.Advance(dialog.Timeout)
	if err := <-result; err == nil || err.Error() != "Dialog timed out" {
		t.Fatalf("dialog error = %v, want Dialog timed out", err)
	}
}

// TestStopResolvesPendingDialogToDefault pins that stopping a run settles a
// pending dialog with its default instead of leaving the host call hanging.
func TestStopResolvesPendingDialogToDefault(t *testing.T) {
	host := &fakeDialogHost{
		fakeHost: &fakeHost{writes: make(chan writeEvent, 1)},
		handle: func(ctx context.Context, _ dialog.Request) (dialog.Answer, error) {
			// A real host drops its window when ctx ends and reports the
			// cancellation; the runtime must still settle with the default.
			<-ctx.Done()
			return dialog.Answer{}, ctx.Err()
		},
		requests: make(chan dialog.Request, 1),
	}
	instance := newRuntime(t, host, Options{Clock: newManualClock()})
	run := dialogRun(instance, "run-stop")

	type outcome struct {
		value any
		err   error
	}
	result := make(chan outcome, 1)
	go func() {
		value, err := instance.dialogCall(run, "dialog.confirm", dialogParams(t, `{"message":"hold"}`))
		result <- outcome{value: value, err: err}
	}()

	select {
	case <-host.requests:
	case <-time.After(5 * time.Second):
		t.Fatal("dialog host never received the request")
	}
	if err := instance.Stop(run.ID); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	select {
	case got := <-result:
		if got.err != nil || got.value != false {
			t.Fatalf("dialog result = %#v, want the false default", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("stopping the run did not settle the pending dialog")
	}
	record, ok := instance.Lookup(run.ID)
	if !ok || record.Status != StatusFailed || record.Error != "Stopped by user" {
		t.Fatalf("run = %#v, want a clean Stopped by user failure", record)
	}
}

// TestStopResolvesPendingPromptToEmptyString pins upstream's stopped-prompt
// value: the empty string, not the prompt's supplied default.
func TestStopResolvesPendingPromptToEmptyString(t *testing.T) {
	host := &fakeDialogHost{
		fakeHost: &fakeHost{writes: make(chan writeEvent, 1)},
		handle: func(ctx context.Context, _ dialog.Request) (dialog.Answer, error) {
			<-ctx.Done()
			return dialog.Answer{}, ctx.Err()
		},
		requests: make(chan dialog.Request, 1),
	}
	instance := newRuntime(t, host, Options{Clock: newManualClock()})
	run := dialogRun(instance, "run-stop-prompt")

	type outcome struct {
		value any
		err   error
	}
	result := make(chan outcome, 1)
	go func() {
		value, err := instance.dialogCall(run, "dialog.prompt",
			dialogParams(t, `{"message":"name?","defaultValue":"def"}`))
		result <- outcome{value: value, err: err}
	}()

	select {
	case <-host.requests:
	case <-time.After(5 * time.Second):
		t.Fatal("dialog host never received the request")
	}
	if err := instance.Stop(run.ID); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	select {
	case got := <-result:
		if got.err != nil || got.value != "" {
			t.Fatalf("dialog result = %#v, want the empty string", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("stopping the run did not settle the pending prompt")
	}
}

// TestUserCancelFailsRunWithUpstreamMessage runs a real script: dismissing its
// dialog must fail the run with exactly "Dialog cancelled".
func TestUserCancelFailsRunWithUpstreamMessage(t *testing.T) {
	host := &fakeDialogHost{
		fakeHost: &fakeHost{writes: make(chan writeEvent, 8)},
		handle: func(context.Context, dialog.Request) (dialog.Answer, error) {
			return dialog.Answer{Canceled: true}, nil
		},
	}
	instance := newRuntime(t, host, Options{})
	run := submit(t, instance, "session-cancel", `await nct.dialog.confirm("x");`)
	event := awaitEvent(t, instance.Events(), run.ID)
	if event.Status != StatusFailed || event.Error != "Dialog cancelled" {
		t.Fatalf("event = %#v, want the exact cancel failure", event)
	}
}
