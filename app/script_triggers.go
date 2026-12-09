//go:build !ios && !android

// onConnect trigger orchestration. A Session's resolved connect sequence is
// decided once per connection: globals, then dynamic Host Group matches, then
// the Host's explicit queue (ticket 07's resolution), followed by any pending
// "run after connect" request. After a 400 ms login-output grace the scripts
// run one at a time through the Session FIFO, so an automatic reconnect never
// replays setup while a manual reconnect or a fresh disconnect does.

package app

import (
	"context"
	"sync"
	"time"

	appmcp "github.com/mslxl/natcatty/application/mcp"
	appsession "github.com/mslxl/natcatty/application/session"
	"github.com/mslxl/natcatty/domain/model"
	domainvault "github.com/mslxl/natcatty/domain/vault"
	nctruntime "github.com/mslxl/natcatty/internal/nct/runtime"
)

// onConnectGrace mirrors the original renderer: the sequence waits briefly so
// the login output and shell prompt land before the first script runs.
const onConnectGrace = 400 * time.Millisecond

// sessionLostRunError is the runtime's message for a run failed by
// SessionClosed. The batch treats it as the end of the connection even when the
// app's disconnect observation has not reached the coordinator yet.
const sessionLostRunError = "Session disconnected"

// onConnectClock is the grace-period seam. Production uses the wall clock;
// tests inject a manually advanced clock so no test sleeps.
type onConnectClock interface {
	After(time.Duration) <-chan time.Time
}

type wallClock struct{}

func (wallClock) After(delay time.Duration) <-chan time.Time { return time.After(delay) }

// onConnectRunner is the subset of the script runtime a trigger batch needs.
// The real supervisor's FIFO provides the one-run-at-a-time ordering.
type onConnectRunner interface {
	Submit(context.Context, nctruntime.SubmitRequest) (nctruntime.Run, error)
	Wait(context.Context, string) (nctruntime.Run, error)
	Stop(string) error
}

// onConnectVault reads the latest Vault at connect time. HostConnectScripts is
// ticket 07's global -> group -> queue resolution; GetScript resolves a pending
// run-after-connect request.
type onConnectVault interface {
	HostConnectScripts(context.Context, model.HostID) ([]string, []domainvault.Snippet, error)
	GetScript(context.Context, string) (domainvault.Snippet, error)
}

// scriptConnectEvent is the narrow connect lifecycle the coordinator consumes.
// It carries the Session lifecycle status, the transport state, and whether the
// replacement transport came from the manual Reconnect action. Tests drive it
// as a fake connect lifecycle.
type scriptConnectEvent struct {
	SessionID       string
	HostID          string
	Status          appsession.Status
	Connection      appsession.ConnectionStatus
	ManualReconnect bool
}

// onConnectBatch identifies one run of a sequence. It is compared by pointer so
// an older batch that finishes late cannot clear a newer batch's state.
type onConnectBatch struct {
	cancel context.CancelFunc
}

// onConnectSessionState is the per-Session consumed/completed state. A fresh
// disconnect deletes the whole entry; an automatic reconnect keeps it.
type onConnectSessionState struct {
	consumed  bool
	connected bool
	completed map[string]bool
	batch     *onConnectBatch
	runID     string
}

// onConnectTriggers turns connect lifecycle events into FIFO script batches.
// It is safe for concurrent use: the Session change hook can report several
// Sessions at once.
type onConnectTriggers struct {
	runner onConnectRunner
	vault  onConnectVault
	mode   func() appmcp.Mode
	clock  onConnectClock
	grace  time.Duration
	ctx    context.Context

	mu       sync.Mutex
	sessions map[string]*onConnectSessionState
	pending  map[string][]string
}

// onConnectOptions configures the trigger coordinator. The zero value uses the
// wall clock, a 400 ms grace period, and the background context.
type onConnectOptions struct {
	Clock   onConnectClock
	Grace   time.Duration
	Context context.Context
}

// newOnConnectTriggers builds the coordinator. mode reads the stored MCP
// permission mode; trigger runs use it instead of the direct-user auto mode.
func newOnConnectTriggers(runner onConnectRunner, vault onConnectVault,
	mode func() appmcp.Mode, options onConnectOptions) *onConnectTriggers {

	clock := options.Clock
	if clock == nil {
		clock = wallClock{}
	}
	grace := options.Grace
	if grace <= 0 {
		grace = onConnectGrace
	}
	ctx := options.Context
	if ctx == nil {
		ctx = context.Background()
	}
	return &onConnectTriggers{
		runner:   runner,
		vault:    vault,
		mode:     mode,
		clock:    clock,
		grace:    grace,
		ctx:      ctx,
		sessions: map[string]*onConnectSessionState{},
		pending:  map[string][]string{},
	}
}

