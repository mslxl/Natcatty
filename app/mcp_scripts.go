//go:build !ios && !android

package app

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	appmcp "github.com/mslxl/natcatty/application/mcp"
	appvault "github.com/mslxl/natcatty/application/vault"
	"github.com/mslxl/natcatty/domain/model"
	domainvault "github.com/mslxl/natcatty/domain/vault"
	nctruntime "github.com/mslxl/natcatty/internal/nct/runtime"
)

// scriptRunWaitDeadline is the caller's own bound on scripts_run wait=true:
// 3,605,000 ms, matching the original renderer. Expiry is a command timeout
// for the caller only; the run keeps going.
const scriptRunWaitDeadline = 3605 * time.Second

// executeScripts implements the script tools that share the Vault record space
// with Snippets: record management, target edits, Host connect bindings, and
// the full run lifecycle (submission, waiting, pause, resume, stop).
func (e *mcpWriteExecutor) executeScripts(ctx context.Context, tool string,
	arguments map[string]any, decision appmcp.Decision) (map[string]any, error) {

	switch tool {
	case "scripts_create":
		return e.createScript(ctx, tool, arguments)
	case "scripts_update":
		return e.updateScript(ctx, tool, arguments)
	case "scripts_delete":
		return e.deleteScript(ctx, tool, arguments)
	case "scripts_targets_set":
		return e.setScriptTargets(ctx, tool, arguments)
	case "host_connect_scripts_set":
		return e.setHostConnectScripts(ctx, tool, arguments)
	case "scripts_run":
		return e.runScript(ctx, tool, arguments, decision)
	case "scripts_run_stop":
		return e.stopScriptRun(tool, arguments, decision)
	case "scripts_run_pause", "scripts_run_resume":
		if e.scriptRuntime == nil {
			return nil, appmcp.ToolUnavailableError(tool,
				"Script execution is not available in this build.")
		}
		return e.controlScriptRun(tool, arguments, decision)
	}
	return nil, appmcp.ToolUnavailableError(tool, "Unsupported script write.")
}

func (e *mcpWriteExecutor) createScript(ctx context.Context, tool string,
	arguments map[string]any) (map[string]any, error) {

	label := strings.TrimSpace(stringParam(arguments, "label"))
	if label == "" {
		return nil, appmcp.InvalidArgumentError(tool, "label is required.")
	}
	content := stringParam(arguments, "content")
	if strings.TrimSpace(content) == "" {
		return nil, appmcp.InvalidArgumentError(tool, "content is required.")
	}
	draft := domainvault.ScriptDraft{
		SnippetDraft: domainvault.SnippetDraft{Label: label, Command: content},
		Language:     domainvault.ScriptLanguageJavaScript,
		Description:  stringParam(arguments, "description"),
	}
	if err := applyScriptArguments(arguments, &draft); err != nil {
		return nil, appmcp.InvalidArgumentError(tool, err.Error())
	}
	if err := validateScriptTrigger(&draft); err != nil {
		return nil, appmcp.InvalidArgumentError(tool, err.Error())
	}
	script, err := e.vault.CreateScript(ctx, draft)
	if err != nil {
		return nil, e.scriptToolError(tool, err)
	}
	return map[string]any{"ok": true, "script": serializeScript(script, true)}, nil
}

func (e *mcpWriteExecutor) deleteScript(ctx context.Context, tool string,
	arguments map[string]any) (map[string]any, error) {

	scriptID := strings.TrimSpace(stringParam(arguments, "scriptId"))
	if scriptID == "" {
		return nil, appmcp.InvalidArgumentError(tool, "scriptId is required.")
	}
	if err := e.vault.DeleteScript(ctx, scriptID); err != nil {
		if errors.Is(err, appvault.ErrNotFound) {
			return nil, appmcp.NotFoundError(tool,
				fmt.Sprintf("Script %q was not found.", scriptID))
		}
		return nil, e.scriptToolError(tool, err)
	}
	return map[string]any{"ok": true, "scriptId": scriptID}, nil
}

