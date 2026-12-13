package wasm_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/mslxl/natcatty/adapters/wasm"
	appplugin "github.com/mslxl/natcatty/application/plugin"
)

// longOpLimits keep the ordinary dispatch deadline short so a passing
// heartbeat test proves the long-operation mode replaced it. The grant stays
// well above the work duration and the idle grace stays above the heartbeat
// interval.
var longOpLimits = appplugin.Limits{
	InitTimeout:          500 * time.Millisecond,
	CallTimeout:          300 * time.Millisecond,
	UnloadTimeout:        500 * time.Millisecond,
	WatchdogGrace:        100 * time.Millisecond,
	LongOperationTimeout: 3 * time.Second,
	LongOperationGrace:   300 * time.Millisecond,
}

func longOpFixture(t *testing.T, name string) appplugin.ModuleSpec {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name+".wasm"))
	if err != nil {
		t.Fatalf("read %s fixture: %v", name, err)
	}
	return appplugin.ModuleSpec{
		Name:           name,
		WASM:           data,
		MemoryMaxBytes: 64 << 20,
	}
}

// longOpRecorder collects the host-visible output, progress reports, and
// terminal outcomes of one long operation. Callbacks arrive on the call
// goroutine and, for expiry, on the budget timer goroutine.
type longOpRecorder struct {
	mu       sync.Mutex
	outputs  []string
	progress []uint32
	messages []string
	done     []appplugin.LongOperationResult

	progressCh chan uint32
	doneCh     chan appplugin.LongOperationResult
}

func newLongOpRecorder() *longOpRecorder {
	return &longOpRecorder{
		progressCh: make(chan uint32, 64),
		doneCh:     make(chan appplugin.LongOperationResult, 4),
	}
}

func (r *longOpRecorder) sink() appplugin.HostSink {
	return appplugin.HostSink{
		Output: func(data []byte) {
			r.mu.Lock()
			r.outputs = append(r.outputs, string(data))
			r.mu.Unlock()
		},
		LongOperationProgress: func(progress uint32, message string) {
			r.mu.Lock()
			r.progress = append(r.progress, progress)
			r.messages = append(r.messages, message)
			r.mu.Unlock()
			select {
			case r.progressCh <- progress:
			default:
			}
		},
		LongOperationDone: func(result appplugin.LongOperationResult) {
			r.mu.Lock()
			r.done = append(r.done, result)
			r.mu.Unlock()
			r.doneCh <- result
		},
	}
}

func (r *longOpRecorder) snapshot() (outputs []string, progress []uint32, done []appplugin.LongOperationResult) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.outputs...),
		append([]uint32(nil), r.progress...),
		append([]appplugin.LongOperationResult(nil), r.done...)
}

func longOpInstance(t *testing.T, sink appplugin.HostSink) appplugin.Instance {
	t.Helper()
	rt := wasm.NewRuntime(wasm.WithLimits(longOpLimits))
	t.Cleanup(func() { _ = rt.Close(context.Background()) })
	instance, err := rt.Instantiate(context.Background(),
		longOpFixture(t, "long-operation"), sink)
	if err != nil {
		t.Fatalf("Instantiate: %v", err)
	}
	t.Cleanup(func() { _ = instance.Close(context.Background()) })
	if err := instance.Init(context.Background()); err != nil {
		t.Fatalf("Init: %v", err)
	}
	return instance
}

func awaitOutcome(t *testing.T, ch chan appplugin.LongOperationResult) appplugin.LongOperationResult {
	t.Helper()
	select {
	case result := <-ch:
		return result
	case <-time.After(5 * time.Second):
		t.Fatal("the long operation reported no terminal outcome")
		return appplugin.LongOperationResult{}
	}
}

// TestLongOperationHeartbeatOutlivesTheCallDeadline proves a heartbeating
// operation keeps running past the ordinary dispatch deadline and completes.
func TestLongOperationHeartbeatOutlivesTheCallDeadline(t *testing.T) {
	recorder := newLongOpRecorder()
	instance := longOpInstance(t, recorder.sink())

	start := time.Now()
	err := instance.Dispatch(context.Background(), "work")
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("dispatch with heartbeats: %v", err)
	}
	// The fixture works for 900 ms while the ordinary deadline is 300 ms.
	if elapsed < 2*longOpLimits.CallTimeout {
		t.Fatalf("dispatch returned in %s, before the fixture could finish; the heartbeat did not extend the deadline", elapsed)
	}
	if elapsed > longOpLimits.LongOperationTimeout {
		t.Fatalf("dispatch returned in %s, past the granted deadline", elapsed)
	}

	result := awaitOutcome(t, recorder.doneCh)
	if result.Outcome != appplugin.LongOperationCompleted {
		t.Fatalf("outcome = %v, want completed", result.Outcome)
	}
	outputs, progress, done := recorder.snapshot()
	if len(done) != 1 {
		t.Fatalf("terminal outcomes = %d, want exactly one", len(done))
	}
	if len(outputs) != 1 || outputs[0] != "long ok" {
		t.Fatalf("outputs = %v, want long ok", outputs)
	}
	if len(progress) < 2 {
		t.Fatalf("progress reports = %d, want repeated heartbeats", len(progress))
	}
	for i := 1; i < len(progress); i++ {
		if progress[i] <= progress[i-1] {
			t.Fatalf("progress %v did not increase", progress)
		}
	}
}

