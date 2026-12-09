//go:build !ios && !android

package app

// Seam-1 contract tests for the script run tools. They drive the real policy
// handler, scope checks, observer block, and argument decoding over a real
// SQLite Vault, with a controllable fake standing in for the runtime port.

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	appmcp "github.com/mslxl/natcatty/application/mcp"
	domainvault "github.com/mslxl/natcatty/domain/vault"
	nctruntime "github.com/mslxl/natcatty/internal/nct/runtime"
)

// fakeScriptRuntime is the seam-1 stand-in. Tests seed records and read the
// submitted snapshots; no worker process starts.
type fakeScriptRuntime struct {
	mu        sync.Mutex
	submitted []nctruntime.SubmitRequest
	runs      map[string]nctruntime.Run
	order     []string
	done      map[string]chan struct{}
	next      int
	stopErr   error
	submitErr error
	// onSubmit runs after a submission, so a wait=true test can drive the run
	// to its terminal state without sleeping.
	onSubmit func(nctruntime.Run)
}

func newFakeScriptRuntime() *fakeScriptRuntime {
	return &fakeScriptRuntime{
		runs: map[string]nctruntime.Run{},
		done: map[string]chan struct{}{},
	}
}

// doneLocked returns the terminal signal for one run, creating it on demand.
func (f *fakeScriptRuntime) doneLocked(runID string) chan struct{} {
	if f.done[runID] == nil {
		f.done[runID] = make(chan struct{})
	}
	return f.done[runID]
}

func (f *fakeScriptRuntime) closeDoneLocked(runID string) {
	done := f.doneLocked(runID)
	select {
	case <-done:
	default:
		close(done)
	}
}

func (f *fakeScriptRuntime) Submit(_ context.Context,
	request nctruntime.SubmitRequest) (nctruntime.Run, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.submitErr != nil {
		return nctruntime.Run{}, f.submitErr
	}
	f.next++
	run := nctruntime.Run{
		ID:          fmt.Sprintf("run-%d", f.next),
		ScriptID:    request.ScriptID,
		SnippetID:   request.SnippetID,
		SessionID:   request.SessionID,
		HostID:      request.HostID,
		ScriptLabel: request.ScriptLabel,
		Kind:        "script",
		Language:    request.Language,
		Source:      request.Source,
		Status:      nctruntime.StatusRunning,
		StartedAt:   time.Unix(int64(f.next), 0).UTC(),
	}
	f.runs[run.ID] = run
	f.order = append(f.order, run.ID)
	f.doneLocked(run.ID)
	f.submitted = append(f.submitted, request)
	if f.onSubmit != nil {
		go f.onSubmit(run)
	}
	return run, nil
}

func (f *fakeScriptRuntime) Stop(runID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.stopErr != nil {
		return f.stopErr
	}
	run, ok := f.runs[runID]
	if !ok {
		return nctruntime.ErrNotFound
	}
	switch run.Status {
	case nctruntime.StatusQueued:
		delete(f.runs, runID)
		f.closeDoneLocked(runID)
		return nil
	case nctruntime.StatusRunning, nctruntime.StatusPaused:
		run.Status = nctruntime.StatusFailed
		run.Error = "Stopped by user"
		run.EndedAt = run.StartedAt.Add(time.Second)
		f.runs[runID] = run
		f.closeDoneLocked(runID)
		return nil
	default:
		return nctruntime.ErrConflict
	}
}

func (f *fakeScriptRuntime) Pause(runID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	run, ok := f.runs[runID]
	if !ok {
		return nctruntime.ErrNotFound
	}
	switch run.Status {
	case nctruntime.StatusRunning:
		run.Status = nctruntime.StatusPaused
		f.runs[runID] = run
		return nil
	case nctruntime.StatusPaused:
		return nil
	default:
		return nctruntime.ErrConflict
	}
}

func (f *fakeScriptRuntime) Resume(runID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	run, ok := f.runs[runID]
	if !ok {
		return nctruntime.ErrNotFound
	}
	switch run.Status {
	case nctruntime.StatusPaused:
		run.Status = nctruntime.StatusRunning
		f.runs[runID] = run
		return nil
	case nctruntime.StatusRunning:
		return nil
	default:
		return nctruntime.ErrConflict
	}
}

