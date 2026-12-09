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
	next      int
	stopErr   error
	submitErr error
}

func newFakeScriptRuntime() *fakeScriptRuntime {
	return &fakeScriptRuntime{runs: map[string]nctruntime.Run{}}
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
	f.submitted = append(f.submitted, request)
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
		return nil
	case nctruntime.StatusRunning, nctruntime.StatusPaused:
		run.Status = nctruntime.StatusFailed
		run.Error = "Stopped by user"
		run.EndedAt = run.StartedAt.Add(time.Second)
		f.runs[runID] = run
		return nil
	default:
		return nctruntime.ErrConflict
	}
}

func (f *fakeScriptRuntime) Pause(string) error  { return nctruntime.ErrUnsupported }
func (f *fakeScriptRuntime) Resume(string) error { return nctruntime.ErrUnsupported }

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
	f.mu.Unlock()
}

func (f *fakeScriptRuntime) complete(runID string) {
	f.mu.Lock()
	run := f.runs[runID]
	run.Status = nctruntime.StatusCompleted
	run.EndedAt = run.StartedAt.Add(time.Second)
	f.runs[runID] = run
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
	t.Run("wait true is unavailable", func(t *testing.T) {
		result := callMCPTool(t, fixture, "scripts_run", map[string]any{
			"scriptId": script.ID, "sessionId": sessionID, "wait": "true",
		})
		requireMCPWriteCode(t, "scripts_run", result, appmcp.CodeToolUnavailable)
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
