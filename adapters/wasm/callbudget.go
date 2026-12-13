package wasm

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	appplugin "github.com/mslxl/natcatty/application/plugin"
)

// callBudget enforces the guest compute slice of one dispatch call. A service
// host import pauses the budget while its host work runs, so a user trust
// confirmation or a bounded network dial is not charged to the guest, while
// ordinary guest compute before and after the import stays bounded.
//
// The budget owns a generation-tagged timer: pausing invalidates any callback
// that has already fired but has not yet observed the pause, so a resumed
// budget never expires from a stale timer.
type callBudget struct {
	mu        sync.Mutex
	remaining time.Duration
	deadline  time.Time
	timer     *time.Timer
	gen       uint64
	paused    bool
	stopped   bool
	expired   bool
	onExpire  func()

	// slice is the ordinary compute slice this budget enforces. expiredFor
	// records the limit that actually expired so the runtime can report it in
	// a DeadlineError instead of always naming the ordinary slice.
	slice      time.Duration
	expiredFor time.Duration
	// killPending marks a long operation that has exhausted its grant or idle
	// grace: the guest gets one more grace to unwind before the harness kills
	// the module. stop cancels that pending kill.
	killPending bool
	// reported records that this dispatch already delivered its one terminal
	// LongOperationResult. A recovery grant opened after a failed operation
	// must not emit a second terminal outcome.
	reported bool

	// Long-operation state. A long operation replaces the ordinary call
	// deadline with an absolute granted deadline plus a heartbeat-driven idle
	// grace, so a guest that keeps heartbeating may run up to the grant while
	// a guest that stops heartbeating is stopped after the grace.
	long           bool
	longDeadline   time.Time
	longGrant      time.Duration
	longGrace      time.Duration
	longCancelled  bool
	onLongProgress func(progress uint32, message string)
	onLongDone     func(appplugin.LongOperationResult)

	// grantCeiling caps any long-operation grant this budget issues. A
	// data-provider caller sets it to its own deadline; the ordinary slice is
	// never shortened by it. Zero means only the host's long-operation ceiling
	// applies.
	grantCeiling time.Time
}

// newCallBudget starts a budget of total guest compute time. onExpire runs at
// most once when the budget is exhausted.
func newCallBudget(total time.Duration, onExpire func()) *callBudget {
	budget := &callBudget{remaining: total, slice: total, onExpire: onExpire}
	budget.deadline = time.Now().Add(total)
	budget.armLocked(total)
	return budget
}

func loadCallBudget(ref *atomic.Pointer[callBudget]) *callBudget {
	if ref == nil {
		return nil
	}
	return ref.Load()
}

// setGrantCeiling caps any long-operation grant this budget issues without
// shortening the ordinary slice. A data-provider call sets the caller's
// deadline here after the budget is installed and before the guest runs.
func (b *callBudget) setGrantCeiling(deadline time.Time) {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.grantCeiling = deadline
	b.mu.Unlock()
}