func (f *fakeScriptRuntime) Wait(ctx context.Context, runID string) (nctruntime.Run, error) {
	f.mu.Lock()
	run, ok := f.runs[runID]
	if !ok {
		f.mu.Unlock()
		return nctruntime.Run{}, nctruntime.ErrNotFound
	}
	done := f.doneLocked(runID)
	f.mu.Unlock()

	select {
	case <-done:
	case <-ctx.Done():
		return nctruntime.Run{}, ctx.Err()
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	finished, ok := f.runs[runID]
	if !ok {
		// A queued run was invalidated before it started.
		run.Invalidated = true
		return run, nil
	}
	return finished, nil
}

func (f *fakeScriptRuntime) Lookup(runID string) (nctruntime.Run, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	run, ok := f.runs[runID]
	return run, ok
}

func (f *fakeScriptRuntime) Runs(sessionID string) []nctruntime.Run {
	f.mu.Lock()
	defer f.mu.Unlock()
	records := make([]nctruntime.Run, 0, len(f.order))
	for _, id := range f.order {
		run, ok := f.runs[id]
		if !ok || run.Status == nctruntime.StatusQueued {
			continue
		}
		if sessionID != "" && run.SessionID != sessionID {
			continue
		}
		records = append(records, run)
	}
	return records
}

func (f *fakeScriptRuntime) SessionClosed(string)         {}
func (f *fakeScriptRuntime) SessionOutput(string, []byte) {}

func (f *fakeScriptRuntime) addRun(run nctruntime.Run) {
	f.mu.Lock()
	f.runs[run.ID] = run
	f.order = append(f.order, run.ID)
	f.doneLocked(run.ID)
	f.mu.Unlock()
}

func (f *fakeScriptRuntime) complete(runID string) {
	f.mu.Lock()
	run := f.runs[runID]
	run.Status = nctruntime.StatusCompleted
	run.EndedAt = run.StartedAt.Add(time.Second)
	f.runs[runID] = run
	f.closeDoneLocked(runID)
	f.mu.Unlock()
}

func (f *fakeScriptRuntime) fail(runID, message string) {
	f.mu.Lock()
	run := f.runs[runID]
	run.Status = nctruntime.StatusFailed
	run.Error = message
	run.EndedAt = run.StartedAt.Add(time.Second)
	f.runs[runID] = run
	f.closeDoneLocked(runID)
	f.mu.Unlock()
}

func (f *fakeScriptRuntime) submissions() []nctruntime.SubmitRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]nctruntime.SubmitRequest(nil), f.submitted...)
}

// withAllowlistIDs names Sessions the static scope includes even though they
// are not live, which is how an unknown id reaches the run path's not-found
// branch instead of the scope check.
func withAllowlistIDs(ids ...string) func(*mcpWriteFixtureConfig) {
	return func(config *mcpWriteFixtureConfig) {
		config.extraAllowlist = append(config.extraAllowlist, ids...)
	}
}

// attachFakeScriptRuntime wires the fake into both MCP paths.
func attachFakeScriptRuntime(fixture *mcpWriteFixture, runtime *fakeScriptRuntime) {
	fixture.executor.SetScriptRuntime(runtime)
	fixture.bridge.SetScriptRuntime(runtime)
}

func createRunScript(t *testing.T, fixture *mcpWriteFixture,
	language domainvault.ScriptLanguage, content string) domainvault.Snippet {
	t.Helper()
	if language == "" {
		language = domainvault.ScriptLanguageJavaScript
	}
	script, err := fixture.vault.CreateScript(fixture.ctx, domainvault.ScriptDraft{
		SnippetDraft: domainvault.SnippetDraft{Label: "Run me", Command: content},
		Language:     language,
	})
	if err != nil {
		t.Fatalf("create script: %v", err)
	}
	return script
}