// TestLongOperationWithoutHeartbeatTimesOut proves the idle grace still stops
// a guest that begins an operation and then stops heartbeating.
func TestLongOperationWithoutHeartbeatTimesOut(t *testing.T) {
	recorder := newLongOpRecorder()
	instance := longOpInstance(t, recorder.sink())

	start := time.Now()
	err := instance.Dispatch(context.Background(), "stall")
	elapsed := time.Since(start)
	var deadline *appplugin.DeadlineError
	if !errors.As(err, &deadline) {
		t.Fatalf("dispatch error = %v, want DeadlineError", err)
	}
	if elapsed < longOpLimits.LongOperationGrace {
		t.Fatalf("dispatch returned in %s, before the idle grace", elapsed)
	}
	if elapsed >= longOpLimits.LongOperationTimeout {
		t.Fatalf("dispatch returned in %s, at the grant rather than the idle grace", elapsed)
	}

	result := awaitOutcome(t, recorder.doneCh)
	if result.Outcome != appplugin.LongOperationTimedOut {
		t.Fatalf("outcome = %v, want timed_out", result.Outcome)
	}
	// The host reports the timeout once: an expired operation is already
	// terminal, so the dispatch return must not report a second outcome.
	select {
	case extra := <-recorder.doneCh:
		t.Fatalf("second terminal outcome = %+v", extra)
	case <-time.After(150 * time.Millisecond):
	}
	if _, _, done := recorder.snapshot(); len(done) != 1 {
		t.Fatalf("terminal outcomes = %d, want exactly one", len(done))
	}
}

// TestLongOperationCancellationReportsTheTypedOutcome cancels the dispatch
// context while the operation is heartbeating. Whether the guest observes the
// request or the host interrupts it, the terminal outcome is cancelled.
func TestLongOperationCancellationReportsTheTypedOutcome(t *testing.T) {
	recorder := newLongOpRecorder()
	instance := longOpInstance(t, recorder.sink())

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- instance.Dispatch(ctx, "cancel") }()

	select {
	case <-recorder.progressCh:
	case <-time.After(5 * time.Second):
		t.Fatal("the long operation sent no progress before cancellation")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Fatalf("dispatch after cancellation = %v, want nil or context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("dispatch did not return after cancellation")
	}

	result := awaitOutcome(t, recorder.doneCh)
	if result.Outcome != appplugin.LongOperationCancelled {
		t.Fatalf("outcome = %v, want cancelled", result.Outcome)
	}
}

