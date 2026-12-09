//go:build !ios && !android

package app

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	nctdialog "github.com/mslxl/natcatty/internal/nct/dialog"
	nctscreen "github.com/mslxl/natcatty/internal/nct/screen"
)

// fakeScriptDialogs records every request and answers from a channel. A fixed
// err models a host without a window.
type fakeScriptDialogs struct {
	requests chan nctdialog.Request
	answers  chan nctdialog.Answer
	err      error
}

func (f *fakeScriptDialogs) ShowDialog(ctx context.Context,
	request nctdialog.Request) (nctdialog.Answer, error) {
	f.requests <- request
	if f.err != nil {
		return nctdialog.Answer{}, f.err
	}
	select {
	case answer := <-f.answers:
		return answer, nil
	case <-ctx.Done():
		return nctdialog.Answer{}, ctx.Err()
	}
}

// waitClock is the ticket-12 Clock seam advanced by the test.
type waitClock struct {
	mu      sync.Mutex
	now     time.Time
	timers  []*waitTimer
	created chan struct{}
}

type waitTimer struct {
	clock    *waitClock
	deadline time.Time
	ch       chan time.Time
	stopped  bool
	fired    bool
}

func newWaitClock() *waitClock {
	return &waitClock{
		now:     time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC),
		created: make(chan struct{}, 8),
	}
}

func (c *waitClock) NewTimer(d time.Duration) nctscreen.Timer {
	c.mu.Lock()
	timer := &waitTimer{clock: c, deadline: c.now.Add(d), ch: make(chan time.Time, 1)}
	c.timers = append(c.timers, timer)
	c.mu.Unlock()
	select {
	case c.created <- struct{}{}:
	default:
	}
	return timer
}

func (c *waitClock) Advance(d time.Duration) {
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

func (t *waitTimer) C() <-chan time.Time { return t.ch }

func (t *waitTimer) Stop() {
	t.clock.mu.Lock()
	t.stopped = true
	t.clock.mu.Unlock()
}

type waitOutcome struct {
	result nctscreen.WaitResult
	err    error
}

// startTimedWait runs a waitForPrompt that is about to time out.
func startTimedWait(t *testing.T, host *scriptScreenHost) <-chan waitOutcome {
	t.Helper()
	done := make(chan waitOutcome, 1)
	go func() {
		result, err := host.Wait(context.Background(), "session-wait", nctscreen.WaitRequest{
			Kind: nctscreen.WaitForPrompt, Label: "shell prompt", Timeout: time.Second,
		})
		done <- waitOutcome{result: result, err: err}
	}()
	return done
}

func awaitRequest(t *testing.T, requests <-chan nctdialog.Request) nctdialog.Request {
	t.Helper()
	select {
	case request := <-requests:
		return request
	case <-time.After(2 * time.Second):
		t.Fatal("the wait-timeout dialog was never shown")
		return nctdialog.Request{}
	}
}

func awaitOutcome(t *testing.T, done <-chan waitOutcome) waitOutcome {
	t.Helper()
	select {
	case outcome := <-done:
		return outcome
	case <-time.After(2 * time.Second):
		t.Fatal("the wait did not finish")
		return waitOutcome{}
	}
}

// TestWaitTimeoutDialogBridgesRetrySkipAbort drives the shared dialog host
// from a timed-out wait on a fake clock: Retry starts a fresh wait, Skip
// returns the method's skip value, and Abort fails with the upstream message.
func TestWaitTimeoutDialogBridgesRetrySkipAbort(t *testing.T) {
	newHost := func(err error) (*scriptScreenHost, *waitClock, *fakeScriptDialogs) {
		clock := newWaitClock()
		dialogs := &fakeScriptDialogs{
			requests: make(chan nctdialog.Request, 4),
			answers:  make(chan nctdialog.Answer, 4),
			err:      err,
		}
		host := &scriptScreenHost{dialogs: dialogs}
		host.screens = nctscreen.NewManager(clock, host.waitTimeoutDialog)
		return host, clock, dialogs
	}

	t.Run("skip", func(t *testing.T) {
		host, clock, dialogs := newHost(nil)
		done := startTimedWait(t, host)
		<-clock.created
		clock.Advance(time.Second)

		request := awaitRequest(t, dialogs.requests)
		if request.Kind != nctdialog.KindWaitTimeout {
			t.Fatalf("request kind = %q", request.Kind)
		}
		if want := `Timed out waiting for "shell prompt" after 1000ms`; request.Message != want {
			t.Fatalf("request message = %q, want %q", request.Message, want)
		}
		dialogs.answers <- nctdialog.Answer{Text: "skip"}

		outcome := awaitOutcome(t, done)
		if outcome.err != nil || outcome.result.Index != -1 {
			t.Fatalf("outcome = %+v, want the -1 skip index", outcome)
		}
	})

	t.Run("abort", func(t *testing.T) {
		host, clock, dialogs := newHost(nil)
		done := startTimedWait(t, host)
		<-clock.created
		clock.Advance(time.Second)
		awaitRequest(t, dialogs.requests)
		dialogs.answers <- nctdialog.Answer{Text: "abort"}

		outcome := awaitOutcome(t, done)
		if !errors.Is(outcome.err, nctscreen.ErrAborted) {
			t.Fatalf("error = %v, want an abort", outcome.err)
		}
	})

	t.Run("retry then abort", func(t *testing.T) {
		host, clock, dialogs := newHost(nil)
		done := startTimedWait(t, host)
		<-clock.created
		clock.Advance(time.Second)
		awaitRequest(t, dialogs.requests)
		dialogs.answers <- nctdialog.Answer{Text: "retry"}

		<-clock.created
		clock.Advance(time.Second)
		awaitRequest(t, dialogs.requests)
		dialogs.answers <- nctdialog.Answer{Text: "abort"}

		outcome := awaitOutcome(t, done)
		if !errors.Is(outcome.err, nctscreen.ErrAborted) {
			t.Fatalf("error = %v, want an abort after the retry", outcome.err)
		}
	})

	t.Run("dismiss", func(t *testing.T) {
		host, clock, dialogs := newHost(nil)
		done := startTimedWait(t, host)
		<-clock.created
		clock.Advance(time.Second)
		awaitRequest(t, dialogs.requests)
		dialogs.answers <- nctdialog.Answer{Canceled: true}

		outcome := awaitOutcome(t, done)
		if outcome.err == nil || outcome.err.Error() != nctdialog.CancelledMessage {
			t.Fatalf("error = %v, want %q", outcome.err, nctdialog.CancelledMessage)
		}
	})

	t.Run("no window", func(t *testing.T) {
		host, clock, dialogs := newHost(nctdialog.ErrNoWindow)
		done := startTimedWait(t, host)
		<-clock.created
		clock.Advance(time.Second)
		awaitRequest(t, dialogs.requests)

		outcome := awaitOutcome(t, done)
		if !errors.Is(outcome.err, nctscreen.ErrAborted) {
			t.Fatalf("error = %v, want the Abort default", outcome.err)
		}
	})

	t.Run("no host", func(t *testing.T) {
		clock := newWaitClock()
		host := &scriptScreenHost{}
		host.screens = nctscreen.NewManager(clock, host.waitTimeoutDialog)
		done := startTimedWait(t, host)
		<-clock.created
		clock.Advance(time.Second)

		outcome := awaitOutcome(t, done)
		if !errors.Is(outcome.err, nctscreen.ErrAborted) {
			t.Fatalf("error = %v, want the Abort default", outcome.err)
		}
	})
}