func TestMCPScriptsRunReturnsImmediatelyAndListsRecord(t *testing.T) {
	fixture := newMCPWriteFixture(t)
	runtime := newFakeScriptRuntime()
	attachFakeScriptRuntime(fixture, runtime)
	script := createRunScript(t, fixture, domainvault.ScriptLanguageJavaScript,
		`await nct.screen.send("payload")`)

	result := callMCPTool(t, fixture, "scripts_run", map[string]any{
		"scriptId":  script.ID,
		"sessionId": string(fixture.sshSession),
	})
	requireMCPWriteOK(t, "scripts_run", result)
	requireMCPResultKeys(t, "scripts_run", result,
		"ok", "sessionId", "scriptId", "snippetId", "runId", "kind")
	if result["scriptId"] != script.ID || result["snippetId"] != script.ID ||
		result["sessionId"] != string(fixture.sshSession) || result["kind"] != "script" {
		t.Fatalf("scripts_run = %#v", result)
	}
	runID, _ := result["runId"].(string)
	if runID == "" {
		t.Fatalf("scripts_run has no runId: %#v", result)
	}

	submitted := runtime.submissions()
	if len(submitted) != 1 {
		t.Fatalf("submissions = %#v, want one", submitted)
	}
	request := submitted[0]
	if request.Source != `await nct.screen.send("payload")` ||
		request.SessionID != string(fixture.sshSession) ||
		request.HostID != string(fixture.host.ID) ||
		request.ScriptLabel != "Run me" || request.Language != "javascript" {
		t.Fatalf("submission = %#v", request)
	}

	listed := callMCPTool(t, fixture, "scripts_runs_list", nil)
	requireMCPWriteOK(t, "scripts_runs_list", listed)
	runs := listed["runs"].([]any)
	if len(runs) != 1 {
		t.Fatalf("runs = %#v, want one", runs)
	}
	record := runs[0].(map[string]any)
	requireMCPResultKeys(t, "run", record,
		"runId", "scriptId", "scriptLabel", "sessionId", "hostId", "status",
		"startedAt", "endedAt", "stepIndex", "totalSteps", "progressMode",
		"activityLabel", "progressLabel", "progressCurrent", "progressTotal",
		"elapsedMs", "waitingFor", "logs", "error")
	if record["runId"] != runID || record["status"] != "running" ||
		record["scriptLabel"] != "Run me" || record["hostId"] != string(fixture.host.ID) {
		t.Fatalf("running record = %#v", record)
	}
	if logs, _ := record["logs"].([]any); logs == nil {
		t.Fatalf("logs must be an array, got %#v", record["logs"])
	}

	runtime.complete(runID)
	listed = callMCPTool(t, fixture, "scripts_runs_list", nil)
	record = listed["runs"].([]any)[0].(map[string]any)
	if record["status"] != "completed" || record["endedAt"] == "" {
		t.Fatalf("completed record = %#v", record)
	}
}