// runScript implements scripts_run: resolve a script-kind Vault record and a
// live in-scope Session, snapshot the source, and enqueue on the Session's
// FIFO. wait=false returns the ids immediately; wait=true blocks through the
// queue until the run is terminal, or until the caller's own deadline expires
// while the run keeps going.
func (e *mcpWriteExecutor) runScript(ctx context.Context, tool string,
	arguments map[string]any, decision appmcp.Decision) (map[string]any, error) {

	if e.scriptRuntime == nil {
		return nil, appmcp.ToolUnavailableError(tool,
			"Script execution is not available in this build.")
	}
	scriptID := strings.TrimSpace(stringParam(arguments, "scriptId"))
	sessionID := strings.TrimSpace(stringParam(arguments, "sessionId"))
	if scriptID == "" {
		return nil, appmcp.InvalidArgumentError(tool, "scriptId is required.")
	}
	if sessionID == "" {
		return nil, appmcp.InvalidArgumentError(tool, "sessionId is required.")
	}
	wait, err := boolArg(arguments, "wait")
	if err != nil {
		return nil, appmcp.InvalidArgumentError(tool, err.Error())
	}
	if e.vault == nil {
		return nil, appmcp.ToolUnavailableError(tool,
			"Script execution is not available in this build.")
	}
	scripts, err := e.vault.ListScripts(ctx)
	if err != nil {
		return nil, e.scriptToolError(tool, err)
	}
	var script domainvault.Snippet
	found := false
	for _, candidate := range scripts {
		if candidate.ID == scriptID {
			script = candidate
			found = true
			break
		}
	}
	if !found {
		return nil, appmcp.NotFoundError(tool,
			fmt.Sprintf("Script %q was not found.", scriptID))
	}
	if script.EffectiveLanguage() == domainvault.ScriptLanguagePython {
		return nil, appmcp.ToolUnavailableError(tool,
			"Python scripts are not available: only JavaScript scripts can run.")
	}
	description, ok := e.sessions.Describe(model.SessionID(sessionID))
	if !ok {
		return nil, appmcp.NotFoundError(tool,
			fmt.Sprintf("Session %q was not found.", sessionID))
	}
	if err := e.scriptOwnership(tool, sessionID); err != nil {
		return nil, err
	}
	run, err := e.scriptRuntime.Submit(ctx, nctruntime.SubmitRequest{
		ScriptID:    script.ID,
		SnippetID:   script.ID,
		SessionID:   sessionID,
		HostID:      string(description.HostID),
		ScriptLabel: script.Label,
		Language:    string(script.EffectiveLanguage()),
		Source:      script.Command,
		Observer:    decision.Mode == appmcp.ModeObserver,
	})
	if err != nil {
		return nil, appmcp.ToolUnavailableError(tool, err.Error())
	}
	if wait {
		return e.waitScriptRun(ctx, tool, run.ID)
	}
	return scriptRunIDs(run), nil
}

// scriptRunIDs is the immediate scripts_run result shape.
func scriptRunIDs(run nctruntime.Run) map[string]any {
	return map[string]any{
		"ok":        true,
		"sessionId": run.SessionID,
		"scriptId":  run.ScriptID,
		"snippetId": run.SnippetID,
		"runId":     run.ID,
		"kind":      "script",
	}
}

