package screen

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeClock is advanced by the test; no wait test sleeps.
type fakeClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*fakeTimer
}

type fakeTimer struct {
	clock    *fakeClock
	deadline time.Time
	ch       chan time.Time
	stopped  bool
	fired    bool
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)}
}

func (c *fakeClock) NewTimer(d time.Duration) Timer {
	c.mu.Lock()
	defer c.mu.Unlock()
	timer := &fakeTimer{clock: c, deadline: c.now.Add(d), ch: make(chan time.Time, 1)}
	c.timers = append(c.timers, timer)
	return timer
}

func (c *fakeClock) Advance(d time.Duration) {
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

func (t *fakeTimer) C() <-chan time.Time { return t.ch }

func (t *fakeTimer) Stop() {
	t.clock.mu.Lock()
	t.stopped = true
	t.clock.mu.Unlock()
}

type waitOutcome struct {
	result WaitResult
	err    error
}

func startWait(manager *Manager, ctx context.Context, request WaitRequest) <-chan waitOutcome {
	outcome := make(chan waitOutcome, 1)
	go func() {
		result, err := manager.Wait(ctx, "session", request)
		outcome <- waitOutcome{result: result, err: err}
	}()
	return outcome
}

func awaitOutcome(t *testing.T, outcome <-chan waitOutcome) waitOutcome {
	t.Helper()
	select {
	case result := <-outcome:
		return result
	case <-time.After(5 * time.Second):
		t.Fatal("wait did not settle")
		return waitOutcome{}
	}
}

func requirePending(t *testing.T, outcome <-chan waitOutcome) {
	t.Helper()
	select {
	case result := <-outcome:
		t.Fatalf("wait settled early: %#v", result)
	case <-time.After(20 * time.Millisecond):
	}
}

func dialogRecorder(actions ...Action) (TimeoutDialog, *int) {
	calls := 0
	return func(context.Context, string, time.Duration) (Action, error) {
		action := ActionAbort
		if calls < len(actions) {
			action = actions[calls]
		}
		calls++
		return action, nil
	}, &calls
}

func TestBufferKeepsNewestMiB(t *testing.T) {
	manager := NewManager(newFakeClock(), nil)
	chunk := strings.Repeat("a", 1000)
	for index := 0; index < 1200; index++ {
		manager.Append("session", []byte(chunk))
	}
	buffer := manager.Buffer("session")
	if buffer.Len() > DefaultBufferSize {
		t.Fatalf("buffer length = %d, want at most %d", buffer.Len(), DefaultBufferSize)
	}
	manager.Append("session", []byte("newest-marker"))
	if !strings.HasSuffix(buffer.Text(), "newest-marker") {
		t.Fatal("buffer dropped the newest output")
	}
}

func TestFreshTailSlackRejectsStaleMatch(t *testing.T) {
	clock := newFakeClock()
	dialog, calls := dialogRecorder(ActionAbort)
	manager := NewManager(clock, dialog)
	manager.Append("session", []byte("OLD READY"))
	manager.Append("session", []byte(strings.Repeat("x", 600)))

	outcome := startWait(manager, context.Background(), WaitRequest{
		Kind: WaitForText, Label: "OLD READY", Timeout: time.Second,
		Pattern: Pattern{Mode: MatchLiteralEnd, Source: "OLD READY"},
	})
	requirePending(t, outcome)
	clock.Advance(time.Second)
	result := awaitOutcome(t, outcome)
	if !errors.Is(result.err, ErrAborted) {
		t.Fatalf("wait error = %v, want ErrAborted", result.err)
	}
	if *calls != 1 {
		t.Fatalf("dialog calls = %d, want 1", *calls)
	}

	// A fresh match still resolves after the stale one is skipped.
	manager.Append("session", []byte("READY"))
	fresh := startWait(manager, context.Background(), WaitRequest{
		Kind: WaitForText, Label: "READY", Timeout: time.Second,
		Pattern: Pattern{Mode: MatchLiteralEnd, Source: "READY"},
	})
	result = awaitOutcome(t, fresh)
	if result.err != nil || result.result.Value != "READY" {
		t.Fatalf("fresh wait = %#v", result)
	}
}

func TestLiveOutputWakesWaitWithFakeClock(t *testing.T) {
	clock := newFakeClock()
	manager := NewManager(clock, nil)
	manager.Append("session", []byte(strings.Repeat("x", 600)))

	outcome := startWait(manager, context.Background(), WaitRequest{
		Kind: WaitForText, Label: "READY", Timeout: time.Minute,
		Pattern: Pattern{Mode: MatchLiteralEnd, Source: "READY"},
	})
	requirePending(t, outcome)
	manager.Append("session", []byte("READY"))
	result := awaitOutcome(t, outcome)
	if result.err != nil || result.result.Value != "READY" {
		t.Fatalf("wait = %#v", result)
	}
}

func TestStartupSeedMakesWholeViewportWaitable(t *testing.T) {
	manager := NewManager(newFakeClock(), nil)
	seed := strings.Repeat("menu-row\n", 80) + "bastion-menu-label"
	manager.Buffer("session").Seed(seed, "", "")

	outcome := startWait(manager, context.Background(), WaitRequest{
		Kind: WaitForText, Label: "bastion-menu-label", Timeout: time.Second,
		Pattern: Pattern{Mode: MatchLiteralEnd, Source: "bastion-menu-label"},
	})
	result := awaitOutcome(t, outcome)
	if result.err != nil || result.result.Value != "bastion-menu-label" {
		t.Fatalf("seeded wait = %#v", result)
	}
}

func TestStartupPromptPreservedForWaitForPrompt(t *testing.T) {
	manager := NewManager(newFakeClock(), nil)
	manager.Buffer("session").Seed("login banner\nroot# ", "", "")

	outcome := startWait(manager, context.Background(), WaitRequest{
		Kind: WaitForPrompt, Label: "shell prompt", Timeout: time.Second,
	})
	result := awaitOutcome(t, outcome)
	if result.err != nil {
		t.Fatalf("waitForPrompt error = %v", result.err)
	}
	if result.result.Index < 0 {
		t.Fatalf("waitForPrompt index = %d, want a prompt match", result.result.Index)
	}
}

func TestSendConsumesStartupSeed(t *testing.T) {
	clock := newFakeClock()
	dialog, _ := dialogRecorder(ActionAbort)
	manager := NewManager(clock, dialog)
	buffer := manager.Buffer("session")
	buffer.Seed("old prompt\n", "", "")
	buffer.InvalidateStartupSeed()

	outcome := startWait(manager, context.Background(), WaitRequest{
		Kind: WaitForText, Label: "old prompt", Timeout: time.Second,
		Pattern: Pattern{Mode: MatchLiteralEnd, Source: "old prompt"},
	})
	requirePending(t, outcome)
	clock.Advance(time.Second)
	if result := awaitOutcome(t, outcome); !errors.Is(result.err, ErrAborted) {
		t.Fatalf("wait after send = %v, want ErrAborted", result.err)
	}
}

func TestConsumeThroughAbsoluteKeepsLaterOutput(t *testing.T) {
	manager := NewManager(newFakeClock(), nil)
	buffer := manager.Buffer("session")
	buffer.Seed("seeded\n", "", "")
	before := buffer.Len()
	buffer.ConsumeThroughAbsolute(before)
	manager.Append("session", []byte("post-send marker"))
	buffer.ConsumeThroughAbsolute(before)

	outcome := startWait(manager, context.Background(), WaitRequest{
		Kind: WaitForText, Label: "post-send marker", Timeout: time.Second,
		Pattern: Pattern{Mode: MatchLiteralEnd, Source: "post-send marker"},
	})
	result := awaitOutcome(t, outcome)
	if result.err != nil || result.result.Value != "post-send marker" {
		t.Fatalf("wait = %#v", result)
	}
}

func TestWaitForRegexDotAllAndEdgeWildcards(t *testing.T) {
	manager := NewManager(newFakeClock(), nil)
	manager.Append("session", []byte("alpha\nbeta\ngamma"))

	outcome := startWait(manager, context.Background(), WaitRequest{
		Kind: WaitForRegex, Label: "alpha.*gamma", Timeout: time.Second,
		Pattern: Pattern{Mode: MatchRegexStart, Source: "alpha.*gamma", Flags: "s"},
	})
	result := awaitOutcome(t, outcome)
	if result.err != nil || result.result.Value != "alpha\nbeta\ngamma" {
		t.Fatalf("dotAll wait = %#v", result)
	}

	// A leading .* on stale bytes must still be fresh at the marker, and the
	// returned value starts at the fresh line.
	manager.Append("session", []byte(strings.Repeat("x", 700)))
	manager.Append("session", []byte("READY"))
	outcome = startWait(manager, context.Background(), WaitRequest{
		Kind: WaitForRegex, Label: ".*READY", Timeout: time.Second,
		Pattern: Pattern{Mode: MatchRegexStart, Source: ".*READY", Flags: "s"},
	})
	result = awaitOutcome(t, outcome)
	if result.err != nil || result.result.Value != "READY" {
		t.Fatalf("edge wildcard wait = %#v", result)
	}
}

func TestWaitForAnyReturnsIndex(t *testing.T) {
	manager := NewManager(newFakeClock(), nil)
	manager.Append("session", []byte("beta"))

	outcome := startWait(manager, context.Background(), WaitRequest{
		Kind: WaitForAny, Label: "alpha | beta", Timeout: time.Second,
		Patterns: []Pattern{
			{Mode: MatchLiteralEnd, Source: "alpha"},
			{Mode: MatchLiteralEnd, Source: "beta"},
		},
	})
	result := awaitOutcome(t, outcome)
	if result.err != nil || result.result.Index != 1 {
		t.Fatalf("waitForAny = %#v", result)
	}
}

func TestTimeoutDialogRetryThenSkip(t *testing.T) {
	clock := newFakeClock()
	dialog, calls := dialogRecorder(ActionRetry, ActionSkip)
	manager := NewManager(clock, dialog)
	outcome := startWait(manager, context.Background(), WaitRequest{
		Kind: WaitForAny, Label: "never", Timeout: time.Second,
		Patterns: []Pattern{{Mode: MatchLiteralEnd, Source: "never"}},
	})
	requirePending(t, outcome)
	clock.Advance(time.Second)
	// The retry registers a fresh timer; advance again.
	requirePending(t, outcome)
	clock.Advance(time.Second)
	result := awaitOutcome(t, outcome)
	if result.err != nil || result.result.Index != -1 {
		t.Fatalf("skip result = %#v", result)
	}
	if *calls != 2 {
		t.Fatalf("dialog calls = %d, want 2", *calls)
	}
}

func TestTimeoutWithoutDialogAborts(t *testing.T) {
	clock := newFakeClock()
	manager := NewManager(clock, nil)
	outcome := startWait(manager, context.Background(), WaitRequest{
		Kind: WaitForText, Label: "never", Timeout: time.Second,
		Pattern: Pattern{Mode: MatchLiteralEnd, Source: "never"},
	})
	requirePending(t, outcome)
	clock.Advance(time.Second)
	if result := awaitOutcome(t, outcome); !errors.Is(result.err, ErrAborted) {
		t.Fatalf("no-window timeout = %v, want ErrAborted", result.err)
	}
}

func TestStopSettlesPendingWait(t *testing.T) {
	manager := NewManager(newFakeClock(), nil)
	ctx, cancel := context.WithCancel(context.Background())
	outcome := startWait(manager, ctx, WaitRequest{
		Kind: WaitForText, Label: "never", Timeout: time.Hour,
		Pattern: Pattern{Mode: MatchLiteralEnd, Source: "never"},
	})
	requirePending(t, outcome)
	cancel()
	if result := awaitOutcome(t, outcome); !errors.Is(result.err, ErrStopped) {
		t.Fatalf("stopped wait = %v, want ErrStopped", result.err)
	}
}

func TestRemoveSettlesPendingWait(t *testing.T) {
	manager := NewManager(newFakeClock(), nil)
	outcome := startWait(manager, context.Background(), WaitRequest{
		Kind: WaitForText, Label: "never", Timeout: time.Hour,
		Pattern: Pattern{Mode: MatchLiteralEnd, Source: "never"},
	})
	requirePending(t, outcome)
	manager.Remove("session")
	if result := awaitOutcome(t, outcome); !errors.Is(result.err, ErrBufferDisposed) {
		t.Fatalf("removed wait = %v, want ErrBufferDisposed", result.err)
	}
}
