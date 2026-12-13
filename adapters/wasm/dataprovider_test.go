package wasm_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/mslxl/natcatty/adapters/wasm"
	appplugin "github.com/mslxl/natcatty/application/plugin"
	domainpluginabi "github.com/mslxl/natcatty/domain/plugin/abi"
)

// dataProviderLimits keep the ordinary data slice short while granting a long
// operation ceiling above the host's per-call data cap. A runtime that never
// installs a budget answers the guest's long-operation request with zero, so
// every assertion below fails on that behavior.
var dataProviderLimits = appplugin.Limits{
	InitTimeout:          500 * time.Millisecond,
	CallTimeout:          300 * time.Millisecond,
	UnloadTimeout:        500 * time.Millisecond,
	WatchdogGrace:        100 * time.Millisecond,
	LongOperationTimeout: 120 * time.Second,
	LongOperationGrace:   300 * time.Millisecond,
}

// dataOpRecorder collects the host-visible progress and terminal outcomes of
// one data-provider long operation.
type dataOpRecorder struct {
	mu       sync.Mutex
	progress []uint32
	done     []appplugin.LongOperationResult
}

func (r *dataOpRecorder) sink() appplugin.HostSink {
	return appplugin.HostSink{
		LongOperationProgress: func(progress uint32, _ string) {
			r.mu.Lock()
			r.progress = append(r.progress, progress)
			r.mu.Unlock()
		},
		LongOperationDone: func(result appplugin.LongOperationResult) {
			r.mu.Lock()
			r.done = append(r.done, result)
			r.mu.Unlock()
		},
	}
}

func (r *dataOpRecorder) snapshot() ([]uint32, []appplugin.LongOperationResult) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]uint32(nil), r.progress...),
		append([]appplugin.LongOperationResult(nil), r.done...)
}

func dataProviderInvoker(t *testing.T, sink appplugin.HostSink) appplugin.DataProviderCapableInstance {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "data-provider.wasm"))
	if err != nil {
		t.Fatalf("read data-provider fixture: %v", err)
	}
	rt := wasm.NewRuntime(wasm.WithLimits(dataProviderLimits))
	t.Cleanup(func() { _ = rt.Close(context.Background()) })
	instance, err := rt.Instantiate(context.Background(), appplugin.ModuleSpec{
		Name:           "data-provider",
		WASM:           data,
		MemoryMaxBytes: 64 << 20,
	}, sink)
	if err != nil {
		t.Fatalf("Instantiate: %v", err)
	}
	t.Cleanup(func() { _ = instance.Close(context.Background()) })
	if err := instance.Init(context.Background()); err != nil {
		t.Fatalf("Init: %v", err)
	}
	invoker, ok := instance.(appplugin.DataProviderCapableInstance)
	if !ok {
		t.Fatal("the instance does not expose the data-provider surface")
	}
	return invoker
}

func invokeData(t *testing.T, invoker appplugin.DataProviderCapableInstance,
	ctx context.Context, payload string, budget time.Duration) ([]byte, error) {

	t.Helper()
	return invoker.InvokeDataProvider(ctx, appplugin.DataProviderRequest{
		ID:      1,
		Method:  domainpluginabi.DataProviderMethodQuery,
		Payload: []byte(payload),
		Budget:  budget,
	})
}

// TestDataProviderLongOperationGrantIsLive pins the cross-language contract:
// a guest that exports the data-provider request surface can declare a long
// operation, and the runtime returns a grant above the ordinary data-call cap.
// Before the runtime installed a call budget, long_operation_begin returned 0
// for every data-provider call and the engine fell back to a two-second slice.
func TestDataProviderLongOperationGrantIsLive(t *testing.T) {
	recorder := &dataOpRecorder{}
	invoker := dataProviderInvoker(t, recorder.sink())

	start := time.Now()
	raw, err := invokeData(t, invoker, context.Background(), "grant",
		150*time.Millisecond)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("grant probe: %v", err)
	}
	if got := string(raw); got != "grant:60000" {
		t.Fatalf("granted reply = %q, want grant:60000", got)
	}
	// Sixty seconds is twice the host's ordinary data-call cap; only a live
	// long-operation grant can answer it.
	if appplugin.MaxDataCallTimeout >= 60*time.Second {
		t.Fatalf("MaxDataCallTimeout = %s; the probe no longer distinguishes a long grant",
			appplugin.MaxDataCallTimeout)
	}
	if elapsed > 5*time.Second {
		t.Fatalf("grant probe took %s", elapsed)
	}
	_, done := recorder.snapshot()
	if len(done) != 1 || done[0].Outcome != appplugin.LongOperationCompleted {
		t.Fatalf("terminal outcomes = %+v, want one completed", done)
	}
}