// waitScriptRun blocks through the Session FIFO until the run is terminal, a
// queued run is invalidated, or the caller's 3,605,000 ms deadline expires.
// The deadline cancels only the waiter; the run keeps going. A failed run is
// an ok:false result carrying the run error, not a typed run-control error.
func (e *mcpWriteExecutor) waitScriptRun(ctx context.Context, tool string,
	runID string) (map[string]any, error) {

	waitCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	outcome := make(chan struct {
		run nctruntime.Run
		err error
	}, 1)
	go func() {
		run, err := e.scriptRuntime.Wait(waitCtx, runID)
		outcome <- struct {
			run nctruntime.Run
			err error
		}{run, err}
	}()

	deadline := e.scriptWaitDeadline
	if deadline <= 0 {
		deadline = scriptRunWaitDeadline
	}
	waitAfter := e.scriptWaitAfter
	if waitAfter == nil {
		waitAfter = time.After
	}
	select {
	case result := <-outcome:
		if result.err != nil {
			switch {
			case errors.Is(result.err, nctruntime.ErrNotFound):
				return nil, appmcp.NotFoundError(tool,
					fmt.Sprintf("Script run %q was not found.", runID))
			case errors.Is(result.err, context.Canceled),
				errors.Is(result.err, context.DeadlineExceeded):
				return nil, appmcp.ToolUnavailableError(tool,
					"The script run wait was cancelled.")
			default:
				return nil, appmcp.ToolUnavailableError(tool, result.err.Error())
			}
		}
		return scriptRunTerminalResult(result.run), nil
	case <-waitAfter(deadline):
		return nil, appmcp.CommandTimeoutError(tool, deadline)
	case <-ctx.Done():
		return nil, appmcp.ToolUnavailableError(tool,
			"The script run wait was cancelled.")
	}
}

// scriptRunTerminalResult renders a terminal run. A queued run cancelled
// before it started has no exposed status, so it is a plain success. A failed
// or user-stopped run is ok:false with the run's error, as the contract asks.
func scriptRunTerminalResult(run nctruntime.Run) map[string]any {
	result := scriptRunIDs(run)
	if run.Invalidated {
		return result
	}
	result["status"] = string(run.Status)
	result["error"] = run.Error
	if run.Status == nctruntime.StatusFailed {
		result["ok"] = false
	}
	return result
}

// stopScriptRun resolves the run before checking its Session, exactly as the
// contract requires: a run-control call may not bypass the Session scope of
// the Session it would stop.
func (e *mcpWriteExecutor) stopScriptRun(tool string, arguments map[string]any,
	decision appmcp.Decision) (map[string]any, error) {

	if e.scriptRuntime == nil {
		return nil, appmcp.ToolUnavailableError(tool,
			"Script execution is not available in this build.")
	}
	runID := strings.TrimSpace(stringParam(arguments, "runId"))
	if runID == "" {
		return nil, appmcp.InvalidArgumentError(tool, "runId is required.")
	}
	if _, err := e.resolveScriptRun(tool, runID, decision); err != nil {
		return nil, err
	}
	if err := e.scriptRuntime.Stop(runID); err != nil {
		switch {
		case errors.Is(err, nctruntime.ErrNotFound):
			return nil, appmcp.NotFoundError(tool,
				fmt.Sprintf("Script run %q was not found.", runID))
		case errors.Is(err, nctruntime.ErrConflict):
			return nil, appmcp.ConflictError(tool,
				fmt.Sprintf("Script run %q is not active.", runID))
		default:
			return nil, appmcp.ToolUnavailableError(tool, err.Error())
		}
	}
	return map[string]any{"ok": true, "runId": runID}, nil
}

// controlScriptRun implements scripts_run_pause and scripts_run_resume: the
// same resolve-then-scope rule as stop, then the runtime transition. Wrong
// state (queued or terminal) is mcp_conflict; an unknown run is mcp_not_found.
func (e *mcpWriteExecutor) controlScriptRun(tool string, arguments map[string]any,
	decision appmcp.Decision) (map[string]any, error) {

	runID := strings.TrimSpace(stringParam(arguments, "runId"))
	if runID == "" {
		return nil, appmcp.InvalidArgumentError(tool, "runId is required.")
	}
	if _, err := e.resolveScriptRun(tool, runID, decision); err != nil {
		return nil, err
	}
	var control func(string) error
	conflictMessage := fmt.Sprintf(
		"Script run %q was not found or could not be paused.", runID)
	switch tool {
	case "scripts_run_pause":
		control = e.scriptRuntime.Pause
	case "scripts_run_resume":
		control = e.scriptRuntime.Resume
		conflictMessage = fmt.Sprintf("Script run %q is not paused.", runID)
	default:
		return nil, appmcp.ToolUnavailableError(tool, "Unsupported run control.")
	}
	if err := control(runID); err != nil {
		switch {
		case errors.Is(err, nctruntime.ErrNotFound):
			return nil, appmcp.NotFoundError(tool,
				fmt.Sprintf("Script run %q was not found.", runID))
		case errors.Is(err, nctruntime.ErrConflict):
			return nil, appmcp.ConflictError(tool, conflictMessage)
		default:
			return nil, appmcp.ToolUnavailableError(tool, err.Error())
		}
	}
	return map[string]any{"ok": true, "runId": runID}, nil
}

