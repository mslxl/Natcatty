package runtime

import (
	"sync"
	"time"
)

// Timer is the part of time.Timer the watchdog needs.
type Timer interface {
	Stop() bool
}

// ScheduleFunc creates a one-shot timer that calls fn when it fires. Tests
// inject a deterministic implementation so a stall or start timeout needs no
// wall-clock wait.
type ScheduleFunc func(time.Duration, func()) Timer

// defaultSchedule uses the real clock.
func defaultSchedule(delay time.Duration, fn func()) Timer {
	return time.AfterFunc(delay, fn)
}

// watchdog is a re-armable one-shot timer. Re-arming invalidates the previous
// callback through a version counter, so a callback that already became due
// cannot fire twice.
type watchdog struct {
	schedule ScheduleFunc
	onFire   func()

	mu      sync.Mutex
	version uint64
	active  bool
	timer   Timer
}

func newWatchdog(schedule ScheduleFunc, onFire func()) *watchdog {
	if schedule == nil {
		schedule = defaultSchedule
	}
	return &watchdog{schedule: schedule, onFire: onFire}
}

// Arm starts the watchdog, replacing any previous deadline.
func (w *watchdog) Arm(delay time.Duration) {
	w.mu.Lock()
	w.version++
	version := w.version
	w.active = true
	previous := w.timer
	w.timer = nil
	w.mu.Unlock()
	if previous != nil {
		previous.Stop()
	}

	timer := w.schedule(delay, func() {
		w.mu.Lock()
		if !w.active || w.version != version {
			w.mu.Unlock()
			return
		}
		w.active = false
		w.timer = nil
		w.mu.Unlock()
		w.onFire()
	})

	w.mu.Lock()
	if w.active && w.version == version {
		w.timer = timer
	}
	w.mu.Unlock()
}

// Stop disarms the watchdog. A callback that is already running may still
// call onFire, so Stop only promises that no new deadline fires.
func (w *watchdog) Stop() {
	w.mu.Lock()
	w.version++
	w.active = false
	timer := w.timer
	w.timer = nil
	w.mu.Unlock()
	if timer != nil {
		timer.Stop()
	}
}
