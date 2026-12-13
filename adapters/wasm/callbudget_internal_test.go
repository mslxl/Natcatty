package wasm

import (
	"sync"
	"testing"
	"time"

	appplugin "github.com/mslxl/natcatty/application/plugin"
)

// budgetRecorder captures the terminal outcomes and fallback kills a budget
// produces. Callbacks arrive on the budget timer goroutine.
type budgetRecorder struct {
	mu    sync.Mutex
	done  []appplugin.LongOperationResult
	kills int
}

func (r *budgetRecorder) record(result appplugin.LongOperationResult) {
	r.mu.Lock()
	r.done = append(r.done, result)
	r.mu.Unlock()
}

func (r *budgetRecorder) kill() {
	r.mu.Lock()
	r.kills++
	r.mu.Unlock()
}

func (r *budgetRecorder) snapshot() (done []appplugin.LongOperationResult, kills int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]appplugin.LongOperationResult(nil), r.done...), r.kills
}

// waitForBudget polls a real-time observable condition with a hard deadline.
func waitForBudget(t *testing.T, timeout time.Duration, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("the budget condition was not observed before its timeout")
}

// TestLongGrantExpiryNamesTheGrantNotTheIdleGrace reproduces the round-7
// finding: when a heartbeating operation reaches its absolute grant, the timer
// that fires is the grant, not the shorter idle grace. DeadlineError must name
// the grant as the expired limit, and the fallback kill must still wait the
// configured grace. The 400 ms / 120 ms pair scales the shipped relation (a
// 310 s query grant with a 5 s idle grace) down to test time.
//
// The grant is backdated and fired directly so the test does not race a real
// timer: the branch under test is which limit fire() records, not the wall
// clock. fire() then follows the same path the timer callback uses.
func TestLongGrantExpiryNamesTheGrantNotTheIdleGrace(t *testing.T) {
	recorder := &budgetRecorder{}
	budget := newCallBudget(time.Minute, recorder.kill)
	defer budget.stop()

	granted, ok := budget.beginLong(400*time.Millisecond, 120*time.Millisecond,
		nil, recorder.record)
	if !ok {
		t.Fatal("beginLong refused a valid grant")
	}
	if granted != 400*time.Millisecond {
		t.Fatalf("granted = %s, want 400ms", granted)
	}
	if done, _ := recorder.snapshot(); len(done) != 0 {
		t.Fatalf("early terminal outcomes = %+v", done)
	}

	budget.mu.Lock()
	if budget.timer != nil {
		budget.timer.Stop()
	}
	budget.longDeadline = time.Now().Add(-time.Millisecond)
	gen := budget.gen
	budget.mu.Unlock()
	budget.fire(gen)

	done, kills := recorder.snapshot()
	if len(done) != 1 {
		t.Fatalf("terminal outcomes = %d (%+v), want exactly one", len(done), done)
	}
	if done[0].Outcome != appplugin.LongOperationTimedOut {
		t.Fatalf("outcome = %v, want timed_out", done[0].Outcome)
	}
	if got := budget.expiredLimitDuration(0); got != 400*time.Millisecond {
		t.Fatalf("expired limit = %s, want the 400ms grant", got)
	}
	if kills != 0 {
		t.Fatalf("fallback kill fired %d times inside the configured 120ms grace", kills)
	}
}

// TestIdleGraceExpiryNamesTheGrace proves the other half of the same
// distinction: an operation that stops heartbeating is reported at the idle
// grace, not at the larger grant.
func TestIdleGraceExpiryNamesTheGrace(t *testing.T) {
	recorder := &budgetRecorder{}
	budget := newCallBudget(time.Minute, recorder.kill)
	defer budget.stop()

	if _, ok := budget.beginLong(400*time.Millisecond, 120*time.Millisecond,
		nil, recorder.record); !ok {
		t.Fatal("beginLong refused a valid grant")
	}
	waitForBudget(t, 5*time.Second, func() bool {
		done, _ := recorder.snapshot()
		return len(done) == 1
	})
	if got := budget.expiredLimitDuration(0); got != 120*time.Millisecond {
		t.Fatalf("expired limit = %s, want the 120ms idle grace", got)
	}
	if done, _ := recorder.snapshot(); done[0].Outcome != appplugin.LongOperationTimedOut {
		t.Fatalf("outcome = %v, want timed_out", done[0].Outcome)
	}
}

// TestRecoveryGrantDoesNotReportASecondTerminalOutcome covers after_limit_call:
// the cleanup operation opens a second grant in the same dispatch, and the
// host must still receive exactly one terminal LongOperationResult.
func TestRecoveryGrantDoesNotReportASecondTerminalOutcome(t *testing.T) {
	recorder := &budgetRecorder{}
	budget := newCallBudget(time.Minute, recorder.kill)
	defer budget.stop()

	if _, ok := budget.beginLong(5*time.Second, time.Second, nil, recorder.record); !ok {
		t.Fatal("beginLong refused the main grant")
	}
	if status := budget.longEnd(int32(appplugin.LongOperationTimedOut), ""); status != LongHeartbeatContinue {
		t.Fatalf("longEnd status = %d, want continue", status)
	}
	if _, ok := budget.beginLong(5*time.Second, time.Second, nil, recorder.record); !ok {
		t.Fatal("beginLong refused the recovery grant")
	}
	if status := budget.longEnd(int32(appplugin.LongOperationFailed), ""); status != LongHeartbeatContinue {
		t.Fatalf("recovery longEnd status = %d, want continue", status)
	}
	budget.finish(nil)

	done, _ := recorder.snapshot()
	if len(done) != 1 {
		t.Fatalf("terminal outcomes = %d (%+v), want exactly one", len(done), done)
	}
	if done[0].Outcome != appplugin.LongOperationTimedOut {
		t.Fatalf("terminal outcome = %v, want the main operation's timed_out", done[0].Outcome)
	}
}