// grantCeilingDeadline reports the configured grant ceiling. A zero time means
// no caller ceiling.
func (b *callBudget) grantCeilingDeadline() time.Time {
	if b == nil {
		return time.Time{}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.grantCeiling
}

func (b *callBudget) armLocked(after time.Duration) {
	b.gen++
	gen := b.gen
	b.timer = time.AfterFunc(after, func() { b.fire(gen) })
}

// armKillLocked schedules the fallback kill for a long operation that has
// exhausted its limit. The guest has one grace to unwind; stop cancels it.
func (b *callBudget) armKillLocked(after time.Duration) {
	b.gen++
	gen := b.gen
	b.timer = time.AfterFunc(after, func() { b.fireKill(gen) })
}

// fireKill runs a pending cooperative kill. A guest that returned (and whose
// dispatch called stop) cancels it first, so an expired-then-unwound operation
// leaves the instance usable.
func (b *callBudget) fireKill(gen uint64) {
	b.mu.Lock()
	if b.stopped || !b.killPending || gen != b.gen {
		b.mu.Unlock()
		return
	}
	b.killPending = false
	kill := b.onExpire
	b.mu.Unlock()
	if kill != nil {
		kill()
	}
}

// expireLocked records that the budget is spent and reports how to finish.
// An ordinary call is killed immediately. A long operation instead reports
// its terminal timed-out (or cancelled) outcome once and arms the kill one
// grace later, so the guest can observe the expiry and unwind before the
// harness closes the module. grantExpired selects the limit recorded for the
// DeadlineError: the absolute grant or the heartbeat idle grace.
func (b *callBudget) expireLocked(grantExpired bool) (kill func(),
	done func(appplugin.LongOperationResult), report *appplugin.LongOperationResult) {
	// The first limit that expires is the one the caller must see in its
	// DeadlineError. A later recovery grant that also expires must not relabel
	// the dispatch after the terminal outcome was already reported.
	first := !b.expired
	b.expired = true
	if !b.long {
		if first {
			b.expiredFor = b.slice
		}
		return b.onExpire, nil, nil
	}
	if first {
		if grantExpired && b.longGrant > 0 {
			b.expiredFor = b.longGrant
		} else {
			b.expiredFor = b.longGrace
		}
	}
	if b.onLongDone != nil && !b.reported {
		b.reported = true
		outcome := appplugin.LongOperationTimedOut
		if b.longCancelled {
			outcome = appplugin.LongOperationCancelled
		}
		report = &appplugin.LongOperationResult{Outcome: outcome}
		done = b.onLongDone
	}
	if b.onExpire != nil && !b.killPending {
		b.killPending = true
		b.armKillLocked(b.longGrace)
	}
	return nil, done, report
}

// cooperativeLongExpiry reports whether the budget expired while a long
// operation was active. In that case the host already told the guest
// timed_out or cancelled and gave it one grace to unwind, so a call that
// returns concurrently with the context error does not need to be recycled.
func (b *callBudget) cooperativeLongExpiry() bool {
	if b == nil {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return !b.stopped && b.long && b.expired
}

// expiredLimitDuration reports the limit that actually expired, or fallback
// when this budget never expired. It lets the runtime name the configured
// operation limit (or the idle grace) instead of the ordinary slice.
func (b *callBudget) expiredLimitDuration(fallback time.Duration) time.Duration {
	if b == nil {
		return fallback
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.expired && b.expiredFor > 0 {
		return b.expiredFor
	}
	return fallback
}

// fire expires the budget unless it was paused, stopped, or re-armed first.
// A long operation is expired cooperatively: the guest is told timed_out (or
// cancelled) and gets one grace to unwind before the fallback kill.
func (b *callBudget) fire(gen uint64) {
	b.mu.Lock()
	if b.stopped || b.paused || b.expired || gen != b.gen {
		b.mu.Unlock()
		return
	}
	// The timer can fire for either limit: the idle watchdog (which is armed
	// no later than the grant) or the absolute grant itself. Record which one
	// actually ran out so DeadlineError names the configured limit instead of
	// always blaming the idle grace.
	grantExpired := b.long && !time.Now().Before(b.longDeadline)
	kill, done, report := b.expireLocked(grantExpired)
	b.mu.Unlock()
	if done != nil && report != nil {
		done(*report)
	}
	if kill != nil {
		kill()
	}
}

// pause stops the compute clock while a host import runs. It expires a budget
// that was already spent rather than granting host work after the limit.
func (b *callBudget) pause() {
	if b == nil {
		return
	}
	b.mu.Lock()
	if b.stopped || b.paused || b.expired {
		b.mu.Unlock()
		return
	}
	b.remaining = time.Until(b.deadline)
	b.paused = true
	// Invalidate a callback that may already be waiting for the lock.
	b.gen++
	if b.timer != nil {
		b.timer.Stop()
		b.timer = nil
	}
	spent := b.remaining <= 0
	var kill func()
	var done func(appplugin.LongOperationResult)
	var report *appplugin.LongOperationResult
	if spent {
		grantExpired := b.long && !time.Now().Before(b.longDeadline)
		kill, done, report = b.expireLocked(grantExpired)
	}
	b.mu.Unlock()
	if done != nil && report != nil {
		done(*report)
	}
	if kill != nil {
		kill()
	}
}

// resume restarts the compute clock after host work returned.
func (b *callBudget) resume() {
	if b == nil {
		return
	}
	b.mu.Lock()
	if b.stopped || !b.paused || b.expired {
		b.mu.Unlock()
		return
	}
	b.paused = false
	grantExpired := b.long && !time.Now().Before(b.longDeadline)
	if grantExpired {
		b.remaining = 0
	}
	if b.remaining <= 0 {
		kill, done, report := b.expireLocked(grantExpired)
		b.mu.Unlock()
		if done != nil && report != nil {
			done(*report)
		}
		if kill != nil {
			kill()
		}
		return
	}
	b.deadline = time.Now().Add(b.remaining)
	b.armLocked(b.remaining)
	b.mu.Unlock()
}

// stop releases the budget when the dispatch call returns. It never expires
// the budget.
func (b *callBudget) stop() {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.stopped = true
	b.gen++
	b.killPending = false
	if b.timer != nil {
		b.timer.Stop()
		b.timer = nil
	}
	b.mu.Unlock()
}

// beginLong enters long-operation mode for the in-flight dispatch. grant is
// the absolute deadline the host is willing to give, idleGrace is how long
// the guest may go without a heartbeat, and the callbacks report progress and
// the typed terminal outcome. It returns false when no ordinary call is in
// flight or an operation is already active.
func (b *callBudget) beginLong(grant, idleGrace time.Duration,
	progress func(uint32, string), done func(appplugin.LongOperationResult)) (time.Duration, bool) {
	if b == nil {
		return 0, false
	}
	if grant <= 0 {
		return 0, false
	}
	if idleGrace <= 0 {
		idleGrace = grant
	}
	b.mu.Lock()
	if b.stopped || b.expired || b.long || b.paused {
		b.mu.Unlock()
		return 0, false
	}
	b.long = true
	b.longDeadline = time.Now().Add(grant)
	b.longGrant = grant
	// The configured idle grace is kept unclamped: it is also the window a
	// host import that outlives the grant gets to return before the fallback
	// kill. The idle watchdog itself is armed no later than the grant.
	b.longGrace = idleGrace
	b.longCancelled = false
	b.killPending = false
	b.onLongProgress = progress
	b.onLongDone = done
	idle := minDuration(idleGrace, grant)
	b.deadline = time.Now().Add(idle)
	b.remaining = idle
	b.armLocked(idle)
	b.mu.Unlock()
	return grant, true
}

// Long-operation heartbeat results.
const (
	LongHeartbeatContinue  int32 = 0
	LongHeartbeatCancelled int32 = 1
	LongHeartbeatExpired   int32 = 2
	LongHeartbeatInvalid   int32 = -1
)

// longHeartbeat reports progress and re-arms the idle watchdog. It returns
// continue, cancellation requested, expired, or invalid.
func (b *callBudget) longHeartbeat(progress uint32, message string) int32 {
	if b == nil {
		return LongHeartbeatInvalid
	}
	b.mu.Lock()
	if !b.long || b.stopped {
		b.mu.Unlock()
		return LongHeartbeatInvalid
	}
	if b.expired {
		b.mu.Unlock()
		return LongHeartbeatExpired
	}
	if b.longCancelled {
		// Give the guest one idle grace to unwind after observing the
		// cancellation request.
		b.armLocked(minDuration(b.longGrace, time.Until(b.longDeadline)))
		report := b.onLongProgress
		b.mu.Unlock()
		// The message is optional, so an empty one is still a progress report.
		if report != nil {
			report(progress, message)
		}
		return LongHeartbeatCancelled
	}
	remaining := time.Until(b.longDeadline)
	if remaining <= 0 {
		kill, done, report := b.expireLocked(true)
		b.mu.Unlock()
		if done != nil && report != nil {
			done(*report)
		}
		if kill != nil {
			kill()
		}
		return LongHeartbeatExpired
	}
	idle := minDuration(b.longGrace, remaining)
	b.deadline = time.Now().Add(idle)
	b.remaining = idle
	b.armLocked(idle)
	report := b.onLongProgress
	b.mu.Unlock()
	if report != nil {
		report(progress, message)
	}
	return LongHeartbeatContinue
}

// longEnd records the guest's terminal outcome. It accepts completed, failed,
// cancelled, or timed_out: a guest that observes its own expiry reports the
// typed timeout itself. An already expired operation returns Expired and does
// not re-arm anything, so the pending cooperative kill stays cancellable by
// stop. A live operation is re-armed with a short unwind window so the
// dispatch export can return.
func (b *callBudget) longEnd(outcome int32, detail string) int32 {
	if b == nil {
		return LongHeartbeatInvalid
	}
	if outcome < int32(appplugin.LongOperationCompleted) ||
		outcome > int32(appplugin.LongOperationTimedOut) {
		return LongHeartbeatInvalid
	}
	b.mu.Lock()
	if !b.long || b.stopped {
		b.mu.Unlock()
		return LongHeartbeatInvalid
	}
	if b.expired {
		b.mu.Unlock()
		return LongHeartbeatExpired
	}
	b.long = false
	b.longCancelled = false
	unwind := b.longGrace
	if unwind <= 0 {
		unwind = 500 * time.Millisecond
	}
	b.deadline = time.Now().Add(unwind)
	b.remaining = unwind
	b.armLocked(unwind)
	var done func(appplugin.LongOperationResult)
	if !b.reported {
		b.reported = true
		done = b.onLongDone
	}
	b.onLongProgress = nil
	b.mu.Unlock()
	if done != nil {
		done(appplugin.LongOperationResult{
			Outcome: appplugin.LongOperationOutcome(outcome),
			Message: detail,
		})
	}
	return LongHeartbeatContinue
}

// longCancelledStatus reports whether cancellation was requested. It returns
// invalid when no long operation is active.
func (b *callBudget) longCancelledStatus() int32 {
	if b == nil {
		return LongHeartbeatInvalid
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.long || b.stopped {
		return LongHeartbeatInvalid
	}
	if b.longCancelled {
		return LongHeartbeatCancelled
	}
	return LongHeartbeatContinue
}

// requestLongCancel asks the operation to stop. The guest observes the
// request on its next heartbeat and has one idle grace to unwind.
func (b *callBudget) requestLongCancel() bool {
	if b == nil {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.long || b.stopped || b.expired {
		return false
	}
	b.longCancelled = true
	b.armLocked(minDuration(b.longGrace, time.Until(b.longDeadline)))
	return true
}

// finish reports a typed outcome when the dispatch returns without an
// explicit long_operation_end. An expired operation already reported
// timed_out, so it is not reported twice.
func (b *callBudget) finish(err error) {
	if b == nil {
		return
	}
	b.mu.Lock()
	if !b.long || b.stopped || b.expired {
		b.mu.Unlock()
		return
	}
	b.long = false
	b.onLongProgress = nil
	if b.reported {
		// The dispatch already delivered its terminal outcome; a recovery
		// operation must not produce a second one.
		b.mu.Unlock()
		return
	}
	b.reported = true
	done := b.onLongDone
	b.mu.Unlock()
	if done == nil {
		return
	}
	result := appplugin.LongOperationResult{Outcome: appplugin.LongOperationCompleted}
	switch {
	case err == nil:
	case errors.Is(err, context.DeadlineExceeded):
		result.Outcome = appplugin.LongOperationTimedOut
	case errors.Is(err, context.Canceled):
		result.Outcome = appplugin.LongOperationCancelled
	default:
		result.Outcome = appplugin.LongOperationFailed
	}
	if err != nil {
		result.Message = err.Error()
	}
	done(result)
}

func minDuration(a, b time.Duration) time.Duration {
	if a < b {
		return a
	}
	return b
}
