//go:build !ios && !android

// onOutput trigger coordinator. It watches every Session's decoded output,
// applies the upstream filtering and windowing rules through
// internal/nct/trigger, and launches a matching script through the runtime's
// Session FIFO. It is deliberately separate from the wait-buffer work: the
// scanner owns its own pending window and never reads a run's wait state.

package app

import (
	"context"
	"regexp"
	"strings"
	"sync"
	"time"

	appmcp "github.com/mslxl/natcatty/application/mcp"
	appsession "github.com/mslxl/natcatty/application/session"
	"github.com/mslxl/natcatty/domain/model"
	domainvault "github.com/mslxl/natcatty/domain/vault"
	nctruntime "github.com/mslxl/natcatty/internal/nct/runtime"
	"github.com/mslxl/natcatty/internal/nct/trigger"
)

// outputTriggerDefer is the original's 16 ms deferral after the first output
// of a burst. It lets a fast-printing command coalesce into one scan.
const outputTriggerDefer = 16 * time.Millisecond

// outputTriggerSessions resolves a Session's Host identity for scope matching.
type outputTriggerSessions interface {
	Describe(model.SessionID) (appsession.SessionDescription, bool)
}

// outputTriggerVault supplies the current Vault view. Script applicability is
// re-resolved from it for each deferred flush, so an MCP edit takes effect on
// the next burst without a restart.
type outputTriggerVault interface {
	ListScripts(context.Context) ([]domainvault.Snippet, error)
	List(context.Context) ([]domainvault.Host, error)
}

// outputTriggerTimer is the subset of *time.Timer the coordinator stops.
type outputTriggerTimer interface {
	Stop()
}

// outputTriggerClock is the fake-clock seam. Tests advance it explicitly and
// never sleep.
type outputTriggerClock interface {
	Now() time.Time
	AfterFunc(time.Duration, func()) outputTriggerTimer
}

type realOutputTriggerClock struct{}

func (realOutputTriggerClock) Now() time.Time { return time.Now() }

func (realOutputTriggerClock) AfterFunc(d time.Duration, fn func()) outputTriggerTimer {
	return realOutputTriggerTimer{time.AfterFunc(d, fn)}
}

type realOutputTriggerTimer struct{ timer *time.Timer }

func (t realOutputTriggerTimer) Stop() { t.timer.Stop() }

type outputTriggerState struct {
	scanner   *trigger.Scanner
	timer     outputTriggerTimer
	scheduled bool
	// inFlight closes the gap between choosing a match and the runtime
	// exposing the run in Runs.
	inFlight bool
	// scope is the Host plus applicable script/pattern signature. A change
	// resets each script's remembered match end.
	scope string
}

// outputTriggerCoordinator scans Session output and launches matching onOutput
// scripts. It is safe for concurrent use by the output hook, the input hook,
// and the deferral timers.
type outputTriggerCoordinator struct {
	ctx        context.Context
	sessions   outputTriggerSessions
	vault      outputTriggerVault
	runtime    scriptRuntime
	permission func() appmcp.Mode
	clock      outputTriggerClock

	mu     sync.Mutex
	states map[string]*outputTriggerState
}

func newOutputTriggerCoordinator(ctx context.Context,
	sessions outputTriggerSessions, vault outputTriggerVault,
	runtime scriptRuntime, permission func() appmcp.Mode,
	clock outputTriggerClock) *outputTriggerCoordinator {

	if ctx == nil {
		ctx = context.Background()
	}
	if permission == nil {
		permission = func() appmcp.Mode { return appmcp.DefaultMode }
	}
	if clock == nil {
		clock = realOutputTriggerClock{}
	}
	return &outputTriggerCoordinator{
		ctx:        ctx,
		sessions:   sessions,
		vault:      vault,
		runtime:    runtime,
		permission: permission,
		clock:      clock,
		states:     map[string]*outputTriggerState{},
	}
}

// ObserveOutput receives one Session's decoded output. It filters and queues
// the bytes and schedules a deferred flush; it never scans inline.
func (c *outputTriggerCoordinator) ObserveOutput(sessionID string, data []byte) {
	if len(data) == 0 {
		return
	}
	c.mu.Lock()
	state := c.stateLocked(sessionID)
	state.scanner.Feed(data)
	c.scheduleLocked(sessionID, state)
	c.mu.Unlock()
}

// NoteInput records local keystrokes for echo stripping. Input that never
// echoes is bounded by the scanner's echo queue.
func (c *outputTriggerCoordinator) NoteInput(sessionID string, data []byte) {
	if len(data) == 0 {
		return
	}
	c.mu.Lock()
	c.stateLocked(sessionID).scanner.NoteInput(data)
	c.mu.Unlock()
}

// SessionClosed stops the Session's deferral and drops its scan state.
func (c *outputTriggerCoordinator) SessionClosed(sessionID string) {
	c.mu.Lock()
	state := c.states[sessionID]
	if state != nil {
		if state.timer != nil {
			state.timer.Stop()
		}
		delete(c.states, sessionID)
	}
	c.mu.Unlock()
}

func (c *outputTriggerCoordinator) stateLocked(sessionID string) *outputTriggerState {
	state := c.states[sessionID]
	if state == nil {
		state = &outputTriggerState{scanner: trigger.New(trigger.Config{})}
		c.states[sessionID] = state
	}
	return state
}

func (c *outputTriggerCoordinator) scheduleLocked(sessionID string, state *outputTriggerState) {
	if state.scheduled {
		return
	}
	state.scheduled = true
	state.timer = c.clock.AfterFunc(outputTriggerDefer, func() {
		c.flush(sessionID)
	})
}

