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

// errRunInactive rejects a host call that was waiting at a send point when the
// run stopped, failed, or completed.
var errRunInactive = errors.New("script run is no longer active")

// LogEntry is one line a script logged through nct.log or console.log.
type LogEntry struct {
	At      time.Time
	Message string
}

// SessionMetadata is the projection nct.session exposes to a running script.
type SessionMetadata struct {
	Connected bool
	Name      string
	Hostname  string
	Username  string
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

	// Invalidated reports that a queued run was cancelled before it started.
	// Such a run has no record and no exposed status; a waiting caller sees a
	// successful cancellation.
	Invalidated bool

	// Observer marks a run whose write methods must be blocked. The app sets
	// it from the permission mode in force when the run was submitted.
	Observer bool

	// Progress fields mirror the original run record. Activity is the default
	// mode; nct.progress.start switches to determinate.
	StepIndex       int
	TotalSteps      int
	ProgressMode    string
	ActivityLabel   string
	ProgressLabel   string
	ProgressCurrent int
	ProgressTotal   int
	WaitingFor      string

	ctx     context.Context
	cancel  context.CancelFunc
	stopped bool
	done    chan struct{}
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
	// Observer blocks screen writes, clear, startLog, and disconnect while
	// leaving reads and the other nct APIs usable.
	Observer bool
}

// Event is emitted when a run reaches a terminal state. It is a test and
// trigger seam; the MCP surface reads Runs instead.
type Event struct {
	RunID     string
	SessionID string
	Status    Status
	Error     string
}

// Host is the app-side capability surface the worker may call. Write is
// required; the remaining capabilities are optional interfaces so a host that
// only writes (or a test fake) stays valid.
type Host interface {
	Write(sessionID string, data []byte) error
}

// MetadataHost supplies nct.session's connected/name/hostname/username
// getters.
type MetadataHost interface {
	Metadata(sessionID string) (SessionMetadata, error)
}

// LogHost starts and stops the run's raw Session log.
type LogHost interface {
	StartLog(sessionID, path string) (string, error)
	StopLog(sessionID string) error
}