func TestMCPScriptsRunErrors(t *testing.T) {
	fixture := newMCPWriteFixture(t, withAllowlistIDs("missing-session"))
	runtime := newFakeScriptRuntime()
	attachFakeScriptRuntime(fixture, runtime)
	script := createRunScript(t, fixture, domainvault.ScriptLanguageJavaScript,
		`await nct.screen.send("x")`)
	sessionID := string(fixture.sshSession)

	t.Run("missing scriptId", func(t *testing.T) {
		result := callMCPTool(t, fixture, "scripts_run", map[string]any{
			"sessionId": sessionID,
		})
		requireMCPWriteCode(t, "scripts_run", result, appmcp.CodeInvalidArgument)
	})
	t.Run("missing sessionId", func(t *testing.T) {
		result := callMCPTool(t, fixture, "scripts_run", map[string]any{
			"scriptId": script.ID,
		})
		requireMCPWriteCode(t, "scripts_run", result, appmcp.CodeInvalidArgument)
	})
	t.Run("unknown script", func(t *testing.T) {
		result := callMCPTool(t, fixture, "scripts_run", map[string]any{
			"scriptId": "missing", "sessionId": sessionID,
		})
		requireMCPWriteCode(t, "scripts_run", result, appmcp.CodeNotFound)
	})
	t.Run("out of scope session", func(t *testing.T) {
		outside, err := fixture.sessions.OpenLocal(fixture.ctx)
		if err != nil {
			t.Fatalf("open an unscoped Session: %v", err)
		}
		result := callMCPTool(t, fixture, "scripts_run", map[string]any{
			"scriptId": script.ID, "sessionId": string(outside.ID()),
		})
		requireMCPWriteCode(t, "scripts_run", result, appmcp.CodeSessionOutOfScope)
	})
	t.Run("python script", func(t *testing.T) {
		python := createRunScript(t, fixture, domainvault.ScriptLanguagePython, "print('x')")
		result := callMCPTool(t, fixture, "scripts_run", map[string]any{
			"scriptId": python.ID, "sessionId": sessionID,
		})
		requireMCPWriteCode(t, "scripts_run", result, appmcp.CodeToolUnavailable)
	})
	t.Run("malformed wait", func(t *testing.T) {
		result := callMCPTool(t, fixture, "scripts_run", map[string]any{
			"scriptId": script.ID, "sessionId": sessionID, "wait": "maybe",
		})
		requireMCPWriteCode(t, "scripts_run", result, appmcp.CodeInvalidArgument)
	})
	t.Run("wait true returns the terminal status", func(t *testing.T) {
		runtime.onSubmit = func(run nctruntime.Run) { runtime.complete(run.ID) }
		defer func() { runtime.onSubmit = nil }()
		result := callMCPTool(t, fixture, "scripts_run", map[string]any{
			"scriptId": script.ID, "sessionId": sessionID, "wait": "true",
		})
		requireMCPWriteOK(t, "scripts_run", result)
		if result["status"] != "completed" || result["runId"] == "" {
			t.Fatalf("waited run = %#v", result)
		}
	})
	t.Run("wait true reports a failed run as ok false", func(t *testing.T) {
		runtime.onSubmit = func(run nctruntime.Run) {
			runtime.fail(run.ID, "waitForText timed out after 30000ms")
		}
		defer func() { runtime.onSubmit = nil }()
		result := callMCPTool(t, fixture, "scripts_run", map[string]any{
			"scriptId": script.ID, "sessionId": sessionID, "wait": "true",
		})
		if result["ok"] != false || result["status"] != "failed" ||
			result["error"] != "waitForText timed out after 30000ms" {
			t.Fatalf("failed waited run = %#v", result)
		}
	})
	t.Run("wait true deadline is a command timeout and the run continues", func(t *testing.T) {
		before := len(runtime.submissions())
		deadline := make(chan time.Time)
		close(deadline)
		fixture.executor.scriptWaitAfter = func(time.Duration) <-chan time.Time { return deadline }
		defer func() { fixture.executor.scriptWaitAfter = time.After }()
		result := callMCPTool(t, fixture, "scripts_run", map[string]any{
			"scriptId": script.ID, "sessionId": sessionID, "wait": "true",
		})
		requireMCPWriteCode(t, "scripts_run", result, appmcp.CodeCommandTimeout)
		runID := fmt.Sprintf("run-%d", before+1)
		if run, ok := runtime.Lookup(runID); !ok || run.Status != nctruntime.StatusRunning {
			t.Fatalf("timed-out run = %#v, ok=%v; want still running", run, ok)
		}
	})
	t.Run("observer denies the write", func(t *testing.T) {
		fixture.setMode(appmcp.ModeObserver)
		defer fixture.setMode(appmcp.ModeAuto)
		result := callMCPTool(t, fixture, "scripts_run", map[string]any{
			"scriptId": script.ID, "sessionId": sessionID,
		})
		requireMCPWriteCode(t, "scripts_run", result, appmcp.CodePermissionDenied)
	})
	t.Run("unknown session", func(t *testing.T) {
		// The static allowlist names the id, so the scope check passes and the
		// run path reports the unknown Session.
		result := callMCPTool(t, fixture, "scripts_run", map[string]any{
			"scriptId": script.ID, "sessionId": "missing-session",
		})
		requireMCPWriteCode(t, "scripts_run", result, appmcp.CodeNotFound)
	})
}