// scriptConnectEventFromSnapshot projects a Session change hook snapshot into
// the narrow event the coordinator consumes. The Host is read only while the
// Session is live, because an ended Session may already be unregistered.
func scriptConnectEventFromSnapshot(sessions *appsession.Service,
	snapshot appsession.Snapshot) scriptConnectEvent {

	event := scriptConnectEvent{
		SessionID:  string(snapshot.ID),
		Status:     snapshot.Status,
		Connection: snapshot.Connection,
	}
	if sessions != nil && snapshot.Status == appsession.StatusRunning {
		if hostID, _, _, ok := sessions.SessionInfo(snapshot.ID); ok {
			event.HostID = string(hostID)
		}
	}
	return event
}

// Observe consumes one connect lifecycle state. A connected transition starts a
// batch unless an automatic reconnect is suppressing it; a reconnect in flight
// is not a disconnect; any terminal Session status clears the per-Session state.
func (t *onConnectTriggers) Observe(event scriptConnectEvent) {
	if t == nil || event.SessionID == "" {
		return
	}
	switch {
	case event.Status != appsession.StatusRunning:
		t.sessionLost(event.SessionID)
	case event.Connection != appsession.ConnectionStatusActive:
		// The transport left active (a reconnect is in flight). The current
		// connection's batch belongs to the old generation: cancel it so a
		// sequence still in its grace period or between scripts cannot run
		// against the replacement transport. An automatic reconnect then
		// suppresses the replay; a manual one installs a fresh batch.
		t.reconnectInFlight(event.SessionID)
	default:
		t.connected(event)
	}
}

func (t *onConnectTriggers) connected(event scriptConnectEvent) {
	t.mu.Lock()
	state := t.sessions[event.SessionID]
	if state == nil {
		state = &onConnectSessionState{completed: map[string]bool{}}
		t.sessions[event.SessionID] = state
	}
	if state.connected {
		// Only the transport transition into active starts a batch. A repeated
		// activation event must not install a second one.
		t.mu.Unlock()
		return
	}
	state.connected = true
	if state.consumed && !event.ManualReconnect {
		// Auto-reconnect: the Session already made its once-per-connection
		// decision, so do not replay the sequence.
		t.mu.Unlock()
		return
	}
	if event.ManualReconnect {
		state.consumed = false
		state.completed = map[string]bool{}
	}
	state.consumed = true

	previous := state.batch
	state.batch = nil
	state.runID = ""
	if t.runner == nil {
		t.mu.Unlock()
		if previous != nil {
			previous.cancel()
		}
		return
	}
	batch := &onConnectBatch{}
	batchCtx, cancel := context.WithCancel(t.ctx)
	batch.cancel = cancel
	state.batch = batch
	t.mu.Unlock()

	if previous != nil {
		previous.cancel()
	}
	go t.runSequence(batchCtx, event.SessionID, event.HostID, state, batch)
}

// QueueRunAfterConnect records a script the user asked to run once the
// Session's connect sequence finishes. Requests queued before the Session
// reaches connected are appended after the resolved queue, deduplicated by id.
func (t *onConnectTriggers) QueueRunAfterConnect(sessionID, scriptID string) {
	if t == nil || sessionID == "" || scriptID == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, existing := range t.pending[sessionID] {
		if existing == scriptID {
			return
		}
	}
	t.pending[sessionID] = append(t.pending[sessionID], scriptID)
}

// Cancel stops the Session's current trigger batch: the active run is stopped
// and no later script in the sequence is submitted. The consumed decision is
// kept, so the next automatic reconnect still suppresses a replay.
func (t *onConnectTriggers) Cancel(sessionID string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	state := t.sessions[sessionID]
	if state == nil {
		t.mu.Unlock()
		return
	}
	batch := state.batch
	state.batch = nil
	runID := state.runID
	state.runID = ""
	t.mu.Unlock()

	if batch != nil {
		batch.cancel()
	}
	if runID != "" && t.runner != nil {
		_ = t.runner.Stop(runID)
	}
}

// reconnectInFlight ends the current batch without forgetting the consumed
// decision. The connection may come back automatically (which must not replay
// setup) or manually (which resets and runs a new batch).
func (t *onConnectTriggers) reconnectInFlight(sessionID string) {
	t.mu.Lock()
	state := t.sessions[sessionID]
	if state == nil {
		t.mu.Unlock()
		return
	}
	state.connected = false
	batch := state.batch
	state.batch = nil
	runID := state.runID
	state.runID = ""
	t.mu.Unlock()

	if batch != nil {
		batch.cancel()
	}
	if runID != "" && t.runner != nil {
		_ = t.runner.Stop(runID)
	}
}

func (t *onConnectTriggers) sessionLost(sessionID string) {
	t.mu.Lock()
	state := t.sessions[sessionID]
	if state == nil {
		t.mu.Unlock()
		return
	}
	state.connected = false
	batch := state.batch
	state.batch = nil
	state.runID = ""
	delete(t.sessions, sessionID)
	delete(t.pending, sessionID)
	t.mu.Unlock()

	// The active run is ended by the runtime's own SessionClosed path; only the
	// batch needs cancelling so no later script is submitted into a lost or
	// replacement Session generation.
	if batch != nil {
		batch.cancel()
	}
}