// DisconnectHost closes a Session for nct.session.disconnect.
type DisconnectHost interface {
	Disconnect(sessionID string) error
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
	// invalidated keeps cancelled queued runs long enough for an in-flight
	// waiter to observe the cancellation. They are not records: Lookup and
	// Runs never return them.
	invalidated      map[string]*Run
	invalidatedOrder []string

	// paused wakes host calls waiting at a send point when a run is resumed,
	// stopped, closed, or finishes. It shares mu with the run state.
	paused *sync.Cond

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
	instance := &Runtime{
		host:        opts.Host,
		now:         clock,
		newRunID:    newID,
		ctx:         ctx,
		cancel:      cancel,
		sessions:    map[string]*sessionQueue{},
		runs:        map[string]*Run{},
		invalidated: map[string]*Run{},
		events:      make(chan Event, 256),
	}
	instance.paused = sync.NewCond(&instance.mu)
	return instance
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
		ID:           r.uniqueIDLocked(),
		ScriptID:     request.ScriptID,
		SnippetID:    request.SnippetID,
		SessionID:    request.SessionID,
		HostID:       request.HostID,
		ScriptLabel:  request.ScriptLabel,
		Kind:         "script",
		Language:     request.Language,
		Source:       request.Source,
		Status:       StatusQueued,
		Observer:     request.Observer,
		ProgressMode: "activity",
		done:         make(chan struct{}),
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

// Wait blocks through the Session's FIFO until the run reaches a terminal
// state or is invalidated while queued. The caller's context bounds the wait:
// cancelling it leaves the run untouched, which is how scripts_run's own
// deadline gives up while the run keeps going. An unknown id is ErrNotFound.
func (r *Runtime) Wait(ctx context.Context, id string) (Run, error) {
	r.mu.Lock()
	run, ok := r.runs[id]
	if !ok {
		// A queued run cancelled before it started has no record, but an
		// in-flight waiter still observes the cancellation.
		run, ok = r.invalidated[id]
	}
	if !ok {
		r.mu.Unlock()
		return Run{}, ErrNotFound
	}
	done := run.done
	r.mu.Unlock()

	select {
	case <-done:
	case <-ctx.Done():
		return Run{}, ctx.Err()
	}

	r.mu.Lock()
	snapshot := cloneRun(run)
	r.mu.Unlock()
	return snapshot, nil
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
		// A queued run has no record, but a waiting caller still learns that
		// its run was cancelled before it started.
		run.Invalidated = true
		closeRunDone(run)
		r.rememberInvalidatedLocked(run)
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
		closeRunDone(run)
		r.paused.Broadcast()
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

// Pause sets a running run to paused immediately. The runtime only blocks at
// screen.send and screen.sendLine; sleep, waits, dialogs, logging, and Session
// metadata keep running. Pausing an already-paused run is idempotent; a queued
// (no record) or terminal run is a conflict.
func (r *Runtime) Pause(id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	run, ok := r.runs[id]
	if !ok {
		return ErrNotFound
	}
	switch run.Status {
	case StatusRunning:
		run.Status = StatusPaused
		return nil
	case StatusPaused:
		return nil
	default:
		return ErrConflict
	}
}

// Resume clears pause. A paused run returns to running; resuming a running run
// is idempotent; a queued or terminal run is a conflict.
func (r *Runtime) Resume(id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	run, ok := r.runs[id]
	if !ok {
		return ErrNotFound
	}
	switch run.Status {
	case StatusPaused:
		run.Status = StatusRunning
		r.paused.Broadcast()
		return nil
	case StatusRunning:
		return nil
	default:
		return ErrConflict
	}
}

// waitIfPaused blocks a send until the run is resumed. It is called only for
// screen.send and screen.sendLine, so the rest of the nct surface is never
// gated. A stop, Session close, or completion wakes the wait and fails it.
func (r *Runtime) waitIfPaused(run *Run) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for run.Status == StatusPaused && !run.stopped {
		r.paused.Wait()
	}
	if run.stopped || run.Status == StatusFailed || run.Status == StatusCompleted {
		return errRunInactive
	}
	return nil
}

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
		closeRunDone(run)
		events = append(events, eventFor(run))
	}
	for _, run := range queue.queue {
		run.Invalidated = true
		closeRunDone(run)
		r.rememberInvalidatedLocked(run)
		delete(r.runs, run.ID)
	}
	queue.queue = nil
	delete(r.sessions, sessionID)
	r.paused.Broadcast()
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
	r.paused.Broadcast()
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
	closeRunDone(run)
	r.paused.Broadcast()
	r.mu.Unlock()

	r.emit(event)
	if next != nil {
		go r.execute(next)
	}
}

func (r *Runtime) recordLog(runID, message string, step bool) {
	r.mu.Lock()
	run := r.runs[runID]
	if run != nil {
		run.Logs = append(run.Logs, LogEntry{At: r.now(), Message: message})
		if step {
			run.StepIndex++
		}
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
	copied.done = nil
	copied.Logs = append([]LogEntry(nil), run.Logs...)
	return copied
}

// rememberInvalidatedLocked keeps a cancelled queued run's cancellation
// observable to a waiter. The bounded order stops the map from growing without
// limit; an id older than the newest terminalRunLimit cancellations is
// indistinguishable from an unknown id, exactly like a pruned run record.
func (r *Runtime) rememberInvalidatedLocked(run *Run) {
	if _, exists := r.invalidated[run.ID]; exists {
		return
	}
	r.invalidated[run.ID] = run
	r.invalidatedOrder = append(r.invalidatedOrder, run.ID)
	for len(r.invalidatedOrder) > terminalRunLimit {
		oldest := r.invalidatedOrder[0]
		r.invalidatedOrder = r.invalidatedOrder[1:]
		delete(r.invalidated, oldest)
	}
}

// closeRunDone releases every Wait on one run. It is idempotent: a run can be
// stopped and then also observed finishing by its worker.
func closeRunDone(run *Run) {
	if run.done == nil {
		return
	}
	select {
	case <-run.done:
	default:
		close(run.done)
	}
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