// TestFallbackKillUsesTheConfiguredGrace proves a grant shorter than the
// configured grace does not shorten the unwind window: a host import that
// outlives the grant must still get the full grace before the module is
// recycled.
func TestFallbackKillUsesTheConfiguredGrace(t *testing.T) {
	recorder := &budgetRecorder{}
	budget := newCallBudget(time.Minute, recorder.kill)
	defer budget.stop()

	if _, ok := budget.beginLong(100*time.Millisecond, 500*time.Millisecond, nil, recorder.record); !ok {
		t.Fatal("beginLong refused a valid grant")
	}
	waitForBudget(t, 5*time.Second, func() bool {
		done, _ := recorder.snapshot()
		return len(done) == 1
	})
	if _, kills := recorder.snapshot(); kills != 0 {
		t.Fatal("the fallback kill fired before the configured grace")
	}
	waitForBudget(t, 5*time.Second, func() bool {
		_, kills := recorder.snapshot()
		return kills == 1
	})
	time.Sleep(100 * time.Millisecond)
	if _, kills := recorder.snapshot(); kills != 1 {
		t.Fatalf("fallback kills = %d, want exactly one", kills)
	}
}

// TestStopCancelsThePendingKill proves a guest that unwinds after its grant
// expired keeps the instance alive: the dispatch's deferred stop cancels the
// armed kill.
func TestStopCancelsThePendingKill(t *testing.T) {
	recorder := &budgetRecorder{}
	budget := newCallBudget(time.Minute, recorder.kill)

	if _, ok := budget.beginLong(50*time.Millisecond, 200*time.Millisecond, nil, recorder.record); !ok {
		t.Fatal("beginLong refused a valid grant")
	}
	waitForBudget(t, 5*time.Second, func() bool {
		done, _ := recorder.snapshot()
		return len(done) == 1
	})
	budget.stop()
	time.Sleep(500 * time.Millisecond)
	if _, kills := recorder.snapshot(); kills != 0 {
		t.Fatalf("fallback kills after stop = %d, want zero", kills)
	}
}

// TestCooperativeLongExpiryRequiresAnActiveExpiredOperation pins the narrow
// exception the runtime uses before preserving an instance: only a budget
// that is both in a long operation and expired has already delivered its
// terminal outcome and allowed the guest to unwind.
func TestCooperativeLongExpiryRequiresAnActiveExpiredOperation(t *testing.T) {
	recorder := &budgetRecorder{}
	budget := newCallBudget(time.Minute, recorder.kill)
	defer budget.stop()

	if budget.cooperativeLongExpiry() {
		t.Fatal("an ordinary, unexpired budget reported a cooperative expiry")
	}
	if _, ok := budget.beginLong(80*time.Millisecond, 40*time.Millisecond,
		nil, recorder.record); !ok {
		t.Fatal("beginLong refused a valid grant")
	}
	if budget.cooperativeLongExpiry() {
		t.Fatal("an active, unexpired long operation reported a cooperative expiry")
	}
	waitForBudget(t, 5*time.Second, func() bool {
		done, _ := recorder.snapshot()
		return len(done) == 1
	})
	if !budget.cooperativeLongExpiry() {
		t.Fatal("an expired long operation did not report a cooperative expiry")
	}

	// A stopped operation is no longer active even if it never expired.
	stopped := newCallBudget(time.Minute, recorder.kill)
	if _, ok := stopped.beginLong(time.Minute, time.Minute, nil, recorder.record); !ok {
		t.Fatal("beginLong refused a valid grant on the stopped budget")
	}
	stopped.stop()
	if stopped.cooperativeLongExpiry() {
		t.Fatal("a stopped operation reported a cooperative expiry")
	}
}

// TestOrdinaryBudgetStillKillsAtItsSlice keeps the ordinary call contract: a
// non-long call that exhausts its compute slice is recycled immediately.
func TestOrdinaryBudgetStillKillsAtItsSlice(t *testing.T) {
	recorder := &budgetRecorder{}
	budget := newCallBudget(50*time.Millisecond, recorder.kill)
	defer budget.stop()
	waitForBudget(t, 5*time.Second, func() bool {
		_, kills := recorder.snapshot()
		return kills == 1
	})
	if got := budget.expiredLimitDuration(0); got != 50*time.Millisecond {
		t.Fatalf("expired limit = %s, want the ordinary slice", got)
	}
}