// TestLongOperationEmptyMessageHeartbeatsReportEveryProgress proves the
// optional heartbeat message never gates delivery: heartbeats with no text
// still reach the host, both while continuing and after cancellation.
func TestLongOperationEmptyMessageHeartbeatsReportEveryProgress(t *testing.T) {
	t.Run("continue", func(t *testing.T) {
		recorder := newLongOpRecorder()
		instance := longOpInstance(t, recorder.sink())
		if err := instance.Dispatch(context.Background(), "silent"); err != nil {
			t.Fatalf("dispatch silent heartbeats: %v", err)
		}
		_, progress, done := recorder.snapshot()
		if len(progress) != 5 {
			t.Fatalf("empty-message progress reports = %v, want all five heartbeats", progress)
		}
		for index, value := range progress {
			if value != uint32(index+1) {
				t.Fatalf("empty-message progress = %v, want 1..5", progress)
			}
		}
		recorder.mu.Lock()
		messages := append([]string(nil), recorder.messages...)
		recorder.mu.Unlock()
		for _, message := range messages {
			if message != "" {
				t.Fatalf("empty-message heartbeat reported %q", message)
			}
		}
		if len(done) != 1 || done[0].Outcome != appplugin.LongOperationCompleted {
			t.Fatalf("terminal outcomes = %+v, want one completed", done)
		}
	})

	t.Run("cancellation", func(t *testing.T) {
		recorder := newLongOpRecorder()
		instance := longOpInstance(t, recorder.sink())
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		errCh := make(chan error, 1)
		go func() { errCh <- instance.Dispatch(ctx, "silent-cancel") }()

		select {
		case <-recorder.progressCh:
		case <-time.After(5 * time.Second):
			t.Fatal("the operation sent no empty-message progress before cancellation")
		}
		cancel()
		select {
		case err := <-errCh:
			if err != nil && !errors.Is(err, context.Canceled) {
				t.Fatalf("dispatch after cancellation = %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("dispatch did not return after cancellation")
		}
		result := awaitOutcome(t, recorder.doneCh)
		if result.Outcome != appplugin.LongOperationCancelled {
			t.Fatalf("outcome = %v, want cancelled", result.Outcome)
		}
		recorder.mu.Lock()
		progress := append([]uint32(nil), recorder.progress...)
		messages := append([]string(nil), recorder.messages...)
		recorder.mu.Unlock()
		if len(progress) == 0 {
			t.Fatal("the cancellation branch delivered no empty-message progress")
		}
		for _, message := range messages {
			if message != "" {
				t.Fatalf("empty-message heartbeat reported %q", message)
			}
		}
	})
}

// TestLongOperationGrantIsBoundedByTheHostCap proves the guest cannot ask for
// an unbounded grant: the host answers with its configured cap.
func TestLongOperationGrantIsBoundedByTheHostCap(t *testing.T) {
	recorder := newLongOpRecorder()
	instance := longOpInstance(t, recorder.sink())

	if err := instance.Dispatch(context.Background(), "grant"); err != nil {
		t.Fatalf("dispatch grant probe: %v", err)
	}
	outputs, _, _ := recorder.snapshot()
	if len(outputs) != 1 || outputs[0] != "3000" {
		t.Fatalf("granted milliseconds = %v, want 3000", outputs)
	}
}

// TestUserCancellationWithoutACooperativeExpiryRecyclesTheInstance pins the
// other half of runtime.callError's rule: a dispatch that never entered a long
// operation and whose budget did not expire was stopped mid-execution, so the
// module is recycled instead of trusted. The cooperative long-operation case
// is the narrow exception covered by the cancellation tests above.
func TestUserCancellationWithoutACooperativeExpiryRecyclesTheInstance(t *testing.T) {
	limits := longOpLimits
	limits.CallTimeout = 5 * time.Second
	limits.LongOperationTimeout = 5 * time.Second
	rt := wasm.NewRuntime(wasm.WithLimits(limits))
	t.Cleanup(func() { _ = rt.Close(context.Background()) })

	started := make(chan struct{}, 1)
	instance, err := rt.Instantiate(context.Background(),
		longOpFixture(t, "infinite-loop"), appplugin.HostSink{
			Output: func([]byte) {
				select {
				case started <- struct{}{}:
				default:
				}
			},
		})
	if err != nil {
		t.Fatalf("Instantiate: %v", err)
	}
	t.Cleanup(func() { _ = instance.Close(context.Background()) })
	if err := instance.Init(context.Background()); err != nil {
		t.Fatalf("Init: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- instance.Dispatch(ctx, "spin") }()

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the dispatch never announced that it started spinning")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("dispatch after cancellation = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the cancelled dispatch did not return")
	}
	if err := instance.Dispatch(context.Background(), "spin"); !errors.Is(err, appplugin.ErrClosed) {
		t.Fatalf("Dispatch after a hard cancellation = %v, want ErrClosed", err)
	}
}

// TestOrdinaryCallsStayBoundedDuringLongOperationSupport re-checks the
// ordinary call deadline on the same runtime limits the long-operation tests
// use. A module that never begins an operation gets no extra time.
func TestOrdinaryCallsStayBoundedDuringLongOperationSupport(t *testing.T) {
	rt := wasm.NewRuntime(wasm.WithLimits(longOpLimits))
	t.Cleanup(func() { _ = rt.Close(context.Background()) })
	instance, err := rt.Instantiate(context.Background(),
		longOpFixture(t, "infinite-loop"), appplugin.HostSink{})
	if err != nil {
		t.Fatalf("Instantiate: %v", err)
	}
	t.Cleanup(func() { _ = instance.Close(context.Background()) })
	if err := instance.Init(context.Background()); err != nil {
		t.Fatalf("Init: %v", err)
	}

	start := time.Now()
	err = instance.Dispatch(context.Background(), "spin")
	elapsed := time.Since(start)
	var deadline *appplugin.DeadlineError
	if !errors.As(err, &deadline) {
		t.Fatalf("dispatch error = %v, want DeadlineError", err)
	}
	if elapsed >= longOpLimits.LongOperationTimeout {
		t.Fatalf("ordinary dispatch took %s, so the long-operation grant leaked into ordinary calls", elapsed)
	}
}