type outputTriggerScript struct {
	script domainvault.Snippet
	regex  *regexp.Regexp
}

// flush resolves the current Vault view and scans the Session's pending
// output. Vault reads happen outside the coordinator lock so the Session read
// loop is never blocked behind storage.
func (c *outputTriggerCoordinator) flush(sessionID string) {
	c.mu.Lock()
	state := c.states[sessionID]
	if state == nil {
		c.mu.Unlock()
		return
	}
	state.scheduled = false
	state.timer = nil
	c.mu.Unlock()

	description, ok := c.sessions.Describe(model.SessionID(sessionID))
	if !ok {
		c.SessionClosed(sessionID)
		return
	}
	scripts, scriptErr := c.vault.ListScripts(c.ctx)
	hosts, hostErr := c.vault.List(c.ctx)
	if scriptErr != nil || hostErr != nil {
		// Fail closed for this burst: consume the pending window without
		// launching anything. A later burst re-resolves the Vault.
		c.mu.Lock()
		if current := c.states[sessionID]; current != nil {
			current.scanner.Flush(nil, c.clock.Now)
			if current.scanner.HasUnscanned() {
				c.scheduleLocked(sessionID, current)
			}
		}
		c.mu.Unlock()
		return
	}

	hostGroup := ""
	for _, host := range hosts {
		if host.ID == description.HostID {
			hostGroup = host.Group
			break
		}
	}
	applicable, scope := applicableTriggers(scripts, description.HostID, hostGroup)
	patterns := make([]trigger.Pattern, 0, len(applicable))
	for _, candidate := range applicable {
		patterns = append(patterns, trigger.Pattern{
			ScriptID: candidate.script.ID,
			Regex:    candidate.regex,
		})
	}

	c.mu.Lock()
	state = c.states[sessionID]
	if state == nil {
		c.mu.Unlock()
		return
	}
	if state.scope != scope {
		state.scanner.ResetMatches()
		state.scope = scope
	}

	// One trigger run at a time per Session, matching upstream: any active
	// run (including a manual one) suppresses scanning for this stretch.
	suppressed := state.inFlight || c.activeRunLocked(sessionID)
	var matches []trigger.Match
	if suppressed {
		state.scanner.Flush(nil, c.clock.Now)
	} else {
		matches = state.scanner.Flush(patterns, c.clock.Now)
	}

	var launch *outputTriggerScript
	if len(matches) > 0 && len(applicable) > 0 {
		for index := range applicable {
			if applicable[index].script.ID == matches[0].ScriptID {
				launch = &applicable[index]
				break
			}
		}
		if launch != nil {
			state.scanner.Commit(matches[0].ScriptID, matches[0].End)
			state.inFlight = true
		}
	}
	if state.scanner.HasUnscanned() {
		c.scheduleLocked(sessionID, state)
	}
	c.mu.Unlock()

	if launch != nil {
		c.submit(sessionID, description, *launch)
	}
}

// activeRunLocked reports whether a run is already executing on the Session.
// Queued runs are invisible here, but a trigger is never submitted while
// another run (trigger or manual) is active, so the FIFO cannot pile up.
func (c *outputTriggerCoordinator) activeRunLocked(sessionID string) bool {
	for _, run := range c.runtime.Runs(sessionID) {
		if run.Status == nctruntime.StatusRunning || run.Status == nctruntime.StatusPaused {
			return true
		}
	}
	return false
}

func (c *outputTriggerCoordinator) submit(sessionID string,
	description appsession.SessionDescription, target outputTriggerScript) {

	// Trigger runs use the stored MCP permission mode and are not user
	// actions: observer mode blocks terminal writes at runtime while read-only
	// scripts still run.
	request := nctruntime.SubmitRequest{
		ScriptID:    target.script.ID,
		SnippetID:   target.script.ID,
		SessionID:   sessionID,
		HostID:      string(description.HostID),
		ScriptLabel: target.script.Label,
		Language:    string(target.script.EffectiveLanguage()),
		Source:      target.script.Command,
		Observer:    c.permission() == appmcp.ModeObserver,
	}
	_, _ = c.runtime.Submit(c.ctx, request)

	c.mu.Lock()
	if state := c.states[sessionID]; state != nil {
		state.inFlight = false
	}
	c.mu.Unlock()
}

// applicableTriggers filters the Vault to scripts that match this Host and
// returns them in Vault order plus a signature of the applicable set.
func applicableTriggers(scripts []domainvault.Snippet, hostID model.HostID,
	hostGroup string) ([]outputTriggerScript, string) {

	target := domainvault.SnippetTargetHost{ID: hostID, Group: hostGroup}
	applicable := make([]outputTriggerScript, 0, len(scripts))
	var signature strings.Builder
	signature.WriteString(string(hostID))
	signature.WriteByte(0)
	signature.WriteString(hostGroup)
	for _, script := range scripts {
		if !script.IsScript() || script.ID == "" ||
			script.EffectiveTrigger() != domainvault.ScriptTriggerOnOutput ||
			strings.TrimSpace(script.TriggerPattern) == "" ||
			script.EffectiveLanguage() == domainvault.ScriptLanguagePython {
			continue
		}
		if !domainvault.SnippetCanRunInTerminal(script, target) {
			continue
		}
		compiled, err := regexp.Compile(script.TriggerPattern)
		if err != nil {
			// Invalid patterns are ignored at runtime, mirroring upstream.
			continue
		}
		applicable = append(applicable, outputTriggerScript{script: script, regex: compiled})
		signature.WriteByte(0)
		signature.WriteString(script.ID)
		signature.WriteByte(0)
		signature.WriteString(script.TriggerPattern)
	}
	return applicable, signature.String()
}