func TestMCPScriptsRunStopStates(t *testing.T) {
	fixture := newMCPWriteFixture(t)
	runtime := newFakeScriptRuntime()
	attachFakeScriptRuntime(fixture, runtime)
	local := string(fixture.localSession)
	ssh := string(fixture.sshSession)
	base := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)

	t.Run("missing runId", func(t *testing.T) {
		result := callMCPTool(t, fixture, "scripts_run_stop", nil)
		requireMCPWriteCode(t, "scripts_run_stop", result, appmcp.CodeInvalidArgument)
	})
	t.Run("unknown run", func(t *testing.T) {
		result := callMCPTool(t, fixture, "scripts_run_stop", map[string]any{
			"runId": "missing",
		})
		requireMCPWriteCode(t, "scripts_run_stop", result, appmcp.CodeNotFound)
	})
	t.Run("active run", func(t *testing.T) {
		runtime.addRun(nctruntime.Run{
			ID: "run-active", SessionID: ssh, Status: nctruntime.StatusRunning,
			StartedAt: base,
		})
		result := callMCPTool(t, fixture, "scripts_run_stop", map[string]any{
			"runId": "run-active",
		})
		requireMCPWriteOK(t, "scripts_run_stop", result)
		if result["runId"] != "run-active" {
			t.Fatalf("stop result = %#v", result)
		}
		stopped, _ := runtime.Lookup("run-active")
		if stopped.Status != nctruntime.StatusFailed || stopped.Error != "Stopped by user" {
			t.Fatalf("stopped run = %#v", stopped)
		}
		again := callMCPTool(t, fixture, "scripts_run_stop", map[string]any{
			"runId": "run-active",
		})
		requireMCPWriteCode(t, "scripts_run_stop", again, appmcp.CodeConflict)
	})
	t.Run("queued run", func(t *testing.T) {
		runtime.addRun(nctruntime.Run{
			ID: "run-queued", SessionID: ssh, Status: nctruntime.StatusQueued,
		})
		result := callMCPTool(t, fixture, "scripts_run_stop", map[string]any{
			"runId": "run-queued",
		})
		requireMCPWriteOK(t, "scripts_run_stop", result)
		if _, ok := runtime.Lookup("run-queued"); ok {
			t.Fatal("a stopped queued run kept a record")
		}
	})
	t.Run("out of scope run", func(t *testing.T) {
		runtime.addRun(nctruntime.Run{
			ID: "run-outside", SessionID: "outside", Status: nctruntime.StatusRunning,
		})
		result := callMCPTool(t, fixture, "scripts_run_stop", map[string]any{
			"runId": "run-outside",
		})
		requireMCPWriteCode(t, "scripts_run_stop", result, appmcp.CodeSessionOutOfScope)
	})
	t.Run("stale generation", func(t *testing.T) {
		fixture.policy.GrantOwnedSession(local, "")
		fixture.policy.InvalidateOwnership()
		runtime.addRun(nctruntime.Run{
			ID: "run-stale", SessionID: local, Status: nctruntime.StatusRunning,
		})
		result := callMCPTool(t, fixture, "scripts_run_stop", map[string]any{
			"runId": "run-stale",
		})
		requireMCPWriteCode(t, "scripts_run_stop", result, appmcp.CodeStaleGeneration)
	})
	t.Run("observer denies the write", func(t *testing.T) {
		runtime.addRun(nctruntime.Run{
			ID: "run-observer", SessionID: ssh, Status: nctruntime.StatusRunning,
		})
		fixture.setMode(appmcp.ModeObserver)
		defer fixture.setMode(appmcp.ModeAuto)
		result := callMCPTool(t, fixture, "scripts_run_stop", map[string]any{
			"runId": "run-observer",
		})
		requireMCPWriteCode(t, "scripts_run_stop", result, appmcp.CodePermissionDenied)
	})
}

// TestMCPScriptsRunSnapshotsSourceBeforeDelete proves the run keeps the source
// captured at submission: deleting the Vault record afterwards does not change
// the queued or running run.
func TestMCPScriptsRunSnapshotsSourceBeforeDelete(t *testing.T) {
	fixture := newMCPWriteFixture(t)
	runtime := newFakeScriptRuntime()
	attachFakeScriptRuntime(fixture, runtime)
	source := `await nct.screen.send("snapshot")`
	script := createRunScript(t, fixture, domainvault.ScriptLanguageJavaScript, source)

	result := callMCPTool(t, fixture, "scripts_run", map[string]any{
		"scriptId":  script.ID,
		"sessionId": string(fixture.sshSession),
	})
	requireMCPWriteOK(t, "scripts_run", result)
	runID, _ := result["runId"].(string)

	deleted := callMCPTool(t, fixture, "scripts_delete", map[string]any{
		"scriptId": script.ID,
	})
	requireMCPWriteOK(t, "scripts_delete", deleted)

	submitted := runtime.submissions()
	if len(submitted) != 1 || submitted[0].Source != source {
		t.Fatalf("submissions = %#v, want the original source snapshot", submitted)
	}
	run, ok := runtime.Lookup(runID)
	if !ok || run.Source != source {
		t.Fatalf("run = %#v, ok=%v; want the original source snapshot", run, ok)
	}
}

