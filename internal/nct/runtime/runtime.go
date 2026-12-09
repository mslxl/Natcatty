// Package runtime supervises nct automation-script runs.
//
// The app never evaluates script source. Each run is a supervised child
// process: the Natcatty executable re-executed in worker mode (see
// internal/nct/worker). The worker speaks newline-delimited JSON RPC and asks
// this package back for every capability; the package performs all Session
// writes and run-record bookkeeping.
//
// Runs are FIFO per Session and parallel across Sessions. Exposed statuses are
// exactly running, paused, completed, and failed: a queued run has no record
// and is invisible to Runs. The port also carries the Session lifecycle and
// output hooks later trigger tickets extend; ticket 09 implements SessionClosed
// and leaves SessionOutput as a no-op.
package runtime

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"sort"
	"sync"
	"time"
)

// Status is a run's exposed state. StatusQueued is internal: a queued run has
// no record and is never listed.
type Status string

const (
	StatusQueued    Status = "queued"
	StatusRunning   Status = "running"
	StatusPaused    Status = "paused"
	StatusCompleted Status = "completed"
	StatusFailed    Status = "failed"
)

// Terminal retention matches the original renderer: the newest 200 finished
// runs survive, ordered by end time, then start time, then run id.
const (
	terminalRunLimit = 200
	logEntryLimit    = 200
)

// Errors returned by the run-control methods. The MCP adapter maps them to the
// stable mcp_not_found and mcp_conflict codes.
var (
	ErrNotFound    = errors.New("script run was not found")
	ErrConflict    = errors.New("script run is not active")
	ErrUnsupported = errors.New("script run operation is not supported")
)

// LogEntry is one line a script logged through nct.log or console.log.
type LogEntry struct {
	At      time.Time
	Message string
}

// Run is one script run's record. Source is kept internally so a queued or
// running run keeps the snapshot taken at submission; it is never serialized.
type Run struct {
	ID          string
	ScriptID    string
	SnippetID   string
	SessionID   string
	HostID      string
	ScriptLabel string
	Kind        string
	Language    string
	Source      string

	Status    Status
	StartedAt time.Time
	EndedAt   time.Time
	Error     string
	Logs      []LogEntry

	ctx     context.Context
	cancel  context.CancelFunc
	stopped bool
}

// SubmitRequest is one run submission with the source snapshot already taken.
type SubmitRequest struct {
	ScriptID    string
	SnippetID   string
	SessionID   string
	HostID      string
	ScriptLabel string
	Language    string
	Source      string
}

// Event is emitted when a run reaches a terminal state. It is a test and
// trigger seam; the MCP surface reads Runs instead.
type Event struct {
	RunID     string
	SessionID string
	Status    Status
	Error     string
}

// Host is the app-side capability surface the worker may call. Write is the
// only capability ticket 09 exposes; later tickets add screen reads, dialogs,
// and Session metadata.
type Host interface {
	Write(sessionID string, data []byte) error
}

// Options configure a Runtime. Host is required.
type Options struct {
	Host Host
	// Context bounds every run's worker process. Nil means context.Background.
	Context context.Context
	// Now is the clock; nil means time.Now. Tests inject a deterministic one.
	Now func() time.Time
	// NewRunID creates a unique run id; nil means crypto-random hex.
	NewRunID func() string
}

type sessionQueue struct {
	queue  []*Run
	active *Run
}

// Runtime supervises runs for the app. It is safe for concurrent use.
type Runtime struct {
	mu       sync.Mutex
	host     Host
	now      func() time.Time
	newRunID func() string
	ctx      context.Context
	cancel   context.CancelFunc
	closed   bool

	sessions map[string]*sessionQueue
	runs     map[string]*Run
	terminal []*Run

	events chan Event
}

// New creates a Runtime.
func New(opts Options) *Runtime {
	root := opts.Context
	if root == nil {
		root = context.Background()
	}
	ctx, cancel := context.WithCancel(root)
	clock := opts.Now
	if clock == nil {
		clock = time.Now
	}
	newID := opts.NewRunID
	if newID == nil {
		newID = randomRunID
	}
	return &Runtime{
		host:     opts.Host,
		now:      clock,
		newRunID: newID,
		ctx:      ctx,
		cancel:   cancel,
		sessions: map[string]*sessionQueue{},
		runs:     map[string]*Run{},
		events:   make(chan Event, 256),
	}
}

// Events exposes terminal transitions for tests and later trigger wiring. The
// send is best-effort, so a slow consumer never blocks a run.
func (r *Runtime) Events() <-chan Event {
	return r.events
}

