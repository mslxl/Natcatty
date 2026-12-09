package screen

import (
	"context"
	"errors"
	"sync"
	"time"
)

// WaitKind identifies one nct.screen wait method.
type WaitKind string

const (
	WaitFor       WaitKind = "waitFor"
	WaitForText   WaitKind = "waitForText"
	WaitForRegex  WaitKind = "waitForRegex"
	WaitForAny    WaitKind = "waitForAny"
	WaitForPrompt WaitKind = "waitForPrompt"
)

// WaitRequest is one wait against a Session's output buffer. Pattern is used
// by waitFor, waitForText, and waitForRegex; Patterns by waitForAny. A
// waitForPrompt ignores both and uses the shell prompt patterns.
type WaitRequest struct {
	Kind     WaitKind
	Label    string
	Pattern  Pattern
	Patterns []Pattern
	Timeout  time.Duration
}

// WaitResult carries the matched text, or the matched pattern index for
// waitForAny and waitForPrompt.
type WaitResult struct {
	Value string
	Index int
}

// Action is the user's answer to a wait-timeout dialog.
type Action int

const (
	// ActionAbort stops the run with "Script stopped by user".
	ActionAbort Action = iota
	// ActionRetry starts a fresh wait with the full timeout.
	ActionRetry
	// ActionSkip returns the method's skip value: "" for text waits and -1
	// for pattern-index waits.
	ActionSkip
)

// TimeoutDialog asks the user how to proceed after a wait times out. A nil
// dialog means no window is available, so the default is ActionAbort.
type TimeoutDialog func(ctx context.Context, label string, timeout time.Duration) (Action, error)

// Timer is the timeout primitive a Clock returns.
type Timer interface {
	C() <-chan time.Time
	Stop()
}

// Clock supplies wait timers. Tests inject a manually advanced clock so no
// wait test sleeps.
type Clock interface {
	NewTimer(d time.Duration) Timer
}

// Errors a wait returns to the host.
var (
	// ErrStopped reports that the run stopped while a wait was pending.
	ErrStopped = errors.New("Script stopped")
	// ErrAborted reports that the user aborted a timed-out wait.
	ErrAborted = errors.New("Script stopped by user")
	// ErrBufferDisposed reports that the Session's output buffer was removed.
	ErrBufferDisposed = errors.New("Session output buffer disposed")
)

// Manager keeps one Buffer per Session and runs waits against them.
type Manager struct {
	clock  Clock
	dialog TimeoutDialog

	mu      sync.Mutex
	buffers map[string]*Buffer
}

// NewManager creates a Manager. A nil clock uses wall time; a nil dialog
// defaults every timeout to Abort.
func NewManager(clock Clock, dialog TimeoutDialog) *Manager {
	if clock == nil {
		clock = systemClock{}
	}
	return &Manager{clock: clock, dialog: dialog, buffers: map[string]*Buffer{}}
}

// Buffer returns the Session's buffer, creating it on first use.
func (m *Manager) Buffer(sessionID string) *Buffer {
	m.mu.Lock()
	defer m.mu.Unlock()
	buffer := m.buffers[sessionID]
	if buffer == nil {
		buffer = newBuffer(DefaultBufferSize)
		m.buffers[sessionID] = buffer
	}
	return buffer
}

// Append feeds live Session output into its buffer.
func (m *Manager) Append(sessionID string, data []byte) {
	if len(data) == 0 {
		return
	}
	m.Buffer(sessionID).Append(string(data))
}

// Remove settles pending waits and forgets the Session's buffer.
func (m *Manager) Remove(sessionID string) {
	m.mu.Lock()
	buffer := m.buffers[sessionID]
	delete(m.buffers, sessionID)
	m.mu.Unlock()
	if buffer != nil {
		buffer.dispose()
	}
}

// Wait blocks until the request matches fresh output, the timeout elapses, or
// the run stops. A timeout asks the dialog seam; Retry starts over, Skip
// returns the method's skip value, and Abort fails with ErrAborted.
func (m *Manager) Wait(ctx context.Context, sessionID string, request WaitRequest) (WaitResult, error) {
	buffer := m.Buffer(sessionID)
	for {
		result, timedOut, err := m.waitOnce(ctx, buffer, request)
		if err != nil {
			if ctx.Err() != nil {
				return WaitResult{}, ErrStopped
			}
			return WaitResult{}, err
		}
		if !timedOut {
			return result, nil
		}
		action := ActionAbort
		if m.dialog != nil {
			action, err = m.dialog(ctx, request.Label, request.Timeout)
			if err != nil {
				if ctx.Err() != nil {
					return WaitResult{}, ErrStopped
				}
				return WaitResult{}, err
			}
		}
		if ctx.Err() != nil {
			return WaitResult{}, ErrStopped
		}
		switch action {
		case ActionRetry:
			continue
		case ActionSkip:
			return skipResult(request.Kind), nil
		default:
			return WaitResult{}, ErrAborted
		}
	}
}