func TestMCPScriptsRunPauseResumeStates(t *testing.T) {
	fixture := newMCPWriteFixture(t)
	runtime := newFakeScriptRuntime()
	attachFakeScriptRuntime(fixture, runtime)
	local := string(fixture.localSession)
	ssh := string(fixture.sshSession)
	base := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)

	t.Run("missing runId", func(t *testing.T) {
		for _, tool := range []string{"scripts_run_pause", "scripts_run_resume"} {
			result := callMCPTool(t, fixture, tool, nil)
			requireMCPWriteCode(t, tool, result, appmcp.CodeInvalidArgument)
		}
	})
	t.Run("unknown run", func(t *testing.T) {
		for _, tool := range []string{"scripts_run_pause", "scripts_run_resume"} {
			result := callMCPTool(t, fixture, tool, map[string]any{"runId": "missing"})
			requireMCPWriteCode(t, tool, result, appmcp.CodeNotFound)
		}
	})
	t.Run("running pause resume and idempotence", func(t *testing.T) {
		runtime.addRun(nctruntime.Run{
			ID: "run-control", SessionID: ssh, Status: nctruntime.StatusRunning,
			StartedAt: base,
		})
		paused := callMCPTool(t, fixture, "scripts_run_pause", map[string]any{
			"runId": "run-control",
		})
		requireMCPWriteOK(t, "scripts_run_pause", paused)
		if run, _ := runtime.Lookup("run-control"); run.Status != nctruntime.StatusPaused {
			t.Fatalf("pause left status %q", run.Status)
		}
		again := callMCPTool(t, fixture, "scripts_run_pause", map[string]any{
			"runId": "run-control",
		})
		requireMCPWriteOK(t, "scripts_run_pause", again)
		resumed := callMCPTool(t, fixture, "scripts_run_resume", map[string]any{
			"runId": "run-control",
		})
		requireMCPWriteOK(t, "scripts_run_resume", resumed)
		if run, _ := runtime.Lookup("run-control"); run.Status != nctruntime.StatusRunning {
			t.Fatalf("resume left status %q", run.Status)
		}
		again = callMCPTool(t, fixture, "scripts_run_resume", map[string]any{
			"runId": "run-control",
		})
		requireMCPWriteOK(t, "scripts_run_resume", again)
	})
	t.Run("queued is a conflict", func(t *testing.T) {
		runtime.addRun(nctruntime.Run{
			ID: "run-queued-control", SessionID: ssh, Status: nctruntime.StatusQueued,
		})
		for _, tool := range []string{"scripts_run_pause", "scripts_run_resume"} {
			result := callMCPTool(t, fixture, tool, map[string]any{
				"runId": "run-queued-control",
			})
			requireMCPWriteCode(t, tool, result, appmcp.CodeConflict)
		}
	})
	t.Run("terminal is a conflict", func(t *testing.T) {
		runtime.addRun(nctruntime.Run{
			ID: "run-terminal-control", SessionID: ssh,
			Status: nctruntime.StatusCompleted, StartedAt: base, EndedAt: base,
		})
		for _, tool := range []string{"scripts_run_pause", "scripts_run_resume"} {
			result := callMCPTool(t, fixture, tool, map[string]any{
				"runId": "run-terminal-control",
			})
			requireMCPWriteCode(t, tool, result, appmcp.CodeConflict)
		}
	})
	t.Run("out of scope run", func(t *testing.T) {
		runtime.addRun(nctruntime.Run{
			ID: "run-outside-control", SessionID: "outside",
			Status: nctruntime.StatusRunning,
		})
		for _, tool := range []string{"scripts_run_pause", "scripts_run_resume"} {
			result := callMCPTool(t, fixture, tool, map[string]any{
				"runId": "run-outside-control",
			})
			requireMCPWriteCode(t, tool, result, appmcp.CodeSessionOutOfScope)
		}
	})
	t.Run("stale generation", func(t *testing.T) {
		fixture.policy.GrantOwnedSession(local, "")
		fixture.policy.InvalidateOwnership()
		runtime.addRun(nctruntime.Run{
			ID: "run-stale-control", SessionID: local,
			Status: nctruntime.StatusRunning,
		})
		for _, tool := range []string{"scripts_run_pause", "scripts_run_resume"} {
			result := callMCPTool(t, fixture, tool, map[string]any{
				"runId": "run-stale-control",
			})
			requireMCPWriteCode(t, tool, result, appmcp.CodeStaleGeneration)
		}
	})
	t.Run("observer denies the write", func(t *testing.T) {
		runtime.addRun(nctruntime.Run{
			ID: "run-observer-control", SessionID: ssh,
			Status: nctruntime.StatusRunning,
		})
		fixture.setMode(appmcp.ModeObserver)
		defer fixture.setMode(appmcp.ModeAuto)
		for _, tool := range []string{"scripts_run_pause", "scripts_run_resume"} {
			result := callMCPTool(t, fixture, tool, map[string]any{
				"runId": "run-observer-control",
			})
			requireMCPWriteCode(t, tool, result, appmcp.CodePermissionDenied)
		}
	})
}