func (t *onConnectTriggers) runSequence(ctx context.Context, sessionID, hostID string,
	state *onConnectSessionState, batch *onConnectBatch) {

	sequence := t.resolveSequence(ctx, sessionID, hostID)
	if len(sequence) == 0 {
		t.finishBatch(state, batch)
		return
	}

	select {
	case <-t.clock.After(t.grace):
	case <-ctx.Done():
		t.finishBatch(state, batch)
		return
	}

	for _, script := range sequence {
		if ctx.Err() != nil {
			t.finishBatch(state, batch)
			return
		}
		// Python is a stored label with no runtime; the trigger must not
		// execute it as JavaScript.
		if script.EffectiveLanguage() == domainvault.ScriptLanguagePython {
			continue
		}

		t.mu.Lock()
		if !state.connected {
			t.mu.Unlock()
			t.finishBatch(state, batch)
			return
		}
		if state.completed[script.ID] {
			t.mu.Unlock()
			continue
		}
		t.mu.Unlock()

		run, err := t.runner.Submit(ctx, nctruntime.SubmitRequest{
			ScriptID:    script.ID,
			SnippetID:   script.ID,
			SessionID:   sessionID,
			HostID:      hostID,
			ScriptLabel: script.Label,
			Language:    string(script.EffectiveLanguage()),
			Source:      script.Command,
			Observer:    t.currentMode() == appmcp.ModeObserver,
		})
		if err != nil {
			if ctx.Err() != nil {
				t.finishBatch(state, batch)
				return
			}
			continue
		}

		t.mu.Lock()
		current := state.batch == batch
		if current {
			state.runID = run.ID
		}
		cancelled := !current || ctx.Err() != nil
		t.mu.Unlock()
		if cancelled {
			_ = t.runner.Stop(run.ID)
			t.finishBatch(state, batch)
			return
		}

		result, err := t.runner.Wait(ctx, run.ID)
		t.mu.Lock()
		// A newer batch (a manual reconnect) or a cancellation owns the state
		// now. This batch must not mark a script completed or clear a run id
		// that belongs to the replacement generation.
		current = state.batch == batch
		if current {
			if state.runID == run.ID {
				state.runID = ""
			}
			if err == nil && result.Status == nctruntime.StatusCompleted {
				state.completed[script.ID] = true
			}
		}
		connected := state.connected
		t.mu.Unlock()
		if !current {
			return
		}

		if ctx.Err() != nil {
			t.finishBatch(state, batch)
			return
		}
		if err != nil {
			if !connected {
				t.finishBatch(state, batch)
				return
			}
			continue
		}
		if !connected {
			t.finishBatch(state, batch)
			return
		}
		if result.Status == nctruntime.StatusFailed && result.Error == sessionLostRunError {
			t.finishBatch(state, batch)
			return
		}
	}
	t.finishBatch(state, batch)
}

// resolveSequence reads the latest Vault. The Host queue resolution is ticket
// 07's; the pending request is appended after it.
func (t *onConnectTriggers) resolveSequence(ctx context.Context, sessionID, hostID string) []domainvault.Snippet {
	var resolved []domainvault.Snippet
	if t.vault != nil && hostID != "" {
		_, scripts, err := t.vault.HostConnectScripts(ctx, model.HostID(hostID))
		if err == nil {
			resolved = append(resolved, scripts...)
		}
	}

	t.mu.Lock()
	pending := t.pending[sessionID]
	delete(t.pending, sessionID)
	t.mu.Unlock()

	seen := make(map[string]bool, len(resolved)+len(pending))
	for _, script := range resolved {
		seen[script.ID] = true
	}
	for _, id := range pending {
		if id == "" || seen[id] || t.vault == nil {
			continue
		}
		script, err := t.vault.GetScript(ctx, id)
		if err != nil || !script.IsScript() {
			continue
		}
		seen[id] = true
		resolved = append(resolved, script)
	}
	return resolved
}

func (t *onConnectTriggers) currentMode() appmcp.Mode {
	if t.mode == nil {
		return appmcp.DefaultMode
	}
	return appmcp.NormalizeMode(string(t.mode()))
}

// finishBatch releases the batch only if it is still the Session's current one.
// A manual reconnect can install a newer batch while the old goroutine is still
// unwinding; the pointer check keeps that newer batch intact.
func (t *onConnectTriggers) finishBatch(state *onConnectSessionState, batch *onConnectBatch) {
	t.mu.Lock()
	if state.batch == batch {
		state.batch = nil
		state.runID = ""
	}
	t.mu.Unlock()
	batch.cancel()
}