// resolveScriptRun looks up the run first, then applies the same scope and
// ownership generation check as terminal_execute to that run's Session.
func (e *mcpWriteExecutor) resolveScriptRun(tool, runID string,
	decision appmcp.Decision) (nctruntime.Run, error) {

	run, ok := e.scriptRuntime.Lookup(runID)
	if !ok {
		return nctruntime.Run{}, appmcp.NotFoundError(tool,
			fmt.Sprintf("Script run %q was not found.", runID))
	}
	if run.SessionID != "" && !appmcp.SessionAllowed(decision.Sessions, run.SessionID) {
		return nctruntime.Run{}, &appmcp.Error{
			Code: appmcp.CodeSessionOutOfScope,
			Tool: tool,
			Message: fmt.Sprintf(
				"Session %q is outside the external MCP scope.", run.SessionID),
		}
	}
	if run.SessionID != "" {
		if err := e.scriptOwnership(tool, run.SessionID); err != nil {
			return nctruntime.Run{}, err
		}
	}
	return run, nil
}

// scriptOwnership mirrors terminal_execute's generation behavior: only a stale
// generation is rejected here, because scope and liveness already gate the
// call. A Session never owned by the scope is not an error for this path.
func (e *mcpWriteExecutor) scriptOwnership(tool, sessionID string) error {
	if e.policy == nil {
		return nil
	}
	var typed *appmcp.Error
	if err := e.policy.ValidateOwnership(sessionID); errors.As(err, &typed) &&
		typed.Code == appmcp.CodeStaleGeneration {
		typed.Tool = tool
		return typed
	}
	return nil
}

// serializeScriptRun maps a supervisor record onto the ticket-08 run shape.
// Queued runs never reach this function because Runs omits them.
func serializeScriptRun(run nctruntime.Run) map[string]any {
	logs := make([]any, 0, len(run.Logs))
	for _, entry := range run.Logs {
		logs = append(logs, map[string]any{
			"at":      formatScriptRunTime(entry.At),
			"message": entry.Message,
		})
	}
	elapsed := int64(0)
	if !run.StartedAt.IsZero() && !run.EndedAt.IsZero() {
		elapsed = run.EndedAt.Sub(run.StartedAt).Milliseconds()
	}
	return map[string]any{
		"runId":           run.ID,
		"scriptId":        run.ScriptID,
		"scriptLabel":     run.ScriptLabel,
		"sessionId":       run.SessionID,
		"hostId":          run.HostID,
		"status":          string(run.Status),
		"startedAt":       formatScriptRunTime(run.StartedAt),
		"endedAt":         formatScriptRunTime(run.EndedAt),
		"stepIndex":       run.StepIndex,
		"totalSteps":      run.TotalSteps,
		"progressMode":    run.ProgressMode,
		"activityLabel":   run.ActivityLabel,
		"progressLabel":   run.ProgressLabel,
		"progressCurrent": run.ProgressCurrent,
		"progressTotal":   run.ProgressTotal,
		"elapsedMs":       elapsed,
		"waitingFor":      run.WaitingFor,
		"logs":            logs,
		"error":           run.Error,
	}
}

func formatScriptRunTime(at time.Time) string {
	if at.IsZero() {
		return ""
	}
	return at.UTC().Format(time.RFC3339Nano)
}