func TestMCPScriptsRunsListOrdersFiltersAndScopes(t *testing.T) {
	fixture := newMCPWriteFixture(t, withAllowlistIDs("missing-session"))
	runtime := newFakeScriptRuntime()
	attachFakeScriptRuntime(fixture, runtime)
	local := string(fixture.localSession)
	ssh := string(fixture.sshSession)
	base := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)

	runtime.addRun(nctruntime.Run{
		ID: "run-a", SessionID: local, Status: nctruntime.StatusCompleted,
		ScriptLabel: "A", StartedAt: base.Add(3 * time.Second), EndedAt: base.Add(4 * time.Second),
	})
	runtime.addRun(nctruntime.Run{
		ID: "run-b", SessionID: ssh, Status: nctruntime.StatusRunning,
		ScriptLabel: "B", StartedAt: base.Add(2 * time.Second),
	})
	runtime.addRun(nctruntime.Run{
		ID: "run-c", SessionID: "outside", Status: nctruntime.StatusCompleted,
		ScriptLabel: "C", StartedAt: base.Add(4 * time.Second), EndedAt: base.Add(5 * time.Second),
	})
	runtime.addRun(nctruntime.Run{
		ID: "run-d", SessionID: local, Status: nctruntime.StatusCompleted,
		ScriptLabel: "D", StartedAt: base.Add(time.Second), EndedAt: base.Add(2 * time.Second),
	})
	runtime.addRun(nctruntime.Run{
		ID: "run-queued", SessionID: local, Status: nctruntime.StatusQueued,
		StartedAt: base,
	})

	unfiltered := callMCPTool(t, fixture, "scripts_runs_list", nil)
	requireMCPWriteOK(t, "scripts_runs_list", unfiltered)
	assertRunIDs(t, unfiltered, "run-a", "run-b", "run-d")

	filtered := callMCPTool(t, fixture, "scripts_runs_list", map[string]any{
		"sessionId": local,
	})
	requireMCPWriteOK(t, "scripts_runs_list", filtered)
	assertRunIDs(t, filtered, "run-a", "run-d")

	sshOnly := callMCPTool(t, fixture, "scripts_runs_list", map[string]any{
		"sessionId": ssh,
	})
	requireMCPWriteOK(t, "scripts_runs_list", sshOnly)
	assertRunIDs(t, sshOnly, "run-b")

	outside := callMCPTool(t, fixture, "scripts_runs_list", map[string]any{
		"sessionId": "outside",
	})
	requireMCPWriteCode(t, "scripts_runs_list", outside, appmcp.CodeSessionOutOfScope)

	// Reads bypass the observer block.
	fixture.setMode(appmcp.ModeObserver)
	observed := callMCPTool(t, fixture, "scripts_runs_list", nil)
	fixture.setMode(appmcp.ModeAuto)
	requireMCPWriteOK(t, "scripts_runs_list", observed)

	// An id still in the static allowlist but not live is not found.
	unknown := callMCPTool(t, fixture, "scripts_runs_list", map[string]any{
		"sessionId": "missing-session",
	})
	requireMCPWriteCode(t, "scripts_runs_list", unknown, appmcp.CodeNotFound)
}

func assertRunIDs(t *testing.T, result map[string]any, want ...string) {
	t.Helper()
	entries, _ := result["runs"].([]any)
	got := make([]string, 0, len(entries))
	for _, entry := range entries {
		record, _ := entry.(map[string]any)
		got = append(got, fmt.Sprint(record["runId"]))
	}
	if len(got) != len(want) {
		t.Fatalf("run ids = %v, want %v", got, want)
	}
	for index := range want {
		if got[index] != want[index] {
			t.Fatalf("run ids = %v, want %v", got, want)
		}
	}
}