func (m *Manager) waitOnce(ctx context.Context, buffer *Buffer, request WaitRequest) (WaitResult, bool, error) {
	pending := &waiter{}
	buffer.addWaiter(pending)
	defer buffer.removeWaiter(pending)

	buffer.mu.Lock()
	if buffer.closed {
		buffer.mu.Unlock()
		return WaitResult{}, false, ErrBufferDisposed
	}
	result, boundary, err := buffer.tryLocked(request)
	pending.boundary = boundary
	changed := buffer.changed
	dead := buffer.dead
	buffer.mu.Unlock()
	if err != nil {
		return WaitResult{}, false, err
	}
	if result != nil {
		return *result, false, nil
	}

	timer := m.clock.NewTimer(request.Timeout)
	defer timer.Stop()
	for {
		select {
		case <-changed:
			buffer.mu.Lock()
			result, _, err = buffer.tryWithBoundaryLocked(request, pending.boundary)
			changed = buffer.changed
			dead = buffer.dead
			buffer.mu.Unlock()
			if err != nil {
				return WaitResult{}, false, err
			}
			if result != nil {
				return *result, false, nil
			}
		case <-timer.C():
			return WaitResult{}, true, nil
		case <-dead:
			return WaitResult{}, false, ErrBufferDisposed
		case <-ctx.Done():
			return WaitResult{}, false, ErrStopped
		}
	}
}

// tryLocked runs the first scan and reports the freshness boundary the wait
// keeps for its lifetime.
func (b *Buffer) tryLocked(request WaitRequest) (*WaitResult, int, error) {
	switch request.Kind {
	case WaitFor:
		boundary := b.currentFreshBoundaryLocked()
		pattern, err := preparePattern(request.Pattern)
		if err != nil {
			return nil, boundary, err
		}
		if request.Pattern.Mode == MatchRegexStart {
			return b.consumeStartLocked(pattern, boundary), boundary, nil
		}
		return b.consumeEndLocked(pattern, boundary), boundary, nil
	case WaitForText:
		boundary := b.currentFreshBoundaryLocked()
		pattern, err := preparePattern(request.Pattern)
		if err != nil {
			return nil, boundary, err
		}
		return b.consumeEndLocked(pattern, boundary), boundary, nil
	case WaitForRegex:
		boundary := b.currentFreshBoundaryLocked()
		pattern, err := preparePattern(request.Pattern)
		if err != nil {
			return nil, boundary, err
		}
		return b.consumeStartLocked(pattern, boundary), boundary, nil
	case WaitForAny:
		boundary := b.currentFreshBoundaryLocked()
		patterns, err := preparePatterns(request.Patterns)
		if err != nil {
			return nil, boundary, err
		}
		return b.consumeAnyLocked(patterns, boundary), boundary, nil
	case WaitForPrompt:
		patterns := promptPatterns()
		// Check the preserved startup prompt before computing the fresh
		// boundary, which may clear seededLength as a side effect.
		index, matched, err := b.consumePreservedLocked(patterns)
		if err != nil {
			return nil, 0, err
		}
		if matched {
			return &WaitResult{Index: index}, 0, nil
		}
		boundary := b.currentTailFreshBoundaryLocked()
		prepared, err := preparePatterns(patterns)
		if err != nil {
			return nil, boundary, err
		}
		return b.consumeAnyLocked(prepared, boundary), boundary, nil
	default:
		return nil, 0, errors.New("nct: unknown wait kind")
	}
}

// tryWithBoundaryLocked rescans after new output using the boundary captured
// when the wait started.
func (b *Buffer) tryWithBoundaryLocked(request WaitRequest, boundary int) (*WaitResult, int, error) {
	switch request.Kind {
	case WaitFor:
		pattern, err := preparePattern(request.Pattern)
		if err != nil {
			return nil, boundary, err
		}
		if request.Pattern.Mode == MatchRegexStart {
			return b.consumeStartLocked(pattern, boundary), boundary, nil
		}
		return b.consumeEndLocked(pattern, boundary), boundary, nil
	case WaitForText:
		pattern, err := preparePattern(request.Pattern)
		if err != nil {
			return nil, boundary, err
		}
		return b.consumeEndLocked(pattern, boundary), boundary, nil
	case WaitForRegex:
		pattern, err := preparePattern(request.Pattern)
		if err != nil {
			return nil, boundary, err
		}
		return b.consumeStartLocked(pattern, boundary), boundary, nil
	case WaitForAny:
		patterns, err := preparePatterns(request.Patterns)
		if err != nil {
			return nil, boundary, err
		}
		return b.consumeAnyLocked(patterns, boundary), boundary, nil
	case WaitForPrompt:
		patterns := promptPatterns()
		index, matched, err := b.consumePreservedLocked(patterns)
		if err != nil {
			return nil, boundary, err
		}
		if matched {
			return &WaitResult{Index: index}, boundary, nil
		}
		prepared, err := preparePatterns(patterns)
		if err != nil {
			return nil, boundary, err
		}
		return b.consumeAnyLocked(prepared, boundary), boundary, nil
	default:
		return nil, 0, errors.New("nct: unknown wait kind")
	}
}

func skipResult(kind WaitKind) WaitResult {
	if kind == WaitForAny || kind == WaitForPrompt {
		return WaitResult{Index: -1}
	}
	return WaitResult{Value: ""}
}

// SystemClock returns the wall-clock timer source. The runtime's dialog
// timeout reuses it; tests inject their own Clock instead.
func SystemClock() Clock { return systemClock{} }

type systemClock struct{}

func (systemClock) NewTimer(d time.Duration) Timer {
	return &systemTimer{timer: time.NewTimer(d)}
}

type systemTimer struct {
	timer *time.Timer
}

func (t *systemTimer) C() <-chan time.Time { return t.timer.C }
func (t *systemTimer) Stop()               { t.timer.Stop() }