// applyScriptArguments reads the script subset of the catalog arguments.
// Unknown keys are ignored: scripts_create has no language input, and the
// text-only noAutoRun/multiLineRunMode switches do not apply to a script.
func applyScriptArguments(arguments map[string]any, draft *domainvault.ScriptDraft) error {
	if hasArg(arguments, "package") {
		draft.Package = stringParam(arguments, "package")
	}
	if hasArg(arguments, "description") {
		draft.Description = stringParam(arguments, "description")
	}
	if hasArg(arguments, "tags") {
		tags, err := stringSliceArg(arguments, "tags", true)
		if err != nil {
			return err
		}
		draft.Tags = tags
	}
	if hasArg(arguments, "targets") {
		ids, err := stringSliceArg(arguments, "targets", true)
		if err != nil {
			return err
		}
		converted := make([]model.HostID, 0, len(ids))
		for _, id := range ids {
			converted = append(converted, model.HostID(id))
		}
		draft.Targets = converted
	}
	if hasArg(arguments, "targetGroups") {
		groups, err := stringSliceArg(arguments, "targetGroups", true)
		if err != nil {
			return err
		}
		draft.TargetGroups = groups
	}
	if hasArg(arguments, "targetsAllHosts") {
		value, err := boolArg(arguments, "targetsAllHosts")
		if err != nil {
			return err
		}
		draft.TargetsAllHosts = value
	}
	if hasArg(arguments, "trigger") {
		draft.Trigger = domainvault.ScriptTrigger(strings.TrimSpace(stringParam(arguments, "trigger")))
	}
	if hasArg(arguments, "triggerPattern") {
		draft.TriggerPattern = stringParam(arguments, "triggerPattern")
	}
	return nil
}

// validateScriptTrigger applies the trigger enum and the onOutput pattern rule
// with the contract's exact messages.
func validateScriptTrigger(draft *domainvault.ScriptDraft) error {
	switch draft.Trigger {
	case "":
		draft.Trigger = domainvault.ScriptTriggerManual
	case domainvault.ScriptTriggerManual, domainvault.ScriptTriggerOnConnect,
		domainvault.ScriptTriggerOnOutput:
	default:
		return errors.New("trigger must be manual, onConnect, or onOutput.")
	}
	if draft.Trigger != domainvault.ScriptTriggerOnOutput {
		return nil
	}
	if strings.TrimSpace(draft.TriggerPattern) == "" {
		return errors.New("triggerPattern is required for onOutput.")
	}
	if _, err := regexp.Compile(draft.TriggerPattern); err != nil {
		return errors.New("triggerPattern must be a valid regular expression.")
	}
	return nil
}

// scriptToolError maps a Vault failure onto the tool contract's typed codes.
func (e *mcpWriteExecutor) scriptToolError(tool string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, appvault.ErrNotFound) {
		return appmcp.NotFoundError(tool, "Script was not found.")
	}
	var validation *domainvault.ValidationError
	if errors.As(err, &validation) {
		return appmcp.InvalidArgumentError(tool, scriptValidationMessage(validation))
	}
	return appmcp.ToolUnavailableError(tool, err.Error())
}

func scriptValidationMessage(validation *domainvault.ValidationError) string {
	switch {
	case validation.Field == domainvault.FieldSnippet && validation.Rule == domainvault.RuleRequired:
		return "label is required."
	case validation.Field == domainvault.FieldSnippetCommand && validation.Rule == domainvault.RuleRequired:
		return "content is required."
	case validation.Field == domainvault.FieldSnippetLanguage && validation.Rule == domainvault.RuleUnsupported:
		return "language must be javascript or python."
	case validation.Field == domainvault.FieldSnippetTrigger && validation.Rule == domainvault.RuleUnsupported:
		return "trigger must be manual, onConnect, or onOutput."
	case validation.Field == domainvault.FieldSnippetTriggerPattern && validation.Rule == domainvault.RuleRequired:
		return "triggerPattern is required for onOutput."
	case validation.Field == domainvault.FieldSnippetTriggerPattern && validation.Rule == domainvault.RuleInvalid:
		return "triggerPattern must be a valid regular expression."
	}
	return validation.Error()
}