func (r *Runtime) sessionLocked(id string) *sessionQueue {
	queue := r.sessions[id]
	if queue == nil {
		queue = &sessionQueue{}
		r.sessions[id] = queue
	}
	return queue
}

// Submit snapshots a run request, enqueues it on its Session's FIFO, and
// returns immediately. When the Session has no active run the record is
// created synchronously, so a caller that lists right after Submit sees the
// running run.
func (r *Runtime) Submit(ctx context.Context, request SubmitRequest) (Run, error) {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return Run{}, errors.New("script runtime is closed")
	}
	run := &Run{
		ID:          r.uniqueIDLocked(),
		ScriptID:    request.ScriptID,
		SnippetID:   request.SnippetID,
		SessionID:   request.SessionID,
		HostID:      request.HostID,
		ScriptLabel: request.ScriptLabel,
		Kind:        "script",
		Language:    request.Language,
		Source:      request.Source,
		Status:      StatusQueued,
	}
	r.runs[run.ID] = run
	queue := r.sessionLocked(run.SessionID)
	queue.queue = append(queue.queue, run)

	var started *Run
	if queue.active == nil {
		started = r.startHeadLocked(queue)
	}
	snapshot := cloneRun(run)
	r.mu.Unlock()

	if started != nil {
		go r.execute(started)
	}
	return snapshot, nil
}

// Lookup returns a run record by id, including a queued run that Runs hides.
// The MCP adapter uses it to resolve a stop target before checking its Session
// scope.
func (r *Runtime) Lookup(id string) (Run, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	run, ok := r.runs[id]
	if !ok {
		return Run{}, false
	}
	return cloneRun(run), true
}

// Runs returns the exposed run records, optionally filtered by Session, newest
// start first with ties broken by run id. Queued runs are omitted.
func (r *Runtime) Runs(sessionID string) []Run {
	r.mu.Lock()
	records := make([]Run, 0, len(r.runs))
	for _, run := range r.runs {
		if run.Status == StatusQueued {
			continue
		}
		if sessionID != "" && run.SessionID != sessionID {
			continue
		}
		records = append(records, cloneRun(run))
	}
	r.mu.Unlock()

	sort.SliceStable(records, func(left, right int) bool {
		return startedNewer(records[left], records[right])
	})
	return records
}

// Stop invalidates a queued run or fails an active one. Stopping a terminal run
// is a conflict; an unknown id is ErrNotFound.
func (r *Runtime) Stop(id string) error {
	r.mu.Lock()
	run, ok := r.runs[id]
	if !ok {
		r.mu.Unlock()
		return ErrNotFound
	}
	switch run.Status {
	case StatusQueued:
		queue := r.sessions[run.SessionID]
		if queue != nil {
			removeQueued(queue, run)
		}
		delete(r.runs, id)
		r.mu.Unlock()
		return nil
	case StatusRunning, StatusPaused:
		run.Status = StatusFailed
		run.Error = "Stopped by user"
		run.EndedAt = r.now()
		run.stopped = true
		if run.cancel != nil {
			run.cancel()
		}
		queue := r.sessions[run.SessionID]
		if queue != nil && queue.active == run {
			queue.active = nil
		}
		var next *Run
		if queue != nil {
			next = r.startHeadLocked(queue)
		}
		r.markTerminalLocked(run)
		event := eventFor(run)
		r.mu.Unlock()
		r.emit(event)
		if next != nil {
			go r.execute(next)
		}
		return nil
	default:
		r.mu.Unlock()
		return ErrConflict
	}
}

// Pause and Resume are part of the runtime port but their full cooperative
// semantics belong to a later ticket. The MCP tools stay unavailable until
// then.
func (r *Runtime) Pause(string) error  { return ErrUnsupported }
func (r *Runtime) Resume(string) error { return ErrUnsupported }

// SessionClosed fails the Session's active run and invalidates its queue. The
// next submission for that Session starts a fresh FIFO.
func (r *Runtime) SessionClosed(sessionID string) {
	r.mu.Lock()
	queue := r.sessions[sessionID]
	if queue == nil {
		r.mu.Unlock()
		return
	}
	var events []Event
	if queue.active != nil {
		run := queue.active
		run.Status = StatusFailed
		run.Error = "Session disconnected"
		run.EndedAt = r.now()
		run.stopped = true
		if run.cancel != nil {
			run.cancel()
		}
		queue.active = nil
		r.markTerminalLocked(run)
		events = append(events, eventFor(run))
	}
	for _, run := range queue.queue {
		delete(r.runs, run.ID)
	}
	queue.queue = nil
	delete(r.sessions, sessionID)
	r.mu.Unlock()
	for _, event := range events {
		r.emit(event)
	}
}