// TestDataProviderLongOperationOutlivesTheOrdinarySlice proves a heartbeating
// data-provider operation keeps running past the request budget. The fixture
// works for 600 ms while the budget is 150 ms, so an unextended call either
// reports the denied grant or expires early.
func TestDataProviderLongOperationOutlivesTheOrdinarySlice(t *testing.T) {
	recorder := &dataOpRecorder{}
	invoker := dataProviderInvoker(t, recorder.sink())

	budget := 150 * time.Millisecond
	start := time.Now()
	raw, err := invokeData(t, invoker, context.Background(), "work", budget)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("heartbeating data call: %v", err)
	}
	if got := string(raw); got != "work:ok" {
		t.Fatalf("reply = %q, want work:ok", got)
	}
	if elapsed < 3*budget {
		t.Fatalf("call returned in %s, before the fixture could finish; the heartbeat did not extend the budget", elapsed)
	}
	if elapsed > 5*time.Second {
		t.Fatalf("call returned in %s, past the fixture duration", elapsed)
	}
	progress, done := recorder.snapshot()
	if len(progress) < 5 {
		t.Fatalf("progress reports = %v, want repeated heartbeats", progress)
	}
	if len(done) != 1 || done[0].Outcome != appplugin.LongOperationCompleted {
		t.Fatalf("terminal outcomes = %+v, want one completed", done)
	}
}

// TestDataProviderOrdinaryCallStillHitsItsBudget proves installing the budget
// did not leak long-operation time into an ordinary data call: a guest that
// never begins an operation is stopped at the request budget.
func TestDataProviderOrdinaryCallStillHitsItsBudget(t *testing.T) {
	recorder := &dataOpRecorder{}
	invoker := dataProviderInvoker(t, recorder.sink())

	budget := 150 * time.Millisecond
	start := time.Now()
	_, err := invokeData(t, invoker, context.Background(), "stall", budget)
	elapsed := time.Since(start)
	var deadline *appplugin.DeadlineError
	if !errors.As(err, &deadline) {
		t.Fatalf("data call error = %v, want DeadlineError", err)
	}
	if deadline.Limit != budget {
		t.Fatalf("deadline limit = %s, want the request budget %s", deadline.Limit, budget)
	}
	if elapsed < budget/2 {
		t.Fatalf("call returned in %s, before its budget", elapsed)
	}
	if elapsed >= dataProviderLimits.LongOperationTimeout {
		t.Fatalf("ordinary data call took %s, so long-operation time leaked in", elapsed)
	}
}

// TestDataProviderLongGrantIsCappedByTheCallerDeadline proves a caller still
// owns how long the host waits: the granted operation cannot outlive the call
// deadline even when the guest asks for a minute.
func TestDataProviderLongGrantIsCappedByTheCallerDeadline(t *testing.T) {
	recorder := &dataOpRecorder{}
	invoker := dataProviderInvoker(t, recorder.sink())

	ctx, cancel := context.WithTimeout(context.Background(), 800*time.Millisecond)
	defer cancel()
	raw, err := invokeData(t, invoker, ctx, "grant", 150*time.Millisecond)
	if err != nil {
		t.Fatalf("grant probe under a caller deadline: %v", err)
	}
	var millis int
	if _, err := fmt.Sscanf(string(raw), "grant:%d", &millis); err != nil {
		t.Fatalf("granted reply = %q: %v", raw, err)
	}
	if millis <= 0 || millis > 800 {
		t.Fatalf("granted milliseconds = %d, want a positive value within the 800 ms caller deadline", millis)
	}
	if millis == 60000 {
		t.Fatalf("granted the full minute despite the 800 ms caller deadline")
	}
}

// TestDataProviderLongGrantUsesTheCallerDeadlineCeiling pins the ceiling a
// caller passes outside the context. The host application forwards its
// deadline this way so a cancelled caller can still receive a partial result;
// the runtime must cap the grant without turning the deadline into a hard
// call stop.
func TestDataProviderLongGrantUsesTheCallerDeadlineCeiling(t *testing.T) {
	recorder := &dataOpRecorder{}
	invoker := dataProviderInvoker(t, recorder.sink())

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	raw, err := invoker.InvokeDataProvider(ctx, appplugin.DataProviderRequest{
		ID:                    1,
		Method:                domainpluginabi.DataProviderMethodQuery,
		Payload:               []byte("grant"),
		Budget:                150 * time.Millisecond,
		LongOperationDeadline: time.Now().Add(800 * time.Millisecond),
	})
	if err != nil {
		t.Fatalf("grant probe under a caller ceiling: %v", err)
	}
	var millis int
	if _, err := fmt.Sscanf(string(raw), "grant:%d", &millis); err != nil {
		t.Fatalf("granted reply = %q: %v", raw, err)
	}
	if millis <= 0 || millis > 800 {
		t.Fatalf("granted milliseconds = %d, want a positive value within the 800 ms ceiling", millis)
	}
	if millis == 60000 {
		t.Fatalf("granted the full minute despite the 800 ms caller ceiling")
	}
}