// SessionOutput is the trigger ticket's output feed. Ticket 09 has no
// triggers, so it deliberately does nothing.
func (r *Runtime) SessionOutput(string, []byte) {}

// Close cancels every active worker and stops accepting submissions.
func (r *Runtime) Close() {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	r.closed = true
	for _, run := range r.runs {
		if run.Status == StatusRunning || run.Status == StatusPaused {
			run.stopped = true
			if run.cancel != nil {
				run.cancel()
			}
		}
	}
	r.cancel()
	r.mu.Unlock()
}

func (r *Runtime) startHeadLocked(queue *sessionQueue) *Run {
	if r.closed {
		return nil
	}
	for len(queue.queue) > 0 {
		run := queue.queue[0]
		queue.queue = queue.queue[1:]
		if _, exists := r.runs[run.ID]; !exists {
			continue
		}
		run.Status = StatusRunning
		run.StartedAt = r.now()
		run.ctx, run.cancel = context.WithCancel(r.ctx)
		queue.active = run
		return run
	}
	return nil
}

func (r *Runtime) finish(run *Run, status Status, message string) {
	r.mu.Lock()
	if run.Status == StatusCompleted || run.Status == StatusFailed {
		r.mu.Unlock()
		return
	}
	run.Status = status
	run.EndedAt = r.now()
	run.Error = message
	if run.cancel != nil {
		run.cancel()
	}
	queue := r.sessions[run.SessionID]
	if queue != nil && queue.active == run {
		queue.active = nil
	}
	var next *Run
	if queue != nil {
		next = r.startHeadLocked(queue)
	}
	r.markTerminalLocked(run)
	event := eventFor(run)
	r.mu.Unlock()

	r.emit(event)
	if next != nil {
		go r.execute(next)
	}
}

func (r *Runtime) recordLog(runID, message string) {
	r.mu.Lock()
	run := r.runs[runID]
	if run != nil {
		run.Logs = append(run.Logs, LogEntry{At: r.now(), Message: message})
		if len(run.Logs) > logEntryLimit {
			run.Logs = append([]LogEntry(nil), run.Logs[len(run.Logs)-logEntryLimit:]...)
		}
	}
	r.mu.Unlock()
}

func (r *Runtime) markTerminalLocked(run *Run) {
	for _, existing := range r.terminal {
		if existing == run {
			return
		}
	}
	r.terminal = append(r.terminal, run)
	sort.SliceStable(r.terminal, func(left, right int) bool {
		return terminalNewer(r.terminal[left], r.terminal[right])
	})
	for len(r.terminal) > terminalRunLimit {
		oldest := r.terminal[len(r.terminal)-1]
		r.terminal = r.terminal[:len(r.terminal)-1]
		delete(r.runs, oldest.ID)
	}
}

func (r *Runtime) uniqueIDLocked() string {
	for {
		id := r.newRunID()
		if _, exists := r.runs[id]; !exists {
			return id
		}
	}
}

func (r *Runtime) emit(event Event) {
	select {
	case r.events <- event:
	default:
	}
}

func (r *Runtime) stopped(run *Run) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return run.stopped || run.Status == StatusFailed || run.Status == StatusCompleted
}

func cloneRun(run *Run) Run {
	copied := *run
	copied.ctx = nil
	copied.cancel = nil
	copied.Logs = append([]LogEntry(nil), run.Logs...)
	return copied
}

func removeQueued(queue *sessionQueue, target *Run) {
	for index, run := range queue.queue {
		if run == target {
			queue.queue = append(queue.queue[:index], queue.queue[index+1:]...)
			return
		}
	}
}

func startedNewer(left, right Run) bool {
	if !left.StartedAt.Equal(right.StartedAt) {
		return left.StartedAt.After(right.StartedAt)
	}
	return left.ID > right.ID
}

func terminalNewer(left, right *Run) bool {
	if !left.EndedAt.Equal(right.EndedAt) {
		return left.EndedAt.After(right.EndedAt)
	}
	if !left.StartedAt.Equal(right.StartedAt) {
		return left.StartedAt.After(right.StartedAt)
	}
	return left.ID > right.ID
}

func eventFor(run *Run) Event {
	return Event{
		RunID: run.ID, SessionID: run.SessionID,
		Status: run.Status, Error: run.Error,
	}
}

func randomRunID() string {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "run-" + time.Now().UTC().Format("20060102150405.000000000")
	}
	return "run-" + hex.EncodeToString(raw[:])
}
